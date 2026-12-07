package artifact

import (
	"context"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	"github.com/google/uuid"
)

// Artifact is a scoped, immutable, server-owned downloadable file handle.
// It never exposes host filesystem paths, credentials, public URLs, or local
// connector endpoints.
type Artifact struct {
	ID           string     `json:"id"`
	RunID        string     `json:"run_id"`
	ProjectID    string     `json:"project_id"`
	TaskID       string     `json:"task_id"`
	AttemptID    string     `json:"attempt_id"`
	Filename     string     `json:"filename"`
	MediaType    string     `json:"media_type"`
	ByteSize     int64      `json:"byte_size"`
	ContentHash  string     `json:"content_hash"`
	Version      int        `json:"version"`
	ParentRefs   []string   `json:"parent_refs,omitempty"`
	PayloadID    string     `json:"payload_id"`
	Published    bool       `json:"published"`
	Partial      bool       `json:"partial,omitempty"`
	MissingParts []string   `json:"missing_parts,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	CommittedAt  *time.Time `json:"committed_at,omitempty"`
}

// DownloadResponse bundles verified artifact bytes with safe HTTP attachment headers.
type DownloadResponse struct {
	Artifact           Artifact
	Bytes              []byte
	ContentType        string
	ContentDisposition string
	NoSniffHeader      string
}

// Service manages staging, validation, atomic publication, and scoped
// authenticated downloads of workflow artifacts using the run's selected RunStore.
type Service struct {
	mu      sync.RWMutex
	store   workflow.RunStore
	budgets *security.DurableBudgetLedger
	clock   workflow.Clock
	records map[string]Artifact // key: artifact ID
}

// NewService creates an artifact Service backed by store.
func NewService(store workflow.RunStore, budgets *security.DurableBudgetLedger, clock workflow.Clock) (*Service, error) {
	if store == nil {
		return nil, workflow.NewError(workflow.ErrCodeInvalidContract, "artifact service requires a RunStore")
	}
	if clock == nil {
		clock = workflow.RealClock{}
	}
	return &Service{
		store:   store,
		budgets: budgets,
		clock:   clock,
		records: make(map[string]Artifact),
	}, nil
}

// StageArtifact validates filename, MIME type, and byte limits, charges budget
// if configured, and writes bytes privately to RunStore (unpublished until
// PublishArtifact succeeds).
func (s *Service) StageArtifact(
	ctx context.Context,
	projectID, runID, taskID, attemptID string,
	filename, mediaType string,
	data []byte,
	parentRefs []string,
) (Artifact, error) {
	cleanName, err := ValidateSafeArchivePath(filename)
	if err != nil {
		return Artifact{}, err
	}
	if !SupportedMediaTypes[mediaType] {
		return Artifact{}, workflow.NewError(workflow.ErrCodeInvalidContract, fmt.Sprintf("unsupported artifact media_type %q", mediaType))
	}
	if len(data) == 0 {
		return Artifact{}, workflow.NewError(workflow.ErrCodeValidationFailed, "artifact bytes cannot be empty")
	}
	if len(data) > DefaultMaxArtifactBytes {
		return Artifact{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("artifact %q (%d bytes) exceeds limit %d", cleanName, len(data), DefaultMaxArtifactBytes))
	}
	if s.budgets != nil {
		if err := s.budgets.ChargeArtifact(runID, int64(len(data))); err != nil {
			return Artifact{}, err
		}
	}

	now := s.clock.Now().UTC()
	hash := workflow.ComputeBytesHash(data)
	payloadID := "apay-" + uuid.NewString()

	rec, err := s.store.StagePayload(ctx, workflow.PayloadRecord{
		PayloadID:   payloadID,
		RunID:       runID,
		ProjectID:   projectID,
		TaskID:      taskID,
		AttemptID:   attemptID,
		MediaType:   mediaType,
		ContentHash: hash,
		ByteSize:    int64(len(data)),
		Published:   false,
		CreatedAt:   now,
	}, data)
	if err != nil {
		return Artifact{}, err
	}

	art := Artifact{
		ID:          "art-" + uuid.NewString(),
		RunID:       runID,
		ProjectID:   projectID,
		TaskID:      taskID,
		AttemptID:   attemptID,
		Filename:    cleanName,
		MediaType:   mediaType,
		ByteSize:    int64(len(data)),
		ContentHash: hash,
		Version:     1,
		ParentRefs:  append([]string(nil), parentRefs...),
		PayloadID:   rec.PayloadID,
		Published:   false,
		CreatedAt:   now,
	}

	s.mu.Lock()
	s.records[art.ID] = art
	s.mu.Unlock()
	return art, nil
}

// PublishArtifact verifies staged bytes against ContentHash and optional
// DeliverableSpec, then marks the artifact published. Failed or mismatched
// artifacts remain inaccessible for download.
func (s *Service) PublishArtifact(ctx context.Context, projectID, artifactID string, spec *workflow.DeliverableSpec, partial bool, missingParts []string) (Artifact, error) {
	s.mu.Lock()
	art, ok := s.records[artifactID]
	s.mu.Unlock()
	if !ok || art.ProjectID != projectID {
		return Artifact{}, workflow.NewError(workflow.ErrCodeNotFound, "artifact not found in project scope")
	}

	if spec != nil {
		if spec.MediaType != "" && art.MediaType != spec.MediaType {
			return Artifact{}, workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("artifact media_type %q does not match deliverable spec %q", art.MediaType, spec.MediaType))
		}
		if spec.MaxBytes > 0 && art.ByteSize > spec.MaxBytes {
			return Artifact{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("artifact byte size %d exceeds deliverable max %d", art.ByteSize, spec.MaxBytes))
		}
	}

	// Re-read staged bytes and verify SHA-256 digest before publishing.
	_, raw, err := s.store.ReadPayload(ctx, projectID, art.PayloadID, true)
	if err != nil {
		return Artifact{}, err
	}
	if workflow.ComputeBytesHash(raw) != art.ContentHash {
		return Artifact{}, workflow.NewError(workflow.ErrCodeValidationFailed, "staged artifact bytes do not match recorded content hash")
	}

	now := s.clock.Now().UTC()
	art.Published = true
	art.Partial = partial
	art.MissingParts = append([]string(nil), missingParts...)
	art.CommittedAt = &now

	s.mu.Lock()
	s.records[art.ID] = art
	s.mu.Unlock()
	return art, nil
}

// DownloadArtifact enforces project scope and publication status (unpublished
// or rejected drafts are NEVER downloadable), verifies byte integrity, and
// returns safe attachment headers (no inline active HTML/SVG rendering).
func (s *Service) DownloadArtifact(ctx context.Context, projectID, artifactID string) (DownloadResponse, error) {
	s.mu.RLock()
	art, ok := s.records[artifactID]
	s.mu.RUnlock()
	if !ok || art.ProjectID != projectID {
		return DownloadResponse{}, workflow.NewError(workflow.ErrCodeNotFound, "artifact not found")
	}
	if !art.Published {
		return DownloadResponse{}, workflow.NewError(workflow.ErrCodeForbidden, "unpublished or rejected artifact cannot be downloaded")
	}

	// Read from RunStore (allowStaged=true because artifact publication is tracked on Artifact
	// when artifacts are created outside CommitAttemptAcceptance; verify hash strictly).
	_, raw, err := s.store.ReadPayload(ctx, projectID, art.PayloadID, true)
	if err != nil {
		return DownloadResponse{}, err
	}
	if workflow.ComputeBytesHash(raw) != art.ContentHash {
		return DownloadResponse{}, workflow.NewError(workflow.ErrCodeValidationFailed, "artifact integrity check failed on download")
	}

	safeBase := strings.ReplaceAll(path.Base(art.Filename), `"`, "_")
	return DownloadResponse{
		Artifact:           art,
		Bytes:              raw,
		ContentType:        art.MediaType,
		ContentDisposition: fmt.Sprintf(`attachment; filename="%s"`, safeBase),
		NoSniffHeader:      "nosniff",
	}, nil
}

// ZipAuthorizedArtifacts creates a verified ZIP archive exclusively from
// explicitly authorized artifacts belonging to (projectID, runID).
// Missing or cross-project artifact IDs fail closed.
func (s *Service) ZipAuthorizedArtifacts(
	ctx context.Context,
	projectID, runID, taskID, attemptID string,
	archiveFilename string,
	artifactIDs []string,
	limits ArchiveLimits,
) (Artifact, ArchiveManifest, error) {
	if len(artifactIDs) == 0 {
		return Artifact{}, ArchiveManifest{}, workflow.NewError(workflow.ErrCodeInvalidArguments, "zip requires at least one authorized artifact ID")
	}

	entries := make([]ArchiveEntry, 0, len(artifactIDs))
	for _, id := range artifactIDs {
		s.mu.RLock()
		art, ok := s.records[id]
		s.mu.RUnlock()
		if !ok {
			return Artifact{}, ArchiveManifest{}, workflow.NewError(workflow.ErrCodeNotFound, fmt.Sprintf("artifact %q not found", id))
		}
		if art.ProjectID != projectID {
			return Artifact{}, ArchiveManifest{}, workflow.NewError(workflow.ErrCodeCrossProjectRef, fmt.Sprintf("artifact %q belongs to a different project", id))
		}
		if art.RunID != runID {
			return Artifact{}, ArchiveManifest{}, workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("artifact %q belongs to a different run", id))
		}
		_, raw, err := s.store.ReadPayload(ctx, projectID, art.PayloadID, true)
		if err != nil {
			return Artifact{}, ArchiveManifest{}, err
		}
		if workflow.ComputeBytesHash(raw) != art.ContentHash {
			return Artifact{}, ArchiveManifest{}, workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("source artifact %q hash mismatch", id))
		}
		entries = append(entries, ArchiveEntry{Path: art.Filename, Content: raw})
	}

	zipBytes, manifest, err := CreateZIP(ctx, entries, limits)
	if err != nil {
		return Artifact{}, ArchiveManifest{}, err
	}

	zipArt, err := s.StageArtifact(ctx, projectID, runID, taskID, attemptID, archiveFilename, "application/zip", zipBytes, artifactIDs)
	if err != nil {
		return Artifact{}, ArchiveManifest{}, err
	}
	return zipArt, manifest, nil
}

package wcontext

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
)

// GrantChecker rechecks whether a principal is still authorized to access an
// evidence record (and optionally transmit it to targetConnectorID).
type GrantChecker func(ctx context.Context, auth reliability.AuthContext, rec NamespacedEvidence, targetConnectorID string) error

// NamespacedEvidence is a server-issued, provenance-tracked evidence record
// namespaced by run, task, and attempt to avoid collisions across stages.
type NamespacedEvidence struct {
	NamespacedID        string                     `json:"namespaced_id"`
	RunID               string                     `json:"run_id"`
	ProjectID           string                     `json:"project_id"`
	TaskID              string                     `json:"task_id"`
	AttemptID           string                     `json:"attempt_id"`
	LocalID             string                     `json:"local_id"` // e.g. ev-1 within stage
	Kind                reliability.EvidenceKind   `json:"kind"`
	Origin              reliability.EvidenceOrigin `json:"origin"`
	SourceURI           string                     `json:"source_uri,omitempty"`
	SourcePath          string                     `json:"source_path,omitempty"`
	SourceVersion       string                     `json:"source_version,omitempty"`
	ConnectorID         string                     `json:"connector_id,omitempty"`
	ServerID            string                     `json:"server_id,omitempty"`
	ToolName            string                     `json:"tool_name,omitempty"`
	ToolCallID          string                     `json:"tool_call_id,omitempty"`
	Title               string                     `json:"title,omitempty"`
	ContentHash         string                     `json:"content_hash"`
	RetrievedBytes      int64                      `json:"retrieved_bytes"`
	ModelVisibleBytes   int64                      `json:"model_visible_bytes"`
	Truncated           bool                       `json:"truncated"`
	RetrievedAt         time.Time                  `json:"retrieved_at"`
	StaleAfter          time.Duration              `json:"stale_after,omitempty"`
	RetrievedContent    string                     `json:"-"` // Never serialized into default reports.
	ModelVisibleContent string                     `json:"-"`
}

// IsStale reports whether the evidence record has exceeded its freshness window.
func (e NamespacedEvidence) IsStale(now time.Time) bool {
	if e.StaleAfter <= 0 || e.RetrievedAt.IsZero() {
		return false
	}
	return now.Sub(e.RetrievedAt) > e.StaleAfter
}

// VerifyIntegrity checks that the stored content still matches ContentHash.
func (e NamespacedEvidence) VerifyIntegrity() error {
	sum := sha256.Sum256([]byte(e.RetrievedContent))
	actual := "sha256:" + hex.EncodeToString(sum[:])
	if actual != e.ContentHash {
		return workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("evidence %q content hash mismatch", e.NamespacedID))
	}
	return nil
}

// RehydratedLedger pairs a turn-local reliability.EvidenceLedger with the
// mapping from turn-local IDs ("ev-1") back to NamespacedIDs, plus omission and
// staleness metadata.
type RehydratedLedger struct {
	Ledger         *reliability.EvidenceLedger
	LocalToGlobal  map[string]string
	GlobalToLocal  map[string]string
	StaleIDs       []string
	DeniedIDs      []string
	TruncatedCount int
	OmittedCount   int
}

// ReportEvidenceSummary is the default privacy-safe report view of evidence.
// Raw evidence content is omitted unless explicitly permitted by retention policy.
type ReportEvidenceSummary struct {
	NamespacedID   string                     `json:"namespaced_id"`
	Kind           reliability.EvidenceKind   `json:"kind"`
	Origin         reliability.EvidenceOrigin `json:"origin"`
	SourceURI      string                     `json:"source_uri,omitempty"`
	SourcePath     string                     `json:"source_path,omitempty"`
	ContentHash    string                     `json:"content_hash"`
	RetrievedAt    time.Time                  `json:"retrieved_at"`
	Truncated      bool                       `json:"truncated,omitempty"`
	Stale          bool                       `json:"stale,omitempty"`
	RawContent     string                     `json:"raw_content,omitempty"`
}

// RunEvidenceStore manages run-scoped evidence across multiple workflow stages,
// bridging into reliability.EvidenceLedger while preventing ID collisions,
// forged model IDs, failed-call pollution, and unauthorized rehydration.
type RunEvidenceStore struct {
	mu           sync.RWMutex
	runID        string
	projectID    string
	limits       reliability.EvidenceLimits
	clock        workflow.Clock
	stageLedgers map[string]*reliability.EvidenceLedger // key: taskID:attemptID
	records      map[string]NamespacedEvidence          // key: NamespacedID
	order        []string
	failedCalls  []reliability.FailedToolCall
	omittedCount int
}

// NewRunEvidenceStore creates a run-scoped evidence store bound to (runID, projectID).
func NewRunEvidenceStore(runID, projectID string, limits reliability.EvidenceLimits, clock workflow.Clock) *RunEvidenceStore {
	if clock == nil {
		clock = workflow.RealClock{}
	}
	return &RunEvidenceStore{
		runID:        runID,
		projectID:    projectID,
		limits:       limits,
		clock:        clock,
		stageLedgers: make(map[string]*reliability.EvidenceLedger),
		records:      make(map[string]NamespacedEvidence),
	}
}

// AddEvidence records verified evidence for a specific (taskID, attemptID) stage.
// OriginModelOutput is rejected by reliability.EvidenceLedger.
func (s *RunEvidenceStore) AddEvidence(taskID, attemptID string, in reliability.EvidenceInput, sourceVersion string, staleAfter time.Duration) (NamespacedEvidence, error) {
	if strings.TrimSpace(taskID) == "" || strings.TrimSpace(attemptID) == "" {
		return NamespacedEvidence{}, workflow.NewError(workflow.ErrCodeInvalidContract, "task_id and attempt_id are required for evidence")
	}
	if in.Scope != "" && in.Scope != s.projectID {
		return NamespacedEvidence{}, workflow.NewError(workflow.ErrCodeCrossProjectRef, fmt.Sprintf("evidence scope %q does not match run project %q", in.Scope, s.projectID))
	}
	if !in.Origin.ValidForLedger() {
		return NamespacedEvidence{}, workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("evidence origin %q cannot be recorded as independent evidence", in.Origin))
	}
	in.Scope = s.projectID
	if in.RetrievedAt.IsZero() {
		in.RetrievedAt = s.clock.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	stageKey := taskID + ":" + attemptID
	ledger, ok := s.stageLedgers[stageKey]
	if !ok {
		ledger = reliability.NewEvidenceLedger(s.projectID, s.limits)
		s.stageLedgers[stageKey] = ledger
	}

	item, err := ledger.Add(in)
	if err != nil {
		s.omittedCount++
		return NamespacedEvidence{}, workflow.WrapError(workflow.ErrCodeValidationFailed, "failed to add evidence to ledger", err)
	}

	nsID := fmt.Sprintf("%s:%s:%s:%s", s.runID, taskID, attemptID, item.ID)
	sum := sha256.Sum256([]byte(in.RetrievedContent))
	contentHash := "sha256:" + hex.EncodeToString(sum[:])

	visible := item.ModelVisibleContent
	if visible == "" {
		visible = in.ModelVisibleContent
	}
	if visible == "" {
		visible = in.RetrievedContent
	}
	truncated := item.Truncated
	maxVis := s.limits.MaxModelVisibleBytes
	if maxVis <= 0 {
		maxVis = reliability.DefaultEvidenceLimits().MaxModelVisibleBytes
	}
	if len(visible) > maxVis {
		visible, _ = reliability.TruncateUTF8(visible, maxVis)
		truncated = true
	}

	rec := NamespacedEvidence{
		NamespacedID:        nsID,
		RunID:               s.runID,
		ProjectID:           s.projectID,
		TaskID:              taskID,
		AttemptID:           attemptID,
		LocalID:             item.ID,
		Kind:                item.Kind,
		Origin:              item.Origin,
		SourceURI:           item.SourceURI,
		SourcePath:          item.SourcePath,
		SourceVersion:       sourceVersion,
		ConnectorID:         item.ConnectorID,
		ServerID:            item.ServerID,
		ToolName:            item.ToolName,
		ToolCallID:          item.ToolCallID,
		Title:               item.Title,
		ContentHash:         contentHash,
		RetrievedBytes:      int64(len(in.RetrievedContent)),
		ModelVisibleBytes:   int64(len(visible)),
		Truncated:           truncated,
		RetrievedAt:         in.RetrievedAt.UTC(),
		StaleAfter:          staleAfter,
		RetrievedContent:    in.RetrievedContent,
		ModelVisibleContent: visible,
	}

	if _, exists := s.records[nsID]; !exists {
		s.order = append(s.order, nsID)
	}
	s.records[nsID] = rec
	return rec, nil
}

// RecordFailedCall records an unsuccessful tool call separately from evidence.
// Failed calls never enter the evidence list.
func (s *RunEvidenceStore) RecordFailedCall(taskID, attemptID string, call reliability.FailedToolCall) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if call.FailedAt.IsZero() {
		call.FailedAt = s.clock.Now().UTC()
	}
	s.failedCalls = append(s.failedCalls, call)
	stageKey := taskID + ":" + attemptID
	ledger, ok := s.stageLedgers[stageKey]
	if !ok {
		ledger = reliability.NewEvidenceLedger(s.projectID, s.limits)
		s.stageLedgers[stageKey] = ledger
	}
	ledger.RecordFailedCall(call)
}

// FailedCalls returns a copy of recorded failed tool calls.
func (s *RunEvidenceStore) FailedCalls() []reliability.FailedToolCall {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]reliability.FailedToolCall, len(s.failedCalls))
	copy(out, s.failedCalls)
	return out
}

// ValidateRefs rejects any model-supplied or forged evidence IDs that were not
// issued by this RunEvidenceStore for this run and project.
func (s *RunEvidenceStore) ValidateRefs(ids []string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, id := range ids {
		rec, ok := s.records[id]
		if !ok {
			return workflow.NewError(workflow.ErrCodeMalformedRef, fmt.Sprintf("forged or unknown evidence id %q", id))
		}
		if rec.ProjectID != s.projectID || rec.RunID != s.runID {
			return workflow.NewError(workflow.ErrCodeCrossProjectRef, fmt.Sprintf("evidence %q outside run/project scope", id))
		}
	}
	return nil
}

// RehydrateForValidator builds a fresh turn-local reliability.EvidenceLedger
// for the specified namespaced IDs (or all allowed ancestor task IDs if ids is
// empty), verifying integrity, project scope, staleness, and current grants
// (including cross-device transfer to targetConnectorID).
func (s *RunEvidenceStore) RehydrateForValidator(
	ctx context.Context,
	auth reliability.AuthContext,
	allowedTaskIDs map[string]bool,
	explicitIDs []string,
	targetConnectorID string,
	grantChecker GrantChecker,
) (RehydratedLedger, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := s.clock.Now().UTC()
	out := RehydratedLedger{
		Ledger:        reliability.NewEvidenceLedger(s.projectID, s.limits),
		LocalToGlobal: make(map[string]string),
		GlobalToLocal: make(map[string]string),
		OmittedCount:  s.omittedCount,
	}

	var candidateIDs []string
	if len(explicitIDs) > 0 {
		for _, id := range explicitIDs {
			if _, ok := s.records[id]; !ok {
				return RehydratedLedger{}, workflow.NewError(workflow.ErrCodeMalformedRef, fmt.Sprintf("forged or unknown evidence id %q", id))
			}
			candidateIDs = append(candidateIDs, id)
		}
	} else {
		for _, id := range s.order {
			rec := s.records[id]
			if len(allowedTaskIDs) == 0 || allowedTaskIDs[rec.TaskID] {
				candidateIDs = append(candidateIDs, id)
			}
		}
	}

	for _, id := range candidateIDs {
		rec := s.records[id]
		if rec.ProjectID != s.projectID {
			return RehydratedLedger{}, workflow.NewError(workflow.ErrCodeCrossProjectRef, fmt.Sprintf("evidence %q crosses project boundary", id))
		}
		if err := rec.VerifyIntegrity(); err != nil {
			return RehydratedLedger{}, err
		}
		if grantChecker != nil {
			if err := grantChecker(ctx, auth, rec, targetConnectorID); err != nil {
				out.DeniedIDs = append(out.DeniedIDs, id)
				out.OmittedCount++
				continue
			}
		}
		if rec.IsStale(now) {
			out.StaleIDs = append(out.StaleIDs, id)
		}
		if rec.Truncated {
			out.TruncatedCount++
		}

		item, err := out.Ledger.Add(reliability.EvidenceInput{
			Kind:                rec.Kind,
			Origin:              rec.Origin,
			Scope:               rec.ProjectID,
			SourceURI:           rec.SourceURI,
			SourcePath:          rec.SourcePath,
			Title:               rec.Title,
			ConnectorID:         rec.ConnectorID,
			ServerID:            rec.ServerID,
			ToolName:            rec.ToolName,
			ToolCallID:          rec.ToolCallID,
			RetrievedAt:         rec.RetrievedAt,
			RetrievedContent:    rec.RetrievedContent,
			ModelVisibleContent: rec.ModelVisibleContent,
		})
		if err != nil {
			out.OmittedCount++
			continue
		}
		out.LocalToGlobal[item.ID] = id
		out.GlobalToLocal[id] = item.ID
	}

	for _, fc := range s.failedCalls {
		out.Ledger.RecordFailedCall(fc)
	}

	sort.Strings(out.StaleIDs)
	sort.Strings(out.DeniedIDs)
	return out, nil
}

// ExportReportSummary returns a bounded report view of evidence.
// Raw evidence content is omitted by default unless includeRawContent is true.
func (s *RunEvidenceStore) ExportReportSummary(includeRawContent bool) []ReportEvidenceSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.clock.Now().UTC()
	out := make([]ReportEvidenceSummary, 0, len(s.order))
	for _, id := range s.order {
		rec := s.records[id]
		item := ReportEvidenceSummary{
			NamespacedID: rec.NamespacedID,
			Kind:         rec.Kind,
			Origin:       rec.Origin,
			SourceURI:    rec.SourceURI,
			SourcePath:   rec.SourcePath,
			ContentHash:  rec.ContentHash,
			RetrievedAt:  rec.RetrievedAt,
			Truncated:    rec.Truncated,
			Stale:        rec.IsStale(now),
		}
		if includeRawContent {
			item.RawContent = rec.ModelVisibleContent
		}
		out = append(out, item)
	}
	return out
}

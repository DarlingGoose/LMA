package artifact_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/artifact"
	"github.com/DarlingGoose/lma/internal/workflow/store"
)

func seedRun(t *testing.T, st *store.MemoryStore, projectID, runID string) {
	t.Helper()
	now := time.Date(2026, 12, 7, 22, 0, 0, 0, time.UTC)
	pol, _ := reliability.PresetPolicy(reliability.ModeFast)
	run := workflow.Run{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               runID,
		Status:           workflow.RunStatusRunning,
		ValidationStatus: workflow.ValidationStatusNotRun,
		SourceCoverage:   workflow.SourceCoverageUnknown,
		Scope: workflow.Scope{
			ProjectID:     projectID,
			PrincipalID:   "user-1",
			PrincipalKind: workflow.PrincipalBrowser,
			StorageMode:   workflow.StorageModeHosted,
		},
		Snapshot: workflow.RunSnapshot{
			Objective:         "Create deliverables",
			ReliabilityPolicy: pol,
			Budget:            workflow.DefaultBudget(),
			CreatedAt:         now,
		},
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, _, err := st.CreateRun(context.Background(), run, nil); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
}

func TestNineMarkdownFilesZipDownloadAndVerify(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	seedRun(t, st, "proj-1", "run-md")
	svc, err := artifact.NewService(st, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Render and stage 9 actual Markdown files: README.md + 8 task files.
	var stagedIDs []string
	expectedContent := make(map[string][]byte)

	readmeBytes, err := artifact.RenderMarkdown("Task Index", []artifact.MarkdownSection{
		{Heading: "Overview", Body: "Eight implementation tasks generated from repository inspection."},
	}, 0)
	if err != nil {
		t.Fatalf("RenderMarkdown README: %v", err)
	}
	artReadme, err := svc.StageArtifact(ctx, "proj-1", "run-md", "t-readme", "att-0", "README.md", "text/markdown", readmeBytes, nil)
	if err != nil {
		t.Fatalf("StageArtifact README: %v", err)
	}
	stagedIDs = append(stagedIDs, artReadme.ID)
	expectedContent["README.md"] = readmeBytes

	for i := 1; i <= 8; i++ {
		fname := fmt.Sprintf("tasks/TASK-%02d.md", i)
		b, err := artifact.RenderMarkdown(fmt.Sprintf("Task %02d", i), []artifact.MarkdownSection{
			{Heading: "Objective", Body: fmt.Sprintf("Implement component %d deterministically.", i)},
			{Heading: "Acceptance", Body: "All unit and race tests pass."},
		}, 0)
		if err != nil {
			t.Fatalf("RenderMarkdown task %d: %v", i, err)
		}
		art, err := svc.StageArtifact(ctx, "proj-1", "run-md", fmt.Sprintf("t-%d", i), "att-1", fname, "text/markdown", b, nil)
		if err != nil {
			t.Fatalf("StageArtifact task %d: %v", i, err)
		}
		stagedIDs = append(stagedIDs, art.ID)
		expectedContent[fname] = b
	}

	// Archive all 9 files deterministically.
	zipArt, manifest, err := svc.ZipAuthorizedArtifacts(ctx, "proj-1", "run-md", "t-zip", "att-zip", "tasks-bundle.zip", stagedIDs, artifact.ArchiveLimits{})
	if err != nil {
		t.Fatalf("ZipAuthorizedArtifacts: %v", err)
	}
	if manifest.EntryCount != 9 {
		t.Fatalf("expected 9 entries in manifest, got %d", manifest.EntryCount)
	}

	// Unpublished ZIP must NOT be downloadable.
	if _, err := svc.DownloadArtifact(ctx, "proj-1", zipArt.ID); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden for unpublished draft download, got %v", err)
	}

	// Publish against DeliverableSpec and download with safe attachment headers.
	spec := &workflow.DeliverableSpec{Name: "tasks-bundle.zip", Required: true, MediaType: "application/zip", SourceTaskID: "t-zip", OutputName: "bundle"}
	if _, err := svc.PublishArtifact(ctx, "proj-1", zipArt.ID, spec, false, nil); err != nil {
		t.Fatalf("PublishArtifact: %v", err)
	}
	dl, err := svc.DownloadArtifact(ctx, "proj-1", zipArt.ID)
	if err != nil {
		t.Fatalf("DownloadArtifact: %v", err)
	}
	if dl.NoSniffHeader != "nosniff" || !strings.Contains(dl.ContentDisposition, `attachment; filename="tasks-bundle.zip"`) {
		t.Fatalf("unexpected download headers: %+v", dl)
	}
	if workflow.ComputeBytesHash(dl.Bytes) != manifest.ArchiveHash {
		t.Fatalf("downloaded ZIP hash mismatch")
	}

	// Reopen downloaded ZIP and verify every single file's content and hash.
	zr, err := zip.NewReader(bytes.NewReader(dl.Bytes), int64(len(dl.Bytes)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	if len(zr.File) != 9 {
		t.Fatalf("expected 9 files in reopened ZIP, got %d", len(zr.File))
	}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		got, _ := io.ReadAll(rc)
		_ = rc.Close()
		want, ok := expectedContent[f.Name]
		if !ok || !bytes.Equal(got, want) {
			t.Fatalf("content mismatch for %s", f.Name)
		}
	}
}

func TestCSVFormulaNeutralizationJSONSchemaAndSecurityRejections(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	seedRun(t, st, "proj-1", "run-data")
	seedRun(t, st, "proj-OTHER", "run-other")
	svc, _ := artifact.NewService(st, nil, nil)

	// 1. CSV formula injection neutralization + schema-validated JSON archive.
	csvBytes, err := artifact.RenderCSV(
		[]string{"metric", "formula"},
		[][]string{{"revenue", "=CMD|' /C calc'!A0"}, {"delta", "+10"}},
		0,
	)
	if err != nil {
		t.Fatalf("RenderCSV: %v", err)
	}
	if !strings.Contains(string(csvBytes), "'=CMD") || !strings.Contains(string(csvBytes), "'+10") {
		t.Fatalf("CSV formula injection was not neutralized: %s", string(csvBytes))
	}
	jsonSchema := json.RawMessage(`{"type":"object","required":["total"],"properties":{"total":{"type":"integer"}}}`)
	jsonBytes, err := artifact.RenderJSON(map[string]any{"total": 42}, jsonSchema, 0)
	if err != nil {
		t.Fatalf("RenderJSON: %v", err)
	}
	aCSV, _ := svc.StageArtifact(ctx, "proj-1", "run-data", "t1", "att1", "metrics.csv", "text/csv", csvBytes, nil)
	aJSON, _ := svc.StageArtifact(ctx, "proj-1", "run-data", "t2", "att2", "summary.json", "application/json", jsonBytes, nil)
	_, man, err := svc.ZipAuthorizedArtifacts(ctx, "proj-1", "run-data", "t3", "att3", "report.zip", []string{aCSV.ID, aJSON.ID}, artifact.ArchiveLimits{})
	if err != nil || man.EntryCount != 2 {
		t.Fatalf("expected valid 2-entry CSV/JSON archive, got man=%+v err=%v", man, err)
	}

	// 2. Reject cross-project artifact in ZIP.
	otherArt, _ := svc.StageArtifact(ctx, "proj-OTHER", "run-other", "t1", "att1", "secret.txt", "text/plain", []byte("secret"), nil)
	if _, _, err := svc.ZipAuthorizedArtifacts(ctx, "proj-1", "run-data", "t4", "att4", "bad.zip", []string{otherArt.ID}, artifact.ArchiveLimits{}); workflow.CodeOf(err) != workflow.ErrCodeCrossProjectRef {
		t.Fatalf("expected cross_project_ref, got %v", err)
	}

	// 3. Reject missing artifact ref.
	if _, _, err := svc.ZipAuthorizedArtifacts(ctx, "proj-1", "run-data", "t4", "att4", "bad.zip", []string{"art-does-not-exist"}, artifact.ArchiveLimits{}); workflow.CodeOf(err) != workflow.ErrCodeNotFound {
		t.Fatalf("expected not_found, got %v", err)
	}

	// 4. Reject traversal, case-colliding duplicate names, reserved names, unsupported MIME, wrong deliverable MIME, and cancellation.
	if _, _, err := artifact.CreateZIP(ctx, []artifact.ArchiveEntry{{Path: "../escape.txt", Content: []byte("x")}}, artifact.ArchiveLimits{}); workflow.CodeOf(err) != workflow.ErrCodeMalformedRef {
		t.Fatalf("expected malformed_ref for traversal, got %v", err)
	}
	if _, _, err := artifact.CreateZIP(ctx, []artifact.ArchiveEntry{
		{Path: "README.md", Content: []byte("a")},
		{Path: "readme.md", Content: []byte("b")},
	}, artifact.ArchiveLimits{}); workflow.CodeOf(err) != workflow.ErrCodeConflict {
		t.Fatalf("expected conflict for case-colliding duplicate names, got %v", err)
	}
	if _, _, err := artifact.CreateZIP(ctx, []artifact.ArchiveEntry{{Path: "CON.txt", Content: []byte("x")}}, artifact.ArchiveLimits{}); workflow.CodeOf(err) != workflow.ErrCodeMalformedRef {
		t.Fatalf("expected malformed_ref for reserved Windows name, got %v", err)
	}
	if _, err := svc.StageArtifact(ctx, "proj-1", "run-data", "t5", "att5", "xss.html", "text/html", []byte("<script>alert(1)</script>"), nil); workflow.CodeOf(err) != workflow.ErrCodeInvalidContract {
		t.Fatalf("expected invalid_contract for unsupported HTML media type, got %v", err)
	}
	if _, err := svc.PublishArtifact(ctx, "proj-1", aCSV.ID, &workflow.DeliverableSpec{Name: "metrics.csv", MediaType: "application/json"}, false, nil); workflow.CodeOf(err) != workflow.ErrCodeValidationFailed {
		t.Fatalf("expected validation_failed for wrong deliverable MIME, got %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := artifact.CreateZIP(cctx, []artifact.ArchiveEntry{{Path: "a.txt", Content: []byte("x")}}, artifact.ArchiveLimits{}); err == nil {
		t.Fatalf("expected error on canceled ZIP creation")
	}
}

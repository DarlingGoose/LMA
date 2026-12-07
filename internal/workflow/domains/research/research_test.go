package research_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/domains/research"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/DarlingGoose/lma/internal/workflow/template"
)

type fixtureFetcher struct{}

func (fixtureFetcher) Fetch(_ context.Context, rawURL string) (string, reliability.EvidenceKind, []byte, error) {
	switch rawURL {
	case "https://docs.example.org/primary":
		return "Primary Study", reliability.EvidenceKindFetchedDocument, []byte("Measured throughput: 120 req/s. Note: secondary source was unavailable."), nil
	default:
		return "", "", nil, errors.New("503 upstream unavailable")
	}
}

type genericModel struct{}

func (genericModel) RunModel(_ context.Context, _ reliability.AuthContext, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	if rawStats, ok := req.ResolvedInputs["stats"]; ok {
		var res research.AnalysisResult
		_ = json.Unmarshal(rawStats, &res)
		md := fmt.Sprintf("# Dataset Report\n\nUnit: %s\nGroups analyzed: %d\n\n```csv\n%s```\n", res.Unit, len(res.Groups), res.SummaryCSV)
		return workflow.ModelCallResult{MediaType: "text/markdown", Payload: []byte(md)}, nil
	}
	return workflow.ModelCallResult{
		MediaType: "text/markdown",
		Payload:   []byte("# Research Report\n\nPrimary source reports 120 req/s. Secondary source was unavailable and is explicitly omitted.\n"),
	}, nil
}

func TestTwoNonRepoFixturesRunOnSameGenericEngine(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 23, 50, 0, 0, time.UTC)
	scope := workflow.Scope{
		ProjectID:     "proj-1",
		PrincipalID:   "user-1",
		PrincipalKind: workflow.PrincipalBrowser,
		StorageMode:   workflow.StorageModeHosted,
	}

	fetcher := &research.SafeFetcher{
		Inner:          fixtureFetcher{},
		AllowedDomains: []string{"docs.example.org"},
	}
	reg := capability.NewRegistry(capability.RegistryOptions{})
	if err := research.RegisterCapabilities(reg, fetcher); err != nil {
		t.Fatalf("RegisterCapabilities: %v", err)
	}

	// Fixture 1: Cited research report with optional unavailable source.
	t.Run("research_report_with_failed_optional_source", func(t *testing.T) {
		st := store.NewMemoryStore()
		tpl := research.ResearchReportTemplate()
		plan, _, err := template.CompileToPlan(ctx, nil, scope, "run-res-1", tpl, nil, reg, engine.DefaultDAGLimits(), now)
		if err != nil {
			t.Fatalf("CompileToPlan: %v", err)
		}
		pol, _ := reliability.PresetPolicy(reliability.ModeFast)
		run := workflow.Run{
			SchemaVersion: workflow.SchemaVersion, ID: "run-res-1", Status: workflow.RunStatusCreated,
			ValidationStatus: workflow.ValidationStatusNotRun, SourceCoverage: workflow.SourceCoverageUnknown,
			Scope: scope,
			Snapshot: workflow.RunSnapshot{
				Objective: "Write cited research report", Deliverables: plan.Deliverables,
				ReliabilityPolicy: pol, Budget: workflow.DefaultBudget(), CreatedAt: now,
			},
			Version: 1, CreatedAt: now, UpdatedAt: now,
		}
		_, _, _ = st.CreateRun(ctx, run, &plan)
		exec, _ := engine.NewExecutor(engine.ExecutorConfig{Store: st, Catalog: reg, Capabilities: reg, Models: genericModel{}})
		finalRun, err := exec.ExecuteRun(ctx, nil, "proj-1", run.ID)
		if err != nil || finalRun.Status != workflow.RunStatusCompleted {
			t.Fatalf("expected completed research run, got status=%s err=%v", finalRun.Status, err)
		}
		out := finalRun.DeliverableOutputs["research_report.md"]
		_, data, _ := st.ReadPayload(ctx, "proj-1", out.PayloadID, false)
		if !strings.Contains(string(data), "120 req/s") {
			t.Fatalf("unexpected research report: %s", string(data))
		}
	})

	// Fixture 2: Deterministic CSV dataset report + numeric hallucination guard.
	t.Run("deterministic_csv_dataset_report_and_numeric_hallucination_guard", func(t *testing.T) {
		csvData := "region,revenue\nwest,100.5\nwest,199.5\nwest,NaN\neast,50\neast,\n"
		res, err := research.AnalyzeCSV([]byte(csvData), research.AnalysisRequest{
			ValueColumn: "revenue", GroupColumn: "region", Unit: "USD",
		})
		if err != nil {
			t.Fatalf("AnalyzeCSV: %v", err)
		}
		if len(res.Groups) != 2 {
			t.Fatalf("expected 2 groups, got %d", len(res.Groups))
		}
		// east: sum=50 (1 missing), west: sum=300 (1 missing NaN)
		if err := research.ValidateNumericClaims(map[string]float64{"east": 50.0, "west": 300.0}, res, 1e-3); err != nil {
			t.Fatalf("exact numeric claims should pass: %v", err)
		}
		if err := research.ValidateNumericClaims(map[string]float64{"west": 999.0}, res, 1e-3); workflow.CodeOf(err) != workflow.ErrCodeValidationFailed {
			t.Fatalf("numeric hallucination must be rejected, got %v", err)
		}

		// Execute full dataset report template on same generic engine.
		st := store.NewMemoryStore()
		csvJSON, _ := json.Marshal(csvData)
		// Pass raw CSV as tool args via template
		tpl := research.DatasetReportTemplate(csvJSON)
		tpl.Tasks[0].Arguments = json.RawMessage(`{"value_column":"revenue","group_column":"region","unit":"USD","csv":"region,revenue\nwest,100.5\nwest,199.5\neast,50\n"}`)
		tpl.Tasks[0].Inputs = nil
		plan, _, err := template.CompileToPlan(ctx, nil, scope, "run-data-1", tpl, nil, reg, engine.DefaultDAGLimits(), now)
		if err != nil {
			t.Fatalf("CompileToPlan dataset: %v", err)
		}
		pol, _ := reliability.PresetPolicy(reliability.ModeFast)
		run := workflow.Run{
			SchemaVersion: workflow.SchemaVersion, ID: "run-data-1", Status: workflow.RunStatusCreated,
			ValidationStatus: workflow.ValidationStatusNotRun, SourceCoverage: workflow.SourceCoverageUnknown,
			Scope: scope,
			Snapshot: workflow.RunSnapshot{
				Objective: "Analyze CSV revenue dataset", Deliverables: plan.Deliverables,
				ReliabilityPolicy: pol, Budget: workflow.DefaultBudget(), CreatedAt: now,
			},
			Version: 1, CreatedAt: now, UpdatedAt: now,
		}
		_, _, _ = st.CreateRun(ctx, run, &plan)
		exec, _ := engine.NewExecutor(engine.ExecutorConfig{Store: st, Catalog: reg, Capabilities: reg, Models: genericModel{}})
		finalRun, err := exec.ExecuteRun(ctx, nil, "proj-1", run.ID)
		if err != nil || finalRun.Status != workflow.RunStatusCompleted {
			t.Fatalf("expected completed dataset run, got status=%s err=%v", finalRun.Status, err)
		}
	})

	// Security checks: SSRF blocked, malicious script/binary document rejected.
	t.Run("ssrf_and_malicious_document_rejected", func(t *testing.T) {
		if _, err := fetcher.Fetch(ctx, "http://169.254.169.254/latest/meta-data"); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected SSRF forbidden, got %v", err)
		}
		if _, err := research.ExtractDocument("text/markdown", []byte("# Doc\n<script>alert(1)</script>")); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
			t.Fatalf("expected active script rejection, got %v", err)
		}
		if _, err := research.ExtractDocument("text/plain", []byte{0x00, 0xff, 0xfe}); workflow.CodeOf(err) != workflow.ErrCodeValidationFailed {
			t.Fatalf("expected binary/garbled rejection, got %v", err)
		}
	})
}

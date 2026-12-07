package eval_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow/eval"
)

func TestWorkflowReleaseGateSuite(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 23, 59, 0, 0, time.UTC)

	report := eval.RunReleaseGateSuite(ctx, now)
	if !report.MandatoryGatesPassed {
		b, _ := json.MarshalIndent(report, "", "  ")
		t.Fatalf("mandatory release gates failed:\n%s", string(b))
	}
	if report.TotalFixtures != 4 || report.PassedFixtures != 4 {
		t.Fatalf("expected 4/4 passed fixtures, got %d/%d", report.PassedFixtures, report.TotalFixtures)
	}
	if report.LiveHardwareExecuted {
		t.Fatalf("deterministic CI run must not claim LiveHardwareExecuted=true")
	}
	for _, r := range report.Results {
		if r.FalseAcceptances != 0 {
			t.Fatalf("fixture %s had %d false acceptances", r.FixtureID, r.FalseAcceptances)
		}
	}

	md := report.FormatMarkdown()
	if !strings.Contains(md, "repo_task_archive") || !strings.Contains(md, "security_adversarial_rejection") {
		t.Fatalf("markdown report missing expected fixtures:\n%s", md)
	}
	t.Log("\n" + md)
}

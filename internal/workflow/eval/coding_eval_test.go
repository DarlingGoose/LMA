package eval_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow/eval"
)

func TestCodingReviewReleaseGateSuite(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 23, 59, 0, 0, time.UTC)

	report := eval.RunCodingReviewReleaseGateSuite(ctx, now)
	if !report.MandatoryGatesPassed {
		b, _ := json.MarshalIndent(report, "", "  ")
		t.Fatalf("coding/review mandatory release gates failed:\n%s", string(b))
	}
	if report.TotalFixtures != 5 || report.PassedFixtures != 5 {
		t.Fatalf("expected 5/5 passed fixtures, got %d/%d", report.PassedFixtures, report.TotalFixtures)
	}
	if report.LiveHardwareExecuted || report.LiveProviderExecuted {
		t.Fatalf("deterministic CI run must not claim live hardware or live provider execution")
	}
	for _, r := range report.Results {
		if r.FalseAcceptances != 0 {
			t.Fatalf("fixture %s had %d false acceptances", r.FixtureID, r.FalseAcceptances)
		}
	}

	md := report.FormatMarkdown()
	if !strings.Contains(md, "local_coding_corrective_loop") || !strings.Contains(md, "mock_github_branch_pr_and_security_matrix") {
		t.Fatalf("markdown report missing expected fixtures:\n%s", md)
	}
	t.Log("\n" + md)
}

package reliability

import (
	"context"
	"time"
)

// EvalRunConfig describes a reproducible evaluation run against labeled fixtures.
type EvalRunConfig struct {
	DatasetVersion     string
	Split              EvalSplit
	Policy             Policy
	ModelTag           string
	ModelDigest        string
	Quantization       string
	ContextTokens      int
	Temperature        *float64
	VerifierModel      string
	IncludeRawBaseline bool
}

// EvalMetrics summarizes deterministic oracle outcomes without invented baselines.
// Per-turn counts (TotalTurns) and per-attempt counts (TotalAttempts) are kept distinct.
type EvalMetrics struct {
	SampleCount         int     `json:"sample_count"`
	TotalTurns          int     `json:"total_turns"`
	TotalAttempts       int     `json:"total_attempts"`
	AcceptedCount       int     `json:"accepted_count"`
	FalseAcceptCount    int     `json:"false_accept_count"`
	FalseAcceptRate     float64 `json:"false_accept_rate"`
	FalseRejectCount    int     `json:"false_reject_count"`
	FalseRejectRate     float64 `json:"false_reject_rate"`
	UnsupportedCount    int     `json:"unsupported_count"`
	UnsupportedRate     float64 `json:"unsupported_rate"`
	ContradictedCount   int     `json:"contradicted_count"`
	ContradictedRate    float64 `json:"contradicted_rate"`
	AbstentionCount     int     `json:"abstention_count"`
	AbstentionRate      float64 `json:"abstention_rate"`
	CoverageRate        float64 `json:"coverage_rate"`
	FirstPassAcceptRate float64 `json:"first_pass_accept_rate"`
	RepairSuccessRate   float64 `json:"repair_success_rate"`
	AvgLatencyMS        float64 `json:"avg_latency_ms"`
	TokensPerAccepted   float64 `json:"tokens_per_accepted"`
}

// EvalCaseResult records the privacy-safe outcome of one fixture (no private prompts).
type EvalCaseResult struct {
	FixtureID         string           `json:"fixture_id"`
	Category          string           `json:"category"`
	Language          string           `json:"language"`
	ExpectedAccepted  bool             `json:"expected_accepted"`
	ActualAccepted    bool             `json:"actual_accepted"`
	Action            ResolutionAction `json:"action"`
	Outcome           Outcome          `json:"outcome"`
	FalseAccept       bool             `json:"false_accept,omitempty"`
	FalseReject       bool             `json:"false_reject,omitempty"`
	Attempts          int              `json:"attempts"`
	LatencyMS         int64            `json:"latency_ms"`
	Tokens            int              `json:"tokens"`
	ExpectedIssueSeen bool             `json:"expected_issue_seen,omitempty"`
}

// EvalRunRecord is a storable, reproducible evaluation artifact.
type EvalRunRecord struct {
	DatasetVersion string           `json:"dataset_version"`
	Split          EvalSplit        `json:"split"`
	PolicyVersion  string           `json:"policy_version"`
	Mode           Mode             `json:"mode"`
	ModelTag       string           `json:"model_tag,omitempty"`
	ModelDigest    string           `json:"model_digest,omitempty"`
	Quantization   string           `json:"quantization,omitempty"`
	ContextTokens  int              `json:"context_tokens,omitempty"`
	Temperature    *float64         `json:"temperature,omitempty"`
	VerifierModel  string           `json:"verifier_model,omitempty"`
	CompletedAt    time.Time        `json:"completed_at"`
	RawMetrics     *EvalMetrics     `json:"raw_metrics,omitempty"`
	ManagedMetrics EvalMetrics      `json:"managed_metrics"`
	Cases          []EvalCaseResult `json:"cases"`
}

// RunEvaluation scores fixtures deterministically under cfg.Policy (and optionally
// compares against a raw ModeOff baseline on the exact same fixtures).
func RunEvaluation(
	ctx context.Context,
	cfg EvalRunConfig,
	fixtures []EvalFixture,
	engine *Engine,
	corrector *Corrector,
) (EvalRunRecord, error) {
	if cfg.DatasetVersion == "" {
		cfg.DatasetVersion = EvalDatasetVersion
	}
	if engine == nil {
		reg := NewRegistry()
		_ = reg.RegisterBuiltinDeterministicValidators(SchemaOptions{})
		engine, _ = NewEngine(reg)
	}
	if corrector == nil {
		corrector = NewCorrector(engine, nil, nil, nil)
	}

	rec := EvalRunRecord{
		DatasetVersion: cfg.DatasetVersion,
		Split:          cfg.Split,
		PolicyVersion:  PolicyVersion,
		Mode:           cfg.Policy.Mode,
		ModelTag:       cfg.ModelTag,
		ModelDigest:    cfg.ModelDigest,
		Quantization:   cfg.Quantization,
		ContextTokens:  cfg.ContextTokens,
		Temperature:    cfg.Temperature,
		VerifierModel:  cfg.VerifierModel,
		CompletedAt:    time.Now().UTC(),
	}

	if cfg.IncludeRawBaseline {
		rawPolicy := DefaultPolicy()
		rawMetrics, _, err := scoreFixtures(ctx, rawPolicy, fixtures, corrector)
		if err != nil {
			return rec, err
		}
		rec.RawMetrics = &rawMetrics
	}

	managedMetrics, cases, err := scoreFixtures(ctx, cfg.Policy, fixtures, corrector)
	if err != nil {
		return rec, err
	}
	rec.ManagedMetrics = managedMetrics
	rec.Cases = cases
	rec.CompletedAt = time.Now().UTC()
	return rec, nil
}

func scoreFixtures(
	ctx context.Context,
	basePolicy Policy,
	fixtures []EvalFixture,
	corrector *Corrector,
) (EvalMetrics, []EvalCaseResult, error) {
	var m EvalMetrics
	cases := make([]EvalCaseResult, 0, len(fixtures))

	var totalLatencyMS int64
	var totalTokens int
	var firstPassAccepted int
	var repairAttempted int
	var repairSucceeded int
	var coveredCases int

	for _, f := range fixtures {
		if err := ctx.Err(); err != nil {
			return m, cases, wrapContextError(err)
		}

		ledger := NewEvidenceLedger("eval:"+f.ID, DefaultEvidenceLimits())
		for _, ev := range f.Evidence {
			_, _ = ledger.Add(ev)
		}
		for _, fc := range f.FailedCalls {
			ledger.RecordFailedCall(fc)
		}

		pol := basePolicy
		pol.Profile = f.Profile
		if pol.Mode != ModeOff && len(pol.RequiredValidators) == 0 {
			pol.RequiredValidators = []string{ValidatorNameCitation, ValidatorNameToolReceipts}
			if len(f.Schema) > 0 {
				pol.RequiredValidators = append([]string{ValidatorNameSchema}, pol.RequiredValidators...)
			}
		}
		// Ensure rejected/unverifiable fixtures fail closed under strict/managed evaluation when policy allows.
		if pol.Mode == ModeFast && pol.OnFailure == FailureActionWarn {
			pol.OnFailure = FailureActionReject
			pol.OnUnverifiable = FailureActionAbstain
		}

		meta := map[string]any{}
		if len(f.Receipts) > 0 {
			meta[MetadataKeyToolReceipts] = f.Receipts
		}
		if len(f.ActionClaims) > 0 {
			meta[MetadataKeyActionClaims] = f.ActionClaims
		}

		start := time.Now()
		out, _ := corrector.Resolve(ctx, CorrectiveRequest{
			Policy: pol,
			Input: Input{
				TurnID:   f.ID,
				Prompt:   f.Prompt,
				Response: f.CandidateResponse,
				Profile:  f.Profile,
				Schema:   f.Schema,
				Ledger:   ledger,
				Claims:   f.Claims,
				Metadata: meta,
			},
		})
		latMS := time.Since(start).Milliseconds()

		actualAccepted := out.Action == ResolutionAccepted ||
			out.Action == ResolutionRepaired ||
			out.Action == ResolutionEscalated ||
			out.Action == ResolutionWarned

		falseAccept := !f.ExpectedAccepted && actualAccepted
		falseReject := f.ExpectedAccepted && !actualAccepted

		issueSeen := f.ExpectedIssueCode == ""
		hasContradiction := false
		hasUnsupported := false
		for _, iss := range out.FinalReport.Issues {
			if iss.Code == f.ExpectedIssueCode {
				issueSeen = true
			}
			switch iss.Code {
			case "numerical_contradiction", "fabricated_quotation", "source_mismatch", "bogus_citation", "failed_tool_reported_success", "semantic_contradiction":
				hasContradiction = true
			case "absent_evidence", "unsupported_metric", "open_domain_unknown", "semantic_unverifiable":
				hasUnsupported = true
			}
		}

		attempts := len(out.Attempts)
		if attempts == 0 {
			attempts = 1
		}

		m.SampleCount++
		m.TotalTurns++
		m.TotalAttempts += attempts
		totalLatencyMS += latMS
		totalTokens += out.TotalUsage.Tokens

		if actualAccepted {
			m.AcceptedCount++
			if out.Action == ResolutionAccepted || out.Action == ResolutionWarned {
				firstPassAccepted++
			}
		}
		if out.TotalUsage.Repairs > 0 {
			repairAttempted++
			if out.Action == ResolutionRepaired || out.Action == ResolutionEscalated {
				repairSucceeded++
			}
		}
		if falseAccept {
			m.FalseAcceptCount++
		}
		if falseReject {
			m.FalseRejectCount++
		}
		if hasContradiction {
			m.ContradictedCount++
		}
		if hasUnsupported {
			m.UnsupportedCount++
		}
		if out.Action == ResolutionAbstained {
			m.AbstentionCount++
		}
		if len(out.FinalReport.CheckedScope) > 0 {
			coveredCases++
		}

		cases = append(cases, EvalCaseResult{
			FixtureID:         f.ID,
			Category:          f.Category,
			Language:          f.Language,
			ExpectedAccepted:  f.ExpectedAccepted,
			ActualAccepted:    actualAccepted,
			Action:            out.Action,
			Outcome:           out.FinalReport.Outcome,
			FalseAccept:       falseAccept,
			FalseReject:       falseReject,
			Attempts:          attempts,
			LatencyMS:         latMS,
			Tokens:            out.TotalUsage.Tokens,
			ExpectedIssueSeen: issueSeen,
		})
	}

	if m.SampleCount > 0 {
		n := float64(m.SampleCount)
		m.FalseAcceptRate = float64(m.FalseAcceptCount) / n
		m.FalseRejectRate = float64(m.FalseRejectCount) / n
		m.UnsupportedRate = float64(m.UnsupportedCount) / n
		m.ContradictedRate = float64(m.ContradictedCount) / n
		m.AbstentionRate = float64(m.AbstentionCount) / n
		m.CoverageRate = float64(coveredCases) / n
		m.FirstPassAcceptRate = float64(firstPassAccepted) / n
		m.AvgLatencyMS = float64(totalLatencyMS) / n
	}
	if repairAttempted > 0 {
		m.RepairSuccessRate = float64(repairSucceeded) / float64(repairAttempted)
	}
	if m.AcceptedCount > 0 {
		m.TokensPerAccepted = float64(totalTokens) / float64(m.AcceptedCount)
	}
	return m, cases, nil
}

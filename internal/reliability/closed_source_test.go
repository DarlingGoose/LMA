package reliability

import (
	"context"
	"testing"
)

type fixedVerdictVerifier struct{ verdict ClaimVerdict }

func (f fixedVerdictVerifier) Verify(_ context.Context, _ ValidatorContext, req SemanticRequest) (SemanticResult, error) {
	return SemanticResult{CheckedClaims: 1, Verdicts: []ClaimVerification{{ClaimID: req.Claims[0].ID, Verdict: f.verdict}}}, nil
}

func TestUnsupportedClosedSourceDiffersFromOpenUnknown(t *testing.T) {
	for _, tc := range []struct { prompt string; want CheckStatus }{
		{"Summarize this reference", StatusFailed},
		{"What is the external truth?", StatusUnverifiable},
	} {
		validator := NewSemanticValidator(fixedVerdictVerifier{verdict: VerdictUnsupported}, nil, nil)
		result, err := validator.Validate(context.Background(), ValidatorContext{Policy: Policy{Profile: ProfileGeneral}}, Input{Prompt: tc.prompt, Response: "Alpha has 64 GB.", Claims: []Claim{{ID: "cl-1", Text: "Alpha has 64 GB."}}, Evidence: []EvidenceItem{{ID: "ev-1", Kind: EvidenceKindUserReference, Content: "Alpha has 16 GB."}}})
		if err != nil || result.Status != tc.want { t.Fatalf("%q: status=%s err=%v issues=%+v", tc.prompt, result.Status, err, result.Issues) }
	}
}

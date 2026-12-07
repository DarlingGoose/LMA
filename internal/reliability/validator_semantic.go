package reliability

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// CriticOptions bounds batching and prompt sizes for LLMCriticVerifier.
type CriticOptions struct {
	MaxClaimsPerBatch int
	MaxTotalClaims    int
	MaxPromptBytes    int
	MaxEvidenceBytes  int
	MaxResponseTokens int
	Temperature       *float64
}

func (o CriticOptions) withDefaults() CriticOptions {
	if o.MaxClaimsPerBatch <= 0 {
		o.MaxClaimsPerBatch = 8
	}
	if o.MaxTotalClaims <= 0 {
		o.MaxTotalClaims = 32
	}
	if o.MaxPromptBytes <= 0 {
		o.MaxPromptBytes = 2048
	}
	if o.MaxEvidenceBytes <= 0 {
		o.MaxEvidenceBytes = 12 * 1024
	}
	if o.MaxResponseTokens <= 0 {
		o.MaxResponseTokens = 1024
	}
	if o.Temperature == nil {
		zero := 0.0
		o.Temperature = &zero
	}
	return o
}

// LLMCriticVerifier performs bounded, tool-free semantic claim verification
// using an injected authorized ModelResolver and ModelExecutor.
type LLMCriticVerifier struct {
	Options CriticOptions
}

// NewLLMCriticVerifier constructs an LLMCriticVerifier with conservative defaults.
func NewLLMCriticVerifier(opts CriticOptions) *LLMCriticVerifier {
	return &LLMCriticVerifier{Options: opts.withDefaults()}
}

// Verify evaluates bounded batches of claims against untrusted evidence.
// Open-domain claims with no evidence (for non-creative profiles) report unknown
// without invoking an LLM so model agreement is never mistaken for proof.
func (v *LLMCriticVerifier) Verify(ctx context.Context, vctx ValidatorContext, req SemanticRequest) (SemanticResult, error) {
	opts := v.Options.withDefaults()
	result := SemanticResult{
		PromptVersion: SemanticPromptVersion,
		Profile:       req.Profile,
	}

	if err := ctx.Err(); err != nil {
		return result, wrapContextError(err)
	}
	if len(req.Claims) == 0 {
		result.CoverageLimitations = append(result.CoverageLimitations, "no_claims_to_verify")
		return result, nil
	}

	// For open-domain claims with no evidence (outside creative instruction compliance),
	// report unknown instead of mistaking model agreement for factual proof.
	// SubstantiveEvaluation remains false because zero critic model calls ran.
	if len(req.Evidence) == 0 && req.Profile != ProfileCreative {
		result.SubstantiveEvaluation = false
		result.EvaluatedClaims = 0
		result.CoverageLimitations = append(result.CoverageLimitations, "no_evidence_for_open_domain_claims")
		for _, cl := range req.Claims {
			result.Verdicts = append(result.Verdicts, ClaimVerification{
				ClaimID: cl.ID,
				Verdict: VerdictUnknown,
				Reason:  "no evidence provided for open-domain claim",
			})
			result.CheckedClaims++
		}
		return result, nil
	}

	if vctx.Executor == nil || vctx.Resolver == nil {
		return result, NewError(ErrCodeModelUnavailable, "semantic verifier requires configured model resolver and executor")
	}

	// Enforce cross-device privacy opt-in from both policy and AuthContext.
	allowCrossDevice := vctx.Policy.AllowCrossDeviceTransfer && vctx.Auth != nil && vctx.Auth.AllowCrossDevice()

	resolved, err := vctx.Resolver.Resolve(ctx, vctx.Auth, ModelResolveRequest{
		Role:                   RoleVerification,
		AvoidModel:             &req.GeneratorModel,
		RequireIndependent:     vctx.Policy.RequireIndependentVerifier,
		AllowCrossDevice:       allowCrossDevice,
		AllowSameModelFallback: vctx.Policy.AllowSameModelFallback,
	})
	if err != nil {
		return result, err
	}
	if resolved.CrossDevice && !allowCrossDevice {
		return result, NewError(ErrCodeCrossDeviceDenied, "cross-device verification transfer is not permitted")
	}

	independent := isIndependentModel(req.GeneratorModel, resolved)
	if vctx.Policy.RequireIndependentVerifier && !independent {
		return result, NewError(ErrCodeModelUnavailable, "independent verifier model required by policy but unavailable")
	}

	result.ModelUsed = resolved.Model
	result.Independent = independent
	if !independent {
		result.CoverageLimitations = append(result.CoverageLimitations, "self_check_verifier")
	}

	// Cap total claims to preserve context and budget bounds.
	claimsToCheck := req.Claims
	if len(claimsToCheck) > opts.MaxTotalClaims {
		result.OmittedClaims = len(claimsToCheck) - opts.MaxTotalClaims
		claimsToCheck = claimsToCheck[:opts.MaxTotalClaims]
		result.CoverageLimitations = append(result.CoverageLimitations, fmt.Sprintf("claims_truncated_omitted:%d", result.OmittedClaims))
	}

	for start := 0; start < len(claimsToCheck); start += opts.MaxClaimsPerBatch {
		if err := ctx.Err(); err != nil {
			return result, wrapContextError(err)
		}
		end := min(start+opts.MaxClaimsPerBatch, len(claimsToCheck))
		batch := claimsToCheck[start:end]

		if vctx.Budget != nil {
			if err := vctx.Budget.CheckDuration(); err != nil {
				result.OmittedClaims += len(claimsToCheck) - start
				return result, err
			}
			if err := vctx.Budget.ConsumeModelCalls(1); err != nil {
				result.OmittedClaims += len(claimsToCheck) - start
				return result, err
			}
		}

		batchReq := req
		batchReq.Claims = batch
		sysPrompt, userPrompt, visibleEvidence := buildSemanticPromptWithManifest(batchReq, opts.MaxPromptBytes, opts.MaxEvidenceBytes)
		result.VisibleEvidence += len(visibleEvidence)
		if omittedEv := len(req.Evidence) - len(visibleEvidence); omittedEv > 0 {
			result.CoverageLimitations = appendUniqueString(result.CoverageLimitations, fmt.Sprintf("omitted_evidence:%d", omittedEv))
		}

		result.Usage.ModelCalls++
		resp, err := vctx.Executor.Execute(ctx, vctx.Auth, ModelRequest{
			Role:               RoleVerification,
			Target:             resolved.Model,
			SystemPrompt:       sysPrompt,
			Prompt:             userPrompt,
			MaxTokens:          opts.MaxResponseTokens,
			Temperature:        opts.Temperature,
			JSONSchema:         SemanticVerifierOutputSchema,
			AllowTools:         false, // Strictly no tools or side effects during verification.
			RequireIndependent: vctx.Policy.RequireIndependentVerifier,
			Grant:              resolved.Grant,
		})
		if err != nil {
			return result, err
		}

		tokens := resp.TotalTokens()
		if tokens > 0 {
			result.Usage.Tokens += tokens
			if vctx.Budget != nil {
				if err := vctx.Budget.ConsumeTokens(tokens); err != nil {
					return result, err
				}
			}
		} else {
			result.CoverageLimitations = appendUniqueString(result.CoverageLimitations, "unknown_token_usage")
		}
		if resp.Model.Model != "" {
			result.ModelUsed = resp.Model
		}

		batchVerdicts, batchLimitations := parseAndValidateCriticOutput(resp.Content, batch, visibleEvidence)
		result.Verdicts = append(result.Verdicts, batchVerdicts...)
		result.CheckedClaims += len(batch)
		result.EvaluatedClaims += len(batch)
		result.SubstantiveEvaluation = true
		for _, lim := range batchLimitations {
			result.CoverageLimitations = appendUniqueString(result.CoverageLimitations, lim)
		}
	}

	return result, nil
}

type rawCriticOutput struct {
	Verdicts []ClaimVerification `json:"verdicts"`
}

func parseAndValidateCriticOutput(raw string, batch []Claim, evidenceIndex map[string]EvidenceItem) ([]ClaimVerification, []string) {
	var limitations []string

	schemaCheck, err := ValidateJSONAgainstSchema(SemanticVerifierOutputSchema, []byte(raw), SchemaOptions{})
	if err != nil || schemaCheck.Status != StatusPassed {
		limitations = append(limitations, "malformed_verifier_output")
		return markBatchUnverifiable(batch, "verifier returned malformed or schema-invalid output"), limitations
	}

	var parsed rawCriticOutput
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		limitations = append(limitations, "malformed_verifier_output")
		return markBatchUnverifiable(batch, "failed to decode verifier JSON"), limitations
	}

	byClaimID := make(map[string]ClaimVerification, len(parsed.Verdicts))
	expected := make(map[string]bool, len(batch))
	unknownClaim := false
	for _, cl := range batch {
		expected[cl.ID] = true
	}
	for _, v := range parsed.Verdicts {
		id := strings.TrimSpace(v.ClaimID)
		if id == "" {
			continue
		}
		if !expected[id] {
			limitations = appendUniqueString(limitations, "verifier_returned_unknown_claim")
			unknownClaim = true
			continue
		}
		if _, dup := byClaimID[id]; dup {
			// Conflicting duplicate verdict for the same claim -> unverifiable.
			byClaimID[id] = ClaimVerification{
				ClaimID: id,
				Verdict: VerdictUnverifiable,
				Reason:  "verifier returned duplicate verdicts for claim",
			}
			limitations = appendUniqueString(limitations, "duplicate_verifier_verdict")
			continue
		}
		byClaimID[id] = v
	}
	if unknownClaim {
		return markBatchUnverifiable(batch, "verifier returned an unknown claim ID"), limitations
	}

	out := make([]ClaimVerification, 0, len(batch))
	for _, cl := range batch {
		v, ok := byClaimID[cl.ID]
		if !ok || !v.Verdict.Valid() {
			limitations = appendUniqueString(limitations, "incomplete_verifier_verdicts")
			out = append(out, ClaimVerification{
				ClaimID: cl.ID,
				Verdict: VerdictUnverifiable,
				Reason:  "verifier omitted or returned invalid verdict for claim",
			})
			continue
		}

		badRef := false
		refs := make(map[string]bool, len(v.EvidenceIDs))
		for _, evID := range v.EvidenceIDs {
			if _, exists := evidenceIndex[evID]; !exists {
				badRef = true
			}
			refs[evID] = true
		}
		if v.Verdict == VerdictSupported || v.Verdict == VerdictContradicted {
			if len(v.EvidenceIDs) == 0 || len(v.Excerpts) == 0 {
				badRef = true
			}
		}
		for _, ex := range v.Excerpts {
			ev, exists := evidenceIndex[ex.EvidenceID]
			if !exists || !refs[ex.EvidenceID] || strings.TrimSpace(ex.Excerpt) == "" || !strings.Contains(ev.Content, ex.Excerpt) {
				badRef = true
			}
			if (ev.Kind == EvidenceKindUserAssertion || ev.Kind == EvidenceKindMemory || ev.Origin == OriginMemory) && v.Verdict == VerdictSupported {
				badRef = true
			}
		}
		if badRef {
			limitations = appendUniqueString(limitations, "verifier_cited_invisible_or_invalid_evidence")
			v.Verdict = VerdictUnverifiable
			v.Reason = "verifier cited evidence or an excerpt absent from its visible batch"
		}
		if v.Verdict == VerdictSupported && numericContradiction(cl.Text, v.Excerpts) {
			limitations = appendUniqueString(limitations, "verifier_numeric_contradiction")
			v.Verdict = VerdictContradicted
			v.Reason = "claim quantity conflicts with the cited source for the same subject and unit"
		}

		out = append(out, v)
	}
	return out, limitations
}

var subjectQuantity = regexp.MustCompile(`(?i)\b([\pL][\pL\d_-]*)\s+(?:(?:has|have|is|was|are|were|contains|includes|uses|equals)\s+)?(\d+(?:\.\d+)?)\s*(GB|MB|TB|kg|km|%)\b`)

var quantityStopSubjects = map[string]bool{
	"has": true, "have": true, "is": true, "was": true, "are": true, "were": true,
	"the": true, "a": true, "an": true, "of": true, "with": true, "in": true, "to": true,
	"at": true, "least": true, "most": true, "total": true, "about": true, "around": true,
	"over": true, "under": true, "than": true, "only": true, "nearly": true, "approximately": true,
}

// Only compare quantities for the same named subject and unit. Derived totals
// and unit conversions are left for the semantic verifier.
func numericContradiction(claim string, excerpts []SupportingExcerpt) bool {
	for _, cm := range subjectQuantity.FindAllStringSubmatch(claim, -1) {
		if quantityStopSubjects[strings.ToLower(cm[1])] {
			continue
		}
		for _, ex := range excerpts {
			for _, em := range subjectQuantity.FindAllStringSubmatch(ex.Excerpt, -1) {
				if quantityStopSubjects[strings.ToLower(em[1])] {
					continue
				}
				if strings.EqualFold(cm[1], em[1]) && strings.EqualFold(cm[3], em[3]) && cm[2] != em[2] {
					return true
				}
			}
		}
	}
	return false
}

func markBatchUnverifiable(batch []Claim, reason string) []ClaimVerification {
	out := make([]ClaimVerification, 0, len(batch))
	for _, cl := range batch {
		out = append(out, ClaimVerification{
			ClaimID: cl.ID,
			Verdict: VerdictUnverifiable,
			Reason:  reason,
		})
	}
	return out
}

func isIndependentModel(generator ModelRef, resolved ResolvedModel) bool {
	if generator.Family != "" && resolved.Model.Family != "" {
		return !strings.EqualFold(generator.Family, resolved.Model.Family)
	}
	// Different tags alone do not establish independent model families.
	return false
}

// SemanticValidator integrates SemanticVerifier, optional ClaimExtractor, and
// optional ProfileClassifier into the reliability Engine as a non-deterministic Validator.
type SemanticValidator struct {
	Verifier   SemanticVerifier
	Extractor  ClaimExtractor
	Classifier ProfileClassifier
}

// NewSemanticValidator constructs a SemanticValidator.
func NewSemanticValidator(verifier SemanticVerifier, extractor ClaimExtractor, classifier ProfileClassifier) *SemanticValidator {
	if verifier == nil {
		verifier = NewLLMCriticVerifier(CriticOptions{})
	}
	return &SemanticValidator{
		Verifier:   verifier,
		Extractor:  extractor,
		Classifier: classifier,
	}
}

func (v *SemanticValidator) Name() string        { return ValidatorNameSemantic }
func (v *SemanticValidator) Deterministic() bool { return false }

func (v *SemanticValidator) Validate(ctx context.Context, vctx ValidatorContext, in Input) (CheckResult, error) {
	if err := ctx.Err(); err != nil {
		return CheckResult{}, wrapContextError(err)
	}

	profile := ResolveEffectiveProfile(ctx, vctx.Policy, in, v.Classifier)
	res := CheckResult{
		Validator:    ValidatorNameSemantic,
		CheckedScope: []string{"profile:" + string(profile), "prompt_version:" + SemanticPromptVersion},
	}

	claims := in.Claims
	extractionLimitations := append([]string(nil), in.ClaimCoverageLimitations...)
	if len(claims) == 0 && v.Extractor != nil {
		extracted, err := v.Extractor.Extract(ctx, in.Response, in.Ledger)
		if err != nil {
			return CheckResult{}, err
		}
		validated, _ := ValidateClaims(in.Response, extracted, in.Ledger)
		claims = validated.Claims
		extractionLimitations = validated.CoverageLimitations
	}

	var evidence []EvidenceItem
	var expectedScope string
	if in.Ledger != nil {
		evidence = in.Ledger.Items()
		expectedScope = strings.TrimSpace(in.Ledger.Scope())
	} else {
		evidence = in.Evidence
	}
	if expectedScope == "" && vctx.Auth != nil {
		expectedScope = strings.TrimSpace(vctx.Auth.ScopeID())
	}
	if expectedScope == "" && in.Auth != nil {
		expectedScope = strings.TrimSpace(in.Auth.ScopeID())
	}
	if expectedScope != "" && len(evidence) > 0 {
		filtered := make([]EvidenceItem, 0, len(evidence))
		for _, ev := range evidence {
			if ev.Scope != "" && strings.TrimSpace(ev.Scope) != expectedScope {
				extractionLimitations = appendUniqueString(extractionLimitations, "cross_scope_evidence_rejected")
				continue
			}
			filtered = append(filtered, ev)
		}
		evidence = filtered
	}

	semRes, err := v.Verifier.Verify(ctx, vctx, SemanticRequest{
		Prompt:         in.Prompt,
		Response:       in.Response,
		Profile:        profile,
		Claims:         claims,
		Evidence:       evidence,
		GeneratorModel: in.Model,
	})
	if err != nil {
		return CheckResult{}, err
	}

	if semRes.ModelUsed.Model != "" {
		m := semRes.ModelUsed
		res.ModelUsed = &m
	}
	res.Independent = semRes.Independent
	res.Usage = semRes.Usage
	substantive := semRes.SubstantiveEvaluation
	if !substantive && semRes.Usage.ModelCalls > 0 {
		substantive = true
	}
	res.SubstantiveEvaluation = &substantive
	if semRes.CheckedClaims > 0 && substantive {
		res.CheckedScope = append(res.CheckedScope, "semantic_claim_verification")
	}
	res.CheckedClaims = &semRes.CheckedClaims
	evaluatedClaims := semRes.EvaluatedClaims
	if evaluatedClaims == 0 && substantive {
		evaluatedClaims = semRes.CheckedClaims
	}
	res.EvaluatedClaims = &evaluatedClaims
	res.OmittedClaims = &semRes.OmittedClaims
	res.VisibleEvidence = &semRes.VisibleEvidence
	supportedCount, contradictedCount, unsupportedCount, unknownCount, ambiguousCount, unverifiableCount := 0, 0, 0, 0, 0, 0
	for _, verdict := range semRes.Verdicts {
		switch verdict.Verdict {
		case VerdictSupported:
			supportedCount++
		case VerdictContradicted:
			contradictedCount++
		case VerdictUnsupported:
			unsupportedCount++
		case VerdictAmbiguous:
			ambiguousCount++
		case VerdictUnverifiable:
			unverifiableCount++
		default:
			unknownCount++
		}
	}
	res.SupportedClaims = &supportedCount
	res.ContradictedClaims = &contradictedCount
	res.UnsupportedClaims = &unsupportedCount
	res.UnknownClaims = &unknownCount
	res.AmbiguousClaims = &ambiguousCount
	res.UnverifiableClaims = &unverifiableCount
	if len(evidence) == 0 && profile != ProfileCreative {
		res.NoEvidenceReason = "no_source"
	} else if len(evidence) > 0 {
		allUserRefs := true
		for _, ev := range evidence {
			if ev.Kind != EvidenceKindUserReference && ev.Kind != EvidenceKindUserAssertion {
				allUserRefs = false
				break
			}
		}
		res.SourceFidelityOnly = allUserRefs
	}
	res.UncheckedScope = append(res.UncheckedScope, extractionLimitations...)
	res.UncheckedScope = append(res.UncheckedScope, semRes.CoverageLimitations...)
	if semRes.OmittedClaims > 0 {
		res.UncheckedScope = appendUniqueString(res.UncheckedScope, fmt.Sprintf("omitted_claims:%d", semRes.OmittedClaims))
	}

	var contradicted int
	var unverifiable int
	closedSource := profile == ProfileSummary || profile == ProfileExtraction || profile == ProfileTranslation
	if !closedSource && len(evidence) > 0 {
		prompt := strings.ToLower(in.Prompt)
		closedSource = (strings.Contains(prompt, "summarize") || strings.Contains(prompt, "extract") || strings.Contains(prompt, "translate")) && (strings.Contains(prompt, "source") || strings.Contains(prompt, "reference") || strings.Contains(prompt, "document"))
	}
	for _, vd := range semRes.Verdicts {
		switch vd.Verdict {
		case VerdictSupported:
			// Supported claim; no issue.
		case VerdictContradicted:
			contradicted++
			res.Issues = append(res.Issues, Issue{
				Code:        "semantic_contradiction",
				Severity:    SeverityError,
				Validator:   ValidatorNameSemantic,
				ClaimID:     vd.ClaimID,
				EvidenceIDs: vd.EvidenceIDs,
				Message:     nonEmptyOr(vd.Reason, fmt.Sprintf("claim %s contradicted by evidence", vd.ClaimID)),
			})
		case VerdictUnknown:
			unverifiable++
			res.Issues = append(res.Issues, Issue{
				Code:      "open_domain_unknown",
				Severity:  SeverityWarning,
				Validator: ValidatorNameSemantic,
				ClaimID:   vd.ClaimID,
				Message:   nonEmptyOr(vd.Reason, fmt.Sprintf("claim %s cannot be verified without evidence", vd.ClaimID)),
			})
		case VerdictUnsupported:
			if closedSource {
				contradicted++
				res.Issues = append(res.Issues, Issue{Code: "closed_source_unsupported", Severity: SeverityError, Validator: ValidatorNameSemantic, ClaimID: vd.ClaimID, EvidenceIDs: vd.EvidenceIDs, Message: nonEmptyOr(vd.Reason, "claim is unsupported by the supplied source")})
			} else {
				unverifiable++
				res.Issues = append(res.Issues, Issue{Code: "open_domain_unknown", Severity: SeverityWarning, Validator: ValidatorNameSemantic, ClaimID: vd.ClaimID, Message: nonEmptyOr(vd.Reason, "claim is unsupported by available evidence")})
			}
		default:
			unverifiable++
			res.Issues = append(res.Issues, Issue{
				Code:        "semantic_unverifiable",
				Severity:    SeverityWarning,
				Validator:   ValidatorNameSemantic,
				ClaimID:     vd.ClaimID,
				EvidenceIDs: vd.EvidenceIDs,
				Message:     nonEmptyOr(vd.Reason, fmt.Sprintf("claim %s verdict is %s", vd.ClaimID, vd.Verdict)),
			})
		}
	}

	if contradicted > 0 {
		res.Status = StatusFailed
		res.Summary = fmt.Sprintf("%d claim(s) failed factual grounding", contradicted)
		return res, nil
	}
	if unverifiable > 0 || semRes.OmittedClaims > 0 || len(semRes.Verdicts) == 0 {
		res.Status = StatusUnverifiable
		res.Summary = fmt.Sprintf("%d claim(s) unverifiable/unknown (%d omitted)", unverifiable, semRes.OmittedClaims)
		return res, nil
	}

	res.Status = StatusPassed
	res.Summary = fmt.Sprintf("all %d checked claim(s) supported by evidence", semRes.CheckedClaims)
	return res, nil
}

func nonEmptyOr(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}

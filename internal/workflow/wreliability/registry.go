package wreliability

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
)

const (
	// ValidatorNameDeliverableManifest validates final deliverable bytes, hashes,
	// and required deliverable coverage without domain-specific rules.
	ValidatorNameDeliverableManifest = "deliverable_manifest"

	// ValidationDisclaimer must accompany workflow reliability reports so passing
	// configured checks is never misrepresented as factual certainty.
	ValidationDisclaimer = "Passing configured reliability checks is not factual certainty; semantic checks are fallible and deterministic validators verify structure/provenance rather than freeform truth."
)

// NewWorkflowValidatorRegistry creates a reliability.Registry pre-populated with
// LMA's built-in deterministic and semantic validators plus generic workflow
// contract validators (no hardcoded domain rules).
func NewWorkflowValidatorRegistry(semantic ...reliability.SemanticVerifier) (*reliability.Registry, error) {
	reg := reliability.NewRegistry()
	var verifier reliability.SemanticVerifier
	if len(semantic) > 0 {
		verifier = semantic[0]
	}
	validators := []reliability.Validator{
		reliability.NewSchemaValidator(reliability.SchemaOptions{}),
		reliability.NewCitationValidator(),
		reliability.NewToolReceiptValidator(),
		reliability.NewSemanticValidator(verifier, reliability.DeterministicClaimExtractor{}, nil),
		&DeliverableManifestValidator{},
	}
	for _, v := range validators {
		if err := reg.Register(v); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

// ResolveEffectivePolicy resolves the effective workflow reliability.Policy
// using LMA's existing ResolvePolicy precedence. Per-stage overrides may
// tighten checks but can NEVER weaken the run's snapshotted policy or current
// stricter server constraints. No silent downgrade occurs.
func ResolveEffectivePolicy(
	runPolicy reliability.Policy,
	stageReq workflow.ValidationRequirement,
	serverConstraints *reliability.ServerConstraints,
	schemaProvided bool,
) (reliability.Policy, error) {
	if err := runPolicy.Validate(); err != nil {
		return reliability.Policy{}, workflow.WrapError(workflow.ErrCodeInvalidContract, "invalid run reliability policy", err)
	}

	// Start from the snapshotted run policy as the baseline floor.
	runMode := runPolicy.Mode
	runProfile := runPolicy.Profile
	reqLayer := &reliability.PolicyOverride{
		Mode:    &runMode,
		Profile: &runProfile,
	}

	if stageReq.PolicyOverride != nil {
		if stageReq.PolicyOverride.Mode != nil {
			if modeRank(*stageReq.PolicyOverride.Mode) < modeRank(runPolicy.Mode) {
				return reliability.Policy{}, workflow.NewError(
					workflow.ErrCodeForbidden,
					fmt.Sprintf("stage reliability override %q cannot weaken run policy mode %q", *stageReq.PolicyOverride.Mode, runPolicy.Mode),
				)
			}
			reqLayer.Mode = stageReq.PolicyOverride.Mode
		}
		if stageReq.PolicyOverride.Profile != nil {
			reqLayer.Profile = stageReq.PolicyOverride.Profile
		}
		reqLayer.RequireIndependentVerifier = stageReq.PolicyOverride.RequireIndependentVerifier
		reqLayer.AllowSameModelFallback = stageReq.PolicyOverride.AllowSameModelFallback
	}
	if stageReq.Profile != "" {
		p := stageReq.Profile
		reqLayer.Profile = &p
	}

	resolved, err := reliability.ResolvePolicy(reliability.PolicyLayers{
		Request:        reqLayer,
		Server:         serverConstraints,
		SchemaProvided: schemaProvided,
	})
	if err != nil {
		return reliability.Policy{}, workflow.WrapError(workflow.ErrCodeInvalidContract, "failed to resolve effective reliability policy", err)
	}

	// Ensure stricter server constraints or run floor were not weakened.
	if modeRank(resolved.Mode) < modeRank(runPolicy.Mode) && (serverConstraints == nil || serverConstraints.MaxMode == nil) {
		return reliability.Policy{}, workflow.NewError(workflow.ErrCodeForbidden, "resolved policy weakened run baseline")
	}

	// Structural JSON schema compliance is mandatory whenever a task declares a schema.
	if schemaProvided && resolved.Mode != reliability.ModeOff {
		hasSchema := false
		for _, v := range resolved.RequiredValidators {
			if v == reliability.ValidatorNameSchema {
				hasSchema = true
				break
			}
		}
		if !hasSchema {
			resolved.RequiredValidators = append([]string{reliability.ValidatorNameSchema}, resolved.RequiredValidators...)
		}
	}
	return resolved, nil
}

func modeRank(m reliability.Mode) int {
	switch m {
	case reliability.ModeOff:
		return 0
	case reliability.ModeFast:
		return 1
	case reliability.ModeBalanced:
		return 2
	case reliability.ModeStrict:
		return 3
	default:
		return -1
	}
}

// DeliverableManifestEntry represents one actual persisted deliverable checked
// by DeliverableManifestValidator.
type DeliverableManifestEntry struct {
	Name        string `json:"name"`
	Required    bool   `json:"required"`
	MediaType   string `json:"media_type"`
	PayloadID   string `json:"payload_id"`
	ContentHash string `json:"content_hash"`
	ActualHash  string `json:"actual_hash"`
	ByteSize    int64  `json:"byte_size"`
	Published   bool   `json:"published"`
}

// DeliverableManifestPayload is the JSON payload evaluated by DeliverableManifestValidator.
type DeliverableManifestPayload struct {
	RunID        string                     `json:"run_id"`
	Required     []string                   `json:"required"`
	Deliverables []DeliverableManifestEntry `json:"deliverables"`
}

// DeliverableManifestValidator is a generic deterministic reliability.Validator
// checking that all required deliverables exist, are published, non-empty, and
// match their recorded content hashes.
type DeliverableManifestValidator struct{}

func (v *DeliverableManifestValidator) Name() string        { return ValidatorNameDeliverableManifest }
func (v *DeliverableManifestValidator) Deterministic() bool { return true }

func (v *DeliverableManifestValidator) Validate(ctx context.Context, _ reliability.ValidatorContext, in reliability.Input) (reliability.CheckResult, error) {
	if err := ctx.Err(); err != nil {
		return reliability.CheckResult{}, err
	}
	trimmed := strings.TrimSpace(in.Response)
	if trimmed == "" {
		return reliability.CheckResult{
			Validator: ValidatorNameDeliverableManifest,
			Status:    reliability.StatusFailed,
			Summary:   "empty deliverable manifest payload",
		}, nil
	}
	var manifest DeliverableManifestPayload
	if err := json.Unmarshal([]byte(trimmed), &manifest); err != nil {
		return reliability.CheckResult{
			Validator: ValidatorNameDeliverableManifest,
			Status:    reliability.StatusFailed,
			Summary:   "deliverable manifest is not valid JSON",
		}, nil
	}

	byName := make(map[string]DeliverableManifestEntry, len(manifest.Deliverables))
	for _, d := range manifest.Deliverables {
		byName[d.Name] = d
	}

	var issues []string
	for _, reqName := range manifest.Required {
		d, ok := byName[reqName]
		if !ok {
			issues = append(issues, fmt.Sprintf("missing required deliverable %q", reqName))
			continue
		}
		if !d.Published {
			issues = append(issues, fmt.Sprintf("required deliverable %q is not published", reqName))
		}
		if d.ContentHash == "" || d.ActualHash == "" || d.ContentHash != d.ActualHash {
			issues = append(issues, fmt.Sprintf("deliverable %q hash mismatch (recorded=%q actual=%q)", reqName, d.ContentHash, d.ActualHash))
		}
	}

	if len(issues) > 0 {
		return reliability.CheckResult{
			Validator:    ValidatorNameDeliverableManifest,
			Status:       reliability.StatusFailed,
			Summary:      strings.Join(issues, "; "),
			CheckedScope: []string{"deliverable_manifest:required_coverage", "deliverable_manifest:content_hash"},
		}, nil
	}
	return reliability.CheckResult{
		Validator:    ValidatorNameDeliverableManifest,
		Status:       reliability.StatusPassed,
		Summary:      fmt.Sprintf("verified %d deliverable(s) against manifest hashes", len(manifest.Deliverables)),
		CheckedScope: []string{"deliverable_manifest:required_coverage", "deliverable_manifest:content_hash"},
	}, nil
}

// ComputeSHA256Hex returns the lowercase SHA-256 hex digest matching workflow.ComputeBytesHash.
func ComputeSHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

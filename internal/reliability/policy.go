package reliability

import (
	"fmt"
	"strings"
	"time"
)

// PolicyVersion identifies the contract version of Policy and Report schemas.
const PolicyVersion = "1"

// Policy is a fully resolved, immutable reliability configuration for a turn.
type Policy struct {
	Version                    string          `json:"version"`
	Mode                       Mode            `json:"mode"`
	Profile                    Profile         `json:"profile"`
	Delivery                   Delivery        `json:"delivery"`
	OnFailure                  FailureAction   `json:"on_failure"`
	OnUnverifiable             FailureAction   `json:"on_unverifiable"`
	RequiredValidators         []string        `json:"required_validators,omitempty"`
	OptionalValidators         []string        `json:"optional_validators,omitempty"`
	AllowModelVerification     bool            `json:"allow_model_verification"`
	RequireIndependentVerifier bool            `json:"require_independent_verifier"`
	AllowCrossDeviceTransfer   bool            `json:"allow_cross_device_transfer"`
	AllowSameModelFallback     bool            `json:"allow_same_model_fallback"`
	Retrieval                  RetrievalPolicy `json:"retrieval,omitempty"`
	Budget                     Budget          `json:"budget"`
}

// DefaultPolicy returns the initial rollout default policy (ModeOff for
// compatibility with existing chat and raw inference clients).
func DefaultPolicy() Policy {
	p, _ := PresetPolicy(ModeOff)
	return p
}

// PresetPolicy returns the canonical baseline policy for the given Mode.
func PresetPolicy(mode Mode) (Policy, error) {
	switch mode {
	case ModeOff:
		return Policy{
			Version:                    PolicyVersion,
			Mode:                       ModeOff,
			Profile:                    ProfileGeneral,
			Delivery:                   DeliveryStream,
			OnFailure:                  FailureActionAccept,
			OnUnverifiable:             FailureActionAccept,
			AllowModelVerification:     false,
			RequireIndependentVerifier: false,
			AllowCrossDeviceTransfer:   false,
			AllowSameModelFallback:     false,
			Budget: Budget{
				MaxModelCalls:    0,
				MaxRepairs:       0,
				MaxTokens:        0,
				MaxEvidenceBytes: 0,
				MaxDuration:      0,
				MaxConcurrency:   1,
			},
		}, nil
	case ModeFast:
		return Policy{
			Version:                    PolicyVersion,
			Mode:                       ModeFast,
			Profile:                    ProfileGeneral,
			Delivery:                   DeliveryStreamThenVerify,
			OnFailure:                  FailureActionWarn,
			OnUnverifiable:             FailureActionWarn,
			AllowModelVerification:     false,
			RequireIndependentVerifier: false,
			AllowCrossDeviceTransfer:   false,
			AllowSameModelFallback:     false,
			Budget: Budget{
				MaxModelCalls:    0,
				MaxRepairs:       0,
				MaxTokens:        0,
				MaxEvidenceBytes: 256 * 1024,
				MaxDuration:      2 * time.Second,
				MaxConcurrency:   2,
			},
		}, nil
	case ModeBalanced:
		return Policy{
			Version:                    PolicyVersion,
			Mode:                       ModeBalanced,
			Profile:                    ProfileGeneral,
			Delivery:                   DeliveryBuffered,
			OnFailure:                  FailureActionRepair,
			OnUnverifiable:             FailureActionWarn,
			AllowModelVerification:     true,
			RequireIndependentVerifier: false,
			AllowCrossDeviceTransfer:   false,
			AllowSameModelFallback:     true,
			Retrieval:                  RetrievalDisabled,
			Budget: Budget{
				MaxModelCalls:             5,
				MaxRepairs:                1,
				MaxTokens:                 32768,
				MaxEvidenceBytes:          512 * 1024,
				MaxDuration:               120 * time.Second,
				MaxConcurrency:            1,
				MaxRetrievalRounds:        4,
				MaxRetrievalToolCalls:     12,
				MaxRetrievalEvidenceBytes: 64 * 1024,
			},
		}, nil
	case ModeStrict:
		return Policy{
			Version:                    PolicyVersion,
			Mode:                       ModeStrict,
			Profile:                    ProfileGeneral,
			Delivery:                   DeliveryBuffered,
			OnFailure:                  FailureActionReject,
			OnUnverifiable:             FailureActionAbstain,
			AllowModelVerification:     true,
			RequireIndependentVerifier: true,
			AllowCrossDeviceTransfer:   false,
			AllowSameModelFallback:     false,
			Retrieval:                  RetrievalDisabled,
			Budget: Budget{
				MaxModelCalls:             4,
				MaxRepairs:                2,
				MaxTokens:                 65536,
				MaxEvidenceBytes:          1024 * 1024,
				MaxDuration:               30 * time.Second,
				MaxConcurrency:            2,
				MaxRetrievalRounds:        8,
				MaxRetrievalToolCalls:     24,
				MaxRetrievalEvidenceBytes: 128 * 1024,
			},
		}, nil
	default:
		return Policy{}, NewError(ErrCodeInvalidConfig, fmt.Sprintf("unknown reliability mode %q", mode))
	}
}

// Validate checks that a resolved Policy contains only valid, recognized values.
func (p Policy) Validate() error {
	if p.Version != "" && p.Version != PolicyVersion {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("unsupported policy version %q", p.Version))
	}
	if !p.Mode.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid mode %q", p.Mode))
	}
	if !p.Profile.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid profile %q", p.Profile))
	}
	if !p.Delivery.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid delivery %q", p.Delivery))
	}
	if !p.OnFailure.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid on_failure action %q", p.OnFailure))
	}
	if !p.OnUnverifiable.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid on_unverifiable action %q", p.OnUnverifiable))
	}
	if err := validateValidatorNames(p.RequiredValidators, "required_validators"); err != nil {
		return err
	}
	if err := validateValidatorNames(p.OptionalValidators, "optional_validators"); err != nil {
		return err
	}
	if p.Retrieval != "" && !p.Retrieval.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid retrieval policy %q", p.Retrieval))
	}
	if err := p.Budget.Validate(); err != nil {
		return err
	}
	return nil
}

// PolicyOverride uses pointer fields to distinguish omitted values from
// explicit false, zero, or empty-slice settings.
type PolicyOverride struct {
	Mode                       *Mode            `json:"mode,omitempty"`
	Profile                    *Profile         `json:"profile,omitempty"`
	Delivery                   *Delivery        `json:"delivery,omitempty"`
	OnFailure                  *FailureAction   `json:"on_failure,omitempty"`
	OnUnverifiable             *FailureAction   `json:"on_unverifiable,omitempty"`
	RequiredValidators         *[]string        `json:"required_validators,omitempty"`
	OptionalValidators         *[]string        `json:"optional_validators,omitempty"`
	AllowModelVerification     *bool            `json:"allow_model_verification,omitempty"`
	RequireIndependentVerifier *bool            `json:"require_independent_verifier,omitempty"`
	AllowCrossDeviceTransfer   *bool            `json:"allow_cross_device_transfer,omitempty"`
	AllowSameModelFallback     *bool            `json:"allow_same_model_fallback,omitempty"`
	Retrieval                  *RetrievalPolicy `json:"retrieval,omitempty"`
	Budget                     *BudgetOverride  `json:"budget,omitempty"`
}

// Validate checks that every explicitly provided field in PolicyOverride is valid.
func (o *PolicyOverride) Validate() error {
	if o == nil {
		return nil
	}
	if o.Mode != nil && !o.Mode.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid mode %q", *o.Mode))
	}
	if o.Profile != nil && !o.Profile.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid profile %q", *o.Profile))
	}
	if o.Delivery != nil && !o.Delivery.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid delivery %q", *o.Delivery))
	}
	if o.OnFailure != nil && !o.OnFailure.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid on_failure action %q", *o.OnFailure))
	}
	if o.OnUnverifiable != nil && !o.OnUnverifiable.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid on_unverifiable action %q", *o.OnUnverifiable))
	}
	if o.RequiredValidators != nil {
		if err := validateValidatorNames(*o.RequiredValidators, "required_validators"); err != nil {
			return err
		}
	}
	if o.OptionalValidators != nil {
		if err := validateValidatorNames(*o.OptionalValidators, "optional_validators"); err != nil {
			return err
		}
	}
	if o.Retrieval != nil && !o.Retrieval.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid retrieval policy %q", *o.Retrieval))
	}
	if err := o.Budget.Validate(); err != nil {
		return err
	}
	return nil
}

// ServerConstraints defines operator-enforced ceilings, privacy restrictions,
// and mandatory validators that lower-authority layers cannot bypass.
type ServerConstraints struct {
	MaxMode                  *Mode            `json:"max_mode,omitempty"`
	AllowModelVerification   *bool            `json:"allow_model_verification,omitempty"`
	AllowCrossDeviceTransfer *bool            `json:"allow_cross_device_transfer,omitempty"`
	AllowExternalRetrieval   *bool            `json:"allow_external_retrieval,omitempty"`
	MaxRetrieval             *RetrievalPolicy `json:"max_retrieval,omitempty"`
	MandatoryValidators      []string         `json:"mandatory_validators,omitempty"`
	AllowedValidators        []string         `json:"allowed_validators,omitempty"`
	MaxBudget                *BudgetOverride  `json:"max_budget,omitempty"`
}

// Validate checks that ServerConstraints contains only valid values.
func (s *ServerConstraints) Validate() error {
	if s == nil {
		return nil
	}
	if s.MaxMode != nil && !s.MaxMode.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid server max_mode %q", *s.MaxMode))
	}
	if s.MaxRetrieval != nil && !s.MaxRetrieval.Valid() {
		return NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid server max_retrieval %q", *s.MaxRetrieval))
	}
	if err := validateValidatorNames(s.MandatoryValidators, "mandatory_validators"); err != nil {
		return err
	}
	if err := validateValidatorNames(s.AllowedValidators, "allowed_validators"); err != nil {
		return err
	}
	if err := s.MaxBudget.Validate(); err != nil {
		return err
	}
	return nil
}

// PolicyLayers holds ordered configuration layers resolved from lowest to
// highest precedence: Defaults -> User -> Project -> Conversation -> Request,
// subject to Server ceilings and privacy restrictions.
type PolicyLayers struct {
	Defaults     *PolicyOverride
	User         *PolicyOverride
	Project      *PolicyOverride
	Conversation *PolicyOverride
	Request      *PolicyOverride
	Server       *ServerConstraints
	// SchemaProvided selects the structural validator for a schema-bearing turn.
	SchemaProvided bool
}

// ResolvePolicy merges configuration layers in strict precedence order and
// enforces Server ceilings, privacy restrictions, and mandatory validators.
// Unknown enum values, negative budgets, or disallowed validators fail closed.
func ResolvePolicy(layers PolicyLayers) (Policy, error) {
	if err := layers.Server.Validate(); err != nil {
		return Policy{}, err
	}

	policy := DefaultPolicy()
	validatorListsExplicit := false
	ordered := []*PolicyOverride{
		layers.Defaults,
		layers.User,
		layers.Project,
		layers.Conversation,
		layers.Request,
	}

	for _, layer := range ordered {
		if layer == nil {
			continue
		}
		if err := layer.Validate(); err != nil {
			return Policy{}, err
		}
		if layer.Mode != nil && *layer.Mode != policy.Mode {
			validatorListsExplicit = false // a mode switch starts a new preset
		}
		if layer.RequiredValidators != nil || layer.OptionalValidators != nil {
			validatorListsExplicit = true
		}
		if err := applyOverride(&policy, layer); err != nil {
			return Policy{}, err
		}
	}
	if layers.Server != nil {
		if err := applyServerConstraints(&policy, layers.Server); err != nil {
			return Policy{}, err
		}
	}
	if err := resolveValidatorPlan(&policy, validatorListsExplicit, layers.SchemaProvided); err != nil {
		return Policy{}, err
	}
	if layers.Server != nil {
		if err := applyServerConstraints(&policy, layers.Server); err != nil {
			return Policy{}, err
		}
	}

	policy.Version = PolicyVersion
	if err := policy.Validate(); err != nil {
		return Policy{}, err
	}
	return policy, nil
}

// resolveValidatorPlan is the single managed-mode plan selection point. An
// explicit empty list is meaningful; schema and Strict factual checks are
// policy requirements and cannot be removed by an override.
func resolveValidatorPlan(p *Policy, explicit, schema bool) error {
	if p.Mode == ModeOff {
		p.RequiredValidators = nil
		p.OptionalValidators = nil
		p.Retrieval = RetrievalDisabled
		return nil
	}
	if p.Mode == ModeFast {
		p.Retrieval = RetrievalDisabled
	}
	if p.Retrieval == "" {
		p.Retrieval = RetrievalDisabled
	}
	if !explicit {
		p.RequiredValidators = []string{ValidatorNameCitation, ValidatorNameToolReceipts}
	}
	if schema {
		p.RequiredValidators = mergeUnique([]string{ValidatorNameSchema}, p.RequiredValidators)
	}
	applicable := semanticApplicable(p.Profile)
	if applicable && (p.Mode == ModeBalanced && !explicit || p.Mode == ModeStrict) {
		p.RequiredValidators = mergeUnique(p.RequiredValidators, []string{ValidatorNameSemantic})
	}
	p.OptionalValidators = subtractStrings(p.OptionalValidators, p.RequiredValidators)
	if containsString(p.RequiredValidators, ValidatorNameSemantic) || containsString(p.OptionalValidators, ValidatorNameSemantic) {
		if !p.AllowModelVerification {
			return NewError(ErrCodeInvalidConfig, "semantic verification is required but model verification is disabled")
		}
	}
	return nil
}

func semanticApplicable(profile Profile) bool {
	return profile == ProfileGeneral || profile == ProfileFactual || profile == ProfileSummary || profile == ProfileExtraction || profile == ProfileTranslation
}

// PlanResolvedPolicy applies the same validator defaults to a policy already
// resolved by a caller (for example a fixture runner). Non-nil lists are
// treated as explicit selections, including explicit empty selections.
func PlanResolvedPolicy(policy Policy, schemaProvided bool) (Policy, error) {
	explicit := policy.RequiredValidators != nil || policy.OptionalValidators != nil
	if err := resolveValidatorPlan(&policy, explicit, schemaProvided); err != nil {
		return Policy{}, err
	}
	if err := policy.Validate(); err != nil {
		return Policy{}, err
	}
	return policy, nil
}

func containsString(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

func applyOverride(p *Policy, o *PolicyOverride) error {
	if o.Mode != nil && *o.Mode != p.Mode {
		preset, err := PresetPolicy(*o.Mode)
		if err != nil {
			return err
		}
		// Preserve previously configured profile and validator lists only if
		// switching between non-off modes? No: mode switch adopts the target
		// preset baseline cleanly, and explicit fields in the same or higher
		// layers override it deterministically.
		*p = preset
	}
	if o.Profile != nil {
		p.Profile = *o.Profile
	}
	if o.Delivery != nil {
		p.Delivery = *o.Delivery
	}
	if o.OnFailure != nil {
		p.OnFailure = *o.OnFailure
	}
	if o.OnUnverifiable != nil {
		p.OnUnverifiable = *o.OnUnverifiable
	}
	if o.RequiredValidators != nil {
		p.RequiredValidators = dedupeStrings(*o.RequiredValidators)
	}
	if o.OptionalValidators != nil {
		p.OptionalValidators = dedupeStrings(*o.OptionalValidators)
	}
	if o.AllowModelVerification != nil {
		p.AllowModelVerification = *o.AllowModelVerification
	}
	if o.RequireIndependentVerifier != nil {
		p.RequireIndependentVerifier = *o.RequireIndependentVerifier
	}
	if o.AllowCrossDeviceTransfer != nil {
		p.AllowCrossDeviceTransfer = *o.AllowCrossDeviceTransfer
	}
	if o.AllowSameModelFallback != nil {
		p.AllowSameModelFallback = *o.AllowSameModelFallback
	}
	if o.Retrieval != nil {
		p.Retrieval = *o.Retrieval
	}
	if o.Budget != nil {
		applyBudgetOverride(&p.Budget, o.Budget)
	}
	return nil
}

func applyBudgetOverride(b *Budget, o *BudgetOverride) {
	if o.MaxModelCalls != nil {
		b.MaxModelCalls = *o.MaxModelCalls
	}
	if o.MaxRepairs != nil {
		b.MaxRepairs = *o.MaxRepairs
	}
	if o.MaxTokens != nil {
		b.MaxTokens = *o.MaxTokens
	}
	if o.MaxEvidenceBytes != nil {
		b.MaxEvidenceBytes = *o.MaxEvidenceBytes
	}
	if o.MaxDuration != nil {
		b.MaxDuration = *o.MaxDuration
	}
	if o.MaxConcurrency != nil {
		b.MaxConcurrency = *o.MaxConcurrency
	}
	if o.MaxRetrievalRounds != nil {
		b.MaxRetrievalRounds = *o.MaxRetrievalRounds
	}
	if o.MaxRetrievalToolCalls != nil {
		b.MaxRetrievalToolCalls = *o.MaxRetrievalToolCalls
	}
	if o.MaxRetrievalEvidenceBytes != nil {
		b.MaxRetrievalEvidenceBytes = *o.MaxRetrievalEvidenceBytes
	}
}

func applyServerConstraints(p *Policy, s *ServerConstraints) error {
	if s.MaxMode != nil && modeRank(p.Mode) > modeRank(*s.MaxMode) {
		p.Mode = *s.MaxMode
		switch p.Mode {
		case ModeOff:
			preset, _ := PresetPolicy(ModeOff)
			*p = preset
		case ModeFast:
			p.AllowModelVerification = false
			p.RequireIndependentVerifier = false
			p.AllowSameModelFallback = false
			p.Budget.MaxModelCalls = 0
			p.Budget.MaxRepairs = 0
			p.Budget.MaxTokens = 0
		}
	}

	if s.AllowModelVerification != nil && !*s.AllowModelVerification {
		if p.Mode == ModeStrict && containsString(p.RequiredValidators, ValidatorNameSemantic) {
			return NewError(ErrCodeInvalidConfig, "Strict factual verification conflicts with server-disabled model verification")
		}
		p.AllowModelVerification = false
		p.RequireIndependentVerifier = false
	}
	if !p.AllowModelVerification && (containsString(p.RequiredValidators, ValidatorNameSemantic) || containsString(p.OptionalValidators, ValidatorNameSemantic)) {
		return NewError(ErrCodeInvalidConfig, "semantic verification conflicts with server model verification policy")
	}

	if s.AllowCrossDeviceTransfer != nil && !*s.AllowCrossDeviceTransfer {
		p.AllowCrossDeviceTransfer = false
	}
	if s.AllowExternalRetrieval != nil && !*s.AllowExternalRetrieval {
		p.Retrieval = RetrievalDisabled
	}
	if s.MaxRetrieval != nil && retrievalPolicyRank(p.Retrieval) > retrievalPolicyRank(*s.MaxRetrieval) {
		p.Retrieval = *s.MaxRetrieval
	}

	if s.MaxBudget != nil {
		clampBudget(&p.Budget, s.MaxBudget)
	}

	if p.Mode != ModeOff && len(s.MandatoryValidators) > 0 {
		p.RequiredValidators = mergeUnique(s.MandatoryValidators, p.RequiredValidators)
		p.OptionalValidators = subtractStrings(p.OptionalValidators, p.RequiredValidators)
	}

	if len(s.AllowedValidators) > 0 {
		allowed := make(map[string]struct{}, len(s.AllowedValidators))
		for _, name := range s.AllowedValidators {
			allowed[name] = struct{}{}
		}
		for _, name := range p.RequiredValidators {
			if _, ok := allowed[name]; !ok {
				return NewError(ErrCodeUnknownValidator, fmt.Sprintf("validator %q is not allowed by server policy", name))
			}
		}
		for _, name := range p.OptionalValidators {
			if _, ok := allowed[name]; !ok {
				return NewError(ErrCodeUnknownValidator, fmt.Sprintf("validator %q is not allowed by server policy", name))
			}
		}
	}

	return nil
}

func clampBudget(b *Budget, ceiling *BudgetOverride) {
	if ceiling.MaxModelCalls != nil && b.MaxModelCalls > *ceiling.MaxModelCalls {
		b.MaxModelCalls = *ceiling.MaxModelCalls
	}
	if ceiling.MaxRepairs != nil && b.MaxRepairs > *ceiling.MaxRepairs {
		b.MaxRepairs = *ceiling.MaxRepairs
	}
	if ceiling.MaxTokens != nil && b.MaxTokens > *ceiling.MaxTokens {
		b.MaxTokens = *ceiling.MaxTokens
	}
	if ceiling.MaxEvidenceBytes != nil && b.MaxEvidenceBytes > *ceiling.MaxEvidenceBytes {
		b.MaxEvidenceBytes = *ceiling.MaxEvidenceBytes
	}
	if ceiling.MaxDuration != nil {
		if *ceiling.MaxDuration == 0 || b.MaxDuration == 0 || b.MaxDuration > *ceiling.MaxDuration {
			b.MaxDuration = *ceiling.MaxDuration
		}
	}
	if ceiling.MaxConcurrency != nil && b.EffectiveConcurrency() > *ceiling.MaxConcurrency {
		b.MaxConcurrency = *ceiling.MaxConcurrency
	}
	if ceiling.MaxRetrievalRounds != nil && b.MaxRetrievalRounds > *ceiling.MaxRetrievalRounds {
		b.MaxRetrievalRounds = *ceiling.MaxRetrievalRounds
	}
	if ceiling.MaxRetrievalToolCalls != nil && b.MaxRetrievalToolCalls > *ceiling.MaxRetrievalToolCalls {
		b.MaxRetrievalToolCalls = *ceiling.MaxRetrievalToolCalls
	}
	if ceiling.MaxRetrievalEvidenceBytes != nil && b.MaxRetrievalEvidenceBytes > *ceiling.MaxRetrievalEvidenceBytes {
		b.MaxRetrievalEvidenceBytes = *ceiling.MaxRetrievalEvidenceBytes
	}
}

func validateValidatorNames(names []string, field string) error {
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return NewError(ErrCodeInvalidConfig, fmt.Sprintf("%s contains an empty validator name", field))
		}
	}
	return nil
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func mergeUnique(first, second []string) []string {
	seen := make(map[string]struct{}, len(first)+len(second))
	out := make([]string, 0, len(first)+len(second))
	for _, s := range first {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	for _, s := range second {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func subtractStrings(in, exclude []string) []string {
	if len(in) == 0 {
		return nil
	}
	ex := make(map[string]struct{}, len(exclude))
	for _, s := range exclude {
		ex[s] = struct{}{}
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, skip := ex[s]; skip {
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

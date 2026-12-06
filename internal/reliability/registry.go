package reliability

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// PlannedCheck binds a resolved Validator with whether policy marks it required.
type PlannedCheck struct {
	Name      string
	Required  bool
	Validator Validator
}

// Registry maintains an ordered, concurrency-safe collection of named validators.
type Registry struct {
	mu         sync.RWMutex
	order      []string
	validators map[string]Validator
}

// NewRegistry creates an empty validator registry.
func NewRegistry() *Registry {
	return &Registry{
		validators: make(map[string]Validator),
	}
}

// Register adds a validator to the registry in registration order.
// It fails closed on nil validators, empty names, or duplicate names.
func (r *Registry) Register(v Validator) error {
	if v == nil {
		return NewError(ErrCodeInvalidConfig, "cannot register nil validator")
	}
	name := strings.TrimSpace(v.Name())
	if name == "" {
		return NewError(ErrCodeInvalidConfig, "cannot register validator with empty name")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.validators[name]; exists {
		return NewError(ErrCodeDuplicateValidator, fmt.Sprintf("validator %q is already registered", name))
	}
	r.order = append(r.order, name)
	r.validators[name] = v
	return nil
}

// MustRegister registers v or panics on error. Intended for startup wiring.
func (r *Registry) MustRegister(v Validator) {
	if err := r.Register(v); err != nil {
		panic(err)
	}
}

// Get looks up a validator by name.
func (r *Registry) Get(name string) (Validator, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.validators[name]
	return v, ok
}

// Names returns all registered validator names in deterministic registration order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

// Plan resolves required and optional validator names into a deterministic
// execution plan. Required validators run before optional validators, in policy
// order, deduplicated (required wins if a name appears in both lists).
// Any unknown validator name fails closed with ErrCodeUnknownValidator.
func (r *Registry) Plan(required, optional []string) ([]PlannedCheck, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	seen := make(map[string]struct{}, len(required)+len(optional))
	plan := make([]PlannedCheck, 0, len(required)+len(optional))

	for _, name := range required {
		if _, ok := seen[name]; ok {
			continue
		}
		v, ok := r.validators[name]
		if !ok {
			return nil, NewError(ErrCodeUnknownValidator, fmt.Sprintf("unknown required validator %q", name))
		}
		seen[name] = struct{}{}
		plan = append(plan, PlannedCheck{
			Name:      name,
			Required:  true,
			Validator: v,
		})
	}

	for _, name := range optional {
		if _, ok := seen[name]; ok {
			continue
		}
		v, ok := r.validators[name]
		if !ok {
			return nil, NewError(ErrCodeUnknownValidator, fmt.Sprintf("unknown optional validator %q", name))
		}
		seen[name] = struct{}{}
		plan = append(plan, PlannedCheck{
			Name:      name,
			Required:  false,
			Validator: v,
		})
	}

	return plan, nil
}

// RegisterBuiltinDeterministicValidators registers the core zero-LLM validators
// (schema, citation, tool_receipts) in deterministic order.
func (r *Registry) RegisterBuiltinDeterministicValidators(schemaOpts SchemaOptions, receiptRules ...ToolReceiptRule) error {
	for _, v := range []Validator{
		NewSchemaValidator(schemaOpts),
		NewCitationValidator(),
		NewToolReceiptValidator(receiptRules...),
	} {
		if err := r.Register(v); err != nil {
			return err
		}
	}
	return nil
}

type namespacedValidator struct {
	fullName string
	inner    Validator
}

func (n *namespacedValidator) Name() string        { return n.fullName }
func (n *namespacedValidator) Deterministic() bool { return n.inner.Deterministic() }
func (n *namespacedValidator) Validate(ctx context.Context, vctx ValidatorContext, in Input) (CheckResult, error) {
	res, err := n.inner.Validate(ctx, vctx, in)
	res.Validator = n.fullName
	return res, err
}

// RegisterApplicationValidator registers an optional application-specific
// validator under the scoped name "app:<namespace>:<validatorName>", keeping
// core LMA decoupled from external applications.
func (r *Registry) RegisterApplicationValidator(namespace string, v Validator) (string, error) {
	ns := strings.TrimSpace(namespace)
	if ns == "" || !isValidAppNamespace(ns) {
		return "", NewError(ErrCodeInvalidConfig, fmt.Sprintf("invalid application validator namespace %q", namespace))
	}
	if v == nil {
		return "", NewError(ErrCodeInvalidConfig, "cannot register nil application validator")
	}
	base := strings.TrimSpace(v.Name())
	if base == "" {
		return "", NewError(ErrCodeInvalidConfig, "cannot register application validator with empty name")
	}
	fullName := fmt.Sprintf("app:%s:%s", ns, base)
	if err := r.Register(&namespacedValidator{fullName: fullName, inner: v}); err != nil {
		return "", err
	}
	return fullName, nil
}

func isValidAppNamespace(ns string) bool {
	for _, r := range ns {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

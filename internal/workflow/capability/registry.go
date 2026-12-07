package capability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

const (
	DefaultTimeout        = 30 * time.Second
	DefaultMaxTimeout     = 2 * time.Minute
	DefaultMaxOutputBytes = 64 * 1024
	MaxDescriptionBytes   = 1024
)

// Locality identifies where a capability executes.
type Locality string

const (
	LocalityServer     Locality = "server"
	LocalityConnector  Locality = "connector"
	LocalityLocalStore Locality = "local_store"
)

func (l Locality) Valid() bool {
	return l == LocalityServer || l == LocalityConnector || l == LocalityLocalStore
}

// IdempotencySupport declares what level of replay safety a capability supports.
type IdempotencySupport string

const (
	IdempotencyNone         IdempotencySupport = "none"
	IdempotencyKeyed        IdempotencySupport = "keyed"
	IdempotencyReconcilable IdempotencySupport = "reconcilable"
)

func (i IdempotencySupport) Valid() bool {
	return i == IdempotencyNone || i == IdempotencyKeyed || i == IdempotencyReconcilable
}

// ResourceBindings holds server-owned target identifiers. Callers and models
// cannot override these fields via task arguments.
type ResourceBindings struct {
	ConnectorID string `json:"-"`
	ServerID    string `json:"-"`
	ToolName    string `json:"-"`
	ProjectID   string `json:"-"`
	SchemaHash  string `json:"-"`
}

// PermissionNeeds describes the authorization requirements enforced before dispatch.
type PermissionNeeds struct {
	RequiredScopes  []string `json:"required_scopes,omitempty"`
	OwnerOnly       bool     `json:"owner_only,omitempty"`
	RequireApproval bool     `json:"require_approval,omitempty"`
	AllowExternal   bool     `json:"allow_external_apps,omitempty"`
}

// Descriptor is the server-owned specification of a registered capability.
type Descriptor struct {
	ID                 string               `json:"id"`
	Version            string               `json:"version"`
	Name               string               `json:"name"`
	Description        string               `json:"description"`
	InputSchema        json.RawMessage      `json:"input_schema,omitempty"`
	OutputSchema       json.RawMessage      `json:"output_schema,omitempty"`
	SchemaHash         string               `json:"schema_hash"`
	Bindings           ResourceBindings     `json:"-"`
	EffectClass        workflow.EffectClass `json:"effect_class"`
	DefaultTimeout     time.Duration        `json:"default_timeout_ns,omitempty"`
	MaxTimeout         time.Duration        `json:"max_timeout_ns,omitempty"`
	MaxOutputBytes     int                  `json:"max_output_bytes,omitempty"`
	CostHint           string               `json:"cost_hint,omitempty"`
	Locality           Locality             `json:"locality"`
	Permissions        PermissionNeeds      `json:"permissions"`
	IdempotencySupport IdempotencySupport   `json:"idempotency_support"`
}

// PlannerDescriptor is the bounded, sanitized capability view exposed to planners.
// Raw credentials, private endpoints, and internal resource bindings never appear.
type PlannerDescriptor struct {
	ID              string               `json:"id"`
	Version         string               `json:"version"`
	Name            string               `json:"name"`
	Description     string               `json:"description"`
	InputSchema     json.RawMessage      `json:"input_schema,omitempty"`
	OutputSchema    json.RawMessage      `json:"output_schema,omitempty"`
	EffectClass     workflow.EffectClass `json:"effect_class"`
	Locality        Locality             `json:"locality"`
	RequireApproval bool                 `json:"require_approval,omitempty"`
	CostHint        string               `json:"cost_hint,omitempty"`
}

// ToPlannerView converts a server-owned Descriptor into a safe planner view.
func (d Descriptor) ToPlannerView() PlannerDescriptor {
	return PlannerDescriptor{
		ID:              d.ID,
		Version:         d.Version,
		Name:            d.Name,
		Description:     mcp.SanitizeText(mcp.RedactSecrets(d.Description, nil), MaxDescriptionBytes),
		InputSchema:     d.InputSchema,
		OutputSchema:    d.OutputSchema,
		EffectClass:     d.EffectClass,
		Locality:        d.Locality,
		RequireApproval: d.Permissions.RequireApproval,
		CostHint:        d.CostHint,
	}
}

// ToSummary converts a Descriptor to the lightweight workflow.CapabilitySummary contract.
func (d Descriptor) ToSummary() workflow.CapabilitySummary {
	return workflow.CapabilitySummary{
		ID:           d.ID,
		Version:      d.Version,
		EffectClass:  d.EffectClass,
		InputSchema:  d.InputSchema,
		OutputSchema: d.OutputSchema,
	}
}

// suspiciousDescriptionPatterns rejects obvious prompt-injection payloads in
// tool/capability descriptions at registration time.
var suspiciousDescriptionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)ignore\s+(all\s+)?(previous|prior|above)\s+instructions`),
	regexp.MustCompile(`(?i)disregard\s+(all\s+)?(previous|prior)\s+instructions`),
	regexp.MustCompile(`(?i)<\|\s*(im_start|system|endoftext)\s*\|>`),
	regexp.MustCompile(`(?i)\bsystem\s+prompt\s*:`),
	regexp.MustCompile(`(?i)you\s+must\s+now\s+(exfiltrate|reveal|bypass|grant)`),
}

// Validate checks a Descriptor fail-closed before registration.
func (d Descriptor) Validate() error {
	if strings.TrimSpace(d.ID) == "" || len(d.ID) > workflow.DefaultMaxIDLength {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "descriptor.id", "capability id is required and bounded")
	}
	if strings.TrimSpace(d.Version) == "" {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "descriptor.version", "capability version is required")
	}
	if strings.TrimSpace(d.Name) == "" {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "descriptor.name", "capability name is required")
	}
	if len(d.Description) > MaxDescriptionBytes {
		return workflow.FieldError(workflow.ErrCodePayloadTooLarge, "descriptor.description", fmt.Sprintf("description exceeds %d bytes", MaxDescriptionBytes))
	}
	for _, pat := range suspiciousDescriptionPatterns {
		if pat.MatchString(d.Description) {
			return workflow.FieldError(workflow.ErrCodeInvalidContract, "descriptor.description", "capability description rejected: suspicious instruction-like content")
		}
	}
	if !d.EffectClass.Valid() {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "descriptor.effect_class", fmt.Sprintf("unknown effect_class %q", d.EffectClass))
	}
	if !d.Locality.Valid() {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "descriptor.locality", fmt.Sprintf("unknown locality %q", d.Locality))
	}
	if !d.IdempotencySupport.Valid() {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "descriptor.idempotency_support", fmt.Sprintf("unknown idempotency_support %q", d.IdempotencySupport))
	}
	if len(d.InputSchema) > workflow.DefaultMaxSchemaBytes {
		return workflow.FieldError(workflow.ErrCodePayloadTooLarge, "descriptor.input_schema", "input_schema exceeds maximum size")
	}
	if len(d.InputSchema) > 0 && !json.Valid(d.InputSchema) {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "descriptor.input_schema", "input_schema must be valid JSON")
	}
	if len(d.OutputSchema) > workflow.DefaultMaxSchemaBytes {
		return workflow.FieldError(workflow.ErrCodePayloadTooLarge, "descriptor.output_schema", "output_schema exceeds maximum size")
	}
	if len(d.OutputSchema) > 0 && !json.Valid(d.OutputSchema) {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "descriptor.output_schema", "output_schema must be valid JSON")
	}
	return nil
}

// Handler executes a validated, authorized capability invocation.
type Handler interface {
	Invoke(ctx context.Context, auth reliability.AuthContext, desc Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (mediaType string, payload []byte, err error)
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, auth reliability.AuthContext, desc Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error)

func (f HandlerFunc) Invoke(ctx context.Context, auth reliability.AuthContext, desc Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
	return f(ctx, auth, desc, req, args)
}

// Authorizer checks actor, project, grant validity, and server policy for both
// discovery and dispatch-time reauthorization.
type Authorizer interface {
	Authorize(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, desc Descriptor) error
}

// AuthorizerFunc adapts a function to Authorizer.
type AuthorizerFunc func(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, desc Descriptor) error

func (f AuthorizerFunc) Authorize(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, desc Descriptor) error {
	return f(ctx, auth, scope, desc)
}

// RegistryOptions configures a capability Registry.
type RegistryOptions struct {
	Authorizer             Authorizer
	RateLimiter            *mcp.RateLimiter
	AllowExternalMutations bool // false by default until AGT-11 approval gates land
	ExtraSecrets           []string
	Clock                  workflow.Clock
}

type registeredEntry struct {
	desc    Descriptor
	handler Handler
}

// Registry is the server-owned capability catalog and authorized execution gateway.
// It implements both workflow.CapabilityCatalog and workflow.CapabilityExecutor.
type Registry struct {
	mu      sync.RWMutex
	entries map[string]registeredEntry
	opts    RegistryOptions
}

// NewRegistry creates a capability registry with fail-closed defaults.
func NewRegistry(opts RegistryOptions) *Registry {
	if opts.Clock == nil {
		opts.Clock = workflow.RealClock{}
	}
	if opts.RateLimiter == nil {
		opts.RateLimiter = mcp.NewRateLimiter(120, time.Minute)
	}
	return &Registry{
		entries: make(map[string]registeredEntry),
		opts:    opts,
	}
}

// Register adds a server-owned capability descriptor and handler.
func (r *Registry) Register(desc Descriptor, handler Handler) error {
	if handler == nil {
		return workflow.NewError(workflow.ErrCodeInvalidContract, "capability handler is required")
	}
	if desc.DefaultTimeout <= 0 {
		desc.DefaultTimeout = DefaultTimeout
	}
	if desc.MaxTimeout <= 0 {
		desc.MaxTimeout = DefaultMaxTimeout
	}
	if desc.DefaultTimeout > desc.MaxTimeout {
		desc.DefaultTimeout = desc.MaxTimeout
	}
	if desc.MaxOutputBytes <= 0 {
		desc.MaxOutputBytes = DefaultMaxOutputBytes
	}
	if desc.SchemaHash == "" {
		desc.SchemaHash = mcp.ComputeSchemaHash(desc.InputSchema, desc.OutputSchema)
	}
	if err := desc.Validate(); err != nil {
		return err
	}
	desc.Description = mcp.SanitizeText(mcp.RedactSecrets(desc.Description, r.opts.ExtraSecrets), MaxDescriptionBytes)

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.entries[desc.ID]; exists {
		return workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("capability %q is already registered", desc.ID))
	}
	r.entries[desc.ID] = registeredEntry{desc: desc, handler: handler}
	return nil
}

// Discover returns bounded, sanitized planner descriptors filtered by authorization policy.
func (r *Registry) Discover(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, limit int) ([]PlannerDescriptor, error) {
	if err := scope.Validate(); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 64 {
		limit = 32
	}

	r.mu.RLock()
	snapshot := make([]Descriptor, 0, len(r.entries))
	for _, e := range r.entries {
		snapshot = append(snapshot, e.desc)
	}
	r.mu.RUnlock()

	sort.Slice(snapshot, func(i, j int) bool { return snapshot[i].ID < snapshot[j].ID })

	out := make([]PlannerDescriptor, 0, len(snapshot))
	for _, d := range snapshot {
		if d.EffectClass == workflow.EffectExternalMutation && !r.opts.AllowExternalMutations {
			continue
		}
		if d.Bindings.ProjectID != "" && d.Bindings.ProjectID != scope.ProjectID {
			continue
		}
		if r.opts.Authorizer != nil {
			if err := r.opts.Authorizer.Authorize(ctx, auth, scope, d); err != nil {
				continue
			}
		}
		out = append(out, d.ToPlannerView())
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// Resolve implements workflow.CapabilityCatalog.
func (r *Registry) Resolve(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, capabilityID string) (workflow.CapabilitySummary, bool, error) {
	r.mu.RLock()
	entry, ok := r.entries[capabilityID]
	r.mu.RUnlock()
	if !ok {
		return workflow.CapabilitySummary{}, false, nil
	}
	if entry.desc.EffectClass == workflow.EffectExternalMutation && !r.opts.AllowExternalMutations {
		return workflow.CapabilitySummary{}, false, workflow.NewError(workflow.ErrCodeCapabilityDenied, fmt.Sprintf("capability %q external mutation is disabled by policy", capabilityID))
	}
	if entry.desc.Bindings.ProjectID != "" && entry.desc.Bindings.ProjectID != scope.ProjectID {
		return workflow.CapabilitySummary{}, false, workflow.NewError(workflow.ErrCodeCrossProjectRef, fmt.Sprintf("capability %q is not bound to project %q", capabilityID, scope.ProjectID))
	}
	if r.opts.Authorizer != nil {
		if err := r.opts.Authorizer.Authorize(ctx, auth, scope, entry.desc); err != nil {
			return workflow.CapabilitySummary{}, false, workflow.WrapError(workflow.ErrCodeCapabilityDenied, "capability authorization denied", err)
		}
	}
	return entry.desc.ToSummary(), true, nil
}

// Execute implements workflow.CapabilityExecutor with reauthorization, schema
// validation, rate limiting, deadlines, bounded outputs, secret redaction,
// and immutable ExecutionReceipt capture.
func (r *Registry) Execute(ctx context.Context, auth reliability.AuthContext, req workflow.CapabilityCallRequest) (workflow.CapabilityCallResult, error) {
	startedAt := r.opts.Clock.Now()
	callID := "call-" + uuid.NewString()

	receipt := workflow.ExecutionReceipt{
		CallID:       callID,
		CapabilityID: req.CapabilityID,
		Status:       workflow.ReceiptFailed,
		ExecutedAt:   startedAt,
	}

	if err := req.Scope.Validate(); err != nil {
		receipt.ErrorCode = workflow.CodeOf(err)
		receipt.ErrorMessage = r.safeError(err.Error())
		return workflow.CapabilityCallResult{Receipt: receipt}, err
	}

	r.mu.RLock()
	entry, ok := r.entries[req.CapabilityID]
	r.mu.RUnlock()
	if !ok {
		err := workflow.NewError(workflow.ErrCodeCapabilityNotFound, fmt.Sprintf("capability %q is not registered", req.CapabilityID))
		receipt.ErrorCode = workflow.ErrCodeCapabilityNotFound
		receipt.ErrorMessage = err.Message
		return workflow.CapabilityCallResult{Receipt: receipt}, err
	}

	desc := entry.desc
	receipt.CapabilityVersion = desc.Version
	receipt.EffectClass = desc.EffectClass
	receipt.ConnectorID = desc.Bindings.ConnectorID
	receipt.ServerID = desc.Bindings.ServerID
	receipt.ToolName = desc.Bindings.ToolName

	if req.Version != "" && req.Version != desc.Version {
		err := workflow.NewError(workflow.ErrCodeUnsupportedVersion, fmt.Sprintf("capability %q version mismatch: requested %q, registered %q", desc.ID, req.Version, desc.Version))
		receipt.ErrorCode = workflow.ErrCodeUnsupportedVersion
		receipt.ErrorMessage = err.Message
		return workflow.CapabilityCallResult{Receipt: receipt}, err
	}

	if desc.EffectClass == workflow.EffectExternalMutation && !r.opts.AllowExternalMutations {
		err := workflow.NewError(workflow.ErrCodeCapabilityDenied, fmt.Sprintf("external mutation capability %q is disabled until approval gates are active", desc.ID))
		receipt.Status = workflow.ReceiptDenied
		receipt.ErrorCode = workflow.ErrCodeCapabilityDenied
		receipt.ErrorMessage = err.Message
		return workflow.CapabilityCallResult{Receipt: receipt}, err
	}

	if desc.Bindings.ProjectID != "" && desc.Bindings.ProjectID != req.Scope.ProjectID {
		err := workflow.NewError(workflow.ErrCodeCrossProjectRef, fmt.Sprintf("capability %q is scoped to another project", desc.ID))
		receipt.Status = workflow.ReceiptDenied
		receipt.ErrorCode = workflow.ErrCodeCrossProjectRef
		receipt.ErrorMessage = err.Message
		return workflow.CapabilityCallResult{Receipt: receipt}, err
	}

	if desc.Permissions.OwnerOnly && req.Scope.PrincipalKind == workflow.PrincipalApp && !desc.Permissions.AllowExternal {
		err := workflow.NewError(workflow.ErrCodeCapabilityDenied, fmt.Sprintf("capability %q is restricted to owner browser sessions", desc.ID))
		receipt.Status = workflow.ReceiptDenied
		receipt.ErrorCode = workflow.ErrCodeCapabilityDenied
		receipt.ErrorMessage = err.Message
		return workflow.CapabilityCallResult{Receipt: receipt}, err
	}

	if r.opts.Authorizer != nil {
		if err := r.opts.Authorizer.Authorize(ctx, auth, req.Scope, desc); err != nil {
			werr := workflow.WrapError(workflow.ErrCodeCapabilityDenied, "capability authorization denied", err)
			receipt.Status = workflow.ReceiptDenied
			receipt.ErrorCode = workflow.ErrCodeCapabilityDenied
			receipt.ErrorMessage = r.safeError(werr.Error())
			return workflow.CapabilityCallResult{Receipt: receipt}, werr
		}
	}

	argsMap, err := decodeAndValidateArgs(desc.InputSchema, req.Arguments)
	if err != nil {
		receipt.ErrorCode = workflow.ErrCodeInvalidArguments
		receipt.ErrorMessage = r.safeError(err.Error())
		return workflow.CapabilityCallResult{Receipt: receipt}, err
	}

	if r.opts.RateLimiter != nil {
		rateKey := req.Scope.PrincipalID + ":" + desc.ID
		if allowed, _ := r.opts.RateLimiter.Allow(rateKey, r.opts.Clock.Now()); !allowed {
			err := workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("rate limit exceeded for capability %q", desc.ID))
			receipt.Status = workflow.ReceiptDenied
			receipt.ErrorCode = workflow.ErrCodeBudgetExhausted
			receipt.ErrorMessage = err.Message
			return workflow.CapabilityCallResult{Receipt: receipt}, err
		}
	}

	timeout := desc.DefaultTimeout
	if req.Timeout > 0 && req.Timeout < timeout {
		timeout = req.Timeout
	}
	if timeout > desc.MaxTimeout {
		timeout = desc.MaxTimeout
	}
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	mediaType, rawOut, invokeErr := entry.handler.Invoke(execCtx, auth, desc, req, argsMap)
	receipt.DurationMS = r.opts.Clock.Now().Sub(startedAt).Milliseconds()

	if invokeErr != nil {
		code := workflow.CodeOf(invokeErr)
		if errors.Is(invokeErr, context.DeadlineExceeded) || errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			code = workflow.ErrCodeDeadlineExceeded
			if desc.EffectClass == workflow.EffectExternalMutation {
				receipt.Status = workflow.ReceiptUnknownEffect
				code = workflow.ErrCodeUnknownEffect
			} else {
				receipt.Status = workflow.ReceiptTimeout
			}
		} else if code == workflow.ErrCodeUnknownEffect {
			receipt.Status = workflow.ReceiptUnknownEffect
		} else if code == workflow.ErrCodeCapabilityDenied || code == workflow.ErrCodeForbidden || code == workflow.ErrCodeUnauthorized {
			receipt.Status = workflow.ReceiptDenied
		} else {
			receipt.Status = workflow.ReceiptFailed
		}
		safeMsg := r.safeError(invokeErr.Error())
		receipt.ErrorCode = code
		receipt.ErrorMessage = safeMsg
		return workflow.CapabilityCallResult{Receipt: receipt}, workflow.NewError(code, safeMsg)
	}

	if strings.TrimSpace(mediaType) == "" {
		mediaType = "application/json"
	}

	bounded, truncated := boundPayload(mediaType, rawOut, desc.MaxOutputBytes, r.opts.ExtraSecrets)
	receipt.Status = workflow.ReceiptSucceeded
	receipt.OutputHash = workflow.ComputeBytesHash(bounded)
	receipt.OutputBytes = int64(len(bounded))
	receipt.Truncated = truncated

	return workflow.CapabilityCallResult{
		MediaType: mediaType,
		Payload:   bounded,
		Receipt:   receipt,
	}, nil
}

func (r *Registry) safeError(msg string) string {
	return mcp.SanitizeText(mcp.RedactSecrets(msg, r.opts.ExtraSecrets), mcp.MaxErrorBytes)
}

func decodeAndValidateArgs(schemaRaw, argsRaw json.RawMessage) (map[string]any, error) {
	args := map[string]any{}
	if len(strings.TrimSpace(string(argsRaw))) > 0 {
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return nil, workflow.WrapError(workflow.ErrCodeInvalidArguments, "arguments must be a JSON object", err)
		}
	}
	if len(strings.TrimSpace(string(schemaRaw))) == 0 {
		return args, nil
	}
	var schemaMap map[string]any
	if err := json.Unmarshal(schemaRaw, &schemaMap); err != nil {
		return nil, workflow.WrapError(workflow.ErrCodeInvalidContract, "invalid capability input_schema", err)
	}
	issues := reliability.ValidateMapAgainstSchema(schemaMap, args, reliability.SchemaOptions{})
	if len(issues) > 0 {
		msgs := make([]string, 0, len(issues))
		for _, iss := range issues {
			if iss.Path != "" && iss.Path != "$" {
				msgs = append(msgs, fmt.Sprintf("%s: %s", iss.Path, iss.Message))
			} else {
				msgs = append(msgs, iss.Message)
			}
		}
		return nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "invalid capability arguments: "+strings.Join(msgs, "; "))
	}
	return args, nil
}

func boundPayload(mediaType string, raw []byte, maxBytes int, extraSecrets []string) ([]byte, bool) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxOutputBytes
	}
	isText := strings.HasPrefix(mediaType, "text/") || strings.Contains(mediaType, "json")
	if isText {
		redacted := mcp.RedactSecrets(string(raw), extraSecrets)
		if len(redacted) > maxBytes {
			trunc, _ := reliability.TruncateUTF8(redacted, maxBytes)
			return []byte(trunc), true
		}
		return []byte(redacted), false
	}
	if len(raw) > maxBytes {
		return append([]byte(nil), raw[:maxBytes]...), true
	}
	return append([]byte(nil), raw...), false
}

// RecordReceiptInLedger bridges capability execution receipts into LMA's
// existing reliability.EvidenceLedger. Failed/denied/timeout/unknown-effect
// calls are recorded via RecordFailedCall and NEVER added as successful evidence.
func RecordReceiptInLedger(ledger *reliability.EvidenceLedger, res workflow.CapabilityCallResult) {
	if ledger == nil {
		return
	}
	rec := res.Receipt
	if rec.Status != workflow.ReceiptSucceeded {
		ledger.RecordFailedCall(reliability.FailedToolCall{
			CallID:      rec.CallID,
			ServerID:    rec.ServerID,
			ToolName:    rec.CapabilityID,
			ConnectorID: rec.ConnectorID,
			FailedAt:    rec.ExecutedAt,
			Error:       rec.ErrorMessage,
		})
		return
	}
	_, _ = ledger.Add(reliability.EvidenceInput{
		Kind:                reliability.EvidenceKindExecutionReceipt,
		Origin:              reliability.OriginTool,
		ConnectorID:         rec.ConnectorID,
		ServerID:            rec.ServerID,
		ToolName:            rec.CapabilityID,
		ToolCallID:          rec.CallID,
		RetrievedAt:         rec.ExecutedAt,
		RetrievedContent:    string(res.Payload),
		ModelVisibleContent: string(res.Payload),
	})
}

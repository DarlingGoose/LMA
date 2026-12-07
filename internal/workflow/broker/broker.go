package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/workflow"
)

// BrokerAuditEntry records a broker access decision without ever containing raw secret bytes.
type BrokerAuditEntry struct {
	Timestamp   time.Time `json:"timestamp"`
	RunID       string    `json:"run_id,omitempty"`
	ProjectID   string    `json:"project_id"`
	PrincipalID string    `json:"principal_id"`
	SecretID    string    `json:"secret_id"`
	Provider    string    `json:"provider"`
	Operation   string    `json:"operation"`
	TargetID    string    `json:"target_id"`
	Origin      string    `json:"origin"`
	Allowed     bool      `json:"allowed"`
	Reason      string    `json:"reason,omitempty"`
}

// BrokerUseRequest is a typed request to execute a specific provider operation
// using a vaulted credential. Raw URLs, arbitrary HTTP forwarding, and shell
// injection are prohibited.
type BrokerUseRequest struct {
	RunID      string         `json:"run_id"`
	Scope      workflow.Scope `json:"scope"`
	SecretRef  SecretRef      `json:"secret_ref"`
	Provider   string         `json:"provider"`
	Origin     string         `json:"origin"`    // canonical scheme://host[:port], no userinfo/path
	TargetID   string         `json:"target_id"` // immutable repo or resource ID
	Operation  string         `json:"operation"` // typed operation name (e.g. git.clone, git.push, mock.ping)
	Parameters map[string]any `json:"parameters,omitempty"`
}

// BrokerUseResult is the redacted structured receipt returned by a provider adapter.
type BrokerUseResult struct {
	Provider   string          `json:"provider"`
	Operation  string          `json:"operation"`
	TargetID   string          `json:"target_id"`
	Receipt    json.RawMessage `json:"receipt"`
	ExecutedAt time.Time       `json:"executed_at"`
}

// ProviderAdapter executes a typed operation inside the trusted broker process
// boundary. The adapter receives raw secret bytes ONLY for the duration of the
// call and must never return them in the receipt or error.
type ProviderAdapter interface {
	ProviderName() string
	Execute(ctx context.Context, req BrokerUseRequest, secret []byte) (json.RawMessage, error)
}

// CredentialBroker mediates all credentialed provider operations so secrets
// never enter model-visible context, tool logs, or untrusted sandboxes.
type CredentialBroker struct {
	mu       sync.Mutex
	vault    *SecretVault
	adapters map[string]ProviderAdapter
	audit    []BrokerAuditEntry
	clock    workflow.Clock
}

// NewCredentialBroker constructs a generic CredentialBroker.
func NewCredentialBroker(vault *SecretVault, clock workflow.Clock) (*CredentialBroker, error) {
	if vault == nil {
		return nil, workflow.NewError(workflow.ErrCodeInvalidContract, "credential broker requires a SecretVault")
	}
	if clock == nil {
		clock = workflow.RealClock{}
	}
	return &CredentialBroker{
		vault:    vault,
		adapters: make(map[string]ProviderAdapter),
		clock:    clock,
	}, nil
}

// RegisterAdapter registers a provider adapter (e.g. github, gitlab, mock).
func (b *CredentialBroker) RegisterAdapter(adapter ProviderAdapter) error {
	if adapter == nil || strings.TrimSpace(adapter.ProviderName()) == "" {
		return workflow.FieldError(workflow.ErrCodeInvalidContract, "adapter", "valid provider adapter required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.adapters[strings.ToLower(strings.TrimSpace(adapter.ProviderName()))] = adapter
	return nil
}

// Execute validates destination origin, actor/project ownership, secret version,
// allowed target/operation, decrypts the credential strictly inside the broker
// boundary, invokes the typed adapter, scrubs any accidental secret echoes from
// the response/error, and wipes the plaintext slice before returning.
func (b *CredentialBroker) Execute(ctx context.Context, req BrokerUseRequest) (BrokerUseResult, error) {
	providerKey := strings.ToLower(strings.TrimSpace(req.Provider))

	// 1. Validate canonical origin (reject userinfo, SSRF loopback/metadata, non-HTTPS, path/query).
	canonOrigin, err := ValidateCanonicalOrigin(req.Origin)
	if err != nil {
		b.recordAudit(req, false, err.Error())
		return BrokerUseResult{}, err
	}

	b.mu.Lock()
	adapter, hasAdapter := b.adapters[providerKey]
	b.mu.Unlock()
	if !hasAdapter {
		err := workflow.NewError(workflow.ErrCodeCapabilityDenied, fmt.Sprintf("no broker adapter registered for provider %q", req.Provider))
		b.recordAudit(req, false, err.Error())
		return BrokerUseResult{}, err
	}

	// 2. Decrypt credential strictly inside trusted broker boundary (verifies owner, project, active, expiry, local online, AEAD).
	meta, secretBytes, err := b.vault.openForBroker(req.Scope.ProjectID, req.Scope.PrincipalID, req.SecretRef.ID)
	if err != nil {
		b.recordAudit(req, false, err.Error())
		return BrokerUseResult{}, err
	}
	defer func() {
		for i := range secretBytes {
			secretBytes[i] = 0
		}
	}()

	// 3. Verify version, provider, canonical origin, immutable target, and operation.
	if req.SecretRef.Version > 0 && meta.Version != req.SecretRef.Version {
		err := workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("credential version mismatch: expected %d, actual %d", req.SecretRef.Version, meta.Version))
		b.recordAudit(req, false, err.Error())
		return BrokerUseResult{}, err
	}
	if meta.Provider != providerKey {
		err := workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("credential provider %q does not match requested %q", meta.Provider, providerKey))
		b.recordAudit(req, false, err.Error())
		return BrokerUseResult{}, err
	}
	if !containsString(meta.AllowedOrigins, canonOrigin) {
		err := workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("origin %q is not authorized for credential %s", canonOrigin, meta.ID))
		b.recordAudit(req, false, err.Error())
		return BrokerUseResult{}, err
	}
	if len(meta.AllowedTargets) > 0 && !containsString(meta.AllowedTargets, req.TargetID) {
		err := workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("target %q is not authorized for credential %s", req.TargetID, meta.ID))
		b.recordAudit(req, false, err.Error())
		return BrokerUseResult{}, err
	}
	if !containsString(meta.AllowedOperations, req.Operation) {
		err := workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("operation %q is not authorized for credential %s", req.Operation, meta.ID))
		b.recordAudit(req, false, err.Error())
		return BrokerUseResult{}, err
	}

	// 4. Execute typed provider operation.
	rawReceipt, execErr := adapter.Execute(ctx, req, secretBytes)

	// 5. Defense-in-depth canary scrubbing: never allow secret bytes to escape in receipts or errors.
	secretStr := string(secretBytes)
	if execErr != nil {
		safeMsg := scrubSecret(mcp.RedactSecrets(execErr.Error(), nil), secretStr)
		b.recordAudit(req, false, safeMsg)
		return BrokerUseResult{}, workflow.NewError(workflow.CodeOf(execErr), safeMsg)
	}
	if secretStr != "" && strings.Contains(string(rawReceipt), secretStr) {
		err := workflow.NewError(workflow.ErrCodeValidationFailed, "broker blocked provider receipt containing raw secret material")
		b.recordAudit(req, false, err.Error())
		return BrokerUseResult{}, err
	}

	b.recordAudit(req, true, "executed")
	return BrokerUseResult{
		Provider:   providerKey,
		Operation:  req.Operation,
		TargetID:   req.TargetID,
		Receipt:    rawReceipt,
		ExecutedAt: b.clock.Now().UTC(),
	}, nil
}

// AuditLog returns a copy of the redacted broker audit trail.
func (b *CredentialBroker) AuditLog() []BrokerAuditEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]BrokerAuditEntry, len(b.audit))
	copy(out, b.audit)
	return out
}

func (b *CredentialBroker) recordAudit(req BrokerUseRequest, allowed bool, reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.audit = append(b.audit, BrokerAuditEntry{
		Timestamp:   b.clock.Now().UTC(),
		RunID:       req.RunID,
		ProjectID:   req.Scope.ProjectID,
		PrincipalID: req.Scope.PrincipalID,
		SecretID:    req.SecretRef.ID,
		Provider:    req.Provider,
		Operation:   req.Operation,
		TargetID:    req.TargetID,
		Origin:      req.Origin,
		Allowed:     allowed,
		Reason:      mcp.RedactSecrets(reason, nil),
	})
}

// ValidateCanonicalOrigin enforces strict HTTPS origin binding and rejects
// userinfo URLs, paths/queries, non-HTTPS protocols, and SSRF loopback/metadata hosts.
func ValidateCanonicalOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "origin", "valid canonical HTTPS origin required")
	}
	if strings.ToLower(u.Scheme) != "https" {
		return "", workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("unapproved protocol %q: only https is allowed", u.Scheme))
	}
	if u.User != nil {
		return "", workflow.NewError(workflow.ErrCodeForbidden, "userinfo in origin URL is forbidden")
	}
	if u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
		return "", workflow.NewError(workflow.ErrCodeForbidden, "origin must not include path, query, or fragment")
	}
	host := strings.ToLower(u.Hostname())
	for _, blocked := range []string{"localhost", "127.0.0.1", "::1", "169.254.169.254", "metadata.google.internal", "0.0.0.0"} {
		if host == blocked || strings.HasSuffix(host, "."+blocked) {
			return "", workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("SSRF/loopback origin host %q is forbidden", host))
		}
	}
	return "https://" + strings.ToLower(u.Host), nil
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func scrubSecret(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[REDACTED_SECRET]")
}

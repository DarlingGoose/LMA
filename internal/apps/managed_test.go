package apps

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestExecuteManagedInferenceContractsAndGuards(t *testing.T) {
	grant := AppGrant{
		ID:             "grant-1",
		AppID:          "jpn-learning",
		UserID:         "user-1",
		ConnectorID:    "conn-1",
		ModelAllowlist: []string{"llama3.1:8b", "qwen2.5:14b"},
		Scopes:         []string{string(authz.ModelUse)},
		Status:         "active",
	}
	principal := authz.Principal{Kind: authz.AppPrincipal, UserID: "user-1", AppID: "jpn-learning"}
	connRec := tunnel.ConnectorRecord{ID: "conn-1", OwnerUserID: "user-1", Connected: true, Healthy: true}

	schema := json.RawMessage(`{
		"type": "object",
		"required": ["word", "reading"],
		"additionalProperties": false,
		"properties": {
			"word": {"type": "string", "minLength": 1},
			"reading": {"type": "string", "minLength": 1}
		}
	}`)

	t.Run("valid structured extraction returns 200 with report and usage", func(t *testing.T) {
		mode := reliability.ModeFast
		profile := reliability.ProfileExtraction
		req := ManagedInferenceRequest{
			Model:  "llama3.1:8b",
			Prompt: "Extract vocabulary entry",
			Schema: schema,
			References: []ManagedReferenceInput{
				{Title: "Lesson 1", Content: "猫 (ねこ) means cat."},
			},
			Reliability: &ManagedReliabilityOptions{
				Mode:    &mode,
				Profile: &profile,
			},
		}
		pol, err := resolveManagedPolicy(req)
		if err != nil {
			t.Fatalf("resolveManagedPolicy error: %v", err)
		}

		invoker := func(_ context.Context, _ authz.Principal, _, _ string, _ []map[string]any, _ json.RawMessage, _ *float64, _ int) (string, int, int, error) {
			return `{"word":"猫","reading":"ねこ"}`, 40, 15, nil
		}
		status, resp := executeManagedInference(context.Background(), req, pol, grant, principal, connRec, "", Store{}, invoker)
		if status != http.StatusOK || resp.Action != reliability.ResolutionAccepted {
			t.Fatalf("got status=%d action=%q err=%q", status, resp.Action, resp.ErrorMessage)
		}
		if resp.Content != `{"word":"猫","reading":"ねこ"}` {
			t.Fatalf("unexpected content: %q", resp.Content)
		}
		if resp.Usage.Tokens != 55 || resp.Usage.ModelCalls != 1 {
			t.Fatalf("unexpected usage: %+v", resp.Usage)
		}
	})

	t.Run("schema failure in strict mode returns 422 with zero rejected draft leakage", func(t *testing.T) {
		mode := reliability.ModeStrict
		req := ManagedInferenceRequest{
			Model:       "llama3.1:8b",
			Prompt:      "Extract vocabulary entry",
			Schema:      schema,
			Reliability: &ManagedReliabilityOptions{Mode: &mode},
		}
		pol, _ := resolveManagedPolicy(req)
		pol.OnFailure = reliability.FailureActionReject

		invoker := func(_ context.Context, _ authz.Principal, _, _ string, _ []map[string]any, _ json.RawMessage, _ *float64, _ int) (string, int, int, error) {
			return `{"word":"SECRET_INVALID_DRAFT","extra":true}`, 30, 10, nil
		}
		status, resp := executeManagedInference(context.Background(), req, pol, grant, principal, connRec, "", Store{}, invoker)
		if status != http.StatusUnprocessableEntity || resp.Action != reliability.ResolutionRejected {
			t.Fatalf("got status=%d action=%q, want 422/rejected", status, resp.Action)
		}
		if resp.Content != "" || strings.Contains(resp.ErrorMessage, "SECRET_INVALID_DRAFT") {
			t.Fatalf("rejected draft leaked: content=%q err=%q", resp.Content, resp.ErrorMessage)
		}
	})

	t.Run("bogus citation in strict mode rejected without draft leakage", func(t *testing.T) {
		mode := reliability.ModeStrict
		req := ManagedInferenceRequest{
			Model:       "llama3.1:8b",
			Prompt:      "Summarize",
			References:  []ManagedReferenceInput{{Title: "Ref", Content: "Tokyo is in Japan."}},
			Reliability: &ManagedReliabilityOptions{Mode: &mode},
		}
		pol, _ := resolveManagedPolicy(req)
		pol.OnFailure = reliability.FailureActionReject

		invoker := func(_ context.Context, _ authz.Principal, _, _ string, _ []map[string]any, _ json.RawMessage, _ *float64, _ int) (string, int, int, error) {
			return "LEAKED_TEXT [ev-999]", 20, 10, nil
		}
		status, resp := executeManagedInference(context.Background(), req, pol, grant, principal, connRec, "", Store{}, invoker)
		if status != http.StatusUnprocessableEntity || resp.Content != "" {
			t.Fatalf("expected 422 with empty content, got status=%d content=%q", status, resp.Content)
		}
	})

	t.Run("resolver enforces app grant model allowlist and blocks cross-device", func(t *testing.T) {
		res := appManagedResolver{
			grant:         grant,
			connRec:       connRec,
			primaryModel:  "llama3.1:8b",
			verifierModel: "ungranted-model:70b",
			now:           func() (t time.Time) { return },
		}
		if _, err := res.Resolve(context.Background(), nil, reliability.ModelResolveRequest{AllowCrossDevice: true}); reliability.CodeOf(err) != reliability.ErrCodeCrossDeviceDenied {
			t.Fatalf("expected ErrCodeCrossDeviceDenied, got %v", err)
		}
		if _, err := res.Resolve(context.Background(), nil, reliability.ModelResolveRequest{Role: reliability.RoleVerification}); reliability.CodeOf(err) != reliability.ErrCodeAuthDenied {
			t.Fatalf("expected ErrCodeAuthDenied for ungranted verifier model, got %v", err)
		}
	})

	t.Run("cancellation returns 408 timeout", func(t *testing.T) {
		mode := reliability.ModeFast
		req := ManagedInferenceRequest{
			Model:       "llama3.1:8b",
			Prompt:      "Translate",
			Reliability: &ManagedReliabilityOptions{Mode: &mode},
		}
		pol, _ := resolveManagedPolicy(req)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		invoker := func(ctx context.Context, _ authz.Principal, _, _ string, _ []map[string]any, _ json.RawMessage, _ *float64, _ int) (string, int, int, error) {
			return "", 0, 0, ctx.Err()
		}
		status, resp := executeManagedInference(ctx, req, pol, grant, principal, connRec, "", Store{}, invoker)
		if status != http.StatusRequestTimeout || resp.ErrorCode != reliability.ErrCodeCanceled {
			t.Fatalf("expected 408/canceled, got status=%d code=%q", status, resp.ErrorCode)
		}
	})
}

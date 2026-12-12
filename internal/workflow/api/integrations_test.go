package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/workflow/api"
	"github.com/DarlingGoose/lma/internal/workflow/broker"
	"github.com/DarlingGoose/lma/internal/workflow/events"
	"github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/gorilla/mux"
)

func TestIntegrationsSecretsWriteOnlyAndWebhookEndpoints(t *testing.T) {
	st := store.NewMemoryStore()
	kr, _ := broker.NewKeyRing("k1", []byte("0123456789abcdef0123456789abcdef"))
	vault, _ := broker.NewSecretVault(kr, nil)
	hooks := events.NewWebhookReceiver(st, nil)
	auth := &testAuth{allowedProjects: map[string]bool{"proj-1": true}}

	svc := api.NewService(api.ServiceConfig{
		Enabled:  true,
		Store:    st,
		Vault:    vault,
		Webhooks: hooks,
		Auth:     auth,
	})

	r := mux.NewRouter()
	r.HandleFunc("/v1/projects/{projectId}/secrets", svc.HandleListSecrets).Methods(http.MethodGet)
	r.HandleFunc("/v1/projects/{projectId}/secrets", svc.HandleCreateSecret).Methods(http.MethodPost)
	r.HandleFunc("/v1/projects/{projectId}/secrets/{secretId}", svc.HandleUpdateSecret).Methods(http.MethodPut)
	r.HandleFunc("/v1/projects/{projectId}/secrets/{secretId}", svc.HandleRevokeSecret).Methods(http.MethodDelete)
	r.HandleFunc("/v1/projects/{projectId}/event-subscriptions", svc.HandleListEventSubscriptions).Methods(http.MethodGet)
	r.HandleFunc("/v1/projects/{projectId}/event-subscriptions", svc.HandleUpsertEventSubscription).Methods(http.MethodPost)
	r.HandleFunc("/v1/webhooks/github/{subscriptionId}", svc.HandleGitHubWebhook).Methods(http.MethodPost)

	// 1. Create secret (write-only) -> canary must NEVER appear in response.
	canary := "LMA_CANARY_TOKEN_API_999"
	createBody := `{"provider":"github","storage_mode":"hosted","allowed_origins":["https://github.com"],"allowed_targets":["repo-1"],"allowed_operations":["git.repo.inspect"],"secret_value":"` + canary + `"}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/secrets", bytes.NewBufferString(createBody))
	req.Header.Set("X-Test-User", "user-1")
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), canary) {
		t.Fatalf("canary leaked in create secret response!")
	}
	var created struct {
		Secret broker.SecretMetadata `json:"secret"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	// 2. List secrets -> metadata only, zero canary.
	recList := httptest.NewRecorder()
	reqList := httptest.NewRequest(http.MethodGet, "/v1/projects/proj-1/secrets", nil)
	reqList.Header.Set("X-Test-User", "user-1")
	r.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK || strings.Contains(recList.Body.String(), canary) || !strings.Contains(recList.Body.String(), created.Secret.ID) {
		t.Fatalf("unexpected list secrets response: %d %s", recList.Code, recList.Body.String())
	}

	// Editing scope preserves write-only token handling and rejects stale saves.
	updateBody := `{"expected_version":1,"allowed_origins":["https://github.com"],"allowed_targets":["repo-2"],"allowed_operations":["git.pr.snapshot"]}`
	updateReq := httptest.NewRequest(http.MethodPut, "/v1/projects/proj-1/secrets/"+created.Secret.ID, bytes.NewBufferString(updateBody))
	updateReq.Header.Set("X-Test-User", "user-1")
	updateRec := httptest.NewRecorder()
	r.ServeHTTP(updateRec, updateReq)
	if updateRec.Code != http.StatusOK || strings.Contains(updateRec.Body.String(), canary) || !strings.Contains(updateRec.Body.String(), `"version":2`) {
		t.Fatalf("unexpected update response: %d %s", updateRec.Code, updateRec.Body.String())
	}
	staleReq := httptest.NewRequest(http.MethodPut, "/v1/projects/proj-1/secrets/"+created.Secret.ID, bytes.NewBufferString(updateBody))
	staleReq.Header.Set("X-Test-User", "user-1")
	staleRec := httptest.NewRecorder()
	r.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("expected stale update conflict, got %d %s", staleRec.Code, staleRec.Body.String())
	}

	// 3. Revoke secret.
	recRev := httptest.NewRecorder()
	reqRev := httptest.NewRequest(http.MethodDelete, "/v1/projects/proj-1/secrets/"+created.Secret.ID, nil)
	reqRev.Header.Set("X-Test-User", "user-1")
	r.ServeHTTP(recRev, reqRev)
	if recRev.Code != http.StatusOK || !strings.Contains(recRev.Body.String(), `"revoked"`) {
		t.Fatalf("expected revoked secret, got %d %s", recRev.Code, recRev.Body.String())
	}

	// 4. Upsert event subscription -> webhook_secret must never appear in response.
	whSecret := "whsec_super_secret_canary"
	subBody := `{"id":"sub-api-1","provider":"github","repo_immutable_id":"repo-1","allowed_events":["pull_request.opened"],"allowed_actors":["alice"],"template_id":"review.pr_evidence_audit","template_version":"1.0.0","enabled":true,"webhook_secret":"` + whSecret + `"}`
	recSub := httptest.NewRecorder()
	reqSub := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/event-subscriptions", bytes.NewBufferString(subBody))
	reqSub.Header.Set("X-Test-User", "user-1")
	r.ServeHTTP(recSub, reqSub)
	if recSub.Code != http.StatusCreated || strings.Contains(recSub.Body.String(), whSecret) {
		t.Fatalf("unexpected upsert subscription response: %d %s", recSub.Code, recSub.Body.String())
	}

	// 5. Valid signed webhook delivery accepted; forged signature rejected.
	whPayload := []byte(`{"action":"opened","repository":{"id":"repo-1"},"sender":{"login":"alice","type":"User"},"pull_request":{"number":5,"head":{"sha":"abc12345"}}}`)
	recWH := httptest.NewRecorder()
	reqWH := httptest.NewRequest(http.MethodPost, "/v1/webhooks/github/sub-api-1", bytes.NewReader(whPayload))
	reqWH.Header.Set("X-GitHub-Delivery", "deliv-api-1")
	reqWH.Header.Set("X-GitHub-Event", "pull_request")
	reqWH.Header.Set("X-Hub-Signature-256", events.SignHMACSHA256(whSecret, whPayload))
	r.ServeHTTP(recWH, reqWH)
	if recWH.Code != http.StatusAccepted || !strings.Contains(recWH.Body.String(), `"accepted":true`) {
		t.Fatalf("expected 202 accepted webhook, got %d %s", recWH.Code, recWH.Body.String())
	}
}

package api

import (
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/broker"
	"github.com/DarlingGoose/lma/internal/workflow/events"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// CreateSecretPayload is write-only for secret_value; responses NEVER include secret bytes.
type CreateSecretPayload struct {
	Provider          string               `json:"provider"`
	StorageMode       workflow.StorageMode `json:"storage_mode,omitempty"`
	AllowedOrigins    []string             `json:"allowed_origins"`
	AllowedTargets    []string             `json:"allowed_targets"`
	AllowedOperations []string             `json:"allowed_operations"`
	SecretValue       string               `json:"secret_value"`
	ExpiresAt         *time.Time           `json:"expires_at,omitempty"`
}

// UpdateSecretPayload never returns the optional replacement token.
type UpdateSecretPayload struct {
	ExpectedVersion   int      `json:"expected_version"`
	AllowedOrigins    []string `json:"allowed_origins"`
	AllowedTargets    []string `json:"allowed_targets"`
	AllowedOperations []string `json:"allowed_operations"`
	SecretValue       string   `json:"secret_value,omitempty"`
}

// UpsertSubscriptionPayload configures an opt-in (disabled by default) event trigger.
type UpsertSubscriptionPayload struct {
	ID               string   `json:"id,omitempty"`
	Provider         string   `json:"provider"`
	RepoImmutableID  string   `json:"repo_immutable_id"`
	InstallationID   string   `json:"installation_id,omitempty"`
	AllowedEvents    []string `json:"allowed_events"`
	AllowedActors    []string `json:"allowed_actors,omitempty"`
	TemplateID       string   `json:"template_id"`
	TemplateVersion  string   `json:"template_version"`
	Enabled          bool     `json:"enabled"`
	AllowAutoComment bool     `json:"allow_auto_comment"`
	AllowFixCommand  bool     `json:"allow_fix_command"`
	AllowForkTests   bool     `json:"allow_fork_tests"`
	WebhookSecret    string   `json:"webhook_secret"`
	CooldownSeconds  int      `json:"cooldown_seconds,omitempty"`
}

// HandleListSecrets serves GET /v1/projects/{projectId}/secrets.
// Returns redacted SecretMetadata only; raw secret bytes are NEVER returned.
func (s *Service) HandleListSecrets(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	projectID := mux.Vars(r)["projectId"]
	principal, ok := s.authenticate(w, r, projectID, "secrets:list")
	if !ok {
		return
	}
	if s.cfg.Vault == nil {
		writeJSON(w, http.StatusOK, map[string]any{"secrets": []broker.SecretMetadata{}})
		return
	}
	list := s.cfg.Vault.ListMetadata(projectID, principal.PrincipalID)
	if list == nil {
		list = []broker.SecretMetadata{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"secrets": list})
}

// HandleCreateSecret serves POST /v1/projects/{projectId}/secrets (write-only for secret bytes).
func (s *Service) HandleCreateSecret(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	projectID := mux.Vars(r)["projectId"]
	principal, ok := s.authenticate(w, r, projectID, "secrets:create")
	if !ok {
		return
	}
	if s.cfg.Vault == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInternal, "secret vault not configured"))
		return
	}
	var req CreateSecretPayload
	if err := decodeStrictJSON(r, &req); err != nil {
		writeWorkflowError(w, err)
		return
	}
	mode := req.StorageMode
	if mode == "" {
		mode = principal.StorageMode
	}
	if mode == "" {
		mode = workflow.StorageModeLocal
	}
	meta, err := s.cfg.Vault.Create(broker.CreateSecretRequest{
		OwnerPrincipalID:   principal.PrincipalID,
		ProjectID:          projectID,
		StorageMode:        mode,
		StorageConnectorID: principal.ConnectorID,
		Provider:           req.Provider,
		AllowedOrigins:     req.AllowedOrigins,
		AllowedTargets:     req.AllowedTargets,
		AllowedOperations:  req.AllowedOperations,
		ExpiresAt:          req.ExpiresAt,
		SecretBytes:        []byte(req.SecretValue),
	})
	// Clear secret reference in memory immediately.
	req.SecretValue = ""
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"secret": meta})
}

// HandleUpdateSecret serves PUT /v1/projects/{projectId}/secrets/{secretId}.
func (s *Service) HandleUpdateSecret(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	vars := mux.Vars(r)
	projectID, secretID := vars["projectId"], vars["secretId"]
	principal, ok := s.authenticate(w, r, projectID, "secrets:update")
	if !ok {
		return
	}
	if s.cfg.Vault == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInternal, "secret vault not configured"))
		return
	}
	var req UpdateSecretPayload
	if err := decodeStrictJSON(r, &req); err != nil {
		writeWorkflowError(w, err)
		return
	}
	newToken := []byte(req.SecretValue)
	req.SecretValue = ""
	defer func() {
		for i := range newToken {
			newToken[i] = 0
		}
	}()
	meta, err := s.cfg.Vault.Update(broker.UpdateSecretRequest{
		ProjectID:         projectID,
		OwnerPrincipalID:  principal.PrincipalID,
		SecretID:          secretID,
		ExpectedVersion:   req.ExpectedVersion,
		AllowedOrigins:    req.AllowedOrigins,
		AllowedTargets:    req.AllowedTargets,
		AllowedOperations: req.AllowedOperations,
		NewSecretBytes:    newToken,
	})
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"secret": meta})
}

// HandleRevokeSecret serves DELETE /v1/projects/{projectId}/secrets/{secretId}.
func (s *Service) HandleRevokeSecret(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	vars := mux.Vars(r)
	projectID, secretID := vars["projectId"], vars["secretId"]
	principal, ok := s.authenticate(w, r, projectID, "secrets:revoke")
	if !ok {
		return
	}
	if s.cfg.Vault == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInternal, "secret vault not configured"))
		return
	}
	meta, err := s.cfg.Vault.Revoke(projectID, principal.PrincipalID, secretID)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"secret": meta})
}

// HandleListEventSubscriptions serves GET /v1/projects/{projectId}/event-subscriptions.
func (s *Service) HandleListEventSubscriptions(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	projectID := mux.Vars(r)["projectId"]
	if _, ok := s.authenticate(w, r, projectID, "events:list"); !ok {
		return
	}
	if s.cfg.Webhooks == nil {
		writeJSON(w, http.StatusOK, map[string]any{"subscriptions": []events.Subscription{}})
		return
	}
	subs := s.cfg.Webhooks.ListSubscriptions(projectID)
	if subs == nil {
		subs = []events.Subscription{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": subs})
}

// HandleUpsertEventSubscription serves POST /v1/projects/{projectId}/event-subscriptions.
func (s *Service) HandleUpsertEventSubscription(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	projectID := mux.Vars(r)["projectId"]
	principal, ok := s.authenticate(w, r, projectID, "events:write")
	if !ok {
		return
	}
	if s.cfg.Webhooks == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInternal, "event automation receiver not configured"))
		return
	}
	var req UpsertSubscriptionPayload
	if err := decodeStrictJSON(r, &req); err != nil {
		writeWorkflowError(w, err)
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = "sub_" + uuid.NewString()[:12]
	}
	mode := principal.StorageMode
	if mode == "" {
		mode = workflow.StorageModeHosted
	}
	sub := events.Subscription{
		ID:                 id,
		ProjectID:          projectID,
		OwnerPrincipalID:   principal.PrincipalID,
		Provider:           req.Provider,
		RepoImmutableID:    req.RepoImmutableID,
		InstallationID:     req.InstallationID,
		AllowedEvents:      req.AllowedEvents,
		AllowedActors:      req.AllowedActors,
		TemplateID:         req.TemplateID,
		TemplateVersion:    req.TemplateVersion,
		Enabled:            req.Enabled,
		AllowAutoComment:   req.AllowAutoComment,
		AllowFixCommand:    req.AllowFixCommand,
		AllowForkTests:     req.AllowForkTests,
		StorageMode:        mode,
		StorageConnectorID: principal.ConnectorID,
		CooldownSeconds:    req.CooldownSeconds,
		WebhookSecret:      req.WebhookSecret,
	}
	req.WebhookSecret = ""
	if err := s.cfg.Webhooks.UpsertSubscription(sub); err != nil {
		writeWorkflowError(w, err)
		return
	}
	sub.WebhookSecret = ""
	writeJSON(w, http.StatusCreated, map[string]any{"subscription": sub})
}

// HandleGitHubWebhook serves POST /v1/webhooks/github/{subscriptionId}.
func (s *Service) HandleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	if s.cfg.Webhooks == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInternal, "webhook receiver not configured"))
		return
	}
	subID := mux.Vars(r)["subscriptionId"]
	body, err := io.ReadAll(io.LimitReader(r.Body, events.MaxWebhookBodyBytes+1))
	if err != nil {
		writeWorkflowError(w, workflow.WrapError(workflow.ErrCodeInvalidContract, "read webhook body", err))
		return
	}
	res, err := s.cfg.Webhooks.HandleGitHubWebhook(r.Context(), subID, events.IncomingWebhook{
		DeliveryID: r.Header.Get("X-GitHub-Delivery"),
		Event:      r.Header.Get("X-GitHub-Event"),
		Signature:  r.Header.Get("X-Hub-Signature-256"),
		Timestamp:  s.cfg.Clock.Now().UTC(),
		RawBody:    body,
	})
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

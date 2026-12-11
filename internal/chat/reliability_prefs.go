package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
)

// ScopedReliabilityPreference stores a persisted reliability override for a
// user, project, or conversation scope. Pointer/empty fields indicate inheritance.
type ScopedReliabilityPreference struct {
	ScopeKind             string                      `json:"scope_kind"` // user | project | conversation
	ScopeID               string                      `json:"scope_id"`
	Override              *reliability.PolicyOverride `json:"override,omitempty"`
	VerifierStrategy      string                      `json:"verifier_strategy,omitempty"` // "" | auto | same | independent | exact
	VerifierModel         string                      `json:"verifier_model,omitempty"`
	VerifierContextTokens int                         `json:"verifier_context_tokens,omitempty"`
	Delivery              StreamDeliveryMode          `json:"delivery,omitempty"`
	AllowRepair           *bool                       `json:"allow_repair,omitempty"`
	UpdatedAt             time.Time                   `json:"updated_at,omitempty"`
}

// ReliabilityPreferencesStore persists scoped reliability preferences in MySQL
// (with an in-memory map fallback for tests when DB is nil).
type ReliabilityPreferencesStore struct {
	DB  *sql.DB
	mu  sync.RWMutex
	mem map[string]ScopedReliabilityPreference
}

// MigrateReliabilityPreferences ensures the preference table exists.
func MigrateReliabilityPreferences(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_reliability_preferences (
		scope_kind VARCHAR(16) NOT NULL,
		scope_id VARCHAR(64) NOT NULL,
		payload_json MEDIUMTEXT NOT NULL,
		updated_by VARCHAR(64) NOT NULL DEFAULT '',
		updated_at DATETIME(6) NOT NULL,
		PRIMARY KEY (scope_kind, scope_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	return err
}

func (s *ReliabilityPreferencesStore) key(kind, id string) string {
	return kind + ":" + id
}

func (s *ReliabilityPreferencesStore) Get(ctx context.Context, kind, id string) (*ScopedReliabilityPreference, error) {
	if strings.TrimSpace(kind) == "" || strings.TrimSpace(id) == "" {
		return nil, nil
	}
	if s.DB == nil {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if p, ok := s.mem[s.key(kind, id)]; ok {
			cp := p
			return &cp, nil
		}
		return nil, nil
	}
	var raw string
	var updatedAt time.Time
	err := s.DB.QueryRowContext(ctx,
		`SELECT payload_json, updated_at FROM lma_reliability_preferences WHERE scope_kind=? AND scope_id=?`,
		kind, id,
	).Scan(&raw, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pref ScopedReliabilityPreference
	if err := json.Unmarshal([]byte(raw), &pref); err != nil {
		return nil, err
	}
	pref.ScopeKind = kind
	pref.ScopeID = id
	pref.UpdatedAt = updatedAt.UTC()
	return &pref, nil
}

func (s *ReliabilityPreferencesStore) Save(ctx context.Context, pref ScopedReliabilityPreference, updatedBy string) (ScopedReliabilityPreference, error) {
	pref.UpdatedAt = time.Now().UTC()
	if s.DB == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.mem == nil {
			s.mem = make(map[string]ScopedReliabilityPreference)
		}
		s.mem[s.key(pref.ScopeKind, pref.ScopeID)] = pref
		return pref, nil
	}
	raw, err := json.Marshal(pref)
	if err != nil {
		return ScopedReliabilityPreference{}, err
	}
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO lma_reliability_preferences (scope_kind, scope_id, payload_json, updated_by, updated_at)
		 VALUES (?,?,?,?,?)
		 ON DUPLICATE KEY UPDATE payload_json=VALUES(payload_json), updated_by=VALUES(updated_by), updated_at=VALUES(updated_at)`,
		pref.ScopeKind, pref.ScopeID, string(raw), updatedBy, pref.UpdatedAt,
	)
	if err != nil {
		return ScopedReliabilityPreference{}, err
	}
	return pref, nil
}

func validateScopedReliabilityPreference(pref *ScopedReliabilityPreference) error {
	if pref == nil {
		return nil
	}
	switch pref.ScopeKind {
	case "user", "project", "conversation":
	default:
		return reliability.NewError(reliability.ErrCodeInvalidConfig, fmt.Sprintf("invalid scope_kind %q", pref.ScopeKind))
	}
	if strings.TrimSpace(pref.ScopeID) == "" {
		return reliability.NewError(reliability.ErrCodeInvalidConfig, "scope_id is required")
	}
	switch pref.VerifierStrategy {
	case "", "auto", "same", "independent", "exact":
	default:
		return reliability.NewError(reliability.ErrCodeInvalidConfig, fmt.Sprintf("invalid verifier_strategy %q", pref.VerifierStrategy))
	}
	if pref.VerifierStrategy == "exact" && strings.TrimSpace(pref.VerifierModel) == "" {
		return reliability.NewError(reliability.ErrCodeInvalidConfig, "verifier_model is required when verifier_strategy is exact")
	}
	if pref.VerifierContextTokens < 0 || pref.VerifierContextTokens > 1<<20 {
		return reliability.NewError(reliability.ErrCodeInvalidConfig, "verifier_context_tokens must be between 0 and 1048576")
	}
	if pref.Delivery != "" && !pref.Delivery.Valid() {
		return reliability.NewError(reliability.ErrCodeInvalidConfig, fmt.Sprintf("invalid delivery %q", pref.Delivery))
	}
	if pref.Override != nil {
		if err := pref.Override.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func toPolicyOverride(pref *ScopedReliabilityPreference) *reliability.PolicyOverride {
	if pref == nil {
		return nil
	}
	var out reliability.PolicyOverride
	if pref.Override != nil {
		out = *pref.Override
	}
	switch pref.VerifierStrategy {
	case "same":
		f := false
		t := true
		out.RequireIndependentVerifier = &f
		out.AllowSameModelFallback = &t
	case "independent":
		t := true
		f := false
		out.RequireIndependentVerifier = &t
		out.AllowSameModelFallback = &f
	}
	if pref.AllowRepair != nil {
		if !*pref.AllowRepair {
			zero := 0
			if out.Budget == nil {
				out.Budget = &reliability.BudgetOverride{}
			} else {
				cp := *out.Budget
				out.Budget = &cp
			}
			out.Budget.MaxRepairs = &zero
			if out.OnFailure == nil {
				warn := reliability.FailureActionWarn
				out.OnFailure = &warn
			}
		}
	}
	return &out
}

// ResolvedReliabilityPreferencesResponse is returned by GET/PUT /v1/chat/reliability/preferences.
type ResolvedReliabilityPreferencesResponse struct {
	User                  *ScopedReliabilityPreference   `json:"user,omitempty"`
	Project               *ScopedReliabilityPreference   `json:"project,omitempty"`
	Conversation          *ScopedReliabilityPreference   `json:"conversation,omitempty"`
	Effective             reliability.Policy             `json:"effective"`
	EffectiveDeliv        StreamDeliveryMode             `json:"effective_delivery"`
	VerifierStrategy      string                         `json:"verifier_strategy"`
	VerifierModel         string                         `json:"verifier_model,omitempty"`
	VerifierContextTokens int                            `json:"verifier_context_tokens,omitempty"`
	ServerCaps            *reliability.ServerConstraints `json:"server_caps,omitempty"`
}

func (s *Service) resolveScopedPreferences(
	ctx context.Context,
	userID, projectID, convID string,
	reqOverride *TurnReliabilityRequest,
) (ResolvedReliabilityPreferencesResponse, error) {
	var userPref, projPref, convPref *ScopedReliabilityPreference
	var err error
	if s.ReliabilityPrefs != nil {
		if userPref, err = s.ReliabilityPrefs.Get(ctx, "user", userID); err != nil {
			return ResolvedReliabilityPreferencesResponse{}, err
		}
		if projectID != "" {
			if projPref, err = s.ReliabilityPrefs.Get(ctx, "project", projectID); err != nil {
				return ResolvedReliabilityPreferencesResponse{}, err
			}
		}
		if convID != "" {
			if convPref, err = s.ReliabilityPrefs.Get(ctx, "conversation", convID); err != nil {
				return ResolvedReliabilityPreferencesResponse{}, err
			}
		}
	}

	var reqLayer *reliability.PolicyOverride
	var reqDelivery StreamDeliveryMode
	var reqSchema json.RawMessage
	if reqOverride != nil {
		if reqOverride.Delivery != "" && !reqOverride.Delivery.Valid() {
			return ResolvedReliabilityPreferencesResponse{}, reliability.NewError(reliability.ErrCodeInvalidConfig, fmt.Sprintf("invalid stream delivery mode %q", reqOverride.Delivery))
		}
		reqLayer = &reliability.PolicyOverride{
			Mode:      reqOverride.Mode,
			Profile:   reqOverride.Profile,
			Retrieval: reqOverride.Retrieval,
		}
		reqDelivery = reqOverride.Delivery
		reqSchema = reqOverride.Schema
	}

	effective, err := reliability.ResolvePolicy(reliability.PolicyLayers{
		User:           toPolicyOverride(userPref),
		Project:        toPolicyOverride(projPref),
		Conversation:   toPolicyOverride(convPref),
		Request:        reqLayer,
		Server:         s.ReliabilityServerCaps,
		SchemaProvided: len(strings.TrimSpace(string(reqSchema))) > 0,
	})
	if err != nil {
		return ResolvedReliabilityPreferencesResponse{}, err
	}
	// User and project overrides remain bounded even when the operator has not
	// supplied narrower reliability server caps.
	effective.Budget.MaxModelCalls = min(effective.Budget.MaxModelCalls, 16)
	effective.Budget.MaxRepairs = min(effective.Budget.MaxRepairs, 4)
	effective.Budget.MaxTokens = min(effective.Budget.MaxTokens, 131072)
	effective.Budget.MaxEvidenceBytes = min(effective.Budget.MaxEvidenceBytes, 2<<20)
	effective.Budget.MaxConcurrency = min(effective.Budget.MaxConcurrency, 4)
	if effective.Budget.MaxDuration > 5*time.Minute {
		effective.Budget.MaxDuration = 5 * time.Minute
	}
	effective.Budget.MaxRetrievalRounds = min(effective.Budget.MaxRetrievalRounds, 12)
	effective.Budget.MaxRetrievalToolCalls = min(effective.Budget.MaxRetrievalToolCalls, 32)
	effective.Budget.MaxRetrievalEvidenceBytes = min(effective.Budget.MaxRetrievalEvidenceBytes, 1<<20)

	// Delivery inheritance: user -> project -> conversation -> request.
	explicitDel := StreamDeliveryMode("")
	for _, pref := range []*ScopedReliabilityPreference{userPref, projPref, convPref} {
		if pref != nil && pref.Delivery != "" {
			explicitDel = pref.Delivery
		}
	}
	if reqDelivery != "" {
		explicitDel = reqDelivery
	}
	effDel, err := streamDeliveryForPolicy(effective, explicitDel)
	if err != nil {
		return ResolvedReliabilityPreferencesResponse{}, err
	}

	verifierStrategy := "auto"
	verifierModel := ""
	verifierContextTokens := 0
	for _, pref := range []*ScopedReliabilityPreference{userPref, projPref, convPref} {
		if pref != nil && pref.VerifierStrategy != "" {
			verifierStrategy = pref.VerifierStrategy
			verifierModel = pref.VerifierModel
		}
		if pref != nil && pref.VerifierContextTokens > 0 {
			verifierContextTokens = pref.VerifierContextTokens
		}
	}

	return ResolvedReliabilityPreferencesResponse{
		User:                  userPref,
		Project:               projPref,
		Conversation:          convPref,
		Effective:             effective,
		EffectiveDeliv:        effDel,
		VerifierStrategy:      verifierStrategy,
		VerifierModel:         verifierModel,
		VerifierContextTokens: verifierContextTokens,
		ServerCaps:            s.ReliabilityServerCaps,
	}, nil
}

// HandleGetReliabilityPreferences serves GET /v1/chat/reliability/preferences.
func (s *Service) HandleGetReliabilityPreferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	convID := strings.TrimSpace(r.URL.Query().Get("conversation_id"))
	if projectID != "" && s.Workspaces.DB != nil {
		if _, _, err := s.resolveProjectID(r.Context(), userID, projectID); err != nil {
			writeErrForStore(w, err)
			return
		}
	}
	resp, err := s.resolveScopedPreferences(r.Context(), userID, projectID, convID, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_reliability_config", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// HandleSaveReliabilityPreferences serves PUT /v1/chat/reliability/preferences.
func (s *Service) HandleSaveReliabilityPreferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req ScopedReliabilityPreference
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if req.ScopeKind == "" {
		req.ScopeKind = "user"
	}
	switch req.ScopeKind {
	case "user":
		req.ScopeID = userID
	case "project":
		if strings.TrimSpace(req.ScopeID) == "" {
			writeErr(w, http.StatusBadRequest, "invalid_request", "project scope_id is required")
			return
		}
		if s.Workspaces.DB != nil {
			if _, _, err := s.resolveProjectID(r.Context(), userID, req.ScopeID); err != nil {
				writeErrForStore(w, err)
				return
			}
		}
	case "conversation":
		if strings.TrimSpace(req.ScopeID) == "" {
			writeErr(w, http.StatusBadRequest, "invalid_request", "conversation scope_id is required")
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, "invalid_reliability_config", "scope_kind must be user, project, or conversation")
		return
	}

	if err := validateScopedReliabilityPreference(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_reliability_config", err.Error())
		return
	}
	if s.ReliabilityPrefs == nil {
		s.ReliabilityPrefs = &ReliabilityPreferencesStore{}
	}
	if _, err := s.ReliabilityPrefs.Save(r.Context(), req, userID); err != nil {
		writeErr(w, http.StatusInternalServerError, "store_error", err.Error())
		return
	}

	projectID := ""
	convID := ""
	if req.ScopeKind == "project" {
		projectID = req.ScopeID
	} else if req.ScopeKind == "conversation" {
		convID = req.ScopeID
	}
	resp, err := s.resolveScopedPreferences(r.Context(), userID, projectID, convID, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_reliability_config", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

package apiserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
)

const (
	CurrentOnboardingVersion = 1
	maxOnboardingBodyBytes   = 16 * 1024
)

type OnboardingStatus string

const (
	OnboardingStatusNotStarted OnboardingStatus = "not_started"
	OnboardingStatusInProgress OnboardingStatus = "in_progress"
	OnboardingStatusSkipped    OnboardingStatus = "skipped"
	OnboardingStatusCompleted  OnboardingStatus = "completed"
)

var OnboardingStepOrder = []string{
	"welcome",
	"devices",
	"workspaces",
	"storage-memory",
	"reliability",
	"capabilities",
	"finish",
}

var validOnboardingSteps = map[string]struct{}{
	"welcome":        {},
	"devices":        {},
	"workspaces":     {},
	"storage-memory": {},
	"reliability":    {},
	"capabilities":   {},
	"finish":         {},
}

var validOnboardingFeatures = map[string]struct{}{
	"ollama-compute":           {},
	"workspaces-projects":      {},
	"local-storage":            {},
	"agent-memory":             {},
	"custom-instructions":      {},
	"reliability-verification": {},
	"opencode":                 {},
	"mcp-tools":                {},
	"plugins":                  {},
	"sandboxed-files":          {},
	"external-apps":            {},
}

type OnboardingState struct {
	UserID                string           `json:"user_id"`
	Version               int              `json:"version"`
	Status                OnboardingStatus `json:"status"`
	CurrentStep           string           `json:"current_step"`
	CompletedSteps        []string         `json:"completed_steps"`
	SkippedSteps          []string         `json:"skipped_steps"`
	SelectedFeatures      []string         `json:"selected_features"`
	GuideEligible         bool             `json:"guide_eligible"`
	EligibleForAutoPrompt bool             `json:"eligible_for_auto_prompt"`
	Revision              int64            `json:"revision"`
	UpdatedAt             time.Time        `json:"updated_at"`
	CompletedAt           *time.Time       `json:"completed_at,omitempty"`
}

type UserStartPage string

const (
	StartPageChat        UserStartPage = "chat"
	StartPageOverview    UserStartPage = "overview"
	StartPageLastVisited UserStartPage = "last_visited"
)

type UserUIPreferences struct {
	StartPage UserStartPage `json:"start_page"`
	UpdatedAt *time.Time    `json:"updated_at,omitempty"`
}

func IsValidStartPage(v string) bool {
	switch UserStartPage(v) {
	case StartPageChat, StartPageOverview, StartPageLastVisited:
		return true
	default:
		return false
	}
}

func (s OnboardingStatus) IsTerminal() bool {
	return s == OnboardingStatusCompleted || s == OnboardingStatusSkipped
}

func isValidOnboardingStep(step string) bool {
	_, ok := validOnboardingSteps[step]
	return ok
}

func isValidOnboardingFeature(feature string) bool {
	_, ok := validOnboardingFeatures[feature]
	return ok
}

// resolveFallbackStep picks a deterministic valid step when a stored step ID is unknown.
func resolveFallbackStep(current string, completed, skipped []string) string {
	if isValidOnboardingStep(current) {
		return current
	}
	done := make(map[string]struct{}, len(completed)+len(skipped))
	for _, s := range completed {
		done[s] = struct{}{}
	}
	for _, s := range skipped {
		done[s] = struct{}{}
	}
	for _, s := range OnboardingStepOrder {
		if _, ok := done[s]; !ok {
			return s
		}
	}
	return "finish"
}

func sanitizeStringSlice(raw []string, allow func(string) bool) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		v := strings.TrimSpace(item)
		if v == "" || !allow(v) {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func validateStringSlice(raw []string, maxLen int, allow func(string) bool, fieldName string) ([]string, error) {
	if len(raw) > maxLen {
		return nil, fmt.Errorf("%s exceeds maximum length (%d)", fieldName, maxLen)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		v := strings.TrimSpace(item)
		if !allow(v) {
			return nil, fmt.Errorf("invalid value %q in %s", item, fieldName)
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out, nil
}

func ensureDisjointSteps(completed, skipped []string) error {
	set := make(map[string]struct{}, len(completed))
	for _, s := range completed {
		set[s] = struct{}{}
	}
	for _, s := range skipped {
		if _, overlap := set[s]; overlap {
			return fmt.Errorf("step %q cannot be in both completed_steps and skipped_steps", s)
		}
	}
	return nil
}

// MigrateOnboardingState creates the account-level onboarding and UI preferences tables
// and idempotently marks any pre-existing legacy accounts as skipped / not eligible for
// automatic onboarding prompts.
func MigrateOnboardingState(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_schema_migrations (
		name VARCHAR(128) PRIMARY KEY,
		applied_at DATETIME(6) NOT NULL
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`); err != nil {
		return fmt.Errorf("migrate schema migrations table: %w", err)
	}

	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_user_onboarding (
		user_id CHAR(36) PRIMARY KEY,
		version INT NOT NULL DEFAULT 1,
		status VARCHAR(32) NOT NULL DEFAULT 'not_started',
		current_step VARCHAR(64) NOT NULL DEFAULT 'welcome',
		completed_steps_json TEXT NOT NULL,
		skipped_steps_json TEXT NOT NULL,
		selected_features_json TEXT NOT NULL,
		guide_eligible BOOLEAN NOT NULL DEFAULT TRUE,
		revision BIGINT NOT NULL DEFAULT 1,
		updated_at DATETIME(6) NOT NULL,
		completed_at DATETIME(6) NULL,
		INDEX (status, updated_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`); err != nil {
		return fmt.Errorf("migrate user onboarding table: %w", err)
	}

	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_user_ui_preferences (
		user_id CHAR(36) PRIMARY KEY,
		start_page VARCHAR(32) NOT NULL DEFAULT 'overview',
		updated_at DATETIME(6) NOT NULL
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`); err != nil {
		return fmt.Errorf("migrate user ui preferences table: %w", err)
	}

	// One-time idempotent backfill for pre-existing legacy accounts so upgrading
	// installations never force existing users through first-run onboarding.
	const migrationName = "onboarding_v1_legacy_backfill"
	var existing string
	err := db.QueryRowContext(ctx, `SELECT name FROM lma_schema_migrations WHERE name = ?`, migrationName).Scan(&existing)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check onboarding backfill marker: %w", err)
	}

	now := time.Now().UTC()
	// Check whether the credentials users table exists (it always does after mserve/credentials init).
	var usersTable string
	if tblErr := db.QueryRowContext(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = 'users'`).Scan(&usersTable); tblErr == nil && usersTable == "users" {
		if _, err := db.ExecContext(ctx, `
			INSERT IGNORE INTO lma_user_onboarding
				(user_id, version, status, current_step, completed_steps_json, skipped_steps_json, selected_features_json, guide_eligible, revision, updated_at, completed_at)
			SELECT id, ?, 'skipped', 'welcome', '[]', '[]', '[]', FALSE, 1, ?, NULL
			FROM users
		`, CurrentOnboardingVersion, now); err != nil {
			return fmt.Errorf("backfill legacy user onboarding: %w", err)
		}
	}

	if _, err := db.ExecContext(ctx, `INSERT IGNORE INTO lma_schema_migrations (name, applied_at) VALUES (?, ?)`, migrationName, now); err != nil {
		return fmt.Errorf("record onboarding backfill marker: %w", err)
	}
	return nil
}

// InitNewAccountOnboarding records a newly created account as eligible for first-run onboarding.
func InitNewAccountOnboarding(ctx context.Context, db *sql.DB, userID string) error {
	if db == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	now := time.Now().UTC()
	_, err := db.ExecContext(ctx, `
		INSERT IGNORE INTO lma_user_onboarding
			(user_id, version, status, current_step, completed_steps_json, skipped_steps_json, selected_features_json, guide_eligible, revision, updated_at, completed_at)
		VALUES (?, ?, 'not_started', 'welcome', '[]', '[]', '[]', TRUE, 1, ?, NULL)
	`, userID, CurrentOnboardingVersion, now)
	return err
}

type OnboardingService struct {
	DB *sql.DB
}

var errOnboardingConflict = errors.New("onboarding revision conflict")

func (s OnboardingService) GetState(ctx context.Context, userID string) (OnboardingState, error) {
	state, err := s.queryState(ctx, userID)
	if err == nil {
		return state, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return OnboardingState{}, err
	}
	// Newly created account (post-backfill) that hasn't initialized its row yet.
	if err := InitNewAccountOnboarding(ctx, s.DB, userID); err != nil {
		return OnboardingState{}, err
	}
	return s.queryState(ctx, userID)
}

func (s OnboardingService) queryState(ctx context.Context, userID string) (OnboardingState, error) {
	var (
		st            OnboardingState
		statusStr     string
		completedJSON string
		skippedJSON   string
		featuresJSON  string
		completedAt   sql.NullTime
	)
	err := s.DB.QueryRowContext(ctx, `
		SELECT user_id, version, status, current_step, completed_steps_json, skipped_steps_json, selected_features_json, guide_eligible, revision, updated_at, completed_at
		FROM lma_user_onboarding
		WHERE user_id = ?
	`, userID).Scan(
		&st.UserID,
		&st.Version,
		&statusStr,
		&st.CurrentStep,
		&completedJSON,
		&skippedJSON,
		&featuresJSON,
		&st.GuideEligible,
		&st.Revision,
		&st.UpdatedAt,
		&completedAt,
	)
	if err != nil {
		return OnboardingState{}, err
	}
	st.Status = OnboardingStatus(statusStr)
	var rawCompleted, rawSkipped, rawFeatures []string
	_ = json.Unmarshal([]byte(completedJSON), &rawCompleted)
	_ = json.Unmarshal([]byte(skippedJSON), &rawSkipped)
	_ = json.Unmarshal([]byte(featuresJSON), &rawFeatures)
	st.CompletedSteps = sanitizeStringSlice(rawCompleted, isValidOnboardingStep)
	st.SkippedSteps = sanitizeStringSlice(rawSkipped, isValidOnboardingStep)
	st.SelectedFeatures = sanitizeStringSlice(rawFeatures, isValidOnboardingFeature)
	st.CurrentStep = resolveFallbackStep(st.CurrentStep, st.CompletedSteps, st.SkippedSteps)
	if completedAt.Valid {
		t := completedAt.Time.UTC()
		st.CompletedAt = &t
	}
	st.UpdatedAt = st.UpdatedAt.UTC()
	st.EligibleForAutoPrompt = st.GuideEligible && (st.Status == OnboardingStatusNotStarted || st.Status == OnboardingStatusInProgress)
	return st, nil
}

type onboardingPatchRequest struct {
	ExpectedRevision *int64   `json:"expected_revision,omitempty"`
	Version          *int     `json:"version,omitempty"`
	CurrentStep      *string  `json:"current_step,omitempty"`
	CompletedSteps   []string `json:"completed_steps,omitempty"`
	SkippedSteps     []string `json:"skipped_steps,omitempty"`
	SelectedFeatures []string `json:"selected_features,omitempty"`
	Status           *string  `json:"status,omitempty"`
}

type onboardingActionRequest struct {
	ExpectedRevision *int64   `json:"expected_revision,omitempty"`
	CompletedSteps   []string `json:"completed_steps,omitempty"`
	SkippedSteps     []string `json:"skipped_steps,omitempty"`
	SelectedFeatures []string `json:"selected_features,omitempty"`
}

func requireBrowserSessionUserID(w http.ResponseWriter, r *http.Request) (string, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		writeRegJSON(w, http.StatusUnauthorized, map[string]string{"error": "browser session required"})
		return "", false
	}
	ses, err := session.GetSession(r.Context())
	if err != nil || ses.UserID == "" {
		writeRegJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return "", false
	}
	return ses.UserID, true
}

func decodeBoundedJSON(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxOnboardingBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		if allowEmpty {
			return nil
		}
		return errors.New("request body is required")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

// HandleGet serves GET /v1/user/onboarding.
func (s OnboardingService) HandleGet(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireBrowserSessionUserID(w, r)
	if !ok {
		return
	}
	state, err := s.GetState(r.Context(), userID)
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load onboarding state"})
		return
	}
	writeRegJSON(w, http.StatusOK, state)
}

// HandlePatch serves PATCH /v1/user/onboarding.
func (s OnboardingService) HandlePatch(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireBrowserSessionUserID(w, r)
	if !ok {
		return
	}
	var req onboardingPatchRequest
	if err := decodeBoundedJSON(w, r, &req, false); err != nil {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body: " + err.Error()})
		return
	}
	if req.Version != nil && (*req.Version < 1 || *req.Version > CurrentOnboardingVersion) {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported onboarding version"})
		return
	}
	if req.Status != nil {
		st := OnboardingStatus(strings.TrimSpace(*req.Status))
		if st != OnboardingStatusNotStarted && st != OnboardingStatusInProgress {
			writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "PATCH only supports not_started or in_progress status; use /complete or /skip for terminal transitions"})
			return
		}
	}

	current, err := s.GetState(r.Context(), userID)
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load onboarding state"})
		return
	}
	if current.Status.IsTerminal() {
		writeRegJSON(w, http.StatusConflict, map[string]any{
			"error":   "terminal_state",
			"message": "Onboarding is already completed or skipped. Use explicit reset to restart.",
			"state":   current,
		})
		return
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision != current.Revision {
		writeRegJSON(w, http.StatusConflict, map[string]any{
			"error":   "revision_conflict",
			"message": "Onboarding state was updated elsewhere. Reload to continue.",
			"state":   current,
		})
		return
	}

	nextStep := current.CurrentStep
	if req.CurrentStep != nil {
		step := strings.TrimSpace(*req.CurrentStep)
		if !isValidOnboardingStep(step) {
			writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid current_step %q", step)})
			return
		}
		nextStep = step
	}

	nextCompleted := current.CompletedSteps
	if req.CompletedSteps != nil {
		validated, err := validateStringSlice(req.CompletedSteps, len(OnboardingStepOrder), isValidOnboardingStep, "completed_steps")
		if err != nil {
			writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		nextCompleted = validated
	}

	nextSkipped := current.SkippedSteps
	if req.SkippedSteps != nil {
		validated, err := validateStringSlice(req.SkippedSteps, len(OnboardingStepOrder), isValidOnboardingStep, "skipped_steps")
		if err != nil {
			writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		nextSkipped = validated
	}

	if err := ensureDisjointSteps(nextCompleted, nextSkipped); err != nil {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	nextFeatures := current.SelectedFeatures
	if req.SelectedFeatures != nil {
		validated, err := validateStringSlice(req.SelectedFeatures, len(validOnboardingFeatures), isValidOnboardingFeature, "selected_features")
		if err != nil {
			writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		nextFeatures = validated
	}

	nextStatus := OnboardingStatusInProgress
	if req.Status != nil {
		nextStatus = OnboardingStatus(strings.TrimSpace(*req.Status))
	}

	nextVersion := current.Version
	if req.Version != nil {
		nextVersion = *req.Version
	}

	updated, err := s.updateRowOptimistic(r.Context(), userID, current.Revision, nextVersion, nextStatus, nextStep, nextCompleted, nextSkipped, nextFeatures, current.GuideEligible, current.CompletedAt)
	if errors.Is(err, errOnboardingConflict) {
		latest, _ := s.GetState(r.Context(), userID)
		writeRegJSON(w, http.StatusConflict, map[string]any{
			"error":   "revision_conflict",
			"message": "Onboarding state was updated elsewhere. Reload to continue.",
			"state":   latest,
		})
		return
	}
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save onboarding progress"})
		return
	}
	writeRegJSON(w, http.StatusOK, updated)
}

// HandleComplete serves POST /v1/user/onboarding/complete.
func (s OnboardingService) HandleComplete(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireBrowserSessionUserID(w, r)
	if !ok {
		return
	}
	var req onboardingActionRequest
	if err := decodeBoundedJSON(w, r, &req, true); err != nil {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body: " + err.Error()})
		return
	}

	current, err := s.GetState(r.Context(), userID)
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load onboarding state"})
		return
	}
	// Idempotent repeat completion.
	if current.Status == OnboardingStatusCompleted {
		writeRegJSON(w, http.StatusOK, current)
		return
	}
	if current.Status == OnboardingStatusSkipped {
		writeRegJSON(w, http.StatusConflict, map[string]any{
			"error":   "terminal_state",
			"message": "Onboarding was already skipped. Use explicit reset to restart.",
			"state":   current,
		})
		return
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision != current.Revision {
		writeRegJSON(w, http.StatusConflict, map[string]any{
			"error":   "revision_conflict",
			"message": "Onboarding state was updated elsewhere. Reload to continue.",
			"state":   current,
		})
		return
	}

	nextCompleted := current.CompletedSteps
	if req.CompletedSteps != nil {
		validated, err := validateStringSlice(req.CompletedSteps, len(OnboardingStepOrder), isValidOnboardingStep, "completed_steps")
		if err != nil {
			writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		nextCompleted = validated
	}
	nextSkipped := current.SkippedSteps
	if req.SkippedSteps != nil {
		validated, err := validateStringSlice(req.SkippedSteps, len(OnboardingStepOrder), isValidOnboardingStep, "skipped_steps")
		if err != nil {
			writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		nextSkipped = validated
	}
	if err := ensureDisjointSteps(nextCompleted, nextSkipped); err != nil {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	nextFeatures := current.SelectedFeatures
	if req.SelectedFeatures != nil {
		validated, err := validateStringSlice(req.SelectedFeatures, len(validOnboardingFeatures), isValidOnboardingFeature, "selected_features")
		if err != nil {
			writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		nextFeatures = validated
	}

	now := time.Now().UTC()
	updated, err := s.updateRowOptimistic(r.Context(), userID, current.Revision, current.Version, OnboardingStatusCompleted, "finish", nextCompleted, nextSkipped, nextFeatures, false, &now)
	if errors.Is(err, errOnboardingConflict) {
		latest, _ := s.GetState(r.Context(), userID)
		if latest.Status == OnboardingStatusCompleted {
			writeRegJSON(w, http.StatusOK, latest)
			return
		}
		writeRegJSON(w, http.StatusConflict, map[string]any{
			"error":   "revision_conflict",
			"message": "Onboarding state was updated elsewhere. Reload to continue.",
			"state":   latest,
		})
		return
	}
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to complete onboarding"})
		return
	}
	writeRegJSON(w, http.StatusOK, updated)
}

// HandleSkip serves POST /v1/user/onboarding/skip.
func (s OnboardingService) HandleSkip(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireBrowserSessionUserID(w, r)
	if !ok {
		return
	}
	var req onboardingActionRequest
	if err := decodeBoundedJSON(w, r, &req, true); err != nil {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body: " + err.Error()})
		return
	}

	current, err := s.GetState(r.Context(), userID)
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load onboarding state"})
		return
	}
	// Idempotent repeat skip.
	if current.Status == OnboardingStatusSkipped {
		writeRegJSON(w, http.StatusOK, current)
		return
	}
	if current.Status == OnboardingStatusCompleted {
		writeRegJSON(w, http.StatusConflict, map[string]any{
			"error":   "terminal_state",
			"message": "Onboarding was already completed. Use explicit reset to restart.",
			"state":   current,
		})
		return
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision != current.Revision {
		writeRegJSON(w, http.StatusConflict, map[string]any{
			"error":   "revision_conflict",
			"message": "Onboarding state was updated elsewhere. Reload to continue.",
			"state":   current,
		})
		return
	}

	updated, err := s.updateRowOptimistic(r.Context(), userID, current.Revision, current.Version, OnboardingStatusSkipped, current.CurrentStep, current.CompletedSteps, current.SkippedSteps, current.SelectedFeatures, false, current.CompletedAt)
	if errors.Is(err, errOnboardingConflict) {
		latest, _ := s.GetState(r.Context(), userID)
		if latest.Status == OnboardingStatusSkipped {
			writeRegJSON(w, http.StatusOK, latest)
			return
		}
		writeRegJSON(w, http.StatusConflict, map[string]any{
			"error":   "revision_conflict",
			"message": "Onboarding state was updated elsewhere. Reload to continue.",
			"state":   latest,
		})
		return
	}
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to skip onboarding"})
		return
	}
	writeRegJSON(w, http.StatusOK, updated)
}

// HandleReset serves POST /v1/user/onboarding/reset.
// Only resets onboarding guide metadata; never mutates actual user settings or data.
func (s OnboardingService) HandleReset(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireBrowserSessionUserID(w, r)
	if !ok {
		return
	}
	var req onboardingActionRequest
	if err := decodeBoundedJSON(w, r, &req, true); err != nil {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body: " + err.Error()})
		return
	}

	current, err := s.GetState(r.Context(), userID)
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load onboarding state"})
		return
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision != current.Revision {
		writeRegJSON(w, http.StatusConflict, map[string]any{
			"error":   "revision_conflict",
			"message": "Onboarding state was updated elsewhere. Reload to continue.",
			"state":   current,
		})
		return
	}

	updated, err := s.updateRowOptimistic(
		r.Context(),
		userID,
		current.Revision,
		CurrentOnboardingVersion,
		OnboardingStatusNotStarted,
		"welcome",
		[]string{},
		[]string{},
		[]string{},
		true,
		nil,
	)
	if errors.Is(err, errOnboardingConflict) {
		latest, _ := s.GetState(r.Context(), userID)
		writeRegJSON(w, http.StatusConflict, map[string]any{
			"error":   "revision_conflict",
			"message": "Onboarding state was updated elsewhere. Reload to continue.",
			"state":   latest,
		})
		return
	}
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to reset onboarding"})
		return
	}
	writeRegJSON(w, http.StatusOK, updated)
}

func (s OnboardingService) updateRowOptimistic(
	ctx context.Context,
	userID string,
	expectedRevision int64,
	version int,
	status OnboardingStatus,
	currentStep string,
	completedSteps []string,
	skippedSteps []string,
	selectedFeatures []string,
	guideEligible bool,
	completedAt *time.Time,
) (OnboardingState, error) {
	completedJSON, _ := json.Marshal(completedSteps)
	skippedJSON, _ := json.Marshal(skippedSteps)
	featuresJSON, _ := json.Marshal(selectedFeatures)
	now := time.Now().UTC()

	var completedVal any
	if completedAt != nil {
		completedVal = completedAt.UTC()
	}

	res, err := s.DB.ExecContext(ctx, `
		UPDATE lma_user_onboarding
		SET version = ?,
		    status = ?,
		    current_step = ?,
		    completed_steps_json = ?,
		    skipped_steps_json = ?,
		    selected_features_json = ?,
		    guide_eligible = ?,
		    revision = revision + 1,
		    updated_at = ?,
		    completed_at = ?
		WHERE user_id = ? AND revision = ?
	`, version, string(status), currentStep, string(completedJSON), string(skippedJSON), string(featuresJSON), guideEligible, now, completedVal, userID, expectedRevision)
	if err != nil {
		return OnboardingState{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return OnboardingState{}, err
	}
	if affected == 0 {
		return OnboardingState{}, errOnboardingConflict
	}
	return s.queryState(ctx, userID)
}

// GetUIPreferences loads the user's account-level UI preferences (defaults to start_page="overview").
func (s OnboardingService) GetUIPreferences(ctx context.Context, userID string) (UserUIPreferences, error) {
	var (
		startPage string
		updatedAt time.Time
	)
	err := s.DB.QueryRowContext(ctx, `SELECT start_page, updated_at FROM lma_user_ui_preferences WHERE user_id = ?`, userID).Scan(&startPage, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UserUIPreferences{StartPage: StartPageOverview}, nil
	}
	if err != nil {
		return UserUIPreferences{}, err
	}
	if !IsValidStartPage(startPage) {
		startPage = string(StartPageOverview)
	}
	t := updatedAt.UTC()
	return UserUIPreferences{StartPage: UserStartPage(startPage), UpdatedAt: &t}, nil
}

// HandleGetUIPreferences serves GET /v1/user/preferences.
func (s OnboardingService) HandleGetUIPreferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireBrowserSessionUserID(w, r)
	if !ok {
		return
	}
	prefs, err := s.GetUIPreferences(r.Context(), userID)
	if err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load user preferences"})
		return
	}
	writeRegJSON(w, http.StatusOK, prefs)
}

// HandleUpdateUIPreferences serves PATCH/PUT /v1/user/preferences.
func (s OnboardingService) HandleUpdateUIPreferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireBrowserSessionUserID(w, r)
	if !ok {
		return
	}
	var req struct {
		StartPage string `json:"start_page"`
	}
	if err := decodeBoundedJSON(w, r, &req, false); err != nil {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body: " + err.Error()})
		return
	}
	sp := strings.TrimSpace(req.StartPage)
	if !IsValidStartPage(sp) {
		writeRegJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid start_page (must be chat, overview, or last_visited)"})
		return
	}
	now := time.Now().UTC()
	if _, err := s.DB.ExecContext(r.Context(), `
		INSERT INTO lma_user_ui_preferences (user_id, start_page, updated_at)
		VALUES (?, ?, ?)
		ON DUPLICATE KEY UPDATE
			start_page = VALUES(start_page),
			updated_at = VALUES(updated_at)
	`, userID, sp, now); err != nil {
		writeRegJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save user preferences"})
		return
	}
	writeRegJSON(w, http.StatusOK, UserUIPreferences{
		StartPage: UserStartPage(sp),
		UpdatedAt: &now,
	})
}

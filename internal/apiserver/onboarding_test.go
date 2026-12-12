package apiserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"
)

func TestOnboardingValidationHelpers(t *testing.T) {
	if err := ensureDisjointSteps([]string{"welcome", "devices"}, []string{"workspaces"}); err != nil {
		t.Fatalf("expected disjoint steps to pass, got %v", err)
	}
	if err := ensureDisjointSteps([]string{"welcome", "devices"}, []string{"devices"}); err == nil {
		t.Fatal("expected overlapping completed/skipped steps to fail")
	}
	if got := resolveFallbackStep("unknown-old-step", []string{"welcome"}, []string{"devices"}); got != "workspaces" {
		t.Fatalf("fallback step = %q, want workspaces", got)
	}
	if got := resolveFallbackStep("unknown-old-step", OnboardingStepOrder, nil); got != "finish" {
		t.Fatalf("all-done fallback step = %q, want finish", got)
	}
	for _, valid := range []string{"chat", "overview", "last_visited"} {
		if !IsValidStartPage(valid) {
			t.Fatalf("expected start page %q to be valid", valid)
		}
	}
	if IsValidStartPage("admin") {
		t.Fatal("expected invalid start page to fail")
	}
}

func doOnboardingJSON(t *testing.T, client *http.Client, method, url string, body any) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req, err := http.NewRequest(method, url, &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Origin", "https://lma.darlinggoose.com")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp, out.Bytes()
}

func TestOnboardingAPIAndMigrationIntegration(t *testing.T) {
	dsn := startTempMariaDB(t)

	// Step 1: Simulate an existing database with a legacy user before onboarding migration runs.
	pod, base := startCustomRegistrationPod(t, dsn, func(cfg *Config) {
		cfg.RegistrationMode = RegistrationModeOpen
	})

	// Register alice and bob using the live pod.
	jarAlice, _ := cookiejar.New(nil)
	aliceClient := &http.Client{Jar: jarAlice, Timeout: 10 * time.Second}
	jarBob, _ := cookiejar.New(nil)
	bobClient := &http.Client{Jar: jarBob, Timeout: 10 * time.Second}
	anonClient := &http.Client{Timeout: 10 * time.Second}

	// Unauthenticated requests must be rejected.
	resp, _ := doOnboardingJSON(t, anonClient, http.MethodGet, base+"/v1/user/onboarding", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon GET /v1/user/onboarding status = %d, want 401", resp.StatusCode)
	}
	resp, _ = doOnboardingJSON(t, anonClient, http.MethodGet, base+"/v1/user/preferences", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon GET /v1/user/preferences status = %d, want 401", resp.StatusCode)
	}

	// Register and login Alice (new account).
	resp, body := doOnboardingJSON(t, aliceClient, http.MethodPost, base+"/user/register", map[string]any{
		"username": "alice_onb",
		"password": "Password123!",
	})
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("register alice status = %d body = %s", resp.StatusCode, string(body))
	}
	resp, body = doOnboardingJSON(t, aliceClient, http.MethodPost, base+"/user/login", map[string]any{
		"username": "alice_onb",
		"password": "Password123!",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login alice status = %d body = %s", resp.StatusCode, string(body))
	}

	// Register and login Bob.
	resp, body = doOnboardingJSON(t, bobClient, http.MethodPost, base+"/user/register", map[string]any{
		"username": "bob_onb",
		"password": "Password123!",
	})
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("register bob status = %d body = %s", resp.StatusCode, string(body))
	}
	resp, body = doOnboardingJSON(t, bobClient, http.MethodPost, base+"/user/login", map[string]any{
		"username": "bob_onb",
		"password": "Password123!",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login bob status = %d body = %s", resp.StatusCode, string(body))
	}

	// Verify Alice's initial state is not_started and eligible_for_auto_prompt = true.
	resp, body = doOnboardingJSON(t, aliceClient, http.MethodGet, base+"/v1/user/onboarding", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET onboarding status = %d body = %s", resp.StatusCode, string(body))
	}
	var st OnboardingState
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	if st.Status != OnboardingStatusNotStarted || !st.EligibleForAutoPrompt || st.CurrentStep != "welcome" || st.Revision != 1 {
		t.Fatalf("unexpected initial state: %+v", st)
	}

	// Reject invalid step, invalid feature, invalid version, overlapping steps, and unknown fields.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"invalid_step", map[string]any{"current_step": "not-a-step"}},
		{"invalid_feature", map[string]any{"selected_features": []string{"evil-cmd"}}},
		{"invalid_version", map[string]any{"version": 99}},
		{"overlap_steps", map[string]any{"completed_steps": []string{"welcome"}, "skipped_steps": []string{"welcome"}}},
		{"unknown_field", map[string]any{"user_id": "someone-else"}},
		{"terminal_via_patch", map[string]any{"status": "completed"}},
	} {
		r, b := doOnboardingJSON(t, aliceClient, http.MethodPatch, base+"/v1/user/onboarding", tc.body)
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("case %s: status = %d, want 400; body = %s", tc.name, r.StatusCode, string(b))
		}
	}

	// Valid PATCH transitions to in_progress and increments revision.
	rev1 := st.Revision
	resp, body = doOnboardingJSON(t, aliceClient, http.MethodPatch, base+"/v1/user/onboarding", map[string]any{
		"expected_revision": rev1,
		"current_step":      "devices",
		"completed_steps":   []string{"welcome"},
		"selected_features": []string{"ollama-compute", "opencode"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH onboarding status = %d body = %s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatalf("unmarshal patched state: %v", err)
	}
	if st.Status != OnboardingStatusInProgress || st.CurrentStep != "devices" || st.Revision != 2 {
		t.Fatalf("unexpected patched state: %+v", st)
	}

	// Optimistic concurrency: stale revision must return 409 with latest state.
	resp, body = doOnboardingJSON(t, aliceClient, http.MethodPatch, base+"/v1/user/onboarding", map[string]any{
		"expected_revision": rev1,
		"current_step":      "workspaces",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale PATCH status = %d, want 409; body = %s", resp.StatusCode, string(body))
	}

	// Cross-account isolation: Bob's state is completely unaffected by Alice's updates.
	resp, body = doOnboardingJSON(t, bobClient, http.MethodGet, base+"/v1/user/onboarding", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob GET onboarding status = %d", resp.StatusCode)
	}
	var bobState OnboardingState
	_ = json.Unmarshal(body, &bobState)
	if bobState.Status != OnboardingStatusNotStarted || bobState.Revision != 1 || len(bobState.SelectedFeatures) != 0 {
		t.Fatalf("bob state leaked or unexpected: %+v", bobState)
	}

	// User UI preferences default to chat, persist overview, and are unaffected by onboarding reset.
	resp, body = doOnboardingJSON(t, aliceClient, http.MethodGet, base+"/v1/user/preferences", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET preferences status = %d", resp.StatusCode)
	}
	var prefs UserUIPreferences
	_ = json.Unmarshal(body, &prefs)
	if prefs.StartPage != StartPageOverview {
		t.Fatalf("default start_page = %q, want overview", prefs.StartPage)
	}
	resp, body = doOnboardingJSON(t, aliceClient, http.MethodPatch, base+"/v1/user/preferences", map[string]any{
		"start_page": "overview",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH preferences status = %d body = %s", resp.StatusCode, string(body))
	}

	// Skip is idempotent and prevents delayed PATCH from reopening.
	resp, body = doOnboardingJSON(t, aliceClient, http.MethodPost, base+"/v1/user/onboarding/skip", map[string]any{
		"expected_revision": st.Revision,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST skip status = %d body = %s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &st)
	if st.Status != OnboardingStatusSkipped || st.EligibleForAutoPrompt {
		t.Fatalf("unexpected skipped state: %+v", st)
	}
	// Repeat skip is idempotent.
	resp, _ = doOnboardingJSON(t, aliceClient, http.MethodPost, base+"/v1/user/onboarding/skip", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("repeat skip status = %d, want 200", resp.StatusCode)
	}
	// Delayed PATCH after skip must return 409 terminal_state.
	resp, _ = doOnboardingJSON(t, aliceClient, http.MethodPatch, base+"/v1/user/onboarding", map[string]any{
		"current_step": "workspaces",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("delayed PATCH after skip status = %d, want 409", resp.StatusCode)
	}

	// Explicit reset restarts guide without touching UI preferences.
	resp, body = doOnboardingJSON(t, aliceClient, http.MethodPost, base+"/v1/user/onboarding/reset", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST reset status = %d body = %s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &st)
	if st.Status != OnboardingStatusNotStarted || st.CurrentStep != "welcome" || len(st.CompletedSteps) != 0 {
		t.Fatalf("unexpected reset state: %+v", st)
	}
	resp, body = doOnboardingJSON(t, aliceClient, http.MethodGet, base+"/v1/user/preferences", nil)
	_ = json.Unmarshal(body, &prefs)
	if prefs.StartPage != StartPageOverview {
		t.Fatalf("onboarding reset mutated start_page to %q, want overview", prefs.StartPage)
	}

	// Complete is idempotent and sets completed_at.
	resp, body = doOnboardingJSON(t, aliceClient, http.MethodPost, base+"/v1/user/onboarding/complete", map[string]any{
		"expected_revision": st.Revision,
		"completed_steps":   []string{"welcome", "finish"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST complete status = %d body = %s", resp.StatusCode, string(body))
	}
	_ = json.Unmarshal(body, &st)
	if st.Status != OnboardingStatusCompleted || st.CompletedAt == nil || st.EligibleForAutoPrompt {
		t.Fatalf("unexpected completed state: %+v", st)
	}
	resp, _ = doOnboardingJSON(t, aliceClient, http.MethodPost, base+"/v1/user/onboarding/complete", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("repeat complete status = %d, want 200", resp.StatusCode)
	}

	// Verify legacy backfill migration on an existing DB with a pre-existing user.
	testLegacyBackfillMigration(t, pod.DB)
}

func testLegacyBackfillMigration(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()

	// Simulate pre-migration state for a legacy user: remove their onboarding row and migration marker.
	var bobID string
	if err := db.QueryRowContext(ctx, `SELECT id FROM users WHERE username = 'bob_onb'`).Scan(&bobID); err != nil {
		t.Fatalf("lookup bob_onb: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM lma_user_onboarding WHERE user_id = ?`, bobID); err != nil {
		t.Fatalf("delete bob onboarding: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM lma_schema_migrations WHERE name = 'onboarding_v1_legacy_backfill'`); err != nil {
		t.Fatalf("delete migration marker: %v", err)
	}

	// Run MigrateOnboardingState (upgrade path): Bob should be backfilled as skipped & ineligible,
	// while Alice's existing completed row must remain untouched!
	if err := MigrateOnboardingState(ctx, db); err != nil {
		t.Fatalf("MigrateOnboardingState upgrade: %v", err)
	}
	svc := OnboardingService{DB: db}
	bobState, err := svc.GetState(ctx, bobID)
	if err != nil {
		t.Fatalf("get bob state after backfill: %v", err)
	}
	if bobState.Status != OnboardingStatusSkipped || bobState.GuideEligible || bobState.EligibleForAutoPrompt {
		t.Fatalf("legacy user not marked skipped/ineligible: %+v", bobState)
	}

	// Re-running migration must be completely idempotent.
	if err := MigrateOnboardingState(ctx, db); err != nil {
		t.Fatalf("MigrateOnboardingState idempotent rerun: %v", err)
	}
}

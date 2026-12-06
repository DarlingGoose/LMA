package chat

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/reliability"
)

func TestReliabilityPreferencesInheritanceServerCapsAndValidation(t *testing.T) {
	allowCross := false
	maxMode := reliability.ModeBalanced
	svc := &Service{
		ReliabilityPrefs: &ReliabilityPreferencesStore{},
		ReliabilityServerCaps: &reliability.ServerConstraints{
			MaxMode:                  &maxMode,
			AllowCrossDeviceTransfer: &allowCross,
		},
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			if r.Header.Get("X-Test-User") == "" {
				return nil, nil
			}
			return &session.UserSessionData{SignedIn: true, UserID: r.Header.Get("X-Test-User")}, nil
		},
	}

	// Unauthenticated request rejected.
	unauthReq := httptest.NewRequest(http.MethodGet, "/v1/chat/reliability/preferences", nil)
	unauthRec := httptest.NewRecorder()
	svc.HandleGetReliabilityPreferences(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated request, got %d", unauthRec.Code)
	}

	// Save user preference: balanced, cross-device requested true (must be clamped false by server cap!).
	userBody := `{"scope_kind":"user","override":{"mode":"balanced","allow_cross_device_transfer":true},"verifier_strategy":"independent","delivery":"provisional"}`
	putUser := httptest.NewRequest(http.MethodPut, "/v1/chat/reliability/preferences", bytes.NewBufferString(userBody))
	putUser.Header.Set("X-Test-User", "u1")
	putUserRec := httptest.NewRecorder()
	svc.HandleSaveReliabilityPreferences(putUserRec, putUser)
	if putUserRec.Code != http.StatusOK {
		t.Fatalf("save user pref status=%d body=%s", putUserRec.Code, putUserRec.Body.String())
	}
	var resp ResolvedReliabilityPreferencesResponse
	if err := json.Unmarshal(putUserRec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Effective.Mode != reliability.ModeBalanced {
		t.Fatalf("effective mode = %q, want balanced", resp.Effective.Mode)
	}
	if resp.Effective.AllowCrossDeviceTransfer {
		t.Fatalf("expected server cap to clamp AllowCrossDeviceTransfer=false")
	}
	if resp.EffectiveDeliv != DeliveryModeProvisional {
		t.Fatalf("effective delivery = %q, want provisional", resp.EffectiveDeliv)
	}

	// Save project override: strict (clamped to balanced by server cap!) and allow_repair=false.
	projBody := `{"scope_kind":"project","scope_id":"proj-1","override":{"mode":"strict"},"allow_repair":false,"delivery":"verified_only"}`
	putProj := httptest.NewRequest(http.MethodPut, "/v1/chat/reliability/preferences", bytes.NewBufferString(projBody))
	putProj.Header.Set("X-Test-User", "u1")
	putProjRec := httptest.NewRecorder()
	svc.HandleSaveReliabilityPreferences(putProjRec, putProj)
	if putProjRec.Code != http.StatusOK {
		t.Fatalf("save project pref status=%d body=%s", putProjRec.Code, putProjRec.Body.String())
	}

	// GET with project_id verifies inheritance and clamping.
	getReq := httptest.NewRequest(http.MethodGet, "/v1/chat/reliability/preferences?project_id=proj-1", nil)
	getReq.Header.Set("X-Test-User", "u1")
	getRec := httptest.NewRecorder()
	svc.HandleGetReliabilityPreferences(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get pref status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	var getResp ResolvedReliabilityPreferencesResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &getResp); err != nil {
		t.Fatal(err)
	}
	if getResp.Effective.Mode != reliability.ModeBalanced {
		t.Fatalf("expected strict clamped to server cap balanced, got %q", getResp.Effective.Mode)
	}
	if getResp.Effective.Budget.MaxRepairs != 0 {
		t.Fatalf("expected project allow_repair=false -> MaxRepairs=0, got %d", getResp.Effective.Budget.MaxRepairs)
	}
	if getResp.EffectiveDeliv != DeliveryModeVerifiedOnly {
		t.Fatalf("expected project delivery verified_only, got %q", getResp.EffectiveDeliv)
	}

	// Invalid strategy ("exact" without verifier_model) fails closed with 400.
	badReq := httptest.NewRequest(http.MethodPut, "/v1/chat/reliability/preferences", bytes.NewBufferString(`{"scope_kind":"user","verifier_strategy":"exact"}`))
	badReq.Header.Set("X-Test-User", "u1")
	badRec := httptest.NewRecorder()
	svc.HandleSaveReliabilityPreferences(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for exact strategy without verifier_model, got %d", badRec.Code)
	}
}

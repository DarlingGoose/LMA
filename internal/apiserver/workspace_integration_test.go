package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/workspace"
)

func TestWorkspacesAndProjectsTwoPodIsolationAndLocalStorage(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("s", 48)
	peerSecret := strings.Repeat("p", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "ws-pod-a", sessionSecret, peerSecret, 60)
	_, urlB := startMCPRegistryPod(t, dsn, "ws-pod-b", sessionSecret, peerSecret, 60)

	// Register Alice (with a connector) and Bob (separate account).
	aliceID, aliceConnID, aliceConnTok, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_ws", "AliceWsPass!2026")
	bobID, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "bob_ws", "BobWsPass!2026")

	httpClient := &http.Client{Timeout: 10 * time.Second}
	doJSON := func(method, url string, cookies []*http.Cookie, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, url, r)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Origin", "https://lma.darlinggoose.com")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	// 1. New accounts automatically receive a private personal workspace and Default project.
	status, body := doJSON(http.MethodGet, urlA+"/v1/projects", aliceCookies, nil)
	if status != http.StatusOK {
		t.Fatalf("alice GET /v1/projects status=%d body=%s", status, string(body))
	}
	var projList struct {
		Projects []workspace.ProjectDetail `json:"projects"`
	}
	if err := json.Unmarshal(body, &projList); err != nil {
		t.Fatal(err)
	}
	if len(projList.Projects) != 1 || !projList.Projects[0].IsDefault || projList.Projects[0].WorkspaceKind != workspace.KindPersonal {
		t.Fatalf("expected 1 personal Default project, got %+v", projList.Projects)
	}
	alicePersonalWS := projList.Projects[0].WorkspaceID
	aliceDefaultProj := projList.Projects[0].ID

	// Personal workspace rejects invitations.
	status, body = doJSON(http.MethodPost, urlA+"/v1/workspaces/"+alicePersonalWS+"/invitations", aliceCookies, map[string]any{
		"invitee_username": "bob_ws",
		"role":             "editor",
	})
	if status != http.StatusForbidden {
		t.Fatalf("inviting to personal workspace status=%d body=%s, want 403", status, string(body))
	}

	// Alice creates a second personal project.
	status, body = doJSON(http.MethodPost, urlA+"/v1/workspaces/"+alicePersonalWS+"/projects", aliceCookies, map[string]any{
		"name":         "Personal Research",
		"storage_mode": "hosted",
	})
	if status != http.StatusCreated {
		t.Fatalf("create second personal project status=%d body=%s", status, string(body))
	}
	var aliceSecondProj workspace.ProjectDetail
	_ = json.Unmarshal(body, &aliceSecondProj)
	if aliceSecondProj.ID == "" || aliceSecondProj.ID == aliceDefaultProj {
		t.Fatalf("expected distinct second personal project ID")
	}

	// 2. Connect Alice's connector to Pod A so we can test shared local-storage visibility and offline behavior across Pod B.
	fakeOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[]}`))
	}))
	defer fakeOllama.Close()
	connected := make(chan int64, 2)
	agent, err := connector.NewAgent(connector.AgentConfig{
		ServerURL:         urlA,
		ConnectorID:       aliceConnID,
		Token:             aliceConnTok,
		DeviceName:        "alice-local-store",
		EnableOllama:      true,
		OllamaURL:         fakeOllama.URL,
		Capacity:          2,
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
		OnConnected:       func(g int64) { connected <- g },
	})
	if err != nil {
		t.Fatal(err)
	}
	agentCtx, cancelAgent := context.WithCancel(context.Background())
	defer cancelAgent()
	go func() { _ = agent.Run(agentCtx) }()
	<-connected

	// 3. Alice creates a shared workspace on Pod A.
	status, body = doJSON(http.MethodPost, urlA+"/v1/workspaces", aliceCookies, map[string]any{
		"name":        "Family Shared",
		"description": "Shared household workspace",
	})
	if status != http.StatusCreated {
		t.Fatalf("create shared workspace status=%d body=%s", status, string(body))
	}
	var sharedWS workspace.Workspace
	_ = json.Unmarshal(body, &sharedWS)

	// Shared local storage without confirmed backup/deletion/transfer policy is rejected.
	status, _ = doJSON(http.MethodPost, urlA+"/v1/workspaces/"+sharedWS.ID+"/projects", aliceCookies, map[string]any{
		"name":                 "Shared Local Unconfirmed",
		"storage_mode":         "local",
		"storage_connector_id": aliceConnID,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("shared local project without policy confirmation status=%d, want 400", status)
	}

	// Create two projects in the shared workspace: one local-backed (shared with Bob later) and one secret (never granted to Bob).
	status, body = doJSON(http.MethodPost, urlA+"/v1/workspaces/"+sharedWS.ID+"/projects", aliceCookies, map[string]any{
		"name":                 "Shared Local Project",
		"storage_mode":         "local",
		"storage_connector_id": aliceConnID,
		"instructions":         "Use shared family terminology.",
		"storage_policy": map[string]string{
			"backup_policy":   "Owner runs encrypted nightly local backups.",
			"deletion_policy": "Deletion removes content from local store immediately.",
			"transfer_policy": "Requires explicit owner migration to transfer.",
		},
	})
	if status != http.StatusCreated {
		t.Fatalf("create shared local project status=%d body=%s", status, string(body))
	}
	var sharedLocalProj workspace.ProjectDetail
	_ = json.Unmarshal(body, &sharedLocalProj)
	if !sharedLocalProj.Storage.Online || sharedLocalProj.Storage.StorageMode != workspace.StorageLocal {
		t.Fatalf("expected online local storage, got %+v", sharedLocalProj.Storage)
	}

	status, body = doJSON(http.MethodPost, urlA+"/v1/workspaces/"+sharedWS.ID+"/projects", aliceCookies, map[string]any{
		"name":         "Alice Only Shared Project",
		"storage_mode": "hosted",
	})
	if status != http.StatusCreated {
		t.Fatalf("create ungranted shared project status=%d body=%s", status, string(body))
	}
	var secretSharedProj workspace.ProjectDetail
	_ = json.Unmarshal(body, &secretSharedProj)

	// 4. Alice invites Bob by username to the shared workspace (all_projects_access=false).
	status, body = doJSON(http.MethodPost, urlA+"/v1/workspaces/"+sharedWS.ID+"/invitations", aliceCookies, map[string]any{
		"invitee_username":    "bob_ws",
		"role":                "viewer",
		"all_projects_access": false,
	})
	if status != http.StatusCreated {
		t.Fatalf("invite bob status=%d body=%s", status, string(body))
	}
	var inv workspace.WorkspaceInvitation
	_ = json.Unmarshal(body, &inv)

	// Before accepting, Bob sees only safe pending invitation metadata on Pod B and cannot read workspace projects.
	status, body = doJSON(http.MethodGet, urlB+"/v1/workspaces", bobCookies, nil)
	if status != http.StatusOK {
		t.Fatalf("bob GET /v1/workspaces status=%d body=%s", status, string(body))
	}
	if !strings.Contains(string(body), inv.ID) || !strings.Contains(string(body), "Family Shared") {
		t.Fatalf("expected pending invitation in Bob's list: %s", string(body))
	}
	status, _ = doJSON(http.MethodGet, urlB+"/v1/workspaces/"+sharedWS.ID+"/projects", bobCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("unaccepted invitee should not list workspace projects, status=%d", status)
	}

	// Bob accepts the invitation on Pod B.
	status, body = doJSON(http.MethodPost, urlB+"/v1/workspaces/"+sharedWS.ID+"/invitations/"+inv.ID+"/respond", bobCookies, map[string]any{
		"decision": "accept",
	})
	if status != http.StatusOK {
		t.Fatalf("bob accept invitation status=%d body=%s", status, string(body))
	}

	// Workspace membership alone grants NO project visibility when all_projects_access=false.
	status, body = doJSON(http.MethodGet, urlB+"/v1/workspaces/"+sharedWS.ID+"/projects", bobCookies, nil)
	if status != http.StatusOK {
		t.Fatalf("bob list workspace projects status=%d body=%s", status, string(body))
	}
	var bobWSProjs struct {
		Projects []workspace.ProjectDetail `json:"projects"`
	}
	_ = json.Unmarshal(body, &bobWSProjs)
	if len(bobWSProjs.Projects) != 0 {
		t.Fatalf("expected 0 visible projects before explicit project grant, got %d", len(bobWSProjs.Projects))
	}

	// 5. Alice grants Bob explicit editor role on sharedLocalProj ONLY.
	status, body = doJSON(http.MethodPut, urlA+"/v1/projects/"+sharedLocalProj.ID+"/members/"+bobID, aliceCookies, map[string]any{
		"role": "editor",
	})
	if status != http.StatusOK {
		t.Fatalf("grant bob project editor status=%d body=%s", status, string(body))
	}

	// Bob reads sharedLocalProj on Pod B: sees storage location, owner, online status, and clear contribution notice.
	status, body = doJSON(http.MethodGet, urlB+"/v1/projects/"+sharedLocalProj.ID, bobCookies, nil)
	if status != http.StatusOK {
		t.Fatalf("bob GET sharedLocalProj on Pod B status=%d body=%s", status, string(body))
	}
	var bobProjView workspace.ProjectDetail
	_ = json.Unmarshal(body, &bobProjView)
	if bobProjView.MyRole != workspace.RoleEditor || bobProjView.Storage.StorageOwnerUserID != aliceID || !bobProjView.Storage.Online {
		t.Fatalf("unexpected bob project view: %+v", bobProjView)
	}
	if !strings.Contains(bobProjView.Storage.ContributionNotice, "owner's local data connector") {
		t.Fatalf("expected clear local storage contribution notice, got %q", bobProjView.Storage.ContributionNotice)
	}

	// Bob can update project instructions as editor, but CANNOT read secretSharedProj, Alice's personal project, or Alice's connector!
	status, _ = doJSON(http.MethodPatch, urlB+"/v1/projects/"+sharedLocalProj.ID, bobCookies, map[string]any{
		"instructions": "Updated shared family instructions.",
	})
	if status != http.StatusOK {
		t.Fatalf("bob editor update project instructions status=%d, want 200", status)
	}
	status, _ = doJSON(http.MethodGet, urlB+"/v1/projects/"+secretSharedProj.ID, bobCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("bob reading ungranted shared project status=%d, want 403", status)
	}
	status, _ = doJSON(http.MethodGet, urlB+"/v1/projects/"+aliceDefaultProj, bobCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("bob reading alice personal project status=%d, want 403", status)
	}
	// Connector ownership remains strictly separate from workspace/project membership.
	status, _ = doJSON(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID, bobCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("project membership must NOT grant connector access, status=%d, want 403", status)
	}

	// Effective instructions preview on shared project omits Bob's private global instructions by default.
	status, body = doJSON(http.MethodGet, urlB+"/v1/projects/"+sharedLocalProj.ID+"/instructions/effective?preview_user_global=BobsSecretTone", bobCookies, nil)
	if status != http.StatusOK {
		t.Fatalf("effective instructions status=%d body=%s", status, string(body))
	}
	var eff workspace.EffectiveInstructions
	_ = json.Unmarshal(body, &eff)
	if eff.PrivateInstructionsIncluded || strings.Contains(string(body), "BobsSecretTone") {
		t.Fatalf("shared project leaked private global instructions by default: %s", string(body))
	}

	// 6. Disconnect Alice's local connector -> Pod B immediately reports storage offline and unsaved-if-offline.
	cancelAgent()
	deadline := time.Now().Add(4 * time.Second)
	for {
		status, body = doJSON(http.MethodGet, urlB+"/v1/projects/"+sharedLocalProj.ID, bobCookies, nil)
		if status == http.StatusOK {
			var view workspace.ProjectDetail
			_ = json.Unmarshal(body, &view)
			if !view.Storage.Online && view.Storage.UnsavedIfOffline {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected storage_online=false after connector disconnect, last body=%s", string(body))
		}
		time.Sleep(100 * time.Millisecond)
	}

	// 7. Storage migration without confirm_migration=true fails; with confirm_migration=true succeeds.
	status, _ = doJSON(http.MethodPost, urlA+"/v1/projects/"+sharedLocalProj.ID+"/storage/migrate", aliceCookies, map[string]any{
		"storage_mode":      "hosted",
		"confirm_migration": false,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("unconfirmed storage migration status=%d, want 400", status)
	}
	status, _ = doJSON(http.MethodPost, urlA+"/v1/projects/"+sharedLocalProj.ID+"/storage/migrate", aliceCookies, map[string]any{
		"storage_mode":      "hosted",
		"confirm_migration": true,
	})
	if status != http.StatusOK {
		t.Fatalf("confirmed storage migration status=%d, want 200", status)
	}

	// 8. Revoking Bob's project membership on Pod A immediately blocks Bob's reads and writes on Pod B.
	status, _ = doJSON(http.MethodDelete, urlA+"/v1/projects/"+sharedLocalProj.ID+"/members/"+bobID, aliceCookies, nil)
	if status != http.StatusNoContent {
		t.Fatalf("revoke bob project access status=%d, want 204", status)
	}
	status, _ = doJSON(http.MethodGet, urlB+"/v1/projects/"+sharedLocalProj.ID, bobCookies, nil)
	if status != http.StatusForbidden {
		t.Fatalf("revoked member read on Pod B status=%d, want 403", status)
	}
	status, _ = doJSON(http.MethodPatch, urlB+"/v1/projects/"+sharedLocalProj.ID, bobCookies, map[string]any{
		"instructions": "Should fail after revoke",
	})
	if status != http.StatusForbidden {
		t.Fatalf("revoked member write on Pod B status=%d, want 403", status)
	}
}

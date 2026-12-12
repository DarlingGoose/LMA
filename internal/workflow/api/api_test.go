package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/api"
	"github.com/DarlingGoose/lma/internal/workflow/artifact"
	"github.com/DarlingGoose/lma/internal/workflow/recovery"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	"github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/gorilla/mux"
)

type testAuth struct {
	allowedProjects map[string]bool
	revoked         bool
}

func (a *testAuth) AuthenticateProject(r *http.Request, projectID, _ string) (api.AuthenticatedPrincipal, error) {
	if r.Header.Get("X-Test-User") == "" {
		return api.AuthenticatedPrincipal{}, workflow.NewError(workflow.ErrCodeUnauthorized, "authentication required")
	}
	if a.revoked || !a.allowedProjects[projectID] {
		return api.AuthenticatedPrincipal{}, workflow.NewError(workflow.ErrCodeForbidden, "project access denied")
	}
	return api.AuthenticatedPrincipal{
		PrincipalID:   r.Header.Get("X-Test-User"),
		PrincipalKind: workflow.PrincipalBrowser,
		StorageMode:   workflow.StorageModeHosted,
	}, nil
}

func buildTestRouter(svc *api.Service) *mux.Router {
	r := mux.NewRouter()
	r.HandleFunc("/v1/work/capabilities", svc.HandleCapabilities).Methods(http.MethodGet)
	r.HandleFunc("/v1/projects/{projectId}/runs", svc.HandleCreateRun).Methods(http.MethodPost)
	r.HandleFunc("/v1/projects/{projectId}/runs", svc.HandleListRuns).Methods(http.MethodGet)
	r.HandleFunc("/v1/projects/{projectId}/runs/{runId}", svc.HandleGetRun).Methods(http.MethodGet)
	r.HandleFunc("/v1/projects/{projectId}/runs/{runId}/tasks", svc.HandleListTasks).Methods(http.MethodGet)
	r.HandleFunc("/v1/projects/{projectId}/runs/{runId}/events", svc.HandleEventsSSE).Methods(http.MethodGet)
	r.HandleFunc("/v1/projects/{projectId}/runs/{runId}/pause", svc.HandlePauseRun).Methods(http.MethodPost)
	r.HandleFunc("/v1/projects/{projectId}/runs/{runId}/resume", svc.HandleResumeRun).Methods(http.MethodPost)
	r.HandleFunc("/v1/projects/{projectId}/runs/{runId}/cancel", svc.HandleCancelRun).Methods(http.MethodPost)
	r.HandleFunc("/v1/projects/{projectId}/runs/{runId}/approvals/{approvalId}", svc.HandleApprovalDecision).Methods(http.MethodPost)
	r.HandleFunc("/v1/projects/{projectId}/runs/{runId}/artifacts/{artifactId}/content", svc.HandleDownloadArtifact).Methods(http.MethodGet)
	return r
}

func TestRunDetailShowsSafeActivityEvents(t *testing.T) {
	st := store.NewMemoryStore()
	svc := api.NewService(api.ServiceConfig{Enabled: true, Store: st, Auth: &testAuth{allowedProjects: map[string]bool{"proj-1": true}}})
	router := buildTestRouter(svc)
	create := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs", bytes.NewBufferString(`{"objective":"Inspect a project"}`))
	request.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(create, request)
	if create.Code != http.StatusAccepted {
		t.Fatalf("create run: %d %s", create.Code, create.Body.String())
	}
	var created api.CreateRunResponse
	if err := json.Unmarshal(create.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	next := created.Run
	next.Status = workflow.RunStatusQueued
	if _, err := st.TransitionRun(context.Background(), "proj-1", next.ID, next.Version, next, &workflow.OutboxEvent{Type: "run.queued", RunID: next.ID, ProjectID: "proj-1", Meta: map[string]string{"private": "secret-canary"}}); err != nil {
		t.Fatal(err)
	}
	get := httptest.NewRecorder()
	getRequest := httptest.NewRequest(http.MethodGet, "/v1/projects/proj-1/runs/"+next.ID, nil)
	getRequest.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(get, getRequest)
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), `"type":"run.queued"`) {
		t.Fatalf("missing activity event: %d %s", get.Code, get.Body.String())
	}
	if strings.Contains(get.Body.String(), "secret-canary") {
		t.Fatal("run detail exposed private event metadata")
	}
}

func TestWorkAPIRejectsRunsWithoutExecutor(t *testing.T) {
	st := store.NewMemoryStore()
	svc := api.NewService(api.ServiceConfig{
		Enabled: true, Store: st, Auth: &testAuth{allowedProjects: map[string]bool{"proj-1": true}},
		ExecutionUnavailableReason: "Workflow execution is not configured",
	})
	router := buildTestRouter(svc)
	capabilities := httptest.NewRecorder()
	router.ServeHTTP(capabilities, httptest.NewRequest(http.MethodGet, "/v1/work/capabilities", nil))
	if capabilities.Code != http.StatusOK || !strings.Contains(capabilities.Body.String(), `"execution_available":false`) {
		t.Fatalf("expected unavailable execution capability, got %d %s", capabilities.Code, capabilities.Body.String())
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs", bytes.NewBufferString(`{"objective":"Do work"}`))
	req.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "execution_unavailable") {
		t.Fatalf("expected explicit 503, got %d %s", rec.Code, rec.Body.String())
	}
	if runs, err := st.ListRuns(context.Background(), workflow.ListRunsFilter{ProjectID: "proj-1"}); err != nil || len(runs) != 0 {
		t.Fatalf("inert run was stored: %d, %v", len(runs), err)
	}
}

func TestWorkAPIReadinessAndDispatch(t *testing.T) {
	st := store.NewMemoryStore()
	ready := false
	var dispatched []workflow.Run
	svc := api.NewService(api.ServiceConfig{
		Enabled: true, Store: st, Auth: &testAuth{allowedProjects: map[string]bool{"proj-1": true}},
		GlobalReadiness: func(context.Context) error {
			if !ready {
				return workflow.NewError(workflow.ErrCodeCapabilityNotFound, "no online model")
			}
			return nil
		},
		Readiness: func(_ context.Context, projectID string, p api.AuthenticatedPrincipal) error {
			if projectID != "proj-1" || p.PrincipalID != "user-1" {
				t.Fatalf("wrong readiness scope: %s %+v", projectID, p)
			}
			if !ready {
				return workflow.NewError(workflow.ErrCodeCapabilityNotFound, "no online model")
			}
			return nil
		},
		Dispatch: func(r workflow.Run) { dispatched = append(dispatched, r) },
	})
	router := buildTestRouter(svc)
	capabilities := httptest.NewRecorder()
	router.ServeHTTP(capabilities, httptest.NewRequest(http.MethodGet, "/v1/work/capabilities", nil))
	if capabilities.Code != http.StatusOK || !strings.Contains(capabilities.Body.String(), `"execution_available":false`) {
		t.Fatalf("unready capability response: %d %s", capabilities.Code, capabilities.Body.String())
	}
	post := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs", bytes.NewBufferString(`{"objective":"Summarize","allow_cross_device":true,"idempotency_key":"same"}`))
		req.Header.Set("X-Test-User", "user-1")
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := post(); rec.Code != http.StatusServiceUnavailable || len(dispatched) != 0 {
		t.Fatalf("unready submission: %d %s", rec.Code, rec.Body.String())
	}
	ready = true
	capabilities = httptest.NewRecorder()
	router.ServeHTTP(capabilities, httptest.NewRequest(http.MethodGet, "/v1/work/capabilities", nil))
	if capabilities.Code != http.StatusOK || !strings.Contains(capabilities.Body.String(), `"execution_available":true`) {
		t.Fatalf("ready capability response: %d %s", capabilities.Code, capabilities.Body.String())
	}
	if rec := post(); rec.Code != http.StatusAccepted || len(dispatched) != 1 {
		t.Fatalf("ready submission: %d %s, dispatches=%d", rec.Code, rec.Body.String(), len(dispatched))
	}
	if !dispatched[0].Snapshot.AllowCrossDevice {
		t.Fatal("cross-device authorization was not snapshotted")
	}
	if rec := post(); rec.Code != http.StatusOK || len(dispatched) != 1 {
		t.Fatalf("deduplicated submission: %d %s, dispatches=%d", rec.Code, rec.Body.String(), len(dispatched))
	}
}

func TestWorkAPIEndToEndSecurityIdempotencySSEAndDownloads(t *testing.T) {
	st := store.NewMemoryStore()
	approvals := security.NewApprovalStore(nil)
	budgets := security.NewDurableBudgetLedger(nil)
	artSvc, _ := artifact.NewService(st, budgets, nil)
	lifecycle, _ := recovery.NewLifecycleController(recovery.ControllerConfig{
		Store: st, Approvals: approvals, Budgets: budgets,
	})
	auth := &testAuth{allowedProjects: map[string]bool{"proj-1": true}}

	// 1. Disabled feature returns 503 while capabilities advertises enabled=false.
	disabledSvc := api.NewService(api.ServiceConfig{Enabled: false, Store: st, Auth: auth})
	dr := buildTestRouter(disabledSvc)

	rec := httptest.NewRecorder()
	dr.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/work/capabilities", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("capabilities disabled check failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs", bytes.NewBufferString(`{"objective":"x"}`))
	req.Header.Set("X-Test-User", "user-1")
	dr.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when feature disabled, got %d", rec.Code)
	}

	// 2. Enabled service: submit run, reject unknown fields, idempotent deduplication, cross-project denial.
	svc := api.NewService(api.ServiceConfig{
		Enabled:   true,
		Store:     st,
		Artifacts: artSvc,
		Lifecycle: lifecycle,
		Approvals: approvals,
		Budgets:   budgets,
		Auth:      auth,
	})
	router := buildTestRouter(svc)

	// Reject unknown fields (e.g. caller attempting to inject auth_grant).
	rec = httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs", bytes.NewBufferString(`{"objective":"x","auth_grant":"admin"}`))
	badReq.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(rec, badReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown field auth_grant, got %d %s", rec.Code, rec.Body.String())
	}

	// Submit run with idempotency key.
	body := `{"objective":"Generate task archive","idempotency_key":"idem-1"}`
	rec1 := httptest.NewRecorder()
	r1 := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs", bytes.NewBufferString(body))
	r1.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(rec1, r1)
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d %s", rec1.Code, rec1.Body.String())
	}
	var createResp api.CreateRunResponse
	_ = json.Unmarshal(rec1.Body.Bytes(), &createResp)
	runID := createResp.Run.ID

	// Duplicate submission returns 200 with deduplicated=true and same run ID.
	rec2 := httptest.NewRecorder()
	r2 := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs", bytes.NewBufferString(body))
	r2.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(rec2, r2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"deduplicated":true`) || !strings.Contains(rec2.Body.String(), runID) {
		t.Fatalf("expected idempotent 200 dedup for %s, got %d %s", runID, rec2.Code, rec2.Body.String())
	}

	// Cross-project ID guessing fails closed with 403.
	recCross := httptest.NewRecorder()
	rCross := httptest.NewRequest(http.MethodGet, "/v1/projects/proj-OTHER/runs/"+runID, nil)
	rCross.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(recCross, rCross)
	if recCross.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-project access, got %d", recCross.Code)
	}

	// Pause, SSE replay, and Cancel.
	recPause := httptest.NewRecorder()
	rPause := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs/"+runID+"/pause", nil)
	rPause.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(recPause, rPause)
	if recPause.Code != http.StatusOK {
		t.Fatalf("PauseRun failed: %d %s", recPause.Code, recPause.Body.String())
	}

	recSSE := httptest.NewRecorder()
	rSSE := httptest.NewRequest(http.MethodGet, "/v1/projects/proj-1/runs/"+runID+"/events?after_sequence=0", nil)
	rSSE.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(recSSE, rSSE)
	if recSSE.Code != http.StatusOK || !strings.Contains(recSSE.Body.String(), "event: run.paused") {
		t.Fatalf("SSE replay missing run.paused event: %d %s", recSSE.Code, recSSE.Body.String())
	}

	// Artifact download blocks unpublished draft, then succeeds after publish with safe attachment headers.
	stagedArt, err := artSvc.StageArtifact(context.Background(), "proj-1", runID, "t1", "att1", "report.md", "text/markdown", []byte("# Hello\n"), nil)
	if err != nil {
		t.Fatalf("StageArtifact: %v", err)
	}
	recDL1 := httptest.NewRecorder()
	rDL1 := httptest.NewRequest(http.MethodGet, "/v1/projects/proj-1/runs/"+runID+"/artifacts/"+stagedArt.ID+"/content", nil)
	rDL1.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(recDL1, rDL1)
	if recDL1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unpublished artifact download, got %d", recDL1.Code)
	}

	_, _ = artSvc.PublishArtifact(context.Background(), "proj-1", stagedArt.ID, nil, false, nil)
	recDL2 := httptest.NewRecorder()
	rDL2 := httptest.NewRequest(http.MethodGet, "/v1/projects/proj-1/runs/"+runID+"/artifacts/"+stagedArt.ID+"/content", nil)
	rDL2.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(recDL2, rDL2)
	if recDL2.Code != http.StatusOK || recDL2.Header().Get("X-Content-Type-Options") != "nosniff" || recDL2.Body.String() != "# Hello\n" {
		t.Fatalf("published artifact download failed: %d headers=%v body=%q", recDL2.Code, recDL2.Header(), recDL2.Body.String())
	}

	// Approval decision endpoint.
	apr, _ := approvals.Request(security.ApprovalBinding{
		PrincipalID: "user-1", ProjectID: "proj-1", RunID: runID, TaskID: "t2", CapabilityID: "ext.write",
	}, "confirm write", 5*time.Minute)
	for _, tc := range []struct {
		user    string
		visible bool
	}{{"user-1", true}, {"user-2", false}} {
		get := httptest.NewRequest(http.MethodGet, "/v1/projects/proj-1/runs/"+runID, nil)
		get.Header.Set("X-Test-User", tc.user)
		got := httptest.NewRecorder()
		router.ServeHTTP(got, get)
		if got.Code != http.StatusOK || strings.Contains(got.Body.String(), apr.ID) != tc.visible {
			t.Fatalf("approval visibility user=%s code=%d body=%s", tc.user, got.Code, got.Body.String())
		}
	}
	wrongRun := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs/other-run/approvals/"+apr.ID, bytes.NewBufferString(`{"approve":true}`))
	wrongRun.Header.Set("X-Test-User", "user-1")
	wrongRec := httptest.NewRecorder()
	router.ServeHTTP(wrongRec, wrongRun)
	if wrongRec.Code == http.StatusOK {
		t.Fatalf("cross-run approval was accepted: %s", wrongRec.Body.String())
	}
	recApr := httptest.NewRecorder()
	rApr := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs/"+runID+"/approvals/"+apr.ID, bytes.NewBufferString(`{"approve":true}`))
	rApr.Header.Set("X-Test-User", "user-1")
	router.ServeHTTP(recApr, rApr)
	if recApr.Code != http.StatusOK || !strings.Contains(recApr.Body.String(), `"state":"approved"`) {
		t.Fatalf("approval decision failed: %d %s", recApr.Code, recApr.Body.String())
	}
}

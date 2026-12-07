package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/api"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/domains/coding"
	"github.com/DarlingGoose/lma/internal/workflow/domains/gitprovider"
	"github.com/DarlingGoose/lma/internal/workflow/domains/repo"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/DarlingGoose/lma/internal/workflow/store"
)

type patchFixtureModel struct{}

type reviewFixtureModel struct{}

func (reviewFixtureModel) RunModel(_ context.Context, _ reliability.AuthContext, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	if !strings.Contains(string(req.ResolvedInputs["pr_snapshot"]), "src/fix.go") {
		return workflow.ModelCallResult{}, workflow.NewError(workflow.ErrCodeInvalidContract, "selected PR snapshot missing")
	}
	return workflow.ModelCallResult{MediaType: "application/json", Payload: []byte(`{"findings":[{"path":"src/fix.go","issue":"Check the changed branch"}]}`)}, nil
}

func (patchFixtureModel) RunModel(_ context.Context, _ reliability.AuthContext, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	if len(req.ResolvedInputs["source"]) == 0 {
		return workflow.ModelCallResult{}, workflow.NewError(workflow.ErrCodeInvalidContract, "missing observed source")
	}
	return workflow.ModelCallResult{MediaType: "text/plain", Payload: []byte("--- a/parser.go\n+++ b/parser.go\n@@ -1 +1 @@\n-bug\n+fixed\n")}, nil
}

type selectedModeCatalog struct{}

func (selectedModeCatalog) Resolve(_ context.Context, _ reliability.AuthContext, _ workflow.Scope, id string) (workflow.CapabilitySummary, bool, error) {
	switch id {
	case "coding.session.open", "repo.inventory", "repo.search", "git.pr.snapshot":
		return workflow.CapabilitySummary{ID: id, Version: "1"}, true, nil
	default:
		return workflow.CapabilitySummary{}, false, nil
	}
}

func TestSelectedWorkflowsCompileRealPlans(t *testing.T) {
	st := store.NewMemoryStore()
	svc := api.NewService(api.ServiceConfig{Enabled: true, Store: st, Auth: &testAuth{allowedProjects: map[string]bool{"proj-1": true}},
		CodingEnabled: true, ReviewEnabled: true, Capabilities: selectedModeCatalog{}})
	router := buildTestRouter(svc)
	for _, tc := range []struct {
		name, body, templateID, firstCapability string
		taskCount                               int
	}{
		{"coding", `{"objective":"Fix parser bug","workflow":{"mode":"coding","repo_id":"repo-1","autonomy":"suggest"}}`, "coding.suggest_patch", "coding.session.open", 4},
		{"review", `{"objective":"Review PR","workflow":{"mode":"review","repo_id":"repo-1","pr_number":42,"autonomy":"read_only"}}`, "review.pr_evidence_audit", "git.pr.snapshot", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs", bytes.NewBufferString(tc.body))
			req.Header.Set("X-Test-User", "user-1")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
			}
			var result api.CreateRunResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Run.ActivePlanRevision != 1 || result.Run.Snapshot.Template == nil || result.Run.Snapshot.Template.TemplateID != tc.templateID {
				t.Fatalf("missing compiled plan: %+v", result.Run)
			}
			plan, err := st.GetPlanRevision(context.Background(), "proj-1", result.Run.ID, 1)
			if err != nil || len(plan.Tasks) != tc.taskCount || plan.Tasks[0].Capability.CapabilityID != tc.firstCapability {
				t.Fatalf("plan=%+v err=%v", plan, err)
			}
			if tc.name == "review" {
				var args map[string]any
				if err := json.Unmarshal(plan.Tasks[0].Arguments, &args); err != nil {
					t.Fatal(err)
				}
				if args["repo_id"] != "repo-1" || args["pr_number"] != float64(42) {
					t.Fatalf("PR parameters not bound as typed values: %v", args)
				}
			}
		})
	}
}

func TestSelectedWorkflowUnavailableAndInvalidModesFailClosed(t *testing.T) {
	svc := api.NewService(api.ServiceConfig{Enabled: true, Store: store.NewMemoryStore(), Auth: &testAuth{allowedProjects: map[string]bool{"proj-1": true}}})
	router := buildTestRouter(svc)
	for _, body := range []string{
		`{"objective":"Fix code","workflow":{"mode":"coding","repo_id":"repo-1","autonomy":"suggest"}}`,
		`{"objective":"Review PR","workflow":{"mode":"review","repo_id":"repo-1","pr_number":0}}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs", bytes.NewBufferString(body))
		req.Header.Set("X-Test-User", "user-1")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code == http.StatusAccepted {
			t.Fatalf("unavailable mode was accepted: %s", rec.Body.String())
		}
	}
}

func TestCodingSelectionExecutesAndDownloadsPublishedPatch(t *testing.T) {
	ctx := context.Background()
	fixture := fstest.MapFS{"parser.go": &fstest.MapFile{Data: []byte("bug\n")}}
	sandbox := &repo.SandboxedRepo{FS: fixture, Snapshot: repo.SnapshotMeta{CommitSHA: "base-1", Pinned: true, RootLabel: "repo-1"}}
	mgr, err := coding.NewSessionManager("", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	reg := capability.NewRegistry(capability.RegistryOptions{})
	if err := repo.RegisterCapabilities(reg, "", "proj-1", sandbox); err != nil {
		t.Fatal(err)
	}
	if err := coding.RegisterCapabilities(reg, mgr, "", "proj-1", func(repoID string) (fs.FS, coding.RepoIdentity, error) {
		if repoID != "repo-1" {
			return nil, coding.RepoIdentity{}, workflow.NewError(workflow.ErrCodeNotFound, "repository not found")
		}
		return fixture, coding.RepoIdentity{ID: repoID, BaseCommit: "base-1"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	st := store.NewMemoryStore()
	svc := api.NewService(api.ServiceConfig{Enabled: true, Store: st, Auth: &testAuth{allowedProjects: map[string]bool{"proj-1": true}}, CodingEnabled: true, Capabilities: reg})
	router := buildTestRouter(svc)
	req := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs", bytes.NewBufferString(`{"objective":"Fix parser bug","workflow":{"mode":"coding","repo_id":"repo-1","autonomy":"suggest"}}`))
	req.Header.Set("X-Test-User", "user-1")
	created := httptest.NewRecorder()
	router.ServeHTTP(created, req)
	if created.Code != http.StatusAccepted {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	var response api.CreateRunResponse
	if err := json.Unmarshal(created.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	exec, err := engine.NewExecutor(engine.ExecutorConfig{Store: st, Catalog: reg, Capabilities: reg, Models: patchFixtureModel{}})
	if err != nil {
		t.Fatal(err)
	}
	finalRun, err := exec.ExecuteRun(ctx, nil, "proj-1", response.Run.ID)
	if err != nil || finalRun.Status != workflow.RunStatusCompleted {
		t.Fatalf("execute: run=%+v err=%v", finalRun, err)
	}
	output, ok := finalRun.DeliverableOutputs["proposed.patch"]
	if !ok || !output.Published {
		t.Fatalf("patch not published: %+v", finalRun.DeliverableOutputs)
	}
	download := httptest.NewRequest(http.MethodGet, "/v1/projects/proj-1/runs/"+finalRun.ID+"/artifacts/"+output.PayloadID+"/content", nil)
	download.Header.Set("X-Test-User", "user-1")
	got := httptest.NewRecorder()
	router.ServeHTTP(got, download)
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "+fixed") || got.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download: %d %s", got.Code, got.Body.String())
	}
}

func TestReviewSelectionExecutesAgainstSelectedPR(t *testing.T) {
	provider := gitprovider.NewMockGitProvider("github", nil)
	provider.Snapshots["repo-1#42"] = gitprovider.PRSnapshot{
		Repo:         gitprovider.RepositoryMeta{ImmutableID: "repo-1"},
		PR:           gitprovider.PullRequest{Number: 42, RepoImmutableID: "repo-1", HeadSHA: "head-42"},
		ChangedFiles: []gitprovider.PRFileChange{{Path: "src/fix.go", Status: "modified", Patch: "+fixed"}},
	}
	reg := capability.NewRegistry(capability.RegistryOptions{})
	if err := gitprovider.RegisterCapabilities(reg, gitprovider.NewGitBrokerService(provider, nil, nil, nil, nil), "proj-1"); err != nil {
		t.Fatal(err)
	}
	st := store.NewMemoryStore()
	svc := api.NewService(api.ServiceConfig{Enabled: true, Store: st, Auth: &testAuth{allowedProjects: map[string]bool{"proj-1": true}}, ReviewEnabled: true, Capabilities: reg})
	router := buildTestRouter(svc)
	req := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/runs", bytes.NewBufferString(`{"objective":"Review PR","workflow":{"mode":"review","repo_id":"repo-1","pr_number":42,"autonomy":"read_only"}}`))
	req.Header.Set("X-Test-User", "user-1")
	created := httptest.NewRecorder()
	router.ServeHTTP(created, req)
	if created.Code != http.StatusAccepted {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	var response api.CreateRunResponse
	if err := json.Unmarshal(created.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	exec, err := engine.NewExecutor(engine.ExecutorConfig{Store: st, Catalog: reg, Capabilities: reg, Models: reviewFixtureModel{}})
	if err != nil {
		t.Fatal(err)
	}
	finalRun, err := exec.ExecuteRun(context.Background(), nil, "proj-1", response.Run.ID)
	if err != nil || finalRun.Status != workflow.RunStatusCompleted {
		t.Fatalf("execute: run=%+v err=%v", finalRun, err)
	}
	if !finalRun.DeliverableOutputs["review-report.json"].Published {
		t.Fatalf("review report was not published: %+v", finalRun.DeliverableOutputs)
	}
}

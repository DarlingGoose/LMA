package apiserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DarlingGoose/lma/internal/workflow"
	workflowapi "github.com/DarlingGoose/lma/internal/workflow/api"
)

func TestWorkEndpointsAdvertiseCapabilities(t *testing.T) {
	svc := workflowapi.NewService(workflowapi.ServiceConfig{Enabled: true})
	eps := workEndpoints(svc)
	if len(eps) != 18 {
		t.Fatalf("expected 18 work endpoints, got %d", len(eps))
	}

	var foundCap bool
	for _, ep := range eps {
		if ep.Path == "/v1/work/capabilities" {
			foundCap = true
			if !ep.Access.Public {
				t.Fatalf("/v1/work/capabilities should be public for capability discovery")
			}
			rec := httptest.NewRecorder()
			ep.Handler(rec, httptest.NewRequest(http.MethodGet, "/v1/work/capabilities", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("capabilities status = %d, want 200", rec.Code)
			}
		}
	}
	if !foundCap {
		t.Fatal("missing /v1/work/capabilities endpoint")
	}
}

func TestWorkAuthenticatorRequiresSession(t *testing.T) {
	auth := workAuthenticator{}
	_, err := auth.AuthenticateProject(httptest.NewRequest(http.MethodGet, "/v1/projects/p1/runs", nil), "p1", "runs:list")
	if workflow.CodeOf(err) != workflow.ErrCodeUnauthorized {
		t.Fatalf("expected unauthorized error, got %v", err)
	}
}

func TestOriginGuardAllowsGitHubWebhookWithoutOrigin(t *testing.T) {
	handler := originGuard("https://my-lma.example")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))

	req := httptest.NewRequest(http.MethodPost, "/v1/webhooks/github/sub-1", nil)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusAccepted {
		t.Fatalf("webhook POST without Origin: status %d, want 202", res.Code)
	}

	evil := httptest.NewRequest(http.MethodPost, "/v1/webhooks/github/sub-1", nil)
	evil.Header.Set("Origin", "https://evil.example")
	evilRes := httptest.NewRecorder()
	handler.ServeHTTP(evilRes, evil)
	if evilRes.Code != http.StatusForbidden {
		t.Fatalf("webhook POST with cross-site Origin: status %d, want 403", evilRes.Code)
	}
}

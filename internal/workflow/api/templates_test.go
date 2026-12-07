package api_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/workflow/api"
	"github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/gorilla/mux"
)

func TestTemplateValidationEndpointValidAndMalformedGraphs(t *testing.T) {
	st := store.NewMemoryStore()
	auth := &testAuth{allowedProjects: map[string]bool{"proj-1": true}}
	svc := api.NewService(api.ServiceConfig{Enabled: true, Store: st, Auth: auth})

	r := mux.NewRouter()
	r.HandleFunc("/v1/projects/{projectId}/templates/validate", svc.HandleValidateTemplate).Methods(http.MethodPost)

	// 1. Valid two-stage template returns valid=true and content_hash.
	validJSON := `{
		"schema_version":"1","id":"custom.two_stage","version":"1.0.0","name":"Two Stage","mode":"fixed",
		"tasks":[
			{"id":"step1","name":"Draft","kind":"generate","retry_class":"transient","expected_output":{"output_name":"draft","media_type":"text/markdown"}},
			{"id":"step2","name":"Polish","kind":"generate","dependencies":["step1"],"inputs":[{"name":"draft","kind":"upstream_output","task_id":"step1","output_name":"draft"}],"retry_class":"transient","expected_output":{"output_name":"final","media_type":"text/markdown"}}
		],
		"deliverables":[{"name":"out.md","required":true,"media_type":"text/markdown","source_task_id":"step2","output_name":"final"}]
	}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/templates/validate", bytes.NewBufferString(validJSON))
	req.Header.Set("X-Test-User", "user-1")
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"valid":true`) {
		t.Fatalf("expected valid=true, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Cyclic template returns valid=false with cycle_detected and zero side effects.
	cyclicJSON := `{
		"schema_version":"1","id":"custom.cyclic","version":"1.0.0","name":"Cyclic","mode":"fixed",
		"tasks":[
			{"id":"a","name":"A","kind":"generate","dependencies":["b"],"retry_class":"none","expected_output":{"output_name":"o1","media_type":"text/plain"}},
			{"id":"b","name":"B","kind":"generate","dependencies":["a"],"retry_class":"none","expected_output":{"output_name":"o2","media_type":"text/plain"}}
		]
	}`
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/templates/validate", bytes.NewBufferString(cyclicJSON))
	req2.Header.Set("X-Test-User", "user-1")
	r.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"cycle_detected"`) {
		t.Fatalf("expected cycle_detected, got %d %s", rec2.Code, rec2.Body.String())
	}

	// 3. Unauthorized shell capability returns capability_denied.
	shellJSON := `{
		"schema_version":"1","id":"custom.shell","version":"1.0.0","name":"Shell","mode":"fixed",
		"tasks":[
			{"id":"s1","name":"Shell","kind":"tool","capability":{"capability_id":"shell.exec","effect_class":"external_mutation","required":true},"retry_class":"none","expected_output":{"output_name":"o","media_type":"text/plain"}}
		]
	}`
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/v1/projects/proj-1/templates/validate", bytes.NewBufferString(shellJSON))
	req3.Header.Set("X-Test-User", "user-1")
	r.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK || !strings.Contains(rec3.Body.String(), `"capability_denied"`) {
		t.Fatalf("expected capability_denied, got %d %s", rec3.Code, rec3.Body.String())
	}
}

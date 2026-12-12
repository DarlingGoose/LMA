package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestListGitHubRepositories(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" || r.URL.Path != "/user/repos" {
			t.Errorf("unexpected discovery request: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":123,"full_name":"owner/repo","private":true}]`))
	}))
	defer server.Close()

	repos, err := listGitHubRepositories(context.Background(), server.Client(), server.URL, "test-token")
	if err != nil || len(repos) != 1 || repos[0].ID != 123 || repos[0].FullName != "owner/repo" {
		t.Fatalf("unexpected repositories: %#v, %v", repos, err)
	}
}

func TestListGitHubInstallationRepositoriesAndRedactedError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/installation/repositories" {
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"repositories":[{"id":456,"full_name":"org/app"}]}`))
	}))
	defer server.Close()

	repos, err := listGitHubRepositories(context.Background(), server.Client(), server.URL, "ghs_test")
	if err != nil || len(repos) != 1 || repos[0].ID != 456 {
		t.Fatalf("unexpected installation repositories: %#v, %v", repos, err)
	}

	badServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("secret-token"))
	}))
	defer badServer.Close()
	_, err = listGitHubRepositories(context.Background(), badServer.Client(), badServer.URL, "secret-token")
	if err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("error must not expose token: %v", err)
	}
}

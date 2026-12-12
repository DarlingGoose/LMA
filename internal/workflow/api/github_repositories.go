package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/gorilla/mux"
)

type githubRepository struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
	Private  bool   `json:"private"`
}

// HandleListGitHubRepositories uses the submitted token only for this bounded
// discovery request. The token is never stored or included in a response.
func (s *Service) HandleListGitHubRepositories(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	if _, ok := s.authenticate(w, r, mux.Vars(r)["projectId"], "secrets:create"); !ok {
		return
	}
	var payload struct {
		SecretValue string `json:"secret_value"`
	}
	if err := decodeStrictJSON(r, &payload); err != nil {
		writeWorkflowError(w, err)
		return
	}
	if payload.SecretValue == "" {
		writeWorkflowError(w, workflow.FieldError(workflow.ErrCodeInvalidArguments, "secret_value", "GitHub token is required"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	repos, err := listGitHubRepositories(ctx, &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}, "https://api.github.com", payload.SecretValue)
	payload.SecretValue = ""
	if err != nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeValidationFailed, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"repositories": repos})
}

func listGitHubRepositories(ctx context.Context, client *http.Client, baseURL, token string) ([]githubRepository, error) {
	// GitHub App installation tokens use a different discovery endpoint from PATs.
	endpoint := "/user/repos"
	if strings.HasPrefix(token, "ghs_") {
		endpoint = "/installation/repositories"
	}
	var repos []githubRepository
	for page := 1; page <= 10; page++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+endpoint+"?per_page=100&page="+strconv.Itoa(page), nil)
		if err != nil {
			return nil, fmt.Errorf("could not prepare GitHub request")
		}
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Accept", "application/vnd.github+json")
		request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		response, err := client.Do(request)
		if err != nil {
			return nil, fmt.Errorf("could not reach GitHub")
		}
		body, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
		response.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("could not read GitHub response")
		}
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("GitHub repository listing failed (HTTP %d); check the token and its repository access", response.StatusCode)
		}
		var batch []githubRepository
		if endpoint == "/installation/repositories" {
			var envelope struct {
				Repositories []githubRepository `json:"repositories"`
			}
			if json.Unmarshal(body, &envelope) != nil {
				return nil, fmt.Errorf("GitHub returned an invalid repository list")
			}
			batch = envelope.Repositories
		} else if json.Unmarshal(body, &batch) != nil {
			return nil, fmt.Errorf("GitHub returned an invalid repository list")
		}
		for _, repo := range batch {
			if repo.ID > 0 && repo.FullName != "" {
				repos = append(repos, repo)
			}
		}
		if len(batch) < 100 {
			break
		}
	}
	return repos, nil
}

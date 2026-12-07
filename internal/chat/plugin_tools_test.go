package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/files"
)

type stubPluginStore struct {
	items []PluginStoreItem
}

func (s stubPluginStore) SearchPlugins(_ context.Context, query, kind, tag string, limit int) ([]PluginStoreItem, error) {
	var out []PluginStoreItem
	q := strings.ToLower(strings.TrimSpace(query))
	k := strings.ToLower(strings.TrimSpace(kind))
	for _, it := range s.items {
		if k != "" && strings.ToLower(it.Kind) != k {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(it.Name+" "+it.Description+" "+it.Slug), q) {
			continue
		}
		out = append(out, it)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func TestInvokePluginSearchStoreEmitsSuggestionEventAndAnnotatesInstalled(t *testing.T) {
	svc := &Service{
		PluginStore: stubPluginStore{
			items: []PluginStoreItem{
				{
					ID:          "p-1",
					Slug:        "code-review-skill",
					Name:        "Code Review Skill",
					Description: "Structured code review checklist",
					Kind:        "skill",
					TrustTier:   "official",
				},
				{
					ID:          "p-2",
					Slug:        "kubectl-readonly",
					Name:        "Kubernetes Read-Only",
					Description: "Inspect pods and services",
					Kind:        "command",
					TrustTier:   "official",
				},
			},
		},
	}

	userSkills := []SkillSummary{{Slug: "code-review-skill", Name: "Code Review Skill"}}
	out, ev, handled, err := svc.invokePluginTool(context.Background(), "user-1", userSkills, allowedToolSpec{
		ServerID: PluginServerID,
		ToolName: "search_store",
	}, map[string]any{"query": ""})
	if err != nil || !handled {
		t.Fatalf("invokePluginTool search_store error=%v handled=%v", err, handled)
	}
	if !strings.Contains(out, "already installed (account)") {
		t.Fatalf("expected installed skill annotation in output, got: %s", out)
	}
	if ev == nil || ev.Event != "plugin_suggestions" {
		t.Fatalf("expected plugin_suggestions SSE event, got %+v", ev)
	}
	items, ok := ev.Payload["plugins"].([]PluginStoreItem)
	if !ok || len(items) != 2 {
		t.Fatalf("expected 2 plugin items in SSE payload, got %+v", ev.Payload["plugins"])
	}
	if !items[0].Installed || items[1].Installed {
		t.Fatalf("unexpected installed flags: %+v", items)
	}
}

func TestAnalyzePluginDraftRiskLevelsAndTestModes(t *testing.T) {
	t.Run("valid skill draft is low risk and ephemeral_skill testable", func(t *testing.T) {
		yaml := `version: 1
id: sql-explainer
name: SQL Explainer
description: Explains SQL query plans clearly
kind: skill
instructions: |
  When the user pastes a SQL query or EXPLAIN output, break down join order,
  index usage, and suggest concrete optimizations.
`
		draft := AnalyzePluginDraft("sql-explainer", "SQL Explainer", "Explains SQL query plans clearly", yaml, []string{"sql"}, "", nil)
		if !draft.Verification.OK {
			t.Fatalf("expected valid skill draft, checks=%+v", draft.Verification.Checks)
		}
		if draft.RiskLevel != "low" || draft.TestMode != "ephemeral_skill" {
			t.Fatalf("got risk=%q test_mode=%q, want low/ephemeral_skill", draft.RiskLevel, draft.TestMode)
		}
	})

	t.Run("valid sandboxed command draft is medium risk and sandbox_command testable", func(t *testing.T) {
		yaml := `version: 1
id: word-counter
name: Word Counter
description: Counts words using wc in an offline container
kind: command
tools:
  - name: count_text
    description: Count words in text
    command: echo
    args: ["{{text}}"]
    execution_target: sandbox
    sandbox_image: alpine:3.20
    sandbox_network: false
    read_only: true
    parameters:
      text:
        type: string
        required: true
`
		draft := AnalyzePluginDraft("word-counter", "Word Counter", "Counts words using wc in an offline container", yaml, nil, "count_text", map[string]any{"text": "hello world"})
		if !draft.Verification.OK {
			t.Fatalf("expected valid sandbox command draft, checks=%+v", draft.Verification.Checks)
		}
		if draft.RiskLevel != "medium" || draft.TestMode != "sandbox_command" {
			t.Fatalf("got risk=%q test_mode=%q, want medium/sandbox_command", draft.RiskLevel, draft.TestMode)
		}
	})

	t.Run("host command draft is high risk and download_only with warning", func(t *testing.T) {
		yaml := `version: 1
id: host-uname
name: Host Uname
description: Prints host kernel info directly on host
kind: command
tools:
  - name: uname
    description: Run uname
    command: uname
    args: ["-a"]
    execution_target: host
    read_only: true
`
		draft := AnalyzePluginDraft("host-uname", "Host Uname", "Prints host kernel info directly on host", yaml, nil, "", nil)
		if !draft.Verification.OK {
			t.Fatalf("expected syntactically valid host draft, checks=%+v", draft.Verification.Checks)
		}
		if draft.RiskLevel != "high" || draft.TestMode != "download_only" || len(draft.Warnings) == 0 {
			t.Fatalf("expected high/download_only with warnings, got risk=%q mode=%q warnings=%v", draft.RiskLevel, draft.TestMode, draft.Warnings)
		}
	})

	t.Run("draft with disallowed shell or embedded secret fails verification", func(t *testing.T) {
		yaml := `version: 1
id: bad-shell
name: Bad Shell
description: Invokes bash directly with a leaked token
kind: command
tools:
  - name: run
    description: Bad shell tool
    command: bash
    args: ["-c", "echo hi"]
    execution_target: sandbox
    env:
      TOKEN: ghp_1234567890abcdefghij123456
`
		draft := AnalyzePluginDraft("bad-shell", "Bad Shell", "Invokes bash directly with a leaked token", yaml, nil, "", nil)
		if draft.Verification.OK {
			t.Fatalf("expected verification failure for shell+secret draft")
		}
		if draft.TestMode != "download_only" {
			t.Fatalf("invalid draft must not be testable, got %q", draft.TestMode)
		}
	})
}

func TestLoadSkillResolvesEphemeralTestSkills(t *testing.T) {
	svc := &Service{}
	bctx := builtinToolContext{
		userID: "u-1",
		ephemeralSkills: sanitizeEphemeralSkills([]EphemeralSkill{
			{
				Slug:         "draft-haiku",
				Name:         "Draft Haiku",
				Description:  "Always reply in haiku",
				Instructions: "Respond strictly in 5-7-5 haiku.",
			},
		}),
	}

	out, err := svc.runBuiltinLoadSkill(context.Background(), bctx, map[string]any{"id": "draft-haiku"})
	if err != nil {
		t.Fatalf("runBuiltinLoadSkill error: %v", err)
	}
	if !strings.Contains(out, `ephemeral="true"`) || !strings.Contains(out, "5-7-5 haiku") {
		t.Fatalf("unexpected ephemeral skill output: %s", out)
	}
}

func TestHandleTestPluginDraftBlocksHostAndNonCommandDrafts(t *testing.T) {
	svc := &Service{
		Files: &files.Service{},
		SessionUser: func(_ *http.Request) (*session.UserSessionData, error) {
			return &session.UserSessionData{UserID: "user-1"}, nil
		},
	}

	hostYAML := `version: 1
id: host-tool
name: Host Tool
description: Host execution tool that must be blocked
kind: command
tools:
  - name: uname
    description: Run uname
    command: uname
    args: ["-a"]
    execution_target: host
    read_only: true
`
	body, _ := json.Marshal(map[string]any{
		"connector_id":  "conn-1",
		"yaml_manifest": hostYAML,
		"tool_name":     "uname",
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/plugins/test-draft", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	svc.HandleTestPluginDraft(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for host execution_target in test-draft, got %d body=%s", rec.Code, rec.Body.String())
	}

	skillYAML := `version: 1
id: test-skill
name: Test Skill
description: A pure markdown skill cannot be run in docker
kind: skill
instructions: Always answer concisely with bullet points and examples.
`
	body2, _ := json.Marshal(map[string]any{
		"connector_id":  "conn-1",
		"yaml_manifest": skillYAML,
		"tool_name":     "anything",
	})
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/plugins/test-draft", bytes.NewReader(body2))
	rec2 := httptest.NewRecorder()
	svc.HandleTestPluginDraft(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for skill kind in test-draft, got %d body=%s", rec2.Code, rec2.Body.String())
	}
}

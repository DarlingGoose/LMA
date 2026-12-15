package apiserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestChatReconnectAndApprovalReachOwningPod(t *testing.T) {
	dsn := startTempMariaDB(t)
	pod, base := startMCPRegistryPod(t, dsn, "reconnect-pod-b", strings.Repeat("s", 48), strings.Repeat("p", 48), 60)
	userID, _, _, cookies := registerUserAndDevice(t, pod, base, "reconnect_user", "ReconnectPass!2026")
	owner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-LMA-Chat-Forwarded") != "1" || len(r.Cookies()) == 0 {
			t.Errorf("request was not forwarded with its session: %v", r.Header)
		}
		if r.URL.Path == "/v1/chat/conversations/conv-1/active" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: tool_approval_required\ndata: {\"call_id\":\"call-1\"}\n\n")
			return
		}
		if r.URL.Path == "/v1/chat/tool-approvals/call-1" && r.Method == http.MethodPost {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path == "/v1/chat/turns/turn-1/cancel" && r.Method == http.MethodPost {
			_, _ = io.WriteString(w, `{"turn_id":"turn-1","cancelled":true}`)
			return
		}
		t.Errorf("unexpected forwarded request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer owner.Close()
	_, err := pod.DB.ExecContext(context.Background(), `INSERT INTO lma_chat_active_turns
		(conversation_id,turn_id,owner_user_id,owner_peer_url,approval_call_id,expires_at)
		VALUES (?,?,?,?,?,?)`, "conv-1", "turn-1", userID, owner.URL, "call-1", time.Now().UTC().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		method, path, body, want string
		status                   int
	}{
		{http.MethodGet, "/v1/chat/conversations/conv-1/active?stream=1", "", "tool_approval_required", http.StatusOK},
		{http.MethodPost, "/v1/chat/tool-approvals/call-1", `{"decision":"allow_once"}`, "", http.StatusNoContent},
		{http.MethodPost, "/v1/chat/turns/turn-1/cancel", "", `"cancelled":true`, http.StatusOK},
	} {
		req, err := http.NewRequest(tc.method, base+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", "https://lma.darlinggoose.com")
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.status || (tc.want != "" && !strings.Contains(string(data), tc.want)) {
			t.Fatalf("%s %s: status=%d body=%s", tc.method, tc.path, resp.StatusCode, data)
		}
	}
}

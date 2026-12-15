package chat

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestActiveTurnRequestForwarding(t *testing.T) {
	owner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/tool-approvals/call-1" || r.Method != http.MethodPost {
			t.Errorf("forwarded request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get(chatPeerForwardHeader) != "1" || r.Header.Get("Cookie") != "lma-session=test" {
			t.Errorf("forwarded headers = %v", r.Header)
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"decision":"allow_once"}` {
			t.Errorf("forwarded body = %s", body)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer owner.Close()

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/tool-approvals/call-1", strings.NewReader(`{"decision":"allow_once"}`))
	req.Header.Set("Cookie", "lma-session=test")
	w := httptest.NewRecorder()
	if !new(Service).forwardActiveTurnRequest(w, req, owner.URL) {
		t.Fatal("request was not forwarded")
	}
	if w.Code != http.StatusNoContent {
		t.Fatalf("forwarded status = %d", w.Code)
	}
	req.Header.Set(chatPeerForwardHeader, "1")
	if new(Service).forwardActiveTurnRequest(httptest.NewRecorder(), req, owner.URL) {
		t.Fatal("forwarded request looped")
	}
}

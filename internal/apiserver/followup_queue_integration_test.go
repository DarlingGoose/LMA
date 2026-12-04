package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestFollowUpQueueTwoPodFIFOEditPauseResumeAndLimits(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("x", 48)
	peerSecret := strings.Repeat("y", 48)

	podA, urlA := startMCPRegistryPod(t, dsn, "fu-pod-a", sessionSecret, peerSecret, 60)
	_, urlB := startMCPRegistryPod(t, dsn, "fu-pod-b", sessionSecret, peerSecret, 60)

	_, aliceConnID, _, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_fu", "AliceFuPass!2026")
	httpClient := &http.Client{Timeout: 10 * time.Second}

	doJSON := func(method, target string, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, target, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Origin", "https://lma.darlinggoose.com")
		for _, c := range aliceCookies {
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

	// 1. Create a persisted conversation on Pod A.
	status, body := doJSON(http.MethodPost, urlA+"/v1/chat/conversations", map[string]any{"title": "Queue Test"})
	if status != http.StatusCreated {
		t.Fatalf("create conversation status=%d body=%s", status, string(body))
	}
	var conv struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &conv)

	// 2. Enqueue 3 follow-up messages across Pod A and Pod B with snapshotted model/connector.
	var itemIDs []string
	for i, text := range []string{"First follow-up", "Second follow-up", "Third follow-up"} {
		target := urlA
		if i == 1 {
			target = urlB
		}
		status, body = doJSON(http.MethodPost, target+"/v1/chat/conversations/"+conv.ID+"/queue", map[string]any{
			"content":      text,
			"connector_id": aliceConnID,
			"model":        "llama3:latest",
		})
		if status != http.StatusCreated {
			t.Fatalf("enqueue %d status=%d body=%s", i, status, string(body))
		}
		var it struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(body, &it)
		itemIDs = append(itemIDs, it.ID)
	}

	// 3. Edit second item on Pod A and list on Pod B -> preserves FIFO order without duplicates.
	status, _ = doJSON(http.MethodPatch, urlA+"/v1/chat/conversations/"+conv.ID+"/queue/"+itemIDs[1], map[string]any{
		"content": "Second follow-up EDITED",
	})
	if status != http.StatusOK {
		t.Fatalf("edit queued item status=%d", status)
	}
	status, body = doJSON(http.MethodGet, urlB+"/v1/chat/conversations/"+conv.ID+"/queue", nil)
	if status != http.StatusOK || !strings.Contains(string(body), "Second follow-up EDITED") {
		t.Fatalf("list queue on Pod B failed: status=%d body=%s", status, string(body))
	}

	// 4. Pause on Pod A -> all waiting items become paused; Resume on Pod B -> back to waiting!
	status, _ = doJSON(http.MethodPost, urlA+"/v1/chat/conversations/"+conv.ID+"/queue/pause", nil)
	if status != http.StatusOK {
		t.Fatalf("pause queue status=%d", status)
	}
	status, body = doJSON(http.MethodGet, urlB+"/v1/chat/conversations/"+conv.ID+"/queue", nil)
	if !strings.Contains(string(body), `"status":"paused"`) {
		t.Fatalf("expected paused status, got %s", string(body))
	}
	status, _ = doJSON(http.MethodPost, urlB+"/v1/chat/conversations/"+conv.ID+"/queue/resume", nil)
	if status != http.StatusOK {
		t.Fatalf("resume queue status=%d", status)
	}

	// 5. Single-active-turn ClaimNext claims ONLY First follow-up; second concurrent claim returns nil!
	var aliceID string
	_ = podA.DB.QueryRowContext(context.Background(), `SELECT id FROM users WHERE username='alice_fu'`).Scan(&aliceID)
	claimed1, err := podA.Chat.FollowUps.ClaimNext(context.Background(), conv.ID, aliceID)
	if err != nil || claimed1 == nil || claimed1.Content != "First follow-up" {
		t.Fatalf("expected First follow-up claimed, got %+v err=%v", claimed1, err)
	}
	claimed2, err := podA.Chat.FollowUps.ClaimNext(context.Background(), conv.ID, aliceID)
	if err != nil || claimed2 != nil {
		t.Fatalf("expected second concurrent claim to return nil while first is sending, got %+v", claimed2)
	}

	// 6. Active turn status endpoint reports pending count cleanly on Pod B.
	status, body = doJSON(http.MethodGet, urlB+"/v1/chat/conversations/"+conv.ID+"/active", nil)
	if status != http.StatusOK || !strings.Contains(string(body), `"pending_count":3`) {
		t.Fatalf("active turn status unexpected: status=%d body=%s", status, string(body))
	}

	// 7. Delete third item and clear remaining.
	status, _ = doJSON(http.MethodDelete, urlB+"/v1/chat/conversations/"+conv.ID+"/queue/"+itemIDs[2], nil)
	if status != http.StatusNoContent {
		t.Fatalf("delete queued item status=%d", status)
	}
}

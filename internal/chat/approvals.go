package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

type toolApprovalWaiter struct {
	userID     string
	decisionCh chan string
}

const toolApprovalTimeout = 2 * time.Minute

func (s *Service) registerToolApproval(userID, callID string) *toolApprovalWaiter {
	w := &toolApprovalWaiter{
		userID:     userID,
		decisionCh: make(chan string, 1),
	}
	s.mu.Lock()
	if s.pendingApprovals == nil {
		s.pendingApprovals = make(map[string]*toolApprovalWaiter)
	}
	s.pendingApprovals[callID] = w
	s.mu.Unlock()
	return w
}

func (s *Service) unregisterToolApproval(callID string) {
	s.mu.Lock()
	delete(s.pendingApprovals, callID)
	s.mu.Unlock()
}

func (s *Service) waitForToolApproval(ctx context.Context, callID string, w *toolApprovalWaiter) (string, error) {
	defer s.unregisterToolApproval(callID)

	timer := time.NewTimer(toolApprovalTimeout)
	defer timer.Stop()

	select {
	case decision := <-w.decisionCh:
		return decision, nil
	case <-ctx.Done():
		return "deny", ctx.Err()
	case <-timer.C:
		return "deny", errors.New("tool approval timed out")
	}
}

// HandleRespondToolApproval serves POST /v1/chat/tool-approvals/{callId}.
func (s *Service) HandleRespondToolApproval(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	callID := pathVar(r, "callId")
	if callID == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "call_id is required")
		return
	}
	s.mu.Lock()
	waiter := s.pendingApprovals[callID]
	s.mu.Unlock()
	if waiter == nil {
		if s.forwardActiveTurnRequest(w, r,
			s.lookupActiveTurnPeer(r.Context(), "approval_call_id", callID)) {
			return
		}
		writeErr(w, http.StatusNotFound, "not_found", "no pending tool approval for this call")
		return
	}
	if waiter.userID != userID {
		writeErr(w, http.StatusForbidden, "forbidden", "forbidden")
		return
	}
	var req struct {
		Decision string `json:"decision"` // allow_once | allow_chat | deny
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	if decision != "allow_once" && decision != "allow_chat" && decision != "deny" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "decision must be allow_once, allow_chat, or deny")
		return
	}
	select {
	case waiter.decisionCh <- decision:
	default:
	}
	w.WriteHeader(http.StatusNoContent)
}

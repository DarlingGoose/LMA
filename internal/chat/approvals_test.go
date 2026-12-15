package chat

import (
	"context"
	"testing"
)

func TestApprovalDecisionArrivingBeforeWaitIsHandled(t *testing.T) {
	s := &Service{}
	const callID = "call-fast-approval"
	waiter := s.registerToolApproval("user-1", callID)
	// The browser can answer as soon as it receives tool_approval_required,
	// before the request handler enters waitForToolApproval.
	waiter.decisionCh <- "allow_once"
	decision, err := s.waitForToolApproval(context.Background(), callID, waiter)
	if err != nil || decision != "allow_once" {
		t.Fatalf("approval decision = %q, %v", decision, err)
	}
	s.mu.Lock()
	_, pending := s.pendingApprovals[callID]
	s.mu.Unlock()
	if pending {
		t.Fatal("completed approval remained pending")
	}
}

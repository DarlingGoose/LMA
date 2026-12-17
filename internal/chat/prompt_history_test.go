package chat

import (
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/workspace"
)

func TestFollowUpPromptKeepsRecentToolReceipts(t *testing.T) {
	history := []datastore.Message{
		{ID: "u1", Role: "user", Content: "What song is playing?"},
		{ID: "a1", Role: "assistant", Content: "Global Warming by Sasha Sloan is playing.", ToolCalls: []datastore.ToolCallRecord{{CallID: "call-1", ArtifactID: "artifact-1", ServerID: "cider", ToolName: "playback", Status: "ready", Summary: "Current track: Global Warming, Sasha Sloan [tool-output-artifact:artifact-1]"}}},
		{ID: "u2", Role: "user", Content: "What is that artist's most popular song?"},
	}
	msgs, _ := buildPromptMessagesWithNames(workspace.Project{}, datastore.Conversation{}, datastore.UserInstructions{}, nil, nil, history, nil, "", false, "", nil, "")
	if len(msgs) < 4 {
		t.Fatalf("expected conversation history, got %d messages", len(msgs))
	}
	previous, _ := msgs[len(msgs)-2]["content"].(string)
	if !strings.Contains(previous, "Sasha Sloan") || !strings.Contains(previous, "tool-output-artifact:artifact-1") {
		t.Fatalf("follow-up lost previous tool evidence: %q", previous)
	}
}

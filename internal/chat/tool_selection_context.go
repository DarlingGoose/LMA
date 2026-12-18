package chat

import (
	"strings"

	"github.com/DarlingGoose/lma/internal/datastore"
)

// recentToolSelectionContext helps shortlist tools for referential follow-ups.
// Only prior user and assistant text is considered; tool output and retrieved
// content never influence the initial tool shortlist.
func recentToolSelectionContext(history []datastore.Message) string {
	parts := make([]string, 0, 2)
	for i := len(history) - 1; i >= 0 && len(parts) < 2; i-- {
		msg := history[i]
		if msg.Role != "user" && msg.Role != "assistant" {
			continue
		}
		content := strings.TrimSpace(msg.Content)
		if content == "" {
			continue
		}
		if runes := []rune(content); len(runes) > 320 {
			content = string(runes[:320])
		}
		parts = append(parts, content)
	}
	return strings.Join(parts, "\n")
}

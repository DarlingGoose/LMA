package chat

import "testing"

func TestQueuedTurnWriterRequiresPersistedSuccessfulFinal(t *testing.T) {
	tests := []struct {
		name      string
		payload   string
		completed bool
	}{
		{"success", `{"interrupted":false,"persisted":true}`, true},
		{"interrupted", `{"interrupted":true,"persisted":true}`, false},
		{"not persisted", `{"interrupted":false,"persisted":false}`, false},
		{"invalid", `{`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := &queuedTurnWriter{}
			_, _ = w.Write([]byte("event: text_delta\ndata: {\"delta\":\"hello\"}\n\n"))
			_, _ = w.Write([]byte("event: final\ndata: " + tt.payload + "\n\n"))
			if w.completed != tt.completed {
				t.Fatalf("completed = %t, want %t", w.completed, tt.completed)
			}
		})
	}
}

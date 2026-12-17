package apiserver

import (
	"encoding/hex"
	"testing"
)

func TestPlaybackSessionIdentifiers(t *testing.T) {
	seen := make(map[string]bool)

	for i := 0; i < 1000; i++ {
		id, err := newPlaybackSessionID()
		if err != nil {
			t.Fatal(err)
		}

		raw, err := hex.DecodeString(id)
		if err != nil || len(raw) != 16 {
			t.Fatal("invalid playback session identifier")
		}

		if seen[id] {
			t.Fatal("duplicate playback session identifier")
		}

		seen[id] = true
	}
}

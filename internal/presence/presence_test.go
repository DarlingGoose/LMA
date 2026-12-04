package presence

import (
	"testing"
	"time"
)

func TestPresenceTTLConstant(t *testing.T) {
	if PresenceTTL < 10*time.Second || PresenceTTL > 2*time.Minute {
		t.Fatalf("unexpected PresenceTTL: %v", PresenceTTL)
	}
}

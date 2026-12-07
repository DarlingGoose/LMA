package deviceauth

import (
	"encoding/json"
	"testing"
	"time"
)

func TestParseDeviceExpiry(t *testing.T) {
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	policy, expiry, err := parseDeviceExpiry(json.RawMessage(`0`), now)
	if err != nil || policy != "never" || expiry.Year() != 9999 {
		t.Fatalf("no expiry: %q %v %v", policy, expiry, err)
	}
	policy, expiry, err = parseDeviceExpiry(json.RawMessage(`"2027-01-01T09:00:00+09:00"`), now)
	if err != nil || policy != "custom" || expiry.Format(time.RFC3339) != "2027-01-01T00:00:00Z" {
		t.Fatalf("custom expiry: %q %v %v", policy, expiry, err)
	}
	for _, raw := range []string{`null`, `"0"`, `1`, `"2026-12-06T00:00:00Z"`, `"2037-01-01T00:00:00Z"`, `"bad"`} {
		if _, _, err := parseDeviceExpiry(json.RawMessage(raw), now); err == nil {
			t.Fatalf("accepted invalid expiry %s", raw)
		}
	}
}

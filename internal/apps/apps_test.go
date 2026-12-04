package apps

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
)

func TestPKCEAndRedirectURIValidation(t *testing.T) {
	verifier := strings.Repeat("a", 48)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	if !VerifyPKCE(verifier, challenge, "S256") {
		t.Fatal("valid S256 PKCE failed")
	}
	if VerifyPKCE(verifier, challenge, "plain") {
		t.Fatal("plain PKCE must be rejected")
	}
	if VerifyPKCE(strings.Repeat("b", 48), challenge, "S256") {
		t.Fatal("mismatched PKCE verifier must be rejected")
	}

	// Redirect URI rules: HTTPS or loopback HTTP only.
	for _, okURI := range []string{"https://jpn.darlinggoose.com/oauth/callback", "http://127.0.0.1:3000/cb", "http://localhost:8080/cb"} {
		if err := ValidateRedirectURI(okURI); err != nil {
			t.Fatalf("expected valid redirect URI %q, got %v", okURI, err)
		}
	}
	for _, badURI := range []string{"http://evil.example.com/cb", "javascript:alert(1)", "https://app.example.com/cb#frag"} {
		if err := ValidateRedirectURI(badURI); err == nil {
			t.Fatalf("expected invalid redirect URI %q to be rejected", badURI)
		}
	}
}

func TestEvaluateAppGrantIntersection(t *testing.T) {
	now := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)
	g := AppGrant{
		ID:                  "g1",
		AppID:               "app1",
		UserID:              "u1",
		ConnectorID:         "c1",
		Scopes:              []string{string(authz.ConnectorRead), string(authz.ModelUse)},
		ModelAllowlist:      []string{"llama3:latest"},
		AllowInstructions:   false,
		Timezone:            "UTC",
		DailyWindowStart:    "10:00",
		DailyWindowEnd:      "18:00",
		DailyRuntimeMinutes: 5,
		MaxConcurrency:      1,
		Status:              "active",
		CreatedAt:           now.Add(-time.Hour),
	}

	if dec := EvaluateAppGrant(now, g, DailyUsage{}, authz.ModelUse, "llama3:latest", ""); !dec.Allowed {
		t.Fatalf("expected allowed, got %+v", dec)
	}
	if dec := EvaluateAppGrant(now, g, DailyUsage{}, authz.ModelUse, "qwen2.5:7b", ""); dec.Allowed {
		t.Fatal("unlisted model must be denied")
	}
	if dec := EvaluateAppGrant(now, g, DailyUsage{}, authz.FilesRead, "", ""); dec.Allowed {
		t.Fatal("ungranted files.read scope must be denied")
	}
	if dec := EvaluateAppGrant(now, g, DailyUsage{ActiveSeconds: 300}, authz.ModelUse, "llama3:latest", ""); dec.Allowed {
		t.Fatal("exhausted daily runtime must be denied")
	}
	if dec := EvaluateAppGrant(time.Date(2026, 12, 4, 20, 0, 0, 0, time.UTC), g, DailyUsage{}, authz.ModelUse, "llama3:latest", ""); dec.Allowed {
		t.Fatal("outside daily window must be denied")
	}
}

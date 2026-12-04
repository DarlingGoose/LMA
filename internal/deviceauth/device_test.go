package deviceauth

import (
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
)

func TestAuthorizationValidation(t *testing.T) {
	hash := sha256.Sum256([]byte(strings.Repeat("v", 43)))
	q := url.Values{"client_id": {"lma-cli"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}, "state": {strings.Repeat("s", 32)}, "redirect_uri": {"http://127.0.0.1:12345/callback"}}
	if err := validateRequest(q); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"http://evil.example:12345/callback", "https://127.0.0.1:12345/callback", "http://127.0.0.1:12345/other", "http://127.0.0.1/callback"} {
		q.Set("redirect_uri", raw)
		if err := validateRequest(q); err == nil {
			t.Errorf("accepted redirect %s", raw)
		}
	}
	q.Set("redirect_uri", "http://127.0.0.1:12345/callback")
	q.Set("code_challenge", "plain-verifier")
	if err := validateRequest(q); err == nil {
		t.Fatal("accepted a non-PKCE challenge")
	}
}

package peerauth

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPeerAuthSignVerifyAndRejectReplay(t *testing.T) {
	secret := []byte(strings.Repeat("p", 32))
	fixedNow := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	signer := Signer{PodID: "pod-a", Secret: secret, Now: func() time.Time { return fixedNow }}
	nonces := NewMemoryNonceStore()
	nonces.nowFn = func() time.Time { return fixedNow }
	verifier := Verifier{
		Secret:         secret,
		Nonces:         nonces,
		RequirePrivate: true,
		Now:            func() time.Time { return fixedNow },
	}

	body := []byte(`{"connector_id":"c1"}`)
	req := httptest.NewRequest(http.MethodPost, "/internal/peer/forward?gen=2", bytes.NewReader(body))
	req.RemoteAddr = "10.0.1.5:43210"
	if err := signer.Sign(req, body); err != nil {
		t.Fatalf("Sign: %v", err)
	}

	pod, err := verifier.VerifyRequest(req)
	if err != nil || pod != "pod-a" {
		t.Fatalf("VerifyRequest = %q, %v", pod, err)
	}

	// Replaying the same signed request must fail.
	req2 := req.Clone(req.Context())
	req2.Body = httptest.NewRequest(http.MethodPost, "/internal/peer/forward?gen=2", bytes.NewReader(body)).Body
	if _, err := verifier.VerifyRequest(req2); !errors.Is(err, ErrReplay) {
		t.Fatalf("replay got %v, want ErrReplay", err)
	}
}

func TestPeerAuthRejectsPublicIPTamperAndClockSkew(t *testing.T) {
	secret := []byte(strings.Repeat("p", 32))
	fixedNow := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	signer := Signer{PodID: "pod-a", Secret: secret, Now: func() time.Time { return fixedNow }}
	nonces := NewMemoryNonceStore()
	nonces.nowFn = func() time.Time { return fixedNow }
	verifier := Verifier{
		Secret:         secret,
		Nonces:         nonces,
		RequirePrivate: true,
		Now:            func() time.Time { return fixedNow },
	}

	body := []byte(`{"ok":true}`)
	req := httptest.NewRequest(http.MethodPost, "/internal/peer/forward", bytes.NewReader(body))
	req.RemoteAddr = "203.0.113.10:443"
	_ = signer.Sign(req, body)
	if _, err := verifier.VerifyRequest(req); !errors.Is(err, ErrUntrustedNetwork) {
		t.Fatalf("public IP got %v, want ErrUntrustedNetwork", err)
	}

	// Tampered body fails signature check.
	req = httptest.NewRequest(http.MethodPost, "/internal/peer/forward", bytes.NewReader([]byte(`{"ok":false}`)))
	req.RemoteAddr = "127.0.0.1:44321"
	_ = signer.Sign(req, body)
	if _, err := verifier.VerifyRequest(req); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered body got %v, want ErrInvalidSignature", err)
	}

	// Expired timestamp fails clock skew check.
	stale := Verifier{
		Secret:         secret,
		Nonces:         NewMemoryNonceStore(),
		RequirePrivate: true,
		Now:            func() time.Time { return fixedNow.Add(2 * time.Minute) },
	}
	req = httptest.NewRequest(http.MethodPost, "/internal/peer/forward", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:44321"
	_ = signer.Sign(req, body)
	if _, err := stale.VerifyRequest(req); !errors.Is(err, ErrClockSkew) {
		t.Fatalf("stale request got %v, want ErrClockSkew", err)
	}
}

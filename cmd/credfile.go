package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// ProjectedCredential is the JSON schema for a read-only projected credential file
// mounted into a headless connector pod (e.g. from a Kubernetes Secret without subPath).
type ProjectedCredential struct {
	ConnectorID  string    `json:"connector_id"`
	ServerOrigin string    `json:"server_origin"`
	AccessToken  string    `json:"access_token"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
}

func canonicalOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid origin %q", raw)
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), nil
}

// LoadCredentialFile reads and validates a projected or operator-managed credential file.
// It fails closed on non-regular files, overly permissive modes (world-readable or
// group-writable), origin mismatch, missing token, or expired credentials.
func LoadCredentialFile(path, expectedOrigin string) (ProjectedCredential, error) {
	if strings.TrimSpace(path) == "" {
		return ProjectedCredential{}, errors.New("credential file path is required")
	}
	// Follow Kubernetes projected Secret symlinks to the target regular file, then validate it.
	info, err := os.Stat(path)
	if err != nil {
		return ProjectedCredential{}, fmt.Errorf("stat credential file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return ProjectedCredential{}, errors.New("credential file must be a regular file")
	}
	perm := info.Mode().Perm()
	// Allow 0400, 0600, 0440 (owner or authorized fsGroup read-only). Reject any world bits or group write.
	if perm&0o027 != 0 {
		return ProjectedCredential{}, fmt.Errorf("credential file %s has overly permissive mode %04o (must not be group-writable or world-accessible)", path, perm)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return ProjectedCredential{}, fmt.Errorf("read credential file: %w", err)
	}
	var cred ProjectedCredential
	if err := json.Unmarshal(raw, &cred); err != nil {
		return ProjectedCredential{}, fmt.Errorf("parse credential file: %w", err)
	}
	if strings.TrimSpace(cred.ConnectorID) == "" || strings.TrimSpace(cred.AccessToken) == "" {
		return ProjectedCredential{}, errors.New("credential file missing connector_id or access_token")
	}
	if !cred.ExpiresAt.IsZero() && !time.Now().UTC().Before(cred.ExpiresAt) {
		return ProjectedCredential{}, errors.New("credential in file has expired; rotate or re-enroll")
	}
	wantOrigin, err := canonicalOrigin(expectedOrigin)
	if err != nil {
		return ProjectedCredential{}, err
	}
	gotOrigin, err := canonicalOrigin(cred.ServerOrigin)
	if err != nil || gotOrigin != wantOrigin {
		return ProjectedCredential{}, fmt.Errorf("credential origin mismatch: file bound to %q, refusing to send to %q", cred.ServerOrigin, expectedOrigin)
	}
	return cred, nil
}

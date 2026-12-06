package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestValidateTargetVersion(t *testing.T) {
	valid := map[string]string{
		"":            "latest",
		"latest":      "latest",
		"dev":         "latest",
		"1.2.3":       "v1.2.3",
		"v1.2.3":      "v1.2.3",
		"v2.0.0-rc.1": "v2.0.0-rc.1",
	}
	for in, want := range valid {
		got, err := ValidateTargetVersion(in)
		if err != nil {
			t.Fatalf("ValidateTargetVersion(%q) unexpected error: %v", in, err)
		}
		if got != want {
			t.Fatalf("ValidateTargetVersion(%q) = %q, want %q", in, got, want)
		}
	}

	invalid := []string{
		"v1.2.3; rm -rf /",
		"../evil",
		"github.com/evil/repo@v1.0.0",
		"v1.2",
		"$(whoami)",
	}
	for _, in := range invalid {
		if _, err := ValidateTargetVersion(in); err == nil {
			t.Fatalf("ValidateTargetVersion(%q) expected error, got nil", in)
		}
	}
}

func TestUpdateFromGitHubReleaseVerifiesSHA256AndReplacesBinary(t *testing.T) {
	dir := t.TempDir()
	targetExe := filepath.Join(dir, "lma")
	if err := os.WriteFile(targetExe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	newPayload := []byte("#!/bin/sh\necho new-binary-v1.9.0\n")
	sumBytes := sha256.Sum256(newPayload)
	sumHex := hex.EncodeToString(sumBytes[:])
	asset := AssetName(runtime.GOOS, runtime.GOARCH)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.9.0/SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", sumHex, asset)
		case "/v1.9.0/" + asset:
			_, _ = w.Write(newPayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := Update(context.Background(), Options{
		TargetVersion:   "v1.9.0",
		CurrentVersion:  "v1.8.0",
		ExecutablePath:  targetExe,
		ReleasesBaseURL: srv.URL,
		HTTPClient:      srv.Client(),
	})
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if res.Method != "github_release" || res.TargetVersion != "v1.9.0" {
		t.Fatalf("unexpected result: %+v", res)
	}
	gotBytes, err := os.ReadFile(targetExe)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotBytes) != string(newPayload) {
		t.Fatalf("binary not replaced: got %q", string(gotBytes))
	}
}

func TestUpdateRejectsMismatchedSHA256(t *testing.T) {
	dir := t.TempDir()
	targetExe := filepath.Join(dir, "lma")
	if err := os.WriteFile(targetExe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	asset := AssetName(runtime.GOOS, runtime.GOARCH)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.9.0/SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", "0000000000000000000000000000000000000000000000000000000000000000", asset)
		case "/v1.9.0/" + asset:
			_, _ = w.Write([]byte("tampered-binary"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	err := updateFromRelease(context.Background(), srv.Client(), srv.URL, "v1.9.0", targetExe)
	if err == nil {
		t.Fatal("expected SHA-256 mismatch error")
	}
	gotBytes, _ := os.ReadFile(targetExe)
	if string(gotBytes) != "old-binary" {
		t.Fatalf("original binary was modified on checksum failure: %q", string(gotBytes))
	}
}

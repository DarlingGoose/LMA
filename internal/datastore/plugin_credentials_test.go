package datastore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPluginCredentialsEncryptedScopedAndRevoked(t *testing.T) {
	ctx := context.Background()
	key, err := GenerateKeyFile(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	store, err := OpenLocalStore(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	base := PluginCredential{UserID: "alice", Key: "music", Kind: "api_key", Secret: "super-secret-value-1234", AccountLabel: "Personal"}
	saved, err := store.UpsertPluginCredential(ctx, base, 0)
	if err != nil || saved.Version != 1 {
		t.Fatalf("create: %+v %v", saved, err)
	}
	if _, err := store.UpsertPluginCredential(ctx, base, 0); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected create conflict: %v", err)
	}
	if _, err := store.GetPluginCredential(ctx, "bob", "music", "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user read: %v", err)
	}
	project := base
	project.ProjectID, project.Secret = "project-a", "project-secret-5678"
	if _, err := store.UpsertPluginCredential(ctx, project, 0); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetPluginCredential(ctx, "alice", "music", "project-a", "")
	if err != nil || got.Secret != project.Secret {
		t.Fatalf("scoped read: %+v %v", got, err)
	}
	if _, err := store.GetPluginCredential(ctx, "alice", "music", "project-b", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("scope bleed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, dbFileName))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(base.Secret)) || bytes.Contains(raw, []byte(project.Secret)) {
		t.Fatal("plaintext secret in local store")
	}
	summary, err := json.Marshal(saved.Summary())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(summary, []byte(base.Secret)) {
		t.Fatal("secret in summary")
	}
	base.Secret = "rotated-secret-9012"
	if _, err := store.UpsertPluginCredential(ctx, base, 99); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale rotation: %v", err)
	}
	if _, err := store.UpsertPluginCredential(ctx, base, saved.Version); err != nil {
		t.Fatal(err)
	}
	if err := store.DeletePluginCredential(ctx, "alice", "music", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetPluginCredential(ctx, "alice", "music", "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revocation failed: %v", err)
	}
}

func TestPluginCredentialRequiresEncryptedLocalStorage(t *testing.T) {
	store, err := OpenLocalStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, err = store.UpsertPluginCredential(context.Background(), PluginCredential{UserID: "alice", Key: "key", Kind: "bearer", Secret: "secret-value"}, 0)
	if err == nil {
		t.Fatal("plaintext local store accepted a secret")
	}
}

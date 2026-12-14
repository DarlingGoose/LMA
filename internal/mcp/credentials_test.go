package mcp

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/pluginoauth"
	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestStaticCredentialSelectionOriginAndTrust(t *testing.T) {
	ctx := context.Background()
	key, err := datastore.GenerateKeyFile(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := datastore.OpenLocalStore(t.TempDir(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	base := datastore.PluginCredential{UserID: "alice", Key: "work", Kind: "api_key", Secret: "global", AllowedOrigin: "https://example.test"}
	if _, err := store.UpsertPluginCredential(ctx, base, 0); err != nil {
		t.Fatal(err)
	}
	project := base
	project.ProjectID, project.Secret = "project-a", "project"
	if _, err := store.UpsertPluginCredential(ctx, project, 0); err != nil {
		t.Fatal(err)
	}
	connector := base
	connector.ConnectorID, connector.Secret = "connector-a", "connector"
	if _, err := store.UpsertPluginCredential(ctx, connector, 0); err != nil {
		t.Fatal(err)
	}
	both := base
	both.ProjectID, both.ConnectorID, both.Secret = "project-a", "connector-a", "specific"
	if _, err := store.UpsertPluginCredential(ctx, both, 0); err != nil {
		t.Fatal(err)
	}
	other := base
	other.Key, other.AccountLabel, other.Secret = "personal", "Personal", "personal-secret"
	if _, err := store.UpsertPluginCredential(ctx, other, 0); err != nil {
		t.Fatal(err)
	}
	svc := Service{OAuthResolver: pluginoauth.NewResolver(func(_ context.Context, _ string) (datastore.Backend, datastore.StorageMode, error) {
		return store, datastore.ModeLocal, nil
	}, nil)}
	meta := &tunnel.MCPAuthMetadata{Type: "api_key", CredentialScope: "caller", CredentialKey: "work", ResourceURL: "https://example.test/v1"}
	got, err := svc.resolveStaticCallAuth(ctx, meta, "alice", "alice", "connector-a", "project-a")
	if err != nil || got.AccessToken != "specific" {
		t.Fatalf("specific selection: %+v %v", got, err)
	}
	meta.CredentialKey = "personal"
	got, err = svc.resolveStaticCallAuth(ctx, meta, "alice", "alice", "connector-a", "project-a")
	if err != nil || got.AccessToken != "personal-secret" {
		t.Fatalf("named account selection: %+v %v", got, err)
	}
	meta.CredentialKey = "work"
	got, err = svc.resolveStaticCallAuth(ctx, meta, "alice", "alice", "connector-b", "project-a")
	if err != nil || got.AccessToken != "project" {
		t.Fatalf("project selection: %+v %v", got, err)
	}
	got, err = svc.resolveStaticCallAuth(ctx, meta, "alice", "alice", "connector-a", "project-b")
	if err != nil || got.AccessToken != "connector" {
		t.Fatalf("connector selection: %+v %v", got, err)
	}
	meta.ResourceURL = "https://other.test/v1"
	if _, err := svc.resolveStaticCallAuth(ctx, meta, "alice", "alice", "connector-a", "project-a"); !errors.Is(err, pluginoauth.ErrAuthRequired) {
		t.Fatalf("origin mismatch: %v", err)
	}
	meta.ResourceURL = "https://example.test/v1"
	if _, err := svc.resolveStaticCallAuth(ctx, meta, "bob", "bob", "connector-a", "project-a"); !errors.Is(err, pluginoauth.ErrAuthRequired) {
		t.Fatalf("cross-user read: %v", err)
	}
	caller := base
	caller.UserID, caller.TrustedConnectors = "bob", nil
	if _, err := store.UpsertPluginCredential(ctx, caller, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.resolveStaticCallAuth(ctx, meta, "bob", "alice", "connector-a", ""); !errors.Is(err, pluginoauth.ErrTrustRequired) {
		t.Fatalf("missing shared consent: %v", err)
	}
	caller.TrustedConnectors = []string{"connector-a"}
	if _, err := store.UpsertPluginCredential(ctx, caller, 1); err != nil {
		t.Fatal(err)
	}
	got, err = svc.resolveStaticCallAuth(ctx, meta, "bob", "alice", "connector-a", "")
	if err != nil || got.AccessToken != "global" {
		t.Fatalf("trusted shared connector: %+v %v", got, err)
	}
	if err := store.DeletePluginCredential(ctx, "bob", "work", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.resolveStaticCallAuth(ctx, meta, "bob", "alice", "connector-a", ""); !errors.Is(err, pluginoauth.ErrAuthRequired) {
		t.Fatalf("revoked credential: %v", err)
	}
}

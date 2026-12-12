package broker_test

import (
	"context"
	"testing"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/broker"
)

func TestUpdateSecretScopeAndToken(t *testing.T) {
	keys, _ := broker.NewKeyRing("k1", []byte("0123456789abcdef0123456789abcdef"))
	vault, _ := broker.NewSecretVault(keys, nil)
	meta, err := vault.Create(broker.CreateSecretRequest{
		OwnerPrincipalID: "owner", ProjectID: "project", StorageMode: workflow.StorageModeHosted,
		Provider: "github", AllowedOrigins: []string{"https://github.com"},
		AllowedTargets: []string{"repo-old"}, AllowedOperations: []string{"git.repo.inspect"},
		SecretBytes: []byte("original-token"),
	})
	if err != nil {
		t.Fatal(err)
	}
	brk, _ := broker.NewCredentialBroker(vault, nil)
	_ = brk.RegisterAdapter(mockProviderAdapter{name: "github"})
	update := broker.UpdateSecretRequest{
		ProjectID: "project", OwnerPrincipalID: "owner", SecretID: meta.ID, ExpectedVersion: 1,
		AllowedOrigins: []string{"https://github.com"}, AllowedTargets: []string{"repo-new"},
		AllowedOperations: []string{"git.pr.snapshot"},
	}
	updated, err := vault.Update(update)
	if err != nil || updated.Version != 2 || updated.PolicyVersion != 2 {
		t.Fatalf("update failed: %#v, %v", updated, err)
	}
	scope := workflow.Scope{ProjectID: "project", PrincipalID: "owner", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted}
	call := broker.BrokerUseRequest{Scope: scope, SecretRef: broker.SecretRef{ID: meta.ID, Version: 2},
		Provider: "github", Origin: "https://github.com", TargetID: "repo-new", Operation: "git.pr.snapshot"}
	if _, err := brk.Execute(context.Background(), call); err != nil {
		t.Fatalf("updated scope rejected: %v", err)
	}
	call.TargetID = "repo-old"
	if _, err := brk.Execute(context.Background(), call); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("old target should be denied: %v", err)
	}
	call.TargetID = "repo-new"
	call.SecretRef.Version = 1
	if _, err := brk.Execute(context.Background(), call); workflow.CodeOf(err) != workflow.ErrCodeConflict {
		t.Fatalf("stale version should be denied: %v", err)
	}
	if _, err := vault.Update(update); workflow.CodeOf(err) != workflow.ErrCodeConflict {
		t.Fatalf("stale update should be denied: %v", err)
	}
	update.ExpectedVersion = 2
	update.NewSecretBytes = []byte("replacement-token")
	updated, err = vault.Update(update)
	if err != nil || updated.Version != 3 {
		t.Fatalf("token replacement failed: %#v, %v", updated, err)
	}
	call.SecretRef.Version = 3
	if _, err := brk.Execute(context.Background(), call); err != nil {
		t.Fatalf("replacement token could not be used: %v", err)
	}
}

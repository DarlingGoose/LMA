package broker_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/broker"
)

type mockProviderAdapter struct {
	name      string
	leakToken bool
	returnErr bool
}

func (m mockProviderAdapter) ProviderName() string { return m.name }

func (m mockProviderAdapter) Execute(_ context.Context, req broker.BrokerUseRequest, secret []byte) (json.RawMessage, error) {
	if m.returnErr {
		return nil, errors.New("provider failed with token=" + string(secret))
	}
	if m.leakToken {
		return json.RawMessage(`{"leaked":"` + string(secret) + `"}`), nil
	}
	return json.RawMessage(`{"status":"ok","target":"` + req.TargetID + `","token_len":` + string(rune('0'+len(secret)%10)) + `}`), nil
}

func TestSecretVaultEncryptionRotationTamperLocalOfflineAndBrokerIsolation(t *testing.T) {
	key1 := []byte("0123456789abcdef0123456789abcdef")
	key2 := []byte("fedcba9876543210fedcba9876543210")
	kr, err := broker.NewKeyRing("k1", key1)
	if err != nil {
		t.Fatal(err)
	}
	vault, err := broker.NewSecretVault(kr, nil)
	if err != nil {
		t.Fatal(err)
	}
	brk, err := broker.NewCredentialBroker(vault, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Register two distinct providers (github + second mock provider) with zero core runtime changes.
	_ = brk.RegisterAdapter(mockProviderAdapter{name: "github"})
	_ = brk.RegisterAdapter(mockProviderAdapter{name: "custom_ci"})

	canary := "LMA_CANARY_TOKEN_9f8e7d6c5b4a"
	meta, err := vault.Create(broker.CreateSecretRequest{
		OwnerPrincipalID:   "user-1",
		ProjectID:          "proj-1",
		StorageMode:        workflow.StorageModeLocal,
		StorageConnectorID: "conn-local-1",
		Provider:           "custom_ci",
		AllowedOrigins:     []string{"https://ci.example.com"},
		AllowedTargets:     []string{"repo-immutable-42"},
		AllowedOperations:  []string{"ci.trigger"},
		SecretBytes:        []byte(canary),
	})
	if err != nil {
		t.Fatalf("Create secret failed: %v", err)
	}

	// Metadata & listing must never expose canary bytes.
	metaJSON, _ := json.Marshal(vault.ListMetadata("proj-1", "user-1"))
	if strings.Contains(string(metaJSON), canary) {
		t.Fatalf("canary leaked in metadata listing!")
	}

	scope := workflow.Scope{
		ProjectID:          "proj-1",
		PrincipalID:        "user-1",
		PrincipalKind:      workflow.PrincipalBrowser,
		StorageMode:        workflow.StorageModeLocal,
		StorageConnectorID: "conn-local-1",
	}

	// 1. Permitted typed call succeeds.
	res, err := brk.Execute(context.Background(), broker.BrokerUseRequest{
		RunID:     "run-1",
		Scope:     scope,
		SecretRef: broker.SecretRef{ID: meta.ID, Version: 1},
		Provider:  "custom_ci",
		Origin:    "https://ci.example.com",
		TargetID:  "repo-immutable-42",
		Operation: "ci.trigger",
	})
	if err != nil {
		t.Fatalf("permitted broker call failed: %v", err)
	}
	if strings.Contains(string(res.Receipt), canary) {
		t.Fatalf("canary leaked in broker receipt!")
	}

	// 2. Other actor, other project, other operation, other target, userinfo/SSRF origins all denied.
	otherActor := scope
	otherActor.PrincipalID = "user-2"
	if _, err := brk.Execute(context.Background(), broker.BrokerUseRequest{
		Scope: otherActor, SecretRef: broker.SecretRef{ID: meta.ID}, Provider: "custom_ci",
		Origin: "https://ci.example.com", TargetID: "repo-immutable-42", Operation: "ci.trigger",
	}); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden for other actor, got %v", err)
	}

	otherProj := scope
	otherProj.ProjectID = "proj-2"
	if _, err := brk.Execute(context.Background(), broker.BrokerUseRequest{
		Scope: otherProj, SecretRef: broker.SecretRef{ID: meta.ID}, Provider: "custom_ci",
		Origin: "https://ci.example.com", TargetID: "repo-immutable-42", Operation: "ci.trigger",
	}); workflow.CodeOf(err) != workflow.ErrCodeCrossProjectRef {
		t.Fatalf("expected cross_project_ref, got %v", err)
	}

	for _, badOrigin := range []string{
		"http://ci.example.com",
		"https://user:pass@ci.example.com",
		"https://169.254.169.254",
		"https://localhost",
		"https://evil.example.com",
	} {
		if _, err := brk.Execute(context.Background(), broker.BrokerUseRequest{
			Scope: scope, SecretRef: broker.SecretRef{ID: meta.ID}, Provider: "custom_ci",
			Origin: badOrigin, TargetID: "repo-immutable-42", Operation: "ci.trigger",
		}); err == nil {
			t.Fatalf("expected denial for origin %q", badOrigin)
		}
	}

	// 3. Local connector offline blocks with ErrCodeLocalOffline (no hosted fallback).
	vault.SetConnectorOnline("conn-local-1", false)
	if _, err := brk.Execute(context.Background(), broker.BrokerUseRequest{
		Scope: scope, SecretRef: broker.SecretRef{ID: meta.ID}, Provider: "custom_ci",
		Origin: "https://ci.example.com", TargetID: "repo-immutable-42", Operation: "ci.trigger",
	}); workflow.CodeOf(err) != workflow.ErrCodeStorageOffline {
		t.Fatalf("expected local_offline, got %v", err)
	}
	vault.SetConnectorOnline("conn-local-1", true)

	// 4. Key rotation + secret rotation increments version and works cleanly.
	_ = kr.AddKey("k2", key2, true)
	rotated, err := vault.Rotate("proj-1", "user-1", meta.ID, []byte("NEW_CANARY_TOKEN_1111"))
	if err != nil || rotated.Version != 2 || rotated.KeyVersion != "k2" {
		t.Fatalf("rotate failed: %v %+v", err, rotated)
	}
	// Stale version reference rejected.
	if _, err := brk.Execute(context.Background(), broker.BrokerUseRequest{
		Scope: scope, SecretRef: broker.SecretRef{ID: meta.ID, Version: 1}, Provider: "custom_ci",
		Origin: "https://ci.example.com", TargetID: "repo-immutable-42", Operation: "ci.trigger",
	}); workflow.CodeOf(err) != workflow.ErrCodeConflict {
		t.Fatalf("expected conflict for stale secret version, got %v", err)
	}

	// 5. Leaky adapter receipt or error is blocked/scrubbed (zero canary in output or audit).
	_ = brk.RegisterAdapter(mockProviderAdapter{name: "custom_ci", leakToken: true})
	if _, err := brk.Execute(context.Background(), broker.BrokerUseRequest{
		Scope: scope, SecretRef: broker.SecretRef{ID: meta.ID, Version: 2}, Provider: "custom_ci",
		Origin: "https://ci.example.com", TargetID: "repo-immutable-42", Operation: "ci.trigger",
	}); workflow.CodeOf(err) != workflow.ErrCodeValidationFailed {
		t.Fatalf("expected broker to block leaky receipt, got %v", err)
	}

	_ = brk.RegisterAdapter(mockProviderAdapter{name: "custom_ci", returnErr: true})
	_, err = brk.Execute(context.Background(), broker.BrokerUseRequest{
		Scope: scope, SecretRef: broker.SecretRef{ID: meta.ID, Version: 2}, Provider: "custom_ci",
		Origin: "https://ci.example.com", TargetID: "repo-immutable-42", Operation: "ci.trigger",
	})
	if err == nil || strings.Contains(err.Error(), "NEW_CANARY_TOKEN_1111") {
		t.Fatalf("canary leaked in error message: %v", err)
	}
	auditJSON, _ := json.Marshal(brk.AuditLog())
	if strings.Contains(string(auditJSON), canary) || strings.Contains(string(auditJSON), "NEW_CANARY_TOKEN_1111") {
		t.Fatalf("canary leaked in broker audit log!")
	}

	// 6. Tampered ciphertext fails closed.
	vault.CorruptCiphertextForTest(meta.ID)
	if _, err := brk.Execute(context.Background(), broker.BrokerUseRequest{
		Scope: scope, SecretRef: broker.SecretRef{ID: meta.ID, Version: 2}, Provider: "custom_ci",
		Origin: "https://ci.example.com", TargetID: "repo-immutable-42", Operation: "ci.trigger",
	}); workflow.CodeOf(err) != workflow.ErrCodeValidationFailed {
		t.Fatalf("expected validation_failed on tampered ciphertext, got %v", err)
	}

	// 7. Revocation invalidates credential permanently.
	if _, err := vault.Revoke("proj-1", "user-1", meta.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := brk.Execute(context.Background(), broker.BrokerUseRequest{
		Scope: scope, SecretRef: broker.SecretRef{ID: meta.ID, Version: 2}, Provider: "custom_ci",
		Origin: "https://ci.example.com", TargetID: "repo-immutable-42", Operation: "ci.trigger",
	}); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden after revocation, got %v", err)
	}
}

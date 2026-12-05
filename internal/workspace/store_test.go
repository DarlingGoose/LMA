package workspace

import (
	"strings"
	"testing"
)

func TestResolveEffectiveInstructionsPrecedence(t *testing.T) {
	personal := Project{
		ID:                   "p-personal",
		WorkspaceKind:        KindPersonal,
		Instructions:         "Use Go 1.24 idioms.",
		InstructionsRevision: 2,
	}
	effPersonal := ResolveEffectiveInstructions(personal, "Be concise and direct.", false)
	if effPersonal.SharedProject {
		t.Fatal("expected SharedProject=false for personal project")
	}
	if !effPersonal.PrivateInstructionsIncluded {
		t.Fatal("expected personal project to include user global instructions by default")
	}
	if len(effPersonal.Layers) != 3 {
		t.Fatalf("expected 3 layers, got %d", len(effPersonal.Layers))
	}
	if effPersonal.Layers[0].Source != "system_policy" || effPersonal.Layers[1].Source != "project_instructions" || effPersonal.Layers[2].Source != "user_global_instructions" {
		t.Fatalf("unexpected layer order: %+v", effPersonal.Layers)
	}
	if !effPersonal.Layers[2].Applied || effPersonal.Layers[2].Content != "Be concise and direct." {
		t.Fatalf("expected user global instructions applied in personal project: %+v", effPersonal.Layers[2])
	}

	shared := Project{
		ID:                   "p-shared",
		WorkspaceKind:        KindShared,
		Instructions:         "Shared family meal planning rules.",
		InstructionsRevision: 3,
	}
	effSharedDefault := ResolveEffectiveInstructions(shared, "My secret private tone.", false)
	if !effSharedDefault.SharedProject {
		t.Fatal("expected SharedProject=true")
	}
	if effSharedDefault.PrivateInstructionsIncluded {
		t.Fatal("shared project must NOT include private user global instructions by default")
	}
	if effSharedDefault.Layers[2].Applied || effSharedDefault.Layers[2].Content != "" {
		t.Fatalf("private instructions leaked into shared project default: %+v", effSharedDefault.Layers[2])
	}

	effSharedOptIn := ResolveEffectiveInstructions(shared, "My secret private tone.", true)
	if !effSharedOptIn.PrivateInstructionsIncluded || !effSharedOptIn.Layers[2].Applied {
		t.Fatal("expected explicit opt-in to apply user global instructions for caller preview")
	}
	if !strings.Contains(effSharedOptIn.Notice, "not saved for other members") {
		t.Fatalf("expected non-persistence notice for shared opt-in, got %q", effSharedOptIn.Notice)
	}
}

func TestStoragePolicyCompletenessAndInstructionsValidation(t *testing.T) {
	if (StoragePolicy{BackupPolicy: "nightly"}).Complete() {
		t.Fatal("incomplete storage policy should fail Complete()")
	}
	full := StoragePolicy{
		BackupPolicy:   "User backs up local SQLite nightly.",
		DeletionPolicy: "Deleting a chat removes it from local store and index immediately.",
		TransferPolicy: "Shared local storage cannot be transferred without explicit owner migration.",
	}
	if !full.Complete() {
		t.Fatal("complete storage policy should pass Complete()")
	}

	if err := ValidateInstructions(strings.Repeat("a", MaxProjectInstructionsBytes+1)); err == nil {
		t.Fatal("expected oversized instructions to fail validation")
	}
	if err := ValidateInstructions("bad\x00byte"); err == nil {
		t.Fatal("expected null byte in instructions to fail validation")
	}
	if err := ValidateInstructions("Helpful project instructions."); err != nil {
		t.Fatalf("valid instructions rejected: %v", err)
	}
}

func TestProjectModelAndMCPAllowlists(t *testing.T) {
	open := Project{Name: "Open"}
	if !open.IsModelAllowed("llama3.2:latest") || !open.IsMCPServerAllowed("github") {
		t.Fatal("empty allowlists should permit all models and MCP servers")
	}

	restricted := Project{
		Name:              "Work",
		DefaultModel:      "qwen2.5-coder:14b",
		AllowedModels:     normalizeStringList([]string{" qwen2.5-coder:14b ", "llama3.2:latest", "QWEN2.5-CODER:14B", ""}),
		AllowedMCPServers: normalizeStringList([]string{"github", "kubectl-readonly", "GITHUB"}),
	}
	if len(restricted.AllowedModels) != 2 {
		t.Fatalf("expected deduplicated 2 allowed models, got %v", restricted.AllowedModels)
	}
	if len(restricted.AllowedMCPServers) != 2 {
		t.Fatalf("expected deduplicated 2 allowed MCP servers, got %v", restricted.AllowedMCPServers)
	}
	if !restricted.IsModelAllowed("QWEN2.5-CODER:14B") {
		t.Fatal("expected case-insensitive allowed model match")
	}
	if restricted.IsModelAllowed("mistral:latest") {
		t.Fatal("expected unlisted model to be rejected")
	}
	if !restricted.IsMCPServerAllowed("kubectl-readonly") {
		t.Fatal("expected allowed MCP server to pass")
	}
	if restricted.IsMCPServerAllowed("playwright") {
		t.Fatal("expected unlisted MCP server to be rejected")
	}
}

package chat

import (
	"context"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestLargeToolOutputStoredAndRetrieved(t *testing.T) {
	dir := t.TempDir()
	store, err := datastore.OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	conv, err := store.CreateConversation(ctx, datastore.Conversation{ProjectID: "project", OwnerUserID: "owner", Title: "tool output"})
	if err != nil {
		t.Fatal(err)
	}
	raw := strings.Repeat("important original tool bytes\n", 300)
	receipt, id, err := compactToolOutput(ctx, store, "project", conv.ID, "call-1", "shell", "finished", "", raw, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if id == "" || strings.Contains(receipt, raw) || !strings.Contains(receipt, "finished") || !strings.Contains(receipt, id) {
		t.Fatalf("bad receipt %q", receipt)
	}
	got, err := store.GetToolOutput(ctx, "project", conv.ID, id)
	if err != nil || got.Content != raw || got.Status != "finished" || got.CallID != "call-1" {
		t.Fatalf("output not recoverable: %+v %v", got, err)
	}
	if _, err := store.GetToolOutput(ctx, "other", conv.ID, id); err == nil {
		t.Fatal("cross-project output exposed")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := datastore.OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err = reopened.GetToolOutput(ctx, "project", conv.ID, id)
	if err != nil || got.Content != raw {
		t.Fatalf("output lost after restart: %v", err)
	}
	failedRaw := `{"exit_code":7,"stderr":"permission denied","stdout":"` + strings.Repeat("details ", 300) + `"}`
	failureReceipt, failureID, err := compactToolOutput(ctx, reopened, "project", conv.ID, "call-2", "shell", "failed", "permission denied", failedRaw, 1024)
	if err != nil || !strings.Contains(failureReceipt, "failed") || !strings.Contains(failureReceipt, "permission denied") {
		t.Fatalf("failed execution receipt lost: %q %v", failureReceipt, err)
	}
	failed, err := reopened.GetToolOutput(ctx, "project", conv.ID, failureID)
	if err != nil || failed.Status != "failed" || failed.Error != "permission denied" || failed.Content != failedRaw || failed.ExitCode == nil || *failed.ExitCode != 7 {
		t.Fatalf("failed output lost: %+v %v", failed, err)
	}
	bundle, err := reopened.ExportAll(ctx, "owner", "project")
	if err != nil || len(bundle.ToolOutputs) != 2 {
		t.Fatalf("export lost tool artifacts: %d %v", len(bundle.ToolOutputs), err)
	}
}

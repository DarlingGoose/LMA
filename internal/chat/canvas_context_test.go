package chat

import (
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/reliability"
)

func TestFormatActiveCanvasPromptTargetsOpenCodeBuffer(t *testing.T) {
	prompt := formatActiveCanvasPrompt(activeCanvasDocument{
		Kind: "code", Language: "go", Title: "main.go", FilePath: "src/main.go", Content: "package main\n",
	})
	for _, want := range []string{"Live Canvas currently has an open code document", "src/main.go", "current/open Canvas", "labeled \"go\"", "Do not create or propose another file", "package main"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("Canvas prompt missing %q: %s", want, prompt)
		}
	}
}

func TestVerifierReceivesCanvasAsUserSource(t *testing.T) {
	doc := &activeCanvasDocument{Kind: "code", Language: "go", Title: "main.go", FilePath: "src/main.go", Content: "package main\nfunc main() {}"}
	prompt := verifierCanvasPrompt("Fix this code", doc)
	if !strings.Contains(prompt, "Current Live Canvas: main.go (code) at src/main.go") || strings.Contains(prompt, doc.Content) {
		t.Fatalf("verifier prompt should name the Canvas without embedding source as instructions: %q", prompt)
	}
	ledger := reliability.NewEvidenceLedger("project", reliability.DefaultEvidenceLimits())
	recordActiveCanvasEvidence(ledger, doc)
	items := ledger.Items()
	if len(items) != 1 || items[0].Kind != reliability.EvidenceKindUserReference || items[0].Origin != reliability.OriginCallerReference || items[0].SourcePath != doc.FilePath || items[0].Content != doc.Content || items[0].GeneratorVisible == nil || !*items[0].GeneratorVisible {
		t.Fatalf("Canvas should be user-supplied evidence visible to generator and verifier: %+v", items)
	}
}

func TestFormatActiveCanvasPromptIncludesEmptyBuffer(t *testing.T) {
	prompt := formatActiveCanvasPrompt(activeCanvasDocument{Kind: "markdown", Title: "Draft"})
	if !strings.Contains(prompt, "Draft") || !strings.Contains(prompt, "Current Canvas content:\n") {
		t.Fatalf("empty Canvas must remain an explicit target: %s", prompt)
	}
}

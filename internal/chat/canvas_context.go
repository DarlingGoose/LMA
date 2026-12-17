package chat

import (
	"fmt"
	"strings"

	"github.com/DarlingGoose/lma/internal/reliability"
)

type activeCanvasDocument struct {
	Kind     string `json:"kind"`
	Language string `json:"language"`
	Title    string `json:"title"`
	FilePath string `json:"file_path"`
	Content  string `json:"content"`
}

// verifierCanvasPrompt gives the critic the same target identity as the
// generator without turning document text into instructions or search queries.
func verifierCanvasPrompt(prompt string, doc *activeCanvasDocument) string {
	if doc == nil {
		return prompt
	}
	name := strings.TrimSpace(doc.Title)
	if name == "" {
		name = "untitled"
	}
	meta := fmt.Sprintf("Current Live Canvas: %s (%s)", name, strings.TrimSpace(doc.Kind))
	if path := strings.TrimSpace(doc.FilePath); path != "" {
		meta += " at " + path
	}
	return prompt + "\n\n" + meta
}

// The Canvas buffer is user-supplied source material. It can support fidelity
// to the open document, but never independent truth about external claims.
func recordActiveCanvasEvidence(ledger *reliability.EvidenceLedger, doc *activeCanvasDocument) {
	if ledger == nil || doc == nil || strings.TrimSpace(doc.Content) == "" {
		return
	}
	content, _ := reliability.TruncateUTF8(doc.Content, 4<<10)
	visible := true
	_, _ = ledger.Add(reliability.EvidenceInput{
		Kind:                reliability.EvidenceKindUserReference,
		Origin:              reliability.OriginCallerReference,
		GeneratorVisible:    &visible,
		Title:               "Current Live Canvas: " + strings.TrimSpace(doc.Title),
		SourcePath:          strings.TrimSpace(doc.FilePath),
		RetrievedContent:    content,
		ModelVisibleContent: content,
	})
}

func formatActiveCanvasPrompt(doc activeCanvasDocument) string {
	kind := strings.TrimSpace(doc.Kind)
	if kind == "" {
		kind = "markdown"
	}
	language := "markdown"
	switch kind {
	case "slides", "html":
		language = kind
	case "code":
		language = strings.TrimSpace(doc.Language)
		if language == "" {
			language = "text"
		}
	}
	content := doc.Content
	if len(content) > 32<<10 {
		content, _ = reliability.TruncateUTF8(content, 32<<10)
		content += "\n...[truncated]"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The Live Canvas currently has an open %s document", kind)
	if title := strings.TrimSpace(doc.Title); title != "" {
		fmt.Fprintf(&b, " titled %q", title)
	}
	if filePath := strings.TrimSpace(doc.FilePath); filePath != "" {
		fmt.Fprintf(&b, " (linked file: %s)", filePath)
	}
	b.WriteString(". Treat this as the target when the user refers to the current/open Canvas, document, or code. For an edit, return the complete updated content in one fenced code block")
	fmt.Fprintf(&b, " labeled %q so the Canvas can update in place. If the Canvas is linked to a file, the user can save the updated buffer to that path. Do not create or propose another file for this Canvas edit unless the user asks to save a separate copy or edit the repository. Repository coding requests may still use the coding workspace.\n\nCurrent Canvas content:\n%s", language, content)
	return b.String()
}

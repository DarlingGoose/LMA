package workspace

import (
	"fmt"
	"strings"
)

const MaxProjectInstructionsBytes = 8192

func ValidateInstructions(s string) error {
	if len(s) > MaxProjectInstructionsBytes {
		return fmt.Errorf("%w: instructions exceed %d bytes", ErrInvalidInput, MaxProjectInstructionsBytes)
	}
	if strings.ContainsRune(s, 0) {
		return fmt.Errorf("%w: instructions contain invalid null byte", ErrInvalidInput)
	}
	return nil
}

type InstructionLayer struct {
	Source   string `json:"source"`
	Revision int64  `json:"revision,omitempty"`
	Applied  bool   `json:"applied"`
	Content  string `json:"content,omitempty"`
}

// EffectiveInstructions describes the ordered, previewable instruction stack
// for a project turn. In shared projects, a member's private global
// instructions are never applied or exposed unless that member explicitly opts
// in, and are never persisted into shared turns visible to other members.
type EffectiveInstructions struct {
	ProjectID                   string             `json:"project_id"`
	WorkspaceKind               WorkspaceKind      `json:"workspace_kind"`
	SharedProject               bool               `json:"shared_project"`
	PrivateInstructionsIncluded bool               `json:"private_instructions_included"`
	Layers                      []InstructionLayer `json:"layers"`
	Notice                      string             `json:"notice"`
}

func ResolveEffectiveInstructions(project Project, userGlobalInstructions string, optInPrivateInShared bool) EffectiveInstructions {
	isShared := project.WorkspaceKind == KindShared
	layers := []InstructionLayer{
		{
			Source:  "system_policy",
			Applied: true,
			Content: "LMA safety, scope isolation, and untrusted-tool boundaries apply to all turns.",
		},
	}

	projContent := strings.TrimSpace(project.Instructions)
	layers = append(layers, InstructionLayer{
		Source:   "project_instructions",
		Revision: project.InstructionsRevision,
		Applied:  projContent != "",
		Content:  projContent,
	})

	globalContent := strings.TrimSpace(userGlobalInstructions)
	includePrivate := false
	notice := "Personal project: project instructions and your enabled global instructions apply."
	if isShared {
		if optInPrivateInShared && globalContent != "" {
			includePrivate = true
			notice = "Shared project: you explicitly opted in to apply your private instructions for this turn only; they are not saved for other members."
		} else {
			notice = "Shared project: only visible project instructions apply by default. Your private global instructions are not shared or injected."
		}
	} else if globalContent != "" {
		includePrivate = true
	}

	userLayer := InstructionLayer{
		Source:  "user_global_instructions",
		Applied: includePrivate,
	}
	if includePrivate {
		userLayer.Content = globalContent
	}
	layers = append(layers, userLayer)

	return EffectiveInstructions{
		ProjectID:                   project.ID,
		WorkspaceKind:               project.WorkspaceKind,
		SharedProject:               isShared,
		PrivateInstructionsIncluded: includePrivate,
		Layers:                      layers,
		Notice:                      notice,
	}
}

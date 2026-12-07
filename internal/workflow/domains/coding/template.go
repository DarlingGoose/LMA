package coding

import (
	"encoding/json"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/template"
)

// SuggestPatchTemplate creates a bounded, pinned-session patch proposal. It does
// not apply edits or claim that checks ran; those require an explicit executor.
func SuggestPatchTemplate(repoID, query string) template.TemplateDefinition {
	openArgs, _ := json.Marshal(map[string]any{"repo_id": repoID, "autonomy": AutonomySuggest})
	searchArgs, _ := json.Marshal(map[string]any{"query": query})
	return template.TemplateDefinition{
		SchemaVersion: template.TemplateSchemaVersion,
		ID:            "coding.suggest_patch", Version: "1.0.0",
		Name: "Isolated code patch proposal", Mode: template.ModeFixed,
		RequiredCapabilities: []string{"coding.session.open", "repo.inventory", "repo.search"},
		Tasks: []workflow.TaskSpec{
			{ID: "open_session", Name: "Pin isolated repository snapshot", Kind: workflow.TaskKindTool,
				Capability: &workflow.CapabilityRequirement{CapabilityID: "coding.session.open", Version: "1", EffectClass: workflow.EffectStagedWrite, Required: true},
				Arguments:  openArgs, RetryClass: workflow.RetryNone,
				ExpectedOutput: workflow.OutputBounds{OutputName: "session", MediaType: "application/json"}},
			{ID: "inventory", Name: "Inspect repository files", Kind: workflow.TaskKindTool,
				Dependencies:   []string{"open_session"},
				Capability:     &workflow.CapabilityRequirement{CapabilityID: "repo.inventory", Version: "1", EffectClass: workflow.EffectReadOnly, Required: true},
				RetryClass:     workflow.RetryIdempotent,
				ExpectedOutput: workflow.OutputBounds{OutputName: "inventory_json", MediaType: "application/json"}},
			{ID: "search", Name: "Read relevant code", Kind: workflow.TaskKindTool,
				Dependencies: []string{"inventory"}, Arguments: searchArgs,
				Capability:     &workflow.CapabilityRequirement{CapabilityID: "repo.search", Version: "1", EffectClass: workflow.EffectReadOnly, Required: true},
				RetryClass:     workflow.RetryIdempotent,
				ExpectedOutput: workflow.OutputBounds{OutputName: "search_json", MediaType: "application/json"}},
			{ID: "propose_patch", Name: "Draft a patch proposal from inspected code", Kind: workflow.TaskKindGenerate,
				Dependencies: []string{"open_session", "inventory", "search"},
				Inputs: []workflow.InputRef{
					{Name: "session", Kind: workflow.InputRefUpstreamOutput, TaskID: "open_session", OutputName: "session"},
					{Name: "inventory", Kind: workflow.InputRefUpstreamOutput, TaskID: "inventory", OutputName: "inventory_json"},
					{Name: "source", Kind: workflow.InputRefUpstreamOutput, TaskID: "search", OutputName: "search_json"},
				}, RetryClass: workflow.RetryTransient,
				ExpectedOutput: workflow.OutputBounds{OutputName: "patch", MediaType: "text/plain"}},
		},
		Deliverables: []workflow.DeliverableSpec{{Name: "proposed.patch", Required: true, MediaType: "text/plain", SourceTaskID: "propose_patch", OutputName: "patch"}},
	}
}

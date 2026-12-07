package repo

import (
	"encoding/json"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/template"
)

// RepoTaskArchiveTemplate returns the declarative repository-analysis-to-task-ZIP
// reference template. It compiles into the exact same generic workflow.PlanRevision
// executed by the domain-agnostic engine.
func RepoTaskArchiveTemplate() template.TemplateDefinition {
	fast := reliability.ModeFast
	manifestSchema := json.RawMessage(`{
		"type": "object",
		"required": ["tasks"],
		"properties": {
			"tasks": {
				"type": "array",
				"minItems": 1,
				"maxItems": 16,
				"items": {
					"type": "object",
					"required": ["id", "title", "objective", "source_refs", "acceptance_tests"],
					"properties": {
						"id": {"type": "string", "minLength": 1},
						"title": {"type": "string", "minLength": 1},
						"objective": {"type": "string", "minLength": 1},
						"dependencies": {"type": "array", "items": {"type": "string"}},
						"source_refs": {"type": "array"},
						"proposed_paths": {"type": "array", "items": {"type": "string"}},
						"acceptance_tests": {"type": "array", "items": {"type": "string"}}
					}
				}
			}
		}
	}`)

	return template.TemplateDefinition{
		SchemaVersion: template.TemplateSchemaVersion,
		ID:            "builtin.repo.task_archive",
		Version:       "1.0.0",
		Name:          "Repository Analysis & Implementation Task Archive",
		Description:   "Inspects an authorized repository snapshot, synthesizes grounded findings and an acyclic task manifest, renders Markdown documents, and packages a verified ZIP.",
		Mode:          template.ModeFixed,
		Parameters: []template.ParameterSpec{
			{Name: "focus_query", Type: template.ParamString, Required: true, Description: "Initial symbol or keyword to search"},
		},
		RequiredCapabilities: []string{"repo.inventory", "repo.search"},
		SuggestedReliability: &fast,
		Tasks: []workflow.TaskSpec{
			{
				ID:         "inventory",
				Name:       "Discover repository inventory",
				Kind:       workflow.TaskKindTool,
				Capability: &workflow.CapabilityRequirement{CapabilityID: "repo.inventory", Version: "1", EffectClass: workflow.EffectReadOnly, Required: true},
				RetryClass: workflow.RetryIdempotent,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "inventory_json",
					MediaType:  "application/json",
				},
			},
			{
				ID:           "search",
				Name:         "Search relevant code symbols",
				Kind:         workflow.TaskKindTool,
				Dependencies: []string{"inventory"},
				Capability:   &workflow.CapabilityRequirement{CapabilityID: "repo.search", Version: "1", EffectClass: workflow.EffectReadOnly, Required: true},
				Arguments:    json.RawMessage(`{"query":"onboarding"}`),
				RetryClass:   workflow.RetryIdempotent,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "search_json",
					MediaType:  "application/json",
				},
			},
			{
				ID:           "synthesize_manifest",
				Name:         "Synthesize grounded task manifest",
				Kind:         workflow.TaskKindGenerate,
				Dependencies: []string{"inventory", "search"},
				Inputs: []workflow.InputRef{
					{Name: "inventory", Kind: workflow.InputRefUpstreamOutput, TaskID: "inventory", OutputName: "inventory_json"},
					{Name: "search", Kind: workflow.InputRefUpstreamOutput, TaskID: "search", OutputName: "search_json"},
				},
				RetryClass: workflow.RetryTransient,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "task_manifest",
					MediaType:  "application/json",
					Schema:     manifestSchema,
				},
			},
		},
		Deliverables: []workflow.DeliverableSpec{
			{Name: "task_manifest.json", Required: true, MediaType: "application/json", SourceTaskID: "synthesize_manifest", OutputName: "task_manifest"},
		},
	}
}

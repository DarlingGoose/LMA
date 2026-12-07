package review

import (
	"encoding/json"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/template"
)

// CodeReviewTemplate returns the reusable, domain-agnostic workflow template
// for read-only agentic code review that runs sequentially on a single small
// model without requiring coding or remote write grants.
func CodeReviewTemplate() template.TemplateDefinition {
	return template.TemplateDefinition{
		SchemaVersion: template.TemplateSchemaVersion,
		ID:            "review.pr_evidence_audit",
		Version:       "1.0.0",
		Name:          "Pull Request Review Draft (Read-Only)",
		Description:   "Inspects a pinned PR snapshot and drafts findings for human review. Source-anchor validation and publication require separate execution steps.",
		Mode:          template.ModeFixed,
		Parameters: []template.ParameterSpec{
			{Name: "repo_id", Type: template.ParamString, Required: true},
			{Name: "pr_number", Type: template.ParamInteger, Required: true},
		},
		RequiredCapabilities: []string{"git.pr.snapshot"},
		Tasks: []workflow.TaskSpec{
			{
				ID:   "inspect_pr",
				Name: "Inspect pinned PR snapshot and CI checks",
				Kind: workflow.TaskKindTool,
				Capability: &workflow.CapabilityRequirement{
					CapabilityID: "git.pr.snapshot",
					Version:      "1",
					EffectClass:  workflow.EffectReadOnly,
					Required:     true,
				},
				Arguments:  json.RawMessage(`{"repo_id":"{{params.repo_id}}","pr_number":"{{params.pr_number}}"}`),
				RetryClass: workflow.RetryIdempotent,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "pr_snapshot",
					MediaType:  "application/json",
				},
			},
			{
				ID:           "analyze_changes",
				Name:         "Draft review findings from PR snapshot",
				Kind:         workflow.TaskKindGenerate,
				Dependencies: []string{"inspect_pr"},
				Inputs: []workflow.InputRef{
					{Name: "pr_snapshot", Kind: workflow.InputRefUpstreamOutput, TaskID: "inspect_pr", OutputName: "pr_snapshot"},
				},
				RetryClass: workflow.RetryTransient,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "review_report",
					MediaType:  "application/json",
				},
			},
		},
		Deliverables: []workflow.DeliverableSpec{
			{
				Name:         "review-report.json",
				Required:     true,
				MediaType:    "application/json",
				SourceTaskID: "analyze_changes",
				OutputName:   "review_report",
			},
		},
	}
}

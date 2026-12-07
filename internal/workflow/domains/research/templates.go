package research

import (
	"encoding/json"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/template"
)

// ResearchReportTemplate returns a declarative multi-source research workflow
// template using the generic workflow engine.
func ResearchReportTemplate() template.TemplateDefinition {
	fast := reliability.ModeFast
	return template.TemplateDefinition{
		SchemaVersion:        template.TemplateSchemaVersion,
		ID:                   "builtin.research.report",
		Version:              "1.0.0",
		Name:                 "Cited Research Report",
		Description:          "Fetches authorized sources, synthesizes findings with explicit source conflicts/gaps, and renders a Markdown report.",
		Mode:                 template.ModeFixed,
		RequiredCapabilities: []string{"research.fetch"},
		SuggestedReliability: &fast,
		Tasks: []workflow.TaskSpec{
			{
				ID:         "fetch_primary",
				Name:       "Fetch primary source",
				Kind:       workflow.TaskKindTool,
				Capability: &workflow.CapabilityRequirement{CapabilityID: "research.fetch", Version: "1", EffectClass: workflow.EffectReadOnly, Required: true},
				Arguments:  json.RawMessage(`{"url":"https://docs.example.org/primary"}`),
				RetryClass: workflow.RetryTransient,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "primary_src",
					MediaType:  "application/json",
				},
			},
			{
				ID:         "fetch_optional_secondary",
				Name:       "Fetch optional secondary source",
				Kind:       workflow.TaskKindTool,
				Optional:   true,
				Capability: &workflow.CapabilityRequirement{CapabilityID: "research.fetch", Version: "1", EffectClass: workflow.EffectReadOnly, Required: false},
				Arguments:  json.RawMessage(`{"url":"https://docs.example.org/unavailable"}`),
				RetryClass: workflow.RetryNone,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "secondary_src",
					MediaType:  "application/json",
				},
			},
			{
				ID:           "synthesize",
				Name:         "Synthesize cited report",
				Kind:         workflow.TaskKindGenerate,
				Dependencies: []string{"fetch_primary"},
				Inputs:       []workflow.InputRef{{Name: "primary", Kind: workflow.InputRefUpstreamOutput, TaskID: "fetch_primary", OutputName: "primary_src"}},
				RetryClass:   workflow.RetryTransient,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "report_md",
					MediaType:  "text/markdown",
				},
			},
		},
		Deliverables: []workflow.DeliverableSpec{
			{Name: "research_report.md", Required: true, MediaType: "text/markdown", SourceTaskID: "synthesize", OutputName: "report_md"},
		},
	}
}

// DatasetReportTemplate returns a declarative deterministic numerical dataset
// report template using data.analyze + generic synthesis.
func DatasetReportTemplate(csvLiteral json.RawMessage) template.TemplateDefinition {
	fast := reliability.ModeFast
	return template.TemplateDefinition{
		SchemaVersion:        template.TemplateSchemaVersion,
		ID:                   "builtin.data.dataset_report",
		Version:              "1.0.0",
		Name:                 "Deterministic Dataset Report",
		Description:          "Runs exact deterministic CSV aggregations and generates a validated summary report.",
		Mode:                 template.ModeFixed,
		RequiredCapabilities: []string{"data.analyze"},
		SuggestedReliability: &fast,
		Tasks: []workflow.TaskSpec{
			{
				ID:         "analyze",
				Name:       "Compute exact statistics",
				Kind:       workflow.TaskKindTool,
				Capability: &workflow.CapabilityRequirement{CapabilityID: "data.analyze", Version: "1", EffectClass: workflow.EffectPure, Required: true},
				Arguments:  json.RawMessage(`{"value_column":"revenue","group_column":"region","unit":"USD"}`),
				Inputs:     []workflow.InputRef{{Name: "dataset", Kind: workflow.InputRefLiteral, Literal: csvLiteral}},
				RetryClass: workflow.RetryIdempotent,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "stats_json",
					MediaType:  "application/json",
				},
			},
			{
				ID:           "interpret",
				Name:         "Write numerical report",
				Kind:         workflow.TaskKindGenerate,
				Dependencies: []string{"analyze"},
				Inputs:       []workflow.InputRef{{Name: "stats", Kind: workflow.InputRefUpstreamOutput, TaskID: "analyze", OutputName: "stats_json"}},
				RetryClass:   workflow.RetryTransient,
				ExpectedOutput: workflow.OutputBounds{
					OutputName: "report_md",
					MediaType:  "text/markdown",
				},
			},
		},
		Deliverables: []workflow.DeliverableSpec{
			{Name: "dataset_report.md", Required: true, MediaType: "text/markdown", SourceTaskID: "interpret", OutputName: "report_md"},
		},
	}
}

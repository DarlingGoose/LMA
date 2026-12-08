package chat

import (
	"sort"
	"strings"

	"github.com/DarlingGoose/lma/internal/reliability"
)

// ToolAvailabilityReason classifies effective tool availability for a turn
// without inferring runtime state from assistant text.
type ToolAvailabilityReason string

const (
	ToolReasonNotRequested       ToolAvailabilityReason = "not_requested"
	ToolReasonDisabled           ToolAvailabilityReason = "disabled"
	ToolReasonUnauthorized       ToolAvailabilityReason = "unauthorized"
	ToolReasonUnavailableOffline ToolAvailabilityReason = "unavailable_offline"
	ToolReasonModelLacksTools    ToolAvailabilityReason = "model_lacks_tool_calling"
	ToolReasonExposedNotInvoked  ToolAvailabilityReason = "exposed_not_invoked"
	ToolReasonInvocationFailed   ToolAvailabilityReason = "invocation_attempted_failed"
	ToolReasonSuccess            ToolAvailabilityReason = "success"
)

// ToolAvailabilityDiagnostics records privacy-safe capability and dispatch
// diagnostics for a single chat turn. It never stores credentials, raw private
// content, or hidden prompts.
type ToolAvailabilityDiagnostics struct {
	RequestedCount     int                    `json:"requested_count"`
	AuthorizedCount    int                    `json:"authorized_count"`
	ExposedCount       int                    `json:"exposed_count"`
	AuthorizedTools    []string               `json:"authorized_tools,omitempty"`
	ExposedTools       []string               `json:"exposed_tools,omitempty"`
	DeniedTools        []string               `json:"denied_tools,omitempty"`
	UnauthorizedTools  []string               `json:"unauthorized_tools,omitempty"`
	ModelRoute         string                 `json:"model_route,omitempty"`
	ModelSupportsTools *bool                  `json:"model_supports_tools,omitempty"`
	InvokedCount       int                    `json:"invoked_count"`
	SucceededCount     int                    `json:"succeeded_count"`
	FailedCount        int                    `json:"failed_count"`
	Offline            bool                   `json:"offline,omitempty"`
	Reason             ToolAvailabilityReason `json:"reason"`
	Detail             string                 `json:"detail,omitempty"`
}

const maxDiagnosticToolNames = 32

// BuildToolAvailabilityDiagnostics computes initial turn tool diagnostics from
// the requested allowlist, resolved authorized tool map, and exposed tool
// definitions sent to the model.
func BuildToolAvailabilityDiagnostics(
	requested []allowedToolSpec,
	authorized map[string]allowedToolSpec,
	exposed []map[string]any,
	modelRoute string,
	offline bool,
) *ToolAvailabilityDiagnostics {
	diag := &ToolAvailabilityDiagnostics{
		RequestedCount: len(requested),
		ModelRoute:     strings.TrimSpace(modelRoute),
		Offline:        offline,
	}

	authSet := make(map[string]bool, len(authorized))
	for alias := range authorized {
		if alias == "" || alias == ToolFindMCPTools {
			continue
		}
		authSet[alias] = true
		diag.AuthorizedTools = append(diag.AuthorizedTools, alias)
	}
	sort.Strings(diag.AuthorizedTools)
	diag.AuthorizedCount = len(diag.AuthorizedTools)
	if len(diag.AuthorizedTools) > maxDiagnosticToolNames {
		diag.AuthorizedTools = diag.AuthorizedTools[:maxDiagnosticToolNames]
	}

	exposedSeen := make(map[string]bool, len(exposed))
	for _, def := range exposed {
		fn, _ := def["function"].(map[string]any)
		alias, _ := fn["name"].(string)
		if alias == "" || exposedSeen[alias] {
			continue
		}
		exposedSeen[alias] = true
		diag.ExposedTools = append(diag.ExposedTools, alias)
	}
	sort.Strings(diag.ExposedTools)
	diag.ExposedCount = len(diag.ExposedTools)
	if len(diag.ExposedTools) > maxDiagnosticToolNames {
		diag.ExposedTools = diag.ExposedTools[:maxDiagnosticToolNames]
	}

	deniedSeen := make(map[string]bool)
	unauthSeen := make(map[string]bool)
	for _, spec := range requested {
		serverID := strings.TrimSpace(spec.ServerID)
		toolName := strings.TrimSpace(spec.ToolName)
		if serverID == "" || toolName == "" {
			continue
		}
		alias := serverID + "__" + toolName
		pol := strings.ToLower(strings.TrimSpace(spec.Policy))
		if pol == "deny" || pol == "off" {
			if !deniedSeen[alias] {
				deniedSeen[alias] = true
				diag.DeniedTools = append(diag.DeniedTools, alias)
			}
			continue
		}
		if !authSet[alias] {
			if !unauthSeen[alias] {
				unauthSeen[alias] = true
				diag.UnauthorizedTools = append(diag.UnauthorizedTools, alias)
			}
		}
	}
	sort.Strings(diag.DeniedTools)
	sort.Strings(diag.UnauthorizedTools)
	if len(diag.DeniedTools) > maxDiagnosticToolNames {
		diag.DeniedTools = diag.DeniedTools[:maxDiagnosticToolNames]
	}
	if len(diag.UnauthorizedTools) > maxDiagnosticToolNames {
		diag.UnauthorizedTools = diag.UnauthorizedTools[:maxDiagnosticToolNames]
	}

	diag.Finalize()
	return diag
}

// MarkModelLacksTools records that the selected model/provider rejected tool
// definitions and fell back to tool-free generation.
func (d *ToolAvailabilityDiagnostics) MarkModelLacksTools() {
	if d == nil {
		return
	}
	f := false
	d.ModelSupportsTools = &f
	d.Finalize()
}

// MarkModelSupportsTools records that the selected model/provider accepted tool
// definitions.
func (d *ToolAvailabilityDiagnostics) MarkModelSupportsTools() {
	if d == nil {
		return
	}
	if d.ModelSupportsTools != nil && !*d.ModelSupportsTools {
		return
	}
	t := true
	d.ModelSupportsTools = &t
}

// RecordToolOutcome tracks a real tool dispatch result (never inferred from text).
func (d *ToolAvailabilityDiagnostics) RecordToolOutcome(succeeded bool) {
	if d == nil {
		return
	}
	d.InvokedCount++
	if succeeded {
		d.SucceededCount++
	} else {
		d.FailedCount++
	}
	d.Finalize()
}

// Finalize updates Reason and Detail based on observed runtime state.
func (d *ToolAvailabilityDiagnostics) Finalize() {
	if d == nil {
		return
	}
	switch {
	case d.SucceededCount > 0:
		d.Reason = ToolReasonSuccess
		d.Detail = "authorized tools were invoked and succeeded"
	case d.FailedCount > 0:
		d.Reason = ToolReasonInvocationFailed
		d.Detail = "tool invocation was attempted but failed"
	case d.ModelSupportsTools != nil && !*d.ModelSupportsTools:
		d.Reason = ToolReasonModelLacksTools
		d.Detail = "selected model or provider does not support native tool calling"
	case d.ExposedCount > 0:
		d.Reason = ToolReasonExposedNotInvoked
		d.Detail = "tools were exposed to the model but none were invoked"
	case d.Offline:
		d.Reason = ToolReasonUnavailableOffline
		d.Detail = "external tools are unavailable while offline"
	case len(d.UnauthorizedTools) > 0:
		d.Reason = ToolReasonUnauthorized
		d.Detail = "requested tools are not authorized or not connected for this workspace/turn"
	case len(d.DeniedTools) > 0:
		d.Reason = ToolReasonDisabled
		d.Detail = "requested tools are disabled by policy"
	case d.RequestedCount == 0:
		d.Reason = ToolReasonNotRequested
		d.Detail = "no tools were requested for this turn"
	default:
		d.Reason = ToolReasonDisabled
		d.Detail = "no authorized tools are enabled for this turn"
	}
}

// ToReliabilitySummary converts diagnostics to the dependency-light reliability
// contract type for reports and persistence.
func (d *ToolAvailabilityDiagnostics) ToReliabilitySummary() *reliability.ToolAvailabilitySummary {
	if d == nil {
		return nil
	}
	d.Finalize()
	return &reliability.ToolAvailabilitySummary{
		Reason:             string(d.Reason),
		Detail:             d.Detail,
		ModelRoute:         d.ModelRoute,
		ModelSupportsTools: d.ModelSupportsTools,
		RequestedCount:     d.RequestedCount,
		AuthorizedCount:    d.AuthorizedCount,
		ExposedCount:       d.ExposedCount,
		InvokedCount:       d.InvokedCount,
		SucceededCount:     d.SucceededCount,
		FailedCount:        d.FailedCount,
		ExposedTools:       append([]string(nil), d.ExposedTools...),
	}
}

// SSEPayload returns a privacy-safe event map suitable for SSE emission.
func (d *ToolAvailabilityDiagnostics) SSEPayload(turnID string) map[string]any {
	if d == nil {
		return nil
	}
	d.Finalize()
	payload := map[string]any{
		"version":          ReliabilityEventVersion,
		"turn_id":          turnID,
		"reason":           string(d.Reason),
		"detail":           d.Detail,
		"model_route":      d.ModelRoute,
		"requested_count":  d.RequestedCount,
		"authorized_count": d.AuthorizedCount,
		"exposed_count":    d.ExposedCount,
		"invoked_count":    d.InvokedCount,
		"succeeded_count":  d.SucceededCount,
		"failed_count":     d.FailedCount,
	}
	if d.ModelSupportsTools != nil {
		payload["model_supports_tools"] = *d.ModelSupportsTools
	}
	if len(d.ExposedTools) > 0 {
		payload["exposed_tools"] = d.ExposedTools
	}
	return payload
}

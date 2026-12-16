package plugins

import "testing"

func TestWidgetParameterSelectorValidation(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*WidgetParameterSelector, *CommandToolSpec)
		wantErr bool
	}{
		{
			name: "valid selector",
		},
		{
			name: "mutation tool",
			change: func(s *WidgetParameterSelector, tool *CommandToolSpec) {
				tool.ReadOnly = false
			},
			wantErr: true,
		},
		{
			name: "dangerous tool",
			change: func(s *WidgetParameterSelector, tool *CommandToolSpec) {
				tool.Dangerous = true
			},
			wantErr: true,
		},
		{
			name: "confirmation required",
			change: func(s *WidgetParameterSelector, tool *CommandToolSpec) {
				tool.RequireConfirmation = true
			},
			wantErr: true,
		},
		{
			name: "unsupported binding",
			change: func(s *WidgetParameterSelector, tool *CommandToolSpec) {
				s.Arguments["query"] = "$params.secret"
			},
			wantErr: true,
		},
		{
			name: "invalid items binding",
			change: func(s *WidgetParameterSelector, tool *CommandToolSpec) {
				s.Items = "$sources.items"
			},
			wantErr: true,
		},
		{
			name: "invalid value binding",
			change: func(s *WidgetParameterSelector, tool *CommandToolSpec) {
				s.Value = "$result.id"
			},
			wantErr: true,
		},
		{
			name: "missing required tool argument",
			change: func(s *WidgetParameterSelector, tool *CommandToolSpec) {
				delete(s.Arguments, "query")
			},
			wantErr: true,
		},
		{
			name: "excessive debounce",
			change: func(s *WidgetParameterSelector, tool *CommandToolSpec) {
				s.DebounceMS = 5000
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := CommandToolSpec{
				Name:     "search",
				ReadOnly: true,
				Parameters: map[string]ParamSpec{
					"query": {
						Type:     "string",
						Required: true,
					},
				},
			}

			selector := WidgetParameterSelector{
				Tool: "search",
				Arguments: map[string]any{
					"query": "$query",
				},
				Items:      "$result.items",
				Value:      "$item.id",
				LabelField: "$item.name",
			}

			if tt.change != nil {
				tt.change(&selector, &tool)
			}

			definition := WidgetDefinition{
				Parameters: map[string]ParamSpec{
					"id": {
						Type:     "string",
						Required: true,
					},
				},
				ParameterSelectors: map[string]WidgetParameterSelector{
					"id": selector,
				},
			}

			err := validateWidgetParameterSelectors(
				Plugin{Kind: "command"},
				map[string]CommandToolSpec{
					"search": tool,
				},
				definition,
			)

			if (err != nil) != tt.wantErr {
				t.Fatalf(
					"error=%v, wantErr=%v",
					err,
					tt.wantErr,
				)
			}
		})
	}
}

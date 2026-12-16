package plugins

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	MaxWidgetSelectorQueryLength = 256
	MaxWidgetSelectorOptions     = 50
	MaxWidgetSelectorDebounceMS  = 2000
)

type WidgetParameterSelector struct {
	Label            string         `yaml:"label,omitempty" json:"label,omitempty"`
	Tool             string         `yaml:"tool" json:"tool"`
	Arguments        map[string]any `yaml:"arguments,omitempty" json:"arguments,omitempty"`
	Items            string         `yaml:"items" json:"items"`
	Value            string         `yaml:"value" json:"value"`
	LabelField       string         `yaml:"label_field" json:"label_field"`
	DescriptionField string         `yaml:"description_field,omitempty" json:"description_field,omitempty"`
	DebounceMS       int            `yaml:"debounce_ms,omitempty" json:"debounce_ms,omitempty"`
	MinQueryLength   int            `yaml:"min_query_length,omitempty" json:"min_query_length,omitempty"`
	MaxQueryLength   int            `yaml:"max_query_length,omitempty" json:"max_query_length,omitempty"`
}

var widgetSelectorFieldPath = regexp.MustCompile(
	`^[A-Za-z_][A-Za-z0-9_-]*(\.[A-Za-z_][A-Za-z0-9_-]*)*$`,
)

func validWidgetSelectorPath(path, root string, allowRoot bool) bool {
	if path == root {
		return allowRoot
	}

	prefix := root + "."
	if !strings.HasPrefix(path, prefix) {
		return false
	}

	field := strings.TrimPrefix(path, prefix)

	return len(field) <= 256 &&
		widgetSelectorFieldPath.MatchString(field) &&
		len(strings.Split(field, ".")) <= 8
}

func validateWidgetParameterSelectors(
	p Plugin,
	tools map[string]CommandToolSpec,
	w WidgetDefinition,
) error {
	if len(w.ParameterSelectors) > 16 {
		return fmt.Errorf("too many parameter selectors")
	}

	for name, selector := range w.ParameterSelectors {
		if err := validateWidgetParameterSelector(
			p, tools, w, name, selector,
		); err != nil {
			return fmt.Errorf(
				"parameter selector %q: %w", name, err,
			)
		}
	}

	return nil
}

func validateWidgetParameterSelector(
	p Plugin,
	tools map[string]CommandToolSpec,
	w WidgetDefinition,
	name string,
	selector WidgetParameterSelector,
) error {
	spec, ok := w.Parameters[name]
	if !ok {
		return fmt.Errorf("parameter is not declared")
	}

	// Initial selector support targets string identifiers.
	if spec.Type != "" && spec.Type != "string" {
		return fmt.Errorf("selector requires a string parameter")
	}

	if len(spec.Enum) > 0 {
		return fmt.Errorf("selector cannot be combined with enum")
	}

	if len(selector.Label) > 80 {
		return fmt.Errorf("label exceeds maximum length")
	}

	if err := validateWidgetTool(
		p, tools, selector.Tool, true,
	); err != nil {
		return err
	}

	tool := tools[selector.Tool]

	if tool.RequireConfirmation {
		return fmt.Errorf(
			"selector tool cannot require confirmation",
		)
	}

	if err := validateWidgetToolArguments(
		tool, selector.Arguments,
	); err != nil {
		return err
	}

	if len(selector.Arguments) > 32 {
		return fmt.Errorf("too many selector arguments")
	}

	for name, value := range selector.Arguments {
		switch v := value.(type) {
		case string:
			if strings.HasPrefix(v, "$") {
				if v != "$query" {
					return fmt.Errorf(
						"argument %q has unsupported binding",
						name,
					)
				}

				param := tool.Parameters[name]
				if param.Type != "" && param.Type != "string" {
					return fmt.Errorf(
						"query argument %q must be a string",
						name,
					)
				}
			}

		case bool, int, int64, float64:
			// Scalar literal arguments are supported.

		default:
			return fmt.Errorf(
				"argument %q must be a scalar",
				name,
			)
		}
	}

	if !validWidgetSelectorPath(
		selector.Items, "$result", true,
	) {
		return fmt.Errorf("invalid items binding")
	}

	if !validWidgetSelectorPath(
		selector.Value, "$item", true,
	) {
		return fmt.Errorf("invalid value binding")
	}

	if !validWidgetSelectorPath(
		selector.LabelField, "$item", true,
	) {
		return fmt.Errorf("invalid label binding")
	}

	if selector.DescriptionField != "" &&
		!validWidgetSelectorPath(
			selector.DescriptionField, "$item", true,
		) {
		return fmt.Errorf("invalid description binding")
	}

	if selector.DebounceMS < 0 ||
		selector.DebounceMS > MaxWidgetSelectorDebounceMS {
		return fmt.Errorf("invalid debounce interval")
	}

	if selector.MinQueryLength < 0 ||
		selector.MinQueryLength > MaxWidgetSelectorQueryLength {
		return fmt.Errorf("invalid minimum query length")
	}
	if selector.MaxQueryLength < 0 ||
		selector.MaxQueryLength > MaxWidgetSelectorQueryLength {
		return fmt.Errorf("invalid maximum query length")
	}

	if selector.MaxQueryLength > 0 &&
		selector.MinQueryLength > selector.MaxQueryLength {
		return fmt.Errorf("minimum query length exceeds maximum")
	}
	return nil
}

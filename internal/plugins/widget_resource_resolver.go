package plugins

import (
	"errors"
	"fmt"
	"strings"
)

func validateWidgetResolverTool(
	tools map[string]CommandToolSpec,
	resolver WidgetResourceResolver,
) error {
	if !reToolName.MatchString(resolver.Tool) {
		return errors.New("invalid resource resolver tool")
	}

	tool, ok := tools[resolver.Tool]
	if !ok {
		return fmt.Errorf(
			"resource resolver tool %q is not declared",
			resolver.Tool,
		)
	}

	if !tool.InternalOnly {
		return errors.New(
			"resource resolver must use an internal-only tool",
		)
	}

	if !tool.ReadOnly ||
		tool.Dangerous ||
		tool.RequireConfirmation {
		return errors.New(
			"resource resolver must be read-only and require no confirmation",
		)
	}

	if !reWidgetField.MatchString(resolver.URLField) {
		return errors.New("invalid resolver URL field")
	}

	if err := validateWidgetToolArguments(
		tool,
		resolver.Arguments,
	); err != nil {
		return err
	}

	for name, value := range resolver.Arguments {
		switch v := value.(type) {
		case string:
			if strings.HasPrefix(v, "$") {
				field, ok := strings.CutPrefix(v, "$item.")

				if !ok || !reWidgetField.MatchString(field) {
					return fmt.Errorf(
						"resolver argument %q requires a simple item binding",
						name,
					)
				}
			}

			if strings.Contains(v, "{{") ||
				strings.Contains(v, "<script") {
				return errors.New(
					"unsupported resolver argument template",
				)
			}

		case bool, int, int64, float64:
			// Supported scalar literal.

		default:
			return fmt.Errorf(
				"resolver argument %q must be scalar",
				name,
			)
		}
	}

	return nil
}

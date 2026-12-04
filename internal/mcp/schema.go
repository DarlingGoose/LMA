package mcp

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"unicode/utf8"
)

// ValidateArguments validates tool call arguments against a JSON Schema
// (Draft 7 / 2020-12 core vocabulary used by MCP inputSchema).
// Returns a bounded, human-readable error if validation fails.
func ValidateArguments(schemaRaw json.RawMessage, args map[string]any) error {
	trimmed := strings.TrimSpace(string(schemaRaw))
	if trimmed == "" || trimmed == "null" || trimmed == "{}" {
		return nil
	}
	var schema map[string]any
	if err := json.Unmarshal([]byte(trimmed), &schema); err != nil {
		// Treat unparseable untrusted connector schema safely rather than panicking.
		return fmt.Errorf("tool has invalid input schema")
	}
	if args == nil {
		args = map[string]any{}
	}
	return validateValue(schema, args, "$", 0)
}

func validateValue(schema map[string]any, val any, path string, depth int) error {
	if depth > 16 {
		return fmt.Errorf("%s exceeds maximum nesting depth", path)
	}
	if schema == nil {
		return nil
	}

	// const
	if want, hasConst := schema["const"]; hasConst {
		if !reflect.DeepEqual(val, want) {
			return fmt.Errorf("%s must equal expected constant", path)
		}
	}

	// enum
	if rawEnum, ok := schema["enum"].([]any); ok && len(rawEnum) > 0 {
		matched := false
		for _, candidate := range rawEnum {
			if reflect.DeepEqual(val, candidate) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("%s is not one of the allowed enum values", path)
		}
	}

	// type (string or []any of strings)
	if rawType, ok := schema["type"]; ok {
		if !matchesType(rawType, val) {
			return fmt.Errorf("%s has invalid type (expected %v)", path, rawType)
		}
	}

	switch x := val.(type) {
	case map[string]any:
		// required
		if reqRaw, ok := schema["required"].([]any); ok {
			for _, r := range reqRaw {
				field, _ := r.(string)
				if field == "" {
					continue
				}
				if _, exists := x[field]; !exists {
					return fmt.Errorf("%s.%s is required", path, field)
				}
			}
		}
		props, _ := schema["properties"].(map[string]any)
		addProps, hasAddProps := schema["additionalProperties"]
		for k, v := range x {
			if propSchema, ok := props[k].(map[string]any); ok {
				if err := validateValue(propSchema, v, path+"."+k, depth+1); err != nil {
					return err
				}
				continue
			}
			if hasAddProps {
				if allow, isBool := addProps.(bool); isBool && !allow {
					return fmt.Errorf("%s.%s is not allowed by schema", path, k)
				}
				if addSchema, isObj := addProps.(map[string]any); isObj {
					if err := validateValue(addSchema, v, path+"."+k, depth+1); err != nil {
						return err
					}
				}
			}
		}

	case string:
		length := utf8.RuneCountInString(x)
		if minL, ok := asFloat(schema["minLength"]); ok && float64(length) < minL {
			return fmt.Errorf("%s length must be at least %d", path, int(minL))
		}
		if maxL, ok := asFloat(schema["maxLength"]); ok && float64(length) > maxL {
			return fmt.Errorf("%s length must be at most %d", path, int(maxL))
		}

	case float64, int, int64:
		num, _ := asFloat(x)
		if minV, ok := asFloat(schema["minimum"]); ok && num < minV {
			return fmt.Errorf("%s must be >= %g", path, minV)
		}
		if maxV, ok := asFloat(schema["maximum"]); ok && num > maxV {
			return fmt.Errorf("%s must be <= %g", path, maxV)
		}
		if exMin, ok := asFloat(schema["exclusiveMinimum"]); ok && num <= exMin {
			return fmt.Errorf("%s must be > %g", path, exMin)
		}
		if exMax, ok := asFloat(schema["exclusiveMaximum"]); ok && num >= exMax {
			return fmt.Errorf("%s must be < %g", path, exMax)
		}

	case []any:
		if minI, ok := asFloat(schema["minItems"]); ok && float64(len(x)) < minI {
			return fmt.Errorf("%s must have at least %d items", path, int(minI))
		}
		if maxI, ok := asFloat(schema["maxItems"]); ok && float64(len(x)) > maxI {
			return fmt.Errorf("%s must have at most %d items", path, int(maxI))
		}
		if itemSchema, ok := schema["items"].(map[string]any); ok {
			for i, item := range x {
				if err := validateValue(itemSchema, item, fmt.Sprintf("%s[%d]", path, i), depth+1); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func matchesType(rawType any, val any) bool {
	switch t := rawType.(type) {
	case string:
		return matchesSingleType(t, val)
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok && matchesSingleType(s, val) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func matchesSingleType(t string, val any) bool {
	switch t {
	case "null":
		return val == nil
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "string":
		_, ok := val.(string)
		return ok
	case "object":
		_, ok := val.(map[string]any)
		return ok
	case "array":
		_, ok := val.([]any)
		return ok
	case "number":
		_, ok := asFloat(val)
		return ok
	case "integer":
		f, ok := asFloat(val)
		return ok && !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f
	default:
		return true
	}
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

package reliability

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
	"unicode/utf8"
)

const (
	// ValidatorNameSchema is the registry name for the deterministic JSON schema validator.
	ValidatorNameSchema = "schema"

	// SchemaDialectV1 identifies the bounded JSON Schema subset supported by SchemaValidator.
	SchemaDialectV1 = "lma-json-schema-v1"

	defaultMaxJSONBytes = 256 * 1024
	defaultMaxJSONDepth = 32
)

var supportedSchemaDialects = map[string]bool{
	"":                                             true,
	SchemaDialectV1:                                true,
	"https://json-schema.org/draft/2020-12/schema": true,
	"http://json-schema.org/draft-07/schema#":      true,
	"https://json-schema.org/draft-07/schema#":     true,
}

var supportedSchemaKeywords = map[string]bool{
	"$schema":              true,
	"title":                true,
	"description":          true,
	"default":              true,
	"type":                 true,
	"required":             true,
	"properties":           true,
	"additionalProperties": true,
	"items":                true,
	"enum":                 true,
	"const":                true,
	"minLength":            true,
	"maxLength":            true,
	"minimum":              true,
	"maximum":              true,
	"exclusiveMinimum":     true,
	"exclusiveMaximum":     true,
	"minItems":             true,
	"maxItems":             true,
	"uniqueItems":          true,
	"nullable":             true,
}

// SchemaOptions configures bounded deterministic JSON schema validation.
type SchemaOptions struct {
	MaxPayloadBytes int
	MaxDepth        int
	StrictDialect   bool
}

func (o SchemaOptions) withDefaults() SchemaOptions {
	if o.MaxPayloadBytes <= 0 {
		o.MaxPayloadBytes = defaultMaxJSONBytes
	}
	if o.MaxDepth <= 0 {
		o.MaxDepth = defaultMaxJSONDepth
	}
	return o
}

// SchemaValidator performs bounded, deterministic JSON schema validation with
// zero LLM calls. It never silently repairs invalid JSON, and explicitly
// reports that structural shape compliance is not factual accuracy.
type SchemaValidator struct {
	Options SchemaOptions
}

// NewSchemaValidator constructs a SchemaValidator with bounded defaults.
func NewSchemaValidator(opts SchemaOptions) *SchemaValidator {
	return &SchemaValidator{Options: opts.withDefaults()}
}

func (v *SchemaValidator) Name() string        { return ValidatorNameSchema }
func (v *SchemaValidator) Deterministic() bool { return true }

func (v *SchemaValidator) Validate(ctx context.Context, _ ValidatorContext, in Input) (CheckResult, error) {
	if err := ctx.Err(); err != nil {
		return CheckResult{}, err
	}
	if len(bytes.TrimSpace(in.Schema)) == 0 {
		return CheckResult{
			Validator:      ValidatorNameSchema,
			Status:         StatusSkipped,
			Summary:        "no JSON schema provided for turn",
			UncheckedScope: []string{"json_schema:not_configured"},
		}, nil
	}
	return ValidateJSONAgainstSchema(in.Schema, []byte(in.Response), v.Options)
}

// ValidateJSONAgainstSchema validates payloadBytes against schemaBytes without
// repairing malformed JSON.
func ValidateJSONAgainstSchema(schemaBytes, payloadBytes []byte, opts SchemaOptions) (CheckResult, error) {
	opts = opts.withDefaults()
	res := CheckResult{
		Validator:      ValidatorNameSchema,
		CheckedScope:   []string{"json_syntax", "json_schema:" + SchemaDialectV1},
		UncheckedScope: []string{"factual_accuracy_not_checked_by_schema"},
	}

	if len(schemaBytes) > opts.MaxPayloadBytes {
		return CheckResult{}, NewError(ErrCodeInvalidConfig, fmt.Sprintf("schema exceeds maximum size (%d > %d bytes)", len(schemaBytes), opts.MaxPayloadBytes))
	}
	schemaObj, err := decodeStrictJSON(schemaBytes, opts.MaxDepth)
	if err != nil {
		return CheckResult{}, WrapError(ErrCodeInvalidConfig, "invalid JSON schema", err)
	}
	schemaMap, ok := schemaObj.(map[string]any)
	if !ok {
		return CheckResult{}, NewError(ErrCodeInvalidConfig, "JSON schema root must be an object")
	}

	if dialect, _ := schemaMap["$schema"].(string); dialect != "" && !supportedSchemaDialects[dialect] {
		if opts.StrictDialect {
			return CheckResult{}, NewError(ErrCodeInvalidConfig, fmt.Sprintf("unsupported JSON schema dialect %q", dialect))
		}
		res.UncheckedScope = append(res.UncheckedScope, "unsupported_schema_dialect:"+dialect)
	}

	if len(payloadBytes) > opts.MaxPayloadBytes {
		res.Status = StatusFailed
		res.Summary = "response exceeds maximum JSON payload size"
		res.Issues = append(res.Issues, Issue{
			Code:      "json_payload_too_large",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      "$",
			Message:   fmt.Sprintf("JSON payload size %d exceeds limit %d bytes", len(payloadBytes), opts.MaxPayloadBytes),
		})
		return res, nil
	}

	payload, err := decodeStrictJSON(payloadBytes, opts.MaxDepth)
	if err != nil {
		res.Status = StatusFailed
		res.Summary = "response is not valid JSON"
		res.Issues = append(res.Issues, Issue{
			Code:      "invalid_json",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      "$",
			Message:   fmt.Sprintf("malformed JSON (not auto-repaired): %v", err),
		})
		return res, nil
	}

	var issues []Issue
	var unsupported []string
	validateValue("$", schemaMap, payload, 0, opts.MaxDepth, &issues, &unsupported)

	for _, kw := range dedupeStrings(unsupported) {
		res.UncheckedScope = append(res.UncheckedScope, "unsupported_schema_keyword:"+kw)
	}
	if len(issues) > 0 {
		res.Status = StatusFailed
		res.Summary = fmt.Sprintf("schema validation failed with %d issue(s)", len(issues))
		res.Issues = issues
		return res, nil
	}
	res.Status = StatusPassed
	res.Summary = "JSON response conforms to schema (shape only; not factual accuracy)"
	return res, nil
}

// ValidateMapAgainstSchema validates a decoded object (such as MCP tool
// arguments) against a JSON schema object map.
func ValidateMapAgainstSchema(schemaMap, args map[string]any, opts SchemaOptions) []Issue {
	if len(schemaMap) == 0 {
		return nil
	}
	opts = opts.withDefaults()
	if args == nil {
		args = map[string]any{}
	}
	// Normalize via JSON round-trip with UseNumber so int/float types match strictly.
	raw, err := json.Marshal(args)
	if err != nil {
		return []Issue{{
			Code:      "invalid_arguments",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      "$",
			Message:   fmt.Sprintf("cannot serialize arguments: %v", err),
		}}
	}
	if len(raw) > opts.MaxPayloadBytes {
		return []Issue{{
			Code:      "arguments_too_large",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      "$",
			Message:   fmt.Sprintf("arguments exceed maximum size (%d > %d bytes)", len(raw), opts.MaxPayloadBytes),
		}}
	}
	decoded, err := decodeStrictJSON(raw, opts.MaxDepth)
	if err != nil {
		return []Issue{{
			Code:      "invalid_arguments",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      "$",
			Message:   fmt.Sprintf("invalid arguments structure: %v", err),
		}}
	}
	var issues []Issue
	var unsupported []string
	validateValue("$", schemaMap, decoded, 0, opts.MaxDepth, &issues, &unsupported)
	return issues
}

func decodeStrictJSON(raw []byte, maxDepth int) (any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty JSON input")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, err
	}
	// Reject trailing tokens/garbage instead of silently repairing or ignoring.
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("unexpected trailing data after JSON value")
	}
	if err := checkJSONDepth(val, 0, maxDepth); err != nil {
		return nil, err
	}
	return val, nil
}

func checkJSONDepth(v any, depth, maxDepth int) error {
	if depth > maxDepth {
		return fmt.Errorf("JSON nesting depth exceeds limit %d", maxDepth)
	}
	switch x := v.(type) {
	case map[string]any:
		for _, child := range x {
			if err := checkJSONDepth(child, depth+1, maxDepth); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range x {
			if err := checkJSONDepth(child, depth+1, maxDepth); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateValue(path string, schema map[string]any, val any, depth, maxDepth int, issues *[]Issue, unsupported *[]string) {
	if depth > maxDepth {
		*issues = append(*issues, Issue{
			Code:      "schema_depth_exceeded",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      path,
			Message:   fmt.Sprintf("schema validation depth exceeded limit %d", maxDepth),
		})
		return
	}

	for kw := range schema {
		if !supportedSchemaKeywords[kw] {
			*unsupported = append(*unsupported, kw)
		}
	}

	if val == nil {
		if nullable, _ := schema["nullable"].(bool); nullable {
			return
		}
	}

	// Const check.
	if expected, hasConst := schema["const"]; hasConst {
		if !jsonValuesEqual(val, expected) {
			*issues = append(*issues, Issue{
				Code:      "schema_const_mismatch",
				Severity:  SeverityError,
				Validator: ValidatorNameSchema,
				Path:      path,
				Message:   fmt.Sprintf("value at %s does not match const constraint", path),
			})
		}
	}

	// Enum check.
	if rawEnum, hasEnum := schema["enum"]; hasEnum {
		if enumList, ok := toAnySlice(rawEnum); ok {
			matched := false
			for _, candidate := range enumList {
				if jsonValuesEqual(val, candidate) {
					matched = true
					break
				}
			}
			if !matched {
				*issues = append(*issues, Issue{
					Code:      "schema_enum_mismatch",
					Severity:  SeverityError,
					Validator: ValidatorNameSchema,
					Path:      path,
					Message:   fmt.Sprintf("value at %s is not one of the allowed enum values", path),
				})
			}
		}
	}

	// Type check (supports single string or array of type strings).
	if rawType, hasType := schema["type"]; hasType {
		allowedTypes := extractTypes(rawType)
		if len(allowedTypes) > 0 && !matchesAnyType(val, allowedTypes) {
			*issues = append(*issues, Issue{
				Code:      "schema_type_mismatch",
				Severity:  SeverityError,
				Validator: ValidatorNameSchema,
				Path:      path,
				Message:   fmt.Sprintf("value at %s does not match expected type %s", path, strings.Join(allowedTypes, "|")),
			})
			return
		}
	}

	switch typed := val.(type) {
	case map[string]any:
		validateObject(path, schema, typed, depth, maxDepth, issues, unsupported)
	case []any:
		validateArray(path, schema, typed, depth, maxDepth, issues, unsupported)
	case string:
		validateString(path, schema, typed, issues)
	case json.Number:
		validateNumber(path, schema, typed, issues)
	case float64:
		validateNumber(path, schema, json.Number(fmt.Sprintf("%g", typed)), issues)
	case int:
		validateNumber(path, schema, json.Number(fmt.Sprintf("%d", typed)), issues)
	}
}

func validateObject(path string, schema map[string]any, obj map[string]any, depth, maxDepth int, issues *[]Issue, unsupported *[]string) {
	if rawReq, ok := schema["required"]; ok {
		for _, field := range toStringSlice(rawReq) {
			if _, exists := obj[field]; !exists {
				*issues = append(*issues, Issue{
					Code:      "schema_missing_required",
					Severity:  SeverityError,
					Validator: ValidatorNameSchema,
					Path:      path + "." + field,
					Message:   fmt.Sprintf("missing required field %q", field),
				})
			}
		}
	}

	props, _ := schema["properties"].(map[string]any)
	for key, propVal := range obj {
		childPath := path + "." + key
		if props != nil {
			if propSchema, ok := props[key].(map[string]any); ok {
				validateValue(childPath, propSchema, propVal, depth+1, maxDepth, issues, unsupported)
				continue
			}
		}
		if addl, hasAddl := schema["additionalProperties"]; hasAddl {
			switch a := addl.(type) {
			case bool:
				if !a {
					*issues = append(*issues, Issue{
						Code:      "schema_additional_property",
						Severity:  SeverityError,
						Validator: ValidatorNameSchema,
						Path:      childPath,
						Message:   fmt.Sprintf("unexpected additional property %q", key),
					})
				}
			case map[string]any:
				validateValue(childPath, a, propVal, depth+1, maxDepth, issues, unsupported)
			}
		}
	}
}

func validateArray(path string, schema map[string]any, arr []any, depth, maxDepth int, issues *[]Issue, unsupported *[]string) {
	if minItems, ok := toInt(schema["minItems"]); ok && len(arr) < minItems {
		*issues = append(*issues, Issue{
			Code:      "schema_min_items",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      path,
			Message:   fmt.Sprintf("array at %s has %d items, minimum is %d", path, len(arr), minItems),
		})
	}
	if maxItems, ok := toInt(schema["maxItems"]); ok && len(arr) > maxItems {
		*issues = append(*issues, Issue{
			Code:      "schema_max_items",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      path,
			Message:   fmt.Sprintf("array at %s has %d items, maximum is %d", path, len(arr), maxItems),
		})
	}
	if unique, _ := schema["uniqueItems"].(bool); unique {
		for i := 0; i < len(arr); i++ {
			for j := i + 1; j < len(arr); j++ {
				if jsonValuesEqual(arr[i], arr[j]) {
					*issues = append(*issues, Issue{
						Code:      "schema_unique_items",
						Severity:  SeverityError,
						Validator: ValidatorNameSchema,
						Path:      fmt.Sprintf("%s[%d]", path, j),
						Message:   fmt.Sprintf("duplicate item at %s[%d]", path, j),
					})
					break
				}
			}
		}
	}
	if itemSchema, ok := schema["items"].(map[string]any); ok {
		for i, item := range arr {
			validateValue(fmt.Sprintf("%s[%d]", path, i), itemSchema, item, depth+1, maxDepth, issues, unsupported)
		}
	}
}

func validateString(path string, schema map[string]any, s string, issues *[]Issue) {
	n := utf8.RuneCountInString(s)
	if minLen, ok := toInt(schema["minLength"]); ok && n < minLen {
		*issues = append(*issues, Issue{
			Code:      "schema_min_length",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      path,
			Message:   fmt.Sprintf("string at %s has length %d, minimum is %d", path, n, minLen),
		})
	}
	if maxLen, ok := toInt(schema["maxLength"]); ok && n > maxLen {
		*issues = append(*issues, Issue{
			Code:      "schema_max_length",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      path,
			Message:   fmt.Sprintf("string at %s has length %d, maximum is %d", path, n, maxLen),
		})
	}
}

func validateNumber(path string, schema map[string]any, num json.Number, issues *[]Issue) {
	f, err := num.Float64()
	if err != nil {
		return
	}
	if minVal, ok := toFloat(schema["minimum"]); ok && f < minVal {
		*issues = append(*issues, Issue{
			Code:      "schema_minimum",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      path,
			Message:   fmt.Sprintf("number at %s (%v) is less than minimum %v", path, f, minVal),
		})
	}
	if maxVal, ok := toFloat(schema["maximum"]); ok && f > maxVal {
		*issues = append(*issues, Issue{
			Code:      "schema_maximum",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      path,
			Message:   fmt.Sprintf("number at %s (%v) exceeds maximum %v", path, f, maxVal),
		})
	}
	if exMin, ok := toFloat(schema["exclusiveMinimum"]); ok && f <= exMin {
		*issues = append(*issues, Issue{
			Code:      "schema_exclusive_minimum",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      path,
			Message:   fmt.Sprintf("number at %s (%v) must be strictly greater than %v", path, f, exMin),
		})
	}
	if exMax, ok := toFloat(schema["exclusiveMaximum"]); ok && f >= exMax {
		*issues = append(*issues, Issue{
			Code:      "schema_exclusive_maximum",
			Severity:  SeverityError,
			Validator: ValidatorNameSchema,
			Path:      path,
			Message:   fmt.Sprintf("number at %s (%v) must be strictly less than %v", path, f, exMax),
		})
	}
}

func extractTypes(raw any) []string {
	switch t := raw.(type) {
	case string:
		if t != "" {
			return []string{t}
		}
	case []any:
		var out []string
		for _, item := range t {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return t
	}
	return nil
}

func matchesAnyType(val any, allowed []string) bool {
	for _, t := range allowed {
		if matchesType(val, t) {
			return true
		}
	}
	return false
}

func matchesType(val any, expected string) bool {
	switch expected {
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
		switch val.(type) {
		case json.Number, float64, float32, int, int64:
			return true
		}
		return false
	case "integer":
		switch x := val.(type) {
		case json.Number:
			if _, err := x.Int64(); err == nil {
				return true
			}
			f, err := x.Float64()
			return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f
		case int, int64:
			return true
		case float64:
			return !math.IsNaN(x) && !math.IsInf(x, 0) && math.Trunc(x) == x
		}
		return false
	default:
		return false
	}
}

func jsonValuesEqual(a, b any) bool {
	if fa, oka := toFloat(a); oka {
		if fb, okb := toFloat(b); okb {
			return fa == fb
		}
	}
	ab, erra := json.Marshal(a)
	bb, errb := json.Marshal(b)
	if erra != nil || errb != nil {
		return false
	}
	return bytes.Equal(ab, bb)
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	default:
		return 0, false
	}
}

func toInt(v any) (int, bool) {
	f, ok := toFloat(v)
	if !ok || math.Trunc(f) != f {
		return 0, false
	}
	return int(f), true
}

func toStringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func toAnySlice(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out, true
	default:
		return nil, false
	}
}

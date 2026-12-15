package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
)

const TransformCapabilityID = "lma.transform.rows.v1"

const transformInputSchema = `{"type":"object","required":["op"],"additionalProperties":false,"properties":{"op":{"type":"string","enum":["project","filter","join"]},"input":{"type":"string","maxLength":128},"left":{"type":"string","maxLength":128},"right":{"type":"string","maxLength":128},"path":{"type":"string","maxLength":128},"left_path":{"type":"string","maxLength":128},"right_path":{"type":"string","maxLength":128},"fields":{"type":"array","items":{"type":"string","maxLength":64},"maxItems":16},"field":{"type":"string","maxLength":64},"equals":{},"left_key":{"type":"string","maxLength":64},"right_key":{"type":"string","maxLength":64},"limit":{"type":"integer","minimum":1,"maximum":128}}}`

var transformField = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// RegisterTransform exposes deterministic JSON row operations through the same
// authorized, budgeted workflow capability gateway used by all tool tasks.
func RegisterTransform(registry *Registry) error {
	return registry.Register(Descriptor{
		ID: TransformCapabilityID, Version: "1", Name: "Transform workflow JSON rows",
		Description:  "Project fields, filter rows by scalar equality, or join two immutable workflow inputs. Inputs are named task references; results are bounded and include provenance.",
		InputSchema:  json.RawMessage(transformInputSchema),
		OutputSchema: json.RawMessage(`{"type":"object","required":["rows","provenance"],"properties":{"rows":{"type":"array"},"provenance":{"type":"array"}}}`),
		EffectClass:  workflow.EffectPure, Locality: LocalityServer,
		IdempotencySupport: IdempotencyKeyed, DefaultTimeout: 5 * time.Second,
		MaxTimeout: 5 * time.Second, MaxOutputBytes: DefaultMaxOutputBytes,
	}, HandlerFunc(transformRows))
}

func transformRows(ctx context.Context, _ reliability.AuthContext, _ Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
	op, _ := args["op"].(string)
	limit := 128
	if n, ok := args["limit"].(float64); ok {
		if math.Trunc(n) != n {
			return "", nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "limit must be an integer")
		}
		limit = int(n)
	}
	if limit < 1 || limit > 128 {
		return "", nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "limit must be 1..128")
	}
	rows := make([]map[string]any, 0)
	var names []string
	read := func(name, path string) ([]map[string]any, error) {
		if name == "" || len(name) > workflow.DefaultMaxIDLength {
			return nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "input name is required")
		}
		data, ok := req.Inputs[name]
		if !ok {
			return nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "named accepted input is unavailable")
		}
		if len(data) > DefaultMaxOutputBytes {
			return nil, workflow.NewError(workflow.ErrCodePayloadTooLarge, "transform input exceeds 64 KiB")
		}
		var value any
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			return nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "transform input must be JSON")
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			return nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "transform input must contain one JSON value")
		}
		if path != "" {
			parts := strings.Split(path, ".")
			if len(parts) > 4 {
				return nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "input path is too deep")
			}
			for _, part := range parts {
				if !transformField.MatchString(part) {
					return nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "invalid input path")
				}
				object, ok := value.(map[string]any)
				if !ok {
					return nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "input path is unavailable")
				}
				value, ok = object[part]
				if !ok {
					return nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "input path is unavailable")
				}
			}
		}
		array, ok := value.([]any)
		if !ok || len(array) > 128 {
			return nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "input must contain at most 128 rows")
		}
		out := make([]map[string]any, 0, len(array))
		for _, entry := range array {
			object, ok := entry.(map[string]any)
			if !ok {
				return nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "input rows must be objects")
			}
			out = append(out, object)
		}
		names = append(names, name)
		return out, nil
	}
	switch op {
	case "project", "filter":
		name, _ := args["input"].(string)
		path, _ := args["path"].(string)
		input, err := read(name, path)
		if err != nil {
			return "", nil, err
		}
		if op == "project" {
			fields, ok := args["fields"].([]any)
			if !ok || len(fields) == 0 || len(fields) > 16 {
				return "", nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "project requires 1..16 fields")
			}
			selected := make([]string, 0, len(fields))
			seen := map[string]bool{}
			for _, raw := range fields {
				field, ok := raw.(string)
				if !ok || !transformField.MatchString(field) || seen[field] {
					return "", nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "invalid or duplicate field")
				}
				seen[field] = true
				selected = append(selected, field)
			}
			for _, row := range input {
				if err := ctx.Err(); err != nil {
					return "", nil, err
				}
				projected := map[string]any{}
				for _, field := range selected {
					if value, ok := row[field]; ok {
						projected[field] = value
					}
				}
				rows = append(rows, projected)
				if len(rows) >= limit {
					break
				}
			}
		} else {
			field, _ := args["field"].(string)
			_, hasEquals := args["equals"]
			if !transformField.MatchString(field) || !hasEquals || !scalar(args["equals"]) {
				return "", nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "filter requires a field and scalar equals value")
			}
			match, _ := json.Marshal(args["equals"])
			for _, row := range input {
				if err := ctx.Err(); err != nil {
					return "", nil, err
				}
				value, ok := row[field]
				if !ok {
					continue
				}
				encoded, _ := json.Marshal(value)
				if bytes.Equal(encoded, match) {
					rows = append(rows, row)
					if len(rows) >= limit {
						break
					}
				}
			}
		}
	case "join":
		leftName, _ := args["left"].(string)
		rightName, _ := args["right"].(string)
		if leftName == rightName {
			return "", nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "join requires two distinct inputs")
		}
		leftPath, _ := args["left_path"].(string)
		rightPath, _ := args["right_path"].(string)
		left, err := read(leftName, leftPath)
		if err != nil {
			return "", nil, err
		}
		right, err := read(rightName, rightPath)
		if err != nil {
			return "", nil, err
		}
		leftKey, _ := args["left_key"].(string)
		rightKey, _ := args["right_key"].(string)
		if !transformField.MatchString(leftKey) || !transformField.MatchString(rightKey) {
			return "", nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "join keys are required")
		}
		for _, l := range left {
			if err := ctx.Err(); err != nil {
				return "", nil, err
			}
			key, ok := l[leftKey]
			if !ok || !scalar(key) {
				continue
			}
			encoded, _ := json.Marshal(key)
			matches := 0
			for _, r := range right {
				other, ok := r[rightKey]
				if !ok || !scalar(other) {
					continue
				}
				comparison, _ := json.Marshal(other)
				if bytes.Equal(encoded, comparison) {
					matches++
					if matches > 16 {
						return "", nil, workflow.NewError(workflow.ErrCodePayloadTooLarge, "join fan-out exceeds 16 matches per row")
					}
					if len(rows) < limit {
						rows = append(rows, map[string]any{"left": l, "right": r})
					}
				}
			}
		}
	default:
		return "", nil, workflow.NewError(workflow.ErrCodeInvalidArguments, "unknown transform operation")
	}
	sort.Strings(names)
	provenance := make([]map[string]string, 0, len(names))
	for _, name := range names {
		provenance = append(provenance, map[string]string{"input": name, "sha256": workflow.ComputeBytesHash(req.Inputs[name])})
	}
	result, err := json.Marshal(map[string]any{"rows": rows, "provenance": provenance})
	if err != nil {
		return "", nil, fmt.Errorf("encode transform: %w", err)
	}
	if len(result) > DefaultMaxOutputBytes {
		return "", nil, workflow.NewError(workflow.ErrCodePayloadTooLarge, "transform output exceeds 64 KiB")
	}
	return "application/json", result, nil
}

func scalar(value any) bool {
	switch value.(type) {
	case nil, string, bool, float64, json.Number:
		return true
	default:
		return false
	}
}

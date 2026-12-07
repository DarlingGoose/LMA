package replan

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/DarlingGoose/lma/internal/workflow"
)

const maxConditionDepth = 8

// ConditionOp is a small, fixed declarative predicate operator evaluated over
// typed accepted upstream JSON outputs. No arbitrary expressions or eval exist.
type ConditionOp string

const (
	OpEq        ConditionOp = "eq"
	OpNe        ConditionOp = "ne"
	OpGt        ConditionOp = "gt"
	OpLt        ConditionOp = "lt"
	OpGte       ConditionOp = "gte"
	OpLte       ConditionOp = "lte"
	OpExists    ConditionOp = "exists"
	OpNotExists ConditionOp = "not_exists"
	OpContains  ConditionOp = "contains"
	OpIn        ConditionOp = "in"
	OpAll       ConditionOp = "all"
	OpAny       ConditionOp = "any"
	OpNot       ConditionOp = "not"
)

func (op ConditionOp) Valid() bool {
	switch op {
	case OpEq, OpNe, OpGt, OpLt, OpGte, OpLte, OpExists, OpNotExists, OpContains, OpIn, OpAll, OpAny, OpNot:
		return true
	default:
		return false
	}
}

// ConditionExpr is a declarative, bounded boolean predicate over accepted task outputs.
type ConditionExpr struct {
	Op       ConditionOp     `json:"op"`
	Input    string          `json:"input,omitempty"`    // key in acceptedOutputs
	Path     string          `json:"path,omitempty"`     // dot-separated JSON field path
	Value    json.RawMessage `json:"value,omitempty"`    // literal JSON comparison target
	Children []ConditionExpr `json:"children,omitempty"` // for all / any / not
}

// EvaluateCondition evaluates cond deterministically against acceptedOutputs.
// Unknown operators, malformed JSON, or excessive nesting fail closed.
func EvaluateCondition(cond ConditionExpr, acceptedOutputs map[string][]byte) (bool, error) {
	return evalCondition(cond, acceptedOutputs, 0)
}

func evalCondition(cond ConditionExpr, acceptedOutputs map[string][]byte, depth int) (bool, error) {
	if depth > maxConditionDepth {
		return false, workflow.NewError(workflow.ErrCodeInvalidContract, "condition nesting exceeds maximum depth")
	}
	if !cond.Op.Valid() {
		return false, workflow.FieldError(workflow.ErrCodeInvalidContract, "condition.op", fmt.Sprintf("unknown condition operator %q", cond.Op))
	}

	switch cond.Op {
	case OpAll:
		if len(cond.Children) == 0 {
			return false, workflow.NewError(workflow.ErrCodeInvalidContract, "all condition requires at least one child")
		}
		for _, ch := range cond.Children {
			ok, err := evalCondition(ch, acceptedOutputs, depth+1)
			if err != nil {
				return false, err
			}
			if !ok {
				return false, nil
			}
		}
		return true, nil

	case OpAny:
		if len(cond.Children) == 0 {
			return false, workflow.NewError(workflow.ErrCodeInvalidContract, "any condition requires at least one child")
		}
		for _, ch := range cond.Children {
			ok, err := evalCondition(ch, acceptedOutputs, depth+1)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
		}
		return false, nil

	case OpNot:
		if len(cond.Children) != 1 {
			return false, workflow.NewError(workflow.ErrCodeInvalidContract, "not condition requires exactly one child")
		}
		ok, err := evalCondition(cond.Children[0], acceptedOutputs, depth+1)
		if err != nil {
			return false, err
		}
		return !ok, nil
	}

	raw, ok := acceptedOutputs[cond.Input]
	if !ok {
		if cond.Op == OpNotExists {
			return true, nil
		}
		if cond.Op == OpExists {
			return false, nil
		}
		return false, workflow.NewError(workflow.ErrCodeMalformedRef, fmt.Sprintf("condition references unavailable accepted input %q", cond.Input))
	}

	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false, workflow.WrapError(workflow.ErrCodeValidationFailed, fmt.Sprintf("accepted input %q is not valid JSON", cond.Input), err)
	}

	actual, found := lookupJSONPath(doc, cond.Path)
	switch cond.Op {
	case OpExists:
		return found && actual != nil, nil
	case OpNotExists:
		return !found || actual == nil, nil
	}
	if !found {
		return false, nil
	}

	var target any
	if err := json.Unmarshal(cond.Value, &target); err != nil {
		return false, workflow.WrapError(workflow.ErrCodeInvalidContract, "condition value must be valid JSON", err)
	}

	switch cond.Op {
	case OpEq:
		return reflect.DeepEqual(actual, target), nil
	case OpNe:
		return !reflect.DeepEqual(actual, target), nil
	case OpGt, OpLt, OpGte, OpLte:
		af, aok := toFloat(actual)
		tf, tok := toFloat(target)
		if !aok || !tok {
			return false, workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("numeric comparison %q requires numeric operands", cond.Op))
		}
		switch cond.Op {
		case OpGt:
			return af > tf, nil
		case OpLt:
			return af < tf, nil
		case OpGte:
			return af >= tf, nil
		case OpLte:
			return af <= tf, nil
		}
	case OpContains:
		if as, ok := actual.(string); ok {
			ts, tok := target.(string)
			if !tok {
				return false, workflow.NewError(workflow.ErrCodeInvalidContract, "contains on string requires string target")
			}
			return strings.Contains(as, ts), nil
		}
		if arr, ok := actual.([]any); ok {
			for _, item := range arr {
				if reflect.DeepEqual(item, target) {
					return true, nil
				}
			}
			return false, nil
		}
		return false, nil
	case OpIn:
		arr, ok := target.([]any)
		if !ok {
			return false, workflow.NewError(workflow.ErrCodeInvalidContract, "in operator requires JSON array target")
		}
		for _, item := range arr {
			if reflect.DeepEqual(actual, item) {
				return true, nil
			}
		}
		return false, nil
	}
	return false, workflow.NewError(workflow.ErrCodeInvalidContract, "unsupported condition operator")
}

func lookupJSONPath(doc any, path string) (any, bool) {
	if strings.TrimSpace(path) == "" {
		return doc, true
	}
	parts := strings.Split(path, ".")
	curr := doc
	for _, p := range parts {
		m, ok := curr.(map[string]any)
		if !ok {
			return nil, false
		}
		val, exists := m[p]
		if !exists {
			return nil, false
		}
		curr = val
	}
	return curr, true
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

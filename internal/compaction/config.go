package compaction

import (
	"fmt"
	"strconv"
	"strings"
)

// ResolvePolicy applies increasingly specific overrides. A zero-valued field
// inherits its parent; the request's allocated and advertised limits are set
// by the runtime after resolution.
func ResolvePolicy(base Policy, overrides ...*Policy) Policy {
	for _, next := range overrides {
		if next == nil {
			continue
		}
		if next.StrategyName != "" {
			base.StrategyName = next.StrategyName
		}
		if next.EffectiveWindow > 0 {
			base.EffectiveWindow = next.EffectiveWindow
		}
		if next.HighWatermark != 0 {
			base.HighWatermark = next.HighWatermark
		}
		if next.LowWatermark != 0 {
			base.LowWatermark = next.LowWatermark
		}
		if next.SafetyMargin != 0 {
			base.SafetyMargin = next.SafetyMargin
		}
		if next.OutputReservation != 0 {
			base.OutputReservation = next.OutputReservation
		}
		if next.MessageOverhead != 0 {
			base.MessageOverhead = next.MessageOverhead
		}
		if next.Extractive != (ExtractiveOptions{}) {
			base.Extractive = next.Extractive
		}
		if next.Summary != (SummaryOptions{}) {
			base.Summary = next.Summary
		}
		if next.Retrieval.Mode != "" || next.Retrieval.MaxPassages != 0 || next.Retrieval.VectorWeight != 0 || next.Retrieval.Filter != (RetrievalFilter{}) {
			base.Retrieval = next.Retrieval
		}
		if next.Adaptive.Preferred != "" || next.Adaptive.Workload != "" || next.Adaptive.InferenceBudget != 0 || next.Adaptive.AllowInference || len(next.Adaptive.MeasuredPerformance) > 0 || len(next.Adaptive.ModelCapabilities) > 0 {
			base.Adaptive = next.Adaptive
		}
		if next.AllowAdditionalInference != nil {
			base.AllowAdditionalInference = next.AllowAdditionalInference
		}
	}
	return base
}

// RecommendStrategy uses the effective window and model parameter count as
// hints. Every strategy remains selectable regardless of model size.
func RecommendStrategy(effectiveWindow int, parameterSize string) string {
	parameters := parseParameterBillions(parameterSize)
	if parameters == 0 {
		parts := strings.Split(parameterSize, ":")
		if len(parts) > 1 {
			parameters = parseParameterBillions(parts[len(parts)-1])
		}
	}
	switch {
	case effectiveWindow > 0 && effectiveWindow <= 2048:
		return "sliding_window"
	case effectiveWindow > 0 && effectiveWindow <= 4096:
		if parameters > 0 && parameters <= 3 {
			return "structured"
		}
		return "extractive"
	case effectiveWindow > 0 && effectiveWindow <= 8192:
		return "extractive"
	case effectiveWindow > 0 && effectiveWindow <= 32768:
		return "retrieval"
	default:
		return "adaptive"
	}
}

func parseParameterBillions(value string) float64 {
	s := strings.ToLower(strings.TrimSpace(value))
	s = strings.ReplaceAll(s, " ", "")
	if s == "" {
		return 0
	}
	multiplier := 1.0
	if strings.HasSuffix(s, "m") {
		multiplier = .001
		s = strings.TrimSuffix(s, "m")
	} else {
		s = strings.TrimSuffix(s, "b")
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n * multiplier
}

// ValidatePolicy rejects unsupported settings before they are persisted or used.
func ValidatePolicy(p Policy) error {
	if p.StrategyName != "" && p.StrategyName != "automatic" {
		if _, ok := DefaultStrategies.Get(p.StrategyName); !ok {
			return fmt.Errorf("unknown compaction strategy %q", p.StrategyName)
		}
	}
	if p.EffectiveWindow < 0 || p.OutputReservation < 0 || p.MessageOverhead < 0 {
		return fmt.Errorf("negative context setting")
	}
	if p.HighWatermark < 0 || p.HighWatermark > 1 || p.LowWatermark < 0 || p.LowWatermark > 1 || p.SafetyMargin < 0 || p.SafetyMargin >= 1 {
		return fmt.Errorf("invalid context percentage")
	}
	high, low := p.HighWatermark, p.LowWatermark
	if high == 0 {
		high = .8
	}
	if low == 0 {
		low = .55
	}
	if low >= high {
		return fmt.Errorf("target utilization must be below trigger threshold")
	}
	return nil
}

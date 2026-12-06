package reliability

import (
	"context"
	"math"
	"testing"
)

func TestRunEvaluationCalibrationAndHeldOutSplits(t *testing.T) {
	cal := BuiltinEvalFixtures(EvalSplitCalibration)
	held := BuiltinEvalFixtures(EvalSplitHeldOut)
	if len(cal) < 5 || len(held) < 5 {
		t.Fatalf("expected non-trivial calibration (%d) and held_out (%d) splits", len(cal), len(held))
	}

	pol, _ := PresetPolicy(ModeFast)
	rec, err := RunEvaluation(context.Background(), EvalRunConfig{
		DatasetVersion:     EvalDatasetVersion,
		Split:              EvalSplitHeldOut,
		Policy:             pol,
		ModelTag:           "offline-fixture",
		ModelDigest:        "sha256:oracle",
		IncludeRawBaseline: true,
	}, held, nil, nil)
	if err != nil {
		t.Fatalf("RunEvaluation error: %v", err)
	}
	if rec.RawMetrics == nil {
		t.Fatalf("expected RawMetrics baseline when IncludeRawBaseline=true")
	}
	if rec.ManagedMetrics.SampleCount != len(held) {
		t.Fatalf("SampleCount = %d, want %d", rec.ManagedMetrics.SampleCount, len(held))
	}
	if rec.ManagedMetrics.FalseAcceptCount != 0 || rec.ManagedMetrics.FalseRejectCount != 0 {
		t.Fatalf("expected 0 false accepts/rejects on deterministic oracle held_out fixtures, got FA=%d FR=%d cases=%+v",
			rec.ManagedMetrics.FalseAcceptCount, rec.ManagedMetrics.FalseRejectCount, rec.Cases)
	}
	// Raw baseline accepts unverified fixtures, so raw false accepts > managed false accepts.
	if rec.RawMetrics.FalseAcceptCount <= rec.ManagedMetrics.FalseAcceptCount {
		t.Fatalf("expected raw baseline to have more false accepts than managed fast mode: raw=%d managed=%d",
			rec.RawMetrics.FalseAcceptCount, rec.ManagedMetrics.FalseAcceptCount)
	}
}

func TestRunEvaluationEmptySampleAndCancellation(t *testing.T) {
	pol, _ := PresetPolicy(ModeFast)
	rec, err := RunEvaluation(context.Background(), EvalRunConfig{Policy: pol}, nil, nil, nil)
	if err != nil {
		t.Fatalf("empty fixtures unexpected error: %v", err)
	}
	if rec.ManagedMetrics.SampleCount != 0 || math.IsNaN(rec.ManagedMetrics.FalseAcceptRate) || math.IsNaN(rec.ManagedMetrics.AvgLatencyMS) {
		t.Fatalf("unexpected metrics for empty sample: %+v", rec.ManagedMetrics)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = RunEvaluation(ctx, EvalRunConfig{Policy: pol}, BuiltinEvalFixtures(EvalSplitCalibration), nil, nil)
	if CodeOf(err) != ErrCodeCanceled {
		t.Fatalf("expected ErrCodeCanceled on canceled evaluation, got %v", err)
	}
}

func TestMetricsObserverPrivacySafeBoundedLabels(t *testing.T) {
	obs := NewMetricsObserver()
	reg := NewRegistry()
	_ = reg.RegisterBuiltinDeterministicValidators(SchemaOptions{})
	customName, _ := reg.RegisterApplicationValidator("jpn-learning", &mockValidator{
		name:          "kanji_secret_validator",
		deterministic: true,
		fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
			return CheckResult{Status: StatusPassed}, nil
		},
	})

	engine, _ := NewEngine(reg, WithObserver(obs))
	pol, _ := PresetPolicy(ModeFast)
	pol.RequiredValidators = []string{ValidatorNameCitation, customName}

	_, err := engine.Evaluate(context.Background(), pol, Input{
		TurnID:   "priv-1",
		Prompt:   "PRIVATE_PROMPT_DO_NOT_LOG",
		Response: "PRIVATE_RESPONSE_DO_NOT_LOG",
	})
	if err != nil {
		t.Fatalf("Evaluate error: %v", err)
	}

	snap := obs.Snapshot()
	if snap.EvaluationsByModeOutcome["fast:accepted"] != 1 {
		t.Fatalf("expected fast:accepted=1, got %+v", snap.EvaluationsByModeOutcome)
	}
	if snap.ChecksByValidatorStatus["citation:passed"] != 1 {
		t.Fatalf("expected citation:passed=1, got %+v", snap.ChecksByValidatorStatus)
	}
	// Application-specific validator names are collapsed into bounded "custom" label.
	if snap.ChecksByValidatorStatus["custom:passed"] != 1 {
		t.Fatalf("expected custom:passed=1 for bounded label cardinality, got %+v", snap.ChecksByValidatorStatus)
	}
}

package chat

import (
	"sync"

	"github.com/DarlingGoose/lma/internal/datastore"
)

const maxRollingSamples = 20

type SpeedStats struct {
	TurnTokensPerSecond *float64 `json:"turn_tokens_per_second,omitempty"`
	RollingAvgTPS       *float64 `json:"rolling_avg_tps,omitempty"`
	RollingSampleCount  int      `json:"rolling_sample_count"`
}

// SpeedTracker tracks recent completed-turn generation speeds per
// (connectorID, model) without fabricating speeds for interrupted turns or
// missing/zero durations.
type SpeedTracker struct {
	mu      sync.RWMutex
	samples map[string][]float64
}

func NewSpeedTracker() *SpeedTracker {
	return &SpeedTracker{samples: make(map[string][]float64)}
}

func (t *SpeedTracker) key(connectorID, model string) string {
	return connectorID + "\x00" + model
}

// Record records a completed turn's speed if and only if the turn was not
// interrupted and has positive eval_count and eval_duration_ns.
func (t *SpeedTracker) Record(connectorID, model string, usage *datastore.TurnUsage, interrupted bool) SpeedStats {
	var stats SpeedStats
	if !interrupted && usage != nil {
		if tps, ok := usage.TokensPerSecond(); ok {
			v := tps
			stats.TurnTokensPerSecond = &v
			if t != nil && connectorID != "" && model != "" {
				k := t.key(connectorID, model)
				t.mu.Lock()
				list := append(t.samples[k], tps)
				if len(list) > maxRollingSamples {
					list = list[len(list)-maxRollingSamples:]
				}
				t.samples[k] = list
				t.mu.Unlock()
			}
		}
	}
	if t != nil && connectorID != "" && model != "" {
		avg, n := t.RollingAverage(connectorID, model)
		if n > 0 {
			stats.RollingAvgTPS = &avg
			stats.RollingSampleCount = n
		}
	}
	return stats
}

func (t *SpeedTracker) RollingAverage(connectorID, model string) (float64, int) {
	if t == nil || connectorID == "" || model == "" {
		return 0, 0
	}
	k := t.key(connectorID, model)
	t.mu.RLock()
	list := t.samples[k]
	n := len(list)
	if n == 0 {
		t.mu.RUnlock()
		return 0, 0
	}
	var sum float64
	for _, v := range list {
		sum += v
	}
	t.mu.RUnlock()
	return sum / float64(n), n
}

// RecordTPS records an explicit tokens/second sample (e.g. from a quick benchmark)
// so auto-routing immediately uses the measured speed for (connectorID, model).
func (t *SpeedTracker) RecordTPS(connectorID, model string, tps float64) {
	if t == nil || connectorID == "" || model == "" || tps <= 0 {
		return
	}
	k := t.key(connectorID, model)
	t.mu.Lock()
	list := append(t.samples[k], tps)
	if len(list) > maxRollingSamples {
		list = list[len(list)-maxRollingSamples:]
	}
	t.samples[k] = list
	t.mu.Unlock()
}

// SnapshotForConnector returns rolling average TPS keyed by model name for a connector.
func (t *SpeedTracker) SnapshotForConnector(connectorID string) map[string]float64 {
	out := make(map[string]float64)
	if t == nil || connectorID == "" {
		return out
	}
	prefix := connectorID + "\x00"
	t.mu.RLock()
	for k, list := range t.samples {
		if len(list) == 0 || len(k) <= len(prefix) || k[:len(prefix)] != prefix {
			continue
		}
		var sum float64
		for _, v := range list {
			sum += v
		}
		out[k[len(prefix):]] = sum / float64(len(list))
	}
	t.mu.RUnlock()
	return out
}

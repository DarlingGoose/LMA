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

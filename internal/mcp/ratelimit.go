package mcp

import (
	"sync"
	"time"
)

// RateLimiter enforces a bounded per-key sliding-window call limit.
type RateLimiter struct {
	limit  int
	window time.Duration

	mu      sync.Mutex
	buckets map[string][]time.Time
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	if limit <= 0 {
		limit = 60
	}
	if window <= 0 {
		window = time.Minute
	}
	return &RateLimiter{
		limit:   limit,
		window:  window,
		buckets: map[string][]time.Time{},
	}
}

// Allow reports whether key is within its sliding-window rate limit.
// When denied, retryAfter indicates when the oldest active slot expires.
func (rl *RateLimiter) Allow(key string, now time.Time) (allowed bool, retryAfter time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	cutoff := now.Add(-rl.window)
	ts := rl.buckets[key]
	kept := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= rl.limit {
		rl.buckets[key] = kept
		wait := kept[0].Add(rl.window).Sub(now)
		if wait < time.Second {
			wait = time.Second
		}
		return false, wait
	}
	kept = append(kept, now)
	rl.buckets[key] = kept
	return true, 0
}

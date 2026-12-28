package guard

import (
	"sync"
	"time"
)

type bucket struct {
	tokens float64
	last   time.Time
}

// RateLimiter is a per-session token bucket. Capacity is one message; the
// refill interval (the slow-mode cooldown) is chosen from global msg/sec.
type RateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
}

func NewRateLimiter() *RateLimiter {
	return &RateLimiter{buckets: make(map[string]*bucket)}
}

func cooldown(globalRate float64) time.Duration {
	switch {
	case globalRate >= 60:
		return 10 * time.Second
	case globalRate >= 20:
		return 5 * time.Second
	default:
		return 2 * time.Second
	}
}

func (l *RateLimiter) Allow(key string, now time.Time, globalRate float64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: 1, last: now}
		l.buckets[key] = b
	}
	cd := cooldown(globalRate)
	if elapsed := now.Sub(b.last); elapsed > 0 {
		b.tokens += float64(elapsed) / float64(cd)
		if b.tokens > 1 {
			b.tokens = 1
		}
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	// Bound memory on a long-running public box; entries idle for an hour are
	// indistinguishable from new sessions.
	if len(l.buckets) > 100000 {
		cutoff := now.Add(-time.Hour)
		for k, v := range l.buckets {
			if v.last.Before(cutoff) {
				delete(l.buckets, k)
			}
		}
	}
	return true
}

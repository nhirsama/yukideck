package httpx

import (
	"sync"
	"time"
)

const defaultMaxLimiterKeys = 4096

// SlidingWindowLimiter is a thread-safe, memory-bounded in-memory sliding-window rate limiter.
type SlidingWindowLimiter struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
	maxKeys int
	nowFunc func() time.Time
}

// NewSlidingWindowLimiter creates a limiter capped at maxKeys distinct buckets (default 4096).
func NewSlidingWindowLimiter(maxKeys int) *SlidingWindowLimiter {
	if maxKeys <= 0 {
		maxKeys = defaultMaxLimiterKeys
	}
	return &SlidingWindowLimiter{
		buckets: make(map[string][]time.Time),
		maxKeys: maxKeys,
		nowFunc: time.Now,
	}
}

// SetClock overrides the clock used by Allow (for deterministic unit tests).
func (l *SlidingWindowLimiter) SetClock(fn func() time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if fn != nil {
		l.nowFunc = fn
	}
}

// Allow checks whether key has remaining quota (limit events within window) and,
// if so, records the current timestamp and returns true.
func (l *SlidingWindowLimiter) Allow(key string, limit int, window time.Duration) bool {
	if limit <= 0 || window <= 0 {
		return true
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.nowFunc()
	cutoff := now.Add(-window)

	recent := l.buckets[key][:0]
	for _, ts := range l.buckets[key] {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	if len(recent) >= limit {
		l.buckets[key] = recent
		return false
	}

	// Evict stale buckets if map reaches capacity to prevent unbounded memory growth under key-probing.
	if _, exists := l.buckets[key]; !exists && len(l.buckets) >= l.maxKeys {
		for k, list := range l.buckets {
			if len(list) == 0 || !list[len(list)-1].After(cutoff) {
				delete(l.buckets, k)
			}
		}
		// If still full, drop an arbitrary existing bucket to uphold the hard memory cap.
		if len(l.buckets) >= l.maxKeys {
			for k := range l.buckets {
				delete(l.buckets, k)
				break
			}
		}
	}

	l.buckets[key] = append(recent, now)
	return true
}

// Reset removes recorded timestamps for key.
func (l *SlidingWindowLimiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}

package gateway

import (
	"math"
	"sync"
	"time"
)

type bucket struct {
	tokens float64
	last   time.Time
}

type limiter struct {
	mu        sync.Mutex
	rate      RateConfig
	max       int
	buckets   map[string]bucket
	lastSweep time.Time
}

func newLimiter(rate RateConfig, max int) *limiter {
	return &limiter{rate: rate, max: max, buckets: make(map[string]bucket)}
}

// allow uses a bounded per-client token bucket. Full inactive buckets can be
// evicted without granting extra tokens to an active limited client.
func (l *limiter) allow(key string, now time.Time) (bool, int) {
	if l.rate.PerSecond == 0 {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	refillAge := time.Duration(float64(l.rate.Burst) / l.rate.PerSecond * float64(time.Second))
	if refillAge < time.Minute {
		refillAge = time.Minute
	}
	if l.lastSweep.IsZero() || now.Sub(l.lastSweep) >= time.Minute {
		for k, b := range l.buckets {
			if now.Sub(b.last) >= refillAge {
				delete(l.buckets, k)
			}
		}
		l.lastSweep = now
	}
	b, exists := l.buckets[key]
	if !exists {
		if len(l.buckets) >= l.max {
			return false, 60
		}
		b = bucket{tokens: float64(l.rate.Burst), last: now}
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(float64(l.rate.Burst), b.tokens+elapsed*l.rate.PerSecond)
		b.last = now
	}
	ok := b.tokens >= 1
	retry := 0
	if ok {
		b.tokens--
	} else {
		retry = int(math.Ceil((1 - b.tokens) / l.rate.PerSecond))
		if retry < 1 {
			retry = 1
		}
	}
	l.buckets[key] = b
	return ok, retry
}

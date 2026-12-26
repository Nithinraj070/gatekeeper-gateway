package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

type endpoint struct {
	proxy                           *httputil.ReverseProxy
	index                           int
	processed                       atomic.Uint64
	failed                          atomic.Uint64
	target                          *url.URL
	mu                              sync.Mutex
	healthy                         bool
	healthFailures, healthSuccesses int
	threshold                       int
	cooldown                        time.Duration
	failures                        int
	openUntil                       time.Time
	halfOpen                        bool
	generation                      uint64
}

type lease struct {
	endpoint   *endpoint
	generation uint64
	probe      bool
}

type pool struct {
	endpoints []*endpoint
	cursor    atomic.Uint64
}

func (p *pool) choose(now time.Time) (lease, bool) {
	n := len(p.endpoints)
	start := p.cursor.Add(1) - 1
	for i := 0; i < n; i++ {
		ep := p.endpoints[(start+uint64(i))%uint64(n)]
		if l, ok := ep.acquire(now); ok {
			return l, true
		}
	}
	return lease{}, false
}

func (e *endpoint) acquire(now time.Time) (lease, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.healthy {
		return lease{}, false
	}
	probe := false
	if !e.openUntil.IsZero() {
		if now.Before(e.openUntil) || e.halfOpen {
			return lease{}, false
		}
		e.halfOpen = true
		probe = true
	}
	return lease{e, e.generation, probe}, true
}

// finish applies results only to the circuit generation that admitted
// the request. Older in-flight completions cannot close a newer open circuit.
func (l lease) finish(now time.Time, successful, observed bool) {
	e := l.endpoint
	if observed {
		e.processed.Add(1)
		if !successful {
			e.failed.Add(1)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.threshold == 0 || e.generation != l.generation {
		return
	}
	if !observed {
		if l.probe {
			e.halfOpen = false
		}
		return
	}
	if successful {
		e.failures = 0
		if l.probe {
			e.openUntil = time.Time{}
			e.halfOpen = false
			e.generation++
		}
		return
	}
	e.failures++
	if l.probe || e.failures >= e.threshold {
		e.openUntil = now.Add(e.cooldown)
		e.halfOpen = false
		e.generation++
	}
}

func (e *endpoint) available(now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.healthy && (e.openUntil.IsZero() || !now.Before(e.openUntil) && !e.halfOpen)
}

func (e *endpoint) recordHealth(good bool, h HealthConfig) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if good {
		e.healthFailures = 0
		if e.healthSuccesses < h.HealthyAfter {
			e.healthSuccesses++
		}
		if e.healthSuccesses >= h.HealthyAfter {
			e.healthy = true
		}
	} else {
		e.healthSuccesses = 0
		if e.healthFailures < h.UnhealthyAfter {
			e.healthFailures++
		}
		if e.healthFailures >= h.UnhealthyAfter {
			e.healthy = false
		}
	}
}

func (g *Gateway) StartHealthChecks(ctx context.Context) {
	g.healthOnce.Do(func() {
		ctx, cancel := context.WithCancel(ctx)
		g.healthCancel = cancel
		for _, r := range g.routes {
			if r.config.Health == nil {
				continue
			}
			h := *r.config.Health
			for _, ep := range r.pool.endpoints {
				g.healthWG.Add(1)
				go func() {
					defer g.healthWG.Done()
					runHealth(ctx, g.transport, ep, h)
				}()
			}
		}
	})
}

func runHealth(ctx context.Context, transport *http.Transport, e *endpoint, h HealthConfig) {
	interval, _ := time.ParseDuration(h.Interval)
	timeout, _ := time.ParseDuration(h.Timeout)
	c := &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	u := *e.target
	u.Path = h.Path
	u.RawPath = ""
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		good := false
		if err == nil {
			resp, err := c.Do(req)
			if err == nil {
				good = resp.StatusCode >= 200 && resp.StatusCode < 300
				_, _ = io.CopyN(io.Discard, resp.Body, 4096)
				resp.Body.Close()
			}
		}
		if ctx.Err() != nil {
			return
		}
		e.recordHealth(good, h)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

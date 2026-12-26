package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func poolConfig(targets ...string) Config {
	c := configFor("")
	c.Routes[0].Upstreams = targets
	return c
}

func TestRoundRobinAndCircuitBreaker(t *testing.T) {
	var fail atomic.Bool
	var hits atomic.Int32
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if fail.Load() {
			w.WriteHeader(503)
		} else {
			fmt.Fprint(w, "a")
		}
	}))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "b") }))
	defer b.Close()
	c := poolConfig(a.URL, b.URL)
	c.Routes[0].Breaker = &BreakerConfig{FailureThreshold: 1, Cooldown: "1s"}
	g := build(t, c, nil)
	for _, want := range []string{"a", "b", "a", "b"} {
		w := request(g, "GET", "/api", "", nil)
		wantStatus(t, w, 200)
		if w.Body.String() != want {
			t.Fatalf("expected %s got %s", want, w.Body.String())
		}
	}
	fail.Store(true)
	wantStatus(t, request(g, "POST", "/api", "", strings.NewReader("mutate")), 503)
	if hits.Load() != 3 {
		t.Fatal("unexpected retry")
	}
	for i := 0; i < 4; i++ {
		w := request(g, "GET", "/api", "", nil)
		if w.Body.String() != "b" {
			t.Fatal("unhealthy upstream selected")
		}
	}
	if hits.Load() != 3 {
		t.Fatal("open circuit accepted calls")
	}
}
func TestBreakerGenerationAndSingleProbe(t *testing.T) {
	e := &endpoint{healthy: true, threshold: 1, cooldown: time.Second}
	now := time.Unix(1000, 0)
	a, _ := e.acquire(now)
	stale, _ := e.acquire(now)
	a.finish(now, false, true)
	stale.finish(now, true, true)
	if _, ok := e.acquire(now); ok {
		t.Fatal("stale success reset circuit")
	}
	probe, ok := e.acquire(now.Add(time.Second))
	if !ok || !probe.probe {
		t.Fatal("missing half-open probe")
	}
	if _, ok := e.acquire(now.Add(2 * time.Second)); ok {
		t.Fatal("second half-open probe admitted")
	}
	probe.finish(now.Add(time.Second), false, false) // client cancellation releases probe, no penalty
	retry, ok := e.acquire(now.Add(time.Second))
	if !ok {
		t.Fatal("cancelled probe stuck")
	}
	retry.finish(now.Add(time.Second), true, true)
	if _, ok := e.acquire(now.Add(time.Second)); !ok {
		t.Fatal("successful probe did not close circuit")
	}
}
func TestAllUnavailableReturns503(t *testing.T) {
	u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502) }))
	defer u.Close()
	c := configFor(u.URL)
	c.Routes[0].Breaker = &BreakerConfig{FailureThreshold: 1, Cooldown: "10s"}
	g := build(t, c, nil)
	wantStatus(t, request(g, "GET", "/api", "", nil), 502)
	w := request(g, "GET", "/api", "", nil)
	wantStatus(t, w, 503)
	if w.Header().Get("Retry-After") != "1" {
		t.Fatal("missing retry hint")
	}
}
func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition never reached")
}
func TestActiveHealthAndNoRedirectFollow(t *testing.T) {
	var healthy atomic.Bool
	var redirectHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirectHits.Add(1); w.WriteHeader(200) }))
	defer other.Close()
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			if healthy.Load() {
				w.WriteHeader(204)
			} else {
				http.Redirect(w, r, other.URL, 302)
			}
			return
		}
		fmt.Fprint(w, "a")
	}))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(204)
			return
		}
		fmt.Fprint(w, "b")
	}))
	defer b.Close()
	c := poolConfig(a.URL, b.URL)
	c.Routes[0].Health = &HealthConfig{Path: "/health", Interval: "1s", Timeout: "200ms", UnhealthyAfter: 1, HealthyAfter: 1}
	g := build(t, c, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g.StartHealthChecks(ctx)
	waitFor(t, func() bool {
		a := g.routes[0].pool.endpoints[0]
		a.mu.Lock()
		failed := a.healthFailures > 0
		a.mu.Unlock()
		return failed && !a.available(time.Now()) && g.routes[0].pool.endpoints[1].available(time.Now())
	})
	for i := 0; i < 3; i++ {
		if w := request(g, "GET", "/api", "", nil); w.Body.String() != "b" {
			t.Fatal("health exclusion failed")
		}
	}
	if redirectHits.Load() != 0 {
		t.Fatal("health check followed redirect")
	}
	healthy.Store(true)
	waitFor(t, func() bool { return g.routes[0].pool.endpoints[0].available(time.Now()) })
	gotA := false
	for i := 0; i < 3; i++ {
		if request(g, "GET", "/api", "", nil).Body.String() == "a" {
			gotA = true
		}
	}
	if !gotA {
		t.Fatal("healthy upstream was not restored")
	}
}
func TestKeyRotation(t *testing.T) {
	t.Setenv("OLD_KEY", "long-synthetic-old-key")
	t.Setenv("NEW_KEY", "long-synthetic-new-key")
	u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer u.Close()
	c := configFor(u.URL)
	c.Routes[0].APIKeyEnvs = []string{"OLD_KEY", "NEW_KEY"}
	g := build(t, c, nil)
	for _, key := range []string{"long-synthetic-old-key", "long-synthetic-new-key"} {
		wantStatus(t, request(g, "GET", "/api", key, nil), 204)
	}
	wantStatus(t, request(g, "GET", "/api", "not-valid", nil), 401)
}
func TestRouteConcurrencyIsolation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-release; w.WriteHeader(204) }))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer b.Close()
	c := configFor(a.URL)
	c.MaxInFlight = 4
	c.Routes[0].MaxInFlight = 1
	c.Routes[0].Timeout = "5s"
	c.Routes = append(c.Routes, RouteConfig{Name: "other", Prefix: "/other", Upstream: b.URL})
	g := build(t, c, nil)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- request(g, "GET", "/api", "", nil) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("request did not start")
	}
	w := request(g, "GET", "/api", "", nil)
	other := request(g, "GET", "/other", "", nil)
	close(release)
	wantStatus(t, w, 503)
	wantStatus(t, other, 204)
	wantStatus(t, <-done, 204)
}
func TestPoolConfigValidation(t *testing.T) {
	for i, f := range []func(*Config){
		func(c *Config) {
			c.Routes[0].Upstream = "http://example.com"
			c.Routes[0].Upstreams = []string{"http://example.com"}
		},
		func(c *Config) {
			c.Routes[0].Upstream = ""
			c.Routes[0].Upstreams = []string{"http://example.com", "http://example.com"}
		},
		func(c *Config) { c.Routes[0].Health = &HealthConfig{Path: "/health", Interval: "1ms"} },
		func(c *Config) { c.Routes[0].Breaker = &BreakerConfig{FailureThreshold: -1} },
		func(c *Config) { c.Routes[0].APIKeyEnv = "OLD_KEY"; c.Routes[0].APIKeyEnvs = []string{"NEW_KEY"} },
		func(c *Config) { c.Routes[0].MaxInFlight = 100 },
		func(c *Config) { c.TLS = &TLSConfig{CertFile: "certificate.pem"} },
	} {
		c := configFor("http://127.0.0.1:1")
		f(&c)
		if err := c.Validate(); err == nil {
			t.Fatalf("invalid config %d accepted", i)
		}
	}
}

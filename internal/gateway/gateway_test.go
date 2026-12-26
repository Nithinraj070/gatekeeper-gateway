package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testKey = "unit-test-key-not-for-deployment"

func configFor(upstream string) Config {
	return Config{Routes: []RouteConfig{{Name: "api", Prefix: "/api", Upstream: upstream, StripPrefix: true, Timeout: "1s"}}}
}

func build(t *testing.T, c Config, log *slog.Logger) *Gateway {
	t.Helper()
	g, err := New(c, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	return g
}
func request(g *Gateway, method, target, key string, body io.Reader) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, body)
	if key != "" {
		r.Header.Set("X-Api-Key", key)
	}
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w
}
func wantStatus(t *testing.T, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("wanted %d, got %d: %s", code, w.Code, w.Body.String())
	}
}
func TestForwardAndProtectHeaders(t *testing.T) {
	t.Setenv("GATEKEEPER_TEST_KEY", testKey)
	const confidential = "sensitive-query-value"
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	type observed struct{ Path, Query, APIKey, XFF, Forwarded, Host, RequestID, RealIP, Authorization string }
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Api-Key", "must-not-return")
		json.NewEncoder(w).Encode(observed{r.URL.Path, r.URL.RawQuery, r.Header.Get("X-Api-Key"), r.Header.Get("X-Forwarded-For"), r.Header.Get("Forwarded"), r.Host, r.Header.Get("X-Request-ID"), r.Header.Get("X-Real-IP"), r.Header.Get("Authorization")})
	}))
	defer up.Close()
	c := configFor(up.URL + "/v1")
	c.Routes[0].APIKeyEnv = "GATEKEEPER_TEST_KEY"
	g := build(t, c, logger)
	r := httptest.NewRequest("GET", "/api/list?secret="+confidential, nil)
	r.RemoteAddr = "192.0.2.10:9999"
	r.Header.Set("X-Api-Key", testKey)
	r.Header.Set("X-Forwarded-For", "198.51.100.6")
	r.Header.Set("Forwarded", "for=198.51.100.6")
	r.Header.Set("X-Real-IP", "198.51.100.6")
	r.Header.Set("X-Forwarded-User", "spoofed")
	r.Header.Set("X-Request-ID", "attacker-controlled")
	r.Header.Set("Authorization", "Bearer app-only")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	wantStatus(t, w, 200)
	var got observed
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Path != "/v1/list" || got.Query != "secret="+confidential || got.APIKey != "" || got.XFF != "192.0.2.10" || got.Forwarded != "" || got.RealIP != "" || got.Authorization != "Bearer app-only" || got.Host != strings.TrimPrefix(up.URL, "http://") || got.RequestID == "" || got.RequestID == "attacker-controlled" || got.RequestID != w.Header().Get("X-Request-ID") || len(w.Header().Values("X-Request-ID")) != 1 || w.Header().Get("X-Api-Key") != "" {
		t.Fatalf("unexpected forwarding: %+v response headers: %v", got, w.Header())
	}
	for _, secret := range []string{confidential, testKey, "Bearer app-only", "attacker-controlled"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("sensitive data leaked in logs")
		}
	}
}
func TestAuthentication(t *testing.T) {
	t.Setenv("GATEKEEPER_TEST_KEY", testKey)
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(204) }))
	defer up.Close()
	c := configFor(up.URL)
	c.Routes[0].APIKeyEnv = "GATEKEEPER_TEST_KEY"
	g := build(t, c, nil)
	wantStatus(t, request(g, "GET", "/api", "", nil), 401)
	wantStatus(t, request(g, "GET", "/api", "wrong", nil), 401)
	r := httptest.NewRequest("GET", "/api", nil)
	r.Header.Add("X-Api-Key", testKey)
	r.Header.Add("X-Api-Key", "another")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	wantStatus(t, w, 401)
	wantStatus(t, request(g, "GET", "/api", testKey, nil), 204)
	if hits.Load() != 1 {
		t.Fatal("authentication bypass")
	}
}
func TestRouting(t *testing.T) {
	makeUp := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, name+":"+r.URL.Path) }))
	}
	a, b := makeUp("general"), makeUp("special")
	defer a.Close()
	defer b.Close()
	c := configFor(a.URL)
	c.Routes = append(c.Routes, RouteConfig{Name: "special", Prefix: "/api/private", Upstream: b.URL})
	g := build(t, c, nil)
	tests := []struct {
		target string
		code   int
		body   string
	}{
		{"/api", 200, "general:/"},
		{"/api/", 200, "general:/"},
		{"/api/private", 200, "special:/api/private"},
		{"/api/private2", 200, "general:/private2"},
		{"/apix", 404, ""},
		{"/api//private", 400, ""},
		{"/api/../private", 400, ""},
		{"/api/%2e%2e/private", 400, ""},
		{"/api%2fprivate", 400, ""},
		{"/api/%252F", 400, ""},
		{"/api/private;matrix", 400, ""},
		{"/api?x=%zz", 400, ""},
		{"http://example.com/api", 400, ""},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			w := request(g, "GET", tt.target, "", nil)
			wantStatus(t, w, tt.code)
			if tt.body != "" && w.Body.String() != tt.body {
				t.Fatalf("got %s", w.Body.String())
			}
		})
	}
}
func TestRateLimitAndMethod(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer up.Close()
	c := configFor(up.URL)
	c.Routes[0].Rate = RateConfig{0.01, 2}
	c.Routes[0].Methods = []string{"GET"}
	g := build(t, c, nil)
	w := request(g, "POST", "/api", "", nil)
	wantStatus(t, w, 405)
	if w.Header().Get("Allow") != "GET" {
		t.Fatal("missing Allow")
	}
	for i := 0; i < 2; i++ {
		wantStatus(t, request(g, "GET", "/api", "", nil), 204)
	}
	w = request(g, "GET", "/api", "", nil)
	wantStatus(t, w, 429)
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("missing retry")
	}
	r := httptest.NewRequest("GET", "/api", nil)
	r.RemoteAddr = "192.0.2.42:123"
	w = httptest.NewRecorder()
	g.ServeHTTP(w, r)
	wantStatus(t, w, 204)
}
func TestBodyLimitDoesNotReachUpstream(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); io.Copy(w, r.Body) }))
	defer up.Close()
	c := configFor(up.URL)
	c.MaxBodyBytes = 4
	g := build(t, c, nil)
	w := request(g, "POST", "/api", "", strings.NewReader("1234"))
	wantStatus(t, w, 200)
	if w.Body.String() != "1234" {
		t.Fatal("body changed")
	}
	wantStatus(t, request(g, "POST", "/api", "", strings.NewReader("12345")), 413)
	// Reader without a known size exercises the streamed input limit.
	wantStatus(t, request(g, "POST", "/api", "", io.LimitReader(strings.NewReader("12345"), 5)), 413)
	if hits.Load() != 1 {
		t.Fatal("oversized body was forwarded")
	}
}
func TestTimeoutAndBadGateway(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	c := configFor(up.URL)
	c.Routes[0].Timeout = "100ms"
	g := build(t, c, nil)
	wantStatus(t, request(g, "GET", "/api", "", nil), 504)
	up.Close()
	wantStatus(t, request(g, "GET", "/api", "", nil), 502)
}
func TestInFlightLimit(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-release
		w.WriteHeader(204)
	}))
	defer up.Close()
	c := configFor(up.URL)
	c.MaxInFlight = 1
	c.Routes[0].Timeout = "5s"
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
	close(release)
	wantStatus(t, w, 503)
	wantStatus(t, <-done, 204)
}
func TestMetricsAndHealth(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer up.Close()
	g := build(t, configFor(up.URL), nil)
	wantStatus(t, request(g, "GET", "/api", "", nil), 204)
	wantStatus(t, request(g, "GET", "/missing", "", nil), 404)
	w := httptest.NewRecorder()
	g.AdminHandler().ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:9090/metrics", nil))
	wantStatus(t, w, 200)
	for _, line := range []string{`gatekeeper_requests_total{route="api"} 1`, `gatekeeper_requests_total{route="_unmatched"} 1`, `gatekeeper_responses_total{route="_unmatched",class="4xx"} 1`} {
		if !strings.Contains(w.Body.String(), line) {
			t.Fatalf("missing metric %s", line)
		}
	}
	w = httptest.NewRecorder()
	g.AdminHandler().ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:9090/healthz", nil))
	wantStatus(t, w, 200)
	wantStatus(t, request(g, "GET", "/metrics", "", nil), 404)
}
func TestConfigRejectsInvalid(t *testing.T) {
	t.Setenv("GATEKEEPER_MISSING", "")
	tests := []func(*Config){
		func(c *Config) { c.AdminListen = "0.0.0.0:9090" },
		func(c *Config) { c.Routes = append(c.Routes, c.Routes[0]) },
		func(c *Config) { c.Routes[0].Upstream = "file:///etc/passwd" },
		func(c *Config) { c.Routes[0].Upstream = "http://user:pass@example.com" },
		func(c *Config) { c.Routes[0].Upstream = "http://example.com/?q=2" },
		func(c *Config) { c.Routes[0].Prefix = "/api/.." },
		func(c *Config) { c.Routes[0].Timeout = "0s" },
		func(c *Config) { c.Routes[0].Methods = []string{"CONNECT"} },
		func(c *Config) { c.Routes[0].APIKeyEnv = "GATEKEEPER_MISSING" },
		func(c *Config) { c.EdgeRate = RateConfig{-1, 1} },
		func(c *Config) { c.MaxBodyBytes = 16 << 20; c.MaxInFlight = 1024 },
	}
	for i, alter := range tests {
		c := configFor("http://127.0.0.1:8081")
		alter(&c)
		if g, err := New(c, nil); err == nil {
			g.Close()
			t.Fatalf("invalid config #%d accepted", i)
		}
	}
	for _, raw := range []string{`{"routes":[],"unexpected":true}`, `{} {}`, `null`} {
		f := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(f, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadConfig(f); err == nil {
			t.Fatal("malformed config accepted")
		}
	}
}
func TestLimiterRefillAndCapacity(t *testing.T) {
	l := newLimiter(RateConfig{2, 1}, 1)
	now := time.Unix(1000, 0)
	if ok, _ := l.allow("a", now); !ok {
		t.Fatal("first token")
	}
	if ok, retry := l.allow("a", now); ok || retry != 1 {
		t.Fatal("rate limit")
	}
	if ok, _ := l.allow("b", now); ok {
		t.Fatal("capacity")
	}
	if ok, _ := l.allow("a", now.Add(500*time.Millisecond)); !ok {
		t.Fatal("refill")
	}
	if ok, _ := l.allow("b", now.Add(2*time.Minute)); !ok {
		t.Fatal("inactive client not evicted")
	}
}
func TestEdgeRateLimitsUnauthorizedAttempts(t *testing.T) {
	t.Setenv("GATEKEEPER_TEST_KEY", testKey)
	c := configFor("http://127.0.0.1:1")
	c.EdgeRate = RateConfig{0.01, 2}
	c.Routes[0].APIKeyEnv = "GATEKEEPER_TEST_KEY"
	g := build(t, c, nil)
	wantStatus(t, request(g, "GET", "/api", "wrong", nil), 401)
	wantStatus(t, request(g, "GET", "/api", "wrong", nil), 401)
	wantStatus(t, request(g, "GET", "/api", testKey, nil), 429)
}

func TestConcurrentRateLimit(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(204) }))
	defer up.Close()
	c := configFor(up.URL)
	c.Routes[0].Rate = RateConfig{0.01, 12}
	c.MaxInFlight = 128
	g := build(t, c, nil)
	var wg sync.WaitGroup
	var accepted, rejected atomic.Int32
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := request(g, "GET", "/api", "", nil)
			switch w.Code {
			case 204:
				accepted.Add(1)
			case 429:
				rejected.Add(1)
			default:
				t.Errorf("unexpected status %d", w.Code)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 12 || rejected.Load() != 88 || hits.Load() != 12 {
		t.Fatalf("wrong burst under contention: accepted=%d rejected=%d upstream=%d", accepted.Load(), rejected.Load(), hits.Load())
	}
}

func TestAdminDashboardAndHostBoundary(t *testing.T) {
	g := build(t, configFor("http://127.0.0.1:1"), nil)
	for _, p := range []string{"/", "/app.js", "/app.css", "/api/stats", "/metrics", "/healthz"} {
		t.Run(p, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://127.0.0.1:9090"+p, nil)
			w := httptest.NewRecorder()
			g.AdminHandler().ServeHTTP(w, r)
			wantStatus(t, w, 200)
			if !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("missing local admin security headers")
			}
			if p == "/api/stats" {
				var s Stats
				if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
					t.Fatal(err)
				}
				if len(s.Routes) != 2 || s.Routes[0].Name != "api" || s.MaxInFlight != 64 {
					t.Fatal("unexpected route snapshot")
				}
			}
			if p == "/" && !strings.Contains(w.Body.String(), "Traffic overview") {
				t.Fatal("dashboard HTML missing")
			}
		})
	}
	r := httptest.NewRequest("GET", "http://example.com/api/stats", nil)
	w := httptest.NewRecorder()
	g.AdminHandler().ServeHTTP(w, r)
	wantStatus(t, w, 403)
	w = httptest.NewRecorder()
	g.AdminHandler().ServeHTTP(w, httptest.NewRequest("POST", "http://localhost/api/stats", nil))
	wantStatus(t, w, 405)
}

func TestTLSUpstreamRejectsUntrustedCertificate(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer up.Close()
	g := build(t, configFor(up.URL), nil)
	wantStatus(t, request(g, "GET", "/api", "", nil), 502)
}

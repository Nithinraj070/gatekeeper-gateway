package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReadinessAndCircuitMetrics(t *testing.T) {
	u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer u.Close()
	c := configFor(u.URL)
	c.Routes[0].Breaker = &BreakerConfig{FailureThreshold: 1, Cooldown: "10s"}
	g := build(t, c, nil)
	admin := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		g.AdminHandler().ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		return w
	}
	wantStatus(t, admin("/readyz"), 200)
	wantStatus(t, request(g, "GET", "/api", "", nil), 500)
	w := admin("/readyz")
	wantStatus(t, w, 503)
	var result struct {
		Ready             bool     `json:"ready"`
		UnavailableRoutes []string `json:"unavailable_routes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Ready || len(result.UnavailableRoutes) != 1 || result.UnavailableRoutes[0] != "api" {
		t.Fatalf("invalid readiness: %+v %v", result, err)
	}
	wantStatus(t, admin("/healthz"), 200)
	w = admin("/metrics")
	for _, line := range []string{`gatekeeper_upstream_available{route="api",upstream="1"} 0`, `gatekeeper_upstream_requests_total{route="api",upstream="1"} 1`, `gatekeeper_upstream_failures_total{route="api",upstream="1"} 1`, `gatekeeper_request_duration_seconds_bucket{route="api",le="+Inf"} 1`, `gatekeeper_request_duration_seconds_count{route="api"} 1`} {
		if !strings.Contains(w.Body.String(), line) {
			t.Fatalf("missing %s", line)
		}
	}
}
func TestHistogramBoundary(t *testing.T) {
	var m metric
	for _, d := range []time.Duration{5 * time.Millisecond, 11 * time.Millisecond, 20 * time.Second} {
		m.observe(200, uint64(d.Nanoseconds()))
	}
	w := httptest.NewRecorder()
	exposeHistogram(w, "test", &m)
	for _, line := range []string{`gatekeeper_request_duration_seconds_bucket{route="test",le="0.005"} 1`, `gatekeeper_request_duration_seconds_bucket{route="test",le="0.01"} 1`, `gatekeeper_request_duration_seconds_bucket{route="test",le="0.025"} 2`, `gatekeeper_request_duration_seconds_bucket{route="test",le="+Inf"} 3`, `gatekeeper_request_duration_seconds_count{route="test"} 3`} {
		if !strings.Contains(w.Body.String(), line) {
			t.Fatalf("missing %s", line)
		}
	}
}

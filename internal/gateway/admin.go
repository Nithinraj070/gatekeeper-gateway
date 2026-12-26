package gateway

import (
	"embed"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"
)

//go:embed web/*
var adminAssets embed.FS

type RouteStats struct {
	Name               string    `json:"name"`
	Requests           uint64    `json:"requests"`
	Responses          [6]uint64 `json:"responses"`
	AverageMS          float64   `json:"average_ms"`
	Upstreams          int       `json:"upstreams"`
	AvailableUpstreams int       `json:"available_upstreams"`
}

type Stats struct {
	UptimeSeconds float64      `json:"uptime_seconds"`
	InFlight      int          `json:"in_flight"`
	MaxInFlight   int          `json:"max_in_flight"`
	Routes        []RouteStats `json:"routes"`
}

func snapshotMetric(name string, m *metric) RouteStats {
	s := RouteStats{Name: name, Requests: m.requests.Load()}
	for i := 1; i <= 5; i++ {
		s.Responses[i] = m.status[i].Load()
	}
	if s.Requests > 0 {
		s.AverageMS = float64(m.nanoseconds.Load()) / float64(s.Requests) / 1e6
	}
	return s
}

func (g *Gateway) stats(w http.ResponseWriter, r *http.Request) {
	s := Stats{UptimeSeconds: time.Since(g.started).Seconds(), InFlight: len(g.inflight), MaxInFlight: cap(g.inflight)}
	for _, rt := range g.routes {
		snapshot := snapshotMetric(rt.config.Name, &rt.metric)
		snapshot.Upstreams = len(rt.pool.endpoints)
		for _, ep := range rt.pool.endpoints {
			if ep.available(time.Now()) {
				snapshot.AvailableUpstreams++
			}
		}
		s.Routes = append(s.Routes, snapshot)
	}
	s.Routes = append(s.Routes, snapshotMetric("_unmatched", &g.unmatched))
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s)
}

func asset(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := adminAssets.ReadFile("web/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		// Explicit types avoid platform-dependent MIME guesses.
		ct := map[string]string{"index.html": "text/html; charset=utf-8", "app.css": "text/css; charset=utf-8", "app.js": "application/javascript; charset=utf-8"}[name]
		w.Header().Set("Content-Type", ct)
		w.Write(b)
	}
}

func loopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.Trim(hostport, "[]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func adminBoundary(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		if !loopbackHost(r.Host) {
			http.Error(w, "invalid admin host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ready reports whether each configured route has at least one eligible
// upstream. With no active health check, eligibility is policy state rather
// than a positive connectivity test; healthz remains process liveness.
func (g *Gateway) ready(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	status := http.StatusOK
	missing := []string{}
	for _, rt := range g.routes {
		ok := false
		for _, ep := range rt.pool.endpoints {
			if ep.available(now) {
				ok = true
				break
			}
		}
		if !ok {
			status = http.StatusServiceUnavailable
			missing = append(missing, rt.config.Name)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(struct {
		Ready             bool     `json:"ready"`
		UnavailableRoutes []string `json:"unavailable_routes"`
	}{status == http.StatusOK, missing})
}

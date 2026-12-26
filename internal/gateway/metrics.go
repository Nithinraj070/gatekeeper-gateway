package gateway

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"time"
)

var durationBounds = [...]time.Duration{5 * time.Millisecond, 10 * time.Millisecond, 25 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2500 * time.Millisecond, 5 * time.Second, 15 * time.Second}

type metric struct {
	requests    atomic.Uint64
	status      [6]atomic.Uint64
	nanoseconds atomic.Uint64
	bins        [len(durationBounds) + 1]atomic.Uint64
}

func (m *metric) observe(status int, nanos uint64) {
	m.requests.Add(1)
	if status >= 100 && status < 600 {
		m.status[status/100].Add(1)
	}
	m.nanoseconds.Add(nanos)
	bin := len(durationBounds)
	for i, bound := range durationBounds {
		if nanos <= uint64(bound.Nanoseconds()) {
			bin = i
			break
		}
	}
	m.bins[bin].Add(1)
}

func (g *Gateway) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", asset("index.html"))
	mux.HandleFunc("GET /app.css", asset("app.css"))
	mux.HandleFunc("GET /app.js", asset("app.js"))
	mux.HandleFunc("GET /api/stats", g.stats)
	mux.HandleFunc("GET /readyz", g.ready)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		fmt.Fprintln(w, "# HELP gatekeeper_in_flight Current admitted requests.\n# TYPE gatekeeper_in_flight gauge")
		fmt.Fprintf(w, "gatekeeper_in_flight %d\n", len(g.inflight))
		fmt.Fprintln(w, "# HELP gatekeeper_upstream_available Whether an upstream currently accepts new requests.\n# TYPE gatekeeper_upstream_available gauge")
		for _, rt := range g.routes {
			for i, ep := range rt.pool.endpoints {
				value := 0
				if ep.available(time.Now()) {
					value = 1
				}
				fmt.Fprintf(w, "gatekeeper_upstream_available{route=%q,upstream=\"%d\"} %d\n", rt.config.Name, i+1, value)
			}
		}
		fmt.Fprintln(w, "# HELP gatekeeper_requests_total Completed gateway requests by route.\n# TYPE gatekeeper_requests_total counter")
		for _, rt := range g.routes {
			fmt.Fprintf(w, "gatekeeper_requests_total{route=%q} %d\n", rt.config.Name, rt.metric.requests.Load())
		}
		fmt.Fprintf(w, "gatekeeper_requests_total{route=\"_unmatched\"} %d\n", g.unmatched.requests.Load())
		fmt.Fprintln(w, "# HELP gatekeeper_responses_total Gateway responses by status class.\n# TYPE gatekeeper_responses_total counter")
		for _, rt := range g.routes {
			for i := 1; i <= 5; i++ {
				fmt.Fprintf(w, "gatekeeper_responses_total{route=%q,class=\"%dxx\"} %d\n", rt.config.Name, i, rt.metric.status[i].Load())
			}
		}
		for i := 1; i <= 5; i++ {
			fmt.Fprintf(w, "gatekeeper_responses_total{route=\"_unmatched\",class=\"%dxx\"} %d\n", i, g.unmatched.status[i].Load())
		}
		fmt.Fprintln(w, "# HELP gatekeeper_upstream_requests_total Observed upstream outcomes.\n# TYPE gatekeeper_upstream_requests_total counter")
		for _, rt := range g.routes {
			for i, ep := range rt.pool.endpoints {
				fmt.Fprintf(w, "gatekeeper_upstream_requests_total{route=%q,upstream=\"%d\"} %d\n", rt.config.Name, i+1, ep.processed.Load())
			}
		}
		fmt.Fprintln(w, "# HELP gatekeeper_upstream_failures_total Observed upstream 5xx or transport failures.\n# TYPE gatekeeper_upstream_failures_total counter")
		for _, rt := range g.routes {
			for i, ep := range rt.pool.endpoints {
				fmt.Fprintf(w, "gatekeeper_upstream_failures_total{route=%q,upstream=\"%d\"} %d\n", rt.config.Name, i+1, ep.failed.Load())
			}
		}
		fmt.Fprintln(w, "# HELP gatekeeper_request_duration_seconds Completed request duration.\n# TYPE gatekeeper_request_duration_seconds histogram")
		for _, rt := range g.routes {
			exposeHistogram(w, rt.config.Name, &rt.metric)
		}
		exposeHistogram(w, "_unmatched", &g.unmatched)
	})
	return adminBoundary(mux)
}

func exposeHistogram(w http.ResponseWriter, route string, m *metric) {
	var cumulative uint64
	for i, bound := range durationBounds {
		cumulative += m.bins[i].Load()
		fmt.Fprintf(w, "gatekeeper_request_duration_seconds_bucket{route=%q,le=\"%g\"} %d\n", route, bound.Seconds(), cumulative)
	}
	cumulative += m.bins[len(durationBounds)].Load()
	fmt.Fprintf(w, "gatekeeper_request_duration_seconds_bucket{route=%q,le=\"+Inf\"} %d\n", route, cumulative)
	fmt.Fprintf(w, "gatekeeper_request_duration_seconds_count{route=%q} %d\n", route, cumulative)
	fmt.Fprintf(w, "gatekeeper_request_duration_seconds_sum{route=%q} %.9f\n", route, float64(m.nanoseconds.Load())/1e9)
}

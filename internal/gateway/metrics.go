package gateway

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"time"
)

type metric struct {
	requests    atomic.Uint64
	status      [6]atomic.Uint64
	nanoseconds atomic.Uint64
}

func (m *metric) observe(status int, nanos uint64) {
	m.requests.Add(1)
	if status >= 100 && status < 600 {
		m.status[status/100].Add(1)
	}
	m.nanoseconds.Add(nanos)
}

func (g *Gateway) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", asset("index.html"))
	mux.HandleFunc("GET /app.css", asset("app.css"))
	mux.HandleFunc("GET /app.js", asset("app.js"))
	mux.HandleFunc("GET /api/stats", g.stats)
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
		fmt.Fprintln(w, "# HELP gatekeeper_request_duration_seconds_sum Sum of completed request durations.\n# TYPE gatekeeper_request_duration_seconds_sum counter")
		for _, rt := range g.routes {
			fmt.Fprintf(w, "gatekeeper_request_duration_seconds_sum{route=%q} %.9f\n", rt.config.Name, float64(rt.metric.nanoseconds.Load())/1e9)
		}
		fmt.Fprintf(w, "gatekeeper_request_duration_seconds_sum{route=\"_unmatched\"} %.9f\n", float64(g.unmatched.nanoseconds.Load())/1e9)
	})
	return adminBoundary(mux)
}

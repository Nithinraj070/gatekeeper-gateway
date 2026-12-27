package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestConfigRejectsAmbiguousKeys(t *testing.T) {
	valid := `{"routes":[{"name":"api","prefix":"/api","upstream":"http://127.0.0.1:1","rate":{"per_second":2,"burst":2}}]}`
	cases := []struct {
		name string
		raw  string
	}{
		{"duplicate top-level", strings.Replace(valid, `"routes":`, `"routes":[],"routes":`, 1)},
		{"duplicate nested", strings.Replace(valid, `"name":"api"`, `"name":"wrong","name":"api"`, 1)},
		{"escaped duplicate", strings.Replace(valid, `"burst":2`, `"bu\u0072st":1,"burst":2`, 1)},
		{"case alias", strings.Replace(valid, `"name":"api"`, `"NAME":"api"`, 1)},
		{"duplicate rate", strings.Replace(valid, `"per_second":2`, `"per_second":1,"per_second":2`, 1)},
		{"too deeply nested", strings.Replace(valid, `"burst":2`, `"burst":`+strings.Repeat("[", 40)+"0"+strings.Repeat("]", 40), 1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := filepath.Join(t.TempDir(), "gateway.json")
			if err := os.WriteFile(f, []byte(tc.raw), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadConfig(f); err == nil {
				t.Fatal("ambiguous config accepted")
			}
		})
	}
	f := filepath.Join(t.TempDir(), "gateway.json")
	if err := os.WriteFile(f, []byte(valid), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadConfig(f); err != nil {
		t.Fatalf("canonical config failed: %v", err)
	}
}

func TestCircuitBreakerTruncatedResponseAndRecovery(t *testing.T) {
	for _, mode := range []string{"truncated", "body timeout"} {
		t.Run(mode, func(t *testing.T) {
			var hits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					w.Header().Set("Content-Length", "100")
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "partial")
					w.(http.Flusher).Flush()
					if mode == "body timeout" {
						<-r.Context().Done()
					}
					return
				}
				fmt.Fprint(w, "healthy")
			}))
			defer up.Close()
			c := configFor(up.URL)
			c.Routes[0].Breaker = &BreakerConfig{FailureThreshold: 1, Cooldown: "1s"}
			c.Routes[0].Timeout = "300ms"
			g := build(t, c, nil)
			gatewayServer := httptest.NewServer(g)
			defer gatewayServer.Close()
			client := gatewayServer.Client()
			client.Timeout = 5 * time.Second
			resp, err := client.Get(gatewayServer.URL + "/api")
			if err != nil {
				t.Fatal(err)
			}
			_, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 || readErr == nil {
				t.Fatalf("expected partial 200 then body error; status %d read %v", resp.StatusCode, readErr)
			}
			ep := g.routes[0].pool.endpoints[0]
			waitFor(t, func() bool { return ep.failed.Load() == 1 && !ep.available(time.Now()) })
			wantStatus(t, request(g, "GET", "/api", "", nil), 503)
			if hits.Load() != 1 {
				t.Fatal("open circuit reached upstream")
			}
			waitFor(t, func() bool { return ep.available(time.Now()) })
			w := request(g, "GET", "/api", "", nil)
			wantStatus(t, w, 200)
			if w.Body.String() != "healthy" || ep.failed.Load() != 1 || ep.processed.Load() != 2 {
				t.Fatalf("bad recovery: %s", w.Body.String())
			}
		})
	}
}

// Fuzz the pre-decode shape and configuration decoder together. Bound input
// size exactly as the file loader does; generated inputs never reach a network.
func FuzzConfigKeys(f *testing.F) {
	for _, seed := range []string{
		`{"routes":[{"name":"api","prefix":"/api","upstream":"http://localhost:1"}]}`,
		`{"routes":[],"routes":[]}`, `{"routes":[{"NAME":"api"}]}`,
		`{"tls":{"cert_file":"x","key_file":"y"}}`, `null`, `[}`, "",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 1<<20 {
			return
		}
		if err := checkConfigKeys(json.NewDecoder(strings.NewReader(input)), 0); err != nil {
			return
		}
		d := json.NewDecoder(strings.NewReader(input))
		d.DisallowUnknownFields()
		var c Config
		if d.Decode(&c) == nil {
			var extra any
			if d.Decode(&extra) == io.EOF {
				_ = c.Validate()
			}
		}
	})
}

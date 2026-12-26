package gateway

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTrustedProxyChainAndIPPolicy(t *testing.T) {
	u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.Header.Get("X-Forwarded-For")) }))
	defer u.Close()
	c := configFor(u.URL)
	c.TrustedProxyCIDRs = []string{"10.0.0.0/24"}
	c.Routes[0].AllowedClientCIDRs = []string{"192.0.2.0/24"}
	c.Routes[0].Rate = RateConfig{PerSecond: .01, Burst: 1}
	g := build(t, c, nil)
	do := func(peer, chain string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api", nil)
		r.RemoteAddr = peer
		if chain != "" {
			r.Header.Set("X-Forwarded-For", chain)
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		return w
	}
	// An untrusted peer cannot masquerade as an allowed user.
	wantStatus(t, do("198.51.100.10:1234", "192.0.2.5"), 403)
	// An attacker-added leftmost value is ignored; the rightmost untrusted hop wins.
	w := do("10.0.0.5:1234", "198.51.100.100, 192.0.2.5, 10.0.0.6")
	wantStatus(t, w, 200)
	if w.Body.String() != "192.0.2.5" {
		t.Fatal("wrong effective client forwarded")
	}
	wantStatus(t, do("10.0.0.5:1234", "192.0.2.5"), 429)
	wantStatus(t, do("10.0.0.5:1234", "192.0.2.6"), 200)
	wantStatus(t, do("10.0.0.5:1234", "not-an-address"), 400)
	wantStatus(t, do("10.0.0.5:1234", "192.0.2.5, 198.51.100.7"), 403)
}
func TestCIDRValidation(t *testing.T) {
	for _, values := range [][]string{{"0.0.0.0/0"}, {"::/0"}, {"10.0.0.7/24"}, {"bad"}, {"10.0.0.0/24", "10.0.0.0/24"}, {"::ffff:192.0.2.0/120"}} {
		if _, err := parseCIDRs(values, true); err == nil {
			t.Fatal("accepted an unsafe or invalid trust range")
		}
	}
}

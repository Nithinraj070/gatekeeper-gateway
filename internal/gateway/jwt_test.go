package gateway

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testIssuer = "https://issuer.example.test"
const testAudience = "https://api.example.test"

func jwtKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func jwkFor(key *rsa.PrivateKey, kid string) map[string]any {
	return map[string]any{"kid": kid, "kty": "RSA", "alg": "RS256", "use": "sig", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": "AQAB", "key_ops": []string{"verify"}}
}

func jwtClaims() jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{"iss": testIssuer, "aud": []string{testAudience, "other"}, "sub": "user-123", "scope": "read write", "exp": now.Add(time.Minute).Unix(), "iat": now.Add(-time.Second).Unix(), "nbf": now.Add(-time.Second).Unix()}
}

func signedJWT(t *testing.T, key *rsa.PrivateKey, kid string, claims jwt.MapClaims, headers map[string]any) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = kid
	token.Header["typ"] = "at+jwt"
	for k, v := range headers {
		token.Header[k] = v
	}
	raw, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func rawSignedJWT(t *testing.T, key *rsa.PrivateKey, header, claims string) string {
	t.Helper()
	input := base64.RawURLEncoding.EncodeToString([]byte(header)) + "." + base64.RawURLEncoding.EncodeToString([]byte(claims))
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func jwtConfigFor(up, keys string) Config {
	c := configFor(up)
	c.Routes[0].JWT = &JWTConfig{Issuer: testIssuer, Audience: testAudience, JWKSURL: keys, RequiredScopes: []string{"read", "write"}}
	return c
}

func trustedTestClient(s *httptest.Server) *http.Client {
	return &http.Client{Transport: s.Client().Transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type keyFixture struct {
	mu     sync.Mutex
	body   []byte
	status int
	hits   atomic.Int32
}

func (f *keyFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.hits.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "" || r.Method != "GET" {
		w.WriteHeader(400)
		return
	}
	w.WriteHeader(f.status)
	w.Write(f.body)
}
func (f *keyFixture) set(t *testing.T, status int, keys ...map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"keys": keys})
	if len(keys) == 0 {
		body = []byte(`{"keys":[]}`)
	}
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.body, f.status = body, status
	f.mu.Unlock()
}

func jwtRequest(t *testing.T, client *http.Client, target, token string) (int, http.Header) {
	t.Helper()
	req, err := http.NewRequest("GET", target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header
}

func TestJWTAccessPolicy(t *testing.T) {
	key := jwtKey(t)
	other := jwtKey(t)
	keys := &keyFixture{}
	keys.set(t, 200, jwkFor(key, "active"))
	issuer := httptest.NewTLSServer(http.HandlerFunc(keys.serve))
	defer issuer.Close()
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") == "" {
			t.Error("upstream lost application bearer token")
		}
		if r.Header.Get("X-Api-Key") != "" {
			t.Error("upstream received gateway key")
		}
		w.WriteHeader(204)
	}))
	defer up.Close()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	g := build(t, jwtConfigFor(up.URL, issuer.URL), logger)
	g.routes[0].jwt.cache.client = trustedTestClient(issuer)
	proxy := httptest.NewServer(g)
	defer proxy.Close()
	target := proxy.URL + "/api"
	valid := signedJWT(t, key, "active", jwtClaims(), nil)
	if got, h := jwtRequest(t, proxy.Client(), target, ""); got != 401 || h.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("missing token: %d %v", got, h)
	}
	if got, _ := jwtRequest(t, proxy.Client(), target, valid); got != 204 {
		t.Fatalf("valid token: %d", got)
	}
	type mutation struct {
		name   string
		mutate func(jwt.MapClaims)
		want   int
	}
	mutations := []mutation{
		{"issuer", func(c jwt.MapClaims) { c["iss"] = "https://wrong.example" }, 401},
		{"audience", func(c jwt.MapClaims) { c["aud"] = "wrong" }, 401},
		{"missing audience", func(c jwt.MapClaims) { delete(c, "aud") }, 401},
		{"expired", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Minute).Unix() }, 401},
		{"missing exp", func(c jwt.MapClaims) { delete(c, "exp") }, 401},
		{"future nbf", func(c jwt.MapClaims) { c["nbf"] = time.Now().Add(time.Minute).Unix() }, 401},
		{"future iat", func(c jwt.MapClaims) { c["iat"] = time.Now().Add(time.Minute).Unix() }, 401},
		{"empty subject", func(c jwt.MapClaims) { c["sub"] = "" }, 401},
		{"missing subject", func(c jwt.MapClaims) { delete(c, "sub") }, 401},
		{"missing scope", func(c jwt.MapClaims) { delete(c, "scope") }, 403},
		{"wrong scope", func(c jwt.MapClaims) { c["scope"] = "read writer" }, 403},
		{"array scope", func(c jwt.MapClaims) { c["scope"] = []string{"read", "write"} }, 401},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			c := jwtClaims()
			tc.mutate(c)
			if got, _ := jwtRequest(t, proxy.Client(), target, signedJWT(t, key, "active", c, nil)); got != tc.want {
				t.Fatalf("got %d want %d", got, tc.want)
			}
		})
	}
	unsigned := jwt.NewWithClaims(jwt.SigningMethodNone, jwtClaims())
	unsigned.Header["typ"] = "at+jwt"
	unsigned.Header["kid"] = "active"
	none, err := unsigned.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, jwtClaims())
	hs.Header["kid"] = "active"
	hs.Header["typ"] = "at+jwt"
	hmac, err := hs.SignedString(key.N.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	claimJSON, _ := json.Marshal(jwtClaims())
	for name, raw := range map[string]string{
		"unsigned": none, "algorithm confusion": hmac, "wrong signing key": signedJWT(t, other, "active", jwtClaims(), nil),
		"wrong token type": signedJWT(t, key, "active", jwtClaims(), map[string]any{"typ": "JWT"}),
		"embedded key":     signedJWT(t, key, "active", jwtClaims(), map[string]any{"jwk": jwkFor(key, "active")}),
		"remote key URL":   signedJWT(t, key, "active", jwtClaims(), map[string]any{"jku": issuer.URL + "/other"}),
		"critical":         signedJWT(t, key, "active", jwtClaims(), map[string]any{"crit": []string{"unknown"}}),
		"unknown kid":      signedJWT(t, key, "unknown", jwtClaims(), nil),
		"duplicate header": rawSignedJWT(t, key, `{"alg":"RS256","typ":"at+jwt","kid":"other","kid":"active"}`, string(claimJSON)),
		"duplicate claims": rawSignedJWT(t, key, `{"alg":"RS256","typ":"at+jwt","kid":"active"}`, strings.TrimSuffix(string(claimJSON), "}")+`,"scope":"read write"}`),
		"too large":        strings.Repeat("a", maxJWTBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			if got, _ := jwtRequest(t, proxy.Client(), target, raw); got != 401 {
				t.Fatalf("got %d", got)
			}
		})
	}
	double := httptest.NewRequest("GET", "/api", nil)
	double.Header.Add("Authorization", "Bearer "+valid)
	double.Header.Add("Authorization", "Bearer "+valid)
	w := httptest.NewRecorder()
	g.ServeHTTP(w, double)
	wantStatus(t, w, 401)
	if hits.Load() != 1 || keys.hits.Load() != 1 {
		t.Fatalf("unexpected calls upstream=%d keys=%d", hits.Load(), keys.hits.Load())
	}
	if strings.Contains(logs.String(), valid) || strings.Contains(logs.String(), "user-123") {
		t.Fatal("token or subject in gateway logs")
	}
}

func TestJWTKeyRotationAndExpiry(t *testing.T) {
	old, newKey := jwtKey(t), jwtKey(t)
	keys := &keyFixture{}
	keys.set(t, 200, jwkFor(old, "old"))
	issuer := httptest.NewTLSServer(http.HandlerFunc(keys.serve))
	defer issuer.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer up.Close()
	g := build(t, jwtConfigFor(up.URL, issuer.URL), nil)
	cache := g.routes[0].jwt.cache
	cache.client = trustedTestClient(issuer)
	proxy := httptest.NewServer(g)
	defer proxy.Close()
	oldToken, newToken := signedJWT(t, old, "old", jwtClaims(), nil), signedJWT(t, newKey, "new", jwtClaims(), nil)
	check := func(raw string, want int) {
		t.Helper()
		if got, _ := jwtRequest(t, proxy.Client(), proxy.URL+"/api", raw); got != want {
			t.Fatalf("got %d want %d", got, want)
		}
	}
	check(oldToken, 204)
	keys.set(t, 200, jwkFor(newKey, "new"))
	check(newToken, 401) // throttled unknown kid
	cache.mu.Lock()
	cache.nextRefresh = time.Time{}
	cache.mu.Unlock()
	check(newToken, 204)
	check(oldToken, 401) // removed key no longer accepted after refresh
	keys.set(t, 503)
	check(newToken, 204) // known cached key still valid before TTL
	cache.mu.Lock()
	cache.expires = time.Time{}
	cache.nextRefresh = time.Time{}
	cache.mu.Unlock()
	check(newToken, 503) // expired keys never used during outage
	check(newToken, 503)
	if keys.hits.Load() != 3 {
		t.Fatalf("unexpected refreshes %d", keys.hits.Load())
	}
	keys.set(t, 200, jwkFor(newKey, "new"))
	cache.mu.Lock()
	cache.nextRefresh = time.Time{}
	cache.mu.Unlock()
	check(newToken, 204)
}

func TestJWKSRefreshSingleFlightAndNoRedirect(t *testing.T) {
	key := jwtKey(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var hits atomic.Int32
	issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		close(entered)
		<-release
		json.NewEncoder(w).Encode(map[string]any{"keys": []any{jwkFor(key, "key")}})
	}))
	defer issuer.Close()
	cache := &jwksCache{url: issuer.URL, ttl: time.Minute, client: trustedTestClient(issuer)}
	done := make(chan error, 1)
	go func() { _, err := cache.key(context.Background(), "key"); done <- err }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("fetch did not start")
	}
	for i := 0; i < 20; i++ {
		if _, err := cache.key(context.Background(), fmt.Sprint(i)); err != errKeyUnavailable {
			t.Error("refresh should be refused while in progress")
		}
	}
	close(release)
	if err := <-done; err != nil || hits.Load() != 1 {
		t.Fatalf("refresh: %v hits %d", err, hits.Load())
	}
	var redirected atomic.Int32
	to := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1); w.WriteHeader(200) }))
	defer to.Close()
	from := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, to.URL, 302) }))
	defer from.Close()
	c := &jwksCache{url: from.URL, ttl: time.Minute, client: trustedTestClient(from)}
	if _, err := c.key(context.Background(), "key"); err != errKeyUnavailable || redirected.Load() != 0 {
		t.Fatal("redirect followed or accepted")
	}
}

func TestJWTConfigAndUntrustedJWKS(t *testing.T) {
	c := jwtConfigFor("http://127.0.0.1:1", "https://keys.example")
	for _, mutate := range []func(*Config){
		func(c *Config) { c.Routes[0].JWT.Issuer = "http://issuer" },
		func(c *Config) { c.Routes[0].JWT.JWKSURL = "http://keys.example" },
		func(c *Config) { c.Routes[0].JWT.JWKSURL = "https://user:password@keys.example" },
		func(c *Config) { c.Routes[0].JWT.JWKSURL = "https://keys.example?hello" },
		func(c *Config) { c.Routes[0].JWT.Audience = "" },
		func(c *Config) { c.Routes[0].JWT.TokenType = "id+jwt" },
		func(c *Config) { c.Routes[0].JWT.CacheTTL = "1s" },
		func(c *Config) { c.Routes[0].JWT.RequiredScopes = []string{"a", "a"} },
		func(c *Config) { c.Routes[0].JWT.RequiredScopes = []string{"a b"} },
		func(c *Config) { c.Routes[0].APIKeyEnv = "DEMO" },
	} {
		x := jwtConfigFor("http://127.0.0.1:1", "https://keys.example")
		mutate(&x)
		if x.Validate() == nil {
			t.Fatal("invalid JWT configuration accepted")
		}
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := checkConfigKeys(json.NewDecoder(strings.NewReader(`{"routes":[{"jwt":null}]}`)), 0); err == nil {
		t.Fatal("null JWT accepted")
	}
	key := jwtKey(t)
	keys := &keyFixture{}
	keys.set(t, 200, jwkFor(key, "key"))
	issuer := httptest.NewTLSServer(http.HandlerFunc(keys.serve))
	defer issuer.Close()
	g := build(t, jwtConfigFor("http://127.0.0.1:1", issuer.URL), nil)
	r := httptest.NewRequest("GET", "/api", nil)
	r.Header.Set("Authorization", "Bearer "+signedJWT(t, key, "key", jwtClaims(), nil))
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	wantStatus(t, w, 503) // standard roots do not trust the disposable TLS issuer
	if keys.hits.Load() != 0 {
		t.Fatal("untrusted TLS connection reached handler")
	}
}

func TestJWKSRejectsMalformedOrAmbiguousKeys(t *testing.T) {
	key := jwtKey(t)
	jwk := jwkFor(key, "key")
	data, _ := json.Marshal(jwk)
	for _, raw := range []string{
		`{"keys":null}`, `{"keys":[null]}`, `{"keys":[],"keys":[]}`,
		`{"keys":[` + string(data) + "," + string(data) + `]}`,
		`{"keys":[{"kid":"key","kty":"RSA","n":"AA","e":"AQAB"}]}`,
		`{"keys":[` + strings.TrimSuffix(string(data), "}") + `,"kid":"new"}]}`,
	} {
		if _, err := parseJWKS([]byte(raw)); err == nil {
			t.Fatalf("malformed set accepted: %s", raw)
		}
	}
	valid, _ := json.Marshal(map[string]any{"keys": []any{jwk}})
	m, err := parseJWKS(valid)
	if err != nil || m["key"] == nil {
		t.Fatal("valid key rejected")
	}
	jwk["key_ops"] = []string{"encrypt"}
	notVerifiable, _ := json.Marshal(map[string]any{"keys": []any{jwk}})
	m, err = parseJWKS(notVerifiable)
	if err != nil || len(m) != 0 {
		t.Fatal("non-verification key accepted")
	}
}

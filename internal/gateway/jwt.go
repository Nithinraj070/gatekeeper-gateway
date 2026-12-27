package gateway

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"
)

const (
	maxJWTBytes      = 8192
	maxJWKSBytes     = 256 << 10
	jwksRefreshFloor = 5 * time.Second
)

var errKeyUnavailable = errors.New("signing keys temporarily unavailable")

// JWTConfig intentionally supports one access-token profile. An administrator,
// never the token, selects the issuer, audience and HTTPS key endpoint.
type JWTConfig struct {
	Issuer         string   `json:"issuer"`
	Audience       string   `json:"audience"`
	JWKSURL        string   `json:"jwks_url"`
	TokenType      string   `json:"token_type,omitempty"`
	CacheTTL       string   `json:"jwks_cache_ttl,omitempty"`
	RequiredScopes []string `json:"required_scopes,omitempty"`
}

func httpsIdentityURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && len(value) <= 2048 && u.Scheme == "https" && u.Hostname() != "" &&
		u.User == nil && u.Fragment == "" && u.RawQuery == "" && !u.ForceQuery && u.Opaque == ""
}

func scopeValue(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c == 0x21 || c >= 0x23 && c <= 0x5b || c >= 0x5d && c <= 0x7e) {
			return false
		}
	}
	return true
}

func (j JWTConfig) validated() (*JWTConfig, error) {
	if !httpsIdentityURL(j.Issuer) || !httpsIdentityURL(j.JWKSURL) {
		return nil, fmt.Errorf("jwt requires explicit HTTPS issuer and jwks_url without userinfo, query or fragment")
	}
	if len(j.Audience) == 0 || len(j.Audience) > 256 || strings.TrimSpace(j.Audience) != j.Audience {
		return nil, fmt.Errorf("jwt requires a nonempty audience")
	}
	if j.TokenType == "" {
		j.TokenType = "at+jwt"
	}
	if j.TokenType != "at+jwt" && j.TokenType != "JWT" {
		return nil, fmt.Errorf("jwt token_type must be at+jwt or JWT")
	}
	if j.CacheTTL == "" {
		j.CacheTTL = "5m"
	}
	ttl, err := time.ParseDuration(j.CacheTTL)
	if err != nil || ttl < 30*time.Second || ttl > time.Hour {
		return nil, fmt.Errorf("jwt jwks_cache_ttl must be 30s-1h")
	}
	if len(j.RequiredScopes) > 32 {
		return nil, fmt.Errorf("jwt accepts at most 32 required scopes")
	}
	seen := map[string]bool{}
	for _, scope := range j.RequiredScopes {
		if !scopeValue(scope) || seen[scope] {
			return nil, fmt.Errorf("jwt requires unique valid scope names")
		}
		seen[scope] = true
	}
	j.RequiredScopes = append([]string(nil), j.RequiredScopes...)
	return &j, nil
}

type jwtPolicy struct {
	config JWTConfig
	cache  *jwksCache
	parser *jwt.Parser
}

func newJWTPolicy(cfg JWTConfig, cache *jwksCache) *jwtPolicy {
	return &jwtPolicy{config: cfg, cache: cache, parser: jwt.NewParser(
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(cfg.Issuer),
		jwt.WithAudience(cfg.Audience), jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(), jwt.WithStrictDecoding(), jwt.WithJSONNumber(),
	)}
}

// authorize returns an HTTP refusal status or zero. Claims never reach the
// route policy until the library has verified the signature and claims.
func (p *jwtPolicy) authorize(r *http.Request) int {
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return http.StatusUnauthorized
	}
	scheme, raw, ok := strings.Cut(headers[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(raw) > maxJWTBytes || strings.IndexAny(raw, " \t\r\n,") >= 0 {
		return http.StatusUnauthorized
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return http.StatusUnauthorized
	}
	for _, segment := range parts[:2] {
		b, err := base64.RawURLEncoding.Strict().DecodeString(segment)
		if err != nil || !uniqueJSONObject(b) {
			return http.StatusUnauthorized
		}
	}
	claims := jwt.MapClaims{}
	token, err := p.parser.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		typ, _ := t.Header["typ"].(string)
		kid, _ := t.Header["kid"].(string)
		if t.Method != jwt.SigningMethodRS256 || !strings.EqualFold(typ, p.config.TokenType) || !validKeyID(kid) {
			return nil, errors.New("invalid access-token header")
		}
		for _, name := range []string{"crit", "jku", "x5u", "jwk", "x5c", "b64"} {
			if _, exists := t.Header[name]; exists {
				return nil, errors.New("unsupported token header")
			}
		}
		// These prechecks only avoid unnecessary key fetches; the parser
		// still validates the signed claims independently.
		issuer, _ := claims.GetIssuer()
		if issuer != p.config.Issuer {
			return nil, errors.New("untrusted issuer")
		}
		audience, _ := claims.GetAudience()
		found := false
		for _, a := range audience {
			if a == p.config.Audience {
				found = true
			}
		}
		if !found {
			return nil, errors.New("untrusted audience")
		}
		return p.cache.key(r.Context(), kid)
	})
	if err != nil || token == nil || !token.Valid {
		if errors.Is(err, errKeyUnavailable) {
			return http.StatusServiceUnavailable
		}
		return http.StatusUnauthorized
	}
	subject, err := claims.GetSubject()
	if err != nil || strings.TrimSpace(subject) == "" {
		return http.StatusUnauthorized
	}
	scopeClaim := ""
	if v, exists := claims["scope"]; exists {
		var ok bool
		scopeClaim, ok = v.(string)
		if !ok {
			return http.StatusUnauthorized
		}
	}
	granted := map[string]bool{}
	for _, s := range strings.Split(scopeClaim, " ") {
		if s == "" {
			continue
		}
		if !scopeValue(s) {
			return http.StatusUnauthorized
		}
		granted[s] = true
	}
	for _, scope := range p.config.RequiredScopes {
		if !granted[scope] {
			return http.StatusForbidden
		}
	}
	return 0
}

func validKeyID(kid string) bool {
	return len(kid) > 0 && len(kid) <= 128 && strings.TrimSpace(kid) == kid
}

// uniqueJSONObject rejects duplicate member names at any nesting level.
// JWT and JWK member names are case-sensitive; unlike config keys, they may
// contain arbitrary valid JSON strings. All inputs have independent byte caps.
func uniqueJSONObject(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return false
	}
	if err := uniqueMembers(d, t, 0); err != nil {
		return false
	}
	_, err = d.Token()
	return err == io.EOF
}

func uniqueMembers(d *json.Decoder, token json.Token, depth int) error {
	if depth > 16 {
		return errors.New("excessive JSON nesting")
	}
	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return errors.New("ambiguous JSON member")
			}
			seen[name] = true
			v, err := d.Token()
			if err != nil {
				return err
			}
			if err := uniqueMembers(d, v, depth+1); err != nil {
				return err
			}
		}
		_, err := d.Token()
		return err
	case json.Delim('['):
		for d.More() {
			v, err := d.Token()
			if err != nil {
				return err
			}
			if err := uniqueMembers(d, v, depth+1); err != nil {
				return err
			}
		}
		_, err := d.Token()
		return err
	}
	return nil
}

// Cache is scoped to a configured key endpoint and TTL, shared among matching
// routes. Cached keys expire absolutely. A single refresh can be in flight;
// unknown IDs cannot force unbounded network traffic or waiting goroutines.
type jwksCache struct {
	url                    string
	ttl                    time.Duration
	client                 *http.Client
	mu                     sync.Mutex
	keys                   map[string]*rsa.PublicKey
	expires, nextRefresh   time.Time
	refreshing, lastFailed bool
}

func (c *jwksCache) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	now := time.Now()
	c.mu.Lock()
	fresh := now.Before(c.expires)
	if key := c.keys[kid]; fresh && key != nil {
		c.mu.Unlock()
		return key, nil
	}
	if c.refreshing || now.Before(c.nextRefresh) {
		unavailable := !fresh || c.refreshing || c.lastFailed
		c.mu.Unlock()
		if unavailable {
			return nil, errKeyUnavailable
		}
		return nil, errors.New("unknown key ID")
	}
	c.refreshing = true
	c.mu.Unlock()
	keys, err := c.fetch(ctx)
	now = time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshing = false
	c.nextRefresh = now.Add(jwksRefreshFloor)
	c.lastFailed = err != nil
	if err != nil {
		return nil, errKeyUnavailable
	}
	c.keys, c.expires = keys, now.Add(c.ttl)
	if key := keys[kid]; key != nil {
		return key, nil
	}
	return nil, errors.New("unknown key ID")
}

func (c *jwksCache) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("key endpoint rejected request")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBytes+1))
	if err != nil || len(data) > maxJWKSBytes {
		return nil, errors.New("invalid or oversized key set")
	}
	return parseJWKS(data)
}

type jsonWebKey struct {
	Kid string   `json:"kid"`
	Kty string   `json:"kty"`
	Alg string   `json:"alg"`
	Use string   `json:"use"`
	Ops []string `json:"key_ops"`
	N   string   `json:"n"`
	E   string   `json:"e"`
}

func parseJWKS(data []byte) (map[string]*rsa.PublicKey, error) {
	if !uniqueJSONObject(data) {
		return nil, errors.New("ambiguous key set")
	}
	var members map[string]json.RawMessage
	var keys []map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil || json.Unmarshal(members["keys"], &keys) != nil || keys == nil || len(keys) > 64 {
		return nil, errors.New("invalid key set")
	}
	out := map[string]*rsa.PublicKey{}
	seen := map[string]bool{}
	for _, fields := range keys {
		if fields == nil {
			return nil, errors.New("invalid key object")
		}
		var k jsonWebKey
		for name, target := range map[string]any{"kid": &k.Kid, "kty": &k.Kty, "alg": &k.Alg, "use": &k.Use, "key_ops": &k.Ops, "n": &k.N, "e": &k.E} {
			if v, ok := fields[name]; ok {
				if string(v) == "null" || json.Unmarshal(v, target) != nil {
					return nil, errors.New("invalid key member")
				}
			}
		}
		if k.Kid != "" {
			if !validKeyID(k.Kid) || seen[k.Kid] {
				return nil, errors.New("ambiguous key ID")
			}
			seen[k.Kid] = true
		}
		_, hasAlg := fields["alg"]
		_, hasUse := fields["use"]
		_, hasOps := fields["key_ops"]
		if k.Kty != "RSA" || k.Kid == "" || (hasAlg && k.Alg != "RS256") || (hasUse && k.Use != "sig") ||
			(hasOps && (len(k.Ops) != 1 || k.Ops[0] != "verify")) {
			continue
		}
		n, e1 := base64.RawURLEncoding.Strict().DecodeString(k.N)
		e, e2 := base64.RawURLEncoding.Strict().DecodeString(k.E)
		if e1 != nil || e2 != nil || len(n) < 256 || len(n) > 512 || len(e) == 0 || len(e) > 4 || n[0] == 0 || e[0] == 0 {
			return nil, errors.New("invalid RSA public key")
		}
		modulus := new(big.Int).SetBytes(n)
		exp := new(big.Int).SetBytes(e)
		if modulus.BitLen() < 2048 || modulus.Bit(0) != 1 || exp.Int64() != 65537 {
			return nil, errors.New("unsupported RSA public key parameters")
		}
		out[k.Kid] = &rsa.PublicKey{N: modulus, E: 65537}
	}
	return out, nil
}

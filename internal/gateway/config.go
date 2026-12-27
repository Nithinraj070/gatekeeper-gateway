package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
)

type Config struct {
	Listen            string        `json:"listen"`
	AdminListen       string        `json:"admin_listen"`
	MaxBodyBytes      int64         `json:"max_body_bytes"`
	MaxInFlight       int           `json:"max_in_flight"`
	MaxClients        int           `json:"max_clients"`
	EdgeRate          RateConfig    `json:"edge_rate"`
	Routes            []RouteConfig `json:"routes"`
	TLS               *TLSConfig    `json:"tls,omitempty"`
	TrustedProxyCIDRs []string      `json:"trusted_proxy_cidrs,omitempty"`
}

type RateConfig struct {
	PerSecond float64 `json:"per_second"`
	Burst     int     `json:"burst"`
}

type RouteConfig struct {
	Name               string         `json:"name"`
	Prefix             string         `json:"prefix"`
	Upstream           string         `json:"upstream,omitempty"`
	Upstreams          []string       `json:"upstreams,omitempty"`
	Health             *HealthConfig  `json:"health,omitempty"`
	Breaker            *BreakerConfig `json:"breaker,omitempty"`
	StripPrefix        bool           `json:"strip_prefix"`
	APIKeyEnv          string         `json:"api_key_env,omitempty"`
	APIKeyEnvs         []string       `json:"api_key_envs,omitempty"`
	JWT                *JWTConfig     `json:"jwt,omitempty"`
	MaxInFlight        int            `json:"max_in_flight,omitempty"`
	AllowedClientCIDRs []string       `json:"allowed_client_cidrs,omitempty"`
	Methods            []string       `json:"methods,omitempty"`
	Timeout            string         `json:"timeout"`
	Rate               RateConfig     `json:"rate"`
}

type TLSConfig struct {
	CertFile string `json:"cert_file"`
	KeyFile  string `json:"key_file"`
}

type HealthConfig struct {
	Path           string `json:"path"`
	Interval       string `json:"interval"`
	Timeout        string `json:"timeout"`
	UnhealthyAfter int    `json:"unhealthy_after"`
	HealthyAfter   int    `json:"healthy_after"`
}

type BreakerConfig struct {
	FailureThreshold int    `json:"failure_threshold"`
	Cooldown         string `json:"cooldown"`
}

func (r RouteConfig) targets() []string {
	if r.Upstream != "" {
		return []string{r.Upstream}
	}
	return r.Upstreams
}
func (r RouteConfig) secretNames() []string {
	if r.APIKeyEnv != "" {
		return []string{r.APIKeyEnv}
	}
	return r.APIKeyEnvs
}

var validName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)
var validEnv = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func ReadConfig(filename string) (Config, error) {
	c, _, err := ReadConfigSnapshot(filename)
	return c, err
}

func ReadConfigSnapshot(filename string) (Config, [sha256.Size]byte, error) {
	f, err := os.Open(filename)
	if err != nil {
		return Config{}, [sha256.Size]byte{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil {
		return Config{}, [sha256.Size]byte{}, err
	}
	sum := sha256.Sum256(data)
	if len(data) > 1<<20 {
		return Config{}, sum, fmt.Errorf("config: exceeds 1 MiB")
	}
	if err := checkConfigKeys(json.NewDecoder(bytes.NewReader(data)), 0); err != nil {
		return Config{}, sum, fmt.Errorf("config: %w", err)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var c Config
	if err := d.Decode(&c); err != nil {
		return c, sum, fmt.Errorf("config: %w", err)
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return c, sum, fmt.Errorf("config: expected one JSON object")
	}
	return c, sum, c.Validate()
}

// checkConfigKeys rejects ambiguous JSON object keys before decoding into a
// struct. encoding/json otherwise accepts duplicate and case-insensitive keys.
// Bound nesting independently of the decoder's own maximum.
func checkConfigKeys(d *json.Decoder, depth int) error {
	if depth > 32 {
		return fmt.Errorf("JSON nesting exceeds 32")
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	return checkConfigToken(d, token, depth)
}

func checkConfigToken(d *json.Decoder, token json.Token, depth int) error {
	if depth > 32 {
		return fmt.Errorf("JSON nesting exceeds 32")
	}
	var err error
	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			keyToken, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok || key == "" {
				return fmt.Errorf("invalid object key")
			}
			for _, ch := range key {
				if !((ch >= 'a' && ch <= 'z') || ch == '_') {
					return fmt.Errorf("object keys must use lowercase ASCII letters and underscores")
				}
			}
			if seen[key] {
				return fmt.Errorf("duplicate object key")
			}
			seen[key] = true
			if key == "jwt" {
				t, err := d.Token()
				if err != nil {
					return err
				}
				if t != json.Delim('{') {
					return fmt.Errorf("jwt must be an object when present")
				}
				if err := checkConfigToken(d, t, depth+1); err != nil {
					return err
				}
			} else if err := checkConfigKeys(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
	case json.Delim('['):
		for d.More() {
			if err := checkConfigKeys(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
	}
	return err
}

func (c *Config) Validate() error {
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8080"
	}
	if c.AdminListen == "" {
		c.AdminListen = "127.0.0.1:9090"
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return fmt.Errorf("invalid listen address")
	}
	host, _, err := net.SplitHostPort(c.AdminListen)
	if err != nil || (host != "localhost" && (net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback())) {
		return fmt.Errorf("admin_listen must be a loopback host and port")
	}
	if c.Listen == c.AdminListen {
		return fmt.Errorf("listen and admin_listen must differ")
	}
	if c.MaxBodyBytes == 0 {
		c.MaxBodyBytes = 1 << 20
	}
	if c.MaxInFlight == 0 {
		c.MaxInFlight = 64
	}
	if c.MaxClients == 0 {
		c.MaxClients = 4096
	}
	if c.MaxBodyBytes < 1 || c.MaxBodyBytes > 16<<20 || c.MaxInFlight < 1 || c.MaxInFlight > 1024 || c.MaxClients < 1 || c.MaxClients > 100000 {
		return fmt.Errorf("invalid resource limits")
	}
	if c.MaxBodyBytes*int64(c.MaxInFlight) > 512<<20 {
		return fmt.Errorf("max_body_bytes × max_in_flight must not exceed 512 MiB")
	}
	if c.EdgeRate == (RateConfig{}) {
		c.EdgeRate = RateConfig{PerSecond: 100, Burst: 200}
	}
	if !validRate(c.EdgeRate) || c.EdgeRate.PerSecond == 0 {
		return fmt.Errorf("edge_rate must be nonzero and bounded")
	}
	if len(c.Routes) < 1 || len(c.Routes) > 64 {
		return fmt.Errorf("expected 1-64 routes")
	}
	if int64(c.MaxClients)*int64(len(c.Routes)) > 1000000 {
		return fmt.Errorf("too many possible rate buckets")
	}
	if c.TLS != nil && (c.TLS.CertFile == "" || c.TLS.KeyFile == "") {
		return fmt.Errorf("tls requires both cert_file and key_file")
	}
	if _, err := parseCIDRs(c.TrustedProxyCIDRs, true); err != nil {
		return fmt.Errorf("trusted_proxy_cidrs: %w", err)
	}
	totalTargets := 0
	names := map[string]bool{}
	prefixes := map[string]bool{}
	for i := range c.Routes {
		r := &c.Routes[i]
		if !validName.MatchString(r.Name) || names[r.Name] {
			return fmt.Errorf("invalid or duplicate route name at %d", i)
		}
		names[r.Name] = true
		if !safePath(r.Prefix) || (r.Prefix != "/" && strings.HasSuffix(r.Prefix, "/")) || prefixes[r.Prefix] {
			return fmt.Errorf("route %s: invalid or duplicate prefix", r.Name)
		}
		prefixes[r.Prefix] = true
		if r.Upstream != "" && len(r.Upstreams) > 0 {
			return fmt.Errorf("route %s: use one upstream or a pool, not both", r.Name)
		}
		targets := r.targets()
		if len(targets) < 1 || len(targets) > 16 {
			return fmt.Errorf("route %s: expected 1-16 upstreams", r.Name)
		}
		totalTargets += len(targets)
		if totalTargets > 256 {
			return fmt.Errorf("too many upstreams")
		}
		uniqueTargets := map[string]bool{}
		for _, target := range targets {
			u, err := url.Parse(target)
			if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Path != "" && !safePath(u.Path)) || u.RawPath != "" || uniqueTargets[target] {
				return fmt.Errorf("route %s: invalid or duplicate upstream URL", r.Name)
			}
			uniqueTargets[target] = true
		}
		if r.APIKeyEnv != "" && len(r.APIKeyEnvs) > 0 || len(r.APIKeyEnvs) > 16 {
			return fmt.Errorf("route %s: use one secret variable or up to 16 rotation variables", r.Name)
		}
		if r.JWT != nil {
			if len(r.secretNames()) != 0 {
				return fmt.Errorf("route %s: jwt and API-key authentication are mutually exclusive", r.Name)
			}
			verified, err := r.JWT.validated()
			if err != nil {
				return fmt.Errorf("route %s: %w", r.Name, err)
			}
			r.JWT = verified
		}
		seenSecrets := map[string]bool{}
		for _, env := range r.secretNames() {
			if !validEnv.MatchString(env) || seenSecrets[env] {
				return fmt.Errorf("route %s: invalid or duplicate secret variable", r.Name)
			}
			seenSecrets[env] = true
		}
		if r.Health != nil {
			h := *r.Health
			if h.Interval == "" {
				h.Interval = "10s"
			}
			if h.Timeout == "" {
				h.Timeout = "2s"
			}
			if h.UnhealthyAfter == 0 {
				h.UnhealthyAfter = 2
			}
			if h.HealthyAfter == 0 {
				h.HealthyAfter = 1
			}
			interval, e1 := time.ParseDuration(h.Interval)
			timeout, e2 := time.ParseDuration(h.Timeout)
			if !safePath(h.Path) || e1 != nil || e2 != nil || interval < time.Second || interval > 5*time.Minute || timeout < 100*time.Millisecond || timeout > 10*time.Second || timeout > interval || h.UnhealthyAfter < 1 || h.UnhealthyAfter > 10 || h.HealthyAfter < 1 || h.HealthyAfter > 10 {
				return fmt.Errorf("route %s: invalid health policy", r.Name)
			}
			r.Health = &h
		}
		if r.Breaker != nil {
			b := *r.Breaker
			if b.FailureThreshold == 0 {
				b.FailureThreshold = 3
			}
			if b.Cooldown == "" {
				b.Cooldown = "10s"
			}
			wait, err := time.ParseDuration(b.Cooldown)
			if err != nil || wait < 100*time.Millisecond || wait > 5*time.Minute || b.FailureThreshold < 1 || b.FailureThreshold > 100 {
				return fmt.Errorf("route %s: invalid breaker policy", r.Name)
			}
			r.Breaker = &b
		}
		if r.Timeout == "" {
			r.Timeout = "10s"
		}
		t, err := time.ParseDuration(r.Timeout)
		if err != nil || t < 100*time.Millisecond || t > 120*time.Second {
			return fmt.Errorf("route %s: timeout must be 100ms-120s", r.Name)
		}
		if _, err := parseCIDRs(r.AllowedClientCIDRs, false); err != nil {
			return fmt.Errorf("route %s: %w", r.Name, err)
		}
		if r.MaxInFlight < 0 || r.MaxInFlight > c.MaxInFlight {
			return fmt.Errorf("route %s: max_in_flight must not exceed global limit", r.Name)
		}
		if !validRate(r.Rate) {
			return fmt.Errorf("route %s: invalid rate", r.Name)
		}
		seen := map[string]bool{}
		for _, method := range r.Methods {
			switch method {
			case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
			default:
				return fmt.Errorf("route %s: unsupported method", r.Name)
			}
			if seen[method] {
				return fmt.Errorf("route %s: duplicate method", r.Name)
			}
			seen[method] = true
		}
	}
	return nil
}

func validRate(r RateConfig) bool {
	return (r.PerSecond == 0 && r.Burst == 0) || (r.PerSecond >= 0.01 && r.PerSecond <= 10000 && r.Burst >= 1 && r.Burst <= 10000)
}

func safePath(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\%?#;") || strings.Contains(p, "//") {
		return false
	}
	for _, c := range p {
		if c < 32 || c == 127 {
			return false
		}
	}
	clean := path.Clean(p)
	return clean == p || (p != "/" && clean+"/" == p)
}

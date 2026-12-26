package gateway

import (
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
	Listen       string        `json:"listen"`
	AdminListen  string        `json:"admin_listen"`
	MaxBodyBytes int64         `json:"max_body_bytes"`
	MaxInFlight  int           `json:"max_in_flight"`
	MaxClients   int           `json:"max_clients"`
	EdgeRate     RateConfig    `json:"edge_rate"`
	Routes       []RouteConfig `json:"routes"`
}

type RateConfig struct {
	PerSecond float64 `json:"per_second"`
	Burst     int     `json:"burst"`
}

type RouteConfig struct {
	Name        string     `json:"name"`
	Prefix      string     `json:"prefix"`
	Upstream    string     `json:"upstream"`
	StripPrefix bool       `json:"strip_prefix"`
	APIKeyEnv   string     `json:"api_key_env,omitempty"`
	Methods     []string   `json:"methods,omitempty"`
	Timeout     string     `json:"timeout"`
	Rate        RateConfig `json:"rate"`
}

var validName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)
var validEnv = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func ReadConfig(filename string) (Config, error) {
	f, err := os.Open(filename)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	limited := &io.LimitedReader{R: f, N: 1<<20 + 1}
	d := json.NewDecoder(limited)
	d.DisallowUnknownFields()
	var c Config
	if err := d.Decode(&c); err != nil {
		return c, fmt.Errorf("config: %w", err)
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return c, fmt.Errorf("config: expected one JSON object")
	}
	if limited.N == 0 {
		return c, fmt.Errorf("config: exceeds 1 MiB")
	}
	return c, c.Validate()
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
		u, err := url.Parse(r.Upstream)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Path != "" && !safePath(u.Path)) || u.RawPath != "" {
			return fmt.Errorf("route %s: invalid upstream URL", r.Name)
		}
		if r.APIKeyEnv != "" && !validEnv.MatchString(r.APIKeyEnv) {
			return fmt.Errorf("route %s: invalid secret environment variable name", r.Name)
		}
		if r.Timeout == "" {
			r.Timeout = "10s"
		}
		t, err := time.ParseDuration(r.Timeout)
		if err != nil || t < 100*time.Millisecond || t > 120*time.Second {
			return fmt.Errorf("route %s: timeout must be 100ms-120s", r.Name)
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

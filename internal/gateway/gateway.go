package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Route struct {
	config         RouteConfig
	timeout        time.Duration
	keys           [][sha256.Size]byte
	jwt            *jwtPolicy
	limiter        *limiter
	pool           pool
	inflight       chan struct{}
	allowedClients []netip.Prefix
	metric         metric
}

type Gateway struct {
	config         Config
	routes         []*Route
	edge           *limiter
	inflight       chan struct{}
	unmatched      metric
	logger         *slog.Logger
	transport      *http.Transport
	started        time.Time
	healthOnce     sync.Once
	healthCancel   context.CancelFunc
	healthWG       sync.WaitGroup
	trustedProxies []netip.Prefix
}

func New(c Config, logger *slog.Logger) (*Gateway, error) {
	c.Routes = append([]RouteConfig(nil), c.Routes...)
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	transport := &http.Transport{
		Proxy:             nil, // never inherit HTTP_PROXY for configured upstreams
		DialContext:       (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2: true, MaxIdleConns: 128, MaxIdleConnsPerHost: 16,
		IdleConnTimeout: 60 * time.Second, TLSHandshakeTimeout: 5 * time.Second,
		ExpectContinueTimeout: time.Second, MaxResponseHeaderBytes: 1 << 20,
		DisableCompression: true,
	}
	g := &Gateway{config: c, edge: newLimiter(c.EdgeRate, c.MaxClients), inflight: make(chan struct{}, c.MaxInFlight), logger: logger, transport: transport, started: time.Now()}
	g.trustedProxies, _ = parseCIDRs(c.TrustedProxyCIDRs, true)
	keyCaches := map[string]*jwksCache{}
	keyClient := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, rc := range c.Routes {
		rc.Methods = append([]string(nil), rc.Methods...)
		timeout, _ := time.ParseDuration(rc.Timeout)
		rt := &Route{config: rc, timeout: timeout, limiter: newLimiter(rc.Rate, c.MaxClients)}
		rt.allowedClients, _ = parseCIDRs(rc.AllowedClientCIDRs, false)
		if rc.JWT != nil {
			ttl, _ := time.ParseDuration(rc.JWT.CacheTTL)
			cacheID := rc.JWT.JWKSURL + "\x00" + ttl.String()
			cache := keyCaches[cacheID]
			if cache == nil {
				cache = &jwksCache{url: rc.JWT.JWKSURL, ttl: ttl, client: keyClient}
				keyCaches[cacheID] = cache
			}
			rt.jwt = newJWTPolicy(*rc.JWT, cache)
		}
		if rc.MaxInFlight > 0 {
			rt.inflight = make(chan struct{}, rc.MaxInFlight)
		}
		for _, env := range rc.secretNames() {
			secret, ok := os.LookupEnv(env)
			if !ok || len(secret) < 16 || strings.TrimSpace(secret) != secret {
				return nil, fmt.Errorf("route %s: %s must contain a secret of at least 16 characters", rc.Name, env)
			}
			rt.keys = append(rt.keys, sha256.Sum256([]byte(secret)))
		}
		for index, address := range rc.targets() {
			target, _ := url.Parse(address)
			ep := &endpoint{index: index + 1, target: target, healthy: rc.Health == nil}
			if rc.Breaker != nil {
				ep.threshold = rc.Breaker.FailureThreshold
				ep.cooldown, _ = time.ParseDuration(rc.Breaker.Cooldown)
			}
			ep.proxy = &httputil.ReverseProxy{
				Transport: transport,
				Rewrite: func(p *httputil.ProxyRequest) {
					if rc.StripPrefix && rc.Prefix != "/" {
						p.Out.URL.Path = strings.TrimPrefix(p.Out.URL.Path, rc.Prefix)
						if p.Out.URL.Path == "" {
							p.Out.URL.Path = "/"
						}
						p.Out.URL.RawPath = ""
					}
					p.SetURL(target)
					for h := range p.Out.Header {
						if strings.HasPrefix(strings.ToLower(h), "x-forwarded-") {
							p.Out.Header.Del(h)
						}
					}
					p.SetXForwarded()
					p.Out.Header.Set("X-Forwarded-For", clientFromContext(p.In.Context()))
					for _, h := range []string{"X-Api-Key", "Proxy-Authorization", "Forwarded", "X-Original-URL", "X-Rewrite-URL", "X-Real-IP"} {
						p.Out.Header.Del(h)
					}
					p.Out.Header.Set("X-Request-ID", requestID(p.In.Context()))
					p.Out.Trailer = nil
					p.Out.Header.Del("Trailer")
				},
				ModifyResponse: func(resp *http.Response) error {
					resp.Header.Del("X-Request-ID")
					resp.Header.Del("X-Api-Key")
					if outcome, ok := resp.Request.Context().Value(transferKey{}).(*transferOutcome); ok {
						resp.Body = observedBody{resp.Body, outcome}
					}
					return nil
				},
				ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
					status := http.StatusBadGateway
					if errors.Is(err, context.DeadlineExceeded) || errors.Is(r.Context().Err(), context.DeadlineExceeded) {
						status = http.StatusGatewayTimeout
					}
					writeError(w, status, requestID(r.Context()))
				},
				ErrorLog: slog.NewLogLogger(slog.NewJSONHandler(io.Discard, nil), slog.LevelError),
			}
			rt.pool.endpoints = append(rt.pool.endpoints, ep)
		}
		g.routes = append(g.routes, rt)
	}
	sort.Slice(g.routes, func(i, j int) bool { return len(g.routes[i].config.Prefix) > len(g.routes[j].config.Prefix) })
	return g, nil
}

// Close follows shutdown of request serving and StartHealthChecks.
func (g *Gateway) Close() {
	if g.healthCancel != nil {
		g.healthCancel()
		g.healthWG.Wait()
	}
	g.transport.CloseIdleConnections()
}

// transferOutcome records upstream body-read failures separately from
// downstream write failures. A response may have already sent its status.
type transferOutcome struct{ readFailed bool }
type transferKey struct{}

type observedBody struct {
	io.ReadCloser
	outcome *transferOutcome
}

func (b observedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		b.outcome.readFailed = true
	}
	return n, err
}

type idKey struct{}

func requestID(ctx context.Context) string {
	value, _ := ctx.Value(idKey{}).(string)
	return value
}

func (g *Gateway) findRoute(p string) *Route {
	for _, route := range g.routes {
		prefix := route.config.Prefix
		if prefix == "/" || p == prefix || strings.HasPrefix(p, prefix+"/") {
			return route
		}
	}
	return nil
}

func allowedMethod(method string, methods []string) bool {
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
	default:
		return false
	}
	if len(methods) == 0 {
		return true
	}
	for _, m := range methods {
		if m == method {
			return true
		}
	}
	return false
}

func methodList(methods []string) string {
	if len(methods) == 0 {
		return "GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS"
	}
	return strings.Join(methods, ", ")
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		writeError(w, http.StatusInternalServerError, "")
		return
	}
	id := hex.EncodeToString(idBytes[:])
	w.Header().Set("X-Request-ID", id)
	r = r.WithContext(context.WithValue(r.Context(), idKey{}, id))
	rw := &statusWriter{ResponseWriter: w}
	name := "_unmatched"
	upstreamIndex := 0
	counter := &g.unmatched
	defer func() {
		status := rw.status
		if status == 0 {
			status = http.StatusOK
		}
		elapsed := time.Since(start)
		counter.observe(status, uint64(elapsed.Nanoseconds()))
		g.logger.Info("request", "request_id", id, "route", name, "upstream_index", upstreamIndex, "method", safeMethod(r.Method), "status", status, "duration_ms", float64(elapsed.Nanoseconds())/1e6, "response_bytes", rw.bytes)
	}()
	ip, err := clientAddress(r, g.trustedProxies)
	if err != nil {
		writeError(rw, http.StatusBadRequest, id)
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), clientKey{}, ip.String()))
	if ok, retry := g.edge.allow(ip.String(), start); !ok {
		rateError(rw, retry, id)
		return
	}
	if r.URL.IsAbs() || r.URL.Host != "" || !safePath(r.URL.Path) || r.URL.EscapedPath() != (&url.URL{Path: r.URL.Path}).EscapedPath() {
		writeError(rw, http.StatusBadRequest, id)
		return
	}
	if _, err := url.ParseQuery(r.URL.RawQuery); err != nil {
		writeError(rw, http.StatusBadRequest, id)
		return
	}
	route := g.findRoute(r.URL.Path)
	if route == nil {
		writeError(rw, http.StatusNotFound, id)
		return
	}
	name = route.config.Name
	counter = &route.metric
	if !allowedMethod(r.Method, route.config.Methods) || r.Header.Get("Upgrade") != "" {
		rw.Header().Set("Allow", methodList(route.config.Methods))
		writeError(rw, http.StatusMethodNotAllowed, id)
		return
	}
	if len(route.allowedClients) > 0 && !containsIP(route.allowedClients, ip) {
		writeError(rw, http.StatusForbidden, id)
		return
	}
	if len(route.keys) > 0 {
		keys := r.Header.Values("X-Api-Key")
		if len(keys) != 1 {
			writeError(rw, http.StatusUnauthorized, id)
			return
		}
		hash := sha256.Sum256([]byte(keys[0]))
		matched := 0
		for _, key := range route.keys {
			matched |= subtle.ConstantTimeCompare(hash[:], key[:])
		}
		if matched != 1 {
			writeError(rw, http.StatusUnauthorized, id)
			return
		}
	}
	if route.jwt == nil {
		if ok, retry := route.limiter.allow(ip.String(), time.Now()); !ok {
			rateError(rw, retry, id)
			return
		}
	}
	if route.inflight != nil {
		select {
		case route.inflight <- struct{}{}:
			defer func() { <-route.inflight }()
		default:
			rw.Header().Set("Retry-After", "1")
			writeError(rw, http.StatusServiceUnavailable, id)
			return
		}
	}
	select {
	case g.inflight <- struct{}{}:
		defer func() { <-g.inflight }()
	default:
		rw.Header().Set("Retry-After", "1")
		writeError(rw, http.StatusServiceUnavailable, id)
		return
	}
	if route.jwt != nil {
		if status := route.jwt.authorize(r); status != 0 {
			if status == http.StatusUnauthorized {
				rw.Header().Set("WWW-Authenticate", "Bearer")
			} else if status == http.StatusServiceUnavailable {
				rw.Header().Set("Retry-After", "5")
			}
			writeError(rw, status, id)
			return
		}
		if ok, retry := route.limiter.allow(ip.String(), time.Now()); !ok {
			rateError(rw, retry, id)
			return
		}
	}
	if r.ContentLength > g.config.MaxBodyBytes {
		writeError(rw, http.StatusRequestEntityTooLarge, id)
		return
	}
	if r.Body != nil && r.Body != http.NoBody {
		reader := http.MaxBytesReader(w, r.Body, g.config.MaxBodyBytes)
		data, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(rw, http.StatusRequestEntityTooLarge, id)
			} else {
				writeError(rw, http.StatusBadRequest, id)
			}
			return
		}
		if len(data) == 0 {
			r.Body = http.NoBody
		} else {
			r.Body = io.NopCloser(bytes.NewReader(data))
		}
		r.ContentLength = int64(len(data))
		r.TransferEncoding = nil
		r.Trailer = nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), route.timeout)
	defer cancel()
	l, ok := route.pool.choose(time.Now())
	if !ok {
		rw.Header().Set("Retry-After", "1")
		writeError(rw, http.StatusServiceUnavailable, id)
		return
	}
	upstreamIndex = l.endpoint.index
	outcome := &transferOutcome{}
	ctx = context.WithValue(ctx, transferKey{}, outcome)
	defer func() {
		// A truncated upstream body or upstream deadline is a failed
		// exchange even if a 2xx status has already reached the client.
		// A client disconnect is not evidence of an unhealthy upstream.
		failed := outcome.readFailed || (rw.status == 0 && errors.Is(ctx.Err(), context.DeadlineExceeded))
		l.finish(time.Now(), !failed && rw.status >= 200 && rw.status < 500, r.Context().Err() == nil && (rw.status != 0 || failed))
	}()
	l.endpoint.proxy.ServeHTTP(rw, r.WithContext(ctx))
}

func safeMethod(m string) string {
	if allowedMethod(m, nil) {
		return m
	}
	return "OTHER"
}

func rateError(w http.ResponseWriter, retry int, id string) {
	w.Header().Set("Retry-After", strconv.Itoa(retry))
	writeError(w, http.StatusTooManyRequests, id)
}
func writeError(w http.ResponseWriter, status int, id string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		Error     string `json:"error"`
		RequestID string `json:"request_id"`
	}{http.StatusText(status), id})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *statusWriter) WriteHeader(n int) {
	if n >= 200 && w.status != 0 {
		return
	}
	if n >= 200 {
		w.status = n
	}
	w.ResponseWriter.WriteHeader(n)
}
func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	return n, err
}

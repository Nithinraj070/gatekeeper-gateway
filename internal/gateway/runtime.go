package gateway

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"time"
)

type generation struct {
	g       *Gateway
	admin   http.Handler
	users   int
	retired bool
}

// Runtime owns policy generations. It swaps only fully validated configurations.
// Active requests retain their original generation until they complete.
type Runtime struct {
	mu                  sync.Mutex
	current             *generation
	closed              bool
	ctx                 context.Context
	cancel              context.CancelFunc
	logger              *slog.Logger
	listen, adminListen string
	tls                 *TLSConfig
	generations         sync.WaitGroup
	watchers            sync.WaitGroup
	watchOnce           sync.Once
}

func NewRuntime(ctx context.Context, g *Gateway) *Runtime {
	ctx, cancel := context.WithCancel(ctx)
	rt := &Runtime{ctx: ctx, cancel: cancel, logger: g.logger, listen: g.config.Listen, adminListen: g.config.AdminListen, tls: g.config.TLS}
	g.StartHealthChecks(ctx)
	rt.current = &generation{g: g, admin: g.AdminHandler()}
	rt.generations.Add(1)
	return rt
}

func (rt *Runtime) acquire() (*generation, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closed {
		return nil, false
	}
	gen := rt.current
	gen.users++
	return gen, true
}
func (rt *Runtime) release(gen *generation) {
	rt.mu.Lock()
	gen.users--
	dispose := gen.retired && gen.users == 0
	rt.mu.Unlock()
	if dispose {
		rt.dispose(gen)
	}
}
func (rt *Runtime) dispose(gen *generation) {
	gen.g.Close()
	rt.generations.Done()
}
func (rt *Runtime) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	gen, ok := rt.acquire()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "")
		return
	}
	defer rt.release(gen)
	gen.g.ServeHTTP(w, r)
}
func (rt *Runtime) AdminHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gen, ok := rt.acquire()
		if !ok {
			http.Error(w, "gateway stopped", http.StatusServiceUnavailable)
			return
		}
		defer rt.release(gen)
		gen.admin.ServeHTTP(w, r)
	})
}

// Replace installs new route policies without changing listeners or TLS
// certificates. Metrics, quotas and health state belong to the new generation.
// The caller is responsible for atomically writing complete configuration files.
func (rt *Runtime) Replace(c Config) error {
	c.Routes = append([]RouteConfig(nil), c.Routes...)
	if err := c.Validate(); err != nil {
		return err
	}
	if c.Listen != rt.listen || c.AdminListen != rt.adminListen || !reflect.DeepEqual(c.TLS, rt.tls) {
		return fmt.Errorf("listen addresses and TLS configuration require restart")
	}
	next, err := New(c, rt.logger)
	if err != nil {
		return err
	}
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		next.Close()
		return fmt.Errorf("gateway is closed")
	}
	next.StartHealthChecks(rt.ctx)
	rt.generations.Add(1)
	old := rt.current
	rt.current = &generation{g: next, admin: next.AdminHandler()}
	old.retired = true
	dispose := old.users == 0
	rt.mu.Unlock()
	if dispose {
		rt.dispose(old)
	}
	return nil
}

// WatchFile polls an explicitly selected local file. Invalid updates leave
// the last valid generation active. A failed revision is logged just once.
func (rt *Runtime) WatchFile(path string, interval time.Duration, previous [sha256.Size]byte) {
	if interval <= 0 {
		return
	}
	rt.watchOnce.Do(func() {
		rt.mu.Lock()
		if rt.closed {
			rt.mu.Unlock()
			return
		}
		rt.watchers.Add(1)
		rt.mu.Unlock()
		go func() {
			defer rt.watchers.Done()
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			var lastErr string
			for {
				select {
				case <-rt.ctx.Done():
					return
				case <-ticker.C:
				}
				c, sum, err := ReadConfigSnapshot(path)
				if err != nil {
					if err.Error() != lastErr {
						rt.logger.Warn("configuration unchanged", "reason", err.Error())
						lastErr = err.Error()
					}
					continue
				}
				lastErr = ""
				if sum == previous {
					continue
				}
				previous = sum
				if err := rt.Replace(c); err != nil {
					rt.logger.Warn("configuration unchanged", "reason", err.Error())
					continue
				}
				rt.logger.Info("configuration reloaded", "routes", len(c.Routes))
			}
		}()
	})
}

// Close is called after HTTP serving has drained or cancelled active requests.
func (rt *Runtime) Close() {
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		return
	}
	rt.closed = true
	rt.cancel()
	gen := rt.current
	gen.retired = true
	dispose := gen.users == 0
	rt.mu.Unlock()
	if dispose {
		rt.dispose(gen)
	}
	rt.watchers.Wait()
	rt.generations.Wait()
}

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Nithinraj070/gatekeeper-gateway/internal/gateway"
)

var version = "0.1.0-dev"

func main() {
	file := flag.String("config", "configs/gatekeeper.json", "JSON configuration path")
	check := flag.Bool("check", false, "validate configuration and required environment secrets, then exit")
	show := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *show {
		fmt.Println(version)
		return
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(*file, *check, logger); err != nil {
		logger.Error("gatekeeper stopped", "error", err.Error())
		os.Exit(1)
	}
}

func run(file string, check bool, logger *slog.Logger) error {
	c, err := gateway.ReadConfig(file)
	if err != nil {
		return err
	}
	g, err := gateway.New(c, logger)
	if err != nil {
		return err
	}
	defer g.Close()
	var tlsConfig *tls.Config
	if c.TLS != nil {
		pair, err := tls.LoadX509KeyPair(c.TLS.CertFile, c.TLS.KeyFile)
		if err != nil {
			return fmt.Errorf("TLS certificate or key is invalid: %w", err)
		}
		tlsConfig = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	}
	if check {
		fmt.Println("configuration valid")
		return nil
	}
	public, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return err
	}
	defer public.Close()
	admin, err := net.Listen("tcp", c.AdminListen)
	if err != nil {
		return err
	}
	defer admin.Close()
	publicServer := &http.Server{Handler: g, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 145 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10, TLSConfig: tlsConfig}
	adminServer := &http.Server{Handler: g.AdminHandler(), ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	g.StartHealthChecks(ctx)
	errs := make(chan error, 2)
	go func() {
		if tlsConfig != nil {
			errs <- publicServer.ServeTLS(public, "", "")
		} else {
			errs <- publicServer.Serve(public)
		}
	}()
	go func() { errs <- adminServer.Serve(admin) }()
	logger.Info("listening", "public", public.Addr().String(), "admin", admin.Addr().String(), "version", version)
	var serveErr error
	select {
	case <-ctx.Done():
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr = err
		}
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Stop admitting work on both listeners immediately, then drain active requests.
	done := make(chan error, 2)
	go func() { done <- publicServer.Shutdown(shutdown) }()
	go func() { done <- adminServer.Shutdown(shutdown) }()
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil && serveErr == nil {
			serveErr = err
		}
	}
	publicServer.Close()
	adminServer.Close()
	return serveErr
}

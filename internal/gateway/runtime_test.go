package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func runtimeRequest(rt *Runtime, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w
}

func TestRuntimeReloadPreservesInFlightGeneration(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-release; fmt.Fprint(w, "old") }))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "new") }))
	defer b.Close()
	old := build(t, configFor(a.URL), nil)
	rt := NewRuntime(context.Background(), old)
	defer rt.Close()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- runtimeRequest(rt, "/api") }()
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("request did not start")
	}
	if err := rt.Replace(configFor(b.URL)); err != nil {
		close(release)
		t.Fatal(err)
	}
	w := runtimeRequest(rt, "/api")
	close(release)
	wantStatus(t, w, 200)
	if w.Body.String() != "new" {
		t.Fatal("new requests did not switch")
	}
	previous := <-done
	wantStatus(t, previous, 200)
	if previous.Body.String() != "old" {
		t.Fatal("active request was not preserved")
	}
	invalid := configFor(b.URL)
	invalid.Listen = "127.0.0.1:9001"
	if err := rt.Replace(invalid); err == nil {
		t.Fatal("listener change unexpectedly accepted")
	}
	invalid = configFor(b.URL)
	invalid.Routes[0].APIKeyEnv = "GATEKEEPER_TEST_MISSING_KEY"
	t.Setenv("GATEKEEPER_TEST_MISSING_KEY", "")
	if err := rt.Replace(invalid); err == nil {
		t.Fatal("missing key unexpectedly accepted")
	}
	if runtimeRequest(rt, "/api").Body.String() != "new" {
		t.Fatal("invalid update changed live routes")
	}
}

func TestConfigWatcherRejectsBadRevision(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") }))
	defer up.Close()
	c := configFor(up.URL)
	path := filepath.Join(t.TempDir(), "config.json")
	write := func(config Config) {
		b, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(c)
	loaded, sum, err := ReadConfigSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	g := build(t, loaded, nil)
	rt := NewRuntime(context.Background(), g)
	defer rt.Close()
	rt.WatchFile(path, 20*time.Millisecond, sum)
	if err := os.WriteFile(path, []byte("{invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	wantStatus(t, runtimeRequest(rt, "/api"), 200)
	c.Routes[0].Prefix = "/reloaded"
	write(c)
	waitFor(t, func() bool { return runtimeRequest(rt, "/reloaded").Code == 200 })
	wantStatus(t, runtimeRequest(rt, "/api"), 404)
}

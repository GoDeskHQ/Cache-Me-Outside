package host

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestImageTag(t *testing.T) {
	cases := map[string]string{
		"registry.example/cmod:1.0.0":      "registry.example/cmod:2.0.0",
		"registry.example:5000/a/cmod":     "registry.example:5000/a/cmod:2.0.0",
		"registry.example/cmod@sha256:abc": "registry.example/cmod:2.0.0",
	}
	for in, want := range cases {
		if got, err := ImageTag(in, "2.0.0"); err != nil || got != want {
			t.Fatalf("%s: %s %v", in, got, err)
		}
	}
	if _, err := ImageTag("x/cmod", "1.0:bad"); err == nil {
		t.Fatal("bad version accepted")
	}
	if TagOf("registry.example:5000/cmod:1.4.0") != "1.4.0" || TagOf("registry.example:5000/cmod") != "" {
		t.Fatal("TagOf")
	}
}

func TestUpgradeRollsBackOnFailedHealth(t *testing.T) {
	h, _ := initHost(t)
	if _, err := h.SetEnv("CMO_IMAGE", "registry.example/cmod:1.0.0"); err != nil {
		t.Fatal(err)
	}
	h.Health = func(context.Context) error { return errors.New("health returned 503") }
	err := h.Upgrade(context.Background(), "registry.example/cmod:2.0.0")
	if err == nil || !strings.Contains(err.Error(), "rolled back") || !strings.Contains(err.Error(), "503") {
		t.Fatal(err)
	}
	env, _ := os.ReadFile(filepath.Join(h.Dir, ".env"))
	if !strings.Contains(string(env), "CMO_IMAGE=registry.example/cmod:1.0.0") || h.Env("CMO_IMAGE") != "registry.example/cmod:1.0.0" {
		t.Fatalf("image not restored: %s", env)
	}
	h.Health = func(context.Context) error { return nil }
	if err := h.Upgrade(context.Background(), "registry.example/cmod:2.0.0"); err != nil || h.Env("CMO_IMAGE") != "registry.example/cmod:2.0.0" {
		t.Fatalf("healthy upgrade: %v", err)
	}
}

func TestHTTPHealth(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n < 3 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	if err := HTTPHealth(srv.URL, 5, 10*time.Millisecond)(context.Background()); err != nil {
		t.Fatal(err)
	}
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer down.Close()
	if err := HTTPHealth(down.URL, 2, time.Millisecond)(context.Background()); err == nil {
		t.Fatal("unhealthy accepted")
	}
}

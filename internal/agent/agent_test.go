package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

type fakeProv struct {
	applied []Desired
	fail    string
}

func (f *fakeProv) Hosts(id string) bool { return id != "elsewhere" }
func (f *fakeProv) Apply(_ context.Context, d Desired) error {
	if d.ID == f.fail {
		return io.ErrUnexpectedEOF
	}
	f.applied = append(f.applied, d)
	return nil
}
func (f *fakeProv) Observe(_ context.Context, d Desired) (Observed, error) {
	return Observed{Status: d.Status, Keys: 7}, nil
}

func TestOnceReconcilesReportsAndHeartbeats(t *testing.T) {
	var mu sync.Mutex
	var report map[string]any
	var beat map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer node-secret" {
			w.WriteHeader(401)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/nodes/desired":
			io.WriteString(w, `{"instances":[{"id":"aaa","name":"one","status":"running","memory_mb":256,"eviction_policy":"allkeys-lru","config_json":"{}","encryption_provider":"encryptoglyph","encryption_key_ref":"ref-9"},{"id":"bbb","name":"two","status":"stopped","memory_mb":64,"eviction_policy":"noeviction","config_json":"{}","encryption_provider":"none"},{"id":"elsewhere","name":"x","status":"running"}]}`)
		case "/api/nodes/report":
			json.NewDecoder(r.Body).Decode(&report)
		case "/api/nodes/heartbeat":
			json.NewDecoder(r.Body).Decode(&beat)
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	p := &fakeProv{}
	a := &Agent{Cfg: Config{ServerURL: srv.URL, NodeToken: "node-secret", NodeName: "node-a", Version: "0.3.0", StateDir: dir, EncryptoglyphURL: "https://keys.example"}, Prov: p, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	r, err := a.Once(context.Background())
	if err != nil || r.Hosted != 2 || r.Applied != 2 || !r.Healthy {
		t.Fatalf("%+v %v", r, err)
	}
	if beat["healthy"] != true || beat["name"] != "node-a" {
		t.Fatalf("heartbeat %v", beat)
	}
	if n := len(report["instances"].([]any)); n != 2 {
		t.Fatalf("report %v", report)
	}
	b, err := os.ReadFile(filepath.Join(dir, "aaa.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rc RuntimeConfig
	_ = json.Unmarshal(b, &rc)
	if rc.EncryptionKeyRef != "ref-9" || rc.EncryptoglyphURL != "https://keys.example" {
		t.Fatalf("runtime %+v", rc)
	}
	if st, _ := os.Stat(filepath.Join(dir, "aaa.json")); st.Mode().Perm() != 0o600 {
		t.Fatalf("runtime config mode %v", st.Mode())
	}
	p.fail = "aaa"
	r, _ = a.Once(context.Background())
	if r.Failed != 1 || r.Healthy || beat["healthy"] != false {
		t.Fatalf("failure not reported: %+v %v", r, beat)
	}
}

func TestOnceServerDown(t *testing.T) {
	a := &Agent{Cfg: Config{ServerURL: "http://127.0.0.1:1", NodeToken: "x", NodeName: "n"}, Prov: &fakeProv{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if _, err := a.Once(context.Background()); err == nil {
		t.Fatal("expected error")
	}
}

func TestFromInfo(t *testing.T) {
	o := FromInfo(map[string]string{"used_memory": "2048", "maxmemory": "4096", "connected_clients": "3", "instantaneous_ops_per_sec": "12", "keyspace_hits": "90", "keyspace_misses": "10", "db0": "keys=5,expires=0,avg_ttl=0", "db1": "keys=2,expires=1"})
	if o.UsedMemoryBytes != 2048 || o.Keys != 7 || o.HitRatio != 0.9 || o.ConnectedClients != 3 {
		t.Fatalf("%+v", o)
	}
}

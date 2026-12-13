package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type snapProv struct {
	fakeProv
	saved []string
}

func (s *snapProv) Snapshot(_ context.Context, d Desired) (string, string) {
	s.saved = append(s.saved, d.ID)
	return "completed", "background save finished"
}

func TestOnceRunsPendingSnapshots(t *testing.T) {
	var mu sync.Mutex
	reports := map[string]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/nodes/desired":
			io.WriteString(w, `{"instances":[{"id":"aaa","name":"one","status":"running"},{"id":"bbb","name":"two","status":"stopped"},{"id":"elsewhere","name":"x","status":"running"}],"snapshots":[{"id":"s1","instance_id":"aaa"},{"id":"s2","instance_id":"bbb"},{"id":"s3","instance_id":"elsewhere"},{"id":"../bad","instance_id":"aaa"}]}`)
		case "/api/nodes/heartbeat":
			w.WriteHeader(204)
		case "/api/nodes/report":
		default:
			var m map[string]any
			json.NewDecoder(r.Body).Decode(&m)
			reports[r.URL.Path] = m
		}
	}))
	defer srv.Close()
	p := &snapProv{}
	a := &Agent{Cfg: Config{ServerURL: srv.URL, NodeToken: "t", NodeName: "node-a"}, Prov: p, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if _, err := a.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(p.saved) != 1 || p.saved[0] != "aaa" {
		t.Fatalf("saved %v", p.saved)
	}
	if got := reports["/api/nodes/snapshots/s1"]; got["status"] != "completed" || got["node"] != "node-a" {
		t.Fatalf("s1 report %v", reports)
	}
	if got := reports["/api/nodes/snapshots/s2"]; got["status"] != "failed" {
		t.Fatalf("stopped instance must fail honestly: %v", reports)
	}
	if len(reports) != 2 {
		t.Fatalf("only hosted, valid requests are reported: %v", reports)
	}
}

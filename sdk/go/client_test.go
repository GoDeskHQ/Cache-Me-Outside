package cmo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientMemoryFlow(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":"authentication required"}`))
			return
		}
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		switch r.Method + " " + r.URL.Path {
		case "POST /api/memory/banks":
			w.WriteHeader(201)
			w.Write([]byte(`{"name":"proj"}`))
		case "POST /api/memory/banks/proj/memories":
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			if in["kind"] != "decision" || in["key"] != "db" {
				w.WriteHeader(400)
				return
			}
			w.WriteHeader(201)
			w.Write([]byte(`{"memory":{"id":"m2","kind":"decision","content":"Postgres"},"superseded":"m1"}`))
		case "GET /api/memory/banks/proj/memories":
			w.Write([]byte(`{"memories":[{"id":"m2","kind":"decision","content":"Postgres","score":2}]}`))
		case "GET /api/memory/banks/proj/brief":
			w.Write([]byte(`{"status":{"id":"s","kind":"status","content":"green"},"counts":{"decision":1}}`))
		case "DELETE /api/memory/banks/proj/memories/m2":
			w.WriteHeader(204)
		case "POST /api/memory/banks/proj/checkpoints":
			w.WriteHeader(201)
			w.Write([]byte(`{"id":"c1"}`))
		case "POST /api/memory/banks/proj/checkpoints/c1/restore":
			w.Write([]byte(`{"restored":2,"retired":1}`))
		case "POST /api/instances/i1/snapshots":
			w.WriteHeader(202)
			w.Write([]byte(`{"id":"s1","status":"requested"}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"not found"}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := NewClient(srv.URL+"/", "tok")
	if err := c.CreateBank(ctx, "proj", 30); err != nil {
		t.Fatal(err)
	}
	r, err := c.Remember(ctx, "proj", RememberInput{Kind: "decision", Key: "db", Content: "Postgres"})
	if err != nil || r.Superseded != "m1" {
		t.Fatalf("remember %+v %v", r, err)
	}
	ms, err := c.Recall(ctx, "proj", "postgres", RecallOptions{Kind: "decision", AsOf: 10, Limit: 5})
	if err != nil || len(ms) != 1 || ms[0].Score != 2 {
		t.Fatalf("recall %+v %v", ms, err)
	}
	b, err := c.Brief(ctx, "proj", "s1")
	if err != nil || b.Status.Content != "green" || b.Counts["decision"] != 1 {
		t.Fatalf("brief %+v %v", b, err)
	}
	if err := c.Forget(ctx, "proj", "m2"); err != nil {
		t.Fatal(err)
	}
	id, err := c.Checkpoint(ctx, "proj", "before")
	if err != nil || id != "c1" {
		t.Fatal(id, err)
	}
	if rs, rt, err := c.Restore(ctx, "proj", "c1"); err != nil || rs != 2 || rt != 1 {
		t.Fatal(rs, rt, err)
	}
	if s, err := c.RequestSnapshot(ctx, "i1"); err != nil || s.Status != "requested" {
		t.Fatal(s, err)
	}
	_, err = c.Instances(ctx)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 404 {
		t.Fatalf("want APIError 404, got %v", err)
	}
	if _, err := NewClient(srv.URL, "bad").Instances(ctx); !errors.As(err, &ae) || ae.Status != 401 || ae.Message != "authentication required" {
		t.Fatalf("want 401, got %v", err)
	}
	if seen[2] != "GET /api/memory/banks/proj/memories?as_of=10&kind=decision&limit=5&q=postgres" {
		t.Fatalf("recall query: %s", seen[2])
	}
}

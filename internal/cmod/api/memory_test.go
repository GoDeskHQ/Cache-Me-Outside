package api

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
)

func TestMemoryBanksAndOwnership(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("mem@cache.example")
	other := e.user("mem-other@cache.example")
	e.client().do("GET", "/api/memory/banks", nil).want(t, 401)
	u.do("POST", "/api/memory/banks", map[string]any{"name": "X"}).want(t, 400)
	b := u.do("POST", "/api/memory/banks", map[string]any{"name": "project-a", "retention_days": 30}).want(t, 201)
	u.do("POST", "/api/memory/banks", map[string]any{"name": "project-a"}).want(t, 409)
	if b.m["name"] != "project-a" {
		t.Fatalf("bank: %s", b.raw)
	}
	other.do("GET", "/api/memory/banks/project-a/memories", nil).want(t, 404)
	other.do("POST", "/api/memory/banks/project-a/memories", map[string]any{"kind": "fact", "content": "x"}).want(t, 404)
	if n := len(other.do("GET", "/api/memory/banks", nil).want(t, 200).m["banks"].([]any)); n != 0 {
		t.Fatalf("other user sees %d banks", n)
	}
	u.do("PATCH", "/api/memory/banks/project-a", map[string]any{"retention_days": 7}).want(t, 200)
	u.do("DELETE", "/api/memory/banks/project-a", nil).want(t, 400)
	u.do("DELETE", "/api/memory/banks/project-a?confirm=project-a", nil).want(t, 204)
	admin := e.user("admin@cachemeoutside.io")
	a := admin.do("GET", "/api/admin/audit?action=memory.", nil).want(t, 200)
	seen := map[string]bool{}
	for _, raw := range a.m["entries"].([]any) {
		seen[raw.(map[string]any)["action"].(string)] = true
	}
	for _, want := range []string{"memory.bank_create", "memory.bank_update", "memory.bank_delete"} {
		if !seen[want] {
			t.Fatalf("missing audit %s: %v", want, seen)
		}
	}
}

func TestMemorySupersessionRecallBrief(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.MemoryKey = "test-memory-key" })
	u := e.user("agent@cache.example")
	u.do("POST", "/api/memory/banks", map[string]any{"name": "proj"}).want(t, 201)
	base := "/api/memory/banks/proj"
	u.do("POST", base+"/memories", map[string]any{"kind": "bogus", "content": "x"}).want(t, 400)
	u.do("POST", base+"/memories", map[string]any{"kind": "fact", "content": "x", "tags": []string{"Bad Tag"}}).want(t, 400)
	u.do("POST", base+"/memories", map[string]any{"kind": "fact", "content": strings.Repeat("a", 17<<10)}).want(t, 400)

	first := u.do("POST", base+"/memories", map[string]any{"kind": "decision", "key": "db.engine", "content": "Use SQLite for the control plane", "tags": []string{"storage"}, "session": "s1"}).want(t, 201)
	id1 := first.m["memory"].(map[string]any)["id"].(string)
	dup := u.do("POST", base+"/memories", map[string]any{"kind": "decision", "key": "db.engine", "content": "Use SQLite for the control plane"}).want(t, 200)
	if dup.m["duplicate"] != true {
		t.Fatalf("identical write must be a no-op: %s", dup.raw)
	}
	time.Sleep(1100 * time.Millisecond) // as-of has one-second resolution
	cut := time.Now().Unix()
	time.Sleep(1100 * time.Millisecond)
	u.do("POST", base+"/memories", map[string]any{"kind": "decision", "key": "db.engine", "content": "Move to Postgres", "if_match": "stale-id"}).want(t, 409)
	sec := u.do("POST", base+"/memories", map[string]any{"kind": "decision", "key": "db.engine", "content": "Move to Postgres for scale", "if_match": id1, "session": "s1"}).want(t, 201)
	if sec.m["superseded"] != id1 {
		t.Fatalf("supersession: %s", sec.raw)
	}
	u.do("POST", base+"/memories", map[string]any{"kind": "preference", "content": "Answer in short bullet points"}).want(t, 201)
	u.do("POST", base+"/memories", map[string]any{"kind": "status", "content": "Batch 6 in review", "session": "s1"}).want(t, 201)
	u.do("POST", base+"/memories", map[string]any{"kind": "context", "content": "scratch", "ttl_seconds": 1}).want(t, 201)

	live := u.do("GET", base+"/memories?q=postgres", nil).want(t, 200).m["memories"].([]any)
	if len(live) != 1 || !strings.Contains(live[0].(map[string]any)["content"].(string), "Postgres") {
		t.Fatalf("recall: %v", live)
	}
	then := u.do("GET", base+"/memories?key=db.engine&as_of="+itoa(cut), nil).want(t, 200).m["memories"].([]any)
	if len(then) != 1 || then[0].(map[string]any)["id"] != id1 {
		t.Fatalf("as-of recall: %v", then)
	}
	hist := u.do("GET", base+"/memories?key=db.engine&history=true", nil).want(t, 200).m["memories"].([]any)
	if len(hist) != 2 {
		t.Fatalf("history: %v", hist)
	}
	if tagged := u.do("GET", base+"/memories?tag=storage&history=true", nil).want(t, 200).m["memories"].([]any); len(tagged) != 1 {
		t.Fatalf("tag filter: %v", tagged)
	}
	br := u.do("GET", base+"/brief?session=s1", nil).want(t, 200)
	if br.m["status"].(map[string]any)["content"] != "Batch 6 in review" || len(br.m["preferences"].([]any)) != 1 || len(br.m["decisions"].([]any)) != 1 {
		t.Fatalf("brief: %s", br.raw)
	}

	// Sealed at rest: the stored row never holds the plain text.
	raw, err := e.db.MemoryByID(context.Background(), first.m["memory"].(map[string]any)["bank_id"].(string), id1)
	if err != nil {
		t.Fatal(err)
	}
	stored := raw.Content
	if !strings.HasPrefix(stored, "enc:v1:") || strings.Contains(stored, "SQLite") {
		t.Fatalf("memory not sealed: %q", stored)
	}
	got := u.do("GET", base+"/memories/"+id1, nil).want(t, 200)
	if got.m["content"] != "Use SQLite for the control plane" || got.m["superseded_by"] == "" {
		t.Fatalf("get: %s", got.raw)
	}

	time.Sleep(1100 * time.Millisecond)
	sw := u.do("POST", base+"/sweep", nil).want(t, 200)
	if sw.m["removed"].(float64) < 1 {
		t.Fatalf("sweep removed nothing: %s", sw.raw)
	}
	rf := u.do("GET", base+"/reflect", nil).want(t, 200)
	if rf.m["superseded"].(float64) != 1 || rf.m["live"].(float64) != 3 {
		t.Fatalf("reflect: %s", rf.raw)
	}
	u.do("DELETE", base+"/memories/"+id1, nil).want(t, 204)
	u.do("DELETE", base+"/memories/"+id1, nil).want(t, 404)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestMemoryExportImportCheckpointsLocksEval(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("ops@cache.example")
	u.do("POST", "/api/memory/banks", map[string]any{"name": "src"}).want(t, 201)
	u.do("POST", "/api/memory/banks", map[string]any{"name": "dst"}).want(t, 201)
	src := "/api/memory/banks/src"
	u.do("POST", src+"/memories", map[string]any{"kind": "fact", "key": "deploy.target", "content": "Releases ship from GitGoat", "tags": []string{"release"}}).want(t, 201)
	u.do("POST", src+"/memories", map[string]any{"kind": "preference", "content": "Never print secrets"}).want(t, 201)

	ex := u.do("GET", src+"/export", nil).want(t, 200)
	if ex.m["format"] != "cmo-memory-v1" || len(ex.m["memories"].([]any)) != 2 {
		t.Fatalf("export: %s", ex.raw)
	}
	imp := map[string]any{"format": "cmo-memory-v1", "memories": ex.m["memories"]}
	if r := u.do("POST", "/api/memory/banks/dst/import", imp).want(t, 200); r.m["added"].(float64) != 2 {
		t.Fatalf("import: %s", r.raw)
	}
	if r := u.do("POST", "/api/memory/banks/dst/import", imp).want(t, 200); r.m["duplicates"].(float64) != 2 {
		t.Fatalf("re-import must dedupe: %s", r.raw)
	}
	u.do("POST", "/api/memory/banks/dst/import", map[string]any{"format": "other"}).want(t, 400)

	// Checkpoint, change, restore.
	cp := u.do("POST", src+"/checkpoints", map[string]any{"name": "before-change"}).want(t, 201)
	time.Sleep(1100 * time.Millisecond)
	u.do("POST", src+"/memories", map[string]any{"kind": "fact", "key": "deploy.target", "content": "Releases ship from somewhere else"}).want(t, 201)
	u.do("POST", src+"/memories", map[string]any{"kind": "note", "content": "temporary"}).want(t, 201)
	time.Sleep(1100 * time.Millisecond)
	rs := u.do("POST", src+"/checkpoints/"+cp.m["id"].(string)+"/restore", nil).want(t, 200)
	if rs.m["restored"].(float64) != 1 || rs.m["retired"].(float64) != 2 {
		t.Fatalf("restore: %s", rs.raw)
	}
	live := u.do("GET", src+"/memories?key=deploy.target", nil).want(t, 200).m["memories"].([]any)
	if len(live) != 1 || live[0].(map[string]any)["content"] != "Releases ship from GitGoat" {
		t.Fatalf("after restore: %v", live)
	}
	u.do("POST", src+"/checkpoints/missing/restore", nil).want(t, 404)

	// Locks.
	l := u.do("POST", src+"/locks/release-train", map[string]any{"owner": "agent-a", "ttl_seconds": 60}).want(t, 200)
	tok := l.m["token"].(string)
	u.do("POST", src+"/locks/release-train", map[string]any{"owner": "agent-b", "ttl_seconds": 60}).want(t, 409)
	u.do("POST", src+"/locks/release-train", map[string]any{"owner": "agent-a", "token": tok, "ttl_seconds": 120}).want(t, 200)
	if n := len(u.do("GET", src+"/locks", nil).want(t, 200).m["locks"].([]any)); n != 1 {
		t.Fatalf("locks: %d", n)
	}
	u.do("DELETE", src+"/locks/release-train?token=wrong", nil).want(t, 404)
	u.do("DELETE", src+"/locks/release-train?token="+tok, nil).want(t, 204)
	u.do("POST", src+"/locks/release-train", map[string]any{"owner": "agent-b", "ttl_seconds": 60}).want(t, 200)

	// Evaluation harness.
	ev := u.do("POST", src+"/eval", map[string]any{"k": 3, "cases": []map[string]any{{"query": "gitgoat release", "expect": []string{"deploy.target"}}, {"query": "kubernetes", "expect": []string{"nope"}}}}).want(t, 200)
	if ev.m["hit_rate"].(float64) != 0.5 || ev.m["mrr"].(float64) != 0.5 {
		t.Fatalf("eval: %s", ev.raw)
	}

	// MCP tool manifest.
	mt := u.do("GET", "/api/memory/mcp-tools", nil).want(t, 200)
	if len(mt.m["tools"].([]any)) < 5 {
		t.Fatalf("mcp tools: %s", mt.raw)
	}
}

func TestMemoryArtifacts(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("files@cache.example")
	u.do("POST", "/api/memory/banks", map[string]any{"name": "files"}).want(t, 201)
	base := "/api/memory/banks/files/artifacts"
	data := base64.StdEncoding.EncodeToString([]byte("<script>alert(1)</script>"))
	a := u.do("POST", base, map[string]any{"name": "page.html", "data_base64": data}).want(t, 201)
	h := a.m["hash"].(string)
	if len(h) != 64 {
		t.Fatalf("artifact: %s", a.raw)
	}
	u.do("POST", base, map[string]any{"name": "copy.html", "data_base64": data}).want(t, 200) // same bytes, same address
	u.do("POST", base, map[string]any{"name": "../x", "data_base64": data}).want(t, 400)
	u.do("POST", base, map[string]any{"name": "big", "data_base64": base64.StdEncoding.EncodeToString(make([]byte, 600<<10))}).want(t, 400)
	got := u.do("GET", base+"/"+h, nil).want(t, 200)
	if got.h.Get("Content-Type") != "application/octet-stream" || got.h.Get("Content-Disposition") != "attachment" || !strings.Contains(got.raw, "alert") {
		t.Fatalf("artifact download headers: %v", got.h)
	}
	u.do("GET", base+"/nothex", nil).want(t, 400)
	if n := len(u.do("GET", base, nil).want(t, 200).m["artifacts"].([]any)); n != 1 {
		t.Fatalf("artifacts listed: %d", n)
	}
	u.do("DELETE", base+"/"+h, nil).want(t, 204)
	u.do("GET", base+"/"+h, nil).want(t, 404)
}

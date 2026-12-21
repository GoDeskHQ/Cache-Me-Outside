package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/encryption"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

func signHMAC(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestSidekarSnapshotsRESTAndWebhook(t *testing.T) {
	now := time.Unix(1700001000, 0)
	e := newEnv(t, func(c *config.Config) {
		c.SnapshotWebhookSecret = "default-hook-secret"
		c.SnapshotWebhookSecrets = map[string]string{"gitgoat": "gg-hook-secret"}
		c.SnapshotWebhookReplaySeconds = 300
	})
	e.db.Now = func() time.Time { return now }

	u := e.user("snap@cache.example")
	other := e.user("snap-other@cache.example")

	// Auth required
	e.client().do("GET", "/api/snapshots", nil).want(t, 401)

	// PUT snapshot
	r := u.do("PUT", "/api/snapshots/cache-me-outside", map[string]any{
		"open_prs":          3,
		"last_green_commit": "15c4a8a91",
		"live_version":      "v0.1.0-rc.7",
		"health":            "healthy",
		"metadata":          map[string]any{"branch": "unstable"},
		"ttl_seconds":       120,
	}).want(t, 200)
	if r.m["stale"] != false || r.m["live_version"] != "v0.1.0-rc.7" {
		t.Fatalf("unexpected put response: %s", r.raw)
	}

	// GET fresh
	now = now.Add(30 * time.Second)
	g := u.do("GET", "/api/snapshots/cache-me-outside", nil).want(t, 200)
	if g.m["stale"] != false || int64(g.m["freshness_age_seconds"].(float64)) != 30 {
		t.Fatalf("unexpected fresh get: %s", g.raw)
	}

	// Other user gets 404
	other.do("GET", "/api/snapshots/cache-me-outside", nil).want(t, 404)

	// LIST
	l := u.do("GET", "/api/snapshots", nil).want(t, 200)
	if int(l.m["count"].(float64)) != 1 || int(l.m["stale_count"].(float64)) != 0 {
		t.Fatalf("unexpected list: %s", l.raw)
	}

	// Signed webhook: invalid signature rejected
	badPayload := []byte(`{"project":"cache-me-outside","event":"push"}`)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/webhooks/snapshots/invalidate", bytes.NewReader(badPayload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CMO-Signature-256", "sha256=0000000000000000000000000000000000000000000000000000000000000000")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 401 {
		t.Fatalf("expected 401 for bad signature, got %v %v", resp.StatusCode, err)
	}
	resp.Body.Close()

	// Signed webhook: replay timestamp outside tolerance rejected
	oldTS := strconv.FormatInt(now.Unix()-600, 10)
	req, _ = http.NewRequest("POST", e.srv.URL+"/api/webhooks/snapshots/invalidate", bytes.NewReader(badPayload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CMO-Timestamp", oldTS)
	req.Header.Set("X-CMO-Signature-256", signHMAC("default-hook-secret", []byte(oldTS+"."+string(badPayload))))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 401 {
		t.Fatalf("expected 401 for replay timestamp, got %v %v", resp.StatusCode, err)
	}
	resp.Body.Close()

	// Signed webhook: valid GitGoat push payload using per-source secret invalidates snapshot
	ggPayload := []byte(`{"repository":{"name":"cache-me-outside","full_name":"Godeskadmin/cache-me-outside"}}`)
	freshTS := strconv.FormatInt(now.Unix(), 10)
	req, _ = http.NewRequest("POST", e.srv.URL+"/api/webhooks/snapshots/invalidate?source=gitgoat", bytes.NewReader(ggPayload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitGoat-Event", "push")
	req.Header.Set("X-CMO-Timestamp", freshTS)
	req.Header.Set("X-GitGoat-Signature-256", signHMAC("gg-hook-secret", ggPayload))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("expected 200 for valid gitgoat webhook, got %v %v", resp.StatusCode, err)
	}
	resp.Body.Close()

	// Snapshot is now stale
	g2 := u.do("GET", "/api/snapshots/cache-me-outside", nil).want(t, 200)
	if g2.m["stale"] != true {
		t.Fatalf("expected stale=true after webhook invalidation: %s", g2.raw)
	}

	// Refresh and invalidate via API
	u.do("PUT", "/api/snapshots/cache-me-outside", map[string]any{"health": "healthy", "ttl_seconds": 300}).want(t, 200)
	inv := u.do("POST", "/api/snapshots/cache-me-outside/invalidate", nil).want(t, 200)
	if inv.m["stale"] != true {
		t.Fatalf("expected stale=true after API invalidate: %s", inv.raw)
	}

	// DELETE
	u.do("DELETE", "/api/snapshots/cache-me-outside", nil).want(t, 204)
	u.do("GET", "/api/snapshots/cache-me-outside", nil).want(t, 404)
}

func TestSidekarMCPEndpointAndMetrics(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		c.MemoryKey = "mcp-test-secret"
		c.NodeToken = "metrics-node-token"
	})
	u := e.user("mcp@cache.example")
	u.do("POST", "/api/memory/banks", map[string]any{"name": "sidekar"}).want(t, 201)

	// Unauthenticated MCP must be rejected
	e.client().do("POST", "/api/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"}).want(t, 401)

	// initialize
	initRes := u.do("POST", "/api/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"}).want(t, 200)
	resObj := initRes.m["result"].(map[string]any)
	if resObj["protocolVersion"] != mcpProtocolVersion {
		t.Fatalf("unexpected initialize: %s", initRes.raw)
	}

	// tools/list
	listRes := u.do("POST", "/api/mcp", map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"}).want(t, 200)
	tools := listRes.m["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 10 {
		t.Fatalf("expected 10 MCP tools, got %d", len(tools))
	}

	callTool := func(id int, name string, args map[string]any) map[string]any {
		t.Helper()
		r := u.do("POST", "/api/mcp", map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": args},
		}).want(t, 200)
		result := r.m["result"].(map[string]any)
		if result["isError"] == true {
			t.Fatalf("tool %s failed: %s", name, r.raw)
		}
		text := result["content"].([]any)[0].(map[string]any)["text"].(string)
		var out map[string]any
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatalf("tool %s output not json: %s", name, text)
		}
		return out
	}

	// memory_write -> memory_conflict_check -> memory_supersede -> memory_recall -> memory_brief -> memory_checkpoint
	w1 := callTool(3, "memory_write", map[string]any{
		"bank": "sidekar", "kind": "decision", "key": "db.engine", "content": "Use SQLite WAL",
	})
	firstID := w1["memory"].(map[string]any)["id"].(string)

	chk := callTool(4, "memory_conflict_check", map[string]any{
		"bank": "sidekar", "key": "db.engine", "expected_id": firstID,
	})
	if chk["conflict"] != false || chk["live_id"] != firstID {
		t.Fatalf("unexpected conflict check: %+v", chk)
	}

	w2 := callTool(5, "memory_supersede", map[string]any{
		"bank": "sidekar", "key": "db.engine", "kind": "decision", "content": "Use SQLite WAL + Postgres option", "if_match": firstID,
	})
	if w2["superseded"] != firstID {
		t.Fatalf("expected superseded=%s, got %+v", firstID, w2)
	}

	rec := callTool(6, "memory_recall", map[string]any{"bank": "sidekar", "query": "Postgres"})
	if len(rec["memories"].([]any)) != 1 {
		t.Fatalf("expected 1 recalled memory: %+v", rec)
	}

	br := callTool(7, "memory_brief", map[string]any{"bank": "sidekar"})
	if br["bank"] != "sidekar" {
		t.Fatalf("unexpected brief: %+v", br)
	}

	cp := callTool(8, "memory_checkpoint", map[string]any{"bank": "sidekar", "action": "save", "name": "nightly-1"})
	cpID := cp["id"].(string)
	_ = callTool(9, "memory_checkpoint", map[string]any{"bank": "sidekar", "action": "list"})
	_ = callTool(10, "memory_checkpoint", map[string]any{"bank": "sidekar", "action": "restore", "checkpoint_id": cpID})

	// snapshot_set -> snapshot_get -> snapshot_list -> snapshot_invalidate
	_ = callTool(11, "snapshot_set", map[string]any{
		"project": "gitgoat", "open_prs": 1, "live_version": "v1.2.3", "health": "healthy", "ttl_seconds": 600,
	})
	sg := callTool(12, "snapshot_get", map[string]any{"project": "gitgoat"})
	if sg["live_version"] != "v1.2.3" || sg["stale"] != false {
		t.Fatalf("unexpected snapshot_get: %+v", sg)
	}
	sl := callTool(13, "snapshot_list", map[string]any{})
	if int(sl["count"].(float64)) != 1 {
		t.Fatalf("unexpected snapshot_list: %+v", sl)
	}
	si := callTool(14, "snapshot_invalidate", map[string]any{"project": "gitgoat"})
	if si["stale"] != true {
		t.Fatalf("unexpected snapshot_invalidate: %+v", si)
	}

	// Verify Prometheus metrics on /api/admin/metrics
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/admin/metrics", nil)
	req.Header.Set("Authorization", "Bearer metrics-node-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("metrics request failed: %v %v", resp.StatusCode, err)
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	metricsBody := buf.String()
	for _, want := range []string{
		"cmo_sidekar_snapshots_total 1",
		`cmo_sidekar_snapshot_hits_total{result="hit"} 1`,
		`cmo_sidekar_snapshot_invalidations_total{source="mcp"} 1`,
		`cmo_sidekar_mcp_calls_total{method="tools/call",tool="snapshot_set",status="ok"} 1`,
	} {
		if !strings.Contains(metricsBody, want) {
			t.Fatalf("missing metric %q in:\n%s", want, metricsBody)
		}
	}
}

func TestSidekarEncryptoglyphKeyRotation(t *testing.T) {
	egSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/wrap"):
			var req struct {
				Plaintext string `json:"plaintext"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"ciphertext":  base64.StdEncoding.EncodeToString([]byte("eg:" + req.Plaintext)),
				"key_version": "v3",
			})
		case strings.HasSuffix(r.URL.Path, "/unwrap"):
			var req struct {
				Ciphertext string `json:"ciphertext"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			raw, _ := base64.StdEncoding.DecodeString(req.Ciphertext)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"plaintext": strings.TrimPrefix(string(raw), "eg:"),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer egSrv.Close()

	e := newEnv(t, func(c *config.Config) {
		c.MemoryKey = "old-local-key"
	})
	u := e.user("kms@cache.example")
	u.do("POST", "/api/memory/banks", map[string]any{"name": "vault"}).want(t, 201)
	u.do("POST", "/api/memory/banks/vault/memories", map[string]any{
		"kind": "fact", "key": "secret.note", "content": "encrypted before rotation",
	}).want(t, 201)

	// Switch server to Encryptoglyph with local fallback
	e.s.MemKey = encryption.NewMemoryKeyProvider(encryption.MemoryKeyConfig{
		LocalKey:           "old-local-key",
		EncryptoglyphURL:   egSrv.URL,
		EncryptoglyphToken: "eg-tok",
		EncryptoglyphKeyID: "kek-sidekar-prod",
		HTTP:               egSrv.Client(),
	})

	// Legacy record still readable before rotation
	rec := u.do("GET", "/api/memory/banks/vault/memories?key=secret.note", nil).want(t, 200)
	mems := rec.m["memories"].([]any)
	if len(mems) != 1 || mems[0].(map[string]any)["content"] != "encrypted before rotation" {
		t.Fatalf("failed reading legacy record with fallback: %s", rec.raw)
	}

	// Rotate keys -> re-wraps into enc:eg1:
	rot := u.do("POST", "/api/memory/rotate-key", map[string]any{"bank": "vault"}).want(t, 200)
	if rot.m["provider"] != "encryptoglyph" || int(rot.m["records_rotated"].(float64)) != 1 {
		t.Fatalf("unexpected rotate response: %s", rot.raw)
	}

	// Verify raw DB row now has enc:eg1: prefix
	usr, err := e.db.UserByEmail(context.Background(), "kms@cache.example")
	if err != nil {
		t.Fatal(err)
	}
	bank, err := e.db.Bank(context.Background(), usr.ID, "vault")
	if err != nil {
		t.Fatal(err)
	}
	rawMems, err := e.db.Memories(context.Background(), bank.ID, store.MemoryQuery{History: true})
	if err != nil || len(rawMems) != 1 {
		t.Fatalf("raw memories: %v %d", err, len(rawMems))
	}
	if !strings.HasPrefix(rawMems[0].Content, encryption.EncryptoglyphSealedPrefix) {
		t.Fatalf("expected enc:eg1: prefix after rotation, got %q", rawMems[0].Content)
	}

	// Still readable after rotation even without local fallback
	e.s.MemKey = encryption.NewMemoryKeyProvider(encryption.MemoryKeyConfig{
		EncryptoglyphURL:   egSrv.URL,
		EncryptoglyphToken: "eg-tok",
		EncryptoglyphKeyID: "kek-sidekar-prod",
		HTTP:               egSrv.Client(),
	})
	rec2 := u.do("GET", "/api/memory/banks/vault/memories?key=secret.note", nil).want(t, 200)
	if rec2.m["memories"].([]any)[0].(map[string]any)["content"] != "encrypted before rotation" {
		t.Fatalf("failed reading rotated record: %s", rec2.raw)
	}
}

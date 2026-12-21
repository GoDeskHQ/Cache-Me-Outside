package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/encryption"
)

func TestCLISnapshotSidekarAndAutosave(t *testing.T) {
	var seenMCP, seenRotate, seenCheckpoint int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cmo_pat_test" {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == "PUT" && r.URL.Path == "/api/snapshots/cmo":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "cmo", "health": "healthy", "ttl_seconds": 300, "stale": false,
			})
		case r.Method == "GET" && r.URL.Path == "/api/snapshots/cmo":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "cmo", "health": "healthy", "live_version": "v0.1.0", "open_prs": 1, "ttl_seconds": 300, "freshness_age_seconds": 12, "stale": false,
			})
		case r.Method == "GET" && r.URL.Path == "/api/snapshots":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"snapshots":   []map[string]any{{"project": "cmo", "health": "healthy", "live_version": "v0.1.0", "open_prs": 1, "ttl_seconds": 300, "freshness_age_seconds": 12, "stale": false}},
				"count":       1,
				"stale_count": 0,
			})
		case r.Method == "POST" && r.URL.Path == "/api/snapshots/cmo/invalidate":
			_ = json.NewEncoder(w).Encode(map[string]any{"project": "cmo", "stale": true})
		case r.Method == "DELETE" && r.URL.Path == "/api/snapshots/cmo":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "POST" && r.URL.Path == "/api/mcp":
			seenMCP++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": 1, "result": map[string]any{"protocolVersion": "2024-11-05"},
			})
		case r.Method == "GET" && r.URL.Path == "/api/memory/banks":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"banks": []map[string]any{{"name": "alpha"}},
			})
		case r.Method == "POST" && r.URL.Path == "/api/memory/banks/alpha/checkpoints":
			seenCheckpoint++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "cp-1", "name": "autosave"})
		case r.Method == "GET" && r.URL.Path == "/api/memory/banks/alpha/export":
			_ = json.NewEncoder(w).Encode(map[string]any{"format": "cmo-memory-v1", "memories": []any{}})
		case r.Method == "POST" && r.URL.Path == "/api/memory/rotate-key":
			seenRotate++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"provider": "encryptoglyph", "key_id": "kek-1", "banks_processed": 1, "records_rotated": 4,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	baseEnv := func(extra map[string]string) func(string) string {
		m := map[string]string{
			"CMO_SERVER": srv.URL,
			"CMO_TOKEN":  "cmo_pat_test",
		}
		for k, v := range extra {
			m[k] = v
		}
		return func(k string) string { return m[k] }
	}

	runCLI := func(args []string, stdin string, extraEnv map[string]string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := run(args, env{
			in:     strings.NewReader(stdin),
			out:    &out,
			err:    &errBuf,
			getenv: baseEnv(extraEnv),
		})
		return code, out.String(), errBuf.String()
	}

	// Snapshot CLI commands
	for _, tc := range [][]string{
		{"snapshot", "set", "cmo", "--health", "healthy", "--open-prs", "1", "--json"},
		{"snapshot", "get", "cmo", "--json"},
		{"snapshot", "list", "--json"},
		{"snapshot", "invalidate", "cmo", "--json"},
		{"snapshot", "delete", "cmo", "--json"},
	} {
		code, out, errStr := runCLI(tc, "", nil)
		if code != 0 {
			t.Fatalf("cmd %v failed (%d): out=%s err=%s", tc, code, out, errStr)
		}
	}

	// SideKar connect (HTTP MCP & stdio)
	code, out, errStr := runCLI([]string{"sidekar", "connect", "--json"}, "", nil)
	if code != 0 || !strings.Contains(out, "/api/mcp") {
		t.Fatalf("sidekar connect failed: code=%d out=%s err=%s", code, out, errStr)
	}
	code, out, errStr = runCLI([]string{"sidekar", "connect", "--format", "stdio", "--json"}, "", nil)
	if code != 0 || !strings.Contains(out, "bridge") {
		t.Fatalf("sidekar connect stdio failed: code=%d out=%s err=%s", code, out, errStr)
	}

	// SideKar stdio-to-HTTP bridge
	code, out, errStr = runCLI([]string{"sidekar", "bridge"}, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`+"\n", nil)
	if code != 0 || seenMCP != 1 || !strings.Contains(out, "2024-11-05") {
		t.Fatalf("sidekar bridge failed: code=%d seenMCP=%d out=%s err=%s", code, seenMCP, out, errStr)
	}

	// Memory autosave (encrypted bundle to disk)
	outFile := filepath.Join(t.TempDir(), "nightly.json")
	code, out, errStr = runCLI(
		[]string{"memory", "autosave", "--all", "--out", outFile, "--encrypt-key-env", "CMO_AUTOSAVE_KEY", "--json"},
		"",
		map[string]string{"CMO_AUTOSAVE_KEY": "nightly-secret-passphrase"},
	)
	if code != 0 || seenCheckpoint != 1 {
		t.Fatalf("autosave failed: code=%d cp=%d out=%s err=%s", code, seenCheckpoint, out, errStr)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	var encEnv struct {
		Format     string `json:"format"`
		Ciphertext string `json:"ciphertext"`
	}
	if err := json.Unmarshal(raw, &encEnv); err != nil || encEnv.Format != "cmo-sidekar-autosave-enc-v1" {
		t.Fatalf("unexpected encrypted autosave file: %s", string(raw))
	}
	plain, err := encryption.NewLocalMemoryKeyProvider("nightly-secret-passphrase").Open(t.Context(), encEnv.Ciphertext)
	if err != nil || !strings.Contains(plain, "cmo-sidekar-autosave-v1") {
		t.Fatalf("failed decrypting autosave bundle: err=%v plain=%s", err, plain)
	}

	// Memory rotate-key
	code, out, errStr = runCLI([]string{"memory", "rotate-key", "--bank", "alpha", "--json"}, "", nil)
	if code != 0 || seenRotate != 1 || !strings.Contains(out, "encryptoglyph") {
		t.Fatalf("rotate-key failed: code=%d rot=%d out=%s err=%s", code, seenRotate, out, errStr)
	}
}

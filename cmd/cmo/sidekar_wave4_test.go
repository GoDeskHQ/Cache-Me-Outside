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

	// The stdio config must work as generated: expand ${NAME} the way an MCP
	// client does, then run the bridge with only that env block.
	code, out, errStr = runCLI([]string{"sidekar", "connect", "--format", "stdio", "--token-env", "SIDEKAR_PAT", "--json"}, "", nil)
	if code != 0 {
		t.Fatalf("sidekar connect stdio --token-env failed: code=%d out=%s err=%s", code, out, errStr)
	}
	var stdioCfg struct {
		MCPServers map[string]struct {
			Args []string          `json:"args"`
			Env  map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(out), &stdioCfg); err != nil {
		t.Fatalf("stdio config is not JSON: %v\n%s", err, out)
	}
	clientEnv := map[string]string{"SIDEKAR_PAT": "cmo_pat_test"}
	childEnv := map[string]string{}
	for k, v := range stdioCfg.MCPServers["sidekar"].Env {
		childEnv[k] = os.Expand(v, func(n string) string { return clientEnv[n] })
	}
	var bridgeOut, bridgeErr bytes.Buffer
	before := seenMCP
	code = run(stdioCfg.MCPServers["sidekar"].Args, env{
		in:     strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n"),
		out:    &bridgeOut,
		err:    &bridgeErr,
		getenv: func(k string) string { return childEnv[k] },
	})
	if code != 0 || seenMCP != before+1 || !strings.Contains(bridgeOut.String(), "2024-11-05") {
		t.Fatalf("bridge from generated stdio config failed: code=%d out=%s err=%s", code, bridgeOut.String(), bridgeErr.String())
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

func TestSidekarConnectTokenPlaceholder(t *testing.T) {
	const srvURL = "https://cmo.example.test"
	connect := func(t *testing.T, extra ...string) map[string]any {
		t.Helper()
		var out, errBuf bytes.Buffer
		args := append([]string{"sidekar", "connect", "--json"}, extra...)
		code := run(args, env{
			in:     strings.NewReader(""),
			out:    &out,
			err:    &errBuf,
			getenv: func(k string) string { return map[string]string{"CMO_SERVER": srvURL}[k] },
		})
		if code != 0 {
			t.Fatalf("%v failed (%d): out=%s err=%s", args, code, out.String(), errBuf.String())
		}
		if strings.Contains(out.String(), "envName") || strings.Contains(out.String(), `" + `) {
			t.Fatalf("%v leaked Go source text into the config: %s", args, out.String())
		}
		var cfg map[string]any
		if err := json.Unmarshal(out.Bytes(), &cfg); err != nil {
			t.Fatalf("%v: invalid JSON: %v\n%s", args, err, out.String())
		}
		return cfg["mcpServers"].(map[string]any)["sidekar"].(map[string]any)
	}
	header := func(s map[string]any) string {
		return s["headers"].(map[string]any)["Authorization"].(string)
	}
	envBlock := func(s map[string]any) map[string]string {
		m := map[string]string{}
		for k, v := range s["env"].(map[string]any) {
			m[k] = v.(string)
		}
		return m
	}

	t.Run("http default", func(t *testing.T) {
		s := connect(t)
		if got := header(s); got != "Bearer ${CMO_TOKEN}" {
			t.Fatalf("Authorization = %q, want %q", got, "Bearer ${CMO_TOKEN}")
		}
		if s["url"] != srvURL+"/api/mcp" || s["type"] != "http" {
			t.Fatalf("unexpected http config: %v", s)
		}
	})
	t.Run("http custom token env", func(t *testing.T) {
		if got := header(connect(t, "--token-env", "SIDEKAR_PAT")); got != "Bearer ${SIDEKAR_PAT}" {
			t.Fatalf("Authorization = %q, want %q", got, "Bearer ${SIDEKAR_PAT}")
		}
	})
	t.Run("stdio default", func(t *testing.T) {
		got := envBlock(connect(t, "--format", "stdio"))
		want := map[string]string{"CMO_TOKEN": "${CMO_TOKEN}", "CMO_SERVER": srvURL}
		if len(got) != len(want) || got["CMO_TOKEN"] != want["CMO_TOKEN"] || got["CMO_SERVER"] != want["CMO_SERVER"] {
			t.Fatalf("env = %v, want %v", got, want)
		}
	})
	t.Run("stdio custom token env", func(t *testing.T) {
		got := envBlock(connect(t, "--format", "stdio", "--token-env", "SIDEKAR_PAT"))
		if got["CMO_TOKEN"] != "${SIDEKAR_PAT}" || got["CMO_SERVER"] != srvURL || len(got) != 2 {
			t.Fatalf("env = %v, want CMO_TOKEN=${SIDEKAR_PAT} and CMO_SERVER=%s", got, srvURL)
		}
	})
	t.Run("text output", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := run([]string{"sidekar", "connect"}, env{in: strings.NewReader(""), out: &out, err: &errBuf,
			getenv: func(k string) string { return map[string]string{"CMO_SERVER": srvURL}[k] }})
		if code != 0 || !strings.Contains(out.String(), `"Authorization": "Bearer ${CMO_TOKEN}"`) {
			t.Fatalf("text output missing header: code=%d out=%s err=%s", code, out.String(), errBuf.String())
		}
	})
	for _, bad := range []string{"1TOKEN", "CMO-TOKEN", "A B", "${X}", `X"Y`} {
		var out, errBuf bytes.Buffer
		code := run([]string{"sidekar", "connect", "--token-env", bad}, env{in: strings.NewReader(""), out: &out, err: &errBuf,
			getenv: func(k string) string { return map[string]string{"CMO_SERVER": srvURL}[k] }})
		if code == 0 || !strings.Contains(errBuf.String(), "invalid --token-env") {
			t.Fatalf("--token-env %q accepted: code=%d out=%s err=%s", bad, code, out.String(), errBuf.String())
		}
	}
}

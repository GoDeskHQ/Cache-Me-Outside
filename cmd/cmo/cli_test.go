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
)

const fakeToken = "cmo_tok_fake_abcdefghijklmnop"

func fakeServer(t *testing.T) (*httptest.Server, *[]string) {
	seen := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = append(*seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/auth/login" && r.Header.Get("Authorization") != "Bearer "+fakeToken {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":"auth required"}`))
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /api/auth/login":
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			if in["password"] != "pw-fake" || in["issue_token"] != true {
				w.WriteHeader(401)
				w.Write([]byte(`{"error":"invalid email or password"}`))
				return
			}
			w.Write([]byte(`{"user":{"email":"dev@example.com","role":"user"},"token":"` + fakeToken + `","token_info":{"id":"t1"}}`))
		case "GET /api/account":
			w.Write([]byte(`{"user":{"email":"dev@example.com","role":"user"},"is_admin":false}`))
		case "GET /api/instances":
			w.Write([]byte(`{"instances":[{"id":"i1","name":"orders","status":"running","memory_mb":256,"eviction_policy":"allkeys-lru"}]}`))
		case "POST /api/memory/banks/proj/memories":
			w.WriteHeader(201)
			w.Write([]byte(`{"memory":{"id":"m2"},"superseded":"m1","duplicate":false}`))
		case "GET /api/memory/banks/proj/memories":
			w.Write([]byte(`{"memories":[{"id":"m2","kind":"decision","key":"db.engine","content":"Move to Postgres"}]}`))
		case "GET /api/instances/i1/connect":
			w.Write([]byte(`{"endpoint":{"host":"orders.cache.example","port":6379,"tls":true,"username":"app"},"connection_string":"rediss://app:<password>@orders.cache.example:6379","password_env":"CMO_PASSWORD","snippets":[{"client":"redis-py","language":"python","title":"redis-py","install":"pip install redis","code":"import redis\n"}]}`))
		case "POST /api/instances/i1/snapshots":
			w.WriteHeader(202)
			w.Write([]byte(`{"id":"s1","status":"requested","requested_at":1}`))
		case "GET /api/instances/i1/snapshots":
			w.Write([]byte(`{"snapshots":[{"id":"s1","status":"completed","detail":"background save finished","requested_at":1}]}`))
		case "DELETE /api/instances/i1", "DELETE /api/account/tokens/t1":
			w.WriteHeader(204)
		case "PATCH /api/instances/i1/config":
			w.Write([]byte(`{"id":"i1","name":"orders","status":"running","memory_mb":512,"eviction_policy":"allkeys-lru"}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"not found"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func runCLI(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, env{in: strings.NewReader(stdin), out: &out, err: &errb, getenv: func(string) string { return "" },
		readSecret: func(string) (string, error) { return "pw-fake", nil }})
	return code, out.String(), errb.String()
}

func TestLoginWhoamiInstancesLogout(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CMO_CONFIG_DIR", dir)
	srv, seen := fakeServer(t)
	code, out, errs := runCLI(t, "", "login", "--server", srv.URL, "--email", "dev@example.com")
	if code != 0 {
		t.Fatal(out, errs)
	}
	if strings.Contains(out+errs, fakeToken) {
		t.Fatal("login printed the token")
	}
	st, _ := os.Stat(filepath.Join(dir, "credentials.json"))
	if st == nil || st.Mode().Perm() != 0o600 {
		t.Fatal("credentials not saved 0600")
	}
	if code, out, _ = runCLI(t, "", "whoami"); code != 0 || !strings.Contains(out, "dev@example.com") || strings.Contains(out, fakeToken) {
		t.Fatal(out)
	}
	if code, out, _ = runCLI(t, "", "instances", "list"); code != 0 || !strings.Contains(out, "orders") {
		t.Fatal(out)
	}
	if code, out, _ = runCLI(t, "", "instances", "config", "orders", "--memory", "512"); code != 0 || !strings.Contains(out, "512MB") {
		t.Fatal(out)
	}
	if code, out, _ = runCLI(t, "", "instances", "connect", "orders", "--client", "redis-py"); code != 0 || !strings.Contains(out, "rediss://app:<password>@") || !strings.Contains(out, "pip install redis") {
		t.Fatal(out)
	}
	if code, out, _ = runCLI(t, "", "memory", "remember", "proj", "decision", "Move", "to", "Postgres", "--key", "db.engine"); code != 0 || !strings.Contains(out, "supersedes m1") {
		t.Fatal(out)
	}
	if code, out, _ = runCLI(t, "", "memory", "recall", "proj", "postgres"); code != 0 || !strings.Contains(out, "decision [db.engine]: Move to Postgres") {
		t.Fatal(out)
	}
	if code, out, _ = runCLI(t, "", "instances", "snapshot", "orders"); code != 0 || !strings.Contains(out, "s1 requested") {
		t.Fatal(out)
	}
	if code, out, _ = runCLI(t, "", "instances", "snapshots", "orders"); code != 0 || !strings.Contains(out, "completed") {
		t.Fatal(out)
	}
	if code, _, _ = runCLI(t, "nope\n", "instances", "delete", "orders"); code == 0 {
		t.Fatal("delete without confirmation")
	}
	if code, out, _ = runCLI(t, "orders\n", "instances", "delete", "orders"); code != 0 || !strings.Contains(out, "deleted") {
		t.Fatal(out)
	}
	if !strings.Contains(strings.Join(*seen, "\n"), "DELETE /api/instances/i1?confirm=orders") {
		t.Fatal(*seen)
	}
	if code, _, _ = runCLI(t, "", "logout"); code != 0 {
		t.Fatal("logout")
	}
	if !strings.Contains(strings.Join(*seen, "\n"), "DELETE /api/account/tokens/t1") {
		t.Fatal("token not revoked on logout")
	}
	if code, _, errs = runCLI(t, "", "whoami"); code == 0 || !strings.Contains(errs, "cmo login") {
		t.Fatal(errs)
	}
}

func TestLoginRefusesPlainHTTP(t *testing.T) {
	t.Setenv("CMO_CONFIG_DIR", t.TempDir())
	if code, _, errs := runCLI(t, "", "login", "--server", "http://cmo.example", "--email", "a@example.com"); code == 0 || !strings.Contains(errs, "https") {
		t.Fatal(errs)
	}
}

func TestHostInitAndUninstallGuard(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "h")
	if code, out, errs := runCLI(t, "", "host", "init", "--dir", dir); code != 0 || !strings.Contains(out, "docker-compose.yml") {
		t.Fatal(out, errs)
	}
	if code, _, errs := runCLI(t, "", "host", "init", "--dir", filepath.Join(t.TempDir(), "x"), "--subnet", "192.168.9.0/24"); code == 0 {
		t.Fatal("reserved subnet accepted", errs)
	}
	if code, _, _ := runCLI(t, "", "host", "uninstall", "--dir", dir); code == 0 {
		t.Fatal("uninstall without --yes")
	}
}

func TestMigrateUsage(t *testing.T) {
	if code, _, errs := runCLI(t, "", "migrate"); code == 0 || !strings.Contains(errs, "usage: cmo migrate") {
		t.Fatal(errs)
	}
	if code, _, errs := runCLI(t, "", "migrate", "--from", "http://nope", "--dry-run"); code == 0 || !strings.Contains(errs, "--from") {
		t.Fatal(errs)
	}
}

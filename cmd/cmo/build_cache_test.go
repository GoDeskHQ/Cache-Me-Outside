package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildCacheCLIHeadless(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+fakeToken {
			w.WriteHeader(401)
			w.Write([]byte("{\"error\":\"auth required\"}"))
			return
		}
		switch {
		case r.Method == "PUT" && r.URL.Path == "/api/build-cache/entries/railyard/go/v1":
			w.Write([]byte("{\"entry\":{\"namespace\":\"railyard\",\"key\":\"go/v1\",\"digest\":\"sha256:0123456789abcdef\",\"size_bytes\":2048,\"storage_tier\":\"disk\"}}"))
		case r.Method == "GET" && r.URL.Path == "/api/build-cache/entries/railyard/go/v1":
			w.Write([]byte("{\"entry\":{\"namespace\":\"railyard\",\"key\":\"go/v1\",\"digest\":\"sha256:0123456789abcdef\",\"size_bytes\":2048,\"storage_tier\":\"disk\",\"hit_count\":3},\"leased\":true,\"locality\":{\"hint\":\"local-runner\",\"runner_id\":\"r1\",\"machine_id\":\"m1\"}}"))
		case r.Method == "GET" && r.URL.Path == "/api/build-cache/entries":
			w.Write([]byte("{\"entries\":[{\"entry\":{\"namespace\":\"railyard\",\"key\":\"go/v1\",\"digest\":\"sha256:0123456789abcdef\",\"size_bytes\":2048,\"storage_tier\":\"disk\",\"hit_count\":3},\"leased\":true}],\"count\":1}"))
		case r.Method == "POST" && r.URL.Path == "/api/build-cache/leases":
			w.WriteHeader(201)
			w.Write([]byte("{\"lease\":{\"id\":\"lease-42\",\"namespace\":\"railyard\",\"key\":\"go/v1\",\"runner_id\":\"r1\",\"expires_at\":1700000300},\"renewed\":false}"))
		case r.Method == "DELETE" && r.URL.Path == "/api/build-cache/leases/lease-42":
			w.Write([]byte("{\"released\":true,\"id\":\"lease-42\"}"))
		case r.Method == "POST" && r.URL.Path == "/api/build-cache/evict":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["dry_run"] != true {
				w.WriteHeader(400)
				w.Write([]byte("{\"error\":\"expected dry_run=true\"}"))
				return
			}
			w.Write([]byte("{\"dry_run\":true,\"evicted_count\":1,\"freed_bytes\":2048,\"remaining_count\":0,\"remaining_bytes\":0,\"skipped_leased\":0,\"manifest\":[{\"namespace\":\"railyard\",\"key\":\"go/v1\",\"storage_tier\":\"disk\",\"storage_uri\":\"file:///cache/go-v1\",\"runner_id\":\"r1\",\"size_bytes\":2048,\"reason\":\"size_cap\"}]}"))
		default:
			w.WriteHeader(404)
			w.Write([]byte("{\"error\":\"not found\"}"))
		}
	}))
	defer srv.Close()

	runHeadless := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := run(args, env{
			in:  strings.NewReader(""),
			out: &out,
			err: &errb,
			getenv: func(k string) string {
				switch k {
				case "CMO_SERVER":
					return srv.URL
				case "CMO_TOKEN":
					return fakeToken
				}
				return ""
			},
		})
		return code, out.String(), errb.String()
	}

	if code, out, errs := runHeadless("build-cache", "put", "railyard", "go/v1",
		"--digest", "sha256:0123456789abcdef", "--size", "2048", "--runner", "r1", "--tier", "disk", "--json"); code != 0 || !strings.Contains(out, "\"namespace\": \"railyard\"") {
		t.Fatalf("put failed: code=%d out=%s err=%s", code, out, errs)
	}
	if code, out, errs := runHeadless("build-cache", "get", "railyard", "go/v1", "--runner", "r1"); code != 0 || !strings.Contains(out, "locality=local-runner") {
		t.Fatalf("get failed: code=%d out=%s err=%s", code, out, errs)
	}
	if code, out, errs := runHeadless("build-cache", "list", "--namespace", "railyard", "--prefix", "go/", "--tier", "disk"); code != 0 || !strings.Contains(out, "railyard") {
		t.Fatalf("list failed: code=%d out=%s err=%s", code, out, errs)
	}
	if code, out, errs := runHeadless("build-cache", "lease", "railyard", "go/v1", "--runner", "r1", "--ttl", "300"); code != 0 || !strings.Contains(out, "lease-42") {
		t.Fatalf("lease failed: code=%d out=%s err=%s", code, out, errs)
	}
	if code, out, errs := runHeadless("build-cache", "release", "lease-42", "--runner", "r1"); code != 0 || !strings.Contains(out, "Released lease lease-42") {
		t.Fatalf("release failed: code=%d out=%s err=%s", code, out, errs)
	}
	if code, out, errs := runHeadless("build-cache", "evict", "--namespace", "railyard", "--max-bytes", "0", "--dry-run", "--json"); code != 0 || !strings.Contains(out, "\"dry_run\": true") {
		t.Fatalf("evict failed: code=%d out=%s err=%s", code, out, errs)
	}
	if len(seen) != 6 {
		t.Fatalf("expected 6 API calls, got %d: %v", len(seen), seen)
	}
}

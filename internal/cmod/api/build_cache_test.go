package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
)

func TestBuildCacheAuthAndCRUD(t *testing.T) {
	e := newEnv(t, nil)
	anon := e.client()
	anon.do("GET", "/api/build-cache/entries", nil).want(t, 401)
	anon.do("PUT", "/api/build-cache/entries/railyard/go/v1", map[string]any{"digest": "sha256:0123456789abcdef0123456789abcdef"}).want(t, 401)
	anon.do("GET", "/api/build-cache/entries/railyard/go/v1", nil).want(t, 401)
	anon.do("POST", "/api/build-cache/leases", map[string]any{"namespace": "railyard", "key": "k1", "runner_id": "r1"}).want(t, 401)
	anon.do("DELETE", "/api/build-cache/leases/abc", nil).want(t, 401)
	anon.do("POST", "/api/build-cache/evict", map[string]any{"dry_run": true}).want(t, 401)

	u := e.user("runner@cache.example")
	other := e.user("other-runner@cache.example")

	// Validation errors.
	u.do("PUT", "/api/build-cache/entries/railyard/go/linux-amd64/v1", map[string]any{
		"digest": "not-a-digest",
	}).want(t, 400)
	u.do("PUT", "/api/build-cache/entries/railyard/go/linux-amd64/v1", map[string]any{
		"digest":       "sha256:0123456789abcdef0123456789abcdef",
		"storage_tier": "tape",
	}).want(t, 400)

	// Put entry with nested slash key.
	putRes := u.do("PUT", "/api/build-cache/entries/railyard/go/linux-amd64/v1", map[string]any{
		"digest":       "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"size_bytes":   4096,
		"runner_id":    "runner-a",
		"machine_id":   "web-g5",
		"storage_tier": "disk",
		"storage_uri":  "file:///var/cache/railyard/go-v1.tar.zst",
		"tags":         []string{"go1.24", "arch:amd64"},
		"ttl_seconds":  3600,
	}).want(t, 200)
	entry := putRes.m["entry"].(map[string]any)
	if entry["namespace"] != "railyard" || entry["key"] != "go/linux-amd64/v1" {
		t.Fatalf("unexpected entry: %v", entry)
	}

	// Isolation: other user gets 404.
	other.do("GET", "/api/build-cache/entries/railyard/go/linux-amd64/v1", nil).want(t, 404)

	// Fast lookup increments hit_count and returns locality hints.
	get1 := u.do("GET", "/api/build-cache/entries/railyard/go/linux-amd64/v1?runner_id=runner-a&machine_id=web-g5", nil).want(t, 200)
	e1 := get1.m["entry"].(map[string]any)
	if int(e1["hit_count"].(float64)) != 1 {
		t.Fatalf("want hit_count=1, got %v", e1["hit_count"])
	}
	loc1 := get1.m["locality"].(map[string]any)
	if loc1["hint"] != "local-runner" || loc1["same_runner"] != true || loc1["same_machine"] != true {
		t.Fatalf("unexpected locality1: %v", loc1)
	}

	get2 := u.do("GET", "/api/build-cache/entries/railyard/go/linux-amd64/v1?runner_id=runner-b&machine_id=web-g5", nil).want(t, 200)
	if int(get2.m["entry"].(map[string]any)["hit_count"].(float64)) != 2 {
		t.Fatalf("want hit_count=2")
	}
	if get2.m["locality"].(map[string]any)["hint"] != "local-machine" {
		t.Fatalf("want local-machine, got %v", get2.m["locality"])
	}

	get3 := u.do("GET", "/api/build-cache/entries/railyard/go/linux-amd64/v1?runner_id=runner-c&machine_id=web-g3", nil).want(t, 200)
	if get3.m["locality"].(map[string]any)["hint"] != "remote" {
		t.Fatalf("want remote, got %v", get3.m["locality"])
	}

	// Second entry in different namespace/tier for list filtering.
	u.do("PUT", "/api/build-cache/entries/rust-ci/cargo/crate-a", map[string]any{
		"digest":       "sha256:abcdef0123456789abcdef0123456789",
		"size_bytes":   1024,
		"runner_id":    "runner-b",
		"machine_id":   "web-g3",
		"storage_tier": "memory",
	}).want(t, 200)

	all := u.do("GET", "/api/build-cache/entries", nil).want(t, 200)
	if int(all.m["count"].(float64)) != 2 {
		t.Fatalf("want 2 entries, got %v", all.m["count"])
	}
	byNS := u.do("GET", "/api/build-cache/entries?namespace=railyard&prefix=go/&tier=disk", nil).want(t, 200)
	if int(byNS.m["count"].(float64)) != 1 {
		t.Fatalf("want 1 filtered entry, got %v", byNS.m["count"])
	}
	byMissPrefix := u.do("GET", "/api/build-cache/entries?namespace=railyard&prefix=node/", nil).want(t, 200)
	if int(byMissPrefix.m["count"].(float64)) != 0 {
		t.Fatalf("want 0 entries, got %v", byMissPrefix.m["count"])
	}
}

func TestBuildCacheLeasesThunderingHerdAndExpiry(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	e := newEnv(t, nil)
	e.db.Now = func() time.Time { return now }
	u := e.user("leases@cache.example")

	// Runner A acquires lease.
	rA := u.do("POST", "/api/build-cache/leases", map[string]any{
		"namespace":   "railyard",
		"key":         "rust/release/app",
		"runner_id":   "runner-a",
		"machine_id":  "node-1",
		"purpose":     "build",
		"ttl_seconds": 60,
	}).want(t, 201)
	leaseA := rA.m["lease"].(map[string]any)
	leaseID := leaseA["id"].(string)
	if leaseID == "" || rA.m["renewed"] != false {
		t.Fatalf("unexpected leaseA: %v", rA.m)
	}

	// Runner B is blocked (thundering-herd protection) with 409 + active_lease details.
	rB := u.do("POST", "/api/build-cache/leases", map[string]any{
		"namespace":   "railyard",
		"key":         "rust/release/app",
		"runner_id":   "runner-b",
		"machine_id":  "node-2",
		"ttl_seconds": 60,
	}).want(t, 409)
	active := rB.m["active_lease"].(map[string]any)
	if active["runner_id"] != "runner-a" || active["id"] != leaseID {
		t.Fatalf("unexpected active_lease: %v", active)
	}

	// Runner A renews its own lease (200 OK).
	now = now.Add(30 * time.Second)
	rRenew := u.do("POST", "/api/build-cache/leases", map[string]any{
		"namespace":   "railyard",
		"key":         "rust/release/app",
		"runner_id":   "runner-a",
		"machine_id":  "node-1",
		"ttl_seconds": 120,
	}).want(t, 200)
	if rRenew.m["renewed"] != true {
		t.Fatalf("expected renewed=true, got %v", rRenew.m)
	}

	// After TTL expires, Runner B acquires automatically.
	now = now.Add(121 * time.Second)
	rB2 := u.do("POST", "/api/build-cache/leases", map[string]any{
		"namespace":   "railyard",
		"key":         "rust/release/app",
		"runner_id":   "runner-b",
		"machine_id":  "node-2",
		"ttl_seconds": 60,
	}).want(t, 201)
	leaseBID := rB2.m["lease"].(map[string]any)["id"].(string)

	// Wrong runner_id cannot release Runner B's lease.
	u.do("DELETE", "/api/build-cache/leases/"+leaseBID+"?runner_id=runner-a", nil).want(t, 404)
	// Runner B releases its lease.
	u.do("DELETE", "/api/build-cache/leases/"+leaseBID+"?runner_id=runner-b", nil).want(t, 200)
	// Second release returns 404.
	u.do("DELETE", "/api/build-cache/leases/"+leaseBID, nil).want(t, 404)
}

func TestBuildCacheCoordinatedEvictionRespectsActiveLeasesAndDryRun(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	e := newEnv(t, nil)
	e.db.Now = func() time.Time { return now }
	u := e.user("evict@cache.example")

	// Insert 3 entries at t=0, t=10, t=20 (each 1000 bytes).
	u.do("PUT", "/api/build-cache/entries/ci/oldest-leased", map[string]any{
		"digest": "sha256:1111111111111111", "size_bytes": 1000, "runner_id": "r1", "machine_id": "m1",
		"storage_tier": "disk", "storage_uri": "file:///cache/oldest-leased",
	}).want(t, 200)
	now = now.Add(10 * time.Second)
	u.do("PUT", "/api/build-cache/entries/ci/mid-unleased", map[string]any{
		"digest": "sha256:2222222222222222", "size_bytes": 1000, "runner_id": "r2", "machine_id": "m2",
		"storage_tier": "disk", "storage_uri": "file:///cache/mid-unleased",
	}).want(t, 200)
	now = now.Add(10 * time.Second)
	u.do("PUT", "/api/build-cache/entries/ci/newest-unleased", map[string]any{
		"digest": "sha256:3333333333333333", "size_bytes": 1000, "runner_id": "r3", "machine_id": "m3",
		"storage_tier": "disk", "storage_uri": "file:///cache/newest-unleased",
	}).want(t, 200)

	// Lease the oldest entry so it MUST NOT be evicted.
	u.do("POST", "/api/build-cache/leases", map[string]any{
		"namespace": "ci", "key": "oldest-leased", "runner_id": "r1", "ttl_seconds": 300,
	}).want(t, 201)

	// Dry-run eviction targeting max_bytes=2000: plans to evict mid-unleased (1000 bytes)
	// and skip oldest-leased (1000 bytes) without deleting anything.
	dry := u.do("POST", "/api/build-cache/evict", map[string]any{
		"namespace": "ci",
		"max_bytes": 2000,
		"dry_run":   true,
	}).want(t, 200)
	if dry.m["dry_run"] != true || int(dry.m["evicted_count"].(float64)) != 1 || int(dry.m["skipped_leased"].(float64)) != 1 {
		t.Fatalf("unexpected dry_run result: %v", dry.m)
	}
	manifest := dry.m["manifest"].([]any)
	if len(manifest) != 1 || manifest[0].(map[string]any)["key"] != "mid-unleased" {
		t.Fatalf("unexpected dry_run manifest: %v", manifest)
	}
	if int(u.do("GET", "/api/build-cache/entries?namespace=ci", nil).want(t, 200).m["count"].(float64)) != 3 {
		t.Fatal("dry_run must not delete entries")
	}

	// Real eviction with max_bytes=1500: evicts mid-unleased and newest-unleased; oldest-leased stays protected.
	real := u.do("POST", "/api/build-cache/evict", map[string]any{
		"namespace": "ci",
		"max_bytes": 1500,
		"dry_run":   false,
	}).want(t, 200)
	if int(real.m["evicted_count"].(float64)) != 2 || int(real.m["freed_bytes"].(float64)) != 2000 ||
		int(real.m["remaining_count"].(float64)) != 1 || int(real.m["remaining_bytes"].(float64)) != 1000 ||
		int(real.m["skipped_leased"].(float64)) != 1 {
		t.Fatalf("unexpected real eviction result: %v", real.m)
	}

	still := u.do("GET", "/api/build-cache/entries/ci/oldest-leased", nil).want(t, 200)
	if still.m["leased"] != true {
		t.Fatalf("expected oldest-leased to still be leased: %v", still.m)
	}
	u.do("GET", "/api/build-cache/entries/ci/mid-unleased", nil).want(t, 404)
	u.do("GET", "/api/build-cache/entries/ci/newest-unleased", nil).want(t, 404)
}

func TestBuildCachePrometheusMetricsAuthAndValues(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		c.NodeToken = "prom-scrape-secret-token"
	})
	u := e.user("prom@cache.example")

	// Unauthenticated /api/admin/metrics must remain blocked.
	e.client().do("GET", "/api/admin/metrics", nil).want(t, 401)

	u.do("PUT", "/api/build-cache/entries/ry/a", map[string]any{
		"digest": "sha256:aaaaaaaaaaaaaaaa", "size_bytes": 512, "storage_tier": "disk",
	}).want(t, 200)
	u.do("PUT", "/api/build-cache/entries/ry/b", map[string]any{
		"digest": "sha256:bbbbbbbbbbbbbbbb", "size_bytes": 256, "storage_tier": "memory",
	}).want(t, 200)
	u.do("GET", "/api/build-cache/entries/ry/a", nil).want(t, 200)
	u.do("GET", "/api/build-cache/entries/ry/missing", nil).want(t, 404)
	u.do("POST", "/api/build-cache/leases", map[string]any{
		"namespace": "ry", "key": "a", "runner_id": "r1", "ttl_seconds": 300,
	}).want(t, 201)
	u.do("POST", "/api/build-cache/evict", map[string]any{
		"namespace": "ry", "max_bytes": 512, "dry_run": false,
	}).want(t, 200)

	req, err := http.NewRequest("GET", e.srv.URL+"/api/admin/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer prom-scrape-secret-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("want 200 from /api/admin/metrics, got %d", resp.StatusCode)
	}
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			sb.Write(buf[:n])
		}
		if rerr != nil {
			break
		}
	}
	body := sb.String()
	for _, want := range []string{
		"cmo_build_cache_entries_total 1\n",
		"cmo_build_cache_bytes_total 512\n",
		"cmo_build_cache_hits_total 1\n",
		"cmo_build_cache_misses_total 1\n",
		"cmo_build_cache_evictions_total 1\n",
		"cmo_build_cache_active_leases 1\n",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing metric %q in:\n%s", want, body)
		}
	}
}

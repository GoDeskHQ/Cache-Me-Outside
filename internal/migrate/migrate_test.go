package migrate

import (
	"bufio"
	"context"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/resp"
)

type streamEntry struct {
	id     string
	fields []string // alternating field, value
}

// fake is a tiny in-memory RESP2 server with the commands migrate uses.
type fake struct {
	mu     sync.Mutex
	str    map[string]string
	hash   map[string]map[string]string
	list   map[string][]string
	set    map[string]map[string]bool
	zset   map[string]map[string]float64
	stream map[string][]streamEntry
	other  map[string]bool
	ttl    map[string]int64
	pass   string
	cmds   []string
}

func newFake(t *testing.T, pass string) (*fake, string) {
	f := &fake{
		str:    map[string]string{},
		hash:   map[string]map[string]string{},
		list:   map[string][]string{},
		set:    map[string]map[string]bool{},
		zset:   map[string]map[string]float64{},
		stream: map[string][]streamEntry{},
		other:  map[string]bool{},
		ttl:    map[string]int64{},
		pass:   pass,
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f, ln.Addr().String()
}

func bulk(s string) string { return "$" + strconv.Itoa(len(s)) + "\r\n" + s + "\r\n" }
func arr(items []string) string {
	b := "*" + strconv.Itoa(len(items)) + "\r\n"
	for _, i := range items {
		b += bulk(i)
	}
	return b
}

func (f *fake) keys() []string {
	var ks []string
	for k := range f.str {
		ks = append(ks, k)
	}
	for k := range f.hash {
		ks = append(ks, k)
	}
	for k := range f.list {
		ks = append(ks, k)
	}
	for k := range f.set {
		ks = append(ks, k)
	}
	for k := range f.zset {
		ks = append(ks, k)
	}
	for k := range f.stream {
		ks = append(ks, k)
	}
	for k := range f.other {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func (f *fake) del(k string) {
	delete(f.str, k)
	delete(f.hash, k)
	delete(f.list, k)
	delete(f.set, k)
	delete(f.zset, k)
	delete(f.stream, k)
	delete(f.other, k)
	delete(f.ttl, k)
}

func (f *fake) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	authed := f.pass == ""
	for {
		v, err := resp.Read(r)
		if err != nil {
			return
		}
		a := []string{}
		for _, x := range v.([]any) {
			a = append(a, x.(string))
		}
		f.mu.Lock()
		f.cmds = append(f.cmds, strings.ToUpper(a[0]))
		out := f.exec(a, &authed)
		f.mu.Unlock()
		c.Write([]byte(out))
	}
}

func (f *fake) exec(a []string, authed *bool) string {
	cmd := strings.ToUpper(a[0])
	if cmd == "AUTH" {
		if a[len(a)-1] == f.pass {
			*authed = true
			return "+OK\r\n"
		}
		return "-WRONGPASS invalid password\r\n"
	}
	if !*authed {
		return "-NOAUTH Authentication required.\r\n"
	}
	switch cmd {
	case "SELECT":
		return "+OK\r\n"
	case "SCAN":
		ks := f.keys()
		pat := "*"
		for i := 2; i+1 < len(a); i++ {
			if strings.ToUpper(a[i]) == "MATCH" {
				pat = a[i+1]
			}
		}
		var match []string
		for _, k := range ks {
			if pat == "*" || (strings.HasSuffix(pat, "*") && strings.HasPrefix(k, strings.TrimSuffix(pat, "*"))) || k == pat {
				match = append(match, k)
			}
		}
		start, _ := strconv.Atoi(a[1])
		end := min(start+2, len(match)) // two keys per page exercises the cursor
		next := strconv.Itoa(end)
		if end >= len(match) {
			next = "0"
		}
		if start > len(match) {
			start = len(match)
		}
		return "*2\r\n" + bulk(next) + arr(match[start:end])
	case "TYPE":
		k := a[1]
		switch {
		case f.str[k] != "" || hasKey(f.str, k):
			return "+string\r\n"
		case f.hash[k] != nil:
			return "+hash\r\n"
		case f.list[k] != nil:
			return "+list\r\n"
		case f.set[k] != nil:
			return "+set\r\n"
		case f.zset[k] != nil:
			return "+zset\r\n"
		case f.stream[k] != nil:
			return "+stream\r\n"
		case f.other[k]:
			return "+unknown-module\r\n"
		}
		return "+none\r\n"
	case "PTTL":
		if t, ok := f.ttl[a[1]]; ok {
			return ":" + strconv.FormatInt(t, 10) + "\r\n"
		}
		return ":-1\r\n"
	case "EXISTS":
		for _, k := range f.keys() {
			if k == a[1] {
				return ":1\r\n"
			}
		}
		return ":0\r\n"
	case "GET":
		return bulk(f.str[a[1]])
	case "HGETALL":
		var kv []string
		fs := []string{}
		for k := range f.hash[a[1]] {
			fs = append(fs, k)
		}
		sort.Strings(fs)
		for _, k := range fs {
			kv = append(kv, k, f.hash[a[1]][k])
		}
		return arr(kv)
	case "LRANGE":
		return arr(f.list[a[1]])
	case "SMEMBERS":
		var m []string
		for k := range f.set[a[1]] {
			m = append(m, k)
		}
		sort.Strings(m)
		return arr(m)
	case "ZRANGE":
		var out []string
		for m, s := range f.zset[a[1]] {
			out = append(out, m, strconv.FormatFloat(s, 'g', -1, 64))
		}
		return arr(out)
	case "XRANGE":
		entries := f.stream[a[1]]
		start := a[2]
		exclusive := false
		if strings.HasPrefix(start, "(") {
			exclusive = true
			start = strings.TrimPrefix(start, "(")
		}
		limit := len(entries)
		for i := 4; i+1 < len(a); i++ {
			if strings.ToUpper(a[i]) == "COUNT" {
				if n, err := strconv.Atoi(a[i+1]); err == nil && n >= 0 {
					limit = n
				}
			}
		}
		var matched []streamEntry
		for _, e := range entries {
			if start != "-" {
				if exclusive && e.id <= start {
					continue
				}
				if !exclusive && e.id < start {
					continue
				}
			}
			matched = append(matched, e)
			if len(matched) >= limit {
				break
			}
		}
		b := "*" + strconv.Itoa(len(matched)) + "\r\n"
		for _, e := range matched {
			b += "*2\r\n" + bulk(e.id) + arr(e.fields)
		}
		return b
	case "DEL":
		f.del(a[1])
		return ":1\r\n"
	case "SET":
		f.str[a[1]] = a[2]
		return "+OK\r\n"
	case "HSET":
		if f.hash[a[1]] == nil {
			f.hash[a[1]] = map[string]string{}
		}
		for i := 2; i+1 < len(a); i += 2 {
			f.hash[a[1]][a[i]] = a[i+1]
		}
		return ":1\r\n"
	case "RPUSH":
		f.list[a[1]] = append(f.list[a[1]], a[2:]...)
		return ":1\r\n"
	case "SADD":
		if f.set[a[1]] == nil {
			f.set[a[1]] = map[string]bool{}
		}
		for _, m := range a[2:] {
			f.set[a[1]][m] = true
		}
		return ":1\r\n"
	case "ZADD":
		if f.zset[a[1]] == nil {
			f.zset[a[1]] = map[string]float64{}
		}
		for i := 2; i+1 < len(a); i += 2 {
			s, _ := strconv.ParseFloat(a[i], 64)
			f.zset[a[1]][a[i+1]] = s
		}
		return ":1\r\n"
	case "XADD":
		id := a[2]
		fields := append([]string(nil), a[3:]...)
		f.stream[a[1]] = append(f.stream[a[1]], streamEntry{id: id, fields: fields})
		return bulk(id)
	case "PEXPIRE":
		n, _ := strconv.ParseInt(a[2], 10, 64)
		f.ttl[a[1]] = n
		return ":1\r\n"
	}
	return "-ERR unknown command\r\n"
}

func hasKey(m map[string]string, k string) bool { _, ok := m[k]; return ok }

func seed(f *fake) {
	f.str["app:greeting"] = "hello"
	f.str["app:empty"] = ""
	f.ttl["app:greeting"] = 60000
	f.hash["app:user:1"] = map[string]string{"name": "Ada", "plan": "pro"}
	f.list["app:queue"] = []string{"a", "b", "c"}
	f.set["app:tags"] = map[string]bool{"x": true, "y": true}
	f.zset["app:board"] = map[string]float64{"alice": 10, "bob": 2.5}
	f.stream["app:events"] = []streamEntry{
		{id: "1700000000001-0", fields: []string{"type", "push", "repo", "gitgoat"}},
		{id: "1700000000002-0", fields: []string{"type", "pr", "num", "21"}},
	}
	f.other["app:custom"] = true
	f.str["other:key"] = "not matched"
}

func TestParseURL(t *testing.T) {
	e, err := ParseURL("rediss://app:s3cret@cache.example.com:6380/2", "")
	if err != nil || e.Options.Addr != "cache.example.com:6380" || e.Options.Username != "app" || e.Options.Password != "s3cret" || e.Options.TLS == nil || e.DB != 2 {
		t.Fatalf("%+v %v", e, err)
	}
	e, err = ParseURL("redis://localhost", "from-env")
	if err != nil || e.Options.Addr != "localhost:6379" || e.Options.Password != "from-env" || e.Options.TLS != nil {
		t.Fatalf("%+v %v", e, err)
	}
	if _, err := ParseURL("http://x", ""); err == nil {
		t.Fatal("http accepted")
	}
	if _, err := ParseURL("redis://u:topsecret@host/99", ""); err == nil || strings.Contains(err.Error(), "topsecret") {
		t.Fatalf("bad db or leaked password: %v", err)
	}
}

func TestDryRunCountsOnly(t *testing.T) {
	src, sa := newFake(t, "")
	seed(src)
	se, _ := ParseURL("redis://"+sa, "")
	sum, err := Run(context.Background(), se, Endpoint{}, Options{Pattern: "app:*", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Scanned != 8 || sum.Copied != 0 || sum.ByType["string"] != 2 || sum.ByType["stream"] != 1 || sum.ByType["unknown-module"] != 1 {
		t.Fatalf("%+v", sum)
	}
}

func TestCopyPreservesValuesAndTTL(t *testing.T) {
	src, sa := newFake(t, "")
	dst, da := newFake(t, "target-pass")
	seed(src)
	dst.str["app:tags"] = "stale" // replaced only with Replace
	se, _ := ParseURL("redis://"+sa, "")
	de, _ := ParseURL("redis://default@"+da, "target-pass")
	var progress int
	sum, err := Run(context.Background(), se, de, Options{Pattern: "app:*", Batch: 2, Progress: func(Summary) { progress++ }})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Copied != 6 || sum.Existing != 1 || sum.Skipped != 1 || progress < 4 {
		t.Fatalf("summary %+v progress %d", sum, progress)
	}
	if dst.str["app:greeting"] != "hello" || dst.ttl["app:greeting"] != 60000 || !hasKey(dst.str, "app:empty") {
		t.Fatalf("string or TTL: %v %v", dst.str, dst.ttl)
	}
	if _, ok := dst.ttl["app:queue"]; ok {
		t.Fatal("persistent key got a TTL")
	}
	if dst.hash["app:user:1"]["plan"] != "pro" || strings.Join(dst.list["app:queue"], ",") != "a,b,c" || dst.zset["app:board"]["bob"] != 2.5 {
		t.Fatalf("collections: %v %v %v", dst.hash, dst.list, dst.zset)
	}
	if got := dst.stream["app:events"]; len(got) != 2 || got[0].id != "1700000000001-0" || got[1].id != "1700000000002-0" {
		t.Fatalf("stream: %+v", got)
	}
	if dst.str["app:tags"] != "stale" || hasKey(dst.str, "other:key") {
		t.Fatal("existing key overwritten or pattern ignored")
	}
	sum, err = Run(context.Background(), se, de, Options{Pattern: "app:tags", Replace: true})
	if err != nil || sum.Copied != 1 || !dst.set["app:tags"]["x"] {
		t.Fatalf("replace failed: %+v %v %v", sum, err, dst.set)
	}
}

func TestCopyStreamsPaginationAndOptions(t *testing.T) {
	src, sa := newFake(t, "")
	dst, da := newFake(t, "")
	src.stream["s:jobs"] = []streamEntry{
		{id: "1700000000010-0", fields: []string{"job", "build", "attempt", "1"}},
		{id: "1700000000020-0", fields: []string{"job", "test", "attempt", "1"}},
		{id: "1700000000030-0", fields: []string{"job", "lint", "attempt", "2"}},
		{id: "1700000000040-0", fields: []string{"job", "pack", "attempt", "1"}},
		{id: "1700000000050-0", fields: []string{"job", "sign", "attempt", "1"}},
	}
	src.ttl["s:jobs"] = 120000
	src.stream["s:empty"] = []streamEntry{}

	se, _ := ParseURL("redis://"+sa, "")
	de, _ := ParseURL("redis://"+da, "")

	// SkipStreams=true skips stream keys without writing them.
	sum, err := Run(context.Background(), se, de, Options{Pattern: "s:*", SkipStreams: true})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Scanned != 2 || sum.Skipped != 2 || sum.Copied != 0 || len(dst.stream) != 0 {
		t.Fatalf("skip streams failed: %+v %+v", sum, dst.stream)
	}

	// StreamBatch=2 forces 3 XRANGE round trips for 5 entries.
	sum, err = Run(context.Background(), se, de, Options{Pattern: "s:*", StreamBatch: 2})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Scanned != 2 || sum.Copied != 1 || sum.Expired != 1 {
		t.Fatalf("stream copy summary: %+v", sum)
	}
	got := dst.stream["s:jobs"]
	if len(got) != 5 {
		t.Fatalf("want 5 entries, got %d: %+v", len(got), got)
	}
	for i, want := range src.stream["s:jobs"] {
		if got[i].id != want.id || strings.Join(got[i].fields, ",") != strings.Join(want.fields, ",") {
			t.Fatalf("entry %d mismatch: got %+v want %+v", i, got[i], want)
		}
	}
	if dst.ttl["s:jobs"] != 120000 {
		t.Fatalf("stream TTL not preserved: %d", dst.ttl["s:jobs"])
	}

	// Replace overwrites an existing stream cleanly.
	dst.stream["s:jobs"] = []streamEntry{{id: "1-0", fields: []string{"old", "1"}}}
	sum, err = Run(context.Background(), se, de, Options{Pattern: "s:jobs", StreamBatch: 2, Replace: true})
	if err != nil || sum.Copied != 1 || len(dst.stream["s:jobs"]) != 5 || dst.stream["s:jobs"][0].id != "1700000000010-0" {
		t.Fatalf("stream replace failed: %+v %v %+v", sum, err, dst.stream["s:jobs"])
	}
}

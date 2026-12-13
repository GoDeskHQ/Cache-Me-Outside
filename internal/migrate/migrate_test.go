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

// fake is a tiny in-memory RESP2 server with the commands migrate uses.
type fake struct {
	mu    sync.Mutex
	str   map[string]string
	hash  map[string]map[string]string
	list  map[string][]string
	set   map[string]map[string]bool
	zset  map[string]map[string]float64
	other map[string]bool
	ttl   map[string]int64
	pass  string
	cmds  []string
}

func newFake(t *testing.T, pass string) (*fake, string) {
	f := &fake{str: map[string]string{}, hash: map[string]map[string]string{}, list: map[string][]string{}, set: map[string]map[string]bool{}, zset: map[string]map[string]float64{}, other: map[string]bool{}, ttl: map[string]int64{}, pass: pass}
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
		case f.other[k]:
			return "+stream\r\n"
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
	f.other["app:events"] = true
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
	if sum.Scanned != 7 || sum.Copied != 0 || sum.ByType["string"] != 2 || sum.ByType["stream"] != 1 {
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
	if sum.Copied != 5 || sum.Existing != 1 || sum.Skipped != 1 || progress < 3 {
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
	if dst.str["app:tags"] != "stale" || hasKey(dst.str, "other:key") {
		t.Fatal("existing key overwritten or pattern ignored")
	}
	sum, err = Run(context.Background(), se, de, Options{Pattern: "app:tags", Replace: true})
	if err != nil || sum.Copied != 1 || !dst.set["app:tags"]["x"] {
		t.Fatalf("replace: %+v %v", sum, err)
	}
}

func TestTargetAuthFailure(t *testing.T) {
	src, sa := newFake(t, "")
	seed(src)
	_, da := newFake(t, "right")
	se, _ := ParseURL("redis://"+sa, "")
	de, _ := ParseURL("redis://"+da, "wrong")
	if _, err := Run(context.Background(), se, de, Options{}); err == nil || !strings.Contains(err.Error(), "target") {
		t.Fatalf("want target auth error, got %v", err)
	}
}

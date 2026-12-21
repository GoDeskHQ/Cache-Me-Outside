package compat

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/resp"
)

func TestURLAndSnippets(t *testing.T) {
	e := Endpoint{Host: "cache.example.com", Port: 6380, TLS: true, Username: "app"}
	if got := e.URL(); got != "rediss://app:<password>@cache.example.com:6380" {
		t.Fatal(got)
	}
	if got := (Endpoint{Host: "127.0.0.1", Port: 6379, DB: 2}).URL(); got != "redis://default:<password>@127.0.0.1:6379/2" {
		t.Fatal(got)
	}
	all, err := Snippets(e, "")
	if err != nil || len(all) != len(Clients) {
		t.Fatal(len(all), err)
	}
	for _, s := range all {
		if !strings.Contains(s.Code, PasswordEnv) {
			t.Errorf("%s does not read the password from %s", s.Client, PasswordEnv)
		}
		if !strings.Contains(s.Code, "cache.example.com") || !strings.Contains(s.Code, "app") {
			t.Errorf("%s misses host or ACL user", s.Client)
		}
	}
	want := map[string]string{"redis-cli": "--tls", "valkey-cli": "--tls", "ioredis": "servername", "redis-py": "ssl=True", "go-redis": "TLSConfig", "lettuce": "withSsl(true)", "jedis": ".ssl(true)"}
	for _, s := range all {
		if !strings.Contains(s.Code, want[s.Client]) {
			t.Errorf("%s TLS example missing %q", s.Client, want[s.Client])
		}
	}
	plain, _ := Snippets(Endpoint{Host: "127.0.0.1", Port: 6379}, "go-redis")
	if len(plain) != 1 || strings.Contains(plain[0].Code, "TLSConfig") || strings.Contains(plain[0].Code, "crypto/tls") {
		t.Fatal("plaintext go-redis snippet carries TLS")
	}
	if _, err := Snippets(e, "nope"); err == nil {
		t.Fatal("unknown client accepted")
	}
	if _, err := Snippets(Endpoint{Host: "", Port: 1}, ""); err == nil {
		t.Fatal("empty host accepted")
	}
}

// fakeServer answers a small RESP3-capable command set.
func fakeServer(t *testing.T, resp3 bool) string {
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
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					v, err := resp.Read(r)
					if err != nil {
						return
					}
					args, _ := v.([]any)
					cmd := strings.ToUpper(fmt.Sprint(args[0]))
					if len(args) > 1 {
						cmd += " " + strings.ToUpper(fmt.Sprint(args[1]))
					}
					var out string
					switch cmd {
					case "AUTH APP":
						out = "+OK\r\n"
					case "PING":
						out = "+PONG\r\n"
					case "HELLO 3":
						if resp3 {
							out = "%2\r\n+server\r\n+valkey\r\n+version\r\n+8.1.0\r\n"
						} else {
							out = "-ERR unknown command 'HELLO'\r\n"
						}
					case "INFO SERVER":
						body := "# Server\r\nredis_version:7.2.4\r\nvalkey_version:8.1.0\r\n"
						out = fmt.Sprintf("$%d\r\n%s\r\n", len(body), body)
					case "COMMAND COUNT":
						out = ":240\r\n"
					case "CLIENT SETNAME":
						out = "+OK\r\n"
					case "ACL WHOAMI":
						out = "$3\r\napp\r\n"
					case "MODULE LIST":
						out = "*1\r\n*4\r\n$4\r\nname\r\n$10\r\ntimeseries\r\n$3\r\nver\r\n:1\r\n"
					case "CLUSTER INFO":
						out = "-ERR This instance has cluster support disabled\r\n"
					default:
						out = "-ERR unknown\r\n"
					}
					c.Write([]byte(out))
				}
			}(c)
		}
	}()
	return ln.Addr().String()
}

func TestProbe(t *testing.T) {
	rep, err := Probe(context.Background(), ProbeOptions{Addr: fakeServer(t, true), Username: "app", Password: "pw-fake"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Protocol != 3 || rep.Version != "8.1.0" || rep.Engine != "valkey-compatible" || rep.Commands != 240 || rep.Cluster || len(rep.Modules) != 1 || rep.Modules[0] != "timeseries" {
		t.Fatalf("%+v", rep)
	}
	for _, c := range rep.Checks {
		if !c.OK {
			t.Errorf("check %s failed: %s", c.Name, c.Detail)
		}
	}
	rep2, err := Probe(context.Background(), ProbeOptions{Addr: fakeServer(t, false)})
	if err != nil || rep2.Protocol != 2 {
		t.Fatal(rep2, err)
	}
}

func TestModuleParity(t *testing.T) {
	rep := &Report{Modules: []string{"json", "bf", "search", "timeseries"}}
	caps := rep.ModuleParity()
	if !caps.JSON || !caps.Bloom || !caps.Search || !caps.Vector || !caps.TimeSeries {
		t.Fatalf("expected all module families enabled, got %+v", caps)
	}
	empty := (&Report{}).ModuleParity()
	if empty.JSON || empty.Bloom || empty.Search || empty.Vector || empty.TimeSeries {
		t.Fatalf("expected empty capabilities, got %+v", empty)
	}
	var nilRep *Report
	if nilRep.ModuleParity() != (ModuleCapabilities{}) {
		t.Fatal("nil report should return zero ModuleCapabilities")
	}
}

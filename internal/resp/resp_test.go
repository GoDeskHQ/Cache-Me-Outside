package resp

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
)

func TestEncodeAndRead(t *testing.T) {
	if got := string(Encode("SET", "k", "v")); got != "*3\r\n$3\r\nSET\r\n$1\r\nk\r\n$1\r\nv\r\n" {
		t.Fatalf("encode %q", got)
	}
	in := "+OK\r\n:42\r\n$-1\r\n*2\r\n$1\r\na\r\n:1\r\n-ERR nope\r\n%1\r\n+k\r\n+v\r\n_\r\n#t\r\n"
	r := bufio.NewReader(strings.NewReader(in))
	want := []string{"OK", "42", "<nil>", "[a 1]", "ERR nope", "map[k:v]", "<nil>", "true"}
	for _, w := range want {
		v, err := Read(r)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmtv(v); got != w {
			t.Fatalf("got %s want %s", got, w)
		}
	}
	if _, err := Read(bufio.NewReader(strings.NewReader("$99999999999\r\n"))); err == nil {
		t.Fatal("huge bulk accepted")
	}
}

func fmtv(v any) string {
	switch x := v.(type) {
	case nil:
		return "<nil>"
	case Error:
		return string(x)
	}
	return strings.TrimSpace(strings.ReplaceAll(sprint(v), "\n", ""))
}

func sprint(v any) string { return fmtSprint(v) }

func TestDialAuthAndInfo(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		for {
			v, err := Read(r)
			if err != nil {
				return
			}
			args := v.([]any)
			switch args[0] {
			case "AUTH":
				if len(args) == 3 && args[1] == "agent" && args[2] == "pw" {
					c.Write([]byte("+OK\r\n"))
				} else {
					c.Write([]byte("-WRONGPASS invalid\r\n"))
				}
			case "INFO":
				body := "# Memory\r\nused_memory:1024\r\nmaxmemory:4096\r\n"
				c.Write([]byte("$" + itoa(len(body)) + "\r\n" + body + "\r\n"))
			}
		}
	}()
	c, err := Dial(context.Background(), Options{Addr: ln.Addr().String(), Username: "agent", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	v, err := c.Do("INFO", "memory")
	if err != nil {
		t.Fatal(err)
	}
	info := ParseInfo(v.(string))
	if info["used_memory"] != "1024" || info["maxmemory"] != "4096" {
		t.Fatalf("info %v", info)
	}
}

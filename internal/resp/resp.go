// Package resp is a small RESP2/RESP3 client for Redis-compatible servers,
// used by the node agent for health checks, INFO metrics and CONFIG SET.
package resp

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// Error is a server error reply (-ERR ...).
type Error string

func (e Error) Error() string { return string(e) }

type Conn struct {
	c  net.Conn
	r  *bufio.Reader
	to time.Duration
}

type Options struct {
	Addr     string
	Username string
	Password string
	TLS      *tls.Config // nil for plain TCP
	Timeout  time.Duration
}

func Dial(ctx context.Context, o Options) (*Conn, error) {
	if o.Timeout == 0 {
		o.Timeout = 5 * time.Second
	}
	d := net.Dialer{Timeout: o.Timeout}
	var c net.Conn
	var err error
	if o.TLS != nil {
		c, err = (&tls.Dialer{NetDialer: &d, Config: o.TLS}).DialContext(ctx, "tcp", o.Addr)
	} else {
		c, err = d.DialContext(ctx, "tcp", o.Addr)
	}
	if err != nil {
		return nil, err
	}
	conn := &Conn{c: c, r: bufio.NewReader(c), to: o.Timeout}
	if o.Password != "" {
		args := []string{"AUTH", o.Password}
		if o.Username != "" {
			args = []string{"AUTH", o.Username, o.Password}
		}
		if _, err := conn.Do(args...); err != nil {
			c.Close()
			return nil, err
		}
	}
	return conn, nil
}

func (c *Conn) Close() error { return c.c.Close() }

// Encode renders a command as a RESP array of bulk strings.
func Encode(args ...string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	return []byte(b.String())
}

// Do sends one command and reads one reply. Replies are string, int64, nil,
// []any, map[string]any (RESP3), or Error.
func (c *Conn) Do(args ...string) (any, error) {
	_ = c.c.SetDeadline(time.Now().Add(c.to))
	if _, err := c.c.Write(Encode(args...)); err != nil {
		return nil, err
	}
	v, err := Read(c.r)
	if err != nil {
		return nil, err
	}
	if e, ok := v.(Error); ok {
		return nil, e
	}
	return v, nil
}

const maxBulk = 512 << 20

// Read parses one RESP value.
func Read(r *bufio.Reader) (any, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if len(line) < 3 || line[len(line)-2] != '\r' {
		return nil, errors.New("resp: malformed line")
	}
	t, body := line[0], line[1:len(line)-2]
	switch t {
	case '+', '(':
		return body, nil
	case '-', '!':
		return Error(body), nil
	case ':':
		return strconv.ParseInt(body, 10, 64)
	case ',':
		return body, nil
	case '#':
		return body == "t", nil
	case '_':
		return nil, nil
	case '$', '=':
		n, err := strconv.Atoi(body)
		if err != nil || n > maxBulk {
			return nil, errors.New("resp: bad bulk length")
		}
		if n < 0 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return string(buf[:n]), nil
	case '*', '~', '>':
		n, err := strconv.Atoi(body)
		if err != nil || n > 1<<24 {
			return nil, errors.New("resp: bad array length")
		}
		if n < 0 {
			return nil, nil
		}
		out := make([]any, n)
		for i := range out {
			if out[i], err = Read(r); err != nil {
				return nil, err
			}
		}
		return out, nil
	case '%':
		n, err := strconv.Atoi(body)
		if err != nil || n > 1<<24 {
			return nil, errors.New("resp: bad map length")
		}
		m := make(map[string]any, n)
		for i := 0; i < n; i++ {
			k, err := Read(r)
			if err != nil {
				return nil, err
			}
			v, err := Read(r)
			if err != nil {
				return nil, err
			}
			m[fmt.Sprint(k)] = v
		}
		return m, nil
	}
	return nil, fmt.Errorf("resp: unknown type %q", t)
}

// ParseInfo turns an INFO reply into key/value pairs.
func ParseInfo(s string) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' {
			continue
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			out[k] = v
		}
	}
	return out
}

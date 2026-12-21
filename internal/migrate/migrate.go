// Package migrate copies keys from any RESP-compatible server into Cache Me
// Outside (or any other one) with SCAN, TYPE and PTTL: strings, hashes,
// lists, sets, sorted sets and streams keep their values and remaining TTL.
package migrate

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/resp"
)

// Endpoint is a parsed redis:// or rediss:// URL.
type Endpoint struct {
	Options resp.Options
	DB      int
}

// ParseURL accepts redis://[user[:password]@]host[:port][/db] and rediss://
// (TLS). The password may also come from passwordEnv when the URL has none.
func ParseURL(raw, password string) (Endpoint, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "redis" && u.Scheme != "rediss") || u.Hostname() == "" {
		return Endpoint{}, fmt.Errorf("expected redis://host:port or rediss://host:port, got %q", redact(raw))
	}
	port := u.Port()
	if port == "" {
		port = "6379"
	}
	e := Endpoint{Options: resp.Options{Addr: net.JoinHostPort(u.Hostname(), port), Timeout: 10 * time.Second}}
	if u.User != nil {
		e.Options.Username = u.User.Username()
		if p, ok := u.User.Password(); ok {
			e.Options.Password = p
		}
	}
	if e.Options.Password == "" {
		e.Options.Password = password
	}
	if e.Options.Username == "default" && e.Options.Password == "" {
		e.Options.Username = ""
	}
	if u.Scheme == "rediss" {
		e.Options.TLS = &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}
	}
	if db := strings.Trim(u.Path, "/"); db != "" {
		n, err := strconv.Atoi(db)
		if err != nil || n < 0 || n > 15 {
			return Endpoint{}, fmt.Errorf("database must be 0-15, got %q", db)
		}
		e.DB = n
	}
	return e, nil
}

// redact hides a password in a URL for error messages.
func redact(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.User != nil {
		if _, ok := u.User.Password(); ok {
			u.User = url.UserPassword(u.User.Username(), "xxxxx")
			return u.String()
		}
	}
	return raw
}

// Options controls a migration.
type Options struct {
	Pattern     string // SCAN MATCH, default "*"
	Batch       int    // SCAN COUNT, default 100
	StreamBatch int    // XRANGE COUNT per round trip, default 500
	DryRun      bool   // only count keys by type
	Replace     bool   // overwrite keys that already exist on the target
	SkipStreams bool   // skip stream keys instead of copying them via XRANGE/XADD
	Progress    func(Summary)
}

// Summary reports what happened.
type Summary struct {
	Scanned  int            `json:"scanned"`
	Copied   int            `json:"copied"`
	Skipped  int            `json:"skipped"`
	Existing int            `json:"existing"`
	Expired  int            `json:"expired"`
	ByType   map[string]int `json:"by_type"`
	Errors   []string       `json:"errors,omitempty"`
	DryRun   bool           `json:"dry_run"`
}

var supported = map[string]bool{
	"string": true,
	"hash":   true,
	"list":   true,
	"set":    true,
	"zset":   true,
	"stream": true,
}

func dial(ctx context.Context, e Endpoint) (*resp.Conn, error) {
	c, err := resp.Dial(ctx, e.Options)
	if err != nil {
		return nil, err
	}
	if e.DB != 0 {
		if _, err := c.Do("SELECT", strconv.Itoa(e.DB)); err != nil {
			c.Close()
			return nil, err
		}
	}
	return c, nil
}

func strs(v any) []string {
	a, _ := v.([]any)
	out := make([]string, 0, len(a))
	for _, x := range a {
		switch t := x.(type) {
		case string:
			out = append(out, t)
		case int64:
			out = append(out, strconv.FormatInt(t, 10))
		case float64:
			out = append(out, strconv.FormatFloat(t, 'g', -1, 64))
		}
	}
	return out
}

// Run copies matching keys from src to dst (dst is ignored on a dry run).
func Run(ctx context.Context, src, dst Endpoint, o Options) (Summary, error) {
	if o.Pattern == "" {
		o.Pattern = "*"
	}
	if o.Batch <= 0 || o.Batch > 10000 {
		o.Batch = 100
	}
	if o.StreamBatch <= 0 || o.StreamBatch > 10000 {
		o.StreamBatch = 500
	}
	sum := Summary{ByType: map[string]int{}, DryRun: o.DryRun}
	s, err := dial(ctx, src)
	if err != nil {
		return sum, fmt.Errorf("source: %w", err)
	}
	defer s.Close()
	var d *resp.Conn
	if !o.DryRun {
		if d, err = dial(ctx, dst); err != nil {
			return sum, fmt.Errorf("target: %w", err)
		}
		defer d.Close()
	}
	cursor := "0"
	for {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		v, err := s.Do("SCAN", cursor, "MATCH", o.Pattern, "COUNT", strconv.Itoa(o.Batch))
		if err != nil {
			return sum, fmt.Errorf("SCAN: %w", err)
		}
		page, _ := v.([]any)
		if len(page) != 2 {
			return sum, errors.New("unexpected SCAN reply")
		}
		cursor, _ = page[0].(string)
		for _, key := range strs(page[1]) {
			sum.Scanned++
			if err := copyKey(s, d, key, o, &sum); err != nil {
				if len(sum.Errors) < 50 {
					sum.Errors = append(sum.Errors, key+": "+err.Error())
				}
				sum.Skipped++
			}
		}
		if o.Progress != nil {
			o.Progress(sum)
		}
		if cursor == "0" || cursor == "" {
			break
		}
	}
	return sum, nil
}

func copyKey(s, d *resp.Conn, key string, o Options, sum *Summary) error {
	tv, err := s.Do("TYPE", key)
	if err != nil {
		return err
	}
	typ, _ := tv.(string)
	if typ == "none" {
		sum.Expired++
		return nil
	}
	sum.ByType[typ]++
	if !supported[typ] || (typ == "stream" && o.SkipStreams) {
		sum.Skipped++
		return nil
	}
	if o.DryRun {
		return nil
	}
	pv, err := s.Do("PTTL", key)
	if err != nil {
		return err
	}
	pttl, _ := pv.(int64)
	if pttl == -2 {
		sum.Expired++
		return nil
	}
	if !o.Replace {
		ev, err := d.Do("EXISTS", key)
		if err != nil {
			return err
		}
		if n, _ := ev.(int64); n > 0 {
			sum.Existing++
			return nil
		}
	}
	var write [][]string
	switch typ {
	case "string":
		v, err := s.Do("GET", key)
		if err != nil {
			return err
		}
		val, ok := v.(string)
		if !ok {
			sum.Expired++
			return nil
		}
		write = [][]string{{"SET", key, val}}
	case "hash":
		v, err := s.Do("HGETALL", key)
		if err != nil {
			return err
		}
		var kv []string
		if m, ok := v.(map[string]any); ok {
			for f, x := range m {
				xs, _ := x.(string)
				kv = append(kv, f, xs)
			}
		} else {
			kv = strs(v)
		}
		write = chunk("HSET", key, kv, 2)
	case "list":
		v, err := s.Do("LRANGE", key, "0", "-1")
		if err != nil {
			return err
		}
		write = chunk("RPUSH", key, strs(v), 1)
	case "set":
		v, err := s.Do("SMEMBERS", key)
		if err != nil {
			return err
		}
		write = chunk("SADD", key, strs(v), 1)
	case "zset":
		v, err := s.Do("ZRANGE", key, "0", "-1", "WITHSCORES")
		if err != nil {
			return err
		}
		flat := strs(v)
		var sm []string // ZADD wants score member
		for i := 0; i+1 < len(flat); i += 2 {
			sm = append(sm, flat[i+1], flat[i])
		}
		write = chunk("ZADD", key, sm, 2)
	case "stream":
		cmds, err := readStream(s, key, o.StreamBatch)
		if err != nil {
			return err
		}
		write = cmds
	}
	if len(write) == 0 {
		sum.Expired++
		return nil
	}
	if _, err := d.Do("DEL", key); err != nil {
		return err
	}
	for _, cmd := range write {
		if _, err := d.Do(cmd...); err != nil {
			return err
		}
	}
	if pttl > 0 {
		if _, err := d.Do("PEXPIRE", key, strconv.FormatInt(pttl, 10)); err != nil {
			return err
		}
	}
	sum.Copied++
	return nil
}

// readStream paginates XRANGE on key and returns XADD commands that preserve
// every entry ID and field/value pair in order.
func readStream(s *resp.Conn, key string, batch int) ([][]string, error) {
	if batch <= 0 {
		batch = 500
	}
	var out [][]string
	start := "-"
	count := strconv.Itoa(batch)
	for {
		v, err := s.Do("XRANGE", key, start, "+", "COUNT", count)
		if err != nil {
			return nil, fmt.Errorf("XRANGE: %w", err)
		}
		entries, ok := v.([]any)
		if !ok {
			return nil, errors.New("unexpected XRANGE reply")
		}
		if len(entries) == 0 {
			break
		}
		var lastID string
		for _, raw := range entries {
			pair, ok := raw.([]any)
			if !ok || len(pair) != 2 {
				return nil, errors.New("malformed stream entry")
			}
			id, ok := pair[0].(string)
			if !ok || id == "" {
				return nil, errors.New("malformed stream entry id")
			}
			var kv []string
			if m, ok := pair[1].(map[string]any); ok {
				for f, x := range m {
					xs, _ := x.(string)
					kv = append(kv, f, xs)
				}
			} else {
				kv = strs(pair[1])
			}
			if len(kv) < 2 || len(kv)%2 != 0 {
				return nil, fmt.Errorf("stream entry %s has malformed fields", id)
			}
			cmd := make([]string, 0, 3+len(kv))
			cmd = append(cmd, "XADD", key, id)
			cmd = append(cmd, kv...)
			out = append(out, cmd)
			lastID = id
		}
		if len(entries) < batch {
			break
		}
		start = "(" + lastID
	}
	return out, nil
}

// chunk splits large collections into commands of at most 1000 elements.
func chunk(cmd, key string, items []string, stride int) [][]string {
	if len(items) == 0 {
		return nil
	}
	per := 1000 * stride
	var out [][]string
	for i := 0; i < len(items); i += per {
		end := min(i+per, len(items))
		out = append(out, append([]string{cmd, key}, items[i:end]...))
	}
	return out
}

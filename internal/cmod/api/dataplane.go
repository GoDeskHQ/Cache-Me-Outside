package api

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/compat"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/migrate"
	rp "github.com/GoDeskHQ/Cache-Me-Outside/internal/resp"
)

// Data-plane tools for the user's own instances: compatibility check, live
// migration, key workbench and monitoring. The instance ACL user and password
// come from request headers on each call and are never stored or logged.
const (
	hdrInstUser = "X-Instance-User"
	hdrInstPass = "X-Instance-Password"
)

func (s *Server) instOptions(i *store.Instance, user, pass string) rp.Options {
	ep := s.endpointFor(i.ID, i.Name, user)
	o := rp.Options{Addr: net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port)), Username: user, Password: pass, Timeout: 5 * time.Second}
	if o.Username == "default" {
		o.Username = ""
	}
	if ep.TLS {
		o.TLS = &tls.Config{ServerName: ep.Host, MinVersion: tls.VersionTLS12}
	}
	return o
}

// dataConn connects to the caller's own instance with the credentials in the
// request headers.
func (s *Server) dataConn(w http.ResponseWriter, r *http.Request) (*store.Instance, *rp.Conn) {
	i := s.own(w, r)
	if i == nil {
		return nil, nil
	}
	user := r.Header.Get(hdrInstUser)
	if user != "" && user != "default" && !aclUserRe.MatchString(user) {
		writeErr(w, http.StatusBadRequest, "invalid instance username")
		return nil, nil
	}
	c, err := rp.Dial(r.Context(), s.instOptions(i, user, r.Header.Get(hdrInstPass)))
	if err != nil {
		writeErr(w, http.StatusBadGateway, "could not connect to the instance: "+safeErr(err))
		return nil, nil
	}
	return i, c
}

func safeErr(err error) string {
	m := err.Error()
	if strings.Contains(m, "WRONGPASS") || strings.Contains(m, "NOAUTH") || strings.Contains(strings.ToLower(m), "invalid username-password") {
		return "authentication failed; check the ACL user and password"
	}
	if len(m) > 200 {
		m = m[:200]
	}
	return m
}

func call(c *rp.Conn, args ...string) (any, error) {
	v, err := c.Do(args...)
	if err != nil {
		return nil, err
	}
	if e, ok := v.(rp.Error); ok {
		return nil, e
	}
	return v, nil
}

func asStrings(v any) []string {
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

// ---- compatibility check ----

func (s *Server) compatCheck(w http.ResponseWriter, r *http.Request) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	user := r.Header.Get(hdrInstUser)
	o := s.instOptions(i, user, r.Header.Get(hdrInstPass))
	ep := s.endpointFor(i.ID, i.Name, user)
	start := time.Now()
	rep, err := compat.Probe(r.Context(), compat.ProbeOptions{Addr: o.Addr, Username: o.Username, Password: o.Password, TLS: ep.TLS, ServerName: ep.Host, Timeout: 5 * time.Second})
	if err != nil {
		writeErr(w, http.StatusBadGateway, "compatibility check failed: "+safeErr(err))
		return
	}
	pass := 0
	for _, c := range rep.Checks {
		if c.OK {
			pass++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": rep, "passed": pass, "total": len(rep.Checks), "elapsed_ms": time.Since(start).Milliseconds()})
}

// ---- live migration ----

// safeSource resolves the source host and refuses loopback, private,
// link-local and other internal targets unless the deployment allows them
// (local testing). The connection then goes to the resolved address so a DNS
// change between check and dial cannot redirect it.
func (s *Server) safeSource(ctx context.Context, e *migrate.Endpoint) error {
	host, port, err := net.SplitHostPort(e.Options.Addr)
	if err != nil {
		return fmt.Errorf("invalid source address")
	}
	if p, _ := strconv.Atoi(port); p < 1 || p > 65535 {
		return fmt.Errorf("invalid source port")
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("could not resolve the source host")
	}
	ip := ips[0].IP
	if !s.Cfg.MigrateAllowPrivate && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast()) {
		return fmt.Errorf("the source must be a public Redis or Valkey endpoint")
	}
	if e.Options.TLS != nil && e.Options.TLS.ServerName == "" {
		e.Options.TLS.ServerName = host
	}
	e.Options.Addr = net.JoinHostPort(ip.String(), port)
	return nil
}

func (s *Server) migrateInto(w http.ResponseWriter, r *http.Request) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	var in struct {
		SourceURI string `json:"source_uri"`
		Prefix    string `json:"prefix"`
		DryRun    bool   `json:"dry_run"`
		BatchSize int    `json:"batch_size"`
		Replace   bool   `json:"replace"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.BatchSize == 0 {
		in.BatchSize = 100
	}
	if in.BatchSize < 1 || in.BatchSize > 5000 || !migPrefixRe.MatchString(in.Prefix) {
		writeErr(w, http.StatusBadRequest, "batch_size must be 1-5000; prefix may use letters, digits and :_.-/ (up to 128)")
		return
	}
	src, err := migrate.ParseURL(in.SourceURI, "")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "source_uri must look like redis://host:port or rediss://host:port")
		return
	}
	if err := s.safeSource(r.Context(), &src); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	user := r.Header.Get(hdrInstUser)
	dst := migrate.Endpoint{Options: s.instOptions(i, user, r.Header.Get(hdrInstPass))}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	start := time.Now()
	sum, err := migrate.Run(ctx, src, dst, migrate.Options{Pattern: in.Prefix + "*", Batch: in.BatchSize, DryRun: in.DryRun, Replace: in.Replace})
	if err != nil {
		writeErr(w, http.StatusBadGateway, "migration failed: "+scrub(safeErr(err), in.SourceURI))
		return
	}
	errs := make([]string, 0, len(sum.Errors))
	for _, e := range sum.Errors {
		errs = append(errs, scrub(e, in.SourceURI))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"scanned": sum.Scanned, "migrated": sum.Copied, "skipped": sum.Skipped, "existing": sum.Existing, "expired": sum.Expired,
		"by_type": sum.ByType, "errors": len(errs), "error_details": errs, "dry_run": sum.DryRun, "elapsed_ms": time.Since(start).Milliseconds(),
	})
}

var migPrefixRe = regexp.MustCompile(`^[A-Za-z0-9:_./-]{0,128}$`)

// scrub removes the source URI (which may carry a password) from a message.
func scrub(msg, uri string) string {
	if uri != "" {
		msg = strings.ReplaceAll(msg, uri, "[source]")
	}
	return msg
}

// ---- key workbench ----

type keyRow struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	TTLMs int64  `json:"ttl_ms"`
}

func validKey(k string) bool { return k != "" && len(k) <= 1024 && !strings.ContainsAny(k, "\r\n") }

func (s *Server) dataKeys(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix, cursor := q.Get("prefix"), q.Get("cursor")
	if cursor == "" {
		cursor = "0"
	}
	if _, err := strconv.ParseUint(cursor, 10, 64); err != nil || len(prefix) > 256 || strings.ContainsAny(prefix, "*?[]\r\n") {
		writeErr(w, http.StatusBadRequest, "invalid cursor or prefix")
		return
	}
	_, c := s.dataConn(w, r)
	if c == nil {
		return
	}
	defer c.Close()
	count, _ := strconv.Atoi(q.Get("count"))
	if count <= 0 || count > 500 {
		count = 100
	}
	v, err := call(c, "SCAN", cursor, "MATCH", prefix+"*", "COUNT", strconv.Itoa(count))
	if err != nil {
		writeErr(w, http.StatusBadGateway, safeErr(err))
		return
	}
	a, _ := v.([]any)
	if len(a) != 2 {
		writeErr(w, http.StatusBadGateway, "unexpected SCAN reply")
		return
	}
	next, _ := a[0].(string)
	rows := []keyRow{}
	for _, k := range asStrings(a[1]) {
		t, _ := call(c, "TYPE", k)
		ttl, _ := call(c, "PTTL", k)
		ts, _ := t.(string)
		tn, _ := ttl.(int64)
		rows = append(rows, keyRow{k, ts, tn})
	}
	writeJSON(w, http.StatusOK, map[string]any{"cursor": next, "keys": rows})
}

const maxItems = 200

func (s *Server) dataKey(w http.ResponseWriter, r *http.Request) {
	k := r.URL.Query().Get("key")
	if !validKey(k) {
		writeErr(w, http.StatusBadRequest, "invalid key")
		return
	}
	_, c := s.dataConn(w, r)
	if c == nil {
		return
	}
	defer c.Close()
	tv, err := call(c, "TYPE", k)
	if err != nil {
		writeErr(w, http.StatusBadGateway, safeErr(err))
		return
	}
	typ, _ := tv.(string)
	if typ == "none" {
		writeErr(w, http.StatusNotFound, "key not found")
		return
	}
	ttl, _ := call(c, "PTTL", k)
	out := map[string]any{"key": k, "type": typ, "ttl_ms": ttl, "truncated": false}
	n := strconv.Itoa(maxItems - 1)
	var size any
	switch typ {
	case "string":
		v, _ := call(c, "GETRANGE", k, "0", "65535")
		size, _ = call(c, "STRLEN", k)
		out["value"] = v
	case "hash":
		size, _ = call(c, "HLEN", k)
		v, _ := call(c, "HSCAN", k, "0", "COUNT", strconv.Itoa(maxItems))
		m := map[string]string{}
		if a, ok := v.([]any); ok && len(a) == 2 {
			f := asStrings(a[1])
			for x := 0; x+1 < len(f); x += 2 {
				m[f[x]] = f[x+1]
			}
		}
		out["value"] = m
	case "list":
		size, _ = call(c, "LLEN", k)
		v, _ := call(c, "LRANGE", k, "0", n)
		out["value"] = asStrings(v)
	case "set":
		size, _ = call(c, "SCARD", k)
		v, _ := call(c, "SSCAN", k, "0", "COUNT", strconv.Itoa(maxItems))
		if a, ok := v.([]any); ok && len(a) == 2 {
			out["value"] = asStrings(a[1])
		}
	case "zset":
		size, _ = call(c, "ZCARD", k)
		v, _ := call(c, "ZRANGE", k, "0", n, "WITHSCORES")
		f := asStrings(v)
		type member struct {
			Member string `json:"member"`
			Score  string `json:"score"`
		}
		ms := []member{}
		for x := 0; x+1 < len(f); x += 2 {
			ms = append(ms, member{f[x], f[x+1]})
		}
		out["value"] = ms
	default:
		out["value"] = nil
	}
	out["size"] = size
	if sz, ok := size.(int64); ok && ((typ == "string" && sz > 65536) || (typ != "string" && sz > maxItems)) {
		out["truncated"] = true
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) putDataKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key        string `json:"key"`
		Value      string `json:"value"`
		TTLSeconds int64  `json:"ttl_seconds"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !validKey(in.Key) || len(in.Value) > 512*1024 || in.TTLSeconds < 0 || in.TTLSeconds > 10*365*86400 {
		writeErr(w, http.StatusBadRequest, "key up to 1024 bytes, value up to 512 KiB, ttl_seconds 0-315360000")
		return
	}
	_, c := s.dataConn(w, r)
	if c == nil {
		return
	}
	defer c.Close()
	args := []string{"SET", in.Key, in.Value}
	if in.TTLSeconds > 0 {
		args = append(args, "EX", strconv.FormatInt(in.TTLSeconds, 10))
	}
	if _, err := call(c, args...); err != nil {
		writeErr(w, http.StatusBadGateway, safeErr(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": in.Key, "type": "string", "ttl_seconds": in.TTLSeconds})
}

func (s *Server) deleteDataKey(w http.ResponseWriter, r *http.Request) {
	k := r.URL.Query().Get("key")
	if !validKey(k) {
		writeErr(w, http.StatusBadRequest, "invalid key")
		return
	}
	_, c := s.dataConn(w, r)
	if c == nil {
		return
	}
	defer c.Close()
	v, err := call(c, "DEL", k)
	if err != nil {
		writeErr(w, http.StatusBadGateway, safeErr(err))
		return
	}
	if n, _ := v.(int64); n == 0 {
		writeErr(w, http.StatusNotFound, "key not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

package cmo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client talks to the cmod control-plane API with an API token
// (create one under Account > API tokens or with "cmo login").
type Client struct {
	BaseURL string // for example https://cache.example.com
	Token   string // cmo_tok_...
	HTTP    *http.Client
}

// NewClient returns a client with a 30 second timeout.
func NewClient(baseURL, token string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), Token: token, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// APIError is a non-2xx answer from cmod.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("cmod: %d %s", e.Status, e.Message) }

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return &APIError{Status: resp.StatusCode, Message: e.Error}
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// Instance is a managed cache instance.
type Instance struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Status         string `json:"status"`
	MemoryMB       int    `json:"memory_mb"`
	EvictionPolicy string `json:"eviction_policy"`
	Encrypted      bool   `json:"encrypted"`
}

func (c *Client) Instances(ctx context.Context) ([]Instance, error) {
	var r struct {
		Instances []Instance `json:"instances"`
	}
	err := c.do(ctx, "GET", "/api/instances", nil, &r)
	return r.Instances, err
}

func (c *Client) CreateInstance(ctx context.Context, name string, memoryMB int) (*Instance, error) {
	in := map[string]any{"name": name}
	if memoryMB > 0 {
		in["memory_mb"] = memoryMB
	}
	var i Instance
	return &i, c.do(ctx, "POST", "/api/instances", in, &i)
}

// Snapshot is a requested or finished BGSAVE.
type Snapshot struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
	RequestedAt int64  `json:"requested_at"`
}

func (c *Client) RequestSnapshot(ctx context.Context, instanceID string) (*Snapshot, error) {
	var s Snapshot
	return &s, c.do(ctx, "POST", "/api/instances/"+url.PathEscape(instanceID)+"/snapshots", nil, &s)
}

func (c *Client) Snapshots(ctx context.Context, instanceID string) ([]Snapshot, error) {
	var r struct {
		Snapshots []Snapshot `json:"snapshots"`
	}
	err := c.do(ctx, "GET", "/api/instances/"+url.PathEscape(instanceID)+"/snapshots", nil, &r)
	return r.Snapshots, err
}

// ConnectInfo is the connection string and snippets for an instance.
type ConnectInfo struct {
	ConnectionString string `json:"connection_string"`
	PasswordEnv      string `json:"password_env"`
}

func (c *Client) Connect(ctx context.Context, instanceID, user string) (*ConnectInfo, error) {
	p := "/api/instances/" + url.PathEscape(instanceID) + "/connect"
	if user != "" {
		p += "?user=" + url.QueryEscape(user)
	}
	var ci ConnectInfo
	return &ci, c.do(ctx, "GET", p, nil, &ci)
}

// Memory is one agent memory.
type Memory struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"`
	Key       string  `json:"key,omitempty"`
	Content   string  `json:"content"`
	Tags      string  `json:"tags,omitempty"`
	Session   string  `json:"session,omitempty"`
	CreatedAt int64   `json:"created_at"`
	Score     float64 `json:"score,omitempty"`
}

// RememberInput is what to store. Kind is fact, preference, decision,
// event, note, status or context.
type RememberInput struct {
	Kind       string   `json:"kind"`
	Content    string   `json:"content"`
	Key        string   `json:"key,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Session    string   `json:"session,omitempty"`
	TTLSeconds int64    `json:"ttl_seconds,omitempty"`
	IfMatch    string   `json:"if_match,omitempty"`
}

// RememberResult says whether the write superseded or duplicated.
type RememberResult struct {
	Memory     Memory `json:"memory"`
	Superseded string `json:"superseded,omitempty"`
	Duplicate  bool   `json:"duplicate"`
}

func bank(b string) string { return "/api/memory/banks/" + url.PathEscape(b) }

func (c *Client) CreateBank(ctx context.Context, name string, retentionDays int) error {
	return c.do(ctx, "POST", "/api/memory/banks", map[string]any{"name": name, "retention_days": retentionDays}, nil)
}

func (c *Client) Remember(ctx context.Context, bankName string, in RememberInput) (*RememberResult, error) {
	var r RememberResult
	return &r, c.do(ctx, "POST", bank(bankName)+"/memories", in, &r)
}

// RecallOptions filters a recall; AsOf is a unix time.
type RecallOptions struct {
	Kind, Tag, Session string
	AsOf               int64
	Limit              int
}

func (c *Client) Recall(ctx context.Context, bankName, query string, o RecallOptions) ([]Memory, error) {
	q := url.Values{}
	if query != "" {
		q.Set("q", query)
	}
	for k, v := range map[string]string{"kind": o.Kind, "tag": o.Tag, "session": o.Session} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if o.AsOf > 0 {
		q.Set("as_of", strconv.FormatInt(o.AsOf, 10))
	}
	if o.Limit > 0 {
		q.Set("limit", strconv.Itoa(o.Limit))
	}
	var r struct {
		Memories []Memory `json:"memories"`
	}
	err := c.do(ctx, "GET", bank(bankName)+"/memories?"+q.Encode(), nil, &r)
	return r.Memories, err
}

// Brief is the session brief an agent reads first.
type Brief struct {
	Status      *Memory        `json:"status"`
	Preferences []Memory       `json:"preferences"`
	Decisions   []Memory       `json:"decisions"`
	Events      []Memory       `json:"events"`
	Counts      map[string]int `json:"counts"`
}

func (c *Client) Brief(ctx context.Context, bankName, session string) (*Brief, error) {
	p := bank(bankName) + "/brief"
	if session != "" {
		p += "?session=" + url.QueryEscape(session)
	}
	var b Brief
	return &b, c.do(ctx, "GET", p, nil, &b)
}

func (c *Client) Forget(ctx context.Context, bankName, memoryID string) error {
	return c.do(ctx, "DELETE", bank(bankName)+"/memories/"+url.PathEscape(memoryID), nil, nil)
}

// Checkpoint saves a named point in time and returns its id.
func (c *Client) Checkpoint(ctx context.Context, bankName, name string) (string, error) {
	var r struct {
		ID string `json:"id"`
	}
	err := c.do(ctx, "POST", bank(bankName)+"/checkpoints", map[string]string{"name": name}, &r)
	return r.ID, err
}

// Restore makes the live memories match a checkpoint.
func (c *Client) Restore(ctx context.Context, bankName, checkpointID string) (restored, retired int, err error) {
	var r struct {
		Restored int `json:"restored"`
		Retired  int `json:"retired"`
	}
	err = c.do(ctx, "POST", bank(bankName)+"/checkpoints/"+url.PathEscape(checkpointID)+"/restore", nil, &r)
	return r.Restored, r.Retired, err
}

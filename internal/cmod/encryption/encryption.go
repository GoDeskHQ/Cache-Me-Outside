// Package encryption is the encryption-at-rest hook for managed instances.
// Keys are created and held by the Encryptoglyph service; cmod stores only
// the opaque key reference and never handles key material or ships its own
// cryptography for this.
package encryption

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

var ErrDisabled = errors.New("encryption at rest is not configured")

type Provider interface {
	Name() string
	CreateKey(ctx context.Context, subject string) (keyRef string, err error)
	DestroyKey(ctx context.Context, keyRef string) error
}

// None is used when CMO_ENCRYPTOGLYPH_URL is not set.
type None struct{}

func (None) Name() string                                      { return "none" }
func (None) CreateKey(context.Context, string) (string, error) { return "", ErrDisabled }
func (None) DestroyKey(context.Context, string) error          { return nil }

// Encryptoglyph calls the Encryptoglyph key service:
//
//	POST   {base}/v1/keys          {"subject": "...", "purpose": "at-rest"} -> {"key_ref": "..."}
//	DELETE {base}/v1/keys/{key_ref}
type Encryptoglyph struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

func (e *Encryptoglyph) Name() string { return "encryptoglyph" }

func (e *Encryptoglyph) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+e.Token)
	req.Header.Set("Content-Type", "application/json")
	c := e.HTTP
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("encryptoglyph %s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(out)
	}
	return nil
}

func (e *Encryptoglyph) CreateKey(ctx context.Context, subject string) (string, error) {
	var out struct {
		KeyRef string `json:"key_ref"`
	}
	if err := e.do(ctx, http.MethodPost, "/v1/keys", map[string]string{"subject": subject, "purpose": "at-rest"}, &out); err != nil {
		return "", err
	}
	if out.KeyRef == "" {
		return "", errors.New("encryptoglyph returned no key_ref")
	}
	return out.KeyRef, nil
}

func (e *Encryptoglyph) DestroyKey(ctx context.Context, ref string) error {
	return e.do(ctx, http.MethodDelete, "/v1/keys/"+url.PathEscape(ref), nil, nil)
}

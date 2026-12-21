package encryption

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// LocalSealedPrefix matches the existing CMO_MEMORY_KEY format so all
	// previously sealed memories remain readable without migration.
	LocalSealedPrefix = "enc:v1:"
	// EncryptoglyphSealedPrefix identifies envelope-encrypted memories whose
	// per-record DEK was wrapped by an Encryptoglyph KEK.
	EncryptoglyphSealedPrefix = "enc:eg1:"
)

// MemoryKeyProvider seals and opens SideKar memory payloads at rest.
type MemoryKeyProvider interface {
	Name() string
	KeyID() string
	Enabled() bool
	Seal(ctx context.Context, plaintext string) (string, error)
	Open(ctx context.Context, stored string) (string, error)
}

// MemoryKeyConfig configures the SideKar memory encryption provider.
type MemoryKeyConfig struct {
	LocalKey           string
	EncryptoglyphURL   string
	EncryptoglyphToken string
	EncryptoglyphKeyID string
	HTTP               *http.Client
}

// NewMemoryKeyProvider returns an Encryptoglyph provider when URL and KeyID are
// configured (with optional local fallback for reading legacy enc:v1: records),
// otherwise a local AES-256-GCM provider when LocalKey is set, otherwise
// plaintext.
func NewMemoryKeyProvider(cfg MemoryKeyConfig) MemoryKeyProvider {
	var local *LocalMemoryKeyProvider
	if strings.TrimSpace(cfg.LocalKey) != "" {
		local = NewLocalMemoryKeyProvider(cfg.LocalKey)
	}
	if strings.TrimSpace(cfg.EncryptoglyphURL) != "" && strings.TrimSpace(cfg.EncryptoglyphKeyID) != "" {
		return &EncryptoglyphMemoryKeyProvider{
			BaseURL:  strings.TrimRight(strings.TrimSpace(cfg.EncryptoglyphURL), "/"),
			Token:    strings.TrimSpace(cfg.EncryptoglyphToken),
			KEKID:    strings.TrimSpace(cfg.EncryptoglyphKeyID),
			HTTP:     cfg.HTTP,
			Fallback: local,
		}
	}
	if local != nil {
		return local
	}
	return PlaintextMemoryKeyProvider{}
}

// PlaintextMemoryKeyProvider leaves memories unencrypted when no key is set.
type PlaintextMemoryKeyProvider struct{}

func (PlaintextMemoryKeyProvider) Name() string  { return "none" }
func (PlaintextMemoryKeyProvider) KeyID() string { return "" }
func (PlaintextMemoryKeyProvider) Enabled() bool { return false }

func (PlaintextMemoryKeyProvider) Seal(_ context.Context, plaintext string) (string, error) {
	return plaintext, nil
}

func (PlaintextMemoryKeyProvider) Open(_ context.Context, stored string) (string, error) {
	if strings.HasPrefix(stored, LocalSealedPrefix) || strings.HasPrefix(stored, EncryptoglyphSealedPrefix) {
		return "", errors.New("memory is sealed but no memory encryption key is configured")
	}
	return stored, nil
}

// LocalMemoryKeyProvider seals memories with AES-256-GCM derived from
// CMO_MEMORY_KEY (enc:v1: format).
type LocalMemoryKeyProvider struct {
	key  [32]byte
	aead cipher.AEAD
}

func NewLocalMemoryKeyProvider(secret string) *LocalMemoryKeyProvider {
	k := sha256.Sum256([]byte("cmo-memory-v1:" + secret))
	block, err := aes.NewCipher(k[:])
	if err != nil {
		panic(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return &LocalMemoryKeyProvider{key: k, aead: gcm}
}

func (*LocalMemoryKeyProvider) Name() string  { return "local" }
func (*LocalMemoryKeyProvider) KeyID() string { return "local:v1" }
func (*LocalMemoryKeyProvider) Enabled() bool { return true }

func (p *LocalMemoryKeyProvider) Seal(_ context.Context, plaintext string) (string, error) {
	nonce := make([]byte, p.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := p.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return LocalSealedPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func (p *LocalMemoryKeyProvider) Open(_ context.Context, stored string) (string, error) {
	if strings.HasPrefix(stored, EncryptoglyphSealedPrefix) {
		return "", errors.New("memory is sealed with Encryptoglyph but Encryptoglyph key provider is not configured")
	}
	rest, ok := strings.CutPrefix(stored, LocalSealedPrefix)
	if !ok {
		return stored, nil
	}
	b, err := base64.StdEncoding.DecodeString(rest)
	if err != nil || len(b) < p.aead.NonceSize() {
		return "", errors.New("corrupt sealed memory")
	}
	plain, err := p.aead.Open(nil, b[:p.aead.NonceSize()], b[p.aead.NonceSize():], nil)
	if err != nil {
		return "", errors.New("memory could not be unsealed")
	}
	return string(plain), nil
}

// EncryptoglyphMemoryKeyProvider performs envelope encryption: each memory is
// sealed with a random 32-byte AES-256-GCM DEK, and that DEK is wrapped/unwrapped
// via Encryptoglyph's KEK endpoints:
//
//	POST {base}/v1/keys/{key_id}/wrap   {"plaintext": "<base64-dek>"} -> {"ciphertext": "...", "key_version": "..."}
//	POST {base}/v1/keys/{key_id}/unwrap {"ciphertext": "..."}         -> {"plaintext": "<base64-dek>"}
type EncryptoglyphMemoryKeyProvider struct {
	BaseURL  string
	Token    string
	KEKID    string
	HTTP     *http.Client
	Fallback *LocalMemoryKeyProvider
}

type egEnvelope struct {
	KeyID      string `json:"key_id"`
	KeyVersion string `json:"key_version,omitempty"`
	WrappedDEK string `json:"wrapped_dek"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

func (*EncryptoglyphMemoryKeyProvider) Name() string    { return "encryptoglyph" }
func (p *EncryptoglyphMemoryKeyProvider) KeyID() string { return p.KEKID }
func (*EncryptoglyphMemoryKeyProvider) Enabled() bool   { return true }

func (p *EncryptoglyphMemoryKeyProvider) doJSON(ctx context.Context, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	if p.Token != "" {
		req.Header.Set("Authorization", "Bearer "+p.Token)
	}
	req.Header.Set("Content-Type", "application/json")
	c := p.HTTP
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("encryptoglyph %s: HTTP %d", path, resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(out)
	}
	return nil
}

func (p *EncryptoglyphMemoryKeyProvider) Seal(ctx context.Context, plaintext string) (string, error) {
	dek := make([]byte, 32)
	if _, err := rand.Read(dek); err != nil {
		return "", err
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, []byte(plaintext), []byte(p.KEKID))

	var wrapResp struct {
		Ciphertext string `json:"ciphertext"`
		KeyVersion string `json:"key_version"`
	}
	path := "/v1/keys/" + url.PathEscape(p.KEKID) + "/wrap"
	err = p.doJSON(ctx, path, map[string]string{
		"plaintext": base64.StdEncoding.EncodeToString(dek),
	}, &wrapResp)
	if err != nil {
		return "", err
	}
	if wrapResp.Ciphertext == "" {
		return "", errors.New("encryptoglyph wrap returned empty ciphertext")
	}

	env := egEnvelope{
		KeyID:      p.KEKID,
		KeyVersion: wrapResp.KeyVersion,
		WrappedDEK: wrapResp.Ciphertext,
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ct),
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	return EncryptoglyphSealedPrefix + base64.StdEncoding.EncodeToString(raw), nil
}

func (p *EncryptoglyphMemoryKeyProvider) Open(ctx context.Context, stored string) (string, error) {
	if strings.HasPrefix(stored, LocalSealedPrefix) {
		if p.Fallback != nil {
			return p.Fallback.Open(ctx, stored)
		}
		return "", errors.New("memory is sealed with local key but CMO_MEMORY_KEY is not set")
	}
	rest, ok := strings.CutPrefix(stored, EncryptoglyphSealedPrefix)
	if !ok {
		return stored, nil
	}
	raw, err := base64.StdEncoding.DecodeString(rest)
	if err != nil {
		return "", errors.New("corrupt encryptoglyph envelope")
	}
	var env egEnvelope
	if err := json.Unmarshal(raw, &env); err != nil || env.WrappedDEK == "" || env.Nonce == "" || env.Ciphertext == "" {
		return "", errors.New("corrupt encryptoglyph envelope")
	}
	keyID := env.KeyID
	if keyID == "" {
		keyID = p.KEKID
	}
	var unwrapResp struct {
		Plaintext string `json:"plaintext"`
	}
	path := "/v1/keys/" + url.PathEscape(keyID) + "/unwrap"
	if err := p.doJSON(ctx, path, map[string]string{"ciphertext": env.WrappedDEK}, &unwrapResp); err != nil {
		return "", err
	}
	dek, err := base64.StdEncoding.DecodeString(unwrapResp.Plaintext)
	if err != nil || len(dek) != 32 {
		return "", errors.New("encryptoglyph unwrap returned invalid DEK")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return "", errors.New("corrupt encryptoglyph nonce")
	}
	ct, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return "", errors.New("corrupt encryptoglyph ciphertext")
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte(keyID))
	if err != nil {
		return "", errors.New("memory could not be unsealed")
	}
	return string(plain), nil
}

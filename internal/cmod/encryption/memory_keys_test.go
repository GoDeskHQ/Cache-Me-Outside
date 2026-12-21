package encryption

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalMemoryKeyProvider(t *testing.T) {
	p := NewMemoryKeyProvider(MemoryKeyConfig{LocalKey: "test-local-secret"})
	if p.Name() != "local" || !p.Enabled() {
		t.Fatalf("expected local provider, got %s enabled=%v", p.Name(), p.Enabled())
	}
	sealed, err := p.Seal(context.Background(), "hello sidekar")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if !strings.HasPrefix(sealed, LocalSealedPrefix) {
		t.Fatalf("expected prefix %q, got %q", LocalSealedPrefix, sealed)
	}
	plain, err := p.Open(context.Background(), sealed)
	if err != nil || plain != "hello sidekar" {
		t.Fatalf("open: got %q err=%v", plain, err)
	}
	plain, err = p.Open(context.Background(), "plain record")
	if err != nil || plain != "plain record" {
		t.Fatalf("open plain: got %q err=%v", plain, err)
	}
}

func TestEncryptoglyphMemoryKeyProviderAndFallback(t *testing.T) {
	var wrapCalls, unwrapCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-eg-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/wrap"):
			wrapCalls++
			var req struct {
				Plaintext string `json:"plaintext"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			wrapped := "egwrap:" + req.Plaintext
			_ = json.NewEncoder(w).Encode(map[string]string{
				"ciphertext":  base64.StdEncoding.EncodeToString([]byte(wrapped)),
				"key_version": "v2",
			})
		case strings.HasSuffix(r.URL.Path, "/unwrap"):
			unwrapCalls++
			var req struct {
				Ciphertext string `json:"ciphertext"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			raw, err := base64.StdEncoding.DecodeString(req.Ciphertext)
			if err != nil {
				http.Error(w, "bad ciphertext", http.StatusBadRequest)
				return
			}
			pt := strings.TrimPrefix(string(raw), "egwrap:")
			_ = json.NewEncoder(w).Encode(map[string]string{"plaintext": pt})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	local := NewLocalMemoryKeyProvider("legacy-local-key")
	legacySealed, err := local.Seal(context.Background(), "legacy fact")
	if err != nil {
		t.Fatalf("local seal: %v", err)
	}

	eg := NewMemoryKeyProvider(MemoryKeyConfig{
		LocalKey:           "legacy-local-key",
		EncryptoglyphURL:   srv.URL,
		EncryptoglyphToken: "test-eg-token",
		EncryptoglyphKeyID: "sidekar-kek-1",
		HTTP:               srv.Client(),
	})
	if eg.Name() != "encryptoglyph" || eg.KeyID() != "sidekar-kek-1" || !eg.Enabled() {
		t.Fatalf("unexpected provider: name=%s key=%s enabled=%v", eg.Name(), eg.KeyID(), eg.Enabled())
	}

	sealed, err := eg.Seal(context.Background(), "secret architectural decision")
	if err != nil {
		t.Fatalf("eg seal: %v", err)
	}
	if !strings.HasPrefix(sealed, EncryptoglyphSealedPrefix) {
		t.Fatalf("expected prefix %q, got %q", EncryptoglyphSealedPrefix, sealed)
	}
	plain, err := eg.Open(context.Background(), sealed)
	if err != nil || plain != "secret architectural decision" {
		t.Fatalf("eg open: got %q err=%v", plain, err)
	}
	if wrapCalls != 1 || unwrapCalls != 1 {
		t.Fatalf("expected 1 wrap and 1 unwrap call, got wrap=%d unwrap=%d", wrapCalls, unwrapCalls)
	}

	gotLegacy, err := eg.Open(context.Background(), legacySealed)
	if err != nil || gotLegacy != "legacy fact" {
		t.Fatalf("fallback open: got %q err=%v", gotLegacy, err)
	}
}

func TestPlaintextProviderRejectsSealed(t *testing.T) {
	p := NewMemoryKeyProvider(MemoryKeyConfig{})
	if p.Enabled() || p.Name() != "none" {
		t.Fatalf("expected none provider")
	}
	if _, err := p.Open(context.Background(), LocalSealedPrefix+"abc"); err == nil {
		t.Fatalf("expected error opening sealed data without key")
	}
	if _, err := p.Open(context.Background(), EncryptoglyphSealedPrefix+"abc"); err == nil {
		t.Fatalf("expected error opening encryptoglyph data without key")
	}
}

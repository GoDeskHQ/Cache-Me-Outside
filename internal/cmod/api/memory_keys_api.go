package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/encryption"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

func (s *Server) memoryKeyProvider() encryption.MemoryKeyProvider {
	if s.MemKey != nil {
		return s.MemKey
	}
	return encryption.NewMemoryKeyProvider(encryption.MemoryKeyConfig{
		LocalKey:           s.Cfg.MemoryKey,
		EncryptoglyphURL:   s.Cfg.EncryptoglyphURL,
		EncryptoglyphToken: s.Cfg.EncryptoglyphToken,
		EncryptoglyphKeyID: s.Cfg.EncryptoglyphKeyID,
	})
}

func (s *Server) sealCtx(ctx context.Context, plain string) (string, error) {
	return s.memoryKeyProvider().Seal(ctx, plain)
}

func (s *Server) openCtx(ctx context.Context, stored string) (string, error) {
	return s.memoryKeyProvider().Open(ctx, stored)
}

func (s *Server) openAllCtx(ctx context.Context, ms []store.Memory) ([]store.Memory, error) {
	for i := range ms {
		c, err := s.openCtx(ctx, ms[i].Content)
		if err != nil {
			return nil, err
		}
		ms[i].Content = c
	}
	return ms, nil
}

func (s *Server) buildMemoryCtx(ctx context.Context, bankID string, in memoryIn) (store.Memory, string) {
	if bad := validMemory(in); bad != "" {
		return store.Memory{}, bad
	}
	sealed, err := s.sealCtx(ctx, in.Content)
	if err != nil {
		return store.Memory{}, "memory encryption failed: " + err.Error()
	}
	m := store.Memory{
		BankID:  bankID,
		Kind:    in.Kind,
		Key:     in.Key,
		Content: sealed,
		Tags:    strings.Join(in.Tags, ","),
		Session: in.Session,
		Hash:    contentHash(in.Kind, in.Content),
	}
	if in.TTLSeconds > 0 {
		m.ExpiresAt = time.Now().Unix() + in.TTLSeconds
	}
	return m, ""
}

// rotateMemoryKeys re-wraps stored memories across one bank or all banks owned
// by the authenticated user using the active MemoryKeyProvider.
func (s *Server) rotateMemoryKeys(w http.ResponseWriter, r *http.Request) {
	p := s.memoryKeyProvider()
	if !p.Enabled() {
		writeErr(w, http.StatusBadRequest, "no memory encryption key provider is configured")
		return
	}
	var in struct {
		Bank string `json:"bank"`
	}
	if r.ContentLength > 0 {
		if !decode(w, r, &in) {
			return
		}
	}
	u := userFrom(r)
	var banks []store.MemoryBank
	if strings.TrimSpace(in.Bank) != "" {
		b, err := s.DB.Bank(r.Context(), u.ID, strings.TrimSpace(in.Bank))
		if err != nil {
			s.storeErr(w, err)
			return
		}
		banks = []store.MemoryBank{b}
	} else {
		var err error
		banks, err = s.DB.Banks(r.Context(), u.ID)
		if err != nil {
			s.storeErr(w, err)
			return
		}
	}

	rotated := 0
	for _, b := range banks {
		ms, err := s.DB.Memories(r.Context(), b.ID, store.MemoryQuery{History: true, Limit: 5000})
		if err != nil {
			s.storeErr(w, err)
			return
		}
		for _, m := range ms {
			plain, err := p.Open(r.Context(), m.Content)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "could not unseal memory "+m.ID+": "+err.Error())
				return
			}
			sealed, err := p.Seal(r.Context(), plain)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "could not reseal memory "+m.ID+": "+err.Error())
				return
			}
			if err := s.DB.UpdateMemoryContent(r.Context(), b.ID, m.ID, sealed); err != nil {
				s.storeErr(w, err)
				return
			}
			rotated++
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"provider":        p.Name(),
		"key_id":          p.KeyID(),
		"banks_processed": len(banks),
		"records_rotated": rotated,
	})
}

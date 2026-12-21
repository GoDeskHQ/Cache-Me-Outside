package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmo/client"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/encryption"
)

type autosaveBankBundle struct {
	Bank         string          `json:"bank"`
	CheckpointID string          `json:"checkpoint_id,omitempty"`
	Checkpoint   string          `json:"checkpoint_name,omitempty"`
	Export       json.RawMessage `json:"export"`
}

type autosaveBundle struct {
	Format      string               `json:"format"`
	GeneratedAt string               `json:"generated_at"`
	Banks       []autosaveBankBundle `json:"banks"`
}

func runMemoryAutosave(ctx context.Context, c *client.Client, e env, banksArg []string, all bool, outPath, prefix, keyEnv string, asJSON bool) error {
	targetBanks := append([]string{}, banksArg...)
	if all || len(targetBanks) == 0 {
		var r struct {
			Banks []struct {
				Name string `json:"name"`
			} `json:"banks"`
		}
		if err := c.Do(ctx, "GET", "/api/memory/banks", nil, &r); err != nil {
			return err
		}
		targetBanks = targetBanks[:0]
		for _, b := range r.Banks {
			targetBanks = append(targetBanks, b.Name)
		}
	}
	sort.Strings(targetBanks)

	if prefix == "" {
		prefix = "autosave"
	}
	now := time.Now().UTC()
	cpName := fmt.Sprintf("%s-%s", prefix, now.Format("20060102-150405"))

	bundle := autosaveBundle{
		Format:      "cmo-sidekar-autosave-v1",
		GeneratedAt: now.Format(time.RFC3339),
		Banks:       make([]autosaveBankBundle, 0, len(targetBanks)),
	}

	for _, name := range targetBanks {
		base := "/api/memory/banks/" + url.PathEscape(name)
		var cp struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := c.Do(ctx, "POST", base+"/checkpoints", map[string]any{"name": cpName}, &cp); err != nil {
			return fmt.Errorf("checkpoint bank %s: %w", name, err)
		}
		var exp json.RawMessage
		if err := c.Do(ctx, "GET", base+"/export", nil, &exp); err != nil {
			return fmt.Errorf("export bank %s: %w", name, err)
		}
		bundle.Banks = append(bundle.Banks, autosaveBankBundle{
			Bank:         name,
			CheckpointID: cp.ID,
			Checkpoint:   cpName,
			Export:       exp,
		})
	}

	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	encrypted := false
	payload := raw
	if keyEnv != "" && e.getenv != nil {
		if secret := strings.TrimSpace(e.getenv(keyEnv)); secret != "" {
			p := encryption.NewLocalMemoryKeyProvider(secret)
			sealed, err := p.Seal(ctx, string(raw))
			if err != nil {
				return err
			}
			envObj := map[string]any{
				"format":       "cmo-sidekar-autosave-enc-v1",
				"generated_at": bundle.GeneratedAt,
				"banks":        len(bundle.Banks),
				"ciphertext":   sealed,
			}
			payload, err = json.MarshalIndent(envObj, "", "  ")
			if err != nil {
				return err
			}
			payload = append(payload, '\n')
			encrypted = true
		}
	}

	if outPath != "" {
		if err := os.WriteFile(outPath, payload, 0o600); err != nil {
			return err
		}
		if asJSON {
			return printJSON(e.out, map[string]any{
				"path":       outPath,
				"banks":      len(bundle.Banks),
				"checkpoint": cpName,
				"encrypted":  encrypted,
				"bytes":      len(payload),
			})
		}
		fmt.Fprintf(e.out, "autosaved %d bank(s) to %s (checkpoint=%s, encrypted=%v)\n", len(bundle.Banks), outPath, cpName, encrypted)
		return nil
	}
	_, err = e.out.Write(payload)
	return err
}

func runMemoryRotateKey(ctx context.Context, c *client.Client, e env, bankName string, asJSON bool) error {
	body := map[string]any{}
	if strings.TrimSpace(bankName) != "" {
		body["bank"] = strings.TrimSpace(bankName)
	}
	var r map[string]any
	if err := c.Do(ctx, "POST", "/api/memory/rotate-key", body, &r); err != nil {
		return err
	}
	if asJSON {
		return printJSON(e.out, r)
	}
	fmt.Fprintf(e.out, "rotated %v memory record(s) across %v bank(s) using provider=%v key_id=%v\n",
		r["records_rotated"], r["banks_processed"], r["provider"], r["key_id"])
	return nil
}

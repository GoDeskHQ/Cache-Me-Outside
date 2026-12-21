package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envOf(m map[string]string) Getenv { return func(k string) string { return m[k] } }

func TestDefaults(t *testing.T) {
	c, err := Load(envOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.AdminEmail != "admin@cachemeoutside.co" || c.MailFrom != "donotreply@cachemeoutside.co" {
		t.Fatalf("defaults: %+v", c)
	}
	if c.PaymentBackupGateway != "" || c.NMIEnabled() {
		t.Fatal("backup gateway must be off by default")
	}
	if c.Listen != "127.0.0.1:8080" {
		t.Fatalf("listen default %q", c.Listen)
	}
}

func TestForbiddenAdmin(t *testing.T) {
	_, err := Load(envOf(map[string]string{"CMO_ADMIN_EMAIL": " Admin@GoDesk.io "}))
	if err == nil || !strings.Contains(err.Error(), "regular user") {
		t.Fatalf("expected refusal, got %v", err)
	}
}

func TestSecretFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "k")
	if err := os.WriteFile(f, []byte("fake_secret_from_file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(envOf(map[string]string{"CMO_STRIPE_SECRET_KEY_FILE": f, "CMO_STRIPE_SECRET_KEY": "ignored"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.StripeSecretKey != "fake_secret_from_file" {
		t.Fatalf("got %q", c.StripeSecretKey)
	}
	if _, err := Load(envOf(map[string]string{"CMO_NODE_TOKEN_FILE": "/does/not/exist"})); err == nil {
		t.Fatal("missing secret file must fail")
	}
}

func TestValidation(t *testing.T) {
	for _, m := range []map[string]string{
		{"PAYMENT_BACKUP_GATEWAY": "paypal"},
		{"CMO_PRICE_CENTS_PRO": "-5"},
		{"CMO_ADMIN_EMAIL": "not-an-email"},
		{"CMO_ENCRYPTOGLYPH_URL": "http://example.com"},
	} {
		if _, err := Load(envOf(m)); err == nil {
			t.Fatalf("expected error for %v", m)
		}
	}
	c, err := Load(envOf(map[string]string{"PAYMENT_BACKUP_GATEWAY": "nmi", "CMO_NMI_SECURITY_KEY": "x", "CMO_PRICE_CENTS_PRO": "4900", "CMO_STRIPE_PRICE_PRO": "price_1"}))
	if err != nil {
		t.Fatal(err)
	}
	if !c.NMIEnabled() || c.PlanPriceCents["pro"] != 4900 || c.StripePrices["pro"] != "price_1" {
		t.Fatalf("parsed %+v", c)
	}
}

func TestSidekarConfig(t *testing.T) {
	c, err := Load(envOf(map[string]string{
		"CMO_ENCRYPTOGLYPH_URL":               "https://kms.example.com/",
		"CMO_ENCRYPTOGLYPH_KEY_ID":            "sidekar-main",
		"CMO_SNAPSHOT_WEBHOOK_SECRET":         "default-sec",
		"CMO_SNAPSHOT_WEBHOOK_SECRETS":        "gitgoat=gg-sec, deploy=dep-sec",
		"CMO_SNAPSHOT_WEBHOOK_REPLAY_SECONDS": "120",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.EncryptoglyphKeyID != "sidekar-main" || c.SnapshotWebhookSecret != "default-sec" {
		t.Fatalf("unexpected sidekar config: %+v", c)
	}
	if c.SnapshotWebhookSecrets["gitgoat"] != "gg-sec" || c.SnapshotWebhookSecrets["deploy"] != "dep-sec" {
		t.Fatalf("unexpected webhook secrets: %+v", c.SnapshotWebhookSecrets)
	}
	if c.SnapshotWebhookReplaySeconds != 120 {
		t.Fatalf("replay seconds = %d", c.SnapshotWebhookReplaySeconds)
	}
	if _, err := Load(envOf(map[string]string{"CMO_SNAPSHOT_WEBHOOK_SECRETS": "badentry"})); err == nil {
		t.Fatal("expected error for malformed webhook secrets")
	}
}

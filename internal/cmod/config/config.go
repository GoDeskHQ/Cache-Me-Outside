// Package config loads cmod settings from the environment.
//
// Every secret can be given as NAME (value) or NAME_FILE (path to a file that
// holds the value). Files are preferred: they keep secrets out of the process
// environment and out of container specs.
package config

import (
	"errors"
	"fmt"
	"net/mail"
	"os"
	"strings"
)

// ForbiddenAdminEmail is the parent company's admin mailbox. It is a regular
// user on Cache Me Outside and can never hold the admin role here.
const ForbiddenAdminEmail = "admin@godesk.io"

// Plans is the fixed plan catalog. Prices are configured per deployment.
var Plans = []string{"starter", "standard", "pro"}

type Config struct {
	Listen          string
	DatabaseURL     string
	PublicURL       string
	AdminEmail      string
	SecurityContact string
	SecureCookies   bool
	TrustProxy      bool

	MailFrom     string
	SMTPHost     string
	SMTPPort     string
	SMTPUser     string
	SMTPPassword string

	StripeSecretKey      string
	StripePublishableKey string
	StripeWebhookSecret  string
	StripePrices         map[string]string // plan -> Stripe price ID
	PlanPriceCents       map[string]int64  // plan -> price in cents (Elements and backup gateway)
	Currency             string

	PaymentBackupGateway string // "" (off) or "nmi"
	NMISecurityKey       string
	NMITokenizationKey   string

	NodeToken string

	EncryptoglyphURL   string
	EncryptoglyphToken string
	EncryptoglyphKeyID string

	SnapshotWebhookSecret        string
	SnapshotWebhookSecrets       map[string]string
	SnapshotWebhookReplaySeconds int64

	SelfUpdateEnabled bool
	ReleaseChannel    string
	ReleaseVersion    string

	WebDir string // directory with the built web app; empty disables it

	// How clients reach instances (connection strings and snippets).
	InstanceHost string // may contain {name} or {id}; default: the public URL host
	InstancePort int
	InstanceTLS  bool
	// MigrateAllowPrivate lets live migration read from loopback or private
	// sources (local testing only; production refuses them).
	MigrateAllowPrivate bool
	// HypervisorAllowPrivate lets hypervisor integrations reach loopback or
	// private addresses (a self-hosted cmod next to its Proxmox, vCenter,
	// Prism or Xen Orchestra). Off by default for hosted cmod.
	HypervisorAllowPrivate bool
	// HypervisorAllowHTTP allows plain-http integration URLs (tests and labs).
	HypervisorAllowHTTP bool

	MemoryKey string // CMO_MEMORY_KEY(_FILE): seals agent memories at rest
}

// Getenv matches os.Getenv; tests pass a map lookup instead.
type Getenv func(string) string

// FromEnv loads the configuration from the process environment.
func FromEnv() (Config, error) { return Load(os.Getenv) }

// Load builds and validates a Config.
func Load(env Getenv) (Config, error) {
	get := func(k, def string) string {
		if v := strings.TrimSpace(env(k)); v != "" {
			return v
		}
		return def
	}
	var errs []error
	secret := func(k string) string {
		if f := strings.TrimSpace(env(k + "_FILE")); f != "" {
			b, err := os.ReadFile(f)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s_FILE: %w", k, err))
				return ""
			}
			return strings.TrimSpace(string(b))
		}
		return strings.TrimSpace(env(k))
	}
	c := Config{
		Listen:                       get("CMO_LISTEN", "127.0.0.1:8080"),
		DatabaseURL:                  get("CMO_DATABASE_URL", "sqlite://data/cmod.db"),
		PublicURL:                    strings.TrimRight(get("CMO_PUBLIC_URL", ""), "/"),
		AdminEmail:                   NormalizeEmail(get("CMO_ADMIN_EMAIL", "admin@cachemeoutside.co")),
		SecurityContact:              get("CMO_SECURITY_CONTACT", "mailto:security@godesk.io"),
		SecureCookies:                get("CMO_SECURE_COOKIES", "true") != "false",
		TrustProxy:                   get("CMO_TRUST_PROXY", "false") == "true",
		MailFrom:                     get("CMO_MAIL_FROM", "donotreply@cachemeoutside.co"),
		SMTPHost:                     get("CMO_SMTP_HOST", ""),
		SMTPPort:                     get("CMO_SMTP_PORT", "587"),
		SMTPUser:                     get("CMO_SMTP_USER", ""),
		SMTPPassword:                 secret("CMO_SMTP_PASSWORD"),
		StripeSecretKey:              secret("CMO_STRIPE_SECRET_KEY"),
		StripePublishableKey:         get("CMO_STRIPE_PUBLISHABLE_KEY", ""),
		StripeWebhookSecret:          secret("CMO_STRIPE_WEBHOOK_SECRET"),
		StripePrices:                 map[string]string{},
		PlanPriceCents:               map[string]int64{},
		Currency:                     strings.ToLower(get("CMO_CURRENCY", "usd")),
		PaymentBackupGateway:         strings.ToLower(get("PAYMENT_BACKUP_GATEWAY", "")),
		NMISecurityKey:               secret("CMO_NMI_SECURITY_KEY"),
		NMITokenizationKey:           get("CMO_NMI_TOKENIZATION_KEY", ""),
		NodeToken:                    secret("CMO_NODE_TOKEN"),
		EncryptoglyphURL:             strings.TrimRight(get("CMO_ENCRYPTOGLYPH_URL", ""), "/"),
		EncryptoglyphToken:           secret("CMO_ENCRYPTOGLYPH_TOKEN"),
		EncryptoglyphKeyID:           get("CMO_ENCRYPTOGLYPH_KEY_ID", ""),
		SnapshotWebhookSecret:        secret("CMO_SNAPSHOT_WEBHOOK_SECRET"),
		SnapshotWebhookSecrets:       map[string]string{},
		SnapshotWebhookReplaySeconds: 300,
		SelfUpdateEnabled:            get("SELF_UPDATE_ENABLED", "false") == "true",
		ReleaseChannel:               get("CMO_RELEASE_CHANNEL", "stable"),
		ReleaseVersion:               get("CMO_RELEASE_VERSION", ""),
		WebDir:                       get("CMO_WEB_DIR", ""),
		InstanceHost:                 get("CMO_INSTANCE_HOST", ""),
		InstanceTLS:                  get("CMO_INSTANCE_TLS", "true") != "false",
		MemoryKey:                    secret("CMO_MEMORY_KEY"),
		MigrateAllowPrivate:          get("CMO_MIGRATE_ALLOW_PRIVATE", "false") == "true",
		HypervisorAllowPrivate:       get("CMO_HYPERVISOR_ALLOW_PRIVATE", "false") == "true",
		HypervisorAllowHTTP:          get("CMO_HYPERVISOR_ALLOW_HTTP", "false") == "true",
	}
	if _, err := fmt.Sscan(get("CMO_INSTANCE_PORT", "6379"), &c.InstancePort); err != nil || c.InstancePort < 1 || c.InstancePort > 65535 {
		errs = append(errs, fmt.Errorf("CMO_INSTANCE_PORT must be 1-65535"))
	}
	for _, p := range Plans {
		up := strings.ToUpper(p)
		if v := get("CMO_STRIPE_PRICE_"+up, ""); v != "" {
			c.StripePrices[p] = v
		}
		if v := get("CMO_PRICE_CENTS_"+up, ""); v != "" {
			var n int64
			if _, err := fmt.Sscan(v, &n); err != nil || n <= 0 {
				errs = append(errs, fmt.Errorf("CMO_PRICE_CENTS_%s must be a positive integer", up))
			} else {
				c.PlanPriceCents[p] = n
			}
		}
	}
	if _, err := mail.ParseAddress(c.AdminEmail); err != nil {
		errs = append(errs, fmt.Errorf("CMO_ADMIN_EMAIL is not a valid address"))
	}
	if c.AdminEmail == ForbiddenAdminEmail {
		errs = append(errs, fmt.Errorf("CMO_ADMIN_EMAIL cannot be %s: that mailbox is a regular user on Cache Me Outside", ForbiddenAdminEmail))
	}
	switch c.PaymentBackupGateway {
	case "", "none", "off":
		c.PaymentBackupGateway = ""
	case "nmi":
	default:
		errs = append(errs, fmt.Errorf("PAYMENT_BACKUP_GATEWAY must be empty or nmi"))
	}
	if c.EncryptoglyphURL != "" && !strings.HasPrefix(c.EncryptoglyphURL, "https://") && !strings.HasPrefix(c.EncryptoglyphURL, "http://127.0.0.1") && !strings.HasPrefix(c.EncryptoglyphURL, "http://localhost") {
		errs = append(errs, fmt.Errorf("CMO_ENCRYPTOGLYPH_URL must use https"))
	}
	if raw := secret("CMO_SNAPSHOT_WEBHOOK_SECRETS"); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			k, v, ok := strings.Cut(part, "=")
			k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
			if !ok || k == "" || v == "" {
				errs = append(errs, fmt.Errorf("CMO_SNAPSHOT_WEBHOOK_SECRETS entries must be source=secret"))
				continue
			}
			c.SnapshotWebhookSecrets[k] = v
		}
	}
	if v := get("CMO_SNAPSHOT_WEBHOOK_REPLAY_SECONDS", ""); v != "" {
		var n int64
		if _, err := fmt.Sscan(v, &n); err != nil || n < 0 || n > 86400 {
			errs = append(errs, fmt.Errorf("CMO_SNAPSHOT_WEBHOOK_REPLAY_SECONDS must be 0-86400"))
		} else {
			c.SnapshotWebhookReplaySeconds = n
		}
	}
	return c, errors.Join(errs...)
}

// NormalizeEmail lower-cases and trims an address for comparison and storage.
func NormalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// IsPlan reports whether p is in the catalog.
func IsPlan(p string) bool {
	for _, x := range Plans {
		if x == p {
			return true
		}
	}
	return false
}

// NMIEnabled reports whether the backup gateway is switched on and configured.
func (c Config) NMIEnabled() bool { return c.PaymentBackupGateway == "nmi" && c.NMISecurityKey != "" }

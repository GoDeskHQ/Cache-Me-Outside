// Package creds stores the CLI's server URL and API token in
// ~/.config/cmo/credentials.json (directory 0700, file 0600). Tokens are never
// printed; String() redacts them.
package creds

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type Credentials struct {
	Server string `json:"server"`
	Email  string `json:"email"`
	Token  string `json:"token"`
	// TokenID lets logout revoke the token server-side.
	TokenID string `json:"token_id,omitempty"`
}

func (c Credentials) String() string {
	return fmt.Sprintf("{server:%s email:%s token:%s}", c.Server, c.Email, Redact(c.Token))
}

// Redact keeps only the token prefix.
func Redact(tok string) string {
	if len(tok) <= 8 {
		return "***"
	}
	return tok[:8] + "***"
}

var ErrNotLoggedIn = errors.New("not logged in: run 'cmo login'")

// Path honours CMO_CONFIG_DIR, then XDG_CONFIG_HOME, then ~/.config.
func Path() (string, error) {
	if d := os.Getenv("CMO_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "credentials.json"), nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "cmo", "credentials.json"), nil
}

func Load() (*Credentials, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotLoggedIn
	} else if err != nil {
		return nil, err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s is readable by other users (mode %o); run: chmod 600 %s", p, st.Mode().Perm(), p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var c Credentials
	if err := json.Unmarshal(b, &c); err != nil || c.Token == "" {
		return nil, ErrNotLoggedIn
	}
	return &c, nil
}

func Save(c Credentials) error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	_ = os.Chmod(filepath.Dir(p), 0o700)
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func Remove() error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

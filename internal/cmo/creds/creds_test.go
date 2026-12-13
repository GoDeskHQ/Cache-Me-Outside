package creds

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestSaveLoadPermissions(t *testing.T) {
	t.Setenv("CMO_CONFIG_DIR", t.TempDir())
	if _, err := Load(); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatal(err)
	}
	c := Credentials{Server: "https://cmo.example", Email: "a@example.com", Token: "cmo_tok_fake_0123456789"}
	if err := Save(c); err != nil {
		t.Fatal(err)
	}
	p, _ := Path()
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	got, err := Load()
	if err != nil || got.Token != c.Token {
		t.Fatal(err)
	}
	if s := fmt.Sprint(*got); strings.Contains(s, "0123456789") {
		t.Fatal("String leaks the token")
	}
	os.Chmod(p, 0o644)
	if _, err := Load(); err == nil {
		t.Fatal("loaded a world-readable credentials file")
	}
	os.Chmod(p, 0o600)
	if err := Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatal(err)
	}
}

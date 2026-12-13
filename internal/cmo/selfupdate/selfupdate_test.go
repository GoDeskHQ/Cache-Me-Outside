package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func server(t *testing.T, bin []byte, sum string) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := assetName("cmo", goos(), goarch())
		switch {
		case r.URL.Path == "/api/v1/repos/acme/cmo/releases":
			fmt.Fprintf(w, `[{"tag_name":"v1.3.0","prerelease":true,"assets":[]},{"tag_name":"v1.2.0","assets":[{"name":"%s","browser_download_url":"%s/dl/bin"},{"name":"SHA256SUMS","browser_download_url":"%s/dl/sums"}]},{"tag_name":"v1.1.0","assets":[]},{"tag_name":"other-v9.0.0","assets":[]}]`, name, srv.URL, srv.URL)
		case r.URL.Path == "/dl/bin":
			w.Write(bin)
		case r.URL.Path == "/dl/sums":
			fmt.Fprintf(w, "%s  %s\n", sum, name)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func newU(t *testing.T, base string, verify func(context.Context, string, string) error) (*Updater, string) {
	exe := filepath.Join(t.TempDir(), "cmo")
	os.WriteFile(exe, []byte("old"), 0o755)
	return &Updater{BaseURL: base, Repo: "acme/cmo", Prefix: "v", Binary: "cmo", Current: "1.1.0", Exe: exe, Verify: verify}, exe
}

func TestCheckPicksNewestStable(t *testing.T) {
	srv := server(t, []byte("new"), sha([]byte("new")))
	u, _ := newU(t, srv.URL, nil)
	v, newer, err := u.Check(context.Background())
	if err != nil || v != "1.2.0" || !newer {
		t.Fatal(v, newer, err)
	}
}

func TestApplyVerifiesDigestAndSwaps(t *testing.T) {
	srv := server(t, []byte("new"), sha([]byte("new")))
	u, exe := newU(t, srv.URL, func(context.Context, string, string) error { return nil })
	v, err := u.Apply(context.Background())
	if err != nil || v != "1.2.0" {
		t.Fatal(v, err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Fatal("binary not replaced")
	}
	if b, _ := os.ReadFile(exe + ".previous"); string(b) != "old" {
		t.Fatal("previous binary not kept")
	}
}

func TestDigestMismatchChangesNothing(t *testing.T) {
	srv := server(t, []byte("tampered"), sha([]byte("new")))
	u, exe := newU(t, srv.URL, nil)
	if _, err := u.Apply(context.Background()); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatal("binary changed after a bad digest")
	}
}

func TestFailedVerificationRollsBack(t *testing.T) {
	srv := server(t, []byte("new"), sha([]byte("new")))
	u, exe := newU(t, srv.URL, func(context.Context, string, string) error { return errors.New("health check failed") })
	if _, err := u.Apply(context.Background()); err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatal("not rolled back")
	}
}

func TestRefusesOtherHostsAndPlainHTTP(t *testing.T) {
	u := &Updater{BaseURL: "http://releases.example"}
	if _, _, err := u.Latest(context.Background()); err == nil {
		t.Fatal("plain http accepted")
	}
	u = &Updater{BaseURL: "https://gitgoat.io"}
	if u.allowed("https://evil.example/x") || !u.allowed("https://gitgoat.io/x") {
		t.Fatal("host allowlist")
	}
}

func TestAssetNames(t *testing.T) {
	if assetName("cmo", "windows", "amd64") != "cmo_windows_amd64.exe" || assetName("cmo-agent", "linux", "arm64") != "cmo-agent_linux_arm64" {
		t.Fatal("asset names drifted from the release workflow")
	}
}

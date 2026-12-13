// Package selfupdate replaces the running binary with the newest GitGoat
// release: it downloads the platform asset and SHA256SUMS, verifies the
// digest before touching anything, swaps the binary atomically, verifies the
// new binary, and rolls back to the previous one if verification fails.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultBaseURL = "https://gitgoat.io"
	DefaultRepo    = "Godeskadmin/Cache-Me-Outside"
)

type Release struct {
	Tag    string  `json:"tag_name"`
	Draft  bool    `json:"draft"`
	Pre    bool    `json:"prerelease"`
	Assets []Asset `json:"assets"`
}

type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

type Updater struct {
	BaseURL string // CMO_RELEASE_BASE_URL, default https://gitgoat.io
	Repo    string // owner/name
	Prefix  string // tag prefix, e.g. "cmo-v"
	Binary  string // asset base name, e.g. "cmo"
	Current string // running version
	Exe     string // path of the binary to replace
	HTTP    *http.Client
	// Verify checks the new binary after the swap; nil runs "<exe> version"
	// and expects the release version in its output.
	Verify func(ctx context.Context, exe, version string) error
}

func (u *Updater) base() (*url.URL, error) {
	b := u.BaseURL
	if b == "" {
		b = DefaultBaseURL
	}
	p, err := url.Parse(strings.TrimRight(b, "/"))
	if err != nil {
		return nil, err
	}
	local := p.Hostname() == "127.0.0.1" || p.Hostname() == "localhost"
	if p.Scheme != "https" && !(p.Scheme == "http" && local) {
		return nil, errors.New("release base URL must use https")
	}
	return p, nil
}

// allowed keeps downloads on the release host.
func (u *Updater) allowed(raw string) bool {
	b, err := u.base()
	if err != nil {
		return false
	}
	p, err := url.Parse(raw)
	return err == nil && p.Scheme == b.Scheme && p.Host == b.Host
}

func (u *Updater) get(ctx context.Context, raw string, limit int64) ([]byte, error) {
	if !u.allowed(raw) {
		return nil, fmt.Errorf("refusing download from outside the release host: %s", raw)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	c := u.HTTP
	if c == nil {
		c = &http.Client{Timeout: 2 * time.Minute}
	}
	c2 := *c
	c2.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
		if !u.allowed(r.URL.String()) {
			return errors.New("redirect off the release host refused")
		}
		return nil
	}
	resp, err := c2.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GET %s: HTTP %d", raw, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("download too large")
	}
	return b, nil
}

func Semver(s string) ([3]int, error) {
	var v [3]int
	parts := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if len(parts) != 3 {
		return v, fmt.Errorf("bad version %q", s)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, fmt.Errorf("bad version %q", s)
		}
		v[i] = n
	}
	return v, nil
}

func less(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// Latest returns the newest non-draft, non-prerelease release with the prefix.
func (u *Updater) Latest(ctx context.Context) (*Release, string, error) {
	b, err := u.base()
	if err != nil {
		return nil, "", err
	}
	repo := u.Repo
	if repo == "" {
		repo = DefaultRepo
	}
	body, err := u.get(ctx, b.String()+"/api/v1/repos/"+repo+"/releases?limit=50", 4<<20)
	if err != nil {
		return nil, "", err
	}
	var rels []Release
	if err := json.Unmarshal(body, &rels); err != nil {
		return nil, "", err
	}
	var best *Release
	var bestV [3]int
	bestS := ""
	for i := range rels {
		r := &rels[i]
		if r.Draft || r.Pre || !strings.HasPrefix(r.Tag, u.Prefix) {
			continue
		}
		v, err := Semver(strings.TrimPrefix(r.Tag, u.Prefix))
		if err != nil {
			continue
		}
		if best == nil || less(bestV, v) {
			best, bestV, bestS = r, v, strings.TrimPrefix(r.Tag, u.Prefix)
		}
	}
	if best == nil {
		return nil, "", errors.New("no release found")
	}
	return best, bestS, nil
}

// AssetName is e.g. cmo_linux_amd64 (cmo_windows_amd64.exe on Windows); it
// matches the names the release workflow publishes.
func (u *Updater) AssetName() string {
	return assetName(u.Binary, runtime.GOOS, runtime.GOARCH)
}

func assetName(bin, goos, goarch string) string {
	n := fmt.Sprintf("%s_%s_%s", bin, goos, goarch)
	if goos == "windows" {
		n += ".exe"
	}
	return n
}

// Check reports the newest version and whether it is newer than Current.
func (u *Updater) Check(ctx context.Context) (string, bool, error) {
	_, v, err := u.Latest(ctx)
	if err != nil {
		return "", false, err
	}
	cur, err := Semver(u.Current)
	if err != nil { // dev builds always see an update
		return v, true, nil
	}
	nv, _ := Semver(v)
	return v, less(cur, nv), nil
}

func sumFor(sums, name string) (string, error) {
	for _, l := range strings.Split(sums, "\n") {
		f := strings.Fields(l)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS has no entry for %s", name)
}

// Apply downloads, verifies the SHA-256 digest, swaps the binary, verifies the
// new binary, and rolls back if that fails. It returns the installed version.
func (u *Updater) Apply(ctx context.Context) (string, error) {
	rel, v, err := u.Latest(ctx)
	if err != nil {
		return "", err
	}
	assets := map[string]string{}
	for _, a := range rel.Assets {
		assets[a.Name] = a.URL
	}
	name := u.AssetName()
	if assets[name] == "" || assets["SHA256SUMS"] == "" {
		return "", fmt.Errorf("release %s has no %s or SHA256SUMS", rel.Tag, name)
	}
	sums, err := u.get(ctx, assets["SHA256SUMS"], 1<<20)
	if err != nil {
		return "", err
	}
	want, err := sumFor(string(sums), name)
	if err != nil {
		return "", err
	}
	bin, err := u.get(ctx, assets[name], 512<<20)
	if err != nil {
		return "", err
	}
	got := sha256.Sum256(bin)
	if hex.EncodeToString(got[:]) != want {
		return "", errors.New("SHA-256 digest mismatch; nothing was changed")
	}
	exe := u.Exe
	if exe == "" {
		if exe, err = os.Executable(); err != nil {
			return "", err
		}
	}
	exe, _ = filepath.EvalSymlinks(exe)
	st, err := os.Stat(exe)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".cmo-update-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return "", err
	}
	tmp.Close()
	if err := os.Chmod(tmp.Name(), st.Mode().Perm()|0o100); err != nil {
		return "", err
	}
	backup := exe + ".previous"
	if err := os.Rename(exe, backup); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), exe); err != nil {
		_ = os.Rename(backup, exe)
		return "", err
	}
	verify := u.Verify
	if verify == nil {
		verify = VersionVerify
	}
	if err := verify(ctx, exe, v); err != nil {
		if rerr := os.Rename(backup, exe); rerr != nil {
			return "", fmt.Errorf("verification failed (%v) and rollback failed: %v", err, rerr)
		}
		return "", fmt.Errorf("new version %s failed verification (%v); rolled back", v, err)
	}
	return v, nil
}

// VersionVerify runs "<exe> version" and expects the version in the output.
func VersionVerify(ctx context.Context, exe, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "version").CombinedOutput()
	if err != nil {
		return err
	}
	if !strings.Contains(string(out), version) {
		return fmt.Errorf("reports %q, want %s", strings.TrimSpace(string(out)), version)
	}
	return nil
}

// Enabled reads SELF_UPDATE_ENABLED.
func Enabled() bool {
	v := strings.ToLower(os.Getenv("SELF_UPDATE_ENABLED"))
	return v == "1" || v == "true" || v == "yes"
}

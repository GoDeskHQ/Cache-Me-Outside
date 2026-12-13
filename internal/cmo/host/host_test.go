package host

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckSubnet(t *testing.T) {
	for _, ok := range []string{"10.242.64.0/24", "10.99.0.0/16"} {
		if _, err := CheckSubnet(ok, DefaultReserved); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"192.168.1.0/24", "172.20.0.0/16", "10.0.0.0/7", "10.1.2.3/24", "fd00::/64", "nonsense", "10.1.0.0/30"} {
		if _, err := CheckSubnet(bad, DefaultReserved); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if _, err := CheckSubnet("10.242.64.0/24", "10.242.0.0/16"); err == nil {
		t.Error("custom reserved range ignored")
	}
}

func TestComposeHardening(t *testing.T) {
	out, err := Compose(Options{Dir: t.TempDir(), WithAgent: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"read_only: true", "no-new-privileges:true", "cap_drop: [ALL]", "127.0.0.1:", "healthcheck", "/usr/local/bin/cmod", "STRIPE_SECRET_KEY_FILE", "/run/secrets/", "${CMO_SUBNET:-10.242.64.0/24}", "cmo-agent", "cmo-agent\", \"healthcheck"} {
		if !strings.Contains(out, want) {
			t.Errorf("compose missing %q", want)
		}
	}
	if strings.Contains(out, "192.168") {
		t.Error("compose mentions a reserved range")
	}
	if _, err := Compose(Options{Dir: t.TempDir(), Subnet: "192.168.5.0/24"}); err == nil {
		t.Error("reserved subnet accepted")
	}
}

func TestUnit(t *testing.T) {
	u, err := Unit(Options{Dir: "/opt/cmo"})
	if err != nil || !strings.Contains(u, "docker compose") || !strings.Contains(u, "/opt/cmo") {
		t.Fatal(u, err)
	}
}

func TestInitPermissionsAndNoOverwrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cmo")
	if _, err := Init(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, "secrets"))
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("secrets dir: %v", err)
	}
	tok := filepath.Join(dir, "secrets", "node_token")
	st, err = os.Stat(tok)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("node_token: %v", err)
	}
	before, _ := os.ReadFile(tok)
	if _, err := Init(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(tok)
	if string(before) != string(after) || len(before) < 32 {
		t.Fatal("init overwrote or produced a weak secret")
	}
}

type fake struct {
	calls []string
	fail  func(argv []string) error
}

func (f *fake) run(_ context.Context, _ string, argv ...string) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(argv, " "))
	if f.fail != nil {
		if err := f.fail(argv); err != nil {
			return []byte("boom"), err
		}
	}
	return nil, nil
}

func initHost(t *testing.T) (Host, *fake) {
	dir := filepath.Join(t.TempDir(), "cmo")
	if _, err := Init(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	f := &fake{}
	return Host{Dir: dir, Run: f.run}, f
}

func TestBackupRestoreExcludesSecrets(t *testing.T) {
	h, f := initHost(t)
	os.WriteFile(filepath.Join(h.Dir, "data", "cmod.db"), []byte("v1"), 0o600)
	arc, err := h.Backup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(f.calls, ";"), "stop cmod") {
		t.Fatal("cmod not stopped for the backup")
	}
	st, _ := os.Stat(arc)
	if st.Mode().Perm() != 0o600 {
		t.Fatal("backup readable by others")
	}
	fh, _ := os.Open(arc)
	gz, _ := gzip.NewReader(fh)
	tr := tar.NewReader(gz)
	n := 0
	for {
		hd, err := tr.Next()
		if err != nil {
			break
		}
		n++
		if strings.Contains(hd.Name, "secrets") || strings.Contains(hd.Name, ".env") {
			t.Fatalf("backup contains %s", hd.Name)
		}
	}
	fh.Close()
	if n == 0 {
		t.Fatal("empty backup")
	}
	os.WriteFile(filepath.Join(h.Dir, "data", "cmod.db"), []byte("v2"), 0o600)
	if err := h.Restore(context.Background(), arc); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(h.Dir, "data", "cmod.db")); string(b) != "v1" {
		t.Fatalf("restore gave %q", b)
	}
}

func TestUpgradeRollsBack(t *testing.T) {
	h, f := initHost(t)
	if _, err := h.SetEnv("CMO_IMAGE", "registry.example/cmod:1.0.0"); err != nil {
		t.Fatal(err)
	}
	f.fail = func(argv []string) error {
		if strings.Contains(strings.Join(argv, " "), "pull") {
			return errors.New("pull failed")
		}
		return nil
	}
	err := h.Upgrade(context.Background(), "registry.example/cmod:2.0.0")
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatal(err)
	}
	env, _ := os.ReadFile(filepath.Join(h.Dir, ".env"))
	if !strings.Contains(string(env), "CMO_IMAGE=registry.example/cmod:1.0.0") {
		t.Fatalf("image not restored: %s", env)
	}
	if err := h.Upgrade(context.Background(), "bad image"); err == nil {
		t.Fatal("bad image accepted")
	}
}

func TestNotInitialised(t *testing.T) {
	f := &fake{}
	if _, err := (Host{Dir: t.TempDir(), Run: f.run}).Up(context.Background()); err == nil {
		t.Fatal("up without init")
	}
}

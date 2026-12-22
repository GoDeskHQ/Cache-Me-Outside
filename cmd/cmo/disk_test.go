package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIDiskPrune(t *testing.T) {
	dir := t.TempDir()
	keep := filepath.Join(dir, "dump.rdb")
	tmp1 := filepath.Join(dir, "temp-12345.rdb")
	tmp2 := filepath.Join(dir, "temp-rewriteaof-bg-99.aof")
	part := filepath.Join(dir, "cmo-node-20261221T000000Z.rdb.partial")
	for _, p := range []string{keep, tmp1, tmp2, part} {
		if err := os.WriteFile(p, []byte("payload"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Dry-run lists files without deleting.
	var out, errb bytes.Buffer
	code := run([]string{"disk", "prune", "--dir", dir, "--dry-run", "--json"}, env{in: strings.NewReader(""), out: &out, err: &errb, getenv: func(string) string { return "" }})
	if code != 0 {
		t.Fatalf("dry-run exit %d: %s", code, errb.String())
	}
	var dry map[string]any
	if err := json.Unmarshal(out.Bytes(), &dry); err != nil || dry["pruned_files"].(float64) != 3 {
		t.Fatalf("unexpected dry-run output: %s", out.String())
	}
	if _, err := os.Stat(tmp1); err != nil {
		t.Fatal("dry-run deleted file")
	}

	// Real prune deletes only stale temp/partial files, preserving dump.rdb.
	out.Reset()
	code = run([]string{"persistence", "prune", "--dir", dir}, env{in: strings.NewReader(""), out: &out, err: &errb, getenv: func(string) string { return "" }})
	if code != 0 {
		t.Fatalf("prune exit %d: %s", code, errb.String())
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("dump.rdb was deleted")
	}
	for _, p := range []string{tmp1, tmp2, part} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be pruned", p)
		}
	}
}

func TestCLIDiskAndSnapshotHelp(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"disk", "--help"}, "usage: cmo disk status|config|prune"},
		{[]string{"disk", "-h"}, "usage: cmo disk status|config|prune"},
		{[]string{"disk", "help"}, "usage: cmo disk status|config|prune"},
		{[]string{"snapshot", "--help"}, "usage: cmo snapshot get PROJECT"},
		{[]string{"snapshot", "-h"}, "usage: cmo snapshot get PROJECT"},
		{[]string{"snapshot", "help"}, "usage: cmo snapshot get PROJECT"},
	}
	for _, tc := range cases {
		var out, errb bytes.Buffer
		code := run(tc.args, env{in: strings.NewReader(""), out: &out, err: &errb, getenv: func(string) string { return "" }})
		if code != 0 {
			t.Fatalf("%v exited %d: %s", tc.args, code, errb.String())
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Fatalf("%v output %q missing %q", tc.args, out.String(), tc.want)
		}
	}
}

package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHealthMarker(t *testing.T) {
	dir := t.TempDir()
	if Healthy(dir, time.Minute) == nil {
		t.Fatal("healthy before any reconcile")
	}
	if err := markHealthy(dir); err != nil {
		t.Fatal(err)
	}
	if err := Healthy(dir, time.Minute); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(dir, healthFile), old, old)
	if Healthy(dir, time.Minute) == nil {
		t.Fatal("stale marker accepted")
	}
}

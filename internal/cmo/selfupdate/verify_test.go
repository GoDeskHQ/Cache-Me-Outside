package selfupdate

import (
	"context"
	"strings"
	"testing"
)

func TestVerifiedRelease(t *testing.T) {
	bin := []byte("release-binary")
	srv := server(t, bin, sha(bin))
	u, _ := newU(t, srv.URL, nil)
	v, err := u.VerifiedRelease(context.Background(), u.AssetName())
	if err != nil || v != "1.2.0" {
		t.Fatalf("verified release: %q %v", v, err)
	}
	if _, err := u.VerifiedRelease(context.Background(), "missing-asset"); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("missing asset accepted: %v", err)
	}
	bad := server(t, bin, strings.Repeat("0", 64))
	u2, _ := newU(t, bad.URL, nil)
	if _, err := u2.VerifiedRelease(context.Background(), u2.AssetName()); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("digest mismatch accepted: %v", err)
	}
}

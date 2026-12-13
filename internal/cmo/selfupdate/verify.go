package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// VerifiedRelease finds the newest stable release and proves it is complete
// and intact before anything is deployed: the named asset and SHA256SUMS must
// both be present and the asset's SHA-256 must match its SHA256SUMS entry.
// It returns the release version (without the tag prefix).
func (u *Updater) VerifiedRelease(ctx context.Context, asset string) (string, error) {
	rel, v, err := u.Latest(ctx)
	if err != nil {
		return "", err
	}
	urls := map[string]string{}
	for _, a := range rel.Assets {
		urls[a.Name] = a.URL
	}
	if urls[asset] == "" || urls["SHA256SUMS"] == "" {
		return "", fmt.Errorf("release %s has no %s or SHA256SUMS; refusing to deploy", rel.Tag, asset)
	}
	sums, err := u.get(ctx, urls["SHA256SUMS"], 1<<20)
	if err != nil {
		return "", err
	}
	want, err := sumFor(string(sums), asset)
	if err != nil {
		return "", err
	}
	blob, err := u.get(ctx, urls[asset], 512<<20)
	if err != nil {
		return "", err
	}
	got := sha256.Sum256(blob)
	if hex.EncodeToString(got[:]) != want {
		return "", fmt.Errorf("release %s: %s does not match SHA256SUMS; refusing to deploy", rel.Tag, asset)
	}
	return v, nil
}

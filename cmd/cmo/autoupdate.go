package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmo/host"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmo/selfupdate"
)

// hostAutoUpdate deploys the newest verified GitGoat release on this host:
// the release must carry SHA256SUMS and a matching cmod binary, the new image
// must pass the compose health check and /api/health, or the previous image
// is put back. It only changes anything when SELF_UPDATE_ENABLED=true.
func hostAutoUpdate(ctx context.Context, h host.Host, checkOnly bool, port, attempts int, e env) error {
	cur := h.Env("CMO_IMAGE")
	if cur == "" {
		return errors.New("CMO_IMAGE is not set in the host .env; run 'cmo host init' first")
	}
	u := &selfupdate.Updater{BaseURL: firstNonEmpty(e.getenv("CMO_RELEASE_BASE_URL"), selfupdate.DefaultBaseURL), Repo: firstNonEmpty(e.getenv("CMO_RELEASE_REPO"), selfupdate.DefaultRepo), Prefix: "v", Binary: "cmod", Current: strings.TrimPrefix(firstNonEmpty(host.TagOf(cur), "0.0.0"), "v")}
	v, err := u.VerifiedRelease(ctx, "cmod_linux_"+runtime.GOARCH)
	if err != nil {
		return err
	}
	if strings.TrimPrefix(host.TagOf(cur), "v") == v {
		fmt.Fprintf(e.out, "cmod %s is current\n", v)
		return nil
	}
	next, err := host.ImageTag(cur, v)
	if err != nil {
		return err
	}
	if checkOnly {
		fmt.Fprintf(e.out, "verified release %s; would deploy %s\n", v, next)
		return nil
	}
	enabled := strings.ToLower(firstNonEmpty(e.getenv("SELF_UPDATE_ENABLED"), h.Env("SELF_UPDATE_ENABLED")))
	if enabled != "true" && enabled != "1" {
		return fmt.Errorf("verified release %s is available, but SELF_UPDATE_ENABLED is not true", v)
	}
	if h.Health == nil {
		h.Health = host.HTTPHealth(host.HealthURL(port), attempts, 2*time.Second)
	}
	if err := h.Upgrade(ctx, next); err != nil {
		return err
	}
	fmt.Fprintf(e.out, "deployed %s and verified health\n", next)
	return nil
}

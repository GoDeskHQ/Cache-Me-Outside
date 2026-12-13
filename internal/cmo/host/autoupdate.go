package host

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Env reads one KEY from the host .env ("" when missing).
func (h Host) Env(key string) string {
	b, err := os.ReadFile(filepath.Join(h.Dir, ".env"))
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && k == key {
			return v
		}
	}
	return ""
}

// ImageTag swaps the tag of an image reference (registry ports are kept).
func ImageTag(image, version string) (string, error) {
	if image == "" || version == "" || strings.ContainsAny(version, " :/@") {
		return "", errors.New("invalid image or version")
	}
	if i := strings.Index(image, "@"); i >= 0 {
		image = image[:i]
	}
	slash := strings.LastIndex(image, "/")
	if c := strings.LastIndex(image, ":"); c > slash {
		image = image[:c]
	}
	return image + ":" + version, nil
}

// TagOf returns the tag of an image reference, or "".
func TagOf(image string) string {
	slash := strings.LastIndex(image, "/")
	if c := strings.LastIndex(image, ":"); c > slash {
		return image[c+1:]
	}
	return ""
}

// HTTPHealth polls url until it answers 200 or attempts run out.
func HTTPHealth(url string, attempts int, wait time.Duration) func(context.Context) error {
	return func(ctx context.Context) error {
		cl := &http.Client{Timeout: 5 * time.Second}
		var last error
		for i := 0; i < attempts; i++ {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			resp, err := cl.Do(req)
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return nil
				}
				err = fmt.Errorf("health returned %d", resp.StatusCode)
			}
			last = err
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		return fmt.Errorf("not healthy after %d attempts: %v", attempts, last)
	}
}

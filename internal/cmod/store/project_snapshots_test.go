package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestProjectSnapshotsLifecycle(t *testing.T) {
	db := open(t)
	ctx := context.Background()
	now := time.Unix(1700000000, 0)
	db.Now = func() time.Time { return now }

	u1 := &User{Email: "snap1@example.com", PasswordHash: "hash1", Role: "user"}
	if err := db.CreateUser(ctx, u1); err != nil {
		t.Fatalf("create user 1: %v", err)
	}
	u2 := &User{Email: "snap2@example.com", PasswordHash: "hash2", Role: "user"}
	if err := db.CreateUser(ctx, u2); err != nil {
		t.Fatalf("create user 2: %v", err)
	}

	put, err := db.PutProjectSnapshot(ctx, u1.ID, ProjectSnapshot{
		Project:         "cache-me-outside",
		OpenPRs:         2,
		LastGreenCommit: "15c4a8a91",
		LiveVersion:     "v0.1.0-rc.7",
		Health:          "healthy",
		Metadata:        json.RawMessage(`{"ci":"green"}`),
		TTLSeconds:      60,
	})
	if err != nil {
		t.Fatalf("put snapshot: %v", err)
	}
	if put.Stale || put.FreshnessAgeSeconds != 0 || put.ExpiresAt != now.Unix()+60 {
		t.Fatalf("unexpected put result: %+v", put)
	}

	now = now.Add(25 * time.Second)
	got, err := db.GetProjectSnapshot(ctx, u1.ID, "cache-me-outside")
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	if got.Stale || got.FreshnessAgeSeconds != 25 || got.OpenPRs != 2 {
		t.Fatalf("unexpected get at +25s: %+v", got)
	}

	if _, err := db.GetProjectSnapshot(ctx, u2.ID, "cache-me-outside"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for u2, got %v", err)
	}

	now = now.Add(40 * time.Second)
	got, err = db.GetProjectSnapshot(ctx, u1.ID, "cache-me-outside")
	if err != nil {
		t.Fatalf("get stale snapshot: %v", err)
	}
	if !got.Stale || got.FreshnessAgeSeconds != 65 {
		t.Fatalf("expected stale at +65s, got %+v", got)
	}

	_, err = db.PutProjectSnapshot(ctx, u1.ID, ProjectSnapshot{
		Project:         "cache-me-outside",
		OpenPRs:         1,
		LastGreenCommit: "abcdef123",
		LiveVersion:     "v0.1.0-rc.8",
		Health:          "healthy",
		TTLSeconds:      300,
	})
	if err != nil {
		t.Fatalf("re-put: %v", err)
	}
	_, err = db.PutProjectSnapshot(ctx, u2.ID, ProjectSnapshot{
		Project:    "cache-me-outside",
		Health:     "healthy",
		TTLSeconds: 300,
	})
	if err != nil {
		t.Fatalf("u2 put: %v", err)
	}

	total, stale, err := db.CountProjectSnapshots(ctx)
	if err != nil || total != 2 || stale != 0 {
		t.Fatalf("counts before invalidation: total=%d stale=%d err=%v", total, stale, err)
	}

	n, err := db.InvalidateProjectSnapshotsByProject(ctx, "cache-me-outside")
	if err != nil || n != 2 {
		t.Fatalf("invalidate by project: n=%d err=%v", n, err)
	}
	total, stale, err = db.CountProjectSnapshots(ctx)
	if err != nil || total != 2 || stale != 2 {
		t.Fatalf("counts after invalidation: total=%d stale=%d err=%v", total, stale, err)
	}

	if err := db.DeleteProjectSnapshot(ctx, u1.ID, "cache-me-outside"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := db.GetProjectSnapshot(ctx, u1.ID, "cache-me-outside"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

func open(t *testing.T) *DB {
	t.Helper()
	d, err := Open("sqlite://" + t.TempDir() + "/s.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := d.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestMigrateIdempotentAndSeed(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	applied, err := d.Migrate(ctx)
	if err != nil || len(applied) != 0 {
		t.Fatalf("second migrate applied %v (%v)", applied, err)
	}
	if v, _ := d.SchemaVersion(ctx); v != 11 {
		t.Fatalf("schema %d", v)
	}
	c, err := d.Coupon(ctx, "GODMODE")
	if err != nil || c.PercentOff != 100 || c.MaxUses == nil || *c.MaxUses != 10 || !c.Builtin {
		t.Fatalf("seed %+v %v", c, err)
	}
	if !errors.Is(d.DeleteCoupon(ctx, "GodMode"), ErrBuiltin) {
		t.Fatal("builtin delete")
	}
}

// Concurrent redemptions never exceed max_uses.
func TestCouponRedeemAtomic(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	users := make([]*User, 25)
	for i := range users {
		users[i] = &User{Email: fmt.Sprintf("a%d@cache.example", i), PasswordHash: "x", Role: "user"}
		if err := d.CreateUser(ctx, users[i]); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 25; i++ {
		wg.Add(1)
		u := users[i]
		go func() {
			defer wg.Done()
			s := &Subscription{UserID: u.ID, Plan: "pro", Status: "active", Gateway: "coupon", CouponCode: "GodMode", PercentOff: 100}
			if d.CreateSubscription(ctx, s) == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	c, _ := d.Coupon(ctx, "GodMode")
	if ok != 10 || c.Uses != 10 {
		t.Fatalf("redeemed %d, uses %d", ok, c.Uses)
	}
	// The same user cannot activate the same plan twice.
	again := &Subscription{UserID: users[0].ID, Plan: "starter", Status: "active", Gateway: "coupon"}
	if err := d.CreateSubscription(ctx, again); err != nil {
		t.Fatal(err)
	}
	dup := &Subscription{UserID: users[0].ID, Plan: "starter", Status: "active", Gateway: "coupon"}
	if err := d.CreateSubscription(ctx, dup); !errors.Is(err, ErrPlanActive) {
		t.Fatalf("duplicate active plan: %v", err)
	}
}

func TestInstancesAndLeads(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	u := &User{Email: "b@cache.example", PasswordHash: "x", Role: "user"}
	_ = d.CreateUser(ctx, u)
	i := &Instance{UserID: u.ID, Name: "c1", Status: "running", MemoryMB: 64, EvictionPolicy: "allkeys-lru", ConfigJSON: "{}", EncryptionProvider: "none"}
	if err := d.CreateInstance(ctx, i); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Instance(ctx, "someone-else", i.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("instance not scoped")
	}
	l := &Lead{Name: "n", Email: "e@example.com", Message: "m"}
	_ = d.CreateLead(ctx, l)
	if d.SoftDeleteLead(ctx, l.ID) != nil || !errors.Is(d.SoftDeleteLead(ctx, l.ID), ErrNotFound) || d.RestoreLead(ctx, l.ID) != nil {
		t.Fatal("soft delete / restore")
	}
}

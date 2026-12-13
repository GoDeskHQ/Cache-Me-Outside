package store

import (
	"context"
	"database/sql"
	"errors"
)

type Coupon struct {
	Code       string `json:"code"`
	PercentOff int    `json:"percent_off"`
	Enabled    bool   `json:"enabled"`
	MaxUses    *int64 `json:"max_uses"`
	Uses       int64  `json:"uses"`
	Builtin    bool   `json:"builtin"`
	CreatedAt  int64  `json:"created_at"`
	UpdatedAt  int64  `json:"updated_at"`
}

const couponCols = "code, percent_off, enabled, max_uses, uses, builtin, created_at, updated_at"

func scanCoupon(s interface{ Scan(...any) error }) (*Coupon, error) {
	var c Coupon
	var en, bi int
	var mu sql.NullInt64
	if err := s.Scan(&c.Code, &c.PercentOff, &en, &mu, &c.Uses, &bi, &c.CreatedAt, &c.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	c.Enabled, c.Builtin, c.MaxUses = en == 1, bi == 1, nullInt(mu)
	return &c, nil
}

// Usable reports whether the coupon can be redeemed now.
func (c *Coupon) Usable() bool {
	return c.Enabled && (c.MaxUses == nil || c.Uses < *c.MaxUses)
}

func (d *DB) Coupon(ctx context.Context, code string) (*Coupon, error) {
	return scanCoupon(d.row(ctx, "SELECT "+couponCols+" FROM coupons WHERE code_key = ?", lowerKey(code)))
}

func (d *DB) ListCoupons(ctx context.Context) ([]Coupon, error) {
	rows, err := d.query(ctx, "SELECT "+couponCols+" FROM coupons ORDER BY created_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Coupon{}
	for rows.Next() {
		c, err := scanCoupon(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (d *DB) CreateCoupon(ctx context.Context, c *Coupon) error {
	c.CreatedAt, c.UpdatedAt = d.unix(), d.unix()
	_, err := d.exec(ctx, "INSERT INTO coupons (code_key, code, percent_off, enabled, max_uses, uses, builtin, created_at, updated_at) VALUES (?,?,?,?,?,0,0,?,?)",
		lowerKey(c.Code), c.Code, c.PercentOff, b2i(c.Enabled), c.MaxUses, c.CreatedAt, c.UpdatedAt)
	if isUnique(err) {
		return ErrConflict
	}
	return err
}

func (d *DB) UpdateCoupon(ctx context.Context, c *Coupon) error {
	r, err := d.exec(ctx, "UPDATE coupons SET percent_off = ?, enabled = ?, max_uses = ?, updated_at = ? WHERE code_key = ?",
		c.PercentOff, b2i(c.Enabled), c.MaxUses, d.unix(), lowerKey(c.Code))
	return affected(r, err)
}

var ErrBuiltin = errors.New("built-in coupons can be disabled but not deleted")

func (d *DB) DeleteCoupon(ctx context.Context, code string) error {
	c, err := d.Coupon(ctx, code)
	if err != nil {
		return err
	}
	if c.Builtin {
		return ErrBuiltin
	}
	r, err := d.exec(ctx, "DELETE FROM coupons WHERE code_key = ?", lowerKey(code))
	return affected(r, err)
}

var ErrCouponExhausted = errors.New("coupon is disabled or used up")

// ErrPlanActive: the user already has an active subscription to this plan.
var ErrPlanActive = errors.New("plan already active")

// HasActivePlan reports whether the user already has this plan active.
func (d *DB) HasActivePlan(ctx context.Context, userID, plan string) (bool, error) {
	var n int
	err := d.row(ctx, "SELECT COUNT(*) FROM subscriptions WHERE user_id = ? AND plan = ? AND status = 'active'", userID, plan).Scan(&n)
	return n > 0, err
}

// RedeemCoupon atomically takes one use; it fails once max_uses is reached.
func redeem(ctx context.Context, x *Tx, code string) error {
	r, err := x.exec(ctx, "UPDATE coupons SET uses = uses + 1, updated_at = ? WHERE code_key = ? AND enabled = 1 AND (max_uses IS NULL OR uses < max_uses)", x.d.unix(), lowerKey(code))
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrCouponExhausted
	}
	return nil
}

type Subscription struct {
	ID          string `json:"id"`
	UserID      string `json:"-"`
	Plan        string `json:"plan"`
	Status      string `json:"status"`
	Gateway     string `json:"gateway"`
	CouponCode  string `json:"coupon_code,omitempty"`
	PercentOff  int    `json:"percent_off"`
	ExternalRef string `json:"-"`
	CreatedAt   int64  `json:"created_at"`
	ActivatedAt *int64 `json:"activated_at,omitempty"`
}

// CreateSubscription inserts a subscription. An "active" subscription with a
// coupon redeems the coupon in the same transaction.
func (d *DB) CreateSubscription(ctx context.Context, s *Subscription) error {
	s.ID, s.CreatedAt = NewID(), d.unix()
	var act any
	if s.Status == "active" {
		act = s.CreatedAt
		s.ActivatedAt = &s.CreatedAt
	}
	return d.Tx(ctx, func(x *Tx) error {
		if s.Status == "active" {
			var n int
			if err := x.row(ctx, "SELECT COUNT(*) FROM subscriptions WHERE user_id = ? AND plan = ? AND status = 'active'", s.UserID, s.Plan).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return ErrPlanActive
			}
		}
		if s.Status == "active" && s.CouponCode != "" {
			if err := redeem(ctx, x, s.CouponCode); err != nil {
				return err
			}
		}
		_, err := x.exec(ctx, "INSERT INTO subscriptions (id, user_id, plan, status, gateway, coupon_code, percent_off, external_ref, created_at, activated_at) VALUES (?,?,?,?,?,?,?,?,?,?)",
			s.ID, s.UserID, s.Plan, s.Status, s.Gateway, s.CouponCode, s.PercentOff, s.ExternalRef, s.CreatedAt, act)
		return err
	})
}

func (d *DB) SetSubscriptionRef(ctx context.Context, id, ref string) error {
	_, err := d.exec(ctx, "UPDATE subscriptions SET external_ref = ? WHERE id = ?", ref, id)
	return err
}

// ActivateSubscription marks a pending subscription active (redeeming its
// coupon). Processing the same webhook event twice is a no-op.
func (d *DB) ActivateSubscription(ctx context.Context, eventID, gateway, subID string) error {
	return d.Tx(ctx, func(x *Tx) error {
		if _, err := x.exec(ctx, "INSERT INTO webhook_events (id, gateway, received_at) VALUES (?,?,?)", eventID, gateway, d.unix()); err != nil {
			if isUnique(err) {
				return nil
			}
			return err
		}
		var status, coupon, userID, plan string
		err := x.row(ctx, "SELECT status, coupon_code, user_id, plan FROM subscriptions WHERE id = ?", subID).Scan(&status, &coupon, &userID, &plan)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || status == "active" {
			return err
		}
		var dup int
		if err := x.row(ctx, "SELECT COUNT(*) FROM subscriptions WHERE user_id = ? AND plan = ? AND status = 'active'", userID, plan).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 { // paid twice for the same plan: keep one active, flag this one
			_, err = x.exec(ctx, "UPDATE subscriptions SET status = 'duplicate' WHERE id = ?", subID)
			return err
		}
		if coupon != "" {
			if err := redeem(ctx, x, coupon); err != nil && !errors.Is(err, ErrCouponExhausted) {
				return err
			}
		}
		_, err = x.exec(ctx, "UPDATE subscriptions SET status = 'active', activated_at = ? WHERE id = ?", d.unix(), subID)
		return err
	})
}

func (d *DB) Subscriptions(ctx context.Context, userID string) ([]Subscription, error) {
	rows, err := d.query(ctx, "SELECT id, user_id, plan, status, gateway, coupon_code, percent_off, external_ref, created_at, activated_at FROM subscriptions WHERE user_id = ? ORDER BY created_at", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Subscription{}
	for rows.Next() {
		var s Subscription
		var a sql.NullInt64
		if err := rows.Scan(&s.ID, &s.UserID, &s.Plan, &s.Status, &s.Gateway, &s.CouponCode, &s.PercentOff, &s.ExternalRef, &s.CreatedAt, &a); err != nil {
			return nil, err
		}
		s.ActivatedAt = nullInt(a)
		out = append(out, s)
	}
	return out, rows.Err()
}

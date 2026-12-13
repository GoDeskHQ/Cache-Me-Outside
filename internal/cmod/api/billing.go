package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/billing"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

func (s *Server) billingConfig(w http.ResponseWriter, r *http.Request) {
	plans := []map[string]any{}
	for _, p := range config.Plans {
		plans = append(plans, map[string]any{"plan": p, "price_cents": s.Cfg.PlanPriceCents[p], "currency": s.Cfg.Currency})
	}
	out := map[string]any{
		"primary_gateway":        "stripe",
		"stripe_enabled":         s.Stripe != nil,
		"stripe_publishable_key": s.Cfg.StripePublishableKey,
		"plans":                  plans,
		"backup_gateway":         "",
	}
	if s.Cfg.NMIEnabled() && s.NMI != nil {
		out["backup_gateway"] = "nmi"
		out["nmi_tokenization_key"] = s.Cfg.NMITokenizationKey
	}
	writeJSON(w, http.StatusOK, out)
}

type purchase struct {
	Plan   string `json:"plan"`
	Coupon string `json:"coupon"`
}

// prepare validates plan and coupon. When the coupon is 100% off it creates
// an active subscription right away (no card prompt) and returns done=true.
func (s *Server) prepare(w http.ResponseWriter, r *http.Request, p purchase) (pct int, done bool) {
	if !config.IsPlan(p.Plan) {
		writeErr(w, http.StatusBadRequest, "unknown plan")
		return 0, true
	}
	if active, err := s.DB.HasActivePlan(r.Context(), userFrom(r).ID, p.Plan); err != nil {
		s.storeErr(w, err)
		return 0, true
	} else if active {
		writeErr(w, http.StatusConflict, "you already have an active "+p.Plan+" subscription")
		return 0, true
	}
	code := strings.TrimSpace(p.Coupon)
	if code == "" {
		return 0, false
	}
	c, err := s.DB.Coupon(r.Context(), code)
	if err != nil || !c.Usable() {
		writeErr(w, http.StatusConflict, "coupon is invalid, disabled or used up")
		return 0, true
	}
	if c.PercentOff >= 100 {
		sub := &store.Subscription{UserID: userFrom(r).ID, Plan: p.Plan, Status: "active", Gateway: "coupon", CouponCode: c.Code, PercentOff: 100}
		if err := s.DB.CreateSubscription(r.Context(), sub); err != nil {
			if errors.Is(err, store.ErrPlanActive) {
				writeErr(w, http.StatusConflict, "you already have an active "+p.Plan+" subscription")
				return 0, true
			}
			s.storeErr(w, err)
			return 0, true
		}
		writeJSON(w, http.StatusOK, map[string]any{"payment_required": false, "subscription": sub})
		return 100, true
	}
	return c.PercentOff, false
}

func (s *Server) pending(w http.ResponseWriter, r *http.Request, p purchase, pct int, gateway string) *store.Subscription {
	sub := &store.Subscription{UserID: userFrom(r).ID, Plan: p.Plan, Status: "pending", Gateway: gateway, PercentOff: pct}
	if pct > 0 {
		sub.CouponCode = strings.TrimSpace(p.Coupon)
	}
	if err := s.DB.CreateSubscription(r.Context(), sub); err != nil {
		s.storeErr(w, err)
		return nil
	}
	return sub
}

func (s *Server) checkout(w http.ResponseWriter, r *http.Request) {
	var p purchase
	if !decode(w, r, &p) {
		return
	}
	pct, done := s.prepare(w, r, p)
	if done {
		return
	}
	price := s.Cfg.StripePrices[p.Plan]
	if s.Stripe == nil || price == "" {
		writeErr(w, http.StatusServiceUnavailable, "card payments are not configured")
		return
	}
	sub := s.pending(w, r, p, pct, "stripe")
	if sub == nil {
		return
	}
	base := strings.TrimRight(s.Cfg.PublicURL, "/")
	cs, err := s.Stripe.CreateCheckoutSession(r.Context(), billing.CheckoutParams{
		PriceID: price, PercentOff: pct, Reference: sub.ID, CustomerEmail: userFrom(r).Email,
		SuccessURL: base + "/billing/success?session_id={CHECKOUT_SESSION_ID}", CancelURL: base + "/billing/cancel",
	})
	if err != nil {
		s.Log.Error("stripe checkout", "err", err)
		writeErr(w, http.StatusBadGateway, "payment provider error")
		return
	}
	_ = s.DB.SetSubscriptionRef(r.Context(), sub.ID, cs.ID)
	writeJSON(w, http.StatusOK, map[string]any{"payment_required": true, "checkout_url": cs.URL, "subscription_id": sub.ID})
}

func discounted(cents int64, pct int) int64 { return cents * int64(100-pct) / 100 }

func (s *Server) paymentIntent(w http.ResponseWriter, r *http.Request) {
	var p purchase
	if !decode(w, r, &p) {
		return
	}
	pct, done := s.prepare(w, r, p)
	if done {
		return
	}
	cents := s.Cfg.PlanPriceCents[p.Plan]
	if s.Stripe == nil || cents <= 0 {
		writeErr(w, http.StatusServiceUnavailable, "card payments are not configured")
		return
	}
	sub := s.pending(w, r, p, pct, "stripe")
	if sub == nil {
		return
	}
	pi, err := s.Stripe.CreatePaymentIntent(r.Context(), discounted(cents, pct), s.Cfg.Currency, sub.ID)
	if err != nil {
		s.Log.Error("stripe intent", "err", err)
		writeErr(w, http.StatusBadGateway, "payment provider error")
		return
	}
	_ = s.DB.SetSubscriptionRef(r.Context(), sub.ID, pi.ID)
	writeJSON(w, http.StatusOK, map[string]any{"payment_required": true, "client_secret": pi.ClientSecret, "publishable_key": s.Cfg.StripePublishableKey, "subscription_id": sub.ID})
}

func (s *Server) nmiCharge(w http.ResponseWriter, r *http.Request) {
	if !s.Cfg.NMIEnabled() || s.NMI == nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	var probe map[string]json.RawMessage
	if json.Unmarshal(raw, &probe) != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	for _, f := range billing.CardFields {
		if _, ok := probe[f]; ok {
			writeErr(w, http.StatusBadRequest, "raw card data is not accepted; send a Collect.js payment_token")
			return
		}
	}
	var in struct {
		purchase
		PaymentToken string `json:"payment_token"`
	}
	if json.Unmarshal(raw, &in) != nil || in.PaymentToken == "" || len(in.PaymentToken) > 512 {
		writeErr(w, http.StatusBadRequest, "payment_token is required")
		return
	}
	pct, done := s.prepare(w, r, in.purchase)
	if done {
		return
	}
	cents := s.Cfg.PlanPriceCents[in.Plan]
	if cents <= 0 {
		writeErr(w, http.StatusServiceUnavailable, "plan price is not configured")
		return
	}
	sub := s.pending(w, r, in.purchase, pct, "nmi")
	if sub == nil {
		return
	}
	tx, err := s.NMI.Sale(r.Context(), in.PaymentToken, discounted(cents, pct), sub.ID)
	if err != nil {
		writeErr(w, http.StatusPaymentRequired, "payment was declined")
		return
	}
	_ = s.DB.SetSubscriptionRef(r.Context(), sub.ID, tx)
	if err := s.DB.ActivateSubscription(r.Context(), "nmi:"+tx, "nmi", sub.ID); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"payment_required": true, "paid": true, "subscription_id": sub.ID})
}

func (s *Server) stripeWebhook(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if err := billing.VerifyStripeSignature(raw, r.Header.Get("Stripe-Signature"), s.Cfg.StripeWebhookSecret, time.Now(), 5*time.Minute); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid signature")
		return
	}
	var ev struct {
		ID   string `json:"id"`
		Type string `json:"type"`
		Data struct {
			Object struct {
				ClientReferenceID string            `json:"client_reference_id"`
				PaymentStatus     string            `json:"payment_status"`
				Metadata          map[string]string `json:"metadata"`
			} `json:"object"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.ID == "" {
		writeErr(w, http.StatusBadRequest, "invalid event")
		return
	}
	o := ev.Data.Object
	ref := o.Metadata["cmo_subscription"]
	if ref == "" {
		ref = o.ClientReferenceID
	}
	paid := (ev.Type == "checkout.session.completed" && o.PaymentStatus != "unpaid") || ev.Type == "payment_intent.succeeded"
	if paid && ref != "" {
		if err := s.DB.ActivateSubscription(r.Context(), ev.ID, "stripe", ref); err != nil && !errors.Is(err, store.ErrNotFound) {
			if errors.Is(err, store.ErrCouponExhausted) {
				s.Log.Warn("coupon exhausted at activation", "subscription", ref)
			} else {
				s.storeErr(w, err) // 5xx makes Stripe retry
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"received": true})
}

func (s *Server) mySubscriptions(w http.ResponseWriter, r *http.Request) {
	subs, err := s.DB.Subscriptions(r.Context(), userFrom(r).ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": subs})
}

// couponPreview lets the billing page show the discount before checkout. It
// never redeems anything.
func (s *Server) couponPreview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	c, err := s.DB.Coupon(r.Context(), strings.TrimSpace(in.Code))
	if err != nil || !c.Usable() {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "percent_off": 0, "skips_payment": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"valid": true, "code": c.Code, "percent_off": c.PercentOff, "skips_payment": c.PercentOff >= 100})
}

// Package billing talks to the payment gateways. Card data never reaches
// cmod: Stripe hosts Checkout (or Elements collects the card in the browser),
// and the NMI backup only accepts a Collect.js payment token.
package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type CheckoutParams struct {
	PriceID       string
	PercentOff    int
	Reference     string // our subscription id (client_reference_id)
	CustomerEmail string
	SuccessURL    string
	CancelURL     string
}

type CheckoutSession struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

type PaymentIntent struct {
	ID           string `json:"id"`
	ClientSecret string `json:"client_secret"`
}

// Stripe is the primary gateway. Tests use a fake.
type Stripe interface {
	CreateCheckoutSession(ctx context.Context, p CheckoutParams) (*CheckoutSession, error)
	CreatePaymentIntent(ctx context.Context, amountCents int64, currency, reference string) (*PaymentIntent, error)
}

// StripeHTTP calls the Stripe REST API directly (form-encoded, no SDK).
type StripeHTTP struct {
	SecretKey string
	BaseURL   string // default https://api.stripe.com
	HTTP      *http.Client
}

func (s *StripeHTTP) post(ctx context.Context, path string, form url.Values, out any) error {
	base := s.BaseURL
	if base == "" {
		base = "https://api.stripe.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.SetBasicAuth(s.SecretKey, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c := s.HTTP
	if c == nil {
		c = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("stripe %s: HTTP %d", path, resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}

func (s *StripeHTTP) CreateCheckoutSession(ctx context.Context, p CheckoutParams) (*CheckoutSession, error) {
	f := url.Values{}
	f.Set("mode", "subscription")
	f.Set("line_items[0][price]", p.PriceID)
	f.Set("line_items[0][quantity]", "1")
	f.Set("client_reference_id", p.Reference)
	f.Set("metadata[cmo_subscription]", p.Reference)
	f.Set("success_url", p.SuccessURL)
	f.Set("cancel_url", p.CancelURL)
	if p.CustomerEmail != "" {
		f.Set("customer_email", p.CustomerEmail)
	}
	if p.PercentOff > 0 && p.PercentOff < 100 {
		var c struct {
			ID string `json:"id"`
		}
		cf := url.Values{"percent_off": {strconv.Itoa(p.PercentOff)}, "duration": {"once"}}
		if err := s.post(ctx, "/v1/coupons", cf, &c); err != nil {
			return nil, err
		}
		f.Set("discounts[0][coupon]", c.ID)
	}
	var out CheckoutSession
	return &out, s.post(ctx, "/v1/checkout/sessions", f, &out)
}

func (s *StripeHTTP) CreatePaymentIntent(ctx context.Context, amount int64, currency, ref string) (*PaymentIntent, error) {
	f := url.Values{"amount": {strconv.FormatInt(amount, 10)}, "currency": {currency}, "metadata[cmo_subscription]": {ref}, "automatic_payment_methods[enabled]": {"true"}}
	var out PaymentIntent
	return &out, s.post(ctx, "/v1/payment_intents", f, &out)
}

var ErrBadSignature = errors.New("invalid webhook signature")

// VerifyStripeSignature checks the Stripe-Signature header (t=..., v1=...)
// against HMAC-SHA256(secret, "t.payload") within the tolerance window.
func VerifyStripeSignature(payload []byte, header, secret string, now time.Time, tolerance time.Duration) error {
	if secret == "" {
		return ErrBadSignature
	}
	var ts int64
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts, _ = strconv.ParseInt(v, 10, 64)
		case "v1":
			sigs = append(sigs, v)
		}
	}
	if ts == 0 || len(sigs) == 0 {
		return ErrBadSignature
	}
	if d := now.Sub(time.Unix(ts, 0)); d > tolerance || d < -tolerance {
		return ErrBadSignature
	}
	want := SignStripe(payload, secret, ts)
	for _, s := range sigs {
		if hmac.Equal([]byte(s), []byte(want)) {
			return nil
		}
	}
	return ErrBadSignature
}

// SignStripe computes the v1 signature (used by tests and fakes).
func SignStripe(payload []byte, secret string, ts int64) string {
	m := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(m, "%d.", ts)
	m.Write(payload)
	return hex.EncodeToString(m.Sum(nil))
}

// NMI is the backup gateway (off unless PAYMENT_BACKUP_GATEWAY=nmi).
type NMI interface {
	Sale(ctx context.Context, paymentToken string, amountCents int64, orderID string) (txID string, err error)
}

type NMIHTTP struct {
	SecurityKey string
	Endpoint    string // default https://secure.nmi.com/api/transact.php
	HTTP        *http.Client
}

func (n *NMIHTTP) Sale(ctx context.Context, token string, amount int64, orderID string) (string, error) {
	ep := n.Endpoint
	if ep == "" {
		ep = "https://secure.nmi.com/api/transact.php"
	}
	f := url.Values{
		"security_key":  {n.SecurityKey},
		"type":          {"sale"},
		"payment_token": {token},
		"amount":        {fmt.Sprintf("%d.%02d", amount/100, amount%100)},
		"orderid":       {orderID},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep, strings.NewReader(f.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c := n.HTTP
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	v, err := url.ParseQuery(string(body))
	if err != nil {
		return "", err
	}
	if v.Get("response") != "1" {
		return "", fmt.Errorf("nmi declined (code %s)", v.Get("response_code"))
	}
	return v.Get("transactionid"), nil
}

// CardFields lists keys that would mean raw card data reached the server.
var CardFields = []string{"ccnumber", "card_number", "cardnumber", "cc_number", "pan", "cvv", "cvc", "ccexp", "exp_month", "exp_year", "card"}

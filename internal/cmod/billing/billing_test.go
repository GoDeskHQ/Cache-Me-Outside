package billing

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestStripeSignature(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	body := []byte("{\"id\":\"evt_1\"}")
	sig := SignStripe(body, "whsec_x", now.Unix())
	h := "t=1800000000,v1=" + sig
	if err := VerifyStripeSignature(body, h, "whsec_x", now, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		h, secret string
		at        time.Time
	}{
		{h, "whsec_other", now},
		{h, "whsec_x", now.Add(10 * time.Minute)},
		{"t=1800000000,v1=deadbeef", "whsec_x", now},
		{"", "whsec_x", now},
		{h, "", now},
	} {
		if VerifyStripeSignature(body, c.h, c.secret, c.at, 5*time.Minute) == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

func TestStripeHTTPCheckout(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if u, _, _ := r.BasicAuth(); u != "key_fake_1" {
			t.Errorf("auth %q", u)
		}
		b, _ := io.ReadAll(r.Body)
		v, _ := url.ParseQuery(string(b))
		switch r.URL.Path {
		case "/v1/coupons":
			io.WriteString(w, "{\"id\":\"co_1\"}")
		case "/v1/checkout/sessions":
			if v.Get("discounts[0][coupon]") != "co_1" || v.Get("client_reference_id") != "sub1" {
				t.Errorf("form %v", v)
			}
			io.WriteString(w, "{\"id\":\"cs_1\",\"url\":\"https://checkout.example/cs_1\"}")
		}
	}))
	defer srv.Close()
	s := &StripeHTTP{SecretKey: "key_fake_1", BaseURL: srv.URL}
	cs, err := s.CreateCheckoutSession(context.Background(), CheckoutParams{PriceID: "price_1", PercentOff: 25, Reference: "sub1", SuccessURL: "https://x/ok", CancelURL: "https://x/no"})
	if err != nil || cs.ID != "cs_1" || len(paths) != 2 {
		t.Fatalf("%v %+v %v", err, cs, paths)
	}
}

func TestNMISale(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		v, _ := url.ParseQuery(string(b))
		if v.Get("payment_token") != "tok_abc" || v.Get("amount") != "49.00" || v.Get("ccnumber") != "" {
			io.WriteString(w, "response=3&response_code=300")
			return
		}
		io.WriteString(w, "response=1&transactionid=tx9")
	}))
	defer srv.Close()
	n := &NMIHTTP{SecurityKey: "k", Endpoint: srv.URL}
	tx, err := n.Sale(context.Background(), "tok_abc", 4900, "o1")
	if err != nil || tx != "tx9" {
		t.Fatal(err, tx)
	}
	if _, err := n.Sale(context.Background(), "bad", 4900, "o1"); err == nil {
		t.Fatal("decline must error")
	}
}

package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheckServer(t *testing.T) {
	if _, err := CheckServer("http://cmo.example"); err == nil {
		t.Fatal("plain http accepted")
	}
	for _, ok := range []string{"https://cmo.example/", "http://localhost:8080", "http://127.0.0.1:8080"} {
		if _, err := CheckServer(ok); err != nil {
			t.Fatal(ok, err)
		}
	}
}

func TestDoSendsBearerAndDecodesErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok_fake" {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":"auth required"}`))
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	var out struct{ OK bool }
	if err := (&Client{Server: srv.URL, Token: "tok_fake"}).Do(context.Background(), "GET", "/x", nil, &out); err != nil || !out.OK {
		t.Fatal(err)
	}
	err := (&Client{Server: srv.URL}).Do(context.Background(), "GET", "/x", nil, &out)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 401 || ae.Message != "auth required" {
		t.Fatal(err)
	}
}

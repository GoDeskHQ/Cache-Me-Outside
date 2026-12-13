package main

import "testing"

func TestServerURLAllowed(t *testing.T) {
	for _, ok := range []string{"https://cmo.example.com", "http://127.0.0.1:8080", "http://localhost:8080", "http://cmod:8080"} {
		if !serverURLAllowed(ok) {
			t.Errorf("%s refused", ok)
		}
	}
	for _, bad := range []string{"http://cmo.example.com", "http://203.0.113.10:8080", "ftp://cmod", "cmod:8080", ""} {
		if serverURLAllowed(bad) {
			t.Errorf("%s allowed", bad)
		}
	}
}

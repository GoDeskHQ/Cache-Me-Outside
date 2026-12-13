package auth

import (
	"strings"
	"testing"
)

func TestPasswordRoundTrip(t *testing.T) {
	Params.Memory, Params.Time = 8*1024, 1
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$") {
		t.Fatalf("hash format %q", h)
	}
	if !VerifyPassword(h, "correct horse battery") || VerifyPassword(h, "wrong horse battery") || VerifyPassword("garbage", "x") {
		t.Fatal("verify mismatch")
	}
	if CheckPassword("short") == nil || CheckPassword("long enough pass") != nil {
		t.Fatal("policy")
	}
}

func TestTokensAndCodes(t *testing.T) {
	tok, h := NewToken("cmo_pat_")
	if !strings.HasPrefix(tok, "cmo_pat_") || Hash(tok) != h || len(h) != 64 {
		t.Fatal("token")
	}
	for i := 0; i < 50; i++ {
		if c := Code6(); len(c) != 6 {
			t.Fatalf("code %q", c)
		}
	}
}

package mail

import (
	"context"
	"errors"
	"testing"
)

func TestDisabledAndUnconfiguredSMTP(t *testing.T) {
	if (Disabled{}).Configured() {
		t.Fatal("Disabled reports configured")
	}
	if err := (Disabled{}).Send(context.Background(), "a@example.test", "s", "b"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Disabled.Send = %v, want ErrNotConfigured", err)
	}
	if (SMTP{}).Configured() {
		t.Fatal("SMTP without a host reports configured")
	}
	if err := (SMTP{}).Send(context.Background(), "a@example.test", "s", "b"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("SMTP{}.Send = %v, want ErrNotConfigured", err)
	}
}

func TestSMTPRejectsHeaderInjection(t *testing.T) {
	// Rejected before any connection is attempted, so no server is needed.
	s := SMTP{Host: "smtp.invalid", Port: "587", From: "noreply@example.test"}
	for _, c := range []struct{ to, subject string }{
		{"a@example.test\r\nBcc: x@example.test", "hi"},
		{"a@example.test", "hi\nBcc: x@example.test"},
	} {
		if err := s.Send(context.Background(), c.to, c.subject, "body"); err == nil || err.Error() != "invalid header value" {
			t.Fatalf("Send(%q, %q) = %v, want invalid header value", c.to, c.subject, err)
		}
	}
}

func TestMemoryLast(t *testing.T) {
	m := &Memory{}
	if _, ok := m.Last("a@example.test"); ok {
		t.Fatal("empty mailer returned a message")
	}
	_ = m.Send(context.Background(), "a@example.test", "first", "1")
	_ = m.Send(context.Background(), "b@example.test", "other", "2")
	_ = m.Send(context.Background(), "a@example.test", "second", "3")
	got, ok := m.Last("a@example.test")
	if !ok || got.Subject != "second" || got.Body != "3" {
		t.Fatalf("Last = %+v, %v", got, ok)
	}
	if !m.Configured() || len(m.Sent) != 3 {
		t.Fatalf("Configured=%v Sent=%d", m.Configured(), len(m.Sent))
	}
}

// Package mail sends transactional email (verification and 2FA codes).
package mail

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"sync"
	"time"
)

var ErrNotConfigured = errors.New("email delivery is not configured")

type Mailer interface {
	Send(ctx context.Context, to, subject, body string) error
	Configured() bool
}

// SMTP sends through a submission server. smtp.SendMail upgrades to TLS
// with STARTTLS when the server offers it; plain auth is refused without TLS.
type SMTP struct {
	Host, Port, User, Password, From string
}

func (s SMTP) Configured() bool { return s.Host != "" }

func (s SMTP) Send(ctx context.Context, to, subject, body string) error {
	if s.Host == "" {
		return ErrNotConfigured
	}
	if strings.ContainsAny(to+subject, "\r\n") {
		return errors.New("invalid header value")
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n",
		s.From, to, subject, time.Now().UTC().Format(time.RFC1123Z), body)
	var a smtp.Auth
	if s.User != "" {
		a = smtp.PlainAuth("", s.User, s.Password, s.Host)
	}
	done := make(chan error, 1)
	go func() { done <- smtp.SendMail(net.JoinHostPort(s.Host, s.Port), a, s.From, []string{to}, []byte(msg)) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Disabled is used when no SMTP server is set.
type Disabled struct{}

func (Disabled) Configured() bool                                   { return false }
func (Disabled) Send(context.Context, string, string, string) error { return ErrNotConfigured }

// Memory keeps messages for tests.
type Memory struct {
	mu   sync.Mutex
	Sent []Message
}

type Message struct{ To, Subject, Body string }

func (m *Memory) Configured() bool { return true }
func (m *Memory) Send(_ context.Context, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Sent = append(m.Sent, Message{to, subject, body})
	return nil
}

// Last returns the newest message sent to an address.
func (m *Memory) Last(to string) (Message, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.Sent) - 1; i >= 0; i-- {
		if m.Sent[i].To == to {
			return m.Sent[i], true
		}
	}
	return Message{}, false
}

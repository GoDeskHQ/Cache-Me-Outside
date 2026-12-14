// Package mail sends transactional email (verification and 2FA codes).
package mail

import (
	"context"
	"crypto/tls"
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

// SMTP sends through a submission server. Port 465 uses implicit TLS;
// other ports use smtp.SendMail, which upgrades to TLS with STARTTLS when the
// server offers it. Plain auth is refused without TLS.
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
	go func() { done <- s.deliver(a, to, []byte(msg)) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// deliver sends over implicit TLS on port 465 (SMTPS, as used by StackMail)
// and over submission with STARTTLS on any other port.
func (s SMTP) deliver(a smtp.Auth, to string, msg []byte) error {
	addr := net.JoinHostPort(s.Host, s.Port)
	if s.Port != "465" {
		return smtp.SendMail(addr, a, s.From, []string{to}, msg)
	}
	d := &net.Dialer{Timeout: 20 * time.Second}
	conn, err := tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12})
	if err != nil {
		return err
	}
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if a != nil {
		if err := c.Auth(a); err != nil {
			return err
		}
	}
	if err := c.Mail(s.From); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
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

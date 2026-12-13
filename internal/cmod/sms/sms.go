// Package sms holds the send guard. No message goes out unless the user has
// an explicit, stored opt-in (flag, time and IP) and a phone number. No SMS
// provider is selected yet; the default sender refuses every send.
package sms

import (
	"context"
	"errors"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

var (
	ErrNoConsent     = errors.New("sms: user has not opted in")
	ErrNoProvider    = errors.New("sms: no provider is configured")
	ErrNoPhoneNumber = errors.New("sms: no phone number on file")
)

type Sender interface {
	Send(ctx context.Context, phone, body string) error
}

type NoProvider struct{}

func (NoProvider) Send(context.Context, string, string) error { return ErrNoProvider }

// Guard returns nil only when consent is recorded completely.
func Guard(u *store.User) error {
	if u == nil || !u.SMSConsent || u.SMSConsentAt == nil || u.SMSConsentIP == "" {
		return ErrNoConsent
	}
	if u.Phone == "" {
		return ErrNoPhoneNumber
	}
	return nil
}

type Service struct {
	DB     *store.DB
	Sender Sender
}

// SendToUser reloads the user so a just-revoked consent is honoured.
func (s Service) SendToUser(ctx context.Context, userID, body string) error {
	u, err := s.DB.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if err := Guard(u); err != nil {
		return err
	}
	return s.Sender.Send(ctx, u.Phone, body)
}

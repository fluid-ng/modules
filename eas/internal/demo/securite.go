package demo

import (
	"context"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The demo account has no password, so no second factor either: the section says so, and offers
// nothing that these methods would have to answer.

func (s *Store) TwoFactor(context.Context) (mail.TwoFactor, error) { return mail.TwoFactor{}, nil }

func (s *Store) ScratchCodes(context.Context) ([]string, error) { return nil, nil }

func (s *Store) NewScratchCodes(context.Context) ([]string, error) { return nil, mail.ErrRefused }

func (s *Store) DisableTwoFactor(context.Context) error { return mail.ErrRefused }

func (s *Store) AppPasswords(context.Context) ([]mail.AppPassword, error) { return nil, nil }

func (s *Store) CreateAppPassword(context.Context, string) (string, error) {
	return "", mail.ErrRefused
}

func (s *Store) RevokeAppPassword(context.Context, string) error { return mail.ErrRefused }

func (s *Store) TrustedDevices(context.Context, string) (mail.TrustedDevices, error) {
	return mail.TrustedDevices{}, nil
}

func (s *Store) RevokeTrustedDevice(context.Context, string) error { return mail.ErrRefused }

func (s *Store) RevokeOtherTrustedDevices(context.Context, string) error { return mail.ErrRefused }

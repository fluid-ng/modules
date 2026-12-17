package mail

import (
	"context"
	"errors"
	"time"
)

// TwoFactor is what an account may do with its second factor.
type TwoFactor struct {
	Available, Required, Enabled bool
	AppPasswords, TrustedDevices bool
}

// AppPassword is a password given to a mail client that cannot ask for a code. The server never
// shows it again after its creation.
type AppPassword struct {
	Name              string
	Created, LastUsed time.Time
}

// TrustedDevices counts the browsers that skip the code.
type TrustedDevices struct {
	ThisOne bool
	Others  int
}

// ErrTooManyAppPasswords: the account reached the number the server allows.
var ErrTooManyAppPasswords = errors.New("trop de mots de passe d'application")

// Device is a browser the account trusts, in the words of the server.
type Device struct {
	ID, Token string
	Lifetime  time.Duration
}

// Security is what the settings do with the second factor of the open session.
type Security interface {
	TwoFactor(ctx context.Context) (TwoFactor, error)
	// ScratchCodes gives the one-time codes left, and NewScratchCodes replaces them all.
	ScratchCodes(ctx context.Context) ([]string, error)
	NewScratchCodes(ctx context.Context) ([]string, error)
	DisableTwoFactor(ctx context.Context) error
	AppPasswords(ctx context.Context) ([]AppPassword, error)
	// CreateAppPassword gives the password, once. ErrExistsAlready if the name is taken,
	// ErrTooManyAppPasswords past the limit.
	CreateAppPassword(ctx context.Context, name string) (string, error)
	RevokeAppPassword(ctx context.Context, name string) error
	// The token tells this browser from the others, and may be empty.
	TrustedDevices(ctx context.Context, token string) (TrustedDevices, error)
	RevokeTrustedDevice(ctx context.Context, token string) error
	RevokeOtherTrustedDevices(ctx context.Context, token string) error
}

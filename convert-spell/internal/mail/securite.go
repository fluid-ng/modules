// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// TwoFactor is what an account may do with its second factor.
type TwoFactor struct {
	Available, Required, Enabled bool
	AppPasswords, TrustedDevices bool
	MobileSync                   bool // the account may use ActiveSync (zimbraFeatureMobileSyncEnabled)
	CodesMasked                  bool // the backup codes left cannot be read back: only their number is known
	PasswordNeedsCode            bool // a new password asks for the code of the second factor, with the current one
}

// AppPassword is a password given to a mail client that cannot ask for a code. The server never
// shows it again after its creation.
type AppPassword struct {
	Name              string
	Created, LastUsed time.Time
}

// McpSecret is what an application of the MCP gateway presents instead of a password. Zimbra shows
// its value once, at its creation. It opens nothing but the gateway's session (McpAuthRequest): no
// mail client, and no web login, knows it.
type McpSecret struct {
	Name              string
	Created, LastUsed time.Time
}

// McpSecrets are the requests of the session's account about its MCP secrets: with or without a
// second factor, and whatever its class of service offers.
type McpSecrets interface {
	// McpSecrets lists the secrets, oldest first.
	McpSecrets(ctx context.Context) ([]McpSecret, error)
	// CreateMcpSecret gives the secret, once. ErrExistsAlready if the name is taken,
	// ErrTooManyAppPasswords past the limit.
	CreateMcpSecret(ctx context.Context, name string) (string, error)
	// RevokeMcpSecret removes the secret of that name, and says whether it was there.
	RevokeMcpSecret(ctx context.Context, name string) (bool, error)
}

// TrustedDevices counts the browsers that skip the code.
type TrustedDevices struct {
	ThisOne bool
	Others  int
}

// ErrTooManyAppPasswords: the account reached the number the server allows.
var ErrTooManyAppPasswords = i18n.New("too many application passwords")

// Device is a browser the account trusts, in the words of the server.
type Device struct {
	ID, Token string
	Lifetime  time.Duration
}

// PasswordPolicy is what the server asks of a new password, as it tells the account. Zero means no
// rule.
type PasswordPolicy struct {
	CanChange bool // the account may change its password here

	MinLength, MaxLength           int
	MinUpper, MinLower, MinLetters int
	MinDigits, MinPunctuation      int
	MinDigitsOrPunctuation         int
	History                        int // the last passwords that cannot come back
	MinAgeDays                     int // days before it can change again
	BlockCommon                    bool
}

// Security is what the settings do with the password and the second factor of the open session.
type Security interface {
	PasswordPolicy(ctx context.Context) (PasswordPolicy, error)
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

// Reauther is a source that wants the password and the code again before some gestures (ErrReauth): it takes
// them, and gives the token that replaces the session's.
type Reauther interface {
	Reauth(ctx context.Context, password, code string) (token string, err error)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// External accounts: POP3 and IMAP mailboxes the server collects into a folder of the account
// (zimbraDataSource), as Classic's Préférences › Comptes adds them. The server keeps their
// password; the front never shows nor keeps it.

const (
	ExternalPOP  = "pop3"
	ExternalIMAP = "imap"
)

// Connection security, as the server names it. The front writes only the first two: the others
// let a password go in clear.
const (
	SecuritySSL      = "ssl"              // TLS from the start (995, 993)
	SecurityStartTLS = "tls"              // STARTTLS, required
	SecurityClear    = "cleartext"        // read only: an account made elsewhere
	SecurityMaybeTLS = "tls_if_available" // read only, likewise
)

// Errors of a test, said in a few cases, without the remote server's own words.
var (
	ErrExternalLogin       = i18n.New("external account: credentials refused")
	ErrExternalUnreachable = i18n.New("external account: server unreachable")
	ErrExternalTLS         = i18n.New("external account: encrypted connection refused")
	ErrExternalFailed      = i18n.New("external account: failure")
	ErrTooManyExternal     = i18n.New("too many external accounts")
)

// ExternalAccount is one of them, as the server describes it.
type ExternalAccount struct {
	ID, Name, Kind string
	Host           string
	Port           int
	Security       string
	Username       string
	Folder         string // the folder it fills
	Enabled        bool
	LeaveOnServer  bool          // POP: the messages stay on the remote server
	TwoWay         bool          // IMAP: changes here go back there (the server's importOnly off)
	Interval       time.Duration // the collection in force, the account's own or its class of service's; 0 none
	LastError      string
	FailingSince   time.Time
}

// ExternalSettings is what the class of service allows (zimbraFeaturePop3DataSourceEnabled,
// zimbraFeatureImapDataSourceEnabled): the front offers and writes only what it allows.
type ExternalSettings struct {
	POP, IMAP bool
}

// ImportStatus is where a collection stands.
type ImportStatus struct {
	Running, Success bool
	Failure          error // why the last one failed, said as a test's is
}

// ExternalAccounts reads and writes them. A write always carries the password the person typed,
// or none to keep the stored one; the front decides when one is required.
type ExternalAccounts interface {
	ExternalSettings(ctx context.Context) (ExternalSettings, error)
	ExternalAccounts(ctx context.Context) ([]ExternalAccount, error)
	// TestExternal connects with what was typed, never with a stored password.
	TestExternal(ctx context.Context, a ExternalAccount, password string) error
	// SaveExternal creates the account, in a new folder of its name, or changes it; it gives its
	// identifier.
	SaveExternal(ctx context.Context, a ExternalAccount, password string) (string, error)
	DeleteExternal(ctx context.Context, id string) error
	ImportExternal(ctx context.Context, id string) error
	ImportStatus(ctx context.Context, id string) (ImportStatus, error)
}

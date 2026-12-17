// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	netmail "net/mail"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// NoticePrefs say how the account wants to be told of new mail, as Classic reads them (section MAIL
// of ZmMailApp.js). All are off unless the account turned them on.
type NoticePrefs struct {
	Desktop    bool // zimbraPrefMailToasterEnabled: a notification of the system
	Title      bool // zimbraPrefMailFlashTitle: the tab's title flashes
	Sound      bool // zimbraPrefMailSoundsEnabled
	AllFolders bool // zimbraPrefShowAllNewMailNotifications: every folder, not the inbox alone
}

// Arrival is an unread message a wait saw come in: what a notice may say of it, never its text.
type Arrival struct {
	ID, Folder string
	From       string // the sender's name, or address
	Subject    string
}

// Notices tells of new mail.
type Notices interface {
	NoticePrefs(ctx context.Context) (NoticePrefs, error)
	WriteNoticePrefs(ctx context.Context, p NoticePrefs) error
	// InboxUnread is the inbox's unread count, for the tab's title.
	InboxUnread(ctx context.Context) (int, error)
	MailNotice(ctx context.Context) (MailNotice, error)
	WriteMailNotice(ctx context.Context, enabled bool, address string) error
}

// MailNotice is Classic's « Envoyer une notification à » (ZmMailPrefsPage: zimbraPrefNewMailNotificationEnabled,
// zimbraPrefNewMailNotificationAddress): at each new mail, the server sends a short message to that address. It
// takes something of the mail outside the account: the front offers and accepts it only when the class of service
// offers it (zimbraFeatureNewMailNotificationEnabled). Own are the account's addresses.
type MailNotice struct {
	Offered bool
	Enabled bool
	Address string
	Own     []string
}

// MaxNoticeAddress bounds the address, as the server's attribute does.
const MaxNoticeAddress = 256

// Read reads the form: on, it needs one plain address, not the account's own; off, what was typed
// is kept for later, as Classic keeps it, if it is an address or nothing. It says what is wrong.
func (n MailNotice) Read(l *i18n.Lang, on bool, typed string) (string, string) {
	a := strings.TrimSpace(typed)
	if a == "" {
		if on {
			return "", l.T("Give the address that will receive the notice.")
		}
		return "", ""
	}
	p, err := netmail.ParseAddress(a)
	switch {
	case err != nil || p.Address != a || len(a) > MaxNoticeAddress:
		return "", l.Tf("This is not an address: %s.", a)
	case slices.ContainsFunc(n.Own, func(o string) bool { return strings.EqualFold(o, a) }):
		return "", l.Tf("The notice cannot go to this account itself: %s.", a)
	}
	return a, ""
}

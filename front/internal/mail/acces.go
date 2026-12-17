// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"time"
)

// ExternalAccess is Classic's « Accès à partir d'autres clients de messagerie » (ZmMailApp.js):
// whether POP and IMAP clients may read the account, and what POP takes and leaves. The server
// lets a client in only with both the class of service's feature and the account's preference.
type ExternalAccess struct {
	// PopOffered: the class of service offers POP (zimbraPop3Enabled); false when it says no, or
	// cannot be read. The front then neither shows nor writes the POP preferences.
	PopOffered bool
	Pop        bool      // zimbraPrefPop3Enabled
	PopSince   time.Time // zimbraPrefPop3DownloadSince: POP gives only what came after; zero, everything
	PopDelete  string    // zimbraPrefPop3DeleteOption: what a message a POP client deletes becomes (PopDelete…)
	PopSpam    bool      // zimbraPrefPop3IncludeSpam: POP gives the junk folder too
	// ImapOffered: the preference is there to set (zimbraPrefImapEnabled), as Classic offers it;
	// the class of service's own feature cannot be read by the account.
	ImapOffered bool
	Imap        bool // zimbraPrefImapEnabled
}

// What a message deleted by a POP client becomes, Classic's four choices
// (zimbraPrefPop3DeleteOption).
const (
	PopDeleteHard  = "delete" // deleted, the server's default and POP's own behaviour
	PopDeleteTrash = "trash"  // moved to the trash, read
	PopDeleteRead  = "read"   // left in the inbox, read
	PopDeleteKeep  = "keep"   // left in the inbox
)

// ReadPopDelete reads the preference: an unknown value is the server's default.
func ReadPopDelete(v string) string {
	switch v {
	case PopDeleteTrash, PopDeleteRead, PopDeleteKeep:
		return v
	}
	return PopDeleteHard
}

// OtherClients reads and writes it. WriteExternalAccess writes only what is offered (PopOffered,
// ImapOffered).
type OtherClients interface {
	ExternalAccess(ctx context.Context) (ExternalAccess, error)
	WriteExternalAccess(ctx context.Context, a ExternalAccess) error
}

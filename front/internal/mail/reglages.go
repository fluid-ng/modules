// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "context"

// The cards of the settings pages whose offer a source can restrict (SettingsOffered), by the name their form is sent to.
const (
	CardCompose   = "redaction" // the format of new messages
	CardReminder  = "rappel"    // in that card, the reminder of a forgotten attachment
	CardList      = "liste"     // the grouping of the list
	CardReading   = "lecture"   // the delay before a conversation is read
	CardArchiving = "archivage" // the folder one archives into
	CardQuoting   = "citation"  // how a reply and a forward quote
	CardAfterDel  = "apres"     // what opens after a deletion
	CardOrder     = "ordre"     // the order of a conversation
	CardSending   = "envoi"     // the copy of what is sent, the copies to oneself
	CardImages    = "images"    // always show the remote images
	CardReceipts  = "accuses"   // the answer to a read receipt
	CardCalendar  = "agenda"    // the calendar: the opening view, the first day, the working hours, the length of a new event, what the views show
)

// Cards lists them all.
var Cards = []string{CardCompose, CardReminder, CardList, CardReading, CardArchiving, CardQuoting, CardAfterDel, CardOrder,
	CardSending, CardImages, CardReceipts, CardCalendar}

// SettingsOffered is implemented by a source that keeps only some of the settings the pages know: SettingOffered says whether a card
// of the Cards is one it keeps. A source that does not implement it keeps all of them. A card that is not offered is not shown, and
// its form is refused.
type SettingsOffered interface {
	SettingOffered(ctx context.Context, card string) bool
}

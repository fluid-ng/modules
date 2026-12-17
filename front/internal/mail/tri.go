// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"slices"
	"strconv"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Order is the order of a folder's list, in Zimbra's words: the sortBy of SearchRequest, which
// Classic keeps for each folder in zimbraPrefSortOrder. The usual one puts the most recent first.
type Order string

// OrderUsual is the order of a list nobody sorted: the most recent first.
const OrderUsual Order = "dateDesc"

// FolderDrafts is the drafts folder.
const FolderDrafts = "6"

// orderNames says what each order puts first, as Zimbra's server sorts (DbSearch.orderBy):
// flagDesc the followed, attachDesc those with an attachment, priorityDesc the high priority
// ones. Read is sorted one way only: the server turns readAsc around, and both give the unread
// first; readDesc is read as readAsc.
var orderNames = map[Order]string{
	"dateDesc": i18n.Mark("Newest first"), "dateAsc": i18n.Mark("Oldest first"),
	"subjAsc": i18n.Mark("Subject, A to Z"), "subjDesc": i18n.Mark("Subject, Z to A"),
	"nameAsc": i18n.Mark("Sender, A to Z"), "nameDesc": i18n.Mark("Sender, Z to A"),
	"rcptAsc": i18n.Mark("Recipient, A to Z"), "rcptDesc": i18n.Mark("Recipient, Z to A"),
	"sizeDesc": i18n.Mark("Largest first"), "sizeAsc": i18n.Mark("Smallest first"),
	"attachDesc": i18n.Mark("With attachment first"), "attachAsc": i18n.Mark("Without attachment first"),
	"flagDesc": i18n.Mark("Flagged first"), "flagAsc": i18n.Mark("Not flagged first"),
	"priorityDesc": i18n.Mark("High priority first"), "priorityAsc": i18n.Mark("Low priority first"),
	"readAsc": i18n.Mark("Unread first"),
	// A task list's (OrdersTasks).
	"taskDueAsc": i18n.Mark("Nearest due date first"), "taskDueDesc": i18n.Mark("Furthest due date first"),
	"taskStatusAsc": i18n.Mark("Status: to do first"), "taskStatusDesc": i18n.Mark("Status: completed first"),
	"taskPercCompletedDesc": i18n.Mark("Most advanced first"), "taskPercCompletedAsc": i18n.Mark("Least advanced first"),
}

// ReadOrder recognizes an order; what it does not know is the usual one.
func ReadOrder(v string) Order {
	if v == "readDesc" {
		return "readAsc"
	}
	if _, ok := orderNames[Order(v)]; ok {
		return Order(v)
	}
	return OrderUsual
}

// Name says what the order puts first: a key, which the page translates.
func (o Order) Name() string { return orderNames[o] }

// Usual: the most recent first.
func (o Order) Usual() bool { return o == OrderUsual }

// OrderChoice is an order a list offers.
type OrderChoice struct {
	Order Order
	Name  string
}

// The orders a list offers, in the order of the menu. A conversation is sorted on what its
// messages share: dates, subject, attachments, follow-up, priority, read. A sender, a recipient
// or a size belong to one message: only the list by message offers them, Classic does not sort
// conversations by sender either. The sent messages and the drafts are sorted by recipient
// rather than by sender, as in Classic.
var (
	ordersConversation = []Order{"dateDesc", "dateAsc", "subjAsc", "subjDesc", "attachDesc", "flagDesc", "priorityDesc", "readAsc"}
	ordersMessage      = []Order{"dateDesc", "dateAsc", "nameAsc", "nameDesc", "subjAsc", "subjDesc", "sizeDesc", "sizeAsc",
		"attachDesc", "flagDesc", "priorityDesc", "readAsc"}
	// The other way round of attachments, follow-up and priority: Classic may have kept them.
	ordersReversed = map[Order]bool{"attachAsc": true, "flagAsc": true, "priorityAsc": true}
)

// menu is the list of orders offered, the sender replaced by the recipient where it is shown.
func menu(byMessage, outbound bool) []Order {
	if !byMessage {
		return ordersConversation
	}
	out := make([]Order, 0, len(ordersMessage))
	for _, o := range ordersMessage {
		if outbound && o == "nameAsc" {
			o = "rcptAsc"
		} else if outbound && o == "nameDesc" {
			o = "rcptDesc"
		}
		out = append(out, o)
	}
	return out
}

// Allowed says whether the order may sort that list.
func (o Order) Allowed(byMessage, outbound bool) bool {
	return ordersReversed[o] || slices.Contains(menu(byMessage, outbound), o)
}

// Orders gives the menu of a list; current, the folder's order, is in it even when the menu does
// not offer it (the other way round of a column, chosen in Classic).
func Orders(byMessage, outbound bool, current Order) []OrderChoice {
	var out []OrderChoice
	for _, o := range menu(byMessage, outbound) {
		out = append(out, OrderChoice{o, o.Name()})
	}
	if ordersReversed[current] {
		out = append(out, OrderChoice{current, current.Name()})
	}
	return out
}

// KeepsOrder says whether a list's order is kept: a folder of the account. A shared folder's
// identifier has a colon, which zimbraPrefSortOrder cannot carry (Classic reads key:order), and
// the labels, the followed and the archives are not folders.
func KeepsOrder(folderID string) bool {
	n, err := strconv.Atoi(folderID)
	return err == nil && n > 0
}

// Outbound: the list shows recipients rather than senders.
func Outbound(folderID string) bool { return folderID == FolderSent || folderID == FolderDrafts }

type orderKey struct{}

// WithOrder sorts the lists of the calls made with this context.
func WithOrder(ctx context.Context, o Order) context.Context {
	return context.WithValue(ctx, orderKey{}, o)
}

// OrderOf is the order of the calls made with this context: the usual one without WithOrder.
func OrderOf(ctx context.Context) Order {
	if o, ok := ctx.Value(orderKey{}).(Order); ok && o != "" {
		return o
	}
	return OrderUsual
}

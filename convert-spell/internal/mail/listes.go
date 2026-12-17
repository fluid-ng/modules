// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "context"

// Subscription policies of a distribution list (zimbraDistributionListSubscriptionPolicy and
// zimbraDistributionListUnsubscriptionPolicy). Unset, the server decides.
const (
	PolicyAccept   = "ACCEPT"
	PolicyApproval = "APPROVAL"
	PolicyReject   = "REJECT"
)

// What a subscription request became (SubscribeDistributionList's status).
const (
	Subscribed       = "subscribed"
	Unsubscribed     = "unsubscribed"
	AwaitingApproval = "awaiting_approval"
)

// DistributionList is a list of the server the account owns or belongs to, as Classic's
// « Listes de distribution » shows it.
type DistributionList struct {
	Address, Name, Description string
	Owner, Member              bool
	Subscribe, Unsubscribe     string // the policies, empty when unset
	HiddenInGal                bool   // zimbraHideInGal: its members are for its owners only
}

// DistributionLists is what, in a Store, reads and changes the server's distribution lists.
type DistributionLists interface {
	// DistributionLists lists those the account owns or directly belongs to.
	DistributionLists(ctx context.Context) ([]DistributionList, error)
	// DistributionList reads one, by its address, the account's place in it included.
	DistributionList(ctx context.Context, address string) (*DistributionList, error)
	// ListMembers reads a page of its members' addresses, and says whether more remain.
	// ErrRefused: the server does not show them to the account.
	ListMembers(ctx context.Context, address string, offset, limit int) ([]string, bool, error)
	// Subscribe asks to join (or, join false, to leave) and says what became of it: Subscribed,
	// Unsubscribed or AwaitingApproval. ErrRefused: the list's policy refuses it.
	Subscribe(ctx context.Context, address string, join bool) (string, error)
	// ChangeMembers adds and removes members, for an owner. ErrRefused: the account is not one.
	ChangeMembers(ctx context.Context, address string, add, remove []string) error
}

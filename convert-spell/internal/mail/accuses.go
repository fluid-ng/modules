// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "context"

// ReceiptPolicy is what the account does with read receipts, as Classic reads it:
// zimbraFeatureReadReceiptsEnabled, zimbraPrefMailSendReadReceipts, zimbraPrefMailRequestReadReceipts.
type ReceiptPolicy struct {
	Enabled bool   // the feature is open to the account
	Send    string // ReceiptsNever, ReceiptsAsk or ReceiptsAlways
	Request bool   // a new message asks for one, unless unticked
}

// The values of zimbraPrefMailSendReadReceipts.
const (
	ReceiptsNever  = "never"
	ReceiptsAsk    = "prompt"
	ReceiptsAlways = "always"
)

// ReadReceipts answers the senders who ask for a read receipt. The server sends nothing by itself:
// SendDeliveryReport checks neither the feature nor the preference, the client does.
type ReadReceipts interface {
	ReceiptPolicy(ctx context.Context) (ReceiptPolicy, error)
	// WriteReceiptPolicy writes the two preferences; Enabled is the server's.
	WriteReceiptPolicy(ctx context.Context, p ReceiptPolicy) error
	// SendReceipt sends the receipt of a message, and marks it done.
	SendReceipt(ctx context.Context, msg string) error
	// DeclineReceipt marks it done without sending anything: it will not be asked again.
	DeclineReceipt(ctx context.Context, msg string) error
}

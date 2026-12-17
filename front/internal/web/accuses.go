// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Read receipts. Nothing goes without a gesture, or a preference of the account that says so, and
// the reading pane always says what went and where. The decision is made again on the server when
// the receipt is asked for: the page may be older than the message, or than the preference.

// What the reading pane does about a receipt (mail.Message.Receipt).
const (
	receiptAsk  = "demander" // a banner: send it, or not
	receiptAuto = "envoyer"  // the preference sends it: the pane says so as it goes
)

// receiptFor decides for a message on display.
func receiptFor(p mail.ReceiptPolicy, m mail.Message) string {
	if !p.Enabled || p.Send == mail.ReceiptsNever || !receiptPending(m) {
		return ""
	}
	// From junk, a receipt would tell the sender that the address is read: nothing, not even asked.
	if m.FolderID == mail.FolderSpam {
		return ""
	}
	// Sent by itself only to the author: a receipt asked elsewhere is a way to learn who reads,
	// and is asked even so (RFC 8098, 6.1).
	if p.Send == mail.ReceiptsAlways && receiptToAuthor(m) {
		return receiptAuto
	}
	return receiptAsk
}

// receiptPending: the message asks for a receipt not yet sent nor declined, and is open on display.
func receiptPending(m mail.Message) bool {
	return len(m.ReceiptTo) > 0 && !m.ReceiptDone && !m.FromMe && !m.Draft && m.Charge
}

func receiptToAuthor(m mail.Message) bool {
	return !slices.ContainsFunc(m.ReceiptTo, func(a mail.Address) bool { return !strings.EqualFold(a.Email, m.Email) })
}

// markReceipts says, for each message of the list, what the reading pane does about its receipt.
// The preference is read only when one of them asks.
func (s *Server) markReceipts(ctx context.Context, l []mail.Message) {
	if !slices.ContainsFunc(l, receiptPending) {
		return
	}
	policy, err := s.store.ReceiptPolicy(ctx)
	if err != nil {
		s.log.Warn("read receipt preferences", "err", err)
		return // nothing is offered, nothing goes
	}
	for i := range l {
		l[i].Receipt = receiptFor(policy, l[i])
	}
}

// ReceiptAddresses names where the receipt goes.
func (v MessageView) ReceiptAddresses() string {
	l := make([]string, len(v.ReceiptTo))
	for i, a := range v.ReceiptTo {
		l[i] = a.Email
	}
	return strings.Join(l, ", ")
}

// ReceiptElsewhere is the same, when it is not the author's own address.
func (v MessageView) ReceiptElsewhere() string {
	if receiptToAuthor(v.Message) {
		return ""
	}
	return v.ReceiptAddresses()
}

// receipt sends the receipt of a message, or declines it. auto: the reading pane sends it as the
// preference says, which the server checks again.
func (s *Server) receipt(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	op, auto := r.PostFormValue("op"), r.PostFormValue("auto") == "1"
	if op != "envoyer" && op != "ignorer" {
		http.Error(w, lang(r).T("Unknown action."), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	m, err := s.store.Message(ctx, r.PathValue("msg"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	policy, err := s.store.ReceiptPolicy(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	decision := receiptFor(policy, *m)
	allowed := decision == receiptAsk || decision == receiptAuto
	if auto {
		allowed = decision == receiptAuto && op == "envoyer"
	}
	if !allowed {
		// Already done, or no longer allowed: the banner goes, nothing is sent.
		w.WriteHeader(http.StatusOK)
		return
	}
	if op == "ignorer" {
		err = s.store.DeclineReceipt(ctx, m.ID)
	} else {
		err = s.store.SendReceipt(ctx, m.ID)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.log.Info("read receipt", "message", m.ID, "sent", op == "envoyer", "automatic", auto)
	if op == "envoyer" {
		s.render(w, r, "accuse-envoye", MessageView{Message: *m})
	}
}

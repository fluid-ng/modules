// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestReceiptPolicy(t *testing.T) {
	answer := func(feature, send, request string) map[string]any {
		return map[string]any{"attrs": map[string]any{"_attrs": map[string]any{"zimbraFeatureReadReceiptsEnabled": feature}},
			"prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefMailSendReadReceipts": send, "zimbraPrefMailRequestReadReceipts": request}}}
	}
	s, f := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(answer("TRUE", "prompt", "TRUE"))})
	p, err := s.ReceiptPolicy(ctxSession)
	if err != nil || p != (mail.ReceiptPolicy{Enabled: true, Send: mail.ReceiptsAsk, Request: true}) {
		t.Fatalf("%+v %v", p, err)
	}
	if f.last("GetInfo").Body["sections"] != "attrs,prefs" {
		t.Error("sections")
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(answer("FALSE", "", "FALSE"))})
	if p, _ = s.ReceiptPolicy(ctxSession); p != (mail.ReceiptPolicy{Send: mail.ReceiptsNever}) {
		t.Errorf("absente : %+v", p)
	}
}

func TestReceiptWrites(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{}), "SendDeliveryReport": fixed(map[string]any{}),
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "42", "f": "fa"}}}), "MsgAction": fixed(map[string]any{})})
	if err := s.WriteReceiptPolicy(ctxSession, mail.ReceiptPolicy{Send: mail.ReceiptsAlways, Request: true}); err != nil {
		t.Fatal(err)
	}
	attrs, _ := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)
	if attrs["zimbraPrefMailSendReadReceipts"] != "always" || attrs["zimbraPrefMailRequestReadReceipts"] != "TRUE" {
		t.Errorf("%v", attrs)
	}
	if err := s.WriteReceiptPolicy(ctxSession, mail.ReceiptPolicy{Send: "parfois"}); err == nil {
		t.Error("valeur inconnue écrite")
	}
	if err := s.SendReceipt(ctxSession, "42"); err != nil || f.last("SendDeliveryReport").Body["mid"] != "42" {
		t.Errorf("%v %v", err, f.last("SendDeliveryReport").Body)
	}
	// Declining sets n on top of the flags read just before, and nothing else.
	if err := s.DeclineReceipt(ctxSession, "42"); err != nil {
		t.Fatal(err)
	}
	action, _ := f.last("MsgAction").Body["action"].(map[string]any)
	if action["op"] != "update" || action["id"] != "42" || action["f"] != "fan" || action["t"] != nil || action["tn"] != nil {
		t.Errorf("%v", action)
	}
}

// Already marked: no write at all.
func TestReceiptDeclinedOnce(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "42", "f": "n"}}})})
	if err := s.DeclineReceipt(ctxSession, "42"); err != nil {
		t.Fatal(err)
	}
	for _, n := range f.names() {
		if n == "MsgAction" {
			t.Error("écrit pour rien")
		}
	}
}

// GetMsg names the receipt address with t="n" (ToXML: EmailType.READ_RECEIPT), and the flags say
// who sent it and whether the receipt is done.
func TestMessageReadsTheReceipt(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "42", "l": "2", "f": "n",
		"e": []any{map[string]any{"t": "f", "a": "marc@exemple.fr", "p": "Marc"}, map[string]any{"t": "n", "a": "marc@exemple.fr", "p": "Marc"}}}}})})
	m, err := s.Message(ctxSession, "42")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.ReceiptTo) != 1 || m.ReceiptTo[0].Email != "marc@exemple.fr" || !m.ReceiptDone || m.FromMe {
		t.Errorf("%+v %v %v", m.ReceiptTo, m.ReceiptDone, m.FromMe)
	}
	if summary(msgZ{F: "s"}).FromMe != true || summary(msgZ{F: "s"}).ReceiptDone {
		t.Error("drapeau s")
	}
}

// A message that asks for receipts names the address it goes out from, or the account's own.
func TestComposeAsksForReceipt(t *testing.T) {
	receipts := func(r *mail.Compose) []map[string]any {
		var out []map[string]any
		for _, e := range messageZ(r)["e"].([]map[string]any) {
			if e["t"] == "n" {
				out = append(out, e)
			}
		}
		return out
	}
	r := &mail.Compose{Me: "c@exemple.fr", Receipt: true}
	if l := receipts(r); len(l) != 1 || l[0]["a"] != "c@exemple.fr" {
		t.Errorf("compte : %v", l)
	}
	r.From = &mail.Sender{Name: "Support", Email: "support@exemple.fr"}
	if l := receipts(r); len(l) != 1 || l[0]["a"] != "support@exemple.fr" || l[0]["p"] != "Support" {
		t.Errorf("persona : %v", l)
	}
	r.From.Delegate = true
	if l := receipts(r); len(l) != 1 || l[0]["a"] != "c@exemple.fr" {
		t.Errorf("pour le compte d'un autre : %v", l)
	}
	if l := receipts(&mail.Compose{Me: "c@exemple.fr"}); l != nil {
		t.Errorf("sans la demande : %v", l)
	}
	if l := receipts(&mail.Compose{Receipt: true}); l != nil {
		t.Errorf("sans adresse : %v", l)
	}
}

// A draft that carries autoSendTime says when the server sends it; a message that is not a draft
// does not, whatever it carries.
func TestMessageReadsTheScheduledSend(t *testing.T) {
	at := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	read := func(l, f string) *mail.Message {
		s, _ := mount(t, map[string]func(map[string]any) any{"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "42", "l": l, "f": f,
			"autoSendTime": at.UnixMilli()}}})})
		m, err := s.Message(ctxSession, "42")
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := read("6", "d"); !m.Scheduled.Equal(at) {
		t.Errorf("brouillon : %v", m.Scheduled)
	}
	if m := read("2", "s"); !m.Scheduled.IsZero() {
		t.Errorf("message reçu : %v", m.Scheduled)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Classic's « Transférer » of an appointment: the record offers it, the form takes addresses and
// a note, and the series goes, or the date alone when asked.
func TestForwardEvent(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	if _, card := get(t, h, "/ng/agenda/e/8?a=10", htmx); !strings.Contains(card, `hx-get="/ng/agenda/e/8/transferer?a=10"`) {
		t.Fatalf("fiche sans « Transférer » :\n%s", card)
	}
	_, form := get(t, h, "/ng/agenda/e/ev1/transferer?a=10&o=20261109T080000Z", htmx)
	if !strings.Contains(form, "Transférer l’invitation") || !strings.Contains(form, "« Point d’équipe », lundi 2 novembre 2026") || !strings.Contains(form, `name="o" value="20261109T080000Z"`) || !strings.Contains(form, "Seulement cette date") {
		t.Fatalf("formulaire :\n%s", form)
	}
	if _, form = get(t, h, "/ng/agenda/e/8/transferer?a=10", htmx); strings.Contains(form, "Seulement cette date") {
		t.Error("un événement seul n'a pas de date à part")
	}
	res, body := sendForm(t, h, "/ng/agenda/e/ev1/transferer", url.Values{"a": {"10"}, "o": {"20261109T080000Z"}, "portee": {"date"},
		"destinataires": {"Sarah Benali <sarah.benali@exemple.fr>\nmarc.lefevre@exemple.fr, Sarah <SARAH.benali@exemple.fr>\ncamille.bernard@exemple.fr"}, "note": {"  Pour info.  "}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "L’invitation à « Point d’équipe », pour cette date seulement, est partie vers Sarah Benali, marc.lefevre@exemple.fr.") {
		t.Fatalf("transfert : %d\n%s", res.StatusCode, body)
	}
	want := []demo.Forwarded{{ID: "ev1", Occurrence: "20261109T080000Z", To: []mail.Address{{Name: "Sarah Benali", Email: "sarah.benali@exemple.fr"}, {Email: "marc.lefevre@exemple.fr"}}, Note: "Pour info."}}
	if got := account.ForwardedEvents(); !slices.EqualFunc(got, want, func(a, b demo.Forwarded) bool {
		return a.ID == b.ID && a.Occurrence == b.Occurrence && slices.Equal(a.To, b.To) && a.Note == b.Note
	}) {
		t.Errorf("transmis : %+v", got)
	}
	if res, _ = sendForm(t, h, "/ng/agenda/e/ev1/transferer", url.Values{"a": {"10"}, "o": {"20261109T080000Z"}, "destinataires": {"marc.lefevre@exemple.fr"}}); res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode)
	}
	if got := account.ForwardedEvents(); len(got) != 2 || got[1].Occurrence != "" {
		t.Errorf("sans « Seulement cette date », la série part : %+v", got)
	}
	if _, body = sendForm(t, h, "/ng/agenda/e/8/transferer", url.Values{"a": {"10"}, "portee": {"date"}, "destinataires": {"marc.lefevre@exemple.fr"}}); strings.Contains(body, "pour cette date seulement") {
		t.Error("sans date, « Seulement cette date » ne vaut rien")
	}
	for typed, want := range map[string]string{"": "Donnez au moins une adresse", "camille.bernard@exemple.fr": "Donnez au moins une adresse", "marc,lefevre": "Cette adresse n’est pas valide : marc"} {
		res, body = sendForm(t, h, "/ng/agenda/e/8/transferer", url.Values{"a": {"10"}, "destinataires": {typed}, "note": {"garde"}})
		if res.StatusCode != http.StatusOK || !strings.Contains(body, want) || !strings.Contains(body, ">garde</textarea>") {
			t.Errorf("%q : %d", typed, res.StatusCode)
		}
	}
	if len(account.ForwardedEvents()) != 3 {
		t.Error("un refus a transféré")
	}
	if res, _ = get(t, h, "/ng/agenda/e/inconnu/transferer", htmx); res.StatusCode != http.StatusNotFound {
		t.Errorf("inconnu : %d", res.StatusCode)
	}
}

// Without the group calendar, as Classic: nothing to forward, and a forward is refused.
func TestForwardEventNotOffered(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	s, err := New(noGroupCalendar{account}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	if _, card := get(t, h, "/ng/agenda/e/8?a=10", map[string]string{"HX-Request": "true"}); strings.Contains(card, "/transferer") {
		t.Error("« Transférer » offert sans agenda de groupe")
	}
	if res, _ := get(t, h, "/ng/agenda/e/8/transferer?a=10", nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("formulaire : %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/agenda/e/8/transferer", url.Values{"a": {"10"}, "destinataires": {"marc.lefevre@exemple.fr"}}); res.StatusCode != http.StatusForbidden || len(account.ForwardedEvents()) != 0 {
		t.Errorf("transfert : %d", res.StatusCode)
	}
}

// What Classic's isForwardable leaves out: a calendar unknown, read only or trashed, an event
// cancelled.
func TestForwardOffered(t *testing.T) {
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	own, e := mail.Folder{ID: "10"}, mail.Event{ID: "8"}
	for _, c := range []struct {
		f     mail.Folder
		known bool
		e     mail.Event
		want  bool
	}{
		{own, true, e, true},
		{mail.Folder{ID: "300", Share: true, Rights: "rwidx"}, true, e, true},
		{own, false, e, false},
		{mail.Folder{ID: "300", Share: true, Rights: "r"}, true, e, false},
		{mail.Folder{ID: "300", Trash: true}, true, e, false},
		{own, true, mail.Event{ID: "8", Cancelled: true}, false},
	} {
		if got := s.forwardOffered(t.Context(), c.f, c.known, c.e); got != c.want {
			t.Errorf("%+v %v %+v : %v", c.f, c.known, c.e, got)
		}
	}
}

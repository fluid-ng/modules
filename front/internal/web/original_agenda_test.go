// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// sharedCalendar is an account whose calendar 10 comes from a share, with those rights.
type sharedCalendar struct {
	*demo.Store
	rights string
}

func (s sharedCalendar) Calendars(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.Calendars(ctx)
	for i := range l {
		if l[i].ID == "10" {
			l[i].Share, l[i].Rights, l[i].Owner = true, s.rights, "autre@exemple.fr"
		}
	}
	return l, err
}

// privateTask is an account whose task t2 is private.
type privateTask struct{ sharedList }

func (s privateTask) Task(ctx context.Context, id string) (*mail.Task, error) {
	t, err := s.sharedList.Task(ctx, id)
	if err == nil && id == "t2" {
		t.Private = true
	}
	return t, err
}

// An event's record prints it alone, the date asked for, and shows its invitation raw, as Classic's
// « Imprimer » and « Afficher l'original » on an appointment.
func TestEventPrintAndOriginal(t *testing.T) {
	_, h := serverAccount(t)
	hx := map[string]string{"HX-Request": "true"}
	// The date of the series, as the grid opens it: its start and end (s, f), its occurrence (o).
	date := "a=10&o=20261109T080000Z&s=1794211200000&f=1794214800000"
	_, card := get(t, h, "/ng/agenda/e/ev1?"+date, hx)
	if !strings.Contains(card, `<a class="btn" href="/ng/agenda/e/ev1/imprimer?`+strings.ReplaceAll(date, "&", "&amp;")+`" target="_blank" rel="noopener" title="Imprimer cet événement">`) ||
		!strings.Contains(card, `<a class="lien-fin" href="/ng/agenda/e/ev1/original?o=20261109T080000Z" target="_blank" rel="noopener"`) {
		t.Errorf("la fiche : imprimer, voir l'original : %.5000s", card)
	}
	res, page := get(t, h, "/ng/agenda/e/ev1/imprimer?"+date, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(page, "<title>Point d’équipe — impression</title>") || !strings.Contains(page, ` data-auto="1"`) ||
		!strings.Contains(page, "Lundi 9 novembre 2026, de 08:00 à 09:00 · Chaque semaine") || !strings.Contains(page, "Salle Monet") || !strings.Contains(page, "Claire Martin") ||
		!strings.Contains(page, "Tour de table, puis planning de la semaine.") || !strings.Contains(page, "imprimer.js") {
		t.Errorf("impression : %d %.3000s", res.StatusCode, page)
	}
	if _, page := get(t, h, "/ng/agenda/e/ev1/imprimer?a=10&auto=0", nil); strings.Contains(page, "data-auto") {
		t.Error("auto=0 : la page seule")
	}
	res, raw := get(t, h, "/ng/agenda/e/ev1/original", nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/plain; charset=utf-8" || res.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(raw, "BEGIN:VEVENT") || !strings.Contains(raw, "SUMMARY:Point d’équipe") {
		t.Errorf("original : %d %v %.300s", res.StatusCode, res.Header, raw)
	}
	if res, _ := get(t, h, "/ng/agenda/e/inconnu/original", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("inconnu : %d", res.StatusCode)
	}
	if res, _ := get(t, h, "/ng/agenda/e/inconnu/imprimer", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("inconnu à imprimer : %d", res.StatusCode)
	}
}

// A private event in a share whose owner keeps the private items: neither offered nor served raw;
// with the right p, as anywhere else.
func TestEventOriginalPrivate(t *testing.T) {
	hx := map[string]string{"HX-Request": "true"}
	// In the account's own calendar, private or not, it is the account's.
	_, own := serverAccount(t)
	if _, card := get(t, own, "/ng/agenda/e/ev6?a=10", hx); !strings.Contains(card, "/ng/agenda/e/ev6/original") {
		t.Error("privé, dans son propre agenda : offert")
	}
	if res, _ := get(t, own, "/ng/agenda/e/ev6/original", nil); res.StatusCode != http.StatusOK {
		t.Errorf("privé, dans son propre agenda : %d", res.StatusCode)
	}
	h := serverWith(t, sharedCalendar{serverStore(t), "r"})
	if _, card := get(t, h, "/ng/agenda/e/ev6?a=10", hx); !strings.Contains(card, "Dentiste") || strings.Contains(card, "/original") {
		t.Error("privé, sans le droit p : pas d'original offert")
	}
	if res, body := get(t, h, "/ng/agenda/e/ev6/original", hx); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "privé") {
		t.Errorf("privé, sans le droit p : %d %q", res.StatusCode, body)
	}
	if res, _ := get(t, h, "/ng/agenda/e/ev2/original", nil); res.StatusCode != http.StatusOK {
		t.Errorf("non privé dans le partage : %d", res.StatusCode)
	}
	withP := serverWith(t, sharedCalendar{serverStore(t), "rp"})
	if res, _ := get(t, withP, "/ng/agenda/e/ev6/original", nil); res.StatusCode != http.StatusOK {
		t.Errorf("avec le droit p : %d", res.StatusCode)
	}
	if _, card := get(t, serverWith(t, sharedCalendar{serverStore(t), "rp"}), "/ng/agenda/e/ev6?a=10", hx); !strings.Contains(card, "/ng/agenda/e/ev6/original") {
		t.Error("avec le droit p : offert")
	}
}

// A task's record shows it raw, as Classic's « Afficher l'original » in the tasks; a private one
// of a share whose owner keeps the private items, no.
func TestTaskOriginal(t *testing.T) {
	_, h := serverAccount(t)
	if _, page := get(t, h, "/ng/taches/l/15/t/t2", nil); !strings.Contains(page, `<a class="lien-fin" href="/ng/taches/l/15/t/t2/original" target="_blank" rel="noopener"`) {
		t.Error("la fiche offre l'original")
	}
	res, raw := get(t, h, "/ng/taches/l/15/t/t2/original", nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/plain; charset=utf-8" || res.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		!strings.Contains(raw, "BEGIN:VTODO") || !strings.Contains(raw, "SUMMARY:Rappeler Claire pour le contrat") {
		t.Errorf("original : %d %v %.300s", res.StatusCode, res.Header, raw)
	}
	if res, _ := get(t, h, "/ng/taches/l/15/t/inconnue/original", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("inconnue : %d", res.StatusCode)
	}
	shared := serverWith(t, privateTask{sharedList{serverStore(t), "r"}})
	if _, page := get(t, shared, "/ng/taches/l/15/t/t2", nil); !strings.Contains(page, "Rappeler Claire") || strings.Contains(page, "/original") {
		t.Error("privée, sans le droit p : pas d'original offert")
	}
	if res, _ := get(t, shared, "/ng/taches/l/15/t/t2/original", nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("privée, sans le droit p : %d", res.StatusCode)
	}
	if res, _ := get(t, shared, "/ng/taches/l/15/t/t3/original", nil); res.StatusCode != http.StatusOK {
		t.Errorf("non privée dans le partage : %d", res.StatusCode)
	}
	if res, _ := get(t, serverWith(t, privateTask{sharedList{serverStore(t), "rp"}}), "/ng/taches/l/15/t/t2/original", nil); res.StatusCode != http.StatusOK {
		t.Errorf("avec le droit p : %d", res.StatusCode)
	}
}

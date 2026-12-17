// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// savedSend notes when a draft is to leave.
type savedSend struct {
	*demo.Store
	send *time.Time
}

func (s savedSend) Save(ctx context.Context, r *mail.Compose) (string, error) {
	*s.send = r.Send
	return s.Store.Save(ctx, r)
}

// rowOfList is the row of a conversation in a list page.
func rowOfList(page, id string) string {
	_, row, _ := strings.Cut(page, `<input class="coche" type="checkbox" value="`+id+`"`)
	row, _, _ = strings.Cut(row, "</li>")
	return row
}

// The account in Tokyo, the front's server in UTC: mails, files and typed dates follow the
// account, as in Classic.
func TestDatesInAccountZone(t *testing.T) {
	var send time.Time
	account, h, clock := tasksAtTime(t, func(s *demo.Store) mail.Store { return savedSend{s, &send} })
	tokyo, _ := time.LoadLocation("Asia/Tokyo")
	if err := account.WriteTimezone(t.Context(), "Asia/Tokyo"); err != nil {
		t.Fatal(err)
	}
	// « Facture d’octobre à valider » came at 09:15 UTC: 18:15 in Tokyo.
	_, list := get(t, h, "/ng/d/2", nil)
	if row := rowOfList(list, "2"); !strings.Contains(row, "Facture d’octobre à valider") || !strings.Contains(row, `<span class="date">18:15</span>`) {
		t.Errorf("liste : %s", row)
	}
	_, card := get(t, h, "/ng/d/2/m/2", map[string]string{"HX-Request": "true"})
	if !strings.Contains(card, `datetime="2026-11-04T18:15"`) || !strings.Contains(card, "Aujourd’hui, 18:15") {
		t.Errorf("lecture : %.2000s", card)
	}
	// An invitation in a mail: « Réunion de rentrée », 10:00 UTC, is at 19:00 in Tokyo.
	_, invitation := get(t, h, "/ng/d/2/m/8", nil)
	if _, card, _ := strings.Cut(invitation, `class="invitation"`); !strings.Contains(card[:min(len(card), 1500)], "19:00") {
		t.Errorf("invitation : %.1500s", card)
	}
	// Replied to where it still shows, in the trash, the card comes back at Tokyo's hour too.
	sendScript(t, h, "/ng/d/2/m/8/msg/8/invitation", "/ng/d/2/m/8", url.Values{"verbe": {"ACCEPT"}})
	if _, again := sendScript(t, h, "/ng/d/3/m/8/msg/8/invitation", "/ng/d/3/m/8", url.Values{"verbe": {"DECLINE"}}); !strings.Contains(again, "19:00") {
		t.Errorf("carte après réponse : %.800s", again)
	}
	// At 15:30 UTC, it is already tomorrow in Tokyo: the mail of 09:15 UTC is yesterday's there.
	*clock = time.Date(2026, 11, 4, 15, 30, 0, 0, time.UTC)
	if _, list = get(t, h, "/ng/d/2", nil); !strings.Contains(rowOfList(list, "2"), `<span class="date">Hier</span>`) {
		t.Error("le jour du compte n'est pas suivi")
	}
	// A send at 08:00 is 08:00 in Tokyo.
	if res, body := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"objet": {"Programmé"}, "format": {"html"}, "corps": {"<p>x</p>"}, "quand": {"2026-11-06T08:00"}}); res.StatusCode != http.StatusOK ||
		!send.Equal(time.Date(2026, 11, 6, 8, 0, 0, 0, tokyo)) || !strings.Contains(body, `"heure":"00:30"`) {
		t.Errorf("envoi programmé : %d %v %s", res.StatusCode, send, body)
	}
	// The days of an absence are Tokyo's, and shown back as typed.
	if res, _ := settingsPost(t, h, "absence", url.Values{"active": {"1"}, "message": {"Absent"}, "du": {"2026-12-24"}, "au": {"2026-12-26"}, "exterieur": {mail.OutsideSame}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("absence : %d", res.StatusCode)
	}
	if a, _ := account.Absence(t.Context()); !a.From.Equal(time.Date(2026, 12, 24, 0, 0, 0, 0, tokyo)) {
		t.Errorf("début : %v", a.From)
	}
	if _, page := get(t, h, "/ng/reglages/absence", nil); !strings.Contains(page, `value="2026-12-24"`) || !strings.Contains(page, `value="2026-12-26"`) {
		t.Error("les dates ne reviennent pas telles quelles")
	}
	// Read in UTC, as Zimbra gives them, they are still Tokyo's days.
	a, _ := account.Absence(t.Context())
	a.From = time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
	_ = account.WriteAbsence(t.Context(), a)
	if _, page := get(t, h, "/ng/reglages/absence", nil); !strings.Contains(page, `value="2026-12-28"`) {
		t.Error("une date lue en UTC n'est pas ramenée au jour du compte")
	}
}

// appsStore has an application password, as Zimbra gives it: in UTC, never used.
type appsStore struct{ *demo.Store }

func (appsStore) AppPasswords(context.Context) ([]mail.AppPassword, error) {
	return []mail.AppPassword{{Name: "Thunderbird", Created: time.Date(2026, 11, 4, 20, 0, 0, 0, time.UTC)}}, nil
}

// Each reader of dates gives them in the account's zone; a zero date stays zero.
func TestZonedStore(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	_ = account.WriteTimezone(t.Context(), "Asia/Tokyo")
	z := zonedStore{account}
	ctx := t.Context()
	check := func(what string, ts ...time.Time) {
		t.Helper()
		for _, x := range ts {
			if !x.IsZero() && x.Location().String() != "Asia/Tokyo" {
				t.Errorf("%s : %v", what, x)
			}
		}
	}
	l, _ := z.List(ctx, "2", mail.WithoutFilter, 0, 10)
	s, _ := z.Search(ctx, "facture", 10)
	th, _ := z.Thread(ctx, "2", "2")
	m, _ := z.Message(ctx, "2")
	if len(l) == 0 || len(s) == 0 || th == nil || len(th.Messages) == 0 || m == nil {
		t.Fatal("la démo ne rend rien")
	}
	check("liste", l[0].Date)
	check("recherche", s[0].Date)
	check("fil", th.Date, th.Messages[0].Date)
	check("message", m.Date)
	if a, err := z.AttachedMessage(ctx, "9", "2"); err != nil || a.Date.IsZero() {
		t.Errorf("message joint : %v %v", a, err)
	} else {
		check("message joint", a.Date)
	}
	files, _, _ := z.ListFiles(ctx, "16", mail.SortFiles(""), 0, 10)
	if len(files) == 0 {
		t.Fatal("pas de fichiers")
	}
	check("fichiers", files[0].Modified, files[0].Created)
	f, _ := z.File(ctx, files[0].ID)
	check("fichier", f.Modified, f.Created)
	named, _ := z.FileNamed(ctx, "16", files[0].Name)
	found, _ := z.SearchFiles(ctx, strings.Fields(files[0].Name)[0], 10)
	if named == nil || len(found) == 0 {
		t.Fatalf("fichier nommé %v, recherche %d", named, len(found))
	}
	check("fichier nommé", named.Modified, named.Created)
	check("recherche de fichiers", found[0].Modified)
	versions, _ := z.VersionsFile(ctx, files[0].ID)
	for _, v := range versions {
		check("versions", v.Date)
	}
	apps, _ := zonedStore{appsStore{account}}.AppPasswords(ctx)
	if len(apps) != 1 || apps[0].Created.Format("02/01/2006 15:04") != "05/11/2026 05:00" || !apps[0].LastUsed.IsZero() {
		t.Errorf("mots de passe d'application : %+v", apps)
	}
	var zero time.Time
	in(time.UTC, &zero)
	if !zero.IsZero() {
		t.Error("une date nulle prend un fuseau")
	}
	if z.Me() != account.Me() {
		t.Error("le compte de la démo se perd")
	}
}

// Today and yesterday are the account's: a mail's day is read where the mail's date is.
func TestWhenFollowsZone(t *testing.T) {
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	tokyo, _ := time.LoadLocation("Asia/Tokyo")
	paris, _ := time.LoadLocation("Europe/Paris")
	s.now = func() time.Time { return time.Date(2026, 11, 4, 23, 0, 0, 0, time.UTC) } // the 5th, 08:00 in Tokyo
	if got := s.when(french, time.Date(2026, 11, 4, 22, 0, 0, 0, time.UTC).In(tokyo)); got != "07:00" {
		t.Errorf("quand : %q", got)
	}
	if got := s.whenLong(french, time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC).In(tokyo)); got != "Hier, 18:00" {
		t.Errorf("quandLong : %q", got)
	}
	// The night the clocks go forward has 23 hours: the day before is still « Hier ».
	s.now = func() time.Time { return time.Date(2026, 3, 30, 12, 0, 0, 0, paris) }
	if got := s.whenLong(french, time.Date(2026, 3, 29, 10, 0, 0, 0, paris)); got != "Hier, 10:00" {
		t.Errorf("changement d'heure : %q", got)
	}
	if got := s.when(french, time.Date(2026, 3, 29, 10, 0, 0, 0, paris)); got != "Hier" {
		t.Errorf("changement d'heure, liste : %q", got)
	}
}

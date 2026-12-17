// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const planning = "/ng/d/2/m/1/msg/1/pj/"

// The buttons: an .ics to the agenda, a .vcf to the contacts, nothing for another attachment.
func TestImportPartOffered(t *testing.T) {
	_, h := serverAccount(t)
	_, page := get(t, h, "/ng/d/2/m/1", nil)
	for _, want := range []string{`data-import-pj="` + planning + `4/importer" aria-label="Ajouter à l’agenda"`,
		`data-import-pj="` + planning + `5/importer" aria-label="Ajouter aux contacts"`, `<dialog id="import-pj"`} {
		if !strings.Contains(page, want) {
			t.Errorf("manque %s", want)
		}
	}
	if strings.Contains(page, planning+"2/importer") || strings.Contains(page, planning+"3/importer") {
		t.Error("un tableur, un CSV : pas d'import")
	}
	for _, c := range []struct {
		a    mail.Attachment
		want string
	}{
		{mail.Attachment{Name: "x.ics", Type: "application/octet-stream"}, "agenda"},
		{mail.Attachment{Name: "invite", Type: "text/calendar; method=REQUEST"}, "agenda"},
		{mail.Attachment{Name: "x", Type: "application/ics"}, "agenda"},
		{mail.Attachment{Name: "Carte.VCF"}, "contacts"},
		{mail.Attachment{Name: "x.vcard"}, "contacts"},
		{mail.Attachment{Name: "x", Type: "text/x-vcard"}, "contacts"},
		{mail.Attachment{Name: "x", Type: "text/directory"}, "contacts"},
		{mail.Attachment{Name: "x.txt", Type: "text/plain"}, ""},
	} {
		if got := importKind(c.a); got != c.want {
			t.Errorf("%+v : %q", c.a, got)
		}
	}
}

// What the file holds, shown before anything is imported; then imported where chosen.
func TestImportPart(t *testing.T) {
	account, h := serverAccount(t)
	// An hour in UTC shows in the account's zone.
	if err := account.WriteTimezone(t.Context(), "Europe/Paris"); err != nil {
		t.Fatal(err)
	}
	res, body := get(t, h, planning+"4/importer", nil)
	for _, want := range []string{"Ajouter à l’agenda", "permanences-s46.ics", "2 événements",
		"<strong>Permanence, Ferme des Sources</strong> <span class=\"discret\">12/11/2026 08:00</span>",
		"<strong>Permanence, GAEC du Val d’Aube</strong> <span class=\"discret\">13/11/2026</span>",
		`hx-post="` + planning + `4/importer"`, `<option value="10">`} {
		if !strings.Contains(body, want) {
			t.Errorf("agenda : manque %s", want)
		}
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	res, body = get(t, h, planning+"5/importer", nil)
	for _, want := range []string{"Ajouter aux contacts", "2 fiches", "<strong>Paul Girard</strong> <span class=\"discret\">paul.girard@exemple.fr</span>",
		"<strong>Léa Morel</strong>", `<option value="7">Contacts</option>`, `<option value="13">`} {
		if !strings.Contains(body, want) {
			t.Errorf("contacts : manque %s", want)
		}
	}
	if strings.Contains(body, `value="gal"`) || strings.Contains(body, `value="3"`) {
		t.Error("ni l'annuaire ni la corbeille")
	}
	// Nothing imported by looking.
	if l, _ := account.ListContacts(t.Context(), "7", "Girard", 0, 10); len(l) != 0 {
		t.Fatal("l'aperçu n'importe rien")
	}
	res, body = sendForm(t, h, planning+"5/importer", url.Values{"cible": {"7"}})
	if l, _ := account.ListContacts(t.Context(), "7", "Girard", 0, 10); res.StatusCode != http.StatusOK || !strings.Contains(body, "Dans « Contacts » : 2 fiches ajoutées.") || len(l) != 1 {
		t.Errorf("import des fiches : %d %s %v", res.StatusCode, body, l)
	}
	res, body = sendForm(t, h, planning+"4/importer", url.Values{"cible": {"10"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Dans « Agenda » : 2 événements importés.") {
		t.Errorf("import des événements : %d %s", res.StatusCode, body)
	}
	for _, cible := range []string{"gal", "3", "", "999"} {
		if res, _ := sendForm(t, h, planning+"5/importer", url.Values{"cible": {cible}}); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("cible %q : %d", cible, res.StatusCode)
		}
	}
	for _, part := range []string{"2", "3", "9"} {
		if res, _ := get(t, h, planning+part+"/importer", nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("partie %s : %d", part, res.StatusCode)
		}
	}
	r := httptest.NewRequest(http.MethodPost, planning+"5/importer", strings.NewReader("cible=7"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-Front", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("sans jeton : %d", w.Code)
	}
}

// partBody is an account whose planning's .ics (part 4) or .vcf (part 5) holds what the test gives,
// under the type it gives.
type partBody struct {
	*demo.Store
	part, kind, body string
}

func (p partBody) AttachmentBlob(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	if part == p.part {
		return &mail.AttachmentBlob{Name: "piece", Type: p.kind, Body: io.NopCloser(strings.NewReader(p.body))}, nil
	}
	return p.Store.AttachmentBlob(ctx, msg, part)
}

// The bounds: what is read of the part, what is imported at once, what is listed.
func TestImportPartBounded(t *testing.T) {
	cards := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Fiche %d\r\nEMAIL:f%d@exemple.fr\r\nEND:VCARD\r\n", i, i)
		}
		return b.String()
	}
	for _, c := range []struct {
		part, kind, body string
		code             int
		want             string
	}{
		{"5", "text/vcard", cards(maxImportEntries + 1), http.StatusUnprocessableEntity, fmt.Sprintf("contient %d entrées : au-delà de %d", maxImportEntries+1, maxImportEntries)},
		{"5", "text/vcard", cards(maxImportEntries), http.StatusOK, fmt.Sprintf("… et %d de plus.", maxImportEntries-maxImportShown)},
		{"5", "text/vcard", cards(maxImportShown), http.StatusOK, "Fiche 49"},
		{"5", "text/vcard", strings.Repeat("x", maxPartImport+1), http.StatusUnprocessableEntity, "trop volumineuse"},
		{"5", "text/vcard", "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n", http.StatusUnprocessableEntity, "aucune carte vCard"},
		{"4", "text/calendar", "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n", http.StatusUnprocessableEntity, "aucun événement"},
		// Read in its own charset.
		{"5", "text/vcard; charset=iso-8859-1", "BEGIN:VCARD\r\nFN:L\xe9a\r\nEND:VCARD\r\n", http.StatusOK, "<strong>Léa</strong>"},
	} {
		h := serverWith(t, partBody{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), c.part, c.kind, c.body})
		res, body := get(t, h, planning+c.part+"/importer", nil)
		if res.StatusCode != c.code || !strings.Contains(body, c.want) {
			t.Errorf("%.20q… : %d, attendu %d et %q", c.body, res.StatusCode, c.code, c.want)
		}
		if c.code == http.StatusOK && strings.Contains(c.body, "Fiche") && (strings.Contains(body, fmt.Sprintf("Fiche %d<", maxImportShown)) || strings.Count(body, "<li>") != maxImportShown) {
			t.Errorf("%d listées", strings.Count(body, "<li>"))
		}
	}
	// Folded and escaped lines, a name from N, a card without an address.
	got := (&Server{}).entriesOf(t.Context(), "contacts", "BEGIN:VCARD\r\nN:Dupont;Jean;;;\r\nemail;type=work:jean.dup\r\n ont@exemple.fr\r\nEND:VCARD\r\nBEGIN:VCARD\r\nfn:A\\, B\r\nEND:VCARD\r\n")
	if !slices.Equal(got, []ImportEntry{{"Dupont Jean", "jean.dupont@exemple.fr"}, {"A, B", ""}}) {
		t.Errorf("%+v", got)
	}
}

// An event's start: in the account's zone when given in UTC, as written otherwise, a day alone.
func TestICSWhen(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	for v, want := range map[string]string{"20261112T070000Z": "12/11/2026 08:00", "20261112T090000": "12/11/2026 09:00", "20261113": "13/11/2026", "demain": "demain"} {
		if got := icsWhen(v, paris); got != want {
			t.Errorf("%s : %q", v, got)
		}
	}
}

// Only the account's own calendars take an attachment, never a share.
func TestImportPartOwnCalendars(t *testing.T) {
	account, h := serverAccount(t)
	if err := account.Mount(t.Context(), shareReceived(t, account, "/Calendar")); err != nil {
		t.Fatal(err)
	}
	cals, _ := account.Calendars(t.Context())
	i := slices.IndexFunc(cals, func(f mail.Folder) bool { return f.Link })
	if _, body := get(t, h, planning+"4/importer", nil); i < 0 || strings.Contains(body, `value="`+cals[i].ID+`"`) || !strings.Contains(body, `value="10"`) {
		t.Errorf("agendas proposés : %s", body)
	}
}

// nestedCard is an account whose attached messages carry a .vcf: part 2.5 of the message attached as
// part 2 of message 9, part 2.4.3 of the one it attaches in turn, and a third and a fourth below it. The parts keep their numbers in
// message 9, which is where they are read.
type nestedCard struct{ *demo.Store }

const nestedVCard = "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Clara Vidal\r\nEMAIL:clara.vidal@exemple.fr\r\nEND:VCARD\r\n"

func (n nestedCard) AttachedMessage(ctx context.Context, msg, part string) (*mail.Message, error) {
	switch part {
	case "2.4.5": // the third message attached on the way: a card, and a fourth message
		return &mail.Message{Attachments: []mail.Attachment{{Name: "clara.vcf", Type: "text/vcard", Part: "2.4.5.3"},
			{Name: "quatre.eml", Type: "message/rfc822", Part: "2.4.5.6"}}}, nil
	case "2.4.5.6": // the fourth: beyond what the reading shows
		return &mail.Message{Attachments: []mail.Attachment{{Name: "clara.vcf", Type: "text/vcard", Part: "2.4.5.6.2"}}}, nil
	}
	m, err := n.Store.AttachedMessage(ctx, msg, part)
	if err != nil {
		return nil, err
	}
	switch part {
	case "2":
		m.Attachments = append(slices.Clone(m.Attachments), mail.Attachment{Name: "clara.vcf", Type: "text/vcard", Part: "2.5"})
	case "2.4":
		m.Attachments = append(slices.Clone(m.Attachments), mail.Attachment{Name: "clara.vcf", Type: "text/vcard", Part: "2.4.3"},
			mail.Attachment{Name: "trois.eml", Type: "message/rfc822", Part: "2.4.5"})
	}
	return m, nil
}

func (n nestedCard) AttachmentBlob(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	if part == "2.5" || part == "2.4.3" || part == "2.4.5.3" || part == "2.4.5.6.2" {
		return &mail.AttachmentBlob{Name: "clara.vcf", Type: "text/vcard", Body: io.NopCloser(strings.NewReader(nestedVCard))}, nil
	}
	return n.Store.AttachmentBlob(ctx, msg, part)
}

// A .vcf inside a message attached to another is added to the contacts like one of the message
// itself; a part that no attached message holds stays unknown.
func TestImportPartOfAttachedMessage(t *testing.T) {
	h := serverWith(t, nestedCard{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))})
	for _, part := range []string{"2.5", "2.4.3", "2.4.5.3"} {
		res, body := get(t, h, "/ng/d/2/m/9/msg/9/pj/"+part+"/importer", nil)
		if res.StatusCode != http.StatusOK || !strings.Contains(body, "<strong>Clara Vidal</strong>") {
			t.Errorf("partie %s : %d %.200s", part, res.StatusCode, body)
		}
	}
	for _, part := range []string{"2.6", "2.4.9", "7.1", "2.4.5.6.2"} {
		if res, _ := get(t, h, "/ng/d/2/m/9/msg/9/pj/"+part+"/importer", nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("partie %s : %d", part, res.StatusCode)
		}
	}
}

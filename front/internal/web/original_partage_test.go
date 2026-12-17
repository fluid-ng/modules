// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

// ownerShare is the mailbox a share mounted here comes from.
const ownerShare = "7b9f2f7b-69bf-4b03-8744-3d6df5e84e26"

// The private event and task of that mailbox, and a public event, as the server names them through
// the share.
const (
	eventShare  = ownerShare + ":258-257"
	taskShare   = ownerShare + ":300-299"
	eventPublic = ownerShare + ":260-259"
)

// wordShare is in their content: it must never leave.
const wordShare = "mot-du-proprietaire"

// mountedShare is an account with a calendar (261) and a task list (262) of ownerShare mounted here,
// with those rights, holding a private event and a private task. As the server gives them through
// the share: identifiers owner:item, the record's folder owner:rid (ciFolder), never the mountpoint.
type mountedShare struct {
	*demo.Store
	rights string
}

func (s mountedShare) Calendars(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.Calendars(ctx)
	return append(l, mail.Folder{ID: "261", Name: "Agenda partagé", Short: "Agenda partagé", Share: true, Link: true, Owner: "proprietaire@exemple.fr",
		Rights: s.rights, View: "appointment", Remote: ownerShare + ":10"}), err
}

func (s mountedShare) ListsTasks(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.ListsTasks(ctx)
	return append(l, mail.Folder{ID: "262", Name: "Tâches partagées", Short: "Tâches partagées", Share: true, Link: true, Owner: "proprietaire@exemple.fr",
		Rights: s.rights, View: "task", Remote: ownerShare + ":15"}), err
}

// read is the invitation an event's address reads: the date's own when its occurrence names one.
func read(id, occurrence string) string {
	if _, x, ok := strings.Cut(occurrence, "|"); ok {
		return x
	}
	return id
}

// Event reads an invitation as the server's GetMsg does, a task's included: its folder (ciFolder)
// and its class.
func (s mountedShare) Event(ctx context.Context, id, occurrence string) (*mail.Event, error) {
	start := time.Date(2026, 11, 7, 13, 0, 0, 0, time.UTC)
	x := read(id, occurrence)
	if strings.HasPrefix(x, ownerShare+":7") && strings.HasSuffix(x, "-1") { // more public ones, for counting
		return &mail.Event{ID: id, Read: x, CalendarID: ownerShare + ":10", Start: start, End: start.Add(time.Hour)}, nil
	}
	switch x {
	case eventShare, eventPublic:
		return &mail.Event{ID: id, Read: x, CalendarID: ownerShare + ":10", Private: x == eventShare, Availability: "B", Start: start, End: start.Add(time.Hour)}, nil
	case taskShare:
		return &mail.Event{ID: id, Read: x, CalendarID: ownerShare + ":15", Private: true, Start: start, End: start}, nil
	}
	return s.Store.Event(ctx, id, occurrence)
}

func (s mountedShare) EventOriginal(ctx context.Context, id, occurrence string) (*mail.AttachmentBlob, error) {
	if read(id, occurrence) == eventShare {
		return &mail.AttachmentBlob{Name: "message.eml", Type: "message/rfc822", Body: io.NopCloser(strings.NewReader("DESCRIPTION:" + wordShare))}, nil
	}
	return s.Store.EventOriginal(ctx, id, occurrence)
}

func (s mountedShare) EventAttachment(ctx context.Context, id, occurrence, part string) (*mail.AttachmentBlob, error) {
	if read(id, occurrence) == eventShare {
		return &mail.AttachmentBlob{Name: "piece.txt", Type: "text/plain", Body: io.NopCloser(strings.NewReader(wordShare))}, nil
	}
	return s.Store.EventAttachment(ctx, id, occurrence, part)
}

func (s mountedShare) Task(ctx context.Context, id string) (*mail.Task, error) {
	if id != taskShare {
		return s.Store.Task(ctx, id)
	}
	return &mail.Task{ID: taskShare, ListID: ownerShare + ":15", Status: mail.StatusToDo, Priority: mail.PriorityNormal, Private: true}, nil
}

func (s mountedShare) TaskOriginal(ctx context.Context, id string) (*mail.AttachmentBlob, error) {
	if id == taskShare {
		return &mail.AttachmentBlob{Name: "message.eml", Type: "message/rfc822", Body: io.NopCloser(strings.NewReader("DESCRIPTION:" + wordShare))}, nil
	}
	return s.Store.TaskOriginal(ctx, id)
}

func (s mountedShare) TaskAttachment(ctx context.Context, id, part string) (*mail.AttachmentBlob, error) {
	if id == taskShare {
		return &mail.AttachmentBlob{Name: "piece.txt", Type: "text/plain", Body: io.NopCloser(strings.NewReader(wordShare))}, nil
	}
	return s.Store.TaskAttachment(ctx, id, part)
}

// The folder of an item is found by the item: the account's by its identifier, a share mounted here
// by its folder at the owner, as the record gives it (owner:rid) or bare. Never one of the
// account's own folders that happens to bear the owner's number.
func TestFolderOfItem(t *testing.T) {
	folders := []mail.Folder{{ID: "10", View: "appointment"}, {ID: "261", Share: true, Rights: "r", Remote: ownerShare + ":10"}}
	for _, c := range []struct {
		item, folder, want string
		known              bool
	}{
		{"258-257", "10", "10", true},
		{eventShare, ownerShare + ":10", "261", true},
		{eventShare, "10", "261", true},                                                 // bare: the owner's 10, not the account's
		{strings.ToUpper(eventShare), strings.ToUpper(ownerShare) + ":10", "261", true}, // the owner's identifier, either case
		{eventShare, ownerShare + ":11", "", false},                                     // a folder of the owner not mounted here
		{"0ec6b2a0-0000-4000-8000-000000000000:258-257", "10", "", false},               // another mailbox, its own 10
		{"258-257", ownerShare + ":10", "", false},                                      // the account's item: only its own folders
		{"258-257", "261", "261", true},
	} {
		f, known := folderOfItem(folders, c.item, c.folder)
		if known != c.known || f.ID != c.want {
			t.Errorf("%s dans %s : %q %v, attendu %q %v", c.item, c.folder, f.ID, known, c.want, c.known)
		}
	}
	for _, c := range []struct {
		item, folder  string
		private, want bool
	}{
		{eventShare, ownerShare + ":10", false, true},
		{eventShare, ownerShare + ":10", true, false},
		{eventShare, "10", true, false},
		{eventShare, ownerShare + ":11", true, false}, // not recognised, of another mailbox: refused
		{"258-257", "99", true, true},                 // not recognised, the account's own
		{"258-257", "10", true, true},
	} {
		if got := privateShown(folders, c.item, c.folder, c.private); got != c.want {
			t.Errorf("privé %v, %s dans %s : %v, attendu %v", c.private, c.item, c.folder, got, c.want)
		}
	}
	withP := []mail.Folder{{ID: "261", Share: true, Rights: "rp", Remote: ownerShare + ":10"}}
	if !privateShown(withP, eventShare, ownerShare+":10", true) {
		t.Error("avec le droit p : montré")
	}
}

// A private event of a share mounted here, whose owner keeps the private items, as the server gives
// it: neither its original, nor its files, nor a forward, whatever calendar the address names and
// whatever invitation its occurrence names. Its record is still shown, as the server gives it.
func TestPrivateEventOfShareMounted(t *testing.T) {
	hx := map[string]string{"HX-Request": "true"}
	ev := "/ng/agenda/e/" + url.PathEscape(eventShare)
	for _, rights := range []string{"r", "rwidx"} {
		h := serverWith(t, mountedShare{serverStore(t), rights})
		for _, a := range []string{"261", "10", ""} {
			res, card := get(t, h, ev+"?a="+a, hx)
			if res.StatusCode != http.StatusOK || strings.Contains(card, "/original") || strings.Contains(card, "/transferer") {
				t.Errorf("droits %s, a=%q : fiche %d, original ou transfert offert : %.3000s", rights, a, res.StatusCode, card)
			}
			if res, body := get(t, h, ev+"/transferer?a="+a, hx); res.StatusCode != http.StatusForbidden || strings.Contains(body, wordShare) {
				t.Errorf("droits %s, a=%q : transfert %d", rights, a, res.StatusCode)
			}
		}
		for _, path := range []string{"/original", "/pj/2", "/original?a=10", "/pj/1?a=10"} {
			if res, body := get(t, h, ev+path, nil); res.StatusCode != http.StatusForbidden || strings.Contains(body, wordShare) || !strings.Contains(body, "privé") {
				t.Errorf("droits %s, %s : %d %q", rights, path, res.StatusCode, body)
			}
		}
		// An event of the account's own, its occurrence naming the share's invitation: what is read is judged.
		o := url.QueryEscape("20261109T080000Z|" + eventShare)
		for _, path := range []string{"/original?o=" + o, "/pj/1?o=" + o} {
			if res, body := get(t, h, "/ng/agenda/e/ev2"+path, nil); res.StatusCode != http.StatusForbidden || strings.Contains(body, wordShare) {
				t.Errorf("droits %s, ev2%s : %d %q", rights, path, res.StatusCode, body)
			}
		}
		if res, _ := get(t, h, "/ng/agenda/e/ev2/transferer?a=10&o="+o, hx); res.StatusCode != http.StatusForbidden {
			t.Errorf("droits %s, transfert de ev2 lisant le partage : %d", rights, res.StatusCode)
		}
	}
	// With the right p, as anywhere else.
	h := serverWith(t, mountedShare{serverStore(t), "rwidxp"})
	if res, body := get(t, h, ev+"/original", nil); res.StatusCode != http.StatusOK || !strings.Contains(body, wordShare) {
		t.Errorf("avec le droit p : original %d", res.StatusCode)
	}
	if _, card := get(t, h, ev+"?a=261", hx); !strings.Contains(card, "/original") || !strings.Contains(card, "/transferer") {
		t.Errorf("avec le droit p, en écriture : original et transfert offerts : %.3000s", card)
	}
	// The account's own events keep theirs, private or not.
	if res, _ := get(t, h, "/ng/agenda/e/ev6/original", nil); res.StatusCode != http.StatusOK {
		t.Errorf("son propre événement privé : %d", res.StatusCode)
	}
}

// A private task of a share mounted here, as the server gives it: neither its original nor its
// files, whatever list the address names.
func TestPrivateTaskOfShareMounted(t *testing.T) {
	h := serverWith(t, mountedShare{serverStore(t), "r"})
	task := url.PathEscape(taskShare)
	for _, list := range []string{"262", mail.TaskList} {
		base := "/ng/taches/l/" + list + "/t/" + task
		if res, page := get(t, h, base, nil); res.StatusCode != http.StatusOK || strings.Contains(page, "/original") {
			t.Errorf("liste %s : fiche %d, original offert", list, res.StatusCode)
		}
		for _, path := range []string{"/original", "/pj/2"} {
			if res, body := get(t, h, base+path, nil); res.StatusCode != http.StatusForbidden || strings.Contains(body, wordShare) || !strings.Contains(body, "privée") {
				t.Errorf("liste %s, %s : %d %q", list, path, res.StatusCode, body)
			}
		}
	}
	withP := serverWith(t, mountedShare{serverStore(t), "rp"})
	if res, body := get(t, withP, "/ng/taches/l/262/t/"+task+"/original", nil); res.StatusCode != http.StatusOK || !strings.Contains(body, wordShare) {
		t.Errorf("avec le droit p : %d", res.StatusCode)
	}
}

// unreadFolders is mountedShare whose calendars and task lists do not read.
type unreadFolders struct{ mountedShare }

func (unreadFolders) Calendars(context.Context) ([]mail.Folder, error) {
	return nil, errors.New("panne")
}
func (unreadFolders) ListsTasks(context.Context) ([]mail.Folder, error) {
	return nil, errors.New("panne")
}

// The folders unread, a private item is refused, the account's own as well: nothing says whose it is.
func TestPrivateFoldersUnread(t *testing.T) {
	h := serverWith(t, unreadFolders{mountedShare{serverStore(t), "rp"}})
	for _, path := range []string{"/ng/agenda/e/" + url.PathEscape(eventShare) + "/original", "/ng/agenda/e/ev6/original",
		"/ng/taches/l/262/t/" + url.PathEscape(taskShare) + "/original"} {
		if res, body := get(t, h, path, nil); res.StatusCode != http.StatusForbidden || strings.Contains(body, wordShare) {
			t.Errorf("%s : %d", path, res.StatusCode)
		}
	}
	if res, _ := get(t, h, "/ng/agenda/e/ev2/original", nil); res.StatusCode != http.StatusOK {
		t.Errorf("non privé : %d", res.StatusCode)
	}
}

// What a form carries by its identifier: a part of a private invitation of the share, or that
// invitation whole, is judged as its original. A message, a public invitation, an invitation of the
// account's: carried.
func TestReuseOfPrivateShare(t *testing.T) {
	for _, c := range []struct {
		rights string
		ids    []string
		want   bool
	}{
		{"r", []string{"257", ownerShare + ":300", "", "ev1"}, true}, // messages, the record's own part, a demo event
		{"r", []string{eventPublic}, true},
		{"r", []string{"257", eventShare}, false},
		{"r", []string{taskShare}, false},
		{"rwidx", []string{eventShare}, false},
		{"r", []string{ownerShare + ":999-998"}, false}, // an invitation that does not read
		{"r", []string{"autre:258-257"}, false},         // a dash after any owner: judged, here unread
		{"r", []string{"proprietaire@exemple.fr:258-257"}, false},
		{"r", []string{"-257"}, false},
		{"r", []string{"258-"}, false},
		{"r", []string{"proprietaire@exemple.fr:257"}, true}, // no dash: a message's form
		{"rp", []string{eventShare, taskShare}, true},
	} {
		s, err := New(mountedShare{serverStore(t), c.rights}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		if got := s.reusesShown(httptest.NewRequest(http.MethodPost, "/ng/", nil), c.ids); got != c.want {
			t.Errorf("droits %s, %q : %v, attendu %v", c.rights, c.ids, got, c.want)
		}
	}
	// The folders unread, a private invitation is not carried, even with the right p.
	unread, err := New(unreadFolders{mountedShare{serverStore(t), "rp"}}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if unread.reusesShown(httptest.NewRequest(http.MethodPost, "/ng/", nil), []string{eventShare}) {
		t.Error("dossiers illisibles : porté")
	}
	h := serverWith(t, mountedShare{serverStore(t), "rwidx"})
	f := formEvent("Réemploi")
	f.Set("pj-choix", "1")
	f.Add("pj-mail", eventShare+"|2|plan.pdf")
	if res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", f); res.StatusCode != http.StatusOK || !strings.Contains(body, french.T(reusePrivate)) {
		t.Errorf("événement : %d %.300q", res.StatusCode, body)
	}
	task := url.Values{"titre": {"Réemploi"}, "statut": {mail.StatusToDo}, "priorite": {mail.PriorityNormal}, "liste": {mail.TaskList}, "pj-choix": {"1"},
		"pj-mail": {taskShare + "|2|plan.pdf"}}
	if _, body := sendScript(t, h, "/ng/taches/l/15", "/ng/taches/l/15", task); !strings.Contains(body, french.T(reusePrivate)) {
		t.Errorf("tâche : %.300q", body)
	}
	for _, field := range []url.Values{{"reprise": {"m=" + url.QueryEscape(eventShare) + "&p=2"}}, {"message": {eventShare}}, {"reprise": {"m=" + url.QueryEscape(taskShare) + "&p=2"}},
		{inlineField: {"m=" + url.QueryEscape(eventShare) + "&p=2&c=plan"}, "corps": {`<p>Bonjour</p><img src="cid:plan">`}},
		{"document": {eventShare}}, {"contact": {eventShare}}} {
		field.Set("a", "julien.roux@exemple.fr|Julien Roux")
		field.Set("objet", "Réemploi")
		if field.Get("corps") == "" {
			field.Set("corps", "<p>Bonjour</p>")
		}
		if res, body := sendForm(t, h, "/ng/redaction/envoyer", field); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, french.T(reusePrivate)) {
			t.Errorf("rédaction %v : %d %.300q", field, res.StatusCode, body)
		}
	}
}

// countedReads counts the invitations read.
type countedReads struct {
	mountedShare
	n *int
}

func (c countedReads) Event(ctx context.Context, id, occurrence string) (*mail.Event, error) {
	*c.n++
	return c.mountedShare.Event(ctx, id, occurrence)
}

// Each invitation a form names is read once, and ten at most: the eleventh is refused before it is
// read.
func TestReuseInvitationsBounded(t *testing.T) {
	n := 0
	s, err := New(countedReads{mountedShare{serverStore(t), "r"}, &n}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/ng/", nil)
	if !s.reusesShown(r, slices.Repeat([]string{eventPublic, "257"}, 50)) || n != 1 {
		t.Errorf("la même cinquante fois : lue %d fois", n)
	}
	var ids []string
	for i := range maxInvitationsCarried + 1 {
		ids = append(ids, fmt.Sprintf("%s:7%02d-1", ownerShare, i))
	}
	n = 0
	if !s.reusesShown(r, ids[:maxInvitationsCarried]) || n != maxInvitationsCarried {
		t.Errorf("dix : lues %d", n)
	}
	n = 0
	if s.reusesShown(r, ids) || n != maxInvitationsCarried {
		t.Errorf("onze : lues %d", n)
	}
}

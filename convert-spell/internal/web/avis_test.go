// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// arrivingStore gives, wait after wait, the arrivals and counts of a script, then holds.
type arrivingStore struct {
	*demo.Store
	waits     []mail.WaitState
	prefs     mail.NoticePrefs
	prefsRead int
}

func (s *arrivingStore) WaitForChange(ctx context.Context, state *mail.WaitState) (bool, error) {
	if len(s.waits) == 0 {
		<-ctx.Done()
		return false, ctx.Err()
	}
	w := s.waits[0]
	s.waits = s.waits[1:]
	state.Arrived, state.InboxUnread, state.InboxKnown = w.Arrived, w.InboxUnread, w.InboxKnown
	return true, nil
}

func (s *arrivingStore) NoticePrefs(context.Context) (mail.NoticePrefs, error) {
	s.prefsRead++
	return s.prefs, nil
}

// courrier reads the « courrier » events of a stream.
func courrier(t *testing.T, stream string) []newsView {
	t.Helper()
	var out []newsView
	for _, block := range strings.Split(stream, "\n\n") {
		if data, ok := strings.CutPrefix(block, "event: courrier\ndata: "); ok {
			var v newsView
			if err := json.Unmarshal([]byte(data), &v); err != nil {
				t.Fatalf("%s : %v", data, err)
			}
			out = append(out, v)
		} else if strings.Contains(block, "event: courrier") {
			t.Fatalf("événement mal formé : %q", block)
		}
	}
	return out
}

// The stream gives the inbox's unread count at once and when it moves, and the mail that came in,
// with what the account asked to be told: sender and subject, three at most, all counted. Another
// folder counts only when the account asks for every folder.
func TestEventsTellNewMail(t *testing.T) {
	five := []mail.Arrival{
		{ID: "1", Folder: "2", From: "Julien Roux", Subject: "Formation"}, {ID: "2", Folder: "17", From: "Projets", Subject: "Hors boîte"},
		{ID: "3", Folder: "2", From: "Claire Martin", Subject: "Planning"}, {ID: "4", Folder: "2", From: "Comptabilité", Subject: "Facture"},
		{ID: "5", Folder: "2", From: "Agenda", Subject: strings.Repeat("Très long objet ", 20)}, {ID: "6", Folder: "2", From: "Marc", Subject: "Contrat"}}
	store := &arrivingStore{Store: demo.New(time.Now()), prefs: mail.NoticePrefs{Desktop: true, Sound: true},
		waits: []mail.WaitState{
			{InboxUnread: 2, InboxKnown: true},                // read elsewhere: the count only
			{Arrived: five, InboxUnread: 7, InboxKnown: true}, // five in the inbox, one elsewhere
			{InboxUnread: 7, InboxKnown: true},                // nothing moved: nothing said
		}}
	got, _ := readEvents(t, store, 6)
	news := courrier(t, got)
	if len(news) != 3 || *news[0].Unread != 3 || *news[1].Unread != 2 || news[1].Total != 0 {
		t.Fatalf("%s", got)
	}
	n := news[2]
	if *n.Unread != 7 || n.Total != 5 || len(n.Arrivals) != 3 || !n.Desktop || n.Title || !n.Sound ||
		n.Arrivals[0] != (arrivalView{"Julien Roux", "Formation"}) || n.Arrivals[1].From != "Claire Martin" {
		t.Errorf("%+v", n)
	}
	if strings.Contains(got, "Hors boîte") || store.prefsRead != 1 {
		t.Errorf("un autre dossier est annoncé, ou les préférences relues : %d %s", store.prefsRead, got)
	}
	// Every folder, when the account asks for it; and a long subject is cut.
	store = &arrivingStore{Store: demo.New(time.Now()), prefs: mail.NoticePrefs{Title: true, AllFolders: true},
		waits: []mail.WaitState{{Arrived: five[1:2]}, {Arrived: five[4:5]}}}
	got, _ = readEvents(t, store, 6)
	news = courrier(t, got)
	if len(news) != 3 || news[1].Total != 1 || news[1].Arrivals[0].Subject != "Hors boîte" || !news[1].Title ||
		len([]rune(news[2].Arrivals[0].Subject)) != 100 || !strings.HasSuffix(news[2].Arrivals[0].Subject, "…") {
		t.Errorf("%s", got)
	}
}

// The settings offer the four preferences, and write them.
func TestNoticeSettings(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/reglages/general", nil)
	for _, want := range []string{`<form class="carte" id="avis" method="post" action="/ng/reglages/avis">`,
		`name="dossiers" value="reception" checked`, `name="bureau" value="1">`, `id="avis-autoriser" hidden`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	res, _ := sendForm(t, h, "/ng/reglages/avis", url.Values{"bureau": {"1"}, "son": {"1"}, "dossiers": {"tous"}})
	if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/reglages/general?ok=avis") {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	if p, _ := account.NoticePrefs(t.Context()); p != (mail.NoticePrefs{Desktop: true, Sound: true, AllFolders: true}) {
		t.Errorf("%+v", p)
	}
}

// In the demo, a message sent to oneself arrives in the inbox, unread, and the stream says so.
func TestDemoMailToSelfArrives(t *testing.T) {
	account, h := serverAccount(t)
	var state mail.WaitState
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan bool)
	go func() {
		changed, _ := account.WaitForChange(ctx, &state)
		done <- changed
	}()
	time.Sleep(50 * time.Millisecond) // the stream has started: what came before is not news
	before, _ := account.InboxUnread(t.Context())
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"camille.bernard@exemple.fr|Camille Bernard"}, "objet": {"Note à moi"},
		"format": {"html"}, "corps": {"<p>Penser au rapport</p>"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	if !<-done || len(state.Arrived) != 1 || state.Arrived[0].Subject != "Note à moi" || state.Arrived[0].Folder != "2" ||
		!state.InboxKnown || state.InboxUnread != before+1 {
		t.Errorf("%+v", state)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// sendStore keeps, in order, what is sent and acted on, and can fail the archiving.
type sendStore struct {
	*demo.Store
	calls     *[]string
	failActOn mail.Action
}

func (s sendStore) Send(ctx context.Context, c *mail.Compose) error {
	*s.calls = append(*s.calls, "send "+c.Origin)
	return s.Store.Send(ctx, c)
}

func (s sendStore) Act(ctx context.Context, id string, a mail.Action, target string) error {
	*s.calls = append(*s.calls, strings.TrimSpace(string(a)+" "+id+" "+target))
	if a == s.failActOn {
		return errors.New("panne")
	}
	return s.Store.Act(ctx, id, a, target)
}

func serverSend(t *testing.T, failActOn mail.Action) (*demo.Store, *[]string, http.Handler) {
	t.Helper()
	account, calls := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), &[]string{}
	s, err := New(sendStore{Store: account, calls: calls, failActOn: failActOn}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return account, calls, s.Handler()
}

// A reply or a forward of a message of the account offers « Envoyer et archiver » at the head of the
// ▾ menu, apart, with ⌘⇧↵; the main button stays Envoyer, unless the account chose otherwise, and
// then the menu offers Envoyer. A new message offers nothing of it.
func TestComposeOffersSendArchive(t *testing.T) {
	account, _, h := serverSend(t, "")
	in := map[string]string{"HX-Request": "true"}
	for _, u := range []string{"/ng/nouveau?type=r&m=33", "/ng/nouveau?type=f&m=2"} {
		_, body := get(t, h, u, in)
		menu := body[strings.Index(body, `id="r-menu"`):]
		if !strings.Contains(body, `data-archivable>`) || !strings.Contains(body, `<button class="envoyer" type="submit">Envoyer<kbd class="r-touche" hidden>⌘↵</kbd>`) ||
			!strings.HasPrefix(strings.TrimSpace(menu[strings.Index(menu, ">")+1:]), `<button type="button" data-envoyer="archiver"`) ||
			!strings.Contains(menu, `Envoyer et archiver<kbd class="r-touche" hidden>⌘⇧↵</kbd></button>`) || !strings.Contains(menu, `<hr class="menu-sep">`) {
			t.Errorf("%s : pas d'« Envoyer et archiver » en tête du menu", u)
		}
	}
	if _, body := get(t, h, "/ng/nouveau", in); strings.Contains(body, "data-archivable") || strings.Contains(body, "data-envoyer") || strings.Contains(body, "data-archiver") {
		t.Error("un nouveau message offre l'archivage")
	}
	if err := account.WriteArchiving(context.Background(), "", true); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/nouveau?type=r&m=33", in)
	if !strings.Contains(body, `<button class="envoyer" type="submit" data-archiver>Envoyer et archiver<kbd class="r-touche" hidden>⌘⇧↵</kbd>`) ||
		!strings.Contains(body, `<button type="button" data-envoyer="simple">Envoyer<kbd class="r-touche" hidden>⌘↵</kbd>`) {
		t.Error("bouton principal « Envoyer et archiver » absent")
	}
	if _, body = get(t, h, "/ng/nouveau", in); strings.Contains(body, "data-archiver") {
		t.Error("un nouveau message a « Envoyer et archiver » pour bouton principal")
	}
}

// The quick reply offers it too, beside Envoyer; the main one, accented, as the account chose.
func TestQuickReplyOffersSendArchive(t *testing.T) {
	account, _, h := serverSend(t, "")
	_, body := get(t, h, "/ng/d/2/m/3", nil)
	if !strings.Contains(body, `data-envoi="rapide" method="post" action="/ng/redaction/rapide" data-archivable>`) ||
		!strings.Contains(body, `<button class="btn" type="submit" data-archiver title="Envoyer, puis archiver la conversation">Envoyer et archiver</button><button class="btn btn-accent" type="submit">Envoyer</button>`) {
		t.Errorf("réponse rapide sans « Envoyer et archiver »")
	}
	if err := account.WriteArchiving(context.Background(), "", true); err != nil {
		t.Fatal(err)
	}
	if _, body = get(t, h, "/ng/d/2/m/3", nil); !strings.Contains(body, `<button class="btn" type="submit">Envoyer</button><button class="btn btn-accent" type="submit" data-archiver>Envoyer et archiver</button>`) {
		t.Errorf("réponse rapide : « Envoyer et archiver » pas en principal")
	}
}

// Sent and archived: the message leaves first, then its original's conversation is archived, as
// « Archiver » does; by message, the original alone. Nothing to archive, or an original of a share:
// refused before anything leaves. The archiving failing, the message is sent all the same, and the
// browser is told (X-Front-Archive).
func TestSendThenArchive(t *testing.T) {
	account, calls, h := serverSend(t, "")
	res, _ := sendForm(t, h, "/ng/redaction/rapide", url.Values{"m": {"33"}, "type": {"r"}, "texte": {"Merci."}, "archiver": {"1"}})
	if res.StatusCode != http.StatusNoContent || !slices.Equal(*calls, []string{"send 33", "archive 3"}) || res.Header.Get("X-Front-Archive") != "" {
		t.Errorf("réponse rapide : %d, %q", res.StatusCode, *calls)
	}
	if f, _ := account.Thread(context.Background(), "3", ""); f == nil || f.FolderID != "archive" {
		t.Errorf("conversation pas archivée : %+v", f)
	}
	*calls = nil
	form := url.Values{"a": {"compta@exemple.fr"}, "objet": {"Re: Facture"}, "texte": {"Vu."}, "format": {"texte"}, "origine": {"2"}, "rt": {"r"}, "archiver": {"1"}}
	if res, _ := sendForm(t, h, "/ng/redaction/envoyer", form); res.StatusCode != http.StatusNoContent || !slices.Equal(*calls, []string{"send 2", "archive 2"}) {
		t.Errorf("rédaction : %d, %q", res.StatusCode, *calls)
	}
	for _, c := range []struct {
		origin, rt string
		code       int
	}{{"", "", http.StatusBadRequest}, {"2", "", http.StatusBadRequest}, {"7b9f2f7b-69bf-4b03-8744-3d6df5e84e26:300", "r", http.StatusUnprocessableEntity}} {
		*calls = nil
		f := url.Values{"a": {"compta@exemple.fr"}, "objet": {"Vu"}, "texte": {"Vu."}, "format": {"texte"}, "origine": {c.origin}, "rt": {c.rt}, "archiver": {"1"}}
		if res, _ := sendForm(t, h, "/ng/redaction/envoyer", f); res.StatusCode != c.code || len(*calls) != 0 {
			t.Errorf("%q %q : %d, %q", c.origin, c.rt, res.StatusCode, *calls)
		}
	}
	// By message: the original alone.
	_, calls, h = serverSend(t, "")
	r := url.Values{"m": {"33"}, "type": {"r"}, "texte": {"Merci."}, "archiver": {"1"}}
	req, _ := http.NewRequest(http.MethodPost, "/ng/redaction/rapide", strings.NewReader(r.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", tokenTest)
	req.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	req.AddCookie(&http.Cookie{Name: cookieView, Value: "message"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent || !slices.Equal(*calls, []string{"send 33", "archive 33"}) {
		t.Errorf("par message : %d, %q", w.Code, *calls)
	}
	// The archiving fails: sent all the same, and said.
	_, calls, h = serverSend(t, mail.Archive)
	res, _ = sendForm(t, h, "/ng/redaction/rapide", url.Values{"m": {"33"}, "type": {"r"}, "texte": {"Merci."}, "archiver": {"1"}})
	if res.StatusCode != http.StatusNoContent || res.Header.Get("X-Front-Archive") != "echec" || !slices.Equal(*calls, []string{"send 33", "archive 3"}) {
		t.Errorf("archivage en panne : %d %q, %q", res.StatusCode, res.Header.Get("X-Front-Archive"), *calls)
	}
	// Without archiver, nothing archived.
	_, calls, h = serverSend(t, "")
	if res, _ := sendForm(t, h, "/ng/redaction/rapide", url.Values{"m": {"33"}, "type": {"r"}, "texte": {"Merci."}}); res.StatusCode != http.StatusNoContent || !slices.Equal(*calls, []string{"send 33"}) {
		t.Errorf("sans archiver : %q", *calls)
	}
}

// Réglages › Général › Archivage: the account's own mail folders only, the default first; the
// folder and the main button written to the account, the session's copy dropped; a folder that is
// not one to archive into is refused, nothing written. Chosen, « Archiver » files there, and the
// folder takes Archives' icon where it is; gone, the card says so.
func TestArchivingSetting(t *testing.T) {
	account, _, h := serverSend(t, "")
	ctx := context.Background()
	// A token of the browser that starts with « t- », as one drawn at random does once in 4096: the card carries it in its
	// form, and what the test keeps out of the card is a folder of the labels (value="t-<id>" in an option), not a token.
	_, page := get(t, h, "/ng/reglages/general", map[string]string{"Cookie": cookieCSRF + "=t-0123456789abcdef0123456789abcdef01234567"})
	if !strings.Contains(page, `value="t-0123456789abcdef`) {
		t.Fatalf("the page does not carry the token that starts with t-: the test below would prove nothing")
	}
	card := page[strings.Index(page, `id="archivage"`):]
	card = card[:strings.Index(card, "</form>")]
	if !strings.Contains(card, `<option value="">Archives (par défaut)</option>`) || !strings.Contains(card, `<option value="257">Projets</option>`) ||
		strings.Contains(card, `value="2"`) || strings.Contains(card, `value="3"`) || strings.Contains(card, `value="flag"`) || strings.Contains(card, `<option value="t-`) ||
		!strings.Contains(card, `name="bouton" value="envoyer" checked`) {
		t.Errorf("carte :\n%s", card)
	}
	save := func(folder, button string) *http.Response {
		res, _ := submit(t, h, http.MethodPost, "/ng/reglages/archivage", map[string]string{cookieCSRF: tokenTest, cookieFront: "1--e-"},
			url.Values{"csrf": {tokenTest}, "dossier": {folder}, "bouton": {button}}, nil)
		return res
	}
	for _, c := range [][2]string{{"257", "huit"}, {"2", "envoyer"}, {"3", "envoyer"}, {"flag", "envoyer"}, {"999", "envoyer"}, {"archive", "envoyer"}} {
		if res := save(c[0], c[1]); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%q : %d", c, res.StatusCode)
		}
	}
	if p, _ := account.FrontPrefs(ctx); !reflect.DeepEqual(p, mail.FrontPrefs{}) {
		t.Errorf("un choix refusé a écrit : %+v", p)
	}
	res := save("257", "archiver")
	if p, _ := account.FrontPrefs(ctx); res.StatusCode != http.StatusSeeOther || p.ArchiveFolder != "257" || !p.SendArchive || res.Header.Get("Location") != "/ng/reglages/general?ok=archivage" {
		t.Errorf("enregistré : %d %+v", res.StatusCode, p)
	}
	if c := cookieNamed(res, cookieFront); c == nil || c.MaxAge >= 0 {
		t.Errorf("copie de session gardée : %+v", c)
	}
	// Archived from the inbox, conversation 1 goes to Projets; Projets shows Archives' icon in its
	// place, and the system's Archives is gone from the column.
	sub := map[string]string{cookieCSRF: tokenTest, cookieFront: "1--a-257--"}
	if res, _ := submit(t, h, http.MethodPost, "/ng/d/2/m/1/action", sub, url.Values{"csrf": {tokenTest}, "op": {"archive"}}, map[string]string{"HX-Request": "true"}); res.StatusCode != http.StatusOK {
		t.Fatalf("archiver : %d", res.StatusCode)
	}
	if f, _ := account.Thread(ctx, "1", ""); f == nil || f.FolderID != "257" {
		t.Errorf("archivée ailleurs : %+v", f)
	}
	_, page = get(t, h, "/ng/d/2", map[string]string{"Cookie": "front_reglages=1--a-257--1-"})
	if !strings.Contains(page, `href="/ng/d/257" title="Projets" data-dossier="archive"`) || !strings.Contains(page, `href="/ng/d/archive" title="Archives" data-dossier="folder"`) {
		t.Errorf("colonne : Projets n'a pas pris la place d'Archives")
	}
	// The folder chosen is gone: the card says so, Archives serves again.
	if err := account.WriteArchiving(ctx, "999", false); err != nil {
		t.Fatal(err)
	}
	if _, page = get(t, h, "/ng/reglages/general", nil); !strings.Contains(page, "Le dossier choisi n’existe plus") {
		t.Errorf("dossier disparu non dit")
	}
}

// Who may be archived with the sending, which folders one may archive into, and what the quick
// reply offers: rules apart from any page.
func TestArchiveRules(t *testing.T) {
	owner := "7b9f2f7b-69bf-4b03-8744-3d6df5e84e26"
	for _, c := range []struct {
		origin, rt string
		want       bool
	}{{"33", "r", true}, {"33", "w", true}, {"33", "", false}, {"33", "n", false}, {"", "r", false}, {owner + ":300", "r", false}} {
		if got := archiveOffered(c.origin, c.rt); got != c.want {
			t.Errorf("%q %q : %v", c.origin, c.rt, got)
		}
	}
	l := []mail.Folder{
		{ID: "2", Icon: "inbox"}, {ID: "257", Icon: "folder"}, {ID: "300", Icon: "archive"}, {ID: "280", Icon: "folder", Trash: true},
		{ID: "261", Icon: "user", Share: true, Link: true}, {ID: "262", Icon: "folder", Share: true}, {ID: "t-5", Icon: "tag", IsTag: true},
		{ID: "270", Icon: "folder", View: "appointment"}, {ID: "archive", Icon: "archive"}, {ID: "flag", Icon: "flag"}, {ID: owner + ":2", Icon: "folder"},
	}
	var ids []string
	for _, f := range archiveTargets(l) {
		ids = append(ids, f.ID)
	}
	if !slices.Equal(ids, []string{"257", "300"}) {
		t.Errorf("dossiers offerts : %q", ids)
	}
	thread := func(last string) View {
		return View{Current: &mail.Thread{Messages: []mail.Message{{ID: "1"}, {ID: last}}}}
	}
	if !thread("33").QuickArchive() || thread(owner+":300").QuickArchive() || (View{}).QuickArchive() {
		t.Error("réponse rapide : archivage offert à tort")
	}
	// The session's copy: eight parts (the shortcuts' « 1 » or « 0 » before the folders), the seven of an earlier copy read again; six parts, a folder by its number, the small calendar « 1 » or « 0 », the
	// folders folded, else read again; the five parts of an earlier copy too.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	share := "b2a1c3d4-0000-4000-8000-00000000abcd:300"
	for v, want := range map[string]bool{"1--a-257-0--1-": true, "0-dessus-e--1--1-": true, "1--a-abc-0--1-": false, "1--x--0--1-": false, "1--e--0-vert-1-": true, "1--e--0-mauve-1-": false,
		"1--e--0--0-": true, "1--e--0--2-": false, "1--a-257-0--": false, "1--e--0-vert-": false,
		"1--a-257-0-": false, "1--a-0-": false,
		"1--a-257-0": false, "1--a-257": false, "0-dessus-e-": false, "1--a-257-2-": false, "1--e--0--1-257." + share: true, "1--e--0--1-257.x": false,
		"1--e--0--1-257..300": false} {
		r.Header.Set("Cookie", cookieFront+"="+v)
		if p, known := frontKept(r); known != want || (want && v == "1--a-257-0--1-" && !reflect.DeepEqual(p, mail.FrontPrefs{SendArchive: true, ArchiveFolder: "257"})) ||
			(want && v == "0-dessus-e--1--1-" && !reflect.DeepEqual(p, mail.FrontPrefs{QuickOff: true, QuickPlace: "dessus", MiniCalendar: true})) ||
			(want && v == "1--e--0-vert-1-" && p.Color != "vert") ||
			(want && v == "1--e--0--0-" && !p.NoKeys) ||
			(want && strings.HasSuffix(v, share) && !reflect.DeepEqual(p.Folded, []string{"257", share})) {
			t.Errorf("copie %q : %v %+v", v, known, p)
		}
	}
}

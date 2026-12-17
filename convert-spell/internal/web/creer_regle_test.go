// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
)

// editingSet is an account whose server announces document editing or not, or whose settings
// cannot be read; it counts the office documents asked of the server.
type editingSet struct {
	*demo.Store
	editing bool
	infoErr error
	created *int
}

func (s editingSet) Info(ctx context.Context) (mail.Info, error) {
	if s.infoErr != nil {
		return mail.Info{}, s.infoErr
	}
	i, err := s.Store.Info(ctx)
	i.EditingDocuments = s.editing
	return i, err
}

func (s editingSet) CreateDocument(ctx context.Context, folder, name, kind string) (string, error) {
	*s.created++
	return s.Store.CreateDocument(ctx, folder, name, kind)
}

// serverEditing is a front on st, with Document Server set up or not.
func serverEditing(t *testing.T, st mail.Store, documentServer bool) http.Handler {
	t.Helper()
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if documentServer {
		o, err := office.New(office.Config{PublicURL: "https://ds.exemple.test", FrontURL: "http://front.test/ng", Secret: testOfficeSecret,
			SealKey: []byte("fedcba9876543210fedcba9876543210")})
		if err != nil {
			t.Fatal(err)
		}
		s.UseOffice(o, nil, "")
	}
	return s.Handler()
}

var officeKinds = []string{mail.KindText, mail.KindSpreadsheet, mail.KindPresentation}

// The route that creates a document follows the « Nouveau » menu, by one rule: an office kind where
// Document Server is set up for the front, refused elsewhere (422, nothing asked of the server); a
// text and a Markdown file everywhere. The account's settings play no part: editing announced by
// the server or not, readable or not.
func TestCreateFollowsMenu(t *testing.T) {
	down := errors.New("injoignable")
	for _, c := range []struct {
		documentServer, editing bool
		infoErr                 error
	}{{false, false, nil}, {false, true, nil}, {true, false, nil}, {true, true, nil}, {false, true, down}, {true, false, down}} {
		created := 0
		h := serverEditing(t, editingSet{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), editing: c.editing, infoErr: c.infoErr,
			created: &created}, c.documentServer)
		_, page := get(t, h, "/ng/fichiers/d/16", nil)
		var offered []string
		for _, m := range createLine.FindAllStringSubmatch(page, -1) {
			offered = append(offered, m[1])
		}
		want := "texte markdown"
		if c.documentServer {
			want = "document spreadsheet presentation texte markdown"
		}
		if strings.Join(offered, " ") != want {
			t.Errorf("%+v : menu %q", c, offered)
		}
		for i, kind := range officeKinds {
			res, body := sendForm(t, h, "/ng/fichiers/d/16/creer?genre="+kind, url.Values{"nom": {"Essai " + kind}})
			switch {
			case c.documentServer && res.StatusCode != http.StatusSeeOther:
				t.Errorf("%+v %s : offert au menu, la route répond %d", c, kind, res.StatusCode)
			case !c.documentServer && (res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, french.T(noEditing)+french.T(": create a text or a Markdown."))):
				t.Errorf("%+v %s : absent du menu, la route répond %d %.200s", c, kind, res.StatusCode, body)
			}
			if want := map[bool]int{true: i + 1, false: 0}[c.documentServer]; created != want {
				t.Errorf("%+v %s : %d documents demandés au serveur, attendu %d", c, kind, created, want)
			}
		}
		for _, kind := range []string{mail.KindPlainText, mail.KindMarkdown} {
			if res, _ := sendForm(t, h, "/ng/fichiers/d/16/creer?genre="+kind, url.Values{"nom": {"Note " + kind}}); res.StatusCode != http.StatusSeeOther ||
				!strings.HasSuffix(res.Header.Get("Location"), "/texte") {
				t.Errorf("%+v %s : %d %s", c, kind, res.StatusCode, res.Header.Get("Location"))
			}
		}
	}
}

// An office document already there still offers « Modifier » where the server announces editing,
// without Document Server: it opens through the server's own editor. Only new ones need Document
// Server.
func TestExistingOfficeStillEdits(t *testing.T) {
	created := 0
	h := serverEditing(t, editingSet{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), editing: true, created: &created}, false)
	if _, body := get(t, h, "/ng/fichiers/d/16/f/f3", nil); !strings.Contains(body, `href="/ng/fichiers/d/16/f/f3/editer"`) || strings.Contains(body, `data-genre="document"`) {
		t.Error("sans Document Server, un document existant s'ouvre encore, et le menu n'offre pas d'en créer")
	}
	h = serverEditing(t, editingSet{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), created: &created}, false)
	if _, body := get(t, h, "/ng/fichiers/d/16/f/f3", nil); strings.Contains(body, "/editer") {
		t.Error("sans éditeur annoncé, pas de « Modifier »")
	}
	h = serverEditing(t, editingSet{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), created: &created}, true)
	if _, body := get(t, h, "/ng/fichiers/d/16/f/f3", nil); !strings.Contains(body, `href="/ng/fichiers/d/16/f/f3/editer"`) {
		t.Error("avec Document Server, un document existant s'ouvre, même sans annonce du serveur")
	}
}

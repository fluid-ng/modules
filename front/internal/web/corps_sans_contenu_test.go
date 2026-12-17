// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// bodyOnDemand gives message 7 its HTML body only when the body is asked for (mail.WithBody), as a
// store does for an HTML part that comes without content; the conversation gives it folded, so that
// the views that open it read it. It keeps whether each read asked for the body.
type bodyOnDemand struct {
	*demo.Store
	cut    bool // the body read is cut
	unread bool // the body could not be read
	mu     sync.Mutex
	asked  []bool
}

const bodyShown = "<p>Les offres de la semaine.</p>"

func (s *bodyOnDemand) Message(ctx context.Context, id string) (*mail.Message, error) {
	s.mu.Lock()
	s.asked = append(s.asked, mail.ReadsBody(ctx))
	s.mu.Unlock()
	m, err := s.Store.Message(ctx, id)
	if err != nil || id != "7" {
		return m, err
	}
	c := *m
	c.HTML, c.HTMLParts, c.Paragraphs, c.Quoted = "", []string{"2"}, nil, nil
	switch {
	case mail.ReadsBody(ctx) && s.unread:
		c.HTMLUnread = true
	case mail.ReadsBody(ctx):
		c.HTML, c.HTMLCut = bodyShown, s.cut
	}
	return &c, nil
}

func (s *bodyOnDemand) Thread(ctx context.Context, id, folderID string) (*mail.Thread, error) {
	t, err := s.Store.Thread(ctx, id, folderID)
	if err != nil {
		return nil, err
	}
	for i := range t.Messages {
		if t.Messages[i].ID == "7" {
			t.Messages[i] = mail.Message{ID: "7", FolderID: t.Messages[i].FolderID, ConvID: t.Messages[i].ConvID,
				From: t.Messages[i].From, Subject: t.Messages[i].Subject, Date: t.Messages[i].Date}
		}
	}
	return t, nil
}

func (s *bodyOnDemand) AttachmentBlob(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	if msg != "7" || part != "2" {
		return s.Store.AttachmentBlob(ctx, msg, part)
	}
	return &mail.AttachmentBlob{Type: "text/html; charset=utf-8", Body: io.NopCloser(strings.NewReader(bodyShown))}, nil
}

func (s *bodyOnDemand) reads() []bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.asked
	s.asked = nil
	return out
}

// The views that show or quote a message's body ask the store for it; the previews of its files and
// the actions on it do not, and no part of the message is read for them.
func TestBodyAskedWhereShown(t *testing.T) {
	store := &bodyOnDemand{Store: demo.New(time.Now())}
	srv, err := New(store, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	for _, c := range []struct {
		name, url string
		htmx      bool
		shown     bool
		want      string
	}{
		{"déplier (htmx)", "/ng/d/2/m/7/msg/7", true, true, `name="corps-7"`},
		{"déplier (lien)", "/ng/d/2/m/7/msg/7", false, true, `name="corps-7"`},
		{"corps", "/ng/d/2/m/7/msg/7/corps", false, true, "offres de la semaine"},
		{"imprimer", "/ng/d/2/m/7/msg/7/imprimer", false, true, "data-corps-imp"},
		{"répondre", "/ng/nouveau?m=7&type=r", false, true, "offres de la semaine"},
		{"tâche", "/ng/taches/l/" + mail.TaskList + "/nouvelle?fil=2&conv=7", false, true, ""},
		{"aperçu en texte", "/ng/d/2/m/7/msg/7/pj/2/texte", false, false, ""},
		{"archive des pièces", "/ng/d/2/m/7/msg/7/pj.zip", false, false, ""},
	} {
		headers := map[string]string{}
		if c.htmx {
			headers["HX-Request"] = "true"
		}
		_, body := get(t, h, c.url, headers)
		asked := store.reads()
		if len(asked) == 0 {
			t.Errorf("%s : aucune lecture du message", c.name)
		}
		for _, a := range asked {
			if a != c.shown {
				t.Errorf("%s : corps demandé %v, attendu %v (%v)", c.name, a, c.shown, asked)
				break
			}
		}
		if c.want != "" && !strings.Contains(body, c.want) {
			t.Errorf("%s : %q absent", c.name, c.want)
		}
	}
}

// A body cut at the store's bound is said cut, and one that could not be read is said missing, where
// it is read and where it is printed. A whole body says neither.
func TestCutOrUnreadBodyIsSaid(t *testing.T) {
	store := &bodyOnDemand{Store: demo.New(time.Now())}
	srv, err := New(store, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	htmx := map[string]string{"HX-Request": "true"}
	for _, c := range []struct {
		cut, unread bool
		want        string
	}{{true, false, "data-coupe"}, {false, true, "data-illisible"}, {false, false, ""}} {
		store.cut, store.unread = c.cut, c.unread
		for _, url := range []string{"/ng/d/2/m/7/msg/7", "/ng/d/2/m/7/msg/7/imprimer"} {
			_, body := get(t, srv.Handler(), url, htmx)
			for _, mark := range []string{"data-coupe", "data-illisible"} {
				if strings.Contains(body, mark) != (mark == c.want) {
					t.Errorf("%s, coupé %v, illisible %v : %s %v", url, c.cut, c.unread, mark, !(mark == c.want))
				}
			}
		}
	}
}

// sentVia is the demo, its message 7 read by a Zimbra store from a fake Zimbra: GetMsg gives a letter
// whose HTML body comes without its content (internal/zimbra's testdata), and its part is served as
// it was sent.
type sentVia struct {
	*demo.Store
	z *zimbra.Store
}

func (s sentVia) Message(ctx context.Context, id string) (*mail.Message, error) {
	d, err := s.Store.Message(ctx, id)
	if err != nil || id != "7" {
		return d, err
	}
	m, err := s.z.Message(mail.WithToken(ctx, "jeton-de-test"), "310")
	if err != nil {
		return nil, err
	}
	m.ID, m.FolderID, m.ConvID = d.ID, d.FolderID, d.ConvID
	return m, nil
}

func (s sentVia) Thread(ctx context.Context, id, folderID string) (*mail.Thread, error) {
	t, err := s.Store.Thread(ctx, id, folderID)
	if err != nil {
		return nil, err
	}
	for i := range t.Messages {
		if t.Messages[i].ID == "7" {
			m, err := s.Message(mail.WithBody(ctx), "7")
			if err != nil {
				return nil, err
			}
			t.Messages[i] = *m
		}
	}
	return t, nil
}

func (s sentVia) AttachmentBlob(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	if msg != "7" {
		return s.Store.AttachmentBlob(ctx, msg, part)
	}
	return s.z.AttachmentBlob(mail.WithToken(ctx, "jeton-de-test"), "310", part)
}

// sheetWithCloser keeps an HTML comment closer, « --> », in a CSS comment, inside an @media for dark
// clients, between two rules.
const sheetWithCloser = `<html><head><style>
.offre { color: #1a4d8f; }
@media (prefers-color-scheme: dark) {
    .offre { color: #9cc3ff; }

    /*  -->*/
}
p { margin: 0; }
</style></head><body><p class="offre">Les offres de la semaine.</p></body></html>`

// A body read as it was sent, whose stylesheet keeps « --> » in a CSS comment, shows through our
// filter: the reading has its frame, the text is in its paragraph, each style element is whole, and
// the rules on either side of the comment are kept.
func TestSentSheetWithCommentCloserShows(t *testing.T) {
	getMsg, err := os.ReadFile("../zimbra/testdata/getmsg-html-sans-contenu.json")
	if err != nil {
		t.Fatal(err)
	}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/service/soap/GetMsgRequest":
			_, _ = w.Write(getMsg)
		case r.URL.Path == "/service/home/~/" && q.Get("id") == "310" && q.Get("part") == "2":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, sheetWithCloser)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	store := sentVia{demo.New(time.Now()), zimbra.New(zimbra.NewClient(fake.URL))}
	srv, err := New(store, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	if _, view := get(t, h, "/ng/d/2/m/7/msg/7", map[string]string{"HX-Request": "true"}); !strings.Contains(view,
		`name="corps-7"`) {
		t.Errorf("lecture sans le cadre du corps")
	}
	_, body := get(t, h, "/ng/d/2/m/7/msg/7/corps", nil)
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var sheets []string
	shown := false
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "style" {
			var b strings.Builder
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				b.WriteString(c.Data)
			}
			sheets = append(sheets, b.String())
			return
		}
		if n.Type == html.TextNode && n.Data == "Les offres de la semaine." && n.Parent.Data == "p" {
			shown = true
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if !shown {
		t.Errorf("texte absent de son paragraphe :\n%s", body)
	}
	if n := len(sheets); n == 0 || strings.Count(body, "<style") != n || strings.Count(body, "</style>") != n {
		t.Fatalf("%d feuilles, %d <style, %d </style>", n, strings.Count(body, "<style"),
			strings.Count(body, "</style>"))
	}
	for _, s := range sheets {
		if strings.Contains(s, "-->") || strings.Contains(s, "<") {
			t.Errorf("feuille cassée : %q", s)
		}
	}
	if own := sheets[len(sheets)-1]; !strings.Contains(own, "#1a4d8f") || !strings.Contains(own, "margin") {
		t.Errorf("règles autour du commentaire perdues : %q", own)
	}
}

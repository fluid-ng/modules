// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// oddConv gives a mail whose conversation would carry a search of its own.
type oddConv struct{ *demo.Store }

func (s oddConv) Message(ctx context.Context, id string) (*mail.Message, error) {
	m, err := s.Store.Message(ctx, id)
	if err == nil {
		m.ConvID = "3 OR in:inbox"
	}
	return m, err
}

// In the list by message, « Afficher la conversation » lists the mails of the mail's conversation,
// as Classic's SHOW_CONV: a search conv:, whose rows stay mails. Grouped by conversation, the open
// row is already one.
func TestShowConversation(t *testing.T) {
	_, h := serverAccount(t)
	byMessage := map[string]string{cookieView: "message", cookieCSRF: tokenTest}
	_, body := submit(t, h, http.MethodGet, "/ng/palette?fil=2&conv=31", byMessage, nil, nil)
	if !strings.Contains(body, "Afficher la conversation") || !strings.Contains(body, `/ng/d/2/m/31/conversation`) {
		t.Errorf("palette par message : %.600s", body)
	}
	if _, body := submit(t, h, http.MethodGet, "/ng/palette?fil=2&conv=3", map[string]string{cookieCSRF: tokenTest}, nil, nil); strings.Contains(body, "Afficher la conversation") ||
		!strings.Contains(body, "Transférer la conversation") {
		t.Error("par conversation : pas d'« Afficher la conversation »")
	}
	if _, body := submit(t, h, http.MethodGet, "/ng/palette?fil=2&conv=31,33", byMessage, nil, nil); strings.Contains(body, "Afficher la conversation") {
		t.Error("une sélection : pas un seul mail")
	}
	res, _ := submit(t, h, http.MethodGet, "/ng/d/2/m/31/conversation", byMessage, nil, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/recherche?q="+url.QueryEscape("conv:3") {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	_, body = submit(t, h, http.MethodGet, res.Header.Get("Location"), byMessage, nil, nil)
	if found := rows(body); len(found) != 3 || !strings.Contains(strings.Join(found, ","), "31") || !strings.Contains(strings.Join(found, ","), "32") ||
		!strings.Contains(strings.Join(found, ","), "33") {
		t.Errorf("la conversation, mail par mail : %v", found)
	}
	if res, _ := submit(t, h, http.MethodGet, "/ng/d/2/m/999/conversation", byMessage, nil, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("mail inconnu : %d", res.StatusCode)
	}
	// A conversation the store would give unreadable is not searched for.
	odd := serverWith(t, oddConv{serverStore(t)})
	if res, _ := submit(t, odd, http.MethodGet, "/ng/d/2/m/31/conversation", byMessage, nil, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("conversation illisible : %d %v", res.StatusCode, res.Header)
	}
	for id, ok := range map[string]bool{"3": true, "-266": true, "8b3c1d2e-0000-4000-8000-123456789abc:257": true, "": false, "3 OR 4": false, "--3": false, "3,4": false} {
		if convID.MatchString(id) != ok {
			t.Errorf("%q : %v", id, !ok)
		}
	}
}

// longSubject gives the conversation of the mail 31 a subject that is long and that a page would run.
type longSubject struct{ *demo.Store }

func (s longSubject) Search(ctx context.Context, q string, limit int) ([]mail.Conversation, error) {
	l, err := s.Store.Search(ctx, q, limit)
	if len(l) > 0 {
		l[0].Subject = "<b>Gras</b> " + strings.Repeat("é", 200)
	}
	return l, err
}

// The conversation shown from a mail bears its subject as its title, never its query: neither in the
// title, nor in the search field, nor offered to save or refine; a mail opened from it neither.
func TestShowConversationTitle(t *testing.T) {
	_, h := serverAccount(t)
	byMessage := map[string]string{cookieView: "message", cookieCSRF: tokenTest}
	for _, address := range []string{"/ng/recherche?q=" + url.QueryEscape("conv:3"), "/ng/d/2/m/31?r=" + url.QueryEscape("conv:3")} {
		_, body := submit(t, h, http.MethodGet, address, byMessage, nil, nil)
		if !strings.Contains(body, "<title>Conversation : Formation sécurité au travail — Fluid-NG</title>") ||
			!strings.Contains(body, `<h1 title="Conversation : Formation sécurité au travail">Conversation : Formation sécurité au travail</h1>`) ||
			!strings.Contains(body, `type="search" value="" placeholder`) || strings.Contains(body, "Nom de la recherche") || strings.Contains(body, `class="filtres`) {
			t.Errorf("%s : %.3000s", address, body)
		}
		if strings.Contains(body, "Recherche : conv") || strings.Contains(body, `value="conv:3"`) {
			t.Errorf("%s : la requête se voit", address)
		}
	}
	// Nothing found: the conversation alone; anything else after conv:, a search as any other.
	if _, body := submit(t, h, http.MethodGet, "/ng/recherche?q="+url.QueryEscape("conv:999"), byMessage, nil, nil); !strings.Contains(body, "<title>Conversation — Fluid-NG</title>") {
		t.Error("conversation vide")
	}
	if _, body := submit(t, h, http.MethodGet, "/ng/recherche?q="+url.QueryEscape("conv:3 OR in:inbox"), byMessage, nil, nil); !strings.Contains(body, "<title>Recherche : conv:3 OR in:inbox — Fluid-NG</title>") ||
		!strings.Contains(body, `value="conv:3 OR in:inbox"`) || !strings.Contains(body, "Nom de la recherche") {
		t.Error("une autre recherche garde sa requête")
	}
	// The subject escaped, on one line, bounded as elsewhere.
	_, body := submit(t, serverWith(t, longSubject{serverStore(t)}), http.MethodGet, "/ng/recherche?q="+url.QueryEscape("conv:3"), byMessage, nil, nil)
	if want := "<title>Conversation : &lt;b&gt;Gras&lt;/b&gt; " + strings.Repeat("é", maxTitleSubject-13) + "… — Fluid-NG</title>"; !strings.Contains(body, want) {
		t.Errorf("objet long : %.400s", body[strings.Index(body, "<title>"):])
	}
}

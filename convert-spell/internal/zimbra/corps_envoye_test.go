// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"encoding/json"
	"errors"
	"io"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// sentParts serves, beside the fake SOAP server, the parts of a message as they were sent, and keeps
// what was asked of them.
type sentParts struct {
	mu      sync.Mutex
	status  int // when set, the read fails with it
	ctype   string
	body    string
	asked   []string // the path and query of each read
	cookies []string // the ZM_AUTH_TOKEN of each read
}

func (p *sentParts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.asked = append(p.asked, r.URL.RequestURI())
	if c, err := r.Cookie("ZM_AUTH_TOKEN"); err == nil {
		p.cookies = append(p.cookies, c.Value)
	}
	p.mu.Unlock()
	if p.status != 0 {
		w.WriteHeader(p.status)
		return
	}
	w.Header().Set("Content-Type", p.ctype)
	_, _ = io.WriteString(w, p.body)
}

func (p *sentParts) reads() ([]string, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked), slices.Clone(p.cookies)
}

// mountSent mounts a fake Zimbra that answers the SOAP requests with responses and whose parts are
// served by parts.
func mountSent(t *testing.T, responses map[string]func(map[string]any) any, parts *sentParts) *Store {
	t.Helper()
	f := &falseZimbra{t: t, responses: responses}
	mux := http.NewServeMux()
	mux.Handle("/service/soap/", f)
	mux.Handle("/service/home/~/", parts)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return New(NewClient(srv.URL))
}

// getMsgOf reads the GetMsg response of a testdata file, as Zimbra wrote it.
func getMsgOf(t *testing.T, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Body struct {
			GetMsgResponse map[string]any
		}
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	return env.Body.GetMsgResponse
}

// A letter whose HTML body comes without content, while its part has a size (testdata, the
// response for such a letter, its names and addresses replaced): the body is read as it was sent,
// with the session's token, as the reading pane reads it. Without it the message had neither HTML
// nor text, and its reading showed nothing.
func TestHTMLBodyWithoutContentIsReadAsSent(t *testing.T) {
	// Written by us: a stylesheet that keeps « --> » in a CSS comment, inside an @media. The body is
	// given as it was sent, byte for byte; filtering it is the web's job.
	sent := "<style>@media (prefers-color-scheme: dark) {\n    p { color: #9cc3ff; }\n\n    /*  -->*/\n}\n" +
		"</style><p>Les offres de la semaine.</p>"
	parts := &sentParts{ctype: "text/html; charset=utf-8", body: sent}
	getMsg := getMsgOf(t, "getmsg-html-sans-contenu.json")
	s := mountSent(t, map[string]func(map[string]any) any{"GetMsg": fixed(getMsg)}, parts)
	m, err := s.Message(mail.WithBody(ctxSession), "310")
	if err != nil {
		t.Fatal(err)
	}
	if m.HTML != sent || !slices.Equal(m.HTMLParts, []string{"2"}) || m.HTMLCut {
		t.Errorf("HTML %q, parts %q, coupé %v", m.HTML, m.HTMLParts, m.HTMLCut)
	}
	asked, cookies := parts.reads()
	if want := []string{"/service/home/~/?auth=co&disp=a&id=310&part=2"}; !slices.Equal(asked, want) {
		t.Errorf("lu %q, attendu %q", asked, want)
	}
	if !slices.Equal(cookies, []string{"jeton-de-test"}) {
		t.Errorf("jetons %q", cookies)
	}
}

// htmlBody is a GetMsg message whose HTML body has this size (none below 0) and this content.
func htmlBody(size int, content string) map[string]any {
	part := map[string]any{"part": "2", "ct": "text/html", "body": true, "content": content}
	if size >= 0 {
		part["s"] = size
	}
	return map[string]any{"m": []any{map[string]any{"id": "310", "l": "2", "mp": []any{
		map[string]any{"part": "TEXT", "ct": "multipart/alternative", "mp": []any{
			map[string]any{"part": "1", "ct": "text/plain", "s": 40}, part}}}}}}
}

// sentBody reads message 310, its body shown, its HTML part served as parts serves it.
func sentBody(t *testing.T, parts *sentParts) *mail.Message {
	t.Helper()
	s := mountSent(t, map[string]func(map[string]any) any{"GetMsg": fixed(htmlBody(54560, ""))}, parts)
	m, err := s.Message(mail.WithBody(ctxSession), "310")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The part was sent in quoted-printable, in ISO-8859-1. /service/home gives it with its transfer
// encoding undone, in its charset: the front decodes the charset, and only it. A second
// quoted-printable decoding would turn the « =3D » the sender wrote into « = ».
func TestSentHTMLDecodesItsCharset(t *testing.T) {
	sent := "<p>Caf=E9 cr=E8me, le code =3D3D reste =3D3D.</p>"
	undone, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(sent)))
	if err != nil {
		t.Fatal(err)
	}
	if string(undone) != "<p>Caf\xe9 cr\xe8me, le code =3D reste =3D.</p>" {
		t.Fatalf("partie servie %q", undone)
	}
	m := sentBody(t, &sentParts{ctype: "text/html; charset=iso-8859-1", body: string(undone)})
	if want := "<p>Café crème, le code =3D reste =3D.</p>"; m.HTML != want {
		t.Errorf("HTML %q, attendu %q", m.HTML, want)
	}
	// Without a charset in its type, the body names its own, as a page does.
	m = sentBody(t, &sentParts{ctype: "text/html",
		body: "<meta http-equiv=\"Content-Type\" content=\"text/html; charset=windows-1252\"><p>\x93Caf\xe9\x94</p>"})
	if !strings.HasSuffix(m.HTML, "<p>“Café”</p>") {
		t.Errorf("HTML %q", m.HTML)
	}
}

// Past the bound, the body is cut before the tag it would end in, and said cut: never an HTML that
// stops inside a tag and passes for whole. Up to the bound, it is whole.
func TestSentHTMLPastTheBound(t *testing.T) {
	whole := strings.Repeat("a", maxSentHTML-4) + "<b>"
	m := sentBody(t, &sentParts{ctype: "text/html; charset=utf-8", body: whole + "x"})
	if m.HTML != whole+"x" || m.HTMLCut {
		t.Errorf("à la borne : %d octets, coupé %v", len(m.HTML), m.HTMLCut)
	}
	// The bound falls inside « <a href=… »: the body stops before it.
	text := strings.Repeat("a", maxSentHTML-3)
	m = sentBody(t, &sentParts{ctype: "text/html; charset=utf-8", body: text + `<a href="https://exemple.fr/">fin</a>`})
	if m.HTML != text || !m.HTMLCut {
		t.Errorf("dans la balise : %d octets, fin %q, coupé %v", len(m.HTML), m.HTML[max(0, len(m.HTML)-8):],
			m.HTMLCut)
	}
	// Without a tag, it stops at its last whole character: the bound falls inside « é ».
	text = "a" + strings.Repeat("é", maxSentHTML/2)
	m = sentBody(t, &sentParts{ctype: "text/html; charset=utf-8", body: text})
	if !m.HTMLCut || !utf8.ValidString(m.HTML) || len(m.HTML) != maxSentHTML-1 || !strings.HasPrefix(text, m.HTML) {
		t.Errorf("sans balise : %d octets, UTF-8 %v, coupé %v", len(m.HTML), utf8.ValidString(m.HTML), m.HTMLCut)
	}
}

// An HTML body that comes empty with no size is empty: nothing is read. Nor is a body that has its
// content.
func TestHTMLBodyReadOnlyWhenItHasASize(t *testing.T) {
	for name, getMsg := range map[string]map[string]any{"s 0": htmlBody(0, ""), "sans s": htmlBody(-1, ""),
		"avec son contenu": htmlBody(54560, "<p>là</p>")} {
		parts := &sentParts{ctype: "text/html; charset=utf-8", body: "<p>lu</p>"}
		s := mountSent(t, map[string]func(map[string]any) any{"GetMsg": fixed(getMsg)}, parts)
		m, err := s.Message(mail.WithBody(ctxSession), "310")
		if err != nil {
			t.Fatal(err)
		}
		if asked, _ := parts.reads(); len(asked) > 0 || strings.Contains(m.HTML, "lu") {
			t.Errorf("%s : lu %q, HTML %q", name, asked, m.HTML)
		}
	}
}

// The part is read only where the body is shown: a conversation opened (Thread), or a message read
// with mail.WithBody. Not for the list, nor for a preview or an action, which read the message
// without it.
func TestHTMLBodyReadOnlyWhenShown(t *testing.T) {
	parts := &sentParts{ctype: "text/html; charset=utf-8", body: "<p>Les offres de la semaine.</p>"}
	s := mountSent(t, map[string]func(map[string]any) any{
		"GetTag":    fixed(tags),
		"GetFolder": fixed(root),
		"Search":    fixed(results),
		"GetConv":   thread(summaryZ("310", "2", 1, "u", "", "Exemple")),
		"GetMsg":    fixed(getMsgOf(t, "getmsg-html-sans-contenu.json")),
	}, parts)
	if _, err := s.List(ctxSession, "2", mail.WithoutFilter, 0, 50); err != nil {
		t.Fatal(err)
	}
	m, err := s.Message(ctxSession, "310")
	if err != nil {
		t.Fatal(err)
	}
	if asked, _ := parts.reads(); len(asked) > 0 || m.HTML != "" {
		t.Errorf("liste et message sans corps : lu %q, HTML %q", asked, m.HTML)
	}
	f, err := s.Thread(ctxSession, "702", "2")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Messages) != 1 || f.Messages[0].HTML != "<p>Les offres de la semaine.</p>" {
		t.Errorf("conversation ouverte : %+v", f.Messages)
	}
	if asked, _ := parts.reads(); len(asked) != 1 {
		t.Errorf("conversation ouverte : lu %q", asked)
	}
}

// A read that fails leaves the body missing and said missing: the conversation still opens. An
// ended session is told as such, to log in again.
func TestHTMLBodyThatCannotBeRead(t *testing.T) {
	parts := &sentParts{status: http.StatusInternalServerError}
	s := mountSent(t, map[string]func(map[string]any) any{
		"GetTag":  fixed(tags),
		"GetConv": thread(summaryZ("310", "2", 1, "u", "", "Exemple")),
		"GetMsg":  fixed(getMsgOf(t, "getmsg-html-sans-contenu.json")),
	}, parts)
	f, err := s.Thread(ctxSession, "702", "2")
	if err != nil {
		t.Fatal(err)
	}
	if m := f.Messages[0]; m.HTML != "" || !m.HTMLUnread || m.HTMLCut {
		t.Errorf("HTML %q, illisible %v, coupé %v", m.HTML, m.HTMLUnread, m.HTMLCut)
	}
	parts.status = http.StatusUnauthorized
	if _, err := s.Thread(ctxSession, "702", "2"); !errors.Is(err, mail.ErrSession) {
		t.Errorf("session finie : %v", err)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// gwLink is a link of the tools, as the gateway seals one: its identifier is opaque to the webmail.
var gwLink = "msg_" + strings.Repeat("Q", 40)

// asPage are the headers of a link followed from another application: a page, from another site.
var asPage = map[string]string{"Sec-Fetch-Dest": "document", "Sec-Fetch-Site": "cross-site"}

func followLink(t *testing.T, h http.Handler, id string, cookies map[string]string) (*http.Response, string) {
	t.Helper()
	return submit(t, h, http.MethodGet, "/ng/l/"+id, cookies, nil, asPage)
}

// A link opens to the message it names in the account of the session: in the list the browser
// keeps, else the account's. The address comes from the message the session read; the gateway is
// asked with the session and the browser's address; nothing of it is logged.
func TestToolLinkOpens(t *testing.T) {
	var log strings.Builder
	h, st, f := serverGatewayLog(t, &log)
	f.links[gwLink] = "31" // in the inbox, in conversation 3
	res, _ := followLink(t, h, gwLink, sessionCookies())
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/d/2/m/3/msg/31" {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if got := f.linksAsked; len(got) != 1 || got[0] != (gatewayLinkRequest{gatewayCommon{Session: gwSession, Client: "192.0.2.1"}, gwLink}) {
		t.Errorf("%+v", got)
	}
	res, body := submit(t, h, http.MethodGet, res.Header.Get("Location"), sessionCookies(), nil, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Formation sécurité au travail") {
		t.Errorf("the message: %d", res.StatusCode)
	}

	view := func(kept string) string {
		cookies := sessionCookies()
		if kept != "" {
			cookies[cookieView] = kept
		}
		res, _ := followLink(t, h, gwLink, cookies)
		return res.Header.Get("Location")
	}
	if got := view("message"); got != "/ng/d/2/m/31" {
		t.Errorf("by message: %q", got)
	}
	if err := st.Store.WriteByMessage(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if got := view("conversation"); got != "/ng/d/2/m/3/msg/31" {
		t.Errorf("the browser's list first: %q", got)
	}
	if got := view(""); got != "/ng/d/2/m/31" {
		t.Errorf("the account's list: %q", got)
	}
	// A browser that does not say what it fetches is taken at its word, as for the rest of the box.
	if res, _ := submit(t, h, http.MethodGet, "/ng/l/"+gwLink, sessionCookies(), nil, nil); res.StatusCode != http.StatusSeeOther {
		t.Errorf("without Sec-Fetch-Dest: %d", res.StatusCode)
	}
	if strings.Contains(log.String(), gwLink) || strings.Contains(log.String(), gwSession) {
		t.Errorf("logged: %s", log.String())
	}
}

// A link that does not open in this account, or to no message of it any more, is not found, in the
// same words; one that cannot be a link is not even asked for. A gateway that fails or answers
// what cannot be a message says the link cannot be opened; a session mailboxd refused goes to the
// login, which comes back to the link.
func TestToolLinkRefused(t *testing.T) {
	var log strings.Builder
	h, _, f := serverGatewayLog(t, &log)
	longest := "msg_" + strings.Repeat("Q", gatewayMaxLink-len("msg_"))
	f.links[gwLink] = "31"
	for name, c := range map[string]struct {
		id, message string // what the gateway answers for id, if anything
		status      int
		says        string
		asked       bool
	}{
		"another account":      {id: "msg_" + strings.Repeat("R", 40), status: http.StatusNotFound, says: french.T(linkNotFound), asked: true},
		"deleted since":        {id: "msg_deleted", message: "999", status: http.StatusNotFound, says: french.T(linkNotFound), asked: true},
		"the longest":          {id: longest, status: http.StatusNotFound, says: french.T(linkNotFound), asked: true},
		"ten digits":           {id: "msg_ten", message: "1234567890", status: http.StatusNotFound, says: french.T(linkNotFound), asked: true},
		"too long":             {id: longest + "Q", status: http.StatusNotFound, says: french.T(linkNotFound)},
		"another kind":         {id: "thr_" + strings.Repeat("Q", 40), status: http.StatusNotFound, says: french.T(linkNotFound)},
		"before the kind":      {id: "xmsg_" + strings.Repeat("Q", 40), status: http.StatusNotFound, says: french.T(linkNotFound)},
		"the prefix alone":     {id: "msg_", status: http.StatusNotFound, says: french.T(linkNotFound)},
		"not base64url":        {id: "msg_QQ+QQ", status: http.StatusNotFound, says: french.T(linkNotFound)},
		"not base64url at end": {id: "msg_QQQQ.", status: http.StatusNotFound, says: french.T(linkNotFound)},
		"a shared item":        {id: "msg_shared", message: "4d1a7c2e-0000-4000-8000-000000000001:31", status: http.StatusServiceUnavailable, says: french.T(linkUnavailable), asked: true},
		"no message":           {id: "msg_none", message: "", status: http.StatusServiceUnavailable, says: french.T(linkUnavailable), asked: true},
		"letters first":        {id: "msg_lead", message: "a31", status: http.StatusServiceUnavailable, says: french.T(linkUnavailable), asked: true},
		"letters last":         {id: "msg_tail", message: "31a", status: http.StatusServiceUnavailable, says: french.T(linkUnavailable), asked: true},
		"eleven digits":        {id: "msg_eleven", message: "12345678901", status: http.StatusServiceUnavailable, says: french.T(linkUnavailable), asked: true},
		"negative":             {id: "msg_negative", message: "-31", status: http.StatusServiceUnavailable, says: french.T(linkUnavailable), asked: true},
	} {
		t.Run(name, func(t *testing.T) {
			f.mu.Lock()
			f.linksAsked = nil
			if c.message != "" || name == "no message" {
				f.links[c.id] = c.message
			}
			f.mu.Unlock()
			res, body := followLink(t, h, url.PathEscape(c.id), sessionCookies())
			if res.StatusCode != c.status || !strings.Contains(body, c.says) || res.Header.Get("Location") != "" {
				t.Errorf("%d %q", res.StatusCode, res.Header.Get("Location"))
			}
			if got := len(f.linksAsked) == 1; got != c.asked {
				t.Errorf("asked: %v", f.linksAsked)
			}
		})
	}
	if !strings.Contains(log.String(), "tool link: gateway") || !strings.Contains(log.String(), "malformed message identifier") {
		t.Errorf("%s", log.String())
	}

	for name, set := range map[string]func(){
		"down":       func() { f.linkStatus, f.linkError = http.StatusServiceUnavailable, refusedUnavailable },
		"invalid":    func() { f.linkStatus, f.linkError = http.StatusBadRequest, refusedInvalid },
		"unreadable": func() { f.linkStatus, f.linkRaw = 0, "pas du JSON" },
	} {
		set()
		if res, body := followLink(t, h, gwLink, sessionCookies()); res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, french.T(linkUnavailable)) {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	f.linkRaw = ""

	f.known = "une autre session"
	res, _ := followLink(t, h, gwLink, sessionCookies())
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/connexion?suite=%2Fng%2Fl%2F"+gwLink {
		t.Errorf("session refused: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	// Neither a link nor what the gateway answered: the clock's digits aside, nothing to find.
	for _, said := range []string{"msg_", "4d1a7c2e", "12345678901", "a31", "31a"} {
		if strings.Contains(log.String(), said) {
			t.Errorf("%q logged: %s", said, log.String())
		}
	}
}

// A link is a page: fetched as an image, by a script or in a frame, it does not exist and the
// gateway is not asked; nor without the browser's address. Without the gateway or without
// sessions (the demonstration), there are no links.
func TestToolLinkOnlyAsAPage(t *testing.T) {
	h, _, f := serverGateway(t)
	f.links[gwLink] = "31"
	for _, dest := range []string{"image", "empty", "script", "iframe", "style"} {
		res, _ := submit(t, h, http.MethodGet, "/ng/l/"+gwLink, sessionCookies(), nil, map[string]string{"Sec-Fetch-Dest": dest})
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", dest, res.StatusCode)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/ng/l/"+gwLink, nil)
	r.RemoteAddr = "@" // a local socket the front was not told to trust
	for k, v := range sessionCookies() {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), french.T(linkUnavailable)) {
		t.Errorf("without the address: %d", w.Code)
	}
	if got := f.asked(); len(got) != 0 {
		t.Errorf("asked: %q", got)
	}

	plain, _ := serverSession(t)
	if res, _ := followLink(t, plain, gwLink, sessionCookies()); res.StatusCode != http.StatusNotFound {
		t.Errorf("without the gateway: %d", res.StatusCode)
	}
	s, err := New(demo.New(gwNow), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.UseGateway(f.socket)
	if res, _ := followLink(t, s.Handler(), gwLink, nil); res.StatusCode != http.StatusNotFound || len(f.asked()) != 0 {
		t.Errorf("without sessions: %d", res.StatusCode)
	}
}

// The webmail served under another prefix sends there, in both lists.
func TestToolLinkUnderItsPrefix(t *testing.T) {
	f := newFalseGateway(t)
	f.links[gwLink] = "31"
	s, err := New(&withSession{Store: demo.New(gwNow)}, "/courrier", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.UseGateway(f.socket)
	h := s.Handler()
	cookies := sessionCookies()
	for kept, target := range map[string]string{"conversation": "/courrier/d/2/m/3/msg/31", "message": "/courrier/d/2/m/31"} {
		cookies[cookieView] = kept
		res, _ := submit(t, h, http.MethodGet, "/courrier/l/"+gwLink, cookies, nil, asPage)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != target {
			t.Errorf("%s: %d %q", kept, res.StatusCode, res.Header.Get("Location"))
		}
	}
}

// oddMessages is the account of serverGateway, with a message and the account's settings read as
// set.
type oddMessages struct {
	*withSession
	message *mail.Message // what Message answers
	err     error         // Message fails with it
	infoErr error         // Info fails with it
}

func (o *oddMessages) Message(ctx context.Context, id string) (*mail.Message, error) {
	if o.err != nil {
		return nil, o.err
	}
	m := *o.message
	return &m, nil
}

func (o *oddMessages) Info(ctx context.Context) (mail.Info, error) {
	if o.infoErr != nil {
		return mail.Info{}, o.infoErr
	}
	return o.withSession.Info(ctx)
}

// The address is built only of what the session read: the message asked, in a folder and a
// conversation of the account. Anything else sends nowhere.
func TestToolLinkTargetFromTheMessage(t *testing.T) {
	var log strings.Builder
	f := newFalseGateway(t)
	f.links[gwLink] = "257"
	st := &oddMessages{withSession: &withSession{Store: demo.New(gwNow)}}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(&log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.UseGateway(f.socket)
	h := s.Handler()
	for name, c := range map[string]struct {
		m      mail.Message
		target string // "" : not found
	}{
		"alone":              {m: mail.Message{ID: "257", FolderID: "2", ConvID: "-257"}, target: "/ng/d/2/m/-257/msg/257"},
		"the longest":        {m: mail.Message{ID: "257", FolderID: "1234567890", ConvID: "-1234567890"}, target: "/ng/d/1234567890/m/-1234567890/msg/257"},
		"another message":    {m: mail.Message{ID: "258", FolderID: "2", ConvID: "3"}},
		"a shared folder":    {m: mail.Message{ID: "257", FolderID: "4d1a7c2e-0000-4000-8000-000000000001:2", ConvID: "3"}},
		"no folder":          {m: mail.Message{ID: "257", ConvID: "3"}},
		"a folder too long":  {m: mail.Message{ID: "257", FolderID: "12345678901", ConvID: "3"}},
		"a folder's tail":    {m: mail.Message{ID: "257", FolderID: "2/../../connexion", ConvID: "3"}},
		"a folder's head":    {m: mail.Message{ID: "257", FolderID: "x2", ConvID: "3"}},
		"no conversation":    {m: mail.Message{ID: "257", FolderID: "2"}},
		"a conversation too": {m: mail.Message{ID: "257", FolderID: "2", ConvID: "-12345678901"}},
		"two conversations":  {m: mail.Message{ID: "257", FolderID: "2", ConvID: "3,4"}},
		"a conversation's":   {m: mail.Message{ID: "257", FolderID: "2", ConvID: "x3"}},
		"a minus alone":      {m: mail.Message{ID: "257", FolderID: "2", ConvID: "-"}},
	} {
		t.Run(name, func(t *testing.T) {
			st.message = &c.m
			res, body := followLink(t, h, gwLink, sessionCookies())
			if c.target != "" {
				if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != c.target {
					t.Errorf("%d %q", res.StatusCode, res.Header.Get("Location"))
				}
				return
			}
			if res.StatusCode != http.StatusNotFound || !strings.Contains(body, french.T(linkNotFound)) || res.Header.Get("Location") != "" {
				t.Errorf("%d %q", res.StatusCode, res.Header.Get("Location"))
			}
		})
	}
	if !strings.Contains(log.String(), "tool link: malformed message") {
		t.Errorf("%s", log.String())
	}
	for _, said := range []string{"msg_", "4d1a7c2e", "12345678901", "connexion", "x2", "x3", "3,4"} {
		if strings.Contains(log.String(), said) {
			t.Errorf("%q logged: %s", said, log.String())
		}
	}

	// A message that cannot be read, or the account's list: the box's own failures.
	st.message = &mail.Message{ID: "257", FolderID: "2", ConvID: "3"}
	for err, status := range map[error]int{mail.ErrRefused: http.StatusForbidden, errTest: http.StatusInternalServerError} {
		st.err = err
		if res, _ := followLink(t, h, gwLink, sessionCookies()); res.StatusCode != status {
			t.Errorf("%v: %d", err, res.StatusCode)
		}
	}
	st.err, st.infoErr = nil, errTest
	if res, _ := followLink(t, h, gwLink, sessionCookies()); res.StatusCode != http.StatusInternalServerError {
		t.Errorf("the account's list unread: %d", res.StatusCode)
	}
	st.message.FolderID = "5"
	cookies := sessionCookies()
	cookies[cookieView] = "message"
	if res, _ := followLink(t, h, gwLink, cookies); res.Header.Get("Location") != "/ng/d/5/m/257" {
		t.Errorf("the browser's list, the account's unread: %q", res.Header.Get("Location"))
	}
}

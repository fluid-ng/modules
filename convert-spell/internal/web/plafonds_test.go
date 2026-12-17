// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// accounts is the demo behind sessions whose tokens name their account, as Zimbra's do:
// jeton-<account>#<session>. Its imports hold until release closes.
type accounts struct {
	*withSession
	entered chan string
	release chan struct{}
}

func (a *accounts) TokenAccount(token string) (string, bool) {
	account, _, ok := strings.Cut(strings.TrimPrefix(token, "jeton-"), "#")
	return account, ok
}

func (a *accounts) ImportArchive(ctx context.Context, _ mail.ArchiveImport, archive io.Reader) ([]mail.ImportWarning, error) {
	_, _ = io.Copy(io.Discard, archive)
	a.entered <- mail.Token(ctx)
	<-a.release
	return nil, nil
}

func accountsServer(t *testing.T) (*Server, *accounts) {
	t.Helper()
	st := &accounts{withSession: &withSession{Store: demo.New(time.Now())}, entered: make(chan string), release: make(chan struct{})}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s, st
}

// sessionPost sends a raw body under the session of token.
func sessionPost(h http.Handler, token, target string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/x-compressed-tar")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("HX-Request", "true")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	r.AddCookie(&http.Cookie{Name: cookieSession, Value: sealedSession(token)})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// Two sessions of one account count as one; without the account in the token, each token counts.
func TestAccountKey(t *testing.T) {
	s, _ := accountsServer(t)
	if a, b := s.accountKey("jeton-a#1"), s.accountKey("jeton-a#2"); a != b || a == s.accountKey("jeton-b#1") {
		t.Errorf("%q %q", a, b)
	}
	plain := testServer(t, &withSession{Store: demo.New(time.Now())}, "")
	if plain.accountKey("jeton-a#1") == plain.accountKey("jeton-a#2") {
		t.Error("without the account, two tokens share a count")
	}
}

// An account imports one archive at a time, whatever its sessions, and the front a few in all;
// the composer's uploads have their own count.
func TestImportsAtOnce(t *testing.T) {
	s, st := accountsServer(t)
	h := s.Handler()
	archive := tgzOf(t, map[string]string{"Inbox/1.eml": "Subject: x\r\n\r\ny"})
	target := "/ng/reglages/archive/importer?" + allKinds.Encode()
	done := make(chan int, maxAllImports)
	start := func(token string) {
		go func() { done <- sessionPost(h, token, target, archive).Code }()
		select {
		case got := <-st.entered:
			if got != token {
				t.Fatalf("entered %q", got)
			}
		case code := <-done:
			t.Fatalf("%s: the import did not hold: %d", token, code)
		}
	}
	start("jeton-a#1")
	w := sessionPost(h, "jeton-a#2", target, archive)
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "Trop d’envois en cours") {
		t.Errorf("second import of the account: %d %s", w.Code, w.Body.String())
	}
	if w := sessionPost(h, "jeton-a#2", "/ng/redaction/joindre", []byte("texte")); w.Code == http.StatusTooManyRequests {
		t.Error("an import holds the account's uploads")
	}
	for _, account := range []string{"b", "c", "d"}[:maxAllImports-1] {
		start("jeton-" + account + "#1")
	}
	if w := sessionPost(h, "jeton-e#1", target, archive); w.Code != http.StatusTooManyRequests {
		t.Errorf("one import too many for the front: %d", w.Code)
	}
	close(st.release)
	for range maxAllImports {
		if code := <-done; code != http.StatusOK {
			t.Errorf("held import: %d", code)
		}
	}
	go func() { <-st.entered }()
	if w := sessionPost(h, "jeton-a#2", target, archive); w.Code != http.StatusOK {
		t.Errorf("after the first: %d %s", w.Code, w.Body.String())
	}
}

// The composer's uploads count per account too.
func TestUploadsAtOnce(t *testing.T) {
	s, _ := accountsServer(t)
	h := s.Handler()
	for range maxUploads {
		s.uploads.take(s.accountKey("jeton-a#1"))
	}
	if w := sessionPost(h, "jeton-a#2", "/ng/redaction/joindre", []byte("texte")); w.Code != http.StatusTooManyRequests {
		t.Errorf("one upload too many: %d", w.Code)
	}
	if w := sessionPost(h, "jeton-b#1", "/ng/redaction/joindre", []byte("texte")); w.Code == http.StatusTooManyRequests {
		t.Error("another account waits for the first")
	}
}

// The event streams count per account, across its sessions.
func TestStreamsPerAccount(t *testing.T) {
	s, _ := accountsServer(t)
	h := s.Handler()
	for range maxStreams {
		s.streams.take(s.accountKey("jeton-a#1"))
	}
	stream := func(token string) int {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/ng/evenements", nil)
		r.AddCookie(&http.Cookie{Name: cookieSession, Value: sealedSession(token)})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if code := stream("jeton-a#2"); code != http.StatusTooManyRequests {
		t.Errorf("one stream too many for the account: %d", code)
	}
	if code := stream("jeton-b#1"); code == http.StatusTooManyRequests {
		t.Error("another account waits for the first")
	}
}

// aliases is one account, camille, under three forms of its name, as Zimbra takes them: its token
// names it whatever the form typed.
type aliases struct{ *accounts }

func (a aliases) Login(_ context.Context, account, password string, _ mail.Device) (string, error) {
	real := map[string]string{"cam": "camille", "camille@exemple.fr": "camille", "c.bernard": "camille"}[nameForm(account)]
	if real == "" || password != "bon mot de passe" {
		return "", mail.ErrCredentials
	}
	return "jeton-" + real + "#" + account, nil
}

// Once a form of a name has signed in here, its attempts count with the account's; a form never
// seen counts on its own, and the account's own name, in an open session, with the account.
func TestFormsOfANameCountTogether(t *testing.T) {
	st := &accounts{withSession: &withSession{Store: demo.New(time.Now())}, entered: make(chan string), release: make(chan struct{})}
	h := testServer(t, aliases{st}, "").Handler()
	csrf := map[string]string{cookieCSRF: tokenCSRFTest}
	try := func(account, password string) int {
		res, _ := submit(t, h, http.MethodPost, "/ng/connexion", csrf,
			url.Values{"csrf": {tokenCSRFTest}, "compte": {account}, "motdepasse": {password}}, nil)
		return res.StatusCode
	}
	for _, form := range []string{"cam", " Camille@Exemple.fr "} {
		if code := try(form, "bon mot de passe"); code != http.StatusSeeOther {
			t.Fatalf("%q: %d", form, code)
		}
	}
	for i, form := range []string{"cam", "camille@exemple.fr", "CAM", "camille@exemple.fr"} {
		if code := try(form, "faux"); code != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i, code)
		}
	}
	// The account's name, checked in an open session: the fifth failure of the account.
	res, body := submit(t, h, http.MethodPost, "/ng/reglages/securite/desactiver",
		map[string]string{cookieCSRF: tokenCSRFTest, cookieSession: sealedSession("jeton-camille#session")},
		url.Values{"csrf": {tokenCSRFTest}, "motdepasse": {"faux"}}, nil)
	if res.StatusCode != http.StatusUnprocessableEntity || strings.Contains(body, "Trop d") {
		t.Fatalf("in session: %d", res.StatusCode)
	}
	if code := try("cam", "bon mot de passe"); code != http.StatusTooManyRequests {
		t.Errorf("five failures of one account, under three forms: %d", code)
	}
	if code := try("c.bernard", "bon mot de passe"); code != http.StatusSeeOther {
		t.Errorf("a form never seen counts on its own: %d", code)
	}
}

func TestSignedNames(t *testing.T) {
	var n signedNames
	n.learn(" Cam ", "camille")
	n.learn("", "x")
	n.learn("y", "")
	if id, ok := n.of("CAM"); !ok || id != "camille" {
		t.Errorf("%q %v", id, ok)
	}
	if _, ok := n.of("y"); ok || len(n.ids) != 1 {
		t.Errorf("empty kept: %v", n.ids)
	}
	for i := range maxNames + 10 {
		n.learn(strconv.Itoa(i), "z")
	}
	if len(n.ids) != maxNames {
		t.Errorf("%d forms kept", len(n.ids))
	}
	n.learn("0", "autre") // already there or pushed out: either way it is the latest
	if id, _ := n.of("0"); id != "autre" || len(n.ids) != maxNames {
		t.Errorf("%q, %d", id, len(n.ids))
	}
}

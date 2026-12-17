// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// A search, or a filter, longer than maxQuery is refused before anything reads it: 400, in words.
func TestQueryBound(t *testing.T) {
	h := server(t)
	long := strings.Repeat("-", maxQuery+1)
	for _, target := range []string{"/ng/recherche?q=", "/ng/contacts/c/7?q=", "/ng/redaction/carnet?q=", "/ng/suggestions?q="} {
		res, body := get(t, h, target+url.QueryEscape(long), nil)
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "dépasse 2000 caractères") {
			t.Errorf("%s : %d %.200q", target, res.StatusCode, body)
		}
	}
	res, body := submit(t, h, http.MethodPost, "/ng/recherches", map[string]string{cookieCSRF: tokenCSRFTest},
		url.Values{"csrf": {tokenCSRFTest}, "q": {long}, "nom": {"Longue"}}, nil)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "dépasse 2000 caractères") {
		t.Errorf("enregistrer : %d %.200q", res.StatusCode, body)
	}
	if res, _ := get(t, h, "/ng/recherche?q="+url.QueryEscape(long[:maxQuery]), nil); res.StatusCode != http.StatusOK {
		t.Errorf("%d caractères : %d", maxQuery, res.StatusCode)
	}
}

// participantsForm is an event form with n distinct participants.
func participantsForm(n int) url.Values {
	addresses := make([]string, n)
	for i := range addresses {
		addresses[i] = fmt.Sprintf("p%d@exemple.fr", i)
	}
	return url.Values{"csrf": {tokenCSRFTest}, "titre": {"Réunion"}, "datedebut": {"2026-11-10"}, "heuredebut": {"10:00"},
		"datefin": {"2026-11-10"}, "heurefin": {"11:00"}, "dispo": {"B"}, "participants": {strings.Join(addresses, ", ")}}
}

// A session cookie the front did not seal, sealed for another cookie, under another key, or past its
// term, leads to the login page, and nothing of the request is read or computed: no call reaches the
// source, the bounds are not even met.
func TestForgedSessionComputesNothing(t *testing.T) {
	h, st := serverSession(t)
	otherKey, _ := httpsec.NewSeal(httpsec.NewKey())
	forged := map[string]string{
		"au hasard":      "nimporte",
		"autre clé":      otherKey.Seal(cookieSession, append(make([]byte, 8), "jeton-x"...)),
		"autre cookie":   testSeal().Seal(cookieAccount, []byte(sealedSession("jeton-x"))),
		"terme passé":    sealedSessionUntil("jeton-x", time.Date(2026, 11, 4, 11, 0, 0, 0, time.UTC)),
		"jeton en clair": "jeton-x",
	}
	requests := []struct {
		target string
		form   url.Values
	}{
		{"/ng/agenda/evenements", participantsForm(maxParticipants + 1)},
		{"/ng/agenda/dispos", participantsForm(maxParticipants + 1)},
		{"/ng/recherches", url.Values{"csrf": {tokenCSRFTest}, "nom": {"x"}, "q": {strings.Repeat("-", maxQuery+1)}}},
	}
	for name, value := range forged {
		for _, q := range requests {
			res, _ := submit(t, h, http.MethodPost, q.target, map[string]string{cookieSession: value, cookieCSRF: tokenCSRFTest}, q.form, nil)
			if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/connexion" {
				t.Errorf("%s, %s : %d vers %q", name, q.target, res.StatusCode, res.Header.Get("Location"))
			}
			if c := cookie(res, cookieSession); c == nil || c.MaxAge >= 0 {
				t.Errorf("%s : cookie non effacé", name)
			}
		}
	}
	if len(st.tokensSeen) != 0 {
		t.Errorf("la source a été appelée : %q", st.tokensSeen)
	}
}

// A seal of the front whose Zimbra token is dead (after EndSession, say) goes as far as Zimbra's
// first refusal, and no further: the participants are not even counted.
func TestDeadTokenStopsAtZimbra(t *testing.T) {
	h, st := serverSession(t)
	st.expire = true
	cookies := map[string]string{cookieSession: sealedSession("jeton-mort"), cookieCSRF: tokenCSRFTest}
	for _, target := range []string{"/ng/agenda/evenements", "/ng/agenda/e/12", "/ng/agenda/dispos", "/ng/agenda/ressources"} {
		st.tokensSeen = nil
		form := participantsForm(maxParticipants + 1)
		form.Set("type", mail.ResourceRoom)
		res, _ := submit(t, h, http.MethodPost, target, cookies, form, nil)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/connexion" {
			t.Errorf("%s : %d vers %q", target, res.StatusCode, res.Header.Get("Location"))
		}
		if len(st.tokensSeen) != 1 || st.tokensSeen[0] != "jeton-mort" {
			t.Errorf("%s : appels à la source %q, un seul attendu", target, st.tokensSeen)
		}
	}
}

// Beyond maxParticipants, a 400 that says why; up to it, the form goes on. Each address once, whatever
// its case, required before optional.
func TestParticipantsBound(t *testing.T) {
	h, _ := serverSession(t)
	cookies := map[string]string{cookieSession: sealedSession("jeton-c@exemple.fr"), cookieCSRF: tokenCSRFTest}
	res, body := submit(t, h, http.MethodPost, "/ng/agenda/dispos", cookies, participantsForm(maxParticipants+1), nil)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "au plus 500 participants") {
		t.Errorf("%d participants : %d %.300q", maxParticipants+1, res.StatusCode, body)
	}
	split := participantsForm(0)
	split.Set("participants", participantsForm(300).Get("participants"))
	split.Set("facultatifs", strings.ReplaceAll(participantsForm(maxParticipants-299).Get("participants"), "@", ".f@"))
	if res, body := submit(t, h, http.MethodPost, "/ng/agenda/dispos", cookies, split, nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("300 et 201 facultatifs : %d %.200q", res.StatusCode, body)
	}
	res, body = submit(t, h, http.MethodPost, "/ng/agenda/dispos", cookies, participantsForm(maxParticipants), nil)
	if res.StatusCode != http.StatusOK || strings.Contains(body, "au plus 500") {
		t.Errorf("%d participants : %d %.300q", maxParticipants, res.StatusCode, body)
	}
	form := participantsForm(0)
	form.Set("participants", "Claire <claire@exemple.fr>, CLAIRE@exemple.fr")
	form.Set("facultatifs", "claire@EXEMPLE.fr, marc@exemple.fr")
	e, _, pattern, err := testServer(t, demo.New(time.Now()), "").eventOfForm(formRequest(form))
	if err != nil || pattern != "" || len(e.Participants) != 2 || e.Participants[0].Optional || !e.Participants[1].Optional {
		t.Errorf("%+v, %q, %v", e.Participants, pattern, err)
	}
}

func formRequest(form url.Values) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/ng/agenda/evenements", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

// A seal of the previous key still opens: a rotation logs no one out.
func TestSessionKeyRotation(t *testing.T) {
	st := &withSession{Store: demo.New(time.Now())}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseSessionKeys(httpsec.NewKey(), testSessionKey); err != nil {
		t.Fatal(err)
	}
	res, _ := submit(t, s.Handler(), http.MethodGet, "/ng/", map[string]string{cookieSession: sealedSession("jeton-c@exemple.fr")}, nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Errorf("sceau de la clé précédente : %d", res.StatusCode)
	}
	if err := s.UseSessionKeys(httpsec.NewKey()); err != nil {
		t.Fatal(err)
	}
	if res, _ := submit(t, s.Handler(), http.MethodGet, "/ng/", map[string]string{cookieSession: sealedSession("jeton-c@exemple.fr")}, nil, nil); res.StatusCode != http.StatusSeeOther {
		t.Errorf("clé retirée : %d", res.StatusCode)
	}
}

// The seal lasts as long as the token Zimbra gave says, else sessionTerm.
type expiring struct {
	*withSession
	term time.Time
}

func (e expiring) TokenExpiry(string) (time.Time, bool) { return e.term, !e.term.IsZero() }

func TestSessionTerm(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		term, want time.Time
	}{{now.Add(7 * 24 * time.Hour), now.Add(7 * 24 * time.Hour)}, {time.Time{}, now.Add(sessionTerm)}, {now.Add(-time.Hour), now.Add(sessionTerm)}} {
		s, err := New(expiring{&withSession{Store: demo.New(now)}, c.term}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		s.now = func() time.Time { return now }
		plain, err := testSeal().Open(cookieSession, s.sealSession("jeton"))
		if err != nil || string(plain[8:]) != "jeton" || int64(binary.BigEndian.Uint64(plain)) != c.want.Unix() {
			t.Errorf("terme %v : %x, %v", c.term, plain, err)
		}
	}
}

// The images of the composer, by the tens of thousands that a 32 MB body holds: each looked up once,
// and the body read once, not once per image.
func TestComposerImagesAtScale(t *testing.T) {
	const n = 20_000
	var fields []string
	var html strings.Builder
	for i := range n {
		fields = append(fields, url.Values{"m": {"7"}, "p": {fmt.Sprint(i)}, "c": {fmt.Sprintf("img%d@exemple", i)}}.Encode())
		fmt.Fprintf(&html, `<img src="/ng/enligne/7/pj/%d">`, i)
	}
	s := testServer(t, demo.New(time.Now()), "")
	var source string
	var reused []mail.InlineReuse
	within(t, "reprises", 3*time.Second, func() { source, reused = s.inlineOfForm(fields, html.String()) })
	if len(reused) != n || strings.Contains(source, "/pj/") || !strings.Contains(source, `src="cid:img19999@exemple"`) {
		t.Errorf("%d reprises, corps %.200q", len(reused), source)
	}
	uploads := make([]string, n)
	for i := range uploads {
		uploads[i] = url.Values{"a": {fmt.Sprintf("u%d", i)}, "c": {fmt.Sprintf("img%d@exemple", i)}}.Encode()
	}
	var called strings.Builder
	for i := range n {
		fmt.Fprintf(&called, `<img src="cid:img%d@exemple">`, i)
	}
	var pasted []mail.InlineUpload
	uploads = append(uploads, url.Values{"a": {"autre"}, "c": {"img0@exemple"}}.Encode()) // the same image twice
	within(t, "images collées", 3*time.Second, func() { pasted = imagesOfForm(uploads, called.String()) })
	if len(pasted) != n {
		t.Errorf("%d images collées", len(pasted))
	}
}

// A contact group of tens of thousands of members: each address looked up once, whatever its case.
func TestGroupMembersAtScale(t *testing.T) {
	var members strings.Builder
	for i := range 40_000 {
		fmt.Fprintf(&members, "m%d@exemple.fr\n", i)
	}
	members.WriteString("M1@EXEMPLE.FR\n")
	form := url.Values{"groupe": {"1"}, "nomgroupe": {"Tous"}, "membres": {members.String()}}
	var c mail.Contact
	var pattern string
	within(t, "membres", 3*time.Second, func() { c, _, pattern = contactOfForm(formRequest(form)) })
	if pattern != "" || len(c.Members) != 40_000 {
		t.Errorf("%d membres, %q", len(c.Members), pattern)
	}
}

// Every route of the table exists: a name mistyped there would leave its route at formSmall.
func TestFormLimitsNameRoutes(t *testing.T) {
	s := testServer(t, demo.New(time.Now()), "")
	mux := s.routes()
	for pattern := range s.formLimits() {
		method, path, _ := strings.Cut(pattern, " ")
		r := httptest.NewRequest(method, regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(path, "x"), nil)
		if _, got := mux.Handler(r); got != pattern {
			t.Errorf("%s : la route trouvée est %q", pattern, got)
		}
	}
}

// A form beyond its route's bound is refused, 413, in words, and nothing of it is done; under the
// bound, it goes on.
func TestFormBounds(t *testing.T) {
	h, _ := serverSession(t)
	cookies := map[string]string{cookieSession: sealedSession("jeton-c@exemple.fr"), cookieCSRF: tokenCSRFTest}
	form := participantsForm(1)
	form.Set("description", strings.Repeat("x", formText))
	res, body := submit(t, h, http.MethodPost, "/ng/agenda/dispos", cookies, form, nil)
	if res.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(body, "dépasse 1 Mo") {
		t.Errorf("description de 1 Mo : %d %.200q", res.StatusCode, body)
	}
	form.Set("description", strings.Repeat("x", formText/2))
	if res, _ := submit(t, h, http.MethodPost, "/ng/agenda/dispos", cookies, form, nil); res.StatusCode != http.StatusOK {
		t.Errorf("description de 512 Ko : %d", res.StatusCode)
	}
	res, body = submit(t, h, http.MethodPost, "/ng/etiquettes", cookies, url.Values{"csrf": {tokenCSRFTest}, "nom": {strings.Repeat("x", formSmall)}}, nil)
	if res.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(body, "dépasse 64 Ko") {
		t.Errorf("étiquette de 64 Ko : %d %.200q", res.StatusCode, body)
	}
}

// With UseHTTPS, cookies are Secure and HSTS is sent, even when the proxy writes no
// X-Forwarded-Proto (Zimbra's templates empty it toward mailboxd).
func TestUseHTTPS(t *testing.T) {
	s, err := New(&withSession{Store: demo.New(time.Now())}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{false, true} {
		s.UseHTTPS(on)
		res, _ := get(t, s.Handler(), "/ng/connexion", nil)
		c := cookie(res, cookieCSRF)
		if c == nil || c.Secure != on || (res.Header.Get("Strict-Transport-Security") != "") != on {
			t.Errorf("https %v : cookie %+v, HSTS %q", on, c, res.Header.Get("Strict-Transport-Security"))
		}
	}
}

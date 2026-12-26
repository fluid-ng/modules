// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func server(t *testing.T) http.Handler {
	t.Helper()
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	s, err := New(demo.New(now), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	return s.Handler()
}

// wordsBlock is what a page gives its scripts: their words, in the page's language (i18n.js reads it).
var wordsBlock = regexp.MustCompile(`(?s)<script type="application/json" id="i18n">.*?</script>\n?`)

// withoutWords takes that block out of a page. The tests read a page for what it says to the person, and the
// words of the scripts, which carry the keys in English and their translations, would answer to any search for a word.
func withoutWords(body string) string { return wordsBlock.ReplaceAllString(body, "") }

// getWhole is get, the block of the scripts' words included.
func getWhole(t *testing.T, h http.Handler, url string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, url, nil)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Result().Body)
	return w.Result(), string(body)
}

func get(t *testing.T, h http.Handler, url string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	res, body := getWhole(t, h, url, headers)
	return res, withoutWords(body)
}

func TestHealthz(t *testing.T) {
	h := server(t)
	res, body := get(t, h, "/healthz", nil)
	if res.StatusCode != http.StatusOK || body != "ok\n" {
		t.Fatalf("/healthz : code %d, corps %q", res.StatusCode, body)
	}
	if len(res.Cookies()) != 0 {
		t.Errorf("/healthz pose des cookies : %v", res.Cookies())
	}
	// Under the prefix, the address is not the probe: nginx publishes only the prefix.
	if res, body := get(t, h, "/ng/healthz", nil); res.StatusCode == http.StatusOK && body == "ok\n" {
		t.Errorf("/ng/healthz répond comme la sonde")
	}
}

// /healthz/zimbra says whether the mail server answers the front, and if not, why.
func TestHealthzZimbra(t *testing.T) {
	s := testServer(t, demo.New(time.Now()), "")
	if res, body := get(t, s.Handler(), "/healthz/zimbra", nil); res.StatusCode != http.StatusOK || body != "ok\n" {
		t.Errorf("sans serveur à interroger : %d %q", res.StatusCode, body)
	}
	var answer error
	var deadline time.Duration
	s.CheckUpstream(func(ctx context.Context) error {
		d, _ := ctx.Deadline()
		deadline = time.Until(d)
		return answer
	})
	h := s.Handler()
	if res, body := get(t, h, "/healthz/zimbra", nil); res.StatusCode != http.StatusOK || body != "ok\n" {
		t.Errorf("Zimbra répond : %d %q", res.StatusCode, body)
	}
	if deadline <= 0 || deadline > 10*time.Second {
		t.Errorf("délai %v", deadline)
	}
	answer = errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority")
	res, body := get(t, h, "/healthz/zimbra", nil)
	if res.StatusCode != http.StatusServiceUnavailable || body != answer.Error()+"\n" {
		t.Errorf("Zimbra ne répond pas : %d %q", res.StatusCode, body)
	}
	if res, _ := get(t, h, "/ng/healthz/zimbra", nil); res.StatusCode == http.StatusServiceUnavailable {
		t.Error("la sonde répond sous le préfixe, que nginx publie")
	}
}

func TestBoxWholePage(t *testing.T) {
	res, body := get(t, server(t), "/ng/", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	for _, expected := range []string{"<!doctype html>", "Boîte de réception", "Planning des remplacements", `hx-get="/ng/d/2/m/1"`, "09:42"} {
		if !strings.Contains(body, expected) {
			t.Errorf("absent de la page : %q", expected)
		}
	}
}

func TestReadingFragmentHtmx(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2/m/2", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	if strings.Contains(body, "<!doctype html>") {
		t.Error("une requête htmx doit recevoir le fragment, pas la page")
	}
	if !strings.Contains(body, "Facture d’octobre à valider") || !strings.Contains(body, "facture-2026-1031.pdf") {
		t.Error("le fragment ne contient pas le message demandé")
	}
}

func TestReadingWithoutJavaScript(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2/m/2", nil)
	if !strings.Contains(body, "<!doctype html>") || !strings.Contains(body, "Facture d’octobre à valider") {
		t.Error("sans htmx, le lien doit donner la page entière avec le message ouvert")
	}
}

func TestMessageUnknown(t *testing.T) {
	res, _ := get(t, server(t), "/ng/d/2/m/999", nil)
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("code %d, attendu 404", res.StatusCode)
	}
}

func TestHeadersOfSecurity(t *testing.T) {
	res, _ := get(t, server(t), "/ng/", nil)
	csp := res.Header.Get("Content-Security-Policy")
	for _, d := range []string{"default-src 'self'", "script-src 'self'", "frame-ancestors 'none'", "object-src 'none'"} {
		if !strings.Contains(csp, d) {
			t.Errorf("CSP sans %q : %s", d, csp)
		}
	}
	if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
		t.Errorf("CSP trop permissive : %s", csp)
	}
	// Inline styles: none but the one WebKit puts inside a <select>.
	sum := sha256.Sum256([]byte("text-overflow:inherit"))
	if !strings.Contains(csp, "; style-src 'self'; style-src-attr 'unsafe-hashes' 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'; ") ||
		strings.Count(csp, "sha256-") != 1 || strings.Count(csp, "style-src") != 2 {
		t.Errorf("styles en ligne : %s", csp)
	}
	if res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff absent")
	}
}

func TestNoInlineStyleNorScript(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2/m/1", nil)
	if strings.Contains(body, ` style="`) {
		t.Error("attribut style en ligne : la CSP le bloquerait")
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, "onclick=") {
		t.Error("script en ligne : la CSP le bloquerait")
	}
}

func TestFilesStatic(t *testing.T) {
	h := server(t)
	for _, f := range []string{"/ng/static/front.css", "/ng/static/front.js", "/ng/static/htmx.min.js"} {
		if res, _ := get(t, h, f, nil); res.StatusCode != http.StatusOK {
			t.Errorf("%s : code %d", f, res.StatusCode)
		}
	}
}

func TestDates(t *testing.T) {
	s := &Server{now: func() time.Time { return time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC) }}
	scenario := map[time.Time]string{
		time.Date(2026, 11, 4, 9, 42, 0, 0, time.UTC):  "09:42",
		time.Date(2026, 11, 3, 18, 0, 0, 0, time.UTC):  "Hier",
		time.Date(2026, 11, 1, 18, 0, 0, 0, time.UTC):  "Dim.",
		time.Date(2026, 10, 12, 18, 0, 0, 0, time.UTC): "12 oct.",
	}
	for d, expected := range scenario {
		if got := s.when(french, d); got != expected {
			t.Errorf("quand(%s) = %q, attendu %q", d.Format(time.DateOnly), got, expected)
		}
	}
}

func TestPalette(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/palette?q=facture", map[string]string{"HX-Request": "true"})
	if strings.Contains(body, "<!doctype html>") {
		t.Error("la palette doit renvoyer un fragment")
	}
	if !strings.Contains(body, "<mark>Facture</mark> d’octobre à valider") {
		t.Errorf("message non trouvé ou non surligné :\n%s", body)
	}
	if !strings.Contains(body, `href="/ng/recherche?q=facture"`) {
		t.Error("l'action « rechercher partout » manque")
	}
	_, body = get(t, h, "/ng/palette?q=archi", nil)
	if !strings.Contains(body, `href="/ng/d/archive"`) {
		t.Error("le dossier Archives devrait être proposé")
	}
	_, body = get(t, h, "/ng/palette?q=zzzz", nil)
	if !strings.Contains(body, "Rechercher « zzzz » partout") {
		t.Error("même sans résultat, la recherche partout reste proposée")
	}
}

func TestPaletteEscapedQuery(t *testing.T) {
	_, body := get(t, server(t), "/ng/palette?q=%3Cscript%3Ealert(1)%3C%2Fscript%3E", nil)
	if strings.Contains(body, "<script>") {
		t.Error("la requête est réinjectée sans échappement")
	}
}

func TestSearch(t *testing.T) {
	_, body := get(t, server(t), "/ng/recherche?q=de:compta", nil)
	if !strings.Contains(body, "Recherche : de:compta") || !strings.Contains(body, "Facture d’octobre à valider") {
		t.Error("la recherche de: ne trouve pas le message de la comptabilité")
	}
	if strings.Contains(body, "Planning des remplacements") {
		t.Error("la recherche de: renvoie des messages d'autres expéditeurs")
	}
}

func TestHighlight(t *testing.T) {
	seg := highlight("Facture d’octobre", "FACTURÉ")
	if len(seg) != 2 || !seg[0].Mark || seg[0].Text != "Facture" || seg[1].Text != " d’octobre" {
		t.Errorf("surlignage sans casse ni accent incorrect : %+v", seg)
	}
	if seg := highlight("Réunion", "de:compta"); len(seg) != 1 || seg[0].Mark {
		t.Errorf("un opérateur ne doit pas être surligné : %+v", seg)
	}
}

// post sends an action, with or without a valid CSRF token.
func post(t *testing.T, h http.Handler, url, op, token string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, url, strings.NewReader("op="+op))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if token != "" {
		r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: token})
		r.Header.Set("X-CSRF-Token", token)
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Result().Body)
	return w.Result(), string(body)
}

const tokenTest = "0123456789abcdef0123456789abcdef0123456789"

func postWith(t *testing.T, h http.Handler, target, op, value, token string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	form := url.Values{"op": {op}, "cible": {value}}
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", token)
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: token})
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Result().Body)
	return w.Result(), string(body)
}

func TestActionWithoutTokenRefused(t *testing.T) {
	h := server(t)
	if res, _ := post(t, h, "/ng/d/2/m/1/action", "archive", "", nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : code %d, attendu 403", res.StatusCode)
	}
	if res, _ := post(t, h, "/ng/d/2/m/1/action", "archive", tokenTest, map[string]string{"Sec-Fetch-Site": "cross-site"}); res.StatusCode != http.StatusForbidden {
		t.Errorf("depuis un autre site : code %d, attendu 403", res.StatusCode)
	}
	if res, _ := post(t, h, "/ng/d/2/m/1/action", "effacer", tokenTest, nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("action inconnue : code %d, attendu 400", res.StatusCode)
	}
}

func TestArchiveMovesToNext(t *testing.T) {
	h := server(t)
	res, body := post(t, h, "/ng/d/2/m/1/action", "archive", tokenTest, map[string]string{"HX-Request": "true"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	if !strings.Contains(body, `hx-swap-oob="true"`) {
		t.Error("la liste et la barre latérale doivent revenir hors bande")
	}
	if strings.Contains(body, `href="/ng/d/2/m/1"`) {
		t.Error("le message archivé est encore dans la liste")
	}
	if res.Header.Get("HX-Push-Url") != "/ng/d/2/m/2" || !strings.Contains(body, "Facture d’octobre à valider") {
		t.Errorf("après archivage, le message suivant doit s'ouvrir (HX-Push-Url %q)", res.Header.Get("HX-Push-Url"))
	}
	_, body = get(t, h, "/ng/d/archive", nil)
	if !strings.Contains(body, "Planning des remplacements") {
		t.Error("le message n'est pas dans Archives")
	}
}

func serverAccount(t *testing.T) (*demo.Store, http.Handler) {
	t.Helper()
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	account := demo.New(now)
	s, err := New(account, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return account, s.Handler()
}

// Opening an unread conversation in a folder gives the reading at once, the mark left to the
// browser once it shows (data-lire-apres="0"); the browser's mark then gives the list. A whole page
// marks at once, as before.
func TestOpenMarkAsRead(t *testing.T) {
	account, h := serverAccount(t)
	headers := map[string]string{"HX-Request": "true", "HX-Target": "lecture"}
	_, body := get(t, h, "/ng/d/2/m/1", headers)
	if strings.Contains(body, `id="lignes"`) || !strings.Contains(body, `data-conv="1" data-lire-apres="0" data-nonlus="1"`) {
		t.Errorf("ouvrir un message non lu :\n%.400s", body)
	}
	if f, _ := account.Thread(t.Context(), "1", "2"); !f.Unread {
		t.Error("la lecture ne doit pas attendre la marque")
	}
	// The mark the browser asks: the two buttons out of band, nothing else; the row and the
	// counter follow in the browser (front:lu).
	res, body := sendScript(t, h, "/ng/d/2/m/1/action", "/ng/d/2/m/1", url.Values{"op": {"read"}, "auto": {"1"}})
	if res.StatusCode != http.StatusOK || res.Header.Get("HX-Reswap") != "none" || res.Header.Get("HX-Trigger") != `{"front:lu":{"conv":"1","dossier":"2"}}` ||
		strings.Contains(body, `id="lignes"`) || strings.Contains(body, `id="lateral"`) || len(body) > 2000 ||
		!strings.Contains(body, `<button id="bouton-lu" class="ibtn" type="button" hx-post="/ng/d/2/m/1/action" hx-vals='{"op":"!read"}'`) ||
		!strings.Contains(body, `hx-swap-oob="outerHTML:#lignes .ligne-marque[data-lu='1']"`) || !strings.Contains(body, `data-lu="1" data-op="!read"`) {
		t.Errorf("la marque du navigateur : %d %v %d octets\n%s", res.StatusCode, res.Header, len(body), body)
	}
	if f, _ := account.Thread(t.Context(), "1", "2"); f.Unread {
		t.Error("le message ouvert est encore non lu")
	}
	if _, body = get(t, h, "/ng/d/2/m/1", headers); strings.Contains(body, `id="lignes"`) || strings.Contains(body, "data-lire-apres") {
		t.Error("rouvrir un message déjà lu ne doit renvoyer que le panneau de lecture")
	}
	// A whole page marks at once, as does the update after a send (maj=1).
	for _, c := range []struct{ id, path string }{{"2", "/ng/d/2/m/2"}, {"7", "/ng/d/2/m/7?maj=1"}} {
		if f, _ := account.Thread(t.Context(), c.id, "2"); !f.Unread {
			t.Fatalf("%s doit être non lu au départ", c.id)
		}
		hd := map[string]string(nil)
		if strings.Contains(c.path, "maj=1") {
			hd = headers
		}
		get(t, h, c.path, hd)
		if f, _ := account.Thread(t.Context(), c.id, "2"); f.Unread {
			t.Errorf("%s : marqué aussitôt", c.path)
		}
	}
}

// The mark the browser asks by itself, refused on a share read only, says nothing; asked by the
// button, the refusal is said.
func TestAutoReadRefused(t *testing.T) {
	s, err := New(readOnly{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	if res, _ := sendScript(t, h, "/ng/d/2/m/1/action", "/ng/d/2/m/1", url.Values{"op": {"read"}, "auto": {"1"}}); res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Reswap") != "none" {
		t.Errorf("marque automatique : %d", res.StatusCode)
	}
	if res, _ := sendScript(t, h, "/ng/d/2/m/1/action", "/ng/d/2/m/1", url.Values{"op": {"read"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("bouton : %d", res.StatusCode)
	}
	if res, _ := sendScript(t, h, "/ng/d/2/m/1/action", "/ng/d/2/m/1", url.Values{"op": {"flag"}, "auto": {"1"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("autre action : %d", res.StatusCode)
	}
}

// readOnly is the demo of a share read only: every action is refused.
type readOnly struct{ *demo.Store }

func (readOnly) Act(context.Context, string, mail.Action, string) error { return mail.ErrRefused }

func TestThreadOpenedOnLastMessage(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2/m/3", nil)
	if n := strings.Count(body, `<details class="msg`); n != 3 {
		t.Errorf("%d messages dans le fil, attendu 3", n)
	}
	if !strings.Contains(body, "je réserve la salle du premier étage") {
		t.Error("le dernier message doit être ouvert")
	}
	if strings.Contains(body, "avant la fin du mois") {
		t.Error("les messages précédents restent repliés")
	}
	for _, expected := range []string{`hx-get="/ng/d/2/m/3/msg/31"`, `hx-trigger="toggle once"`, `href="/ng/d/2/m/3/msg/31"`,
		"Il faut caler la formation sécurité des nouveaux arrivants.", `data-action="deplier"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("absent du fil : %q", expected)
		}
	}
}

func TestSingleMessageWithoutUnfoldAll(t *testing.T) {
	if _, body := get(t, server(t), "/ng/d/2/m/1", nil); strings.Contains(body, `data-action="deplier"`) {
		t.Error("rien à déplier dans un fil d'un seul message")
	}
}

func TestUnfoldMessage(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/d/2/m/3/msg/31", map[string]string{"HX-Request": "true"})
	if strings.Contains(body, "<!doctype html>") || strings.Contains(body, "<details") {
		t.Errorf("htmx attend le contenu seul : %s", body)
	}
	if !strings.Contains(body, "avant la fin du mois") || !strings.Contains(body, "Cc : ressources humaines") {
		t.Error("contenu du message absent")
	}
	if res, _ := get(t, h, "/ng/d/2/m/3/msg/999", map[string]string{"HX-Request": "true"}); res.StatusCode != http.StatusNotFound {
		t.Errorf("message inconnu : code %d, attendu 404", res.StatusCode)
	}
}

func TestUnfoldWithoutJavaScript(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2/m/3/msg/31", nil)
	if !strings.Contains(body, "<!doctype html>") {
		t.Error("sans htmx, le lien doit donner la page entière")
	}
	if !strings.Contains(body, "avant la fin du mois") || !strings.Contains(body, "je réserve la salle du premier étage") {
		t.Error("le message demandé et le dernier doivent être ouverts tous les deux")
	}
}

func TestUnreadHoldsAfterAction(t *testing.T) {
	account, h := serverAccount(t)
	get(t, h, "/ng/d/2/m/1", nil)
	post(t, h, "/ng/d/2/m/1/action", "!read", tokenTest, map[string]string{"HX-Request": "true"})
	if f, _ := account.Thread(t.Context(), "1", "2"); !f.Unread {
		t.Error("« non lu » ne doit pas être annulé par le panneau qui se réaffiche")
	}
}

func TestArchiveOpensReallyNext(t *testing.T) {
	account, h := serverAccount(t)
	_, body := post(t, h, "/ng/d/2/m/1/action", "archive", tokenTest, map[string]string{"HX-Request": "true"})
	if f, _ := account.Thread(t.Context(), "2", "2"); f.Unread {
		t.Error("la conversation suivante est affichée : elle doit passer à lu")
	}
	if !strings.Contains(body, `Boîte de réception</span><span class="compte">1<`) {
		t.Error("compteur de la boîte : des 3 non lus, il reste 1 (un archivé, un ouvert)")
	}
}

func TestCleanup(t *testing.T) {
	rawSource := `<p onclick="x()">Bonjour <script>alert(1)</script><a href="javascript:alert(2)">lien</a>` +
		`<a href="https://exemple.fr/page">site</a><img src="https://pisteur.exemple/p.gif" onerror="alert(3)">` +
		`<img src="cid:logo@x"><style>body{display:none}</style><form action="https://x"><input></form></p>`
	propre, blocked := lecture.Clean(rawSource, false)
	for _, forbidden := range []string{"<script", "onclick", "onerror", "javascript:", "<style", "<form", "<input", "pisteur.exemple"} {
		if strings.Contains(propre, forbidden) {
			t.Errorf("reste %q dans %s", forbidden, propre)
		}
	}
	if !blocked.Blocked || blocked.Pixels != 0 {
		t.Errorf("l'image distante retirée doit être signalée : %+v", blocked)
	}
	if !strings.Contains(propre, `src="cid:logo@x"`) || !strings.Contains(propre, `rel="nofollow noreferrer noopener"`) {
		t.Errorf("image cid: ou rel des liens absent : %s", propre)
	}
	with, _ := lecture.Clean(rawSource, true)
	if !strings.Contains(with, "pisteur.exemple") || strings.Contains(with, "onerror") {
		t.Errorf("images demandées : l'image doit revenir, sans son gestionnaire : %s", with)
	}
}

func TestSheets(t *testing.T) {
	rawSource := `<html><head><style><!-- p.MsoNormal {margin:0cm; mso-pagination:widow-orphan}
@import url(https://pisteur.exemple/a.css);
@font-face {font-family: X; src: url(https://pisteur.exemple/f.woff)}
.fond {background: url(https://pisteur.exemple/p.png); color: red}
.danger {width: expression(alert(1)); behavior: url(x.htc)}
@media (max-width: 600px) { .bloc {width: 100%} }
--></style></head><body><p class="MsoNormal">Bonjour</p></body></html>`
	f := lecture.Sheets(rawSource, false)
	for _, expected := range []string{"p.MsoNormal", "margin: 0cm", "@media (max-width: 600px)", ".bloc", "color: red"} {
		if !strings.Contains(f, expected) {
			t.Errorf("absent : %q dans %s", expected, f)
		}
	}
	for _, forbidden := range []string{"pisteur", "@import", "font-face", "expression", "behavior", "mso-", "<"} {
		if strings.Contains(f, forbidden) {
			t.Errorf("reste %q dans %s", forbidden, f)
		}
	}
	if with := lecture.Sheets(rawSource, true); !strings.Contains(with, "pisteur.exemple/p.png") {
		t.Errorf("images demandées : l'url doit revenir : %s", with)
	}
	if propre, _ := lecture.Clean(rawSource, false); !strings.Contains(propre, `class="MsoNormal"`) {
		t.Errorf("la classe doit rester pour que le style s'applique : %s", propre)
	}
	if letterCase := lecture.Sheets(`<style>a{color:red}</style><script>x</script><style>p{margin:0}</style>`, false); !strings.Contains(letterCase, "a {") || !strings.Contains(letterCase, "p {") {
		t.Errorf("plusieurs <style> : %s", letterCase)
	}
}

func TestSimple(t *testing.T) {
	scenario := []struct {
		html   string
		awaits bool
	}{
		{`<div style="font-family: arial; color: #000000">Bonjour</div>`, true},
		{`<p>Bonjour</p>`, true},
		{`<div style="color: rgb(0, 0, 0)">Bonjour</div>`, true},
		{`<div style="background-color: #eef">Bonjour</div>`, false},
		{`<table><tr><td>x</td></tr></table>`, true},
		{`<img src="cid:logo">`, true},
		{`<p style="color: #333333">Bonjour</p>`, true},
		{`<p style="color: rgb(51, 51, 51)">Bonjour</p>`, true},
		{`<p style="color: red">x</p>`, false},
		{`<table bgcolor="#EEF2FF"><tr><td>x</td></tr></table>`, false},
		{`<p style="color: #3B5BDB">x</p>`, false},
		{`<font face="Helvetica" size="3" color="#000000">De : Claire</font>`, true},
		{`<font color=black>x</font>`, true},
		{`<font face="Helvetica" style="font-family: 'Apple Color Emoji'">x</font>`, true},
		{`<p>Le background du color: rouge</p>`, true},
		{`<font face="Helvetica" color=red>x</font>`, false},
		{`<font face="Helvetica" color="#ff0000">x</font>`, false},
	}
	for _, c := range scenario {
		if got := lecture.Simple(c.html, ""); got != c.awaits {
			t.Errorf("%s : %v", c.html, got)
		}
	}
}

// Utility classes carry punctuation. Dropping them would show what the mail hides.
func TestUtilityClassesSurvive(t *testing.T) {
	rawSource := `<style>.\!hidden{display:none!important}.w-\[512px\]{width:512px}</style>` +
		`<td class="!hidden">preview</td><table class="w-[512px] mx-auto md:!w-full"><tr><td>x</td></tr></table>` +
		`<p class="a&quot;><b>b" id="bad id!">y</p>`
	propre, _ := lecture.Clean(rawSource, false)
	for _, want := range []string{`class="!hidden"`, `class="w-[512px] mx-auto md:!w-full"`} {
		if !strings.Contains(propre, want) {
			t.Errorf("%s lost: %s", want, propre)
		}
	}
	if strings.Contains(propre, "<b>") || strings.Contains(propre, "bad id") {
		t.Errorf("a class must not escape its attribute, and ids stay filtered: %s", propre)
	}
	if f := lecture.Sheets(rawSource, false); !strings.Contains(f, `.\!hidden`) || !strings.Contains(f, "display: none !important") {
		t.Errorf("stylesheet: %s", f)
	}
}

// One broken rule must not take the stylesheet with it.
func TestBrokenRuleKeepsTheOthers(t *testing.T) {
	got := lecture.Sheets(`<style>.a{color:green}.b{{color:red}}.c{color:blue}@media (max-width:480px){.d{width:100%}}</style>`, false)
	for _, want := range []string{".a {", ".c {", ".d {"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s lost: %q", want, got)
		}
	}
}

// overflow-wrap: anywhere lets a table column shrink to one letter: only plain mail may have it.
func TestDesignedMailKeepsItsColumns(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2/m/7/msg/7/corps", nil)
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, "overflow-wrap: anywhere") && !strings.HasPrefix(line, "html.simple body") {
			t.Errorf("only plain mail may break anywhere: %s", line)
		}
	}
	if !strings.Contains(body, "overflow-wrap: break-word") {
		t.Error("long words must still wrap")
	}
}

// A page kept by htmx would survive logout, in clear, for the next account on this browser.
func TestPagesStayOutOfTheBrowser(t *testing.T) {
	h := server(t)
	for _, path := range []string{"/ng/d/2", "/ng/agenda", "/ng/contacts", "/ng/taches", "/ng/fichiers"} {
		res, body := get(t, h, path, nil)
		for res.StatusCode == http.StatusSeeOther || res.StatusCode == http.StatusFound {
			res, body = get(t, h, res.Header.Get("Location"), nil)
		}
		if !strings.Contains(body, `"historyCacheSize":0`) {
			t.Errorf("%s (%d): htmx keeps pages in localStorage", path, res.StatusCode)
		}
	}
}

// originalStore serves a body as a mail server would: filtered through GetMsg, intact as a part.
type originalStore struct {
	*demo.Store
	body     []byte
	ctype    string
	err      error
	filtered string // what GetMsg gives; « <p>filtered</p> » when empty
}

func (s *originalStore) Message(ctx context.Context, id string) (*mail.Message, error) {
	m, err := s.Store.Message(ctx, id)
	if err != nil {
		return nil, err
	}
	c := *m
	c.HTML, c.HTMLParts = "<p>filtered</p>", []string{"2"}
	if s.filtered != "" {
		c.HTML = s.filtered
	}
	return &c, nil
}

func (s *originalStore) AttachmentBlob(context.Context, string, string) (*mail.AttachmentBlob, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &mail.AttachmentBlob{Type: s.ctype, Body: io.NopCloser(bytes.NewReader(s.body))}, nil
}

func bodyFrom(t *testing.T, store mail.Store) string {
	t.Helper()
	s, err := New(store, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	_, body := get(t, s.Handler(), "/ng/d/2/m/7/msg/7/corps", nil)
	return body
}

func TestBodyIsTheOriginal(t *testing.T) {
	store := &originalStore{Store: demo.New(time.Now()), ctype: "text/html; charset=iso-8859-1",
		body: []byte("<style>.x{font-size:.875rem;border-radius:8px}</style><div class=\"x\" style=\"width:calc(100% - 8px);color:rgba(0,0,0,.5)\">caf\xe9</div>")}
	body := bodyFrom(t, store)
	for _, want := range []string{"café", "font-size: .875rem", "border-radius: 8px", "calc(100% - 8px)", "rgba(0,0,0,.5)"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q lost: %.900s", want, body)
		}
	}
	if strings.Contains(body, "filtered") {
		t.Error("the filtered version was shown")
	}
}

// A part with no charset, or with US-ASCII, in its header and in its <meta>, whose bytes are valid UTF-8, is read as UTF-8 (« gérer », not
// « gÃ©rer »); a part that declares another charset, in its header or in its <meta> (the HTML's order: header, <meta>, detection), or whose bytes
// are not UTF-8, is read as before.
func TestBodyWithoutCharsetInUTF8(t *testing.T) {
	for name, c := range map[string]struct{ ctype, body, want, not string }{
		"none":                 {"text/html", "<p>g\u00e9rer \u2014 d\u00e9j\u00e0</p>", "gérer — déjà", "gÃ©rer"},
		"empty type":           {"", "<p>g\u00e9rer</p>", "gérer", "gÃ©rer"},
		"us-ascii":             {"text/html; charset=us-ascii", "<p>g\u00e9rer</p>", "gérer", "gÃ©rer"},
		"upper case":           {"text/html; charset=\"US-ASCII\"", "<p>g\u00e9rer</p>", "gérer", "gÃ©rer"},
		"late high byte":       {"text/html", "<p>" + strings.Repeat("a", 2000) + " g\u00e9rer</p>", "gérer", "gÃ©rer"},
		"meta 8 bits":          {"text/html", "<meta charset=\"windows-1252\"><p>g\u00e9rer</p>", "gÃ©rer", "<p>gérer"},
		"meta http-equiv":      {"text/html", "<meta http-equiv=\"Content-Type\" content=\"text/html; charset=windows-1252\"><p>g\u00e9rer</p>", "gÃ©rer", "<p>gérer"},
		"meta upper case":      {"text/html", "<META CHARSET=windows-1252><p>g\u00e9rer</p>", "gÃ©rer", "<p>gérer"},
		"us-ascii, meta utf-8": {"text/html; charset=us-ascii", "<meta charset=\"utf-8\"><p>g\u00e9rer</p>", "gérer", "gÃ©rer"},
		"meta us-ascii":        {"text/html; charset=us-ascii", "<meta charset=\"windows-1252\"><p>g\u00e9rer</p>", "gÃ©rer", "<p>gérer"},
		"meta utf-8":           {"text/html", "<meta charset=\"utf-8\"><p>g\u00e9rer</p>", "gérer", "gÃ©rer"},
		"meta late":            {"text/html", "<p>" + strings.Repeat("a", 1100) + "</p><meta charset=\"windows-1252\"><p>g\u00e9rer</p>", "gérer", "gÃ©rer"},
		"iso-2022-jp":          {"text/html", "<meta charset=\"iso-2022-jp\"><p>\x1b$B$3$s$K$A$O\x1b(B</p>", "こんにちは", "\x1b"},
		"not utf-8":            {"text/html", "<p>caf\xe9</p>", "café", "\ufffd"},
		"declared latin1":      {"text/html; charset=iso-8859-1", "<p>g\u00e9rer</p>", "gÃ©rer", "<p>gérer"},
		"declared utf-8":       {"text/html; charset=utf-8", "<p>g\u00e9rer</p>", "gérer", "gÃ©rer"},
	} {
		store := &originalStore{Store: demo.New(time.Now()), ctype: c.ctype, body: []byte(c.body)}
		body := bodyFrom(t, store)
		if !strings.Contains(body, c.want) || strings.Contains(body, c.not) {
			t.Errorf("%s: %.600s", name, body)
		}
	}
}

func TestBodyFallsBackOnTheFilteredVersion(t *testing.T) {
	for name, store := range map[string]*originalStore{
		"unreadable": {Store: demo.New(time.Now()), err: errors.New("no")},
		"too large":  {Store: demo.New(time.Now()), ctype: "text/html; charset=utf-8", body: make([]byte, maxOriginalBody+1)},
		// a byte of windows-1252 takes three once decoded: the bound is on the text, and a copy of it is not made
		"too large decoded": {Store: demo.New(time.Now()), ctype: "text/html; charset=windows-1252", body: bytes.Repeat([]byte{0x80}, 3<<20)},
	} {
		if body := bodyFrom(t, store); !strings.Contains(body, "filtered") {
			t.Errorf("%s: %.300s", name, body)
		}
	}
}

// Zimbra's filter no longer stands in front of what follows: this list is the barrier.
func TestOriginalBodyStaysHarmless(t *testing.T) {
	rawSource := `<script>alert(1)</script><img src="x" onerror="alert(2)"><a href="javascript:alert(3)">a</a>` +
		`<iframe src="https://t.test/"></iframe><form action="https://t.test/"><input name="p"></form>` +
		`<svg onload="alert(4)"><animate attributeName="onload" to="alert(6)"/><feImage href="https://t.test/f.gif"/></svg>` +
		`<math><mtext><table><mglyph><style><img src=x onerror=alert(7)></style></math>` +
		`<noscript><p title="</noscript><img src=x onerror=alert(8)>"></noscript>` +
		`<base href="https://t.test/"><meta http-equiv="refresh" content="0;url=https://t.test/">` +
		`<div style="width:expression(alert(5));behavior:url(x.htc);background:url(https://t.test/p.gif);color:red;-moz-binding:url(x)">b</div>` +
		`<div style="background:u\72l(https://t.test/q.gif);color:blue">c</div><td background="https://t.test/r.gif">d</td>`
	propre, _ := lecture.Clean(rawSource, false)
	for _, bad := range []string{"script", "onerror", "javascript", "iframe", "<form", "<input", "onload", "<base", "<meta",
		"expression", "behavior", "binding", "<svg", "animate", "feimage", "<math", "<noscript", "url(", "t.test", "\\72"} {
		if strings.Contains(strings.ToLower(propre), bad) {
			t.Errorf("%q survived: %s", bad, propre)
		}
	}
	if !strings.Contains(propre, "color: red") || !strings.Contains(propre, "color: blue") {
		t.Errorf("the harmless part must stay: %s", propre)
	}
	if with, _ := lecture.Clean(`<div style="background:url(https://t.test/p.gif)">b</div>`, true); !strings.Contains(with, "url(https://t.test/p.gif)") {
		t.Errorf("images asked for: %s", with)
	}
}

// A minute in x/net before v0.62.0 (GO-2026-6860), for 8 MB of text cut by tags the parser ignores:
// the time grew with the square of the length. It is measured against itself, not against the clock,
// which a loaded machine or the race detector stretches: eight times the text costs about eight times
// the time, about forty with the old parser (v0.61.0, measured), thirty under the race detector. The
// best of three runs leaves out a pause of the machine.
func TestHTMLParsingStaysLinear(t *testing.T) {
	cost := func(size int) time.Duration {
		text := strings.Repeat("--<td>", size/6)
		best := time.Duration(math.MaxInt64)
		for range 3 {
			start := time.Now()
			inText(text)
			foldQuoted(context.Background(), text)
			best = min(best, time.Since(start))
		}
		return best
	}
	small, large := cost(256<<10), cost(2<<20)
	t.Logf("%v for 256 KB, %v for 2 MB", small, large)
	if large > 16*small {
		t.Fatalf("not linear: %v for 256 KB, %v for 2 MB", small, large)
	}
}

func TestReasonableCSSCostsLittle(t *testing.T) {
	for name, text := range map[string]string{
		"minified":   strings.Repeat("a{background:url(x.png)}", 2000),
		"data url":   "background:url(data:image/png;base64," + strings.Repeat("A", 1<<20) + ")",
		"long sheet": strings.Repeat("p { margin: 0 0 8px; color: #333333; }\n", 5000),
		"cjk font":   `font-family:\5b8b\4f53,\5FAE\8F6F\96C5\9ED1,sans-serif`,
	} {
		if work := lecture.CSSWork(text); work > lecture.MaxCSSWork/2 {
			t.Errorf("%s: %d", name, work)
		}
	}
}

func TestReasonableStylesheetsPass(t *testing.T) {
	long := "/*" + strings.Repeat("licence ", 2000) + "*/"
	got := lecture.Sheets("<style>"+long+`.a{background:url(data:image/png;base64,`+strings.Repeat("A", 1<<16)+`)}@media (max-width:480px){@media print{.b{color:red}}}</style>`, true)
	if !strings.Contains(got, ".a {") || !strings.Contains(got, ".b {") {
		t.Errorf("%.200s", got)
	}
}

// The composer is the application's own page: nothing of a mail may pass for one of our elements.
func TestComposerTakesNoIdsOrClasses(t *testing.T) {
	got := lecture.PolicyDraft.Sanitize(`<div id="r-texte" class="ligne">a</div><span class="signature">b</span><div class="signature">c</div>`)
	if strings.Contains(got, "r-texte") || strings.Contains(got, "ligne") || strings.Contains(got, `<span class`) {
		t.Errorf("%s", got)
	}
	if !strings.Contains(got, `<div class="signature">c`) {
		t.Errorf("the composer's own mark is lost: %s", got)
	}
}

// Every line of hostile-mail.txt is a way in that some webmail has known: scripts, mutation XSS,
// SVG animate and feImage, remote loads through var() or escapes. The file also runs in a real
// browser, under the real CSP: see docs/webmail/securite-html.md in Fluid-NG.
func TestHostileMailCorpus(t *testing.T) {
	raw, err := os.ReadFile("testdata/hostile-mail.txt")
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for _, tag := range strings.Fields(`p br hr div span center font h1 h2 h3 h4 h5 h6 b strong i em u s strike del ins sub sup small big mark
		blockquote pre code kbd q cite abbr ul ol li dl dt dd table thead tbody tfoot tr td th caption colgroup col
		section article header footer aside main nav figure figcaption a img`) {
		allowed[tag] = true
	}
	for _, payload := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		rawSource := strings.NewReplacer("LEAK", "https://leak.test/x", "XSS", "https://xss.test/x").Replace(payload)
		propre, _ := lecture.Clean(rawSource, false)
		sheet := strings.ToLower(lecture.Sheets(rawSource, false))
		if strings.Contains(sheet, "leak.test") || lecture.Loads.MatchString(sheet) {
			t.Errorf("stylesheet loads something: %s\n-> %s", payload, sheet)
		}
		z := html.NewTokenizer(strings.NewReader(propre))
		for tt := z.Next(); tt != html.ErrorToken; tt = z.Next() {
			if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
				continue
			}
			tag := z.Token()
			if !allowed[tag.Data] {
				t.Errorf("<%s> survived: %s", tag.Data, payload)
			}
			for _, a := range tag.Attr {
				value := strings.ToLower(a.Val)
				switch {
				case strings.HasPrefix(a.Key, "on"), a.Key == "srcset", a.Key == "ping", a.Key == "background", strings.HasPrefix(a.Key, "xlink"):
					t.Errorf("%s survived: %s", a.Key, payload)
				case a.Key == "href" && !strings.HasPrefix(value, "https://"):
					t.Errorf("href %q survived: %s", a.Val, payload)
				case a.Key == "style" && (lecture.Loads.MatchString(value) || strings.Contains(value, "expression")):
					t.Errorf("style %q survived: %s", a.Val, payload)
				case a.Key == "src" && value != "":
					t.Errorf("src %q survived: %s", a.Val, payload)
				}
			}
		}
	}
}

// A quoted mail enters the page of the application, outside the frame: nothing of the corpus may
// run, load, or pass for a part of the interface there.
func TestHostileMailInTheComposer(t *testing.T) {
	raw, err := os.ReadFile("testdata/hostile-mail.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		rawSource := strings.NewReplacer("LEAK", "https://leak.test/x", "XSS", "https://xss.test/x").Replace(payload)
		for name, policy := range map[string]*bluemonday.Policy{"reply": lecture.PolicyCompose, "draft": lecture.PolicyDraft} {
			z := html.NewTokenizer(strings.NewReader(sanitize(policy, rawSource)))
			for tt := z.Next(); tt != html.ErrorToken; tt = z.Next() {
				if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
					continue
				}
				tag := z.Token()
				if tag.Data == "img" {
					t.Errorf("%s: an image survived: %s", name, payload)
				}
				for _, a := range tag.Attr {
					value := strings.ToLower(a.Val)
					switch {
					case strings.HasPrefix(a.Key, "on"), a.Key == "id", a.Key == "name", a.Key == "class", a.Key == "src", a.Key == "srcset":
						t.Errorf("%s: %s survived: %s", name, a.Key, payload)
					case strings.Contains(value, "javascript"), a.Key == "style" && lecture.Loads.MatchString(value):
						t.Errorf("%s: %s=%q survived: %s", name, a.Key, a.Val, payload)
					}
				}
			}
		}
	}
}

func TestDarkVariantsAreLeftOut(t *testing.T) {
	got := lecture.Sheets(`<style>@media (prefers-color-scheme: dark){.a{color:white}}@media (max-width:480px){.b{width:100%}}</style>`, false)
	if strings.Contains(got, ".a") || !strings.Contains(got, ".b") {
		t.Errorf("stylesheet: %q", got)
	}
}

func TestSheetInThemeDark(t *testing.T) {
	h := server(t)
	if _, body := get(t, h, "/ng/d/2/m/7", nil); !strings.Contains(body, `class="corps-html feuille"`) {
		t.Error("une lettre aux couleurs imposées garde sa feuille, assombrie par le thème")
	}
	if !hasItsSheet(`<html><head><style>.x{background-color:#eef}</style></head><body><p class="x">y</p></body></html>`) {
		t.Error("les couleurs d'un <style> comptent aussi")
	}
	if hasItsSheet(`<div style="font-family: arial; color: #000000">Bonjour<img src="cid:s"></div>`) {
		t.Error("un mail ordinaire suit le thème")
	}
}

func TestFoldQuoted(t *testing.T) {
	scenario := []struct {
		name, html string
		folded     bool
		visible    string
	}{
		{"gmail", `<div>Ma réponse</div><div class="gmail_quote"><div class="gmail_attr">Le mar. a écrit :</div><blockquote>Avant</blockquote></div>`, true, "Ma réponse"},
		{"zimbra", `<div>Ma réponse</div><hr id="zwchr"><div>De: x</div><div>Avant</div>`, true, "Ma réponse"},
		{"outlook", `<div>Ma réponse</div><div id="divRplyFwdMsg">De : x</div><div>Avant</div>`, true, "Ma réponse"},
		{"thunderbird", `<p>Ma réponse</p><div class="moz-cite-prefix">Le 3 a écrit :</div><blockquote>Avant</blockquote>`, true, "Ma réponse"},
		{"apple", `<div>Ma réponse</div><div>Le 3 nov. à 10:00, Marc a écrit :</div><blockquote>Avant</blockquote>`, true, "Ma réponse"},
		{"citation au milieu", `<p>Il a dit :</p><blockquote>Une phrase</blockquote><p>Je ne suis pas d'accord.</p>`, false, ""},
		{"rien que la citation", `<blockquote>Avant</blockquote>`, false, ""},
		{"transfert", `<div>Pour info</div><div class="gmail_quote">---------- Forwarded message ---------<br>De: x</div>`, false, ""},
		{"sans citation", `<p>Bonjour</p>`, false, ""},
	}
	for _, c := range scenario {
		t.Run(c.name, func(t *testing.T) {
			got := foldQuoted(context.Background(), c.html)
			if strings.Contains(got, "<details") != c.folded {
				t.Fatalf("replié attendu : %v : %s", c.folded, got)
			}
			if c.folded {
				before, _, _ := strings.Cut(got, "<details")
				if !strings.Contains(before, c.visible) || strings.Contains(before, "Avant") {
					t.Errorf("la citation doit passer dans le <details> : %s", got)
				}
			}
		})
	}
}

func TestFilters(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/d/2?f=nonlu", nil)
	if !strings.Contains(body, "Planning des remplacements") || strings.Contains(body, "Contrat de prestation") {
		t.Error("le filtre non lus doit écarter les conversations lues")
	}
	if !strings.Contains(body, `href="/ng/d/2/m/1?f=nonlu"`) || !strings.Contains(body, `class="chip on"`) {
		t.Error("le filtre doit suivre les liens et se voir")
	}
	if _, body = get(t, h, "/ng/d/2?f=pj", nil); strings.Contains(body, "Formation sécurité") || !strings.Contains(body, "Facture d’octobre") {
		t.Error("filtre pièces jointes")
	}
	if _, body = get(t, h, "/ng/d/2?f=nimportequoi", nil); !strings.Contains(body, "Formation sécurité") {
		t.Error("un filtre inconnu ne filtre rien")
	}
}

func TestQuotaAndAvatars(t *testing.T) {
	_, body := get(t, server(t), "/ng/", nil)
	if !strings.Contains(body, "2,4 Go utilisés sur 10,0 Go") {
		t.Error("quota absent")
	}
	if !strings.Contains(body, `class="av av-c`) {
		t.Error("les avatars doivent porter une teinte")
	}
}

func TestAttachmentSafe(t *testing.T) {
	h := server(t)
	res, _ := get(t, h, "/ng/d/2/m/6/msg/6/pj/2", nil)
	if ct := res.Header.Get("Content-Type"); ct != "image/png" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("image en ligne : %s, CSP %s", ct, res.Header.Get("Content-Security-Policy"))
	}
	if res, _ = get(t, h, "/ng/d/2/m/6/msg/6/pj/2?telecharger=1", nil); !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("téléchargement : %s", res.Header.Get("Content-Disposition"))
	}
	res, _ = get(t, h, "/ng/d/2/m/1/msg/1/pj/2", nil)
	if res.Header.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("un type non affichable part en téléchargement : %v", res.Header)
	}
	if res, _ = get(t, h, "/ng/d/2/m/1/msg/1/pj/99", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("pièce inconnue : %d", res.StatusCode)
	}
}

func TestLinkImages(t *testing.T) {
	got := linkImages(`<img src="cid:logo@x"><img src="cid:inconnu">`, "/ng/d/2/m/7/msg/7", map[string]string{"logo@x": "2.1"})
	if !strings.Contains(got, `src="/ng/d/2/m/7/msg/7/pj/2.1"`) || !strings.Contains(got, `src="cid:inconnu"`) {
		t.Error(got)
	}
	_, body := get(t, server(t), "/ng/d/2/m/7/msg/7/corps", nil)
	if !strings.Contains(body, `src="/ng/d/2/m/7/msg/7/pj/3"`) {
		t.Error("l'image du corps doit pointer vers sa partie")
	}
}

func TestMoveAndTag(t *testing.T) {
	account, h := serverAccount(t)
	in := map[string]string{"HX-Request": "true"}
	if res, _ := postWith(t, h, "/ng/d/2/m/1/action", "tag", "", tokenTest, in); res.StatusCode != http.StatusBadRequest {
		t.Errorf("étiqueter sans cible : %d", res.StatusCode)
	}
	postWith(t, h, "/ng/d/2/m/2/action", "tag", "RH", tokenTest, in)
	if f, _ := account.Thread(t.Context(), "2", "2"); len(f.Tags) != 2 || f.Tags[1] != (mail.Tag{Name: "RH", Color: "vert"}) {
		t.Errorf("étiquette : %+v", f.Tags)
	}
	_, body := postWith(t, h, "/ng/d/2/m/1/action", "move", "257", tokenTest, in)
	if strings.Contains(body, `href="/ng/d/2/m/1"`) {
		t.Error("déplacée, la conversation doit quitter la liste")
	}
	if _, body = get(t, h, "/ng/d/257", nil); !strings.Contains(body, "Planning des remplacements") {
		t.Error("la conversation n'est pas dans le dossier cible")
	}
	postWith(t, h, "/ng/d/2/m/7/action", "spam", "", tokenTest, in)
	if _, body = get(t, h, "/ng/d/4", nil); !strings.Contains(body, "Lettre d’information") {
		t.Error("indésirable")
	}
}

func TestGestureMobileRestOnList(t *testing.T) {
	h := server(t)
	form := url.Values{"op": {"archive"}, "liste": {"1"}}
	r := httptest.NewRequest(http.MethodPost, "/ng/d/2/m/3/action", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("HX-Request", "true")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Header().Get("HX-Push-Url") != "" || strings.Contains(w.Body.String(), `class="fil"`) {
		t.Errorf("le geste ne doit ouvrir aucune conversation : %q", w.Header().Get("HX-Push-Url"))
	}
	if !strings.Contains(w.Body.String(), `id="lignes"`) || strings.Contains(w.Body.String(), `href="/ng/d/2/m/3"`) {
		t.Error("la liste doit revenir sans la conversation archivée")
	}
}

func TestElementsMobiles(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2/m/3", nil)
	for _, expected := range []string{`data-action="tiroir"`, `class="fab"`, `class="onglets"`, `class="titre-mobile">Réception<`, `aria-label="Retour à la liste"`, `>Tout</a>`, `>Suivis</a>`} {
		if !strings.Contains(body, expected) {
			t.Errorf("absent : %q", expected)
		}
	}
}

func serverStep(t *testing.T, step int) http.Handler {
	t.Helper()
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.step = step
	return s.Handler()
}

func TestPagination(t *testing.T) {
	h := serverStep(t, 3)
	_, body := get(t, h, "/ng/", nil)
	if n := strings.Count(body, "data-ligne"); n != 3 {
		t.Errorf("%d lignes, attendu 3", n)
	}
	if !strings.Contains(body, `hx-get="/ng/d/2/plus?debut=3"`) || !strings.Contains(body, `href="/ng/d/2?debut=3"`) {
		t.Error("la suite doit se charger d'elle-même, et rester un lien sans JavaScript")
	}
	_, body = get(t, h, "/ng/d/2/plus?debut=3", nil)
	if n := strings.Count(body, "data-ligne"); n != 3 || strings.Contains(body, "<!doctype") {
		t.Errorf("suite : %d lignes", n)
	}
	if !strings.Contains(body, "debut=6") {
		t.Error("il reste une page")
	}
	if _, body = get(t, h, "/ng/d/2/plus?debut=6", nil); !strings.Contains(body, "debut=9") || strings.Count(body, "data-ligne") != 3 {
		t.Errorf("avant-dernière page : %s", body)
	}
	if _, body = get(t, h, "/ng/d/2/plus?debut=9", nil); strings.Contains(body, "debut=12") || strings.Count(body, "data-ligne") != 1 {
		t.Errorf("dernière page : %s", body)
	}
	if _, body = get(t, h, "/ng/d/2?debut=3", nil); !strings.Contains(body, "<!doctype") || strings.Contains(body, `href="/ng/d/2/m/1"`) {
		t.Error("sans JavaScript, le lien donne la page suivante")
	}
}

func TestActionOnSelection(t *testing.T) {
	account, h := serverAccount(t)
	form := url.Values{"op": {"archive"}, "ouverte": {"3"}}
	r := httptest.NewRequest(http.MethodPost, "/ng/d/2/m/1,2/action", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("HX-Request", "true")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("code %d", w.Code)
	}
	list, _ := account.List(t.Context(), "archive", mail.WithoutFilter, 0, 10)
	if len(list) != 2 {
		t.Errorf("%d archivées, attendu 2", len(list))
	}
	if w.Header().Get("HX-Reswap") != "none" || strings.Contains(w.Body.String(), `class="fil"`) || w.Header().Get("HX-Push-Url") != "" {
		t.Error("la conversation ouverte reste ouverte : on n'y touche pas")
	}
	if !strings.Contains(w.Header().Get("HX-Trigger"), `"ids":"1,2"`) {
		t.Errorf("annulation : %q", w.Header().Get("HX-Trigger"))
	}
}

func TestCancel(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := post(t, h, "/ng/d/2/m/1/action", "trash", tokenTest, map[string]string{"HX-Request": "true"})
	var d struct {
		Cancel struct {
			Ids    string
			Folder string `json:"dossier"`
			Op     string
		} `json:"annuler"`
	}
	if err := json.Unmarshal([]byte(res.Header.Get("HX-Trigger")), &d); err != nil || d.Cancel.Ids != "1" || d.Cancel.Folder != "2" || d.Cancel.Op != "trash" {
		t.Fatalf("en-tête %q : %v", res.Header.Get("HX-Trigger"), err)
	}
	postWith(t, h, "/ng/d/2/m/1/action", "restaurer", "2", tokenTest, map[string]string{"HX-Request": "true"})
	if list, _ := account.List(t.Context(), "2", mail.WithoutFilter, 0, 100); list[0].ID != "1" {
		t.Errorf("la conversation doit revenir dans la boîte : %+v", list[0])
	}
	// From a view that is not a folder, we do not know where to put it back.
	if res, _ = post(t, h, "/ng/d/flag/m/2/action", "trash", tokenTest, map[string]string{"HX-Request": "true"}); res.Header.Get("HX-Trigger") != "" {
		t.Errorf("pas d'annulation depuis une vue : %q", res.Header.Get("HX-Trigger"))
	}
}

func actOnSelection(t *testing.T, h http.Handler, ids string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/ng/d/2/m/"+ids+"/action", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("HX-Request", "true")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("code %d", w.Code)
	}
	return w
}

func TestBatchReadUnreadDeleteAndCancel(t *testing.T) {
	account, h := serverAccount(t)
	unread := func() int {
		l, _ := account.List(t.Context(), "2", mail.UnreadOnly, 0, 100)
		return len(l)
	}
	if n := unread(); n != 3 {
		t.Fatalf("%d non lus au départ", n)
	}
	actOnSelection(t, h, "1,2", url.Values{"op": {"read"}})
	if n := unread(); n != 1 {
		t.Errorf("lu en lot : %d non lus, attendu 1", n)
	}
	actOnSelection(t, h, "1,2", url.Values{"op": {"!read"}})
	if n := unread(); n != 3 {
		t.Errorf("non lu en lot : %d non lus, attendu 3", n)
	}
	w := actOnSelection(t, h, "1,2", url.Values{"op": {"trash"}})
	if !strings.Contains(w.Header().Get("HX-Trigger"), `"ids":"1,2"`) {
		t.Errorf("suppression en lot annulable : %q", w.Header().Get("HX-Trigger"))
	}
	if l, _ := account.List(t.Context(), "3", mail.WithoutFilter, 0, 100); len(l) != 2 {
		t.Errorf("%d à la corbeille, attendu 2", len(l))
	}
	actOnSelection(t, h, "1,2", url.Values{"op": {"restaurer"}, "cible": {"2"}, "liste": {"1"}})
	if l, _ := account.List(t.Context(), "3", mail.WithoutFilter, 0, 100); len(l) != 0 {
		t.Errorf("annulation en lot : %d encore à la corbeille", len(l))
	}
}

func TestMoveDoesNotOfferDrafts(t *testing.T) {
	_, body := get(t, server(t), "/ng/palette?mode=deplacer&dossier=2&conv=3", nil)
	if strings.Contains(body, "Brouillons") || strings.Contains(body, "Envoyés") || !strings.Contains(body, "Archives") {
		t.Errorf("%s", body)
	}
}

func TestPaletteOnSelection(t *testing.T) {
	_, body := get(t, server(t), "/ng/palette?mode=deplacer&dossier=2&conv=1,2&q=proj&liste=1", nil)
	if !strings.Contains(body, `hx-post="/ng/d/2/m/1%2C2/action"`) || !strings.Contains(body, "&#34;liste&#34;:&#34;1&#34;") {
		t.Errorf("%s", body)
	}
}

func TestCheckboxesAndDepots(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/", nil)
	for _, expected := range []string{`data-coche`, `draggable="true"`, `data-depot="257"`, `data-depot-tag="Finance"`, `id="lot"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("absent : %q", expected)
		}
	}
	// A search selects too: its conversations come from several folders, each row says its own, and
	// the action goes folder by folder (TestSearchSelectionByFolder).
	if _, body = get(t, h, "/ng/recherche?q=facture", nil); !strings.Contains(body, "data-coche") || !strings.Contains(body, "data-dossier-conv=") {
		t.Error("pas de sélection sur une recherche")
	}
}

// Following or marking unread does not change the body: sending it again would reload the iframe on
// screen.
func TestDiscreetActionDoesNotReturnTheMessage(t *testing.T) {
	h := server(t)
	in := map[string]string{"HX-Request": "true"}
	res, body := post(t, h, "/ng/d/2/m/7/action", "flag", tokenTest, in)
	if res.Header.Get("HX-Reswap") != "none" {
		t.Errorf("HX-Reswap : %q", res.Header.Get("HX-Reswap"))
	}
	if strings.Contains(body, "<iframe") || strings.Contains(body, `class="fil"`) {
		t.Error("le message ne doit pas revenir")
	}
	if !strings.Contains(body, `id="bouton-suivi"`) || !strings.Contains(body, `aria-pressed="true"`) || !strings.Contains(body, "!flag") {
		t.Errorf("le bouton doit changer d'état : %s", body)
	}
	if !strings.Contains(body, `id="lignes"`) || !strings.Contains(body, `hx-swap-oob="innerHTML"`) {
		t.Error("la liste suit, sans perdre son défilement")
	}
	if _, body = post(t, h, "/ng/d/2/m/7/action", "!read", tokenTest, in); strings.Contains(body, `id="bouton-suivi"`) {
		t.Error("non lu ne touche pas au bouton suivre")
	}
	_, body = postWith(t, h, "/ng/d/2/m/7/action", "tag", "RH", tokenTest, in)
	if !strings.Contains(body, `id="fil-etiquette" class="fil-tags" data-tags="RH"`) || !strings.Contains(body, "c-vert") {
		t.Errorf("l'étiquette doit suivre : %s", body)
	}
	if res, body = post(t, h, "/ng/d/2/m/7/action", "archive", tokenTest, in); res.Header.Get("HX-Reswap") != "" || !strings.Contains(body, `class="fil"`) {
		t.Error("archiver ouvre la suivante : là, le panneau change vraiment")
	}
}

func TestFoldersSectionAlwaysThere(t *testing.T) {
	_, body := get(t, server(t), "/ng/", nil)
	if !strings.Contains(body, `data-action="dossier"`) || !strings.Contains(body, `aria-label="Créer un dossier"`) {
		t.Error("le bouton de création doit être visible dans la barre latérale")
	}
}

func TestPaletteContextual(t *testing.T) {
	_, body := get(t, server(t), "/ng/palette?q=facture", nil)
	for _, expected := range []string{"Comptabilité · Aujourd’hui 09:15 · pièce jointe", "Ne montrer que les messages avec pièces jointes", ">filtre<",
		"Nouveau message à Comptabilité", "Créer une règle : étiqueter « Finance » les messages de Comptabilité",
		`data-affiner="de:compta@exemple.fr "`, `hx-post="/ng/regle"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("absent : %q", expected)
		}
	}
	if _, body = get(t, server(t), "/ng/palette", nil); !strings.Contains(body, "<kbd>G</kbd><kbd>A</kbd>") || !strings.Contains(body, "<kbd>G</kbd><kbd>L</kbd>") || !strings.Contains(body, "Étiquette Finance") {
		t.Error("les dossiers doivent afficher leurs raccourcis")
	}
	if _, body = get(t, server(t), "/ng/palette?mode=etiquettes&q=fin", nil); !strings.Contains(body, "<mark>Fin</mark>ance") || strings.Contains(body, "Planning") {
		t.Errorf("étiquettes : %s", body)
	}
}

func TestCreateRule(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/regle", url.Values{"email": {"compta@exemple.fr"}, "tag": {"Finance"}})
	if d := account.Rules_[len(account.Rules_)-1]; res.StatusCode != http.StatusNoContent || !strings.Contains(d.Name, "Finance") || d.Tag != "Finance" {
		t.Errorf("code %d, règles %v", res.StatusCode, account.Rules_)
	}
	if res, _ = sendForm(t, h, "/ng/regle", url.Values{"tag": {"Finance"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("sans expéditeur : %d", res.StatusCode)
	}
}

func TestPaletteConversation(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/palette?mode=etiqueter&dossier=2&conv=3&tag=RH", nil)
	if !strings.Contains(body, "Retirer « RH »") || !strings.Contains(body, "Finance") || !strings.Contains(body, `hx-post="/ng/d/2/m/3/action"`) {
		t.Errorf("étiqueter : %s", body)
	}
	if _, body = get(t, h, "/ng/palette?mode=deplacer&dossier=2&conv=3&q=proj", nil); !strings.Contains(body, "<mark>Proj</mark>ets") || strings.Contains(body, "Corbeille") {
		t.Errorf("déplacer : %s", body)
	}
	if res, _ := get(t, h, "/ng/palette?mode=deplacer", nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("sans conversation : %d", res.StatusCode)
	}
}

func TestBodyHTMLIsolated(t *testing.T) {
	res, body := get(t, server(t), "/ng/d/2/m/7/msg/7/corps", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	csp := res.Header.Get("Content-Security-Policy")
	for _, d := range []string{"default-src 'none'", "sandbox", "frame-ancestors 'self'"} {
		if !strings.Contains(csp, d) {
			t.Errorf("CSP du corps sans %q : %s", d, csp)
		}
	}
	if strings.Contains(csp, "script-src") || strings.Contains(csp, "https:") {
		t.Errorf("CSP du corps : ni script ni image distante par défaut : %s", csp)
	}
	if strings.Contains(body, "alert(") || !strings.Contains(body, "Lettre d’information — novembre") {
		t.Error("le corps de la lettre n'est pas nettoyé ou pas servi")
	}
	_, page := get(t, server(t), "/ng/d/2/m/7", nil)
	if !strings.Contains(page, `sandbox="allow-popups allow-popups-to-escape-sandbox allow-same-origin"`) || !strings.Contains(page, "images distantes") {
		t.Error("la page doit afficher l'iframe sandbox et le bandeau des images bloquées")
	}
}

func TestEmptyHeader(t *testing.T) {
	for entry, expected := range map[string]string{
		"<div><br></div><div><br /></div><p>Bonjour</p>": "<p>Bonjour</p>",
		"<p>&nbsp;</p>\n<br><div>Bonjour</div>":          "<div>Bonjour</div>",
		"<div>Bonjour</div><div><br></div>":              "<div>Bonjour</div><div><br></div>",
		"<div><img src=\"x\"></div>":                     "<div><img src=\"x\"></div>",
	} {
		if got := lecture.EmptyHeader.ReplaceAllString(entry, ""); strings.TrimSpace(got) != expected {
			t.Errorf("%q → %q, attendu %q", entry, got, expected)
		}
	}
}

// Without this, the margins of the first and last paragraph stick out of the body: the height
// measured for the iframe is too short, and the bottom of the message goes under a scrollbar.
func TestBodyKeepsItsMargins(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2/m/7/msg/7/corps", nil)
	if !strings.Contains(body, "body { display: flow-root;") {
		t.Error("le body du message doit contenir les marges de ses enfants")
	}
}

// A conversation opened under an unknown folder is shown in the folder where it is.
func TestConversationSubFolderUnknown(t *testing.T) {
	res, body := get(t, server(t), "/ng/d/123456/m/1", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "<title>Boîte de réception") {
		t.Errorf("code %d : %.300s", res.StatusCode, body)
	}
	if res, _ := get(t, server(t), "/ng/d/123456", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("sans conversation : %d", res.StatusCode)
	}
}

// Undoing an archive reopens the conversation that was being read.
func TestRestoreReopens(t *testing.T) {
	account, h := serverAccount(t)
	sendForm(t, h, "/ng/d/2/m/4/action", url.Values{"op": {"archive"}})
	res, body := sendForm(t, h, "/ng/d/2/m/4/action", url.Values{"op": {"restaurer"}, "cible": {"2"}, "liste": {"1"}, "rouvrir": {"1"}})
	if res.Header.Get("HX-Push-Url") != "/ng/d/2/m/4" || !strings.Contains(body, `data-conv="4"`) {
		t.Errorf("%q : %.200s", res.Header.Get("HX-Push-Url"), body)
	}
	if f, err := account.Thread(t.Context(), "4", "2"); err != nil || f.FolderID != "2" {
		t.Errorf("%v %v", f, err)
	}
}

func TestPaletteSearchesContacts(t *testing.T) {
	_, body := get(t, server(t), "/ng/palette?q=julien", nil)
	if !strings.Contains(body, ">Contacts<") || !strings.Contains(body, "/ng/contacts/c/7/f/c2") {
		t.Errorf("%s", body)
	}
	if _, body = get(t, server(t), "/ng/palette?q=de:julien", nil); strings.Contains(body, ">Contacts<") {
		t.Error("un opérateur de recherche ne vise pas les contacts")
	}
}

func messageHTMLDemo(t *testing.T, account *demo.Store) (string, string, string) {
	t.Helper()
	const html = `<p>Bonjour <img src="https://exemple.test/pixel.png"></p>`
	return account.AddMessageHTML(html)
}

// A trusted sender no longer has a banner, and its images pass the body's CSP.
func TestSenderOfTrust(t *testing.T) {
	account, h := serverAccount(t)
	conv, msg, email := messageHTMLDemo(t, account)
	base := "/ng/d/2/m/" + conv
	if _, body := get(t, h, base, nil); !strings.Contains(body, "Toujours pour "+email) {
		t.Errorf("bandeau absent : %.400s", body)
	}
	res, bodyMsg := get(t, h, base+"/msg/"+msg+"/corps", nil)
	if strings.Contains(res.Header.Get("Content-Security-Policy"), "https:") || strings.Contains(bodyMsg, "pixel.png") {
		t.Error("image bloquée par défaut")
	}
	if res, _ := sendForm(t, h, "/ng/confiance", url.Values{"adresse": {email}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	if _, body := get(t, h, base, nil); strings.Contains(body, "Toujours pour") {
		t.Error("plus de bandeau pour un expéditeur de confiance")
	}
	res, bodyMsg = get(t, h, base+"/msg/"+msg+"/corps", nil)
	if !strings.Contains(res.Header.Get("Content-Security-Policy"), "https:") || !strings.Contains(bodyMsg, "pixel.png") {
		t.Error("images autorisées d'emblée")
	}
	if _, body := get(t, h, "/ng/reglages/confiance", nil); !strings.Contains(body, email) {
		t.Error("la liste se voit dans les réglages")
	}
	sendForm(t, h, "/ng/reglages/confiance", url.Values{"adresse": {email}})
	if l, _ := account.TrustedSenders(t.Context()); len(l) != 0 {
		t.Errorf("%v", l)
	}
	if res, _ := sendForm(t, h, "/ng/confiance", url.Values{"adresse": {"pas une adresse"}}); res.StatusCode < 400 {
		t.Errorf("code %d", res.StatusCode)
	}
}

// With or without an operator, ↵ runs the search: it is the palette's first row.
func TestPaletteSearchFirst(t *testing.T) {
	for _, q := range []string{"de:claire", "claire"} {
		_, body := get(t, server(t), "/ng/palette?q="+q, nil)
		r, m := strings.Index(body, "partout"), strings.Index(body, ">Messages<")
		if r < 0 || m < 0 || r > m {
			t.Errorf("%s : recherche %d, messages %d", q, r, m)
		}
	}
}

// The body comes out from the start in the chosen theme: its iframe has no script to correct
// itself.
func TestBodyInThemeChosen(t *testing.T) {
	h := server(t)
	// On the root: the body's own style sheet names [data-theme="dark"] whatever the cookie.
	root := regexp.MustCompile(`<html [^>]*data-theme="([^"]*)"`)
	for cookie, theme := range map[string]string{"front_theme=dark": "dark", "front_theme=light": "light", "": "", `front_theme="><script>`: "", "front_theme=sombre": ""} {
		_, body := get(t, h, "/ng/d/2/m/7/msg/7/corps", map[string]string{"Cookie": cookie})
		got := ""
		if m := root.FindStringSubmatch(body); m != nil {
			got = m[1]
		}
		if got != theme || !strings.Contains(body, "<html ") {
			t.Errorf("cookie %q : thème %q, attendu %q : %.200s", cookie, got, theme, body)
		}
	}
}

// Without images requested, a mail's CSS fetches nothing, however it is written.
func TestSheetsLoadNothing(t *testing.T) {
	for _, value := range []string{
		`url(http://piege.example/a)`, `URL(http://piege.example/a)`, `ur\6c(http://piege.example/a)`, `\75rl(http://piege.example/a)`,
		`image-set("http://piege.example/a" 1x)`, `-webkit-image-set(url(http://piege.example/a) 1x)`,
		`image("http://piege.example/a")`, `cross-fade("http://piege.example/a", red 50%)`, `src("http://piege.example/a")`,
	} {
		if css := lecture.Sheets(`<style>p{background-image:`+value+`;color:red}</style>`, false); strings.Contains(css, "piege") {
			t.Errorf("%s passe : %s", value, css)
		} else if !strings.Contains(css, "color: red") {
			t.Errorf("%s : la règle saine a disparu : %s", value, css)
		}
	}
	// Images requested: the url is the user's choice, a disguised spelling is still refused.
	if css := lecture.Sheets(`<style>p{background:url(https://piege.example/a)}</style>`, true); !strings.Contains(css, "piege") {
		t.Errorf("images demandées : %s", css)
	}
	if css := lecture.Sheets(`<style>p{background:ur\6c(https://piege.example/a)}</style>`, true); strings.Contains(css, "piege") {
		t.Errorf("écriture masquée : %s", css)
	}
}

// The address of a body image comes from the request: it must not escape its attribute.
func TestBodyAddressEscaped(t *testing.T) {
	output := linkImages(`<img src="cid:a@b">`, "/ng/d/"+url.PathEscape(`2"><b>x`)+"/m/1/msg/1", map[string]string{"a@b": "2"})
	if strings.Contains(output, "<b>") || strings.Count(output, `"`) != 2 {
		t.Errorf("attribut rompu : %s", output)
	}
}

// In junk, the action is reversed: the mail goes back to the inbox.
func TestNotSpam(t *testing.T) {
	s, h := serverAccount(t)
	if _, body := get(t, h, "/ng/palette?mode=plus&dossier=2&conv=1", nil); !strings.Contains(body, "Marquer comme indésirable") {
		t.Errorf("%.300s", body)
	}
	if err := s.Act(t.Context(), "1", mail.Spam, ""); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/palette?mode=plus&dossier=4&conv=1", nil)
	if !strings.Contains(body, "Retirer des indésirables") || strings.Contains(body, "Marquer comme indésirable") {
		t.Fatalf("%.300s", body)
	}
	res, _ := sendScript(t, h, "/ng/d/4/m/1/action", "/ng/d/4/m/1", url.Values{"op": {"!spam"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	if _, body = get(t, h, "/ng/d/2", nil); !strings.Contains(body, `href="/ng/d/2/m/1"`) {
		t.Error("le mail n'est pas revenu dans la boîte")
	}
}

// A badly closed tag in the column pushes the list and the reading out of their grid.
func TestPagesProperlyClosed(t *testing.T) {
	h := server(t)
	for _, p := range []string{"/ng/d/2", "/ng/d/2/m/1", "/ng/contacts/c/7", "/ng/agenda?vue=semaine", "/ng/taches/l/15"} {
		_, body := get(t, h, p, nil)
		if o, f := strings.Count(body, "<div"), strings.Count(body, "</div>"); o != f {
			t.Errorf("%s : %d <div> pour %d </div>", p, o, f)
		}
	}
}

// What was typed stays what was asked for: ↵ runs the search, and a hit opened from the palette
// keeps the filtered list.
func TestPaletteEnterSearches(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/palette?q=facture", nil)
	search, hit := strings.Index(body, `href="/ng/recherche?q=facture"`), strings.Index(body, "<mark>Facture</mark>")
	if search < 0 || hit < 0 || search > hit {
		t.Fatalf("recherche %d, message %d :\n%s", search, hit, body)
	}
	link := regexp.MustCompile(`href="(/ng/d/[^"]+\?r=facture)"`).FindStringSubmatch(body)
	if link == nil {
		t.Fatalf("le résultat oublie la recherche :\n%s", body)
	}
	_, page := get(t, h, link[1], nil)
	if !strings.Contains(page, "Facture d’octobre à valider") || strings.Contains(page, "Planning des remplacements") {
		t.Error("la liste n'est plus celle de la recherche")
	}
}

// In the actions of a conversation, what no action answers is a search, not a dead end.
func TestPaletteActionsFallBackOnSearch(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/palette?mode=plus&dossier=2&conv=2&q=from:thaddeus", nil)
	if !strings.Contains(body, `href="/ng/recherche?q=from%3Athaddeus"`) {
		t.Errorf("pas de recherche proposée :\n%s", body)
	}
	if _, body = get(t, h, "/ng/palette?mode=plus&dossier=2&conv=2&q=arch", nil); strings.Contains(body, "/recherche?q=") || !strings.Contains(body, "Archiver") && !strings.Contains(body, "<mark>Arch</mark>iver") {
		t.Errorf("une action trouvée reste seule :\n%s", body)
	}
}

// counted is a body that says how much of it was read.
type counted struct {
	left, read int
}

func (c *counted) Read(p []byte) (int, error) {
	if c.left == 0 {
		return 0, io.EOF
	}
	n := min(len(p), c.left)
	clear(p[:n])
	c.left -= n
	c.read += n
	return n, nil
}

// The CSRF check reads the form to find its field: an anonymous request must not fill the disk.
func TestMultipartBodiesAreBounded(t *testing.T) {
	h := server(t)
	body := &counted{left: 100 << 20}
	r := httptest.NewRequest(http.MethodPost, "/ng/deconnexion", body)
	r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: strings.Repeat("a", 32)})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code < 400 {
		t.Errorf("code %d", w.Code)
	}
	if body.read > formSmall+4<<10 {
		t.Errorf("%d Ko lus", body.read>>10)
	}
}

// Raw uploads flow through to the server: the limit on forms must not cut them. Any other route
// is bounded, whatever its body says it is.
func TestRawUploadsAreNotBoundedAsForms(t *testing.T) {
	s := testServer(t, demo.New(time.Now()), "")
	read := map[string]int{}
	mux := http.NewServeMux()
	for _, route := range []string{"/ng/redaction/joindre", "/ng/fichiers/d/{dossier}/deposer", "/ng/x"} {
		mux.HandleFunc("POST "+route, func(_ http.ResponseWriter, r *http.Request) {
			n, _ := io.Copy(io.Discard, r.Body)
			read[route] = int(n)
		})
	}
	for _, target := range []string{"/ng/redaction/joindre", "/ng/fichiers/d/7/deposer", "/ng/x"} {
		r := httptest.NewRequest(http.MethodPost, target, &counted{left: 40 << 20})
		r.Header.Set("Content-Type", "application/octet-stream")
		s.limitForms(mux).ServeHTTP(httptest.NewRecorder(), r)
	}
	if read["/ng/redaction/joindre"] != 40<<20 || read["/ng/fichiers/d/{dossier}/deposer"] != 40<<20 {
		t.Errorf("dépôts coupés : %v", read)
	}
	if read["/ng/x"] != formSmall {
		t.Errorf("autre route : %d octets lus", read["/ng/x"])
	}
}

// A folder name from the address must not lead a button of the page somewhere else.
func TestFolderInTheAddressStaysInItsSegment(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/..%2F..%2Fng%2Fregle%3Femail%3Dx/m/1?r=x", nil)
	if strings.Contains(body, "/d/../") || !strings.Contains(body, "/d/..%2F..%2F") {
		t.Error("the folder must stay one segment of the address")
	}
}

func TestPagesStayOutOfCaches(t *testing.T) {
	h := server(t)
	res, _ := get(t, h, "/ng/d/static/m/1", nil)
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("a page: %q", got)
	}
	if res, _ = get(t, h, "/ng/static/front.css", nil); res.Header.Get("Cache-Control") == "no-store" {
		t.Error("a static file may be cached")
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := server(t)
	res, _ := get(t, h, "/ng/d/static/m/1", nil)
	for name, want := range map[string]string{"Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin",
		"Permissions-Policy": "camera=(), microphone=(), geolocation=(), payment=(), usb=()"} {
		if got := res.Header.Get(name); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := res.Header.Get("Strict-Transport-Security"); got != "" {
		t.Errorf("plain http: %q", got)
	}
	res, _ = get(t, h, "/ng/d/static/m/1", map[string]string{"X-Forwarded-Proto": "https"})
	if got := res.Header.Get("Strict-Transport-Security"); got != "max-age=15552000" {
		t.Errorf("https: %q", got)
	}
}

// Each account has its count, and all of them one more: what is given back can be taken again.
func TestHolds(t *testing.T) {
	h := newHolds(3, 5)
	for range 3 {
		if !h.take("a") {
			t.Fatal("refused too early")
		}
	}
	if h.take("a") {
		t.Error("one too many for the account")
	}
	if !h.take("b") || !h.take("b") {
		t.Fatal("another account has its own count")
	}
	if h.take("c") {
		t.Error("one too many for the front")
	}
	h.give("a")
	if !h.take("c") {
		t.Error("a place given back serves another account")
	}
	h.give("z") // never taken: nothing changes
	if h.take("d") {
		t.Error("giving what was not taken frees a place")
	}
	for _, k := range []string{"a", "a", "b", "b", "c"} {
		h.give(k)
	}
	if h.sum != 0 || len(h.open) != 0 {
		t.Errorf("all given back: %d %v", h.sum, h.open)
	}
}

// In the trash a delete moves nothing: the screen must not say it deleted.
func TestDeleteInTheTrashIsRefused(t *testing.T) {
	_, h := serverAccount(t)
	if res, _ := sendScript(t, h, "/ng/d/2/m/2/action", "/ng/d/2/m/2", url.Values{"op": {"trash"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	res, body := sendScript(t, h, "/ng/d/3/m/2/action", "/ng/d/3/m/2", url.Values{"op": {"trash"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Déjà dans la corbeille") || res.Header.Get("HX-Trigger") != "" {
		t.Errorf("%d %q %q", res.StatusCode, body, res.Header.Get("HX-Trigger"))
	}
	_, page := get(t, h, "/ng/d/3/m/2", nil)
	if strings.Contains(page, `aria-label="Supprimer (Suppr)"`) || strings.Contains(page, `data-lot="trash"`) {
		t.Error("in the trash, nothing offers to move to the trash")
	}
	if !strings.Contains(page, `aria-label="Supprimer définitivement (Suppr)"`) || !strings.Contains(page, `aria-label="Supprimer définitivement la sélection"`) {
		t.Error("in the trash, the final delete replaces it")
	}
	if _, page = get(t, h, "/ng/d/2/m/3", nil); !strings.Contains(page, `aria-label="Supprimer (Suppr)"`) || !strings.Contains(page, `data-lot="trash"`) {
		t.Error("elsewhere, delete stays")
	}
	if strings.Contains(page, `conversation-detruire`) {
		t.Error("elsewhere, nothing offers a final delete")
	}
}

// A final delete leaves the trash for good, says so, and offers nothing to undo.
func TestFinalDeleteFromTheTrash(t *testing.T) {
	_, h := serverAccount(t)
	for _, id := range []string{"2", "3", "4"} {
		if res, _ := sendScript(t, h, "/ng/d/2/m/"+id+"/action", "/ng/d/2/m/"+id, url.Values{"op": {"trash"}}); res.StatusCode != http.StatusOK {
			t.Fatalf("trash %s: code %d", id, res.StatusCode)
		}
	}
	res, _ := sendScript(t, h, "/ng/d/3/m/2/action", "/ng/d/3/m/2", url.Values{"op": {"delete"}})
	if res.StatusCode != http.StatusOK || res.Header.Get("HX-Trigger") != `{"detruit":{"n":1}}` {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("HX-Trigger"))
	}
	if got := res.Header.Get("HX-Push-Url"); !strings.HasPrefix(got, "/ng/d/3/m/") || got == "/ng/d/3/m/2" {
		t.Errorf("the next one opens, not the one that left: %q", got)
	}
	if res, _ := get(t, h, "/ng/d/3/m/2", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("still readable: code %d", res.StatusCode)
	}
	res, _ = sendScript(t, h, "/ng/d/3/m/3,4/action", "/ng/d/3/m/4", url.Values{"op": {"delete"}, "liste": {"1"}, "ouverte": {"4"}})
	if res.StatusCode != http.StatusOK || res.Header.Get("HX-Trigger") != `{"detruit":{"n":2}}` {
		t.Fatalf("batch: %d %q", res.StatusCode, res.Header.Get("HX-Trigger"))
	}
	if got := res.Header.Get("HX-Push-Url"); got != "/ng/d/3" {
		t.Errorf("the batch closed the reading pane, the address must follow: %q", got)
	}
}

// Only the trash leads to a final delete: from anywhere else the request goes no further.
func TestFinalDeleteOutsideTheTrashIsRefused(t *testing.T) {
	_, h := serverAccount(t)
	res, body := sendScript(t, h, "/ng/d/2/m/2/action", "/ng/d/2/m/2", url.Values{"op": {"delete"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "corbeille") || res.Header.Get("HX-Trigger") != "" {
		t.Errorf("%d %q %q", res.StatusCode, body, res.Header.Get("HX-Trigger"))
	}
	if res, _ := get(t, h, "/ng/d/2/m/2", nil); res.StatusCode != http.StatusOK {
		t.Errorf("the mail left: code %d", res.StatusCode)
	}
}

// The palette offers it in the trash only, and through the confirmation: never a direct post.
func TestPaletteFinalDelete(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=plus&dossier=3&conv=7", nil)
	if !strings.Contains(body, `data-action="conversation-detruire"`) || !strings.Contains(body, `data-conv-cible="7"`) || !strings.Contains(body, "Supprimer définitivement") {
		t.Errorf("trash: %.400q", body)
	}
	if strings.Contains(body, `&#34;delete&#34;`) || strings.Contains(body, `"op":"delete"`) {
		t.Error("the palette must not post a final delete by itself")
	}
	if _, body = get(t, h, "/ng/palette?mode=plus&dossier=2&conv=7", nil); strings.Contains(body, "définitivement") {
		t.Errorf("elsewhere: %.400q", body)
	}
}

// With nothing to open next, the address must not go on naming what has left.
func TestAddressAfterTheLastOneLeaves(t *testing.T) {
	_, h := serverAccount(t)
	res, _ := sendScript(t, h, "/ng/d/2/m/2/action", "/ng/d/2/m/2", url.Values{"op": {"trash"}, "r": {"facture"}})
	if got := res.Header.Get("HX-Push-Url"); got != "/ng/recherche?q=facture" {
		t.Errorf("%q", got)
	}
}

// The interface's files are served, never the list of their directory.
func TestStaticListsNothing(t *testing.T) {
	_, h := serverAccount(t)
	if res, body := get(t, h, "/ng/static/front.js", nil); res.StatusCode != http.StatusOK || body == "" {
		t.Errorf("file: %d", res.StatusCode)
	}
	if res, body := get(t, h, "/ng/static/", nil); res.StatusCode != http.StatusNotFound || strings.Contains(body, "front.js") {
		t.Errorf("directory: %d", res.StatusCode)
	}
	// A dot segment is sent back to the clean path, which lists nothing either.
	if res, body := get(t, h, "/ng/static/./", nil); res.Header.Get("Location") != "/ng/static/" || strings.Contains(body, "front.js") {
		t.Errorf("dot: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
}

// countedStore counts what the front asks of the account, by method.
type countedStore struct {
	*demo.Store
	calls map[string]int
}

func (s countedStore) Act(ctx context.Context, id string, a mail.Action, target string) error {
	s.calls["Act"]++
	return s.Store.Act(ctx, id, a, target)
}

func (s countedStore) Folders(ctx context.Context) ([]mail.Folder, error) {
	s.calls["Folders"]++
	return s.Store.Folders(ctx)
}

func (s countedStore) Search(ctx context.Context, q string, n int) ([]mail.Conversation, error) {
	s.calls["Search"]++
	return s.Store.Search(ctx, q, n)
}

func (s countedStore) SavedSearches(ctx context.Context) ([]mail.SavedSearch, error) {
	s.calls["SavedSearches"]++
	return s.Store.SavedSearches(ctx)
}

func (s countedStore) Thread(ctx context.Context, id, folder string) (*mail.Thread, error) {
	s.calls["Thread"]++
	return s.Store.Thread(ctx, id, folder)
}

func (s countedStore) Info(ctx context.Context) (mail.Info, error) {
	s.calls["Info"]++
	return s.Store.Info(ctx)
}

// The mark the browser asks by itself is one call: the action, nothing read again (neither the
// list, the tree, the searches nor the conversation), whatever the list shows; the U button keeps
// its whole answer.
func TestAutoReadCalls(t *testing.T) {
	for _, f := range []string{"", "nonlu"} {
		store := countedStore{serverStore(t), map[string]int{}}
		h := serverWith(t, store)
		form := url.Values{"op": {"read"}, "auto": {"1"}}
		if f != "" {
			form.Set("f", f)
		}
		res, body := sendScript(t, h, "/ng/d/2/m/1/action", "/ng/d/2/m/1", form)
		want := `hx-post="/ng/d/2/m/1/action"`
		if f != "" {
			want = `hx-post="/ng/d/2/m/1/action?f=` + f + `"`
		}
		if res.StatusCode != http.StatusOK || !maps.Equal(store.calls, map[string]int{"Act": 1}) || !strings.Contains(body, want) {
			t.Errorf("filtre %q : %d, appels %v\n%s", f, res.StatusCode, store.calls, body)
		}
	}
	store := countedStore{serverStore(t), map[string]int{}}
	h := serverWith(t, store)
	if _, body := sendScript(t, h, "/ng/d/2/m/1/action", "/ng/d/2/m/1", url.Values{"op": {"read"}}); !strings.Contains(body, `id="lignes"`) || store.calls["Folders"] == 0 {
		t.Errorf("le bouton U : la liste et l'arbre comme avant, appels %v", store.calls)
	}
	// Its identifier goes into the answer's selector: anything but a conversation's is refused
	// before the server is called.
	for _, id := range []string{"1%27%5D", "1,2", "abc"} {
		store := countedStore{serverStore(t), map[string]int{}}
		res, _ := sendScript(t, serverWith(t, store), "/ng/d/2/m/"+id+"/action", "/ng/d/2/m/1", url.Values{"op": {"read"}, "auto": {"1"}})
		if res.StatusCode != http.StatusBadRequest || len(store.calls) != 0 {
			t.Errorf("%s : %d, appels %v", id, res.StatusCode, store.calls)
		}
	}
}

// A source that does not mark messages read yet (the core of Fluid-NG, for now) is no reason to refuse a whole page: the
// message opens, unmarked, as it does from the list.
type notMarking struct{ *demo.Store }

func (notMarking) Act(ctx context.Context, id string, a mail.Action, target string) error {
	if a == mail.Read {
		return mail.ErrNotOffered
	}
	return nil
}

func TestAWholePageOpensWhenTheSourceDoesNotMark(t *testing.T) {
	s, err := New(notMarking{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	res, body := get(t, s.Handler(), "/ng/d/2/m/1", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `data-conv="1"`) {
		t.Errorf("%d : %.200s", res.StatusCode, body)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
)

// The shortcuts of a single key are a choice of the account, on by default (WCAG 2.1, 2.1.4): in Réglages › Général; written to the
// account, the session's copy dropped; off, the server says it in the cookie front.js reads (front_touches), at once and with every
// reading of the account, and front.js then lets no character typed alone act; on again, or signed out, the cookie goes.
func TestSingleKeyShortcutsSetting(t *testing.T) {
	account, h := serverAccount(t)
	// The cookie as a response leaves it: its value, and whether it is set or ended.
	keysCookie := func(res *http.Response) (value string, ended bool, set bool) {
		for _, c := range res.Cookies() {
			if c.Name == cookieKeys {
				return c.Value, c.MaxAge < 0, true
			}
		}
		return "", false, false
	}
	_, page := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(page, `id="touches"`) || !strings.Contains(page, `name="touches" value="on" checked`) || strings.Contains(page, `name="touches" value="off" checked`) {
		t.Fatalf("carte : %.300s", page[max(0, strings.Index(page, `id="touches"`)-50):])
	}
	if res, _ := get(t, h, "/ng/d/2", nil); true {
		if v, ended, set := keysCookie(res); set && !ended {
			t.Errorf("coupées sans l'avoir été : %q", v)
		}
	}
	write := func(choice string) (*http.Response, bool) {
		res, _ := submit(t, h, http.MethodPost, "/ng/reglages/touches", map[string]string{cookieCSRF: tokenTest}, url.Values{"csrf": {tokenTest}, "touches": {choice}}, nil)
		dropped := false
		for _, c := range res.Cookies() {
			dropped = dropped || (c.Name == cookieFront && c.MaxAge < 0)
		}
		return res, dropped
	}
	res, dropped := write("off")
	if p, _ := account.FrontPrefs(t.Context()); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/general?ok=touches" || !p.NoKeys || !dropped {
		t.Fatalf("enregistré : %d %s %+v, copie retirée %v", res.StatusCode, res.Header.Get("Location"), p, dropped)
	}
	if v, ended, set := keysCookie(res); !set || ended || v != "off" {
		t.Errorf("le cookie n'est pas posé à l'enregistrement : %q %v %v", v, ended, set)
	}
	_, page = get(t, h, "/ng/reglages/general?ok=touches", nil)
	if !strings.Contains(page, `name="touches" value="off" checked`) || !strings.Contains(page, "Raccourcis enregistrés.") {
		t.Error("carte non cochée sur « off »")
	}
	// A page of the mail, which reads the account again, says it too; the session's copy says it as well.
	res, _ = get(t, h, "/ng/d/2", nil)
	if v, ended, set := keysCookie(res); !set || ended || v != "off" {
		t.Errorf("la lecture du compte ne pose pas le cookie : %q %v %v", v, ended, set)
	}
	// On again; a choice that is neither is refused, and nothing changes.
	res, _ = write("on")
	if v, ended, set := keysCookie(res); res.StatusCode != http.StatusSeeOther || !set || !ended {
		t.Fatalf("remise : %d %q %v %v", res.StatusCode, v, ended, set)
	}
	if res, _ = write("peut-être"); res.StatusCode != http.StatusBadRequest {
		t.Errorf("choix inconnu : %d", res.StatusCode)
	}
	if p, _ := account.FrontPrefs(t.Context()); p.NoKeys {
		t.Error("les touches sont restées coupées")
	}
}

// What front.js does with the page's word cannot be played here: the source is read, to see that the guard is where it must be, before
// any letter is looked at, and that the combinations stay out of it.
func TestFrontJSLetsNoCharacterActWhenKeysAreOff(t *testing.T) {
	raw, err := os.ReadFile("static/front.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	guard := strings.Index(js, "e.key.length === 1 && e.key !== ' ' && /(?:^|; )front_touches=off(?:;|$)/.test(document.cookie)) return;")
	letters := strings.Index(js, "if (e.key === 'g') { waitingG = true;")
	modified := strings.Index(js, "if (input || e.metaKey || e.ctrlKey || e.altKey ||")
	palette := strings.Index(js, "e.key.toLowerCase() === 'k'")
	if guard < 0 || letters < 0 || modified < 0 || palette < 0 || !(palette < modified && modified < guard && guard < letters) {
		t.Errorf("la garde n'est pas entre les combinaisons et les lettres : ⌘K %d, modificateurs %d, garde %d, lettres %d", palette, modified, guard, letters)
	}
}

// The cookie front.js reads is set whatever the session's copy of the settings comes to: an account with the shortcuts off and so
// many folders of shares folded that the copy does not fit a cookie (maxFoldedKept) is read from the account at each page, and each
// page says it.
func TestSingleKeyCookieComesWithAnOversizedCopy(t *testing.T) {
	account, h := serverAccount(t)
	if err := account.WriteKeys(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	var folded []string
	for i := range 60 {
		folded = append(folded, fmt.Sprintf("b2a1c3d4-0000-4000-8000-%012x:%d", i, 300+i))
	}
	if len(strings.Join(folded, ".")) <= maxFoldedKept {
		t.Fatal("pas assez de dossiers repliés pour passer la borne de la copie")
	}
	if err := account.WriteFolded(t.Context(), folded); err != nil {
		t.Fatal(err)
	}
	res, _ := get(t, h, "/ng/d/2", nil)
	copied, off := false, false
	for _, c := range res.Cookies() {
		copied = copied || (c.Name == cookieFront && c.MaxAge >= 0 && c.Value != "")
		off = off || (c.Name == cookieKeys && c.Value == "off" && c.MaxAge >= 0)
	}
	if copied || !off {
		t.Errorf("copie gardée %v (attendu : non, elle est trop grosse), cookie des touches « off » posé : %v", copied, off)
	}
}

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
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestLanguageOf(t *testing.T) {
	noOtherwise(t)
	for _, c := range []struct {
		name, pref, header, want string
	}{
		{"the account's first", "fr_FR", "en-US,en;q=0.9", "fr"},
		{"no preference: the browser's", "", "fr-CH, fr;q=0.9, en;q=0.8", "fr"},
		{"a preference of a language we lack: the browser's", "ja_JP", "fr;q=0.5", "fr"},
		{"nothing we have: English", "ja_JP", "ja, ko;q=0.9", "en"},
		{"nothing at all: English", "", "", "en"},
		{"a malformed header: English", "", "*;q=0, ;;", "en"},
	} {
		if got := languageOf(c.pref, c.header).Code(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestWithLanguage(t *testing.T) {
	noOtherwise(t)
	s := testServer(t, demo.New(time.Now()), "")
	var seen string
	h := s.withLanguage(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = lang(r).Code() }))
	for header, want := range map[string]string{"fr-CA,fr;q=0.8": "fr", "": "en", "ja": "en"} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if header != "" {
			r.Header.Set("Accept-Language", header)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		if seen != want {
			t.Errorf("%q: %q, want %q", header, seen, want)
		}
	}
}

// localed is a source that tells the account's language.
type localed struct {
	*demo.Store
	pref string
	err  error
}

func (l localed) Locale(context.Context) (string, error) { return l.pref, l.err }

func TestAccountLanguage(t *testing.T) {
	noOtherwise(t)
	for _, c := range []struct {
		name, pref, header, want string
		err                      error
	}{
		{"the account's wins over the browser's", "fr", "en", "fr", nil},
		{"an account without a language: the browser's", "", "fr", "fr", nil},
		{"a failure: the browser's", "fr", "en", "en", errors.New("down")},
		{"English asked by the account", "en_GB", "fr", "en", nil},
	} {
		s := testServer(t, demo.New(time.Now()), "")
		s.store = zonedStore{localed{demo.New(time.Now()), c.pref, c.err}}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Accept-Language", c.header)
		r = r.WithContext(i18n.With(r.Context(), languageOf("", c.header)))
		ctx := s.accountLanguage(r.Context(), r)
		if got := i18n.From(ctx).Code(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A request that names no language we have is English, and French where the tests of the pages say so.
func TestOtherwiseLanguage(t *testing.T) {
	noOtherwise(t)
	if got := languageOf("", "").Code(); got != "en" {
		t.Errorf("by default: %q", got)
	}
	otherwiseLanguage = "fr"
	if got := languageOf("", "ja").Code(); got != "fr" {
		t.Errorf("otherwise: %q", got)
	}
	if got := languageOf("", "en").Code(); got != "en" {
		t.Errorf("the browser's English is not overruled: %q", got)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := lang(r).Code(); got != "fr" {
		t.Errorf("a handler called on its own: %q", got)
	}
}

// The sign-in page has the browser's language alone, and says its refusals in it.
func TestSignInInEnglish(t *testing.T) {
	noOtherwise(t)
	h, _ := serverClassic(t)
	for accept, want := range map[string]string{"en": "Give your address and your password.", "fr": "Indiquez votre adresse et votre mot de passe."} {
		form := url.Values{"compte": {""}, "motdepasse": {""}}
		r := httptest.NewRequest(http.MethodPost, "/ng/connexion", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept-Language", accept)
		r.Header.Set("X-CSRF-Token", tokenTest)
		r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s : %q absent de %.300s", accept, want, w.Body.String())
		}
	}
}

// The settings say their notices, their sections and their refusals in the language of the page.
func TestSettingsInEnglish(t *testing.T) {
	if got := settingsMessage(english, "signature"); got != "Signature saved." {
		t.Errorf("%q", got)
	}
	if got := settingsMessage(french, "signature"); got != "Signature enregistrée." {
		t.Errorf("%q", got)
	}
	if got := settingsMessage(english, "inconnu"); got != "" {
		t.Errorf("%q", got)
	}
	noOtherwise(t)
	h := server(t)
	_, body := get(t, h, "/ng/reglages/general", map[string]string{"Accept-Language": "en"})
	if !strings.Contains(body, "External accounts") || strings.Contains(body, ">Comptes externes<") {
		t.Errorf("les sections en anglais : %.400s", body)
	}
}

// The templates are parsed once for each language, and the words their functions say follow it.
func TestTemplateFunctionsFollowTheLanguage(t *testing.T) {
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for l, want := range map[*i18n.Lang]string{english: "Read and write, private items included", french: "Lecture et écriture, éléments privés compris"} {
		f := s.funcMap(l)["droits"].(func(string) string)
		if got := f("rwidxp"); got != want {
			t.Errorf("%s : %q, attendu %q", l.Code(), got, want)
		}
		if got := s.funcMap(l)["libelleFiche"].(func(string) string)("mobilePhone"); got != map[string]string{"en": "Mobile", "fr": "Mobile"}[l.Code()] {
			t.Errorf("%s : %q", l.Code(), got)
		}
	}
	if s.tpl.For(english) == s.tpl.For(french) {
		t.Error("un jeu de gabarits par langue")
	}
}

// The lang attribute of a page says the language the page is in, not a fixed one.
func TestPagesSayTheirLanguage(t *testing.T) {
	noOtherwise(t)
	h := server(t)
	for _, path := range []string{"/ng/", "/ng/reglages/general", "/ng/fichiers/d/16", "/ng/agenda"} {
		for accept, want := range map[string]string{"en": `<html lang="en"`, "fr": `<html lang="fr"`} {
			_, body := get(t, h, path, map[string]string{"Accept-Language": accept})
			if !strings.Contains(body, want) {
				t.Errorf("%s en %s : %q absent de %.200s", path, accept, want, body)
			}
		}
	}
}

// A text that a page shows is not left with the context its key carries: "Day|view" reads "Day". The
// pages that carry keys in their fields (the agenda's views and days, the tasks' priorities and
// statuses, the sort orders) are read in both languages, and the contexts are looked for in the
// text and in the attributes a person reads.
func TestPagesShowNoContext(t *testing.T) {
	noOtherwise(t)
	h := server(t)
	script := regexp.MustCompile(`(?s)<script.*?</script>`)
	inText := regexp.MustCompile(`>[^<>]*[A-Za-z]\|[a-z][^<>]*<`)
	inAttr := regexp.MustCompile(`(?:title|aria-label|placeholder|alt)="[^"]*[A-Za-z]\|[a-z][^"]*"`)
	for _, path := range []string{"/ng/", "/ng/agenda", "/ng/agenda?vue=semaine", "/ng/agenda?vue=mois", "/ng/agenda/nouveau?debut=2030-03-05T14:00",
		"/ng/taches/l/15", "/ng/taches/l/15/nouvelle", "/ng/taches/l/15/t/t2", "/ng/contacts/c/7", "/ng/contacts/c/7/nouveau", "/ng/reglages/general"} {
		for _, accept := range []string{"en", "fr"} {
			for _, htmx := range []bool{false, true} {
				head := map[string]string{"Accept-Language": accept}
				if htmx {
					head["HX-Request"], head["HX-Target"] = "true", "lecture"
				}
				_, body := get(t, h, path, head)
				body = script.ReplaceAllString(body, "")
				for _, re := range []*regexp.Regexp{inText, inAttr} {
					if m := re.FindString(body); m != "" {
						t.Errorf("%s en %s (htmx %v) : un contexte « | » est montré : %.120s", path, accept, htmx, m)
					}
				}
			}
		}
	}
}

// What a contact is called is never looked up in the translations: a company named "Support" or "Help"
// stays as it is in French, and only a record with no name at all reads in the language.
func TestContactLabelIsData(t *testing.T) {
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for l, want := range map[*i18n.Lang][3]string{english: {"Support", "Help", "(no name)"}, french: {"Support", "Help", "(sans nom)"}} {
		f := s.funcMap(l)["contactLabel"].(func(mail.Contact) string)
		for i, c := range []mail.Contact{{Company: "Support"}, {Company: "Help"}, {}} {
			if got := f(c); got != want[i] {
				t.Errorf("%s, fiche %d : %q, attendu %q", l.Code(), i, got, want[i])
			}
		}
	}
}

// What the page says in English has no French word left from the places that gave a name straight:
// the buttons that answer an invitation, the accent colors, the main persona.
func TestEnglishPagesLeaveNoFrench(t *testing.T) {
	noOtherwise(t)
	h := server(t)
	en := map[string]string{"Accept-Language": "en"}
	for path, c := range map[string]struct{ want, not []string }{
		"/ng/d/2/m/8":           {[]string{">Decline<", ">Tentative<", ">Accept<"}, []string{">Refuser<", ">Provisoire<", ">Accepter<"}},
		"/ng/reglages/general":  {[]string{">Yellow<", ">Pink<", ">Purple<"}, []string{">Jaune<", ">Rose<"}},
		"/ng/reglages/personas": {[]string{"<strong>Primary</strong>"}, []string{"<strong>Principal</strong>"}},
	} {
		_, body := get(t, h, path, en)
		for _, w := range c.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s : %q absent de la page anglaise", path, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(body, n) {
				t.Errorf("%s : %q, du français, est resté dans la page anglaise", path, n)
			}
		}
	}
	// The same pages, in French, say what they said before.
	for path, want := range map[string]string{"/ng/d/2/m/8": ">Refuser<", "/ng/reglages/general": ">Jaune<", "/ng/reglages/personas": "<strong>Principal</strong>"} {
		if _, body := get(t, h, path, map[string]string{"Accept-Language": "fr"}); !strings.Contains(body, want) {
			t.Errorf("%s en français : %q absent", path, want)
		}
	}
}

// A size is written in the language of the page: KB, MB and GB with a decimal point in English, Ko, Mo
// and Go with a comma in French. The pages that carry one are read in both.
func TestPagesWriteSizesInTheirLanguage(t *testing.T) {
	noOtherwise(t)
	h := server(t)
	french := regexp.MustCompile(`\d (o|Ko|Mo|Go)\b`)
	english := regexp.MustCompile(`\d (B|KB|MB|GB)\b`)
	comma := regexp.MustCompile(`\d,\d (KB|MB|GB)\b`)
	for _, path := range []string{"/ng/", "/ng/fichiers/d/16"} {
		_, en := get(t, h, path, map[string]string{"Accept-Language": "en"})
		if !english.MatchString(en) {
			t.Errorf("%s en anglais : aucune taille en B, KB, MB ou GB", path)
		}
		if m := french.FindString(en); m != "" {
			t.Errorf("%s en anglais : une unité française reste (%q)", path, m)
		}
		if m := comma.FindString(en); m != "" {
			t.Errorf("%s en anglais : une virgule décimale reste (%q)", path, m)
		}
		_, fr := get(t, h, path, map[string]string{"Accept-Language": "fr"})
		if !french.MatchString(fr) {
			t.Errorf("%s en français : aucune taille en o, Ko, Mo ou Go", path)
		}
		if m := english.FindString(fr); m != "" {
			t.Errorf("%s en français : une unité anglaise (%q)", path, m)
		}
	}
	if _, fr := get(t, h, "/ng/", map[string]string{"Accept-Language": "fr"}); !strings.Contains(fr, "2,4 Go utilisés sur 10,0 Go") {
		t.Errorf("le français rendu a bougé : %.0s", fr)
	}
}

// inGo keeps each caller's rounding (it cuts) and only the unit and the separator follow the language.
func TestSizesCutInTheLanguage(t *testing.T) {
	for o, want := range map[int64][2]string{1023: {"0 KB", "0 Ko"}, 2048: {"2 KB", "2 Ko"}, 5<<20 + 900: {"5 MB", "5 Mo"}, 3<<30 + 1<<29: {"3.5 GB", "3,5 Go"}} {
		if got := inGo(english, o); got != want[0] {
			t.Errorf("%d en anglais : %q, %q attendu", o, got, want[0])
		}
		if got := inGo(french, o); got != want[1] {
			t.Errorf("%d en français : %q, %q attendu", o, got, want[1])
		}
	}
}

// Two sentences of the English interface that were left in French or odd: the label of the whole-day band of the calendar
// grid, and the name of the address book the sent-to addresses go to.
func TestEnglishWholeDayBandAndEmailedContacts(t *testing.T) {
	noOtherwise(t)
	h := server(t)
	for _, vue := range []string{"semaine", "jour"} {
		_, body := get(t, h, "/ng/agenda?vue="+vue+"&d=2026-11-02", map[string]string{"Accept-Language": "en"})
		if !strings.Contains(body, `<div class="ag-marge">day</div>`) || strings.Contains(body, `<div class="ag-marge">jour</div>`) {
			t.Errorf("%s : la bande de la journée entière : %.300s", vue, body)
		}
	}
	_, body := get(t, h, "/ng/reglages/contacts", map[string]string{"Accept-Language": "en"})
	if !strings.Contains(body, "Add new contacts to “Emailed contacts”") || strings.Contains(body, "Emitted") {
		t.Errorf("le carnet des adresses écrites : %.400s", body)
	}
}

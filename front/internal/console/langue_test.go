// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

func TestLanguageOf(t *testing.T) {
	noOtherwise(t)
	for header, want := range map[string]string{"": "en", "fr": "fr", "fr-CH, fr;q=0.9": "fr", "ja, en;q=0.5": "en", "xx": "en"} {
		if got := languageOf("", header).Code(); got != want {
			t.Errorf("%q : %s, attendu %s", header, got, want)
		}
	}
	otherwiseLanguage = "fr"
	if got := languageOf("", "").Code(); got != "fr" {
		t.Errorf("par défaut : %s", got)
	}
}

// With no account, a page and its refusal come in the language the browser asks for.
func TestSignInInEnglish(t *testing.T) {
	noOtherwise(t)
	h := newHarness(t)
	tok := h.csrf("/ngadmin/connexion")
	for accept, want := range map[string]string{"en": "Give your address and your password.", "fr": "Indiquez votre adresse et votre mot de passe."} {
		form := url.Values{"csrf": {tok}, "compte": {""}, "motdepasse": {""}}
		req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/ngadmin/connexion", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Accept-Language", accept)
		res, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.Contains(string(b), want) {
			t.Errorf("%s : %q absent de %.300s", accept, want, b)
		}
	}
}

// A page of the console, once signed in, comes in the language of the request: its title, the words of
// its refusals and its notices.
func TestPagesInEnglish(t *testing.T) {
	noOtherwise(t)
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	get := func(path, accept string) string {
		req, _ := http.NewRequest(http.MethodGet, h.srv.URL+path, nil)
		req.Header.Set("Accept-Language", accept)
		res, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return string(b)
	}
	if got := get("/ngadmin/domaines/nouveau", "en"); !strings.Contains(got, "<title>New domain") && !strings.Contains(got, "New domain") {
		t.Errorf("titre en anglais : %.300s", got)
	}
	if got := get("/ngadmin/domaines/nouveau", "fr"); !strings.Contains(got, "Nouveau domaine") {
		t.Errorf("titre en français : %.300s", got)
	}
}

// The account's preference comes before the browser's.
func TestAccountLanguageComesFirst(t *testing.T) {
	noOtherwise(t)
	h := newHarness(t)
	h.spy.mu.Lock()
	h.spy.locale = "en"
	h.spy.mu.Unlock()
	h.signIn("admin@exemple.test")
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/ngadmin/domaines/nouveau", nil)
	req.Header.Set("Accept-Language", "fr")
	res, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(b), "<title>New domain") && !strings.Contains(string(b), "New domain") {
		t.Errorf("la préférence du compte passe avant le navigateur : %.300s", b)
	}
}

// The refusals of a server's form say themselves in the language they are shown in.
func TestServerFormInEnglish(t *testing.T) {
	f, _ := fieldOf("zimbraMtaRelayHost")
	err := checkValue(f, "relais exemple")
	if err == nil {
		t.Fatal("a bad relay is refused")
	}
	if got := i18n.In(english, err); !strings.HasSuffix(got, `: a host name or an address`) {
		t.Errorf("en anglais : %q", got)
	}
	if got := i18n.In(french, err); !strings.HasSuffix(got, `: un nom d'hôte ou une adresse`) {
		t.Errorf("en français : %q", got)
	}
}

// The refusals about a pasted certificate say themselves in the language they are shown in.
func TestCertificateRefusalsInEnglish(t *testing.T) {
	_, err := checkChain("", "", "mail.essai.test", time.Now())
	if err == nil {
		t.Fatal("nothing pasted is refused")
	}
	if got := i18n.In(english, err); got != "No certificate pasted." {
		t.Errorf("en anglais : %q", got)
	}
	if got := i18n.In(french, err); got != "Aucun certificat collé." {
		t.Errorf("en français : %q", got)
	}
}

// The templates are parsed once for each language, and the words their functions say follow it.
func TestTemplateFunctionsFollowTheLanguage(t *testing.T) {
	h := newHarness(t)
	for l, want := range map[*i18n.Lang][3]string{english: {"deleted", "Locked", "2 GB"}, french: {"supprimé", "Verrouillé", "2 Go"}} {
		fm := h.server.funcs(l)
		if got := fm["etatLot"].(func(string) string)(stDone); got != want[0] {
			t.Errorf("%s : %q", l.Code(), got)
		}
		if got := fm["etatCompte"].(func(string) string)("locked"); got != want[1] {
			t.Errorf("%s : %q", l.Code(), got)
		}
		if got := fm["taille"].(func(int64) string)(2 << 20); got != "2.0 MB" && got != "2,0 Mo" && got != "2.0 Mo" {
			t.Errorf("%s : %q", l.Code(), got)
		}
	}
	if h.server.tpl.For(english) == h.server.tpl.For(french) {
		t.Error("un jeu de gabarits par langue")
	}
}

func TestLetsEncryptTextsInEnglish(t *testing.T) {
	sv := &admin.Server{Name: "mail.example.com"}
	sum := acmeadmin.Summary{KeyBits: 2048, Window: acmeadmin.Window{Hour: 3, Hours: 2}}
	names := []string{"mail.example.com"}
	en := orderSummary(english, sv, sum, acmeadmin.ActionObtain, acmeadmin.EnvProduction, acmeadmin.ModeManual, names)
	for _, want := range []string{"Obtain a Let's Encrypt certificate (production) for mail.example.com, RSA key of 2048 bits, names (1)",
		"every day from 03:00 to 05:00, server time", "Renewal by hand"} {
		if !strings.Contains(en, want) {
			t.Errorf("English summary lacks %q: %s", want, en)
		}
	}
	fr := orderSummary(french, sv, sum, acmeadmin.ActionObtain, acmeadmin.EnvProduction, acmeadmin.ModeManual, names)
	if !strings.HasPrefix(fr, "Obtenir un certificat de Let's Encrypt (production) pour mail.example.com, clé RSA de 2048 bits") ||
		!strings.Contains(fr, "chaque jour de 03:00 à 05:00, à l'heure du serveur") || !strings.HasSuffix(fr, "puis « Renouveler ».") {
		t.Errorf("French summary changed: %s", fr)
	}
	if got := acmeWordIn(english, "certificate.acme.try"); got != "dry run" {
		t.Errorf("English word = %q", got)
	}
	if got := acmeWordIn(french, "certificate.acme.try"); got != "essai à blanc" {
		t.Errorf("French word = %q", got)
	}
}

func TestServerSettingsInEnglish(t *testing.T) {
	port, _ := fieldOf("zimbraSmtpPort")
	if got, want := effectOf(english, []serverField{port}), "According to Zimbra, this takes effect at the restart of the MTA: the console restarts nothing."; got != want {
		t.Errorf("effectOf = %q", got)
	}
	purge, _ := settingOf("zimbraMailPurgeSleepInterval")
	err := checkValue(purge, "x")
	if got := i18n.In(english, err); !strings.HasPrefix(got, "Pause between two purges of the mailboxes: a duration such as") {
		t.Errorf("English refusal = %q", got)
	}
	if got := i18n.In(french, err); !strings.HasPrefix(got, "Pause entre deux purges des boîtes : ") {
		t.Errorf("French refusal = %q", got)
	}
	if got := fieldIn(english, purge).Label; got != "Pause between two purges of the mailboxes" {
		t.Errorf("English label = %q", got)
	}
	if got := fieldIn(french, purge).Label; got != "Pause entre deux purges des boîtes" {
		t.Errorf("French label = %q", got)
	}
	w := weakening(english, admin.Attrs{"zimbraMtaTlsSecurityLevel": {"none"}})
	if len(w) != 1 || w[0] != "The MTA will no longer use TLS with remote servers." {
		t.Errorf("weakening = %v", w)
	}
}

func TestDelegateTextsInEnglish(t *testing.T) {
	g := admin.Grant{TargetType: admin.TargetDomain, Target: "example.com", GranteeType: admin.GranteeAccount, Grantee: "a@example.com", Right: "createAccount", CanDelegate: true}
	if got, want := describe(english, g), "“Create accounts (createAccount)” for a@example.com, with the right to delegate it"; got != want {
		t.Errorf("describe = %q", got)
	}
	if got, want := describe(french, g), "« Créer des comptes (createAccount) » pour a@example.com, avec le droit de le déléguer"; got != want {
		t.Errorf("describe fr = %q", got)
	}
	if got, want := grantWhere(english, g), "on the domain example.com"; got != want {
		t.Errorf("grantWhere = %q", got)
	}
	if got, want := rightWords(english, classRight), "“See and assign this class (domain admin)” (domainAdminCosRights)"; got != want {
		t.Errorf("rightWords = %q", got)
	}
	if got := ceilingWords(english, ""); got != "none: they cannot change the quota of any account" {
		t.Errorf("ceilingWords = %q", got)
	}
	if got := sizeWords(english, 3<<30); got != "3 GB" {
		t.Errorf("sizeWords = %q", got)
	}
	if got := sizeWords(french, 3<<30); got != "3 Go" {
		t.Errorf("sizeWords fr = %q", got)
	}
	r := newReach(english, nil, "")
	if len(r.Kept) == 0 || !strings.HasPrefix(r.Kept[2], "the antispam") {
		t.Errorf("reach = %v", r.Kept)
	}
	if got := stoppedAt(english, 1, &problem{Message: "No."}).Message; !strings.HasPrefix(got, "The path stopped at step 2, refused: No.") {
		t.Errorf("stoppedAt = %q", got)
	}
}

// withLocale signs in to a harness whose account prefers locale.
func withLocale(t *testing.T, locale string) *harness {
	t.Helper()
	noOtherwise(t)
	h := newHarness(t)
	h.spy.mu.Lock()
	h.spy.locale = locale
	h.spy.mu.Unlock()
	h.signIn("admin@exemple.test")
	return h
}

// The titles of the administrators' page and of the devices' pages are said in the language of the page, and
// the count of devices goes to the log in English, as the MCP accesses' does.
func TestTitlesInTheLanguageOfThePage(t *testing.T) {
	for _, c := range []struct{ locale, admins, devices, domainDevices string }{
		{"en", "Administrators", "Devices of ", "ActiveSync devices of "},
		{"fr", "Administrateurs", "Appareils de ", "Appareils ActiveSync de "},
	} {
		h := withLocale(t, c.locale)
		h.withEAS()
		account, _ := h.withDevice("exemple.test")
		for path, want := range map[string]string{
			"/ngadmin/administrateurs":                   c.admins,
			"/ngadmin/comptes/" + account + "/appareils": c.devices + account,
			"/ngadmin/domaines/exemple.test/appareils":   c.domainDevices + "exemple.test",
		} {
			if res, body := h.get(path); res.StatusCode != http.StatusOK || !strings.Contains(body, "<title>"+want+" · ") {
				t.Errorf("%s, %s : %d, titre %q absent de %.300s", c.locale, path, res.StatusCode, want, body)
			}
		}
		if log := h.auditLines(); !strings.Contains(log, ` device(s)"`) || strings.Contains(log, "appareil(s)") {
			t.Errorf("%s : le nombre d'appareils au journal, en anglais", c.locale)
		}
	}
}

// The confirmation asked before a change is titled in the language of the page.
func TestConfirmationInTheLanguageOfThePage(t *testing.T) {
	for locale, want := range map[string]string{"en": "<title>Confirm · ", "fr": "<title>Confirmer · "} {
		h := withLocale(t, locale)
		h.later(confirmWindow + time.Minute)
		tok := h.csrf("/ngadmin/administrateurs")
		form := url.Values{"csrf": {tok}, "compte": {"Louis.Moreau@exemple.test"}, "exiger_2fa": {"on"}}
		if res, body := h.post("/ngadmin/administrateurs/nommer", form); res.StatusCode != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("%s : %d, %q absent de %.300s", locale, res.StatusCode, want, body)
		}
	}
}

// The gesture of the classes and ceiling has its title and its button in the language of the page: the
// template shows both as they are.
func TestClassesGestureInTheLanguageOfThePage(t *testing.T) {
	noOtherwise(t)
	for accept, want := range map[string][2]string{"en": {"Classes and ceiling", "Confirm"}, "fr": {"Classes et plafond", "Confirmer"}} {
		r := httptest.NewRequest(http.MethodPost, "/ngadmin/administrateurs/classes", nil)
		r.Header.Set("Accept-Language", accept)
		if g := classesGesture(r); g.Title != want[0] || g.Button != want[1] {
			t.Errorf("%s : titre %q, bouton %q", accept, g.Title, g.Button)
		}
	}
}

// A refused field of a request for a certificate is named in the language of the refusal.
func TestCSRFieldsInTheLanguageOfTheRefusal(t *testing.T) {
	for _, c := range []struct {
		in     csrInput
		en, fr string
	}{
		{csrInput{CN: "mail.exemple.test", O: "Société"}, "Organization: ", "Organisation : "},
		{csrInput{CN: "mail.exemple.test", OU: "Ingénierie"}, "Department: ", "Service : "},
		{csrInput{CN: "mail.exemple.test", L: "Orléans"}, "City: ", "Ville : "},
		{csrInput{CN: "mail.exemple.test", ST: "Île-de-France"}, "Region: ", "Région : "},
	} {
		_, err := c.in.check("mail.exemple.test")
		if err == nil {
			t.Fatalf("%+v : refus attendu", c.in)
		}
		if got := i18n.In(english, err); got != c.en+"unaccented letters, digits, spaces and .,:- only, 64 at most." {
			t.Errorf("en anglais : %q", got)
		}
		if got := i18n.In(french, err); got != c.fr+"lettres sans accent, chiffres, espaces et . , : - seulement, 64 au plus." {
			t.Errorf("en français : %q", got)
		}
	}
}

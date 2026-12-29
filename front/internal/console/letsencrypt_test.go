// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/easadmin"
	"github.com/fluid-ng/modules/front/internal/mailcheck"
)

// stubACME is the agent as the page sees it, each answer set by the test.
type stubACME struct {
	mu       sync.Mutex
	absent   bool
	state    acmeadmin.State
	events   acmeadmin.Events
	stErr    error
	evErr    error
	tokens   []string
	readings int

	// The account and the controls.
	account    acmeadmin.Account
	accErr     error
	regErr     error
	registered []acmeadmin.Registration
	summary    acmeadmin.Summary
	sumErr     error
	controls   []acmeadmin.ControlsRequest
	command    string

	// The orders.
	orders   []stubOrder
	orderErr error

	// The other actions: the windows set, and the actions run in the background.
	windows []acmeadmin.Window
	winErr  error
	puts    []stubPut
	putErr  error
	modes   []string
	modeErr error

	// The withdrawal's reading: what etat gives, and how many times it was asked.
	certs     acmeadmin.Certificates
	certsErr  error
	certReads int

	// The mail of a domain: the report, the keys the checks were asked with, and the domains a key was made for.
	report    mailcheck.Report
	mailErr   error
	mailAsked []mailcheck.Record
	dkim      acmeadmin.DKIMKey
	dkimErr   error
	dkimMade  []string
}

// stubPut: an action run in the background the stub took.
type stubPut struct {
	Action string
	acmeadmin.PutRequest
}

// stubOrder: an order the stub took, with its action.
type stubOrder struct {
	Action string
	acmeadmin.OrderRequest
}

func (a *stubACME) Available() bool { return !a.absent }

func (a *stubACME) Account(_ context.Context, c acmeadmin.Caller, env string) (acmeadmin.Account, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.readings = append(a.tokens, c.Token), a.readings+1
	acc := a.account
	acc.Env = env
	return acc, a.accErr
}

func (a *stubACME) Register(_ context.Context, c acmeadmin.Caller, r acmeadmin.Registration) (acmeadmin.Account, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.registered = append(a.tokens, c.Token), append(a.registered, r)
	if a.regErr != nil {
		return acmeadmin.Account{}, a.command, a.regErr
	}
	return acmeadmin.Account{Env: r.Env, Registered: true, Contact: r.Contact, Terms: r.Terms}, a.command, nil
}

func (a *stubACME) Controls(_ context.Context, c acmeadmin.Caller, r acmeadmin.ControlsRequest) (acmeadmin.Summary, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.controls = append(a.tokens, c.Token), append(a.controls, r)
	return a.summary, a.command, a.sumErr
}

func (a *stubACME) Order(_ context.Context, c acmeadmin.Caller, action string, r acmeadmin.OrderRequest) (acmeadmin.Operation, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.orders = append(a.tokens, c.Token), append(a.orders, stubOrder{action, r})
	if a.orderErr != nil {
		return acmeadmin.Operation{}, a.command, a.orderErr
	}
	return acmeadmin.Operation{Command: a.command, Action: action, Names: r.Names, Step: "cle"}, a.command, nil
}

func (a *stubACME) SetWindow(_ context.Context, c acmeadmin.Caller, w acmeadmin.Window) (acmeadmin.Window, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.windows = append(a.tokens, c.Token), append(a.windows, w)
	if a.winErr != nil {
		return acmeadmin.Window{}, a.command, a.winErr
	}
	return w, a.command, nil
}

// SetMode sets the mode of the stub's record, as the agent does.
func (a *stubACME) SetMode(_ context.Context, c acmeadmin.Caller, mode string) (acmeadmin.Renewal, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.modes = append(a.tokens, c.Token), append(a.modes, mode)
	if a.modeErr != nil {
		return acmeadmin.Renewal{}, a.command, a.modeErr
	}
	r := *a.state.Renewal
	r.Mode = mode
	a.state.Renewal = &r
	return r, a.command, nil
}

func (a *stubACME) Put(_ context.Context, c acmeadmin.Caller, action string, r acmeadmin.PutRequest) (acmeadmin.Operation, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.puts = append(a.tokens, c.Token), append(a.puts, stubPut{action, r})
	if a.putErr != nil {
		return acmeadmin.Operation{}, a.command, a.putErr
	}
	return acmeadmin.Operation{Command: a.command, Action: action, Names: r.Names, Step: "etat"}, a.command, nil
}

func (a *stubACME) State(_ context.Context, c acmeadmin.Caller) (acmeadmin.State, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.readings = append(a.tokens, c.Token), a.readings+1
	return a.state, a.stErr
}

func (a *stubACME) Events(_ context.Context, c acmeadmin.Caller) (acmeadmin.Events, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.readings = append(a.tokens, c.Token), a.readings+1
	return a.events, a.evErr
}

func (a *stubACME) Certificates(_ context.Context, c acmeadmin.Caller) (acmeadmin.Certificates, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.certReads = append(a.tokens, c.Token), a.certReads+1
	if a.certsErr != nil {
		return acmeadmin.Certificates{}, a.certsErr
	}
	return a.certs, nil
}

func (a *stubACME) asked() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.readings
}

// withACME gives the harness the demo's agent, as -demo does: getCertificateInfo on the server, from
// the demo directory.
func (h *harness) withACME() *acmeadmin.Demo {
	check := easadmin.DirectoryCheck(h.spy)
	d := acmeadmin.NewDemo(time.Now(), func(ctx context.Context, token, right string) (bool, error) {
		return check(ctx, token, "server", mainServer, right)
	}, mainServer)
	h.server.UseACME(d)
	return d
}

// auditOf returns the lines of the audit journal for action.
func (h *harness) auditOf(action string) []Event {
	h.t.Helper()
	var out []Event
	for _, l := range strings.Split(strings.TrimSpace(h.auditLines()), "\n") {
		var e Event
		if json.Unmarshal([]byte(l), &e) == nil && e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

const lePage = "/ngadmin/certificats/" + mainServer + "/letsencrypt"

// opRunning is the label of an operation without an end. Other words of the page say « en cours »,
// those of the controls that run.
const opRunning = `<span class="etiquette locked">en cours</span>`

var (
	formTag   = regexp.MustCompile(`(?s)(<form\b[^>]*>)(.*?)</form>`)
	indicator = regexp.MustCompile(`(?s)<p\b([^>]*\bid="controles-en-cours"[^>]*)>(.*?)</p>`)
)

// formOf returns the opening tag of the form of the page with that id, and what it holds; "" when
// there is none.
func formOf(body, id string) (tag, inner string) {
	for _, m := range formTag.FindAllStringSubmatch(body, -1) {
		if strings.Contains(m[1], `id="`+id+`"`) {
			return m[1], m[2]
		}
	}
	return "", ""
}

// The stylesheet hides the indicators, and shows one while its request runs: htmx does not add its
// own styles (includeIndicatorStyles false).
func TestIndicatorStyles(t *testing.T) {
	css, err := staticFS.ReadFile("static/console.css")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`\.htmx-indicator\s*\{[^}]*display:\s*none`).Match(css) ||
		!regexp.MustCompile(`\.htmx-request\.htmx-indicator|\.htmx-indicator\.htmx-request`).Match(css) {
		t.Error("console.css : pas de règle pour les indicateurs de htmx")
	}
}

// The button, on the card of the console's server only, when the console is given the agent.
func TestLetsEncryptButton(t *testing.T) {
	h := newHarness(t).inFrench()
	h.signIn("admin@exemple.test")
	h.server.HostedOn(mainServer)
	if _, body := h.get("/ngadmin/certificats"); strings.Contains(body, "/letsencrypt") || !strings.Contains(body, "/commercial") {
		t.Error("bouton sans l'agent")
	}
	a := &stubACME{}
	h.server.UseACME(a)
	_, body := h.get("/ngadmin/certificats")
	if !strings.Contains(body, `href="`+lePage+`"`) || strings.Contains(body, archiveServer+"/letsencrypt") {
		t.Errorf("bouton : %s", body)
	}
	if a.asked() != 0 {
		t.Error("la page des certificats a demandé à l'agent")
	}
}

// The page is the console's server's only, and the console must be given the agent.
func TestLetsEncryptOwnServerOnly(t *testing.T) {
	h := newHarness(t).inFrench()
	h.signIn("admin@exemple.test")
	if res, body := h.get(lePage); res.StatusCode != http.StatusNotFound || !strings.Contains(body, "(-acme)") {
		t.Errorf("sans l'agent : %d", res.StatusCode)
	}
	a := &stubACME{}
	h.server.UseACME(a)
	if res, body := h.get(lePage); res.StatusCode != http.StatusConflict || !strings.Contains(body, "ne sait pas à quel serveur") {
		t.Errorf("sans -zimbra-nom : %d", res.StatusCode)
	}
	h.server.HostedOn(mainServer)
	if res, body := h.get("/ngadmin/certificats/" + archiveServer + "/letsencrypt"); res.StatusCode != http.StatusConflict ||
		!strings.Contains(body, "que sur le serveur où il tourne") || !strings.Contains(body, "Pour "+archiveServer) {
		t.Errorf("autre serveur : %d", res.StatusCode)
	}
	if res, _ := h.get("/ngadmin/certificats/absent.exemple.test/letsencrypt"); res.StatusCode != http.StatusNotFound {
		t.Errorf("serveur inconnu : %d", res.StatusCode)
	}
	if a.asked() != 0 {
		t.Errorf("l'agent demandé %d fois pour un autre serveur", a.asked())
	}
	// The commercial page keeps its words.
	if _, body := h.get("/ngadmin/certificats/" + archiveServer + "/commercial"); !strings.Contains(body, "passez par la console de ce serveur, ou par zmcertmgr") {
		t.Error("page commerciale")
	}
}

// The demo's agent: the window, the restart that waits, the last operation, the lines. A reading
// given is not journaled, and the token is the session's.
func TestLetsEncryptDemo(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	h.withACME()
	h.signIn("admin@exemple.test")
	res, body := h.get(lePage)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d : %s", res.StatusCode, body)
	}
	fp := strings.Repeat("3f9a", 16)
	for _, want := range []string{
		"chaque jour de 03:00 à 04:00",
		"le redémarrage de LDAP et de mailboxd, depuis le",
		"obtenir (production)",
		`title="` + fp + `">` + fp[:16] + "…</code>",
		"<td>443</td>", "écarté",
		"contrôles", "défi", "attente de la fenêtre", "admin@exemple.test",
		"Les 50 dernières lignes",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if strings.Contains(body, "Lignes illisibles") || strings.Contains(body, opRunning) {
		t.Error("illisibles ou opération en cours, dans la démo")
	}
	// The demo's server is in redirect mode: the controls are offered.
	if strings.Contains(body, proxyHTTPS) || !strings.Contains(body, `id="controles"`) {
		t.Error("contrôles non offerts dans la démo")
	}
	// While the controls run, their form says so and its button waits: the words are the form's, not
	// the operation's.
	tag, inner := formOf(body, "controles")
	if !strings.Contains(tag, `hx-indicator="#controles-en-cours"`) || !strings.Contains(tag, `hx-disabled-elt="find button"`) {
		t.Errorf("formulaire des contrôles : %s", tag)
	}
	if m := indicator.FindStringSubmatch(inner); m == nil || !strings.Contains(m[1], `role="status"`) ||
		!strings.Contains(m[1], "htmx-indicator") || !strings.Contains(m[2], "Contrôles en cours…") ||
		!strings.Contains(m[2], "quitter la page les arrête") {
		t.Errorf("indicateur des contrôles : %v", m)
	}
	if lines := h.auditOf("certificate.state"); len(lines) != 0 {
		t.Errorf("lecture journalisée : %+v", lines)
	}
}

func TestLetsEncryptAbsent(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	a := &stubACME{absent: true}
	h.server.UseACME(a)
	h.signIn("admin@exemple.test")
	res, body := h.get(lePage)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "ne tourne pas sur ce serveur") || strings.Contains(body, "Redémarrages") {
		t.Errorf("%d : %s", res.StatusCode, body)
	}
	if a.asked() != 0 {
		t.Error("l'agent absent, et demandé")
	}
}

// A right refused is the page's, named; it is journaled once for the page.
func TestLetsEncryptRefused(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	refusal := &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: acmeadmin.RightRead,
		Message: "il manque le droit getCertificateInfo sur le serveur " + mainServer}
	a := &stubACME{stErr: refusal, evErr: refusal}
	h.server.UseACME(a)
	h.signIn("admin@exemple.test")
	res, body := h.get(lePage)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "demande le droit getCertificateInfo sur le serveur "+mainServer) ||
		strings.Contains(body, "Redémarrages") {
		t.Errorf("%d : %s", res.StatusCode, body)
	}
	lines := h.auditOf("certificate.state")
	if len(lines) != 1 || lines[0].Result != "refuse" || lines[0].Code != "acme.right" || lines[0].Target == nil ||
		lines[0].Target.Type != "server" || lines[0].Target.Name != mainServer || lines[0].Admin == nil {
		t.Errorf("audit : %+v", lines)
	}
	// The demo's agent refuses an administrator without the right, as the agent does.
	h2 := newHarness(t).inFrench()
	h2.server.HostedOn(mainServer)
	h2.server.UseACME(acmeadmin.NewDemo(time.Now(), func(context.Context, string, string) (bool, error) { return false, nil }, mainServer))
	h2.signIn("admin@exemple.test")
	if res, body := h2.get(lePage); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit getCertificateInfo") {
		t.Errorf("démo sans le droit : %d", res.StatusCode)
	}
}

// The session the agent no longer takes is ended, as when Zimbra refuses the token.
func TestLetsEncryptSession(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	gone := &acmeadmin.Error{Status: http.StatusUnauthorized, Reason: acmeadmin.ReasonSession}
	h.server.UseACME(&stubACME{evErr: gone})
	h.signIn("admin@exemple.test")
	res, _ := h.get(lePage)
	if res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ngadmin/connexion") {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if res, _ := h.get("/ngadmin/certificats"); res.StatusCode != http.StatusSeeOther {
		t.Errorf("session gardée : %d", res.StatusCode)
	}
}

// An error of one reading stays in its block; the other is shown.
func TestLetsEncryptBlocks(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	a := &stubACME{
		state: acmeadmin.State{Window: acmeadmin.Window{Hour: 23, Hours: 2}, Operation: &acmeadmin.Operation{Command: "c1",
			Action: "certificate.acme.try", Env: "essai", Started: time.Now().Add(-time.Minute), Step: "defi"}},
		evErr: &acmeadmin.Error{Status: http.StatusInternalServerError, Reason: acmeadmin.ReasonRead,
			Message: "le journal de l'agent ne se lit pas : <b>gras</b>"},
	}
	h.server.UseACME(a)
	h.signIn("admin@exemple.test")
	res, body := h.get(lePage)
	if res.StatusCode != http.StatusInternalServerError {
		t.Errorf("statut %d", res.StatusCode)
	}
	for _, want := range []string{"chaque jour de 23:00 à 01:00", "aucun redémarrage", "essai à blanc (essai)", opRunning, "défi",
		"ne lit pas son journal", "&lt;b&gt;gras&lt;/b&gt;"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if strings.Contains(body, "<b>gras") || strings.Contains(body, "Les 50 dernières lignes") {
		t.Error("message non échappé, ou journal montré")
	}
	if lines := h.auditOf("certificate.state"); len(lines) != 1 || lines[0].Result != "erreur" || lines[0].Code != "acme.read" {
		t.Errorf("audit : %+v", lines)
	}
	if len(a.tokens) != 2 || a.tokens[0] == "" || a.tokens[0] != a.tokens[1] {
		t.Errorf("jetons : %q", a.tokens)
	}

	// The other way round: the state that fails, the lines shown, escaped, the unread counted.
	a.stErr, a.evErr = &acmeadmin.Error{Reason: acmeadmin.ReasonUnreachable}, nil
	a.events = acmeadmin.Events{Unread: 3, List: []acmeadmin.Event{{T: time.Now(), ID: "i1", Action: "certificate.restart",
		Step: "alerte", Result: "erreur", Detail: "<script>x</script>", Names: []string{"mail.exemple.test"}}}}
	res, body = h.get(lePage)
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("statut %d", res.StatusCode)
	}
	for _, want := range []string{"systemctl status fluid-ng-admin-acme", "redémarrage", "alerte", "&lt;script&gt;x&lt;/script&gt;",
		"Lignes illisibles, non montrées : 3."} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if strings.Contains(body, "<script>x") || strings.Contains(body, "chaque jour de") {
		t.Error("détail non échappé, ou état montré")
	}
	if lines := h.auditOf("certificate.state"); len(lines) != 2 || lines[1].Code != "acme.unreachable" {
		t.Errorf("audit : %+v", lines)
	}

	// A late agent.
	a.stErr = context.DeadlineExceeded
	if res, body := h.get(lePage); res.StatusCode != http.StatusGatewayTimeout || !strings.Contains(body, "pas répondu à temps") {
		t.Errorf("en retard : %d", res.StatusCode)
	}
}

func (a *stubACME) MailChecks(_ context.Context, c acmeadmin.Caller, domain string, key mailcheck.Record) (mailcheck.Report, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.mailAsked = append(a.tokens, c.Token), append(a.mailAsked, key)
	return a.report, a.mailErr
}

func (a *stubACME) MakeDKIM(_ context.Context, c acmeadmin.Caller, domain string) (acmeadmin.DKIMKey, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens, a.dkimMade = append(a.tokens, c.Token), append(a.dkimMade, domain)
	return a.dkim, a.command, a.dkimErr
}

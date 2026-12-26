// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
)

func (h *harness) adminID() string {
	h.server.mu.Lock()
	defer h.server.mu.Unlock()
	for _, se := range h.server.sessions {
		return se.who.ID
	}
	return ""
}

// The steps of the checks, read beside the form while its request runs: the lines of this
// administrator since the sending, until the last one, or for 3 minutes.
func TestLetsEncryptSteps(t *testing.T) {
	a := &stubACME{summary: leOrderSummary(), command: leCommand, account: acmeadmin.Account{Registered: true}}
	h := leHarness(t, a)
	const steps = lePage + "/etapes"
	_, body := h.get(lePage)
	if !strings.Contains(body, `<div hx-get="`+steps+`" hx-trigger="submit from:#controles delay:300ms" hx-swap="outerHTML"></div>`) {
		t.Error("rien n'attend l'envoi des contrôles")
	}
	if _, body := h.get(leStart); !strings.Contains(body, `hx-trigger="submit from:#obtenir delay:300ms"`) {
		t.Error("rien n'attend l'envoi de « Continuer »")
	}
	// Nothing sent yet: nothing listed, and read again.
	res, body := h.get(steps)
	if res.StatusCode != http.StatusOK || strings.Contains(body, "<table") || !strings.Contains(body, `hx-trigger="load delay:1s"`) ||
		!strings.Contains(body, `hx-get="`+steps+`?from=`) || strings.Contains(body, "<nav") {
		t.Fatalf("avant l'envoi : %d %s", res.StatusCode, body)
	}
	h.post(leControls, url.Values{"csrf": {h.csrf(lePage)}, "environnement": {"production"}, "taille": {"2048"}})
	me, other := &acmeadmin.Admin{ID: h.adminID()}, &acmeadmin.Admin{ID: "autre"}
	now := time.Now().Add(time.Second)
	line := func(who *acmeadmin.Admin, at time.Time, action, step, result, detail string) acmeadmin.Event {
		return acmeadmin.Event{T: at, Admin: who, Action: action, Step: step, Result: result, Detail: detail}
	}
	// The latest first, as the agent gives them.
	under := []acmeadmin.Event{
		line(other, now, actionChecks, "end", "ok", "d'un autre"),
		line(me, now, actionChecks, "probes", "ok", strings.Repeat("s", 200)),
		line(me, now, actionChecks, "request", "", "demandé"),
		line(me, now, acmeadmin.ActionRestart, "end", "ok", "un redémarrage"),
		line(me, now.Add(-time.Hour), actionChecks, "end", "ok", "d'avant"),
	}
	a.mu.Lock()
	a.events = acmeadmin.Events{List: under}
	a.mu.Unlock()
	_, body = h.get(steps)
	for _, want := range []string{"sondes", "demande", strings.Repeat("s", stepDetail) + "…", `hx-trigger="load delay:1s"`} {
		if !strings.Contains(body, want) {
			t.Errorf("en cours : manque %q dans %s", want, body)
		}
	}
	for _, no := range []string{"d&#39;un autre", "un redémarrage", "d&#39;avant", strings.Repeat("s", stepDetail+1)} {
		if strings.Contains(body, no) {
			t.Errorf("en cours : %q listé", no)
		}
	}
	if strings.Index(body, "<td>demande</td>") > strings.Index(body, "<td>sondes</td>") {
		t.Error("les étapes ne sont pas dans l'ordre")
	}
	// The last line ends the reading.
	a.mu.Lock()
	a.events = acmeadmin.Events{List: append([]acmeadmin.Event{line(me, now, actionChecks, "end", "ok", "fini")}, under...)}
	a.mu.Unlock()
	if _, body := h.get(steps); !strings.Contains(body, "fini") || strings.Contains(body, "hx-get") {
		t.Errorf("la ligne de fin n'arrête pas : %s", body)
	}
	// And so do 3 minutes.
	a.mu.Lock()
	a.events = acmeadmin.Events{List: under}
	a.mu.Unlock()
	from := "?from=" + strconv.FormatInt(time.Now().Add(-stepsFor).Unix(), 10)
	if _, body := h.get(steps + from); strings.Contains(body, "hx-get") {
		t.Errorf("relu au-delà de 3 minutes : %s", body)
	}
}

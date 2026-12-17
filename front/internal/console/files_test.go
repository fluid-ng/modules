// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

const mta = "mail.exemple.test"

func (h *harness) queueCalls() int {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return h.spy.queueCalls
}

func TestQueuePages(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	res, _ := h.get("/ngadmin/files")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/files/"+mta {
		t.Fatalf("un seul MTA : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, body := h.get("/ngadmin/files/" + mta)
	for _, want := range []string{`href="/ngadmin/files/mail.exemple.test/deferred">En attente d&#39;un nouvel essai</a>`, `<td class="num">4</td>`,
		`<td class="num">1</td>`, `aria-current="page">Files d&#39;attente`} {
		if !strings.Contains(body, want) {
			t.Errorf("comptes : %s absent", want)
		}
	}
	_, body = h.get("/ngadmin/files/" + mta + "/deferred")
	for _, want := range []string{"louis.moreau@exemple.test", "devis@client-ancien.test", "1.1 Mo", "connection timed out",
		"?champ=todomain&amp;valeur=client-ancien.test", ">4 messages<"} {
		if !strings.Contains(body, want) {
			t.Errorf("file : %s absent", want)
		}
	}
	// A term of the server's summary filters the list.
	_, body = h.get("/ngadmin/files/" + mta + "/deferred?champ=todomain&valeur=fournisseur.test")
	if !strings.Contains(body, "compta@fournisseur.test") || strings.Contains(body, "devis@client-ancien.test") || !strings.Contains(body, "tout montrer") {
		t.Error("filtre par domaine destinataire")
	}
	if res, _ := h.get("/ngadmin/files/" + mta + "/inconnue"); res.StatusCode != http.StatusNotFound {
		t.Errorf("file inconnue : %d", res.StatusCode)
	}
}

// The dedicated test of deleting: the message as the server sees it first, then, after five
// minutes, the password and the code; nothing reaches the server before; the audit holds the
// confirmation, then the intention with the message, never the password.
func TestQueueDeleteShowsTheMessageThenAsksConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	tok := h.csrf("/ngadmin/files/" + mta + "/deferred")
	form := url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"deferred"}, "op": {"delete"}, "id": {"7C1E0D5B2A"}}
	res, body := h.post("/ngadmin/files/action", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Supprimer définitivement ce message ?") ||
		!strings.Contains(body, "louis.moreau@exemple.test") || !strings.Contains(body, `name="certain" value="1"`) || h.queueCalls() != 0 {
		t.Fatalf("récapitulatif attendu : %d, %d appel(s)", res.StatusCode, h.queueCalls())
	}
	form.Set("certain", "1")
	res, body = h.post("/ngadmin/files/action", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.queueCalls() != 0 {
		t.Fatalf("confirmation attendue : %d", res.StatusCode)
	}
	for _, f := range []string{`name="id" value="7C1E0D5B2A"`, `name="op" value="delete"`, `name="certain" value="1"`,
		"Supprimer définitivement le message 7C1E0D5B2A de louis.moreau@exemple.test à devis@client-ancien.test"} {
		if !strings.Contains(body, f) {
			t.Errorf("confirmation : %s absent", f)
		}
	}
	const secret = "mot-de-passe-de-confirmation"
	if res, body = h.post("/ngadmin/files/action", confirmWith(form, secret, "000000")); res.StatusCode != http.StatusUnauthorized ||
		h.queueCalls() != 0 || strings.Contains(body, secret) {
		t.Fatalf("mauvais code : %d, %d appel(s)", res.StatusCode, h.queueCalls())
	}
	res, _ = h.post("/ngadmin/files/action", confirmWith(form, secret, demo.Code))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/files/"+mta+"/deferred" || h.queueCalls() != 1 {
		t.Fatalf("bon code : %d %s, %d appel(s)", res.StatusCode, res.Header.Get("Location"), h.queueCalls())
	}
	h.spy.mu.Lock()
	revoked := slices.Contains(h.spy.logouts, h.spy.tokens[len(h.spy.tokens)-2])
	h.spy.mu.Unlock()
	if !revoked {
		t.Error("le jeton de la confirmation doit être révoqué")
	}
	if _, body = h.get("/ngadmin/files/" + mta + "/deferred"); strings.Contains(body, `name="id" value="7C1E0D5B2A"`) || !strings.Contains(body, "Message 7C1E0D5B2A supprimé.") {
		t.Error("le message doit avoir quitté la file")
	}
	lines := h.auditLines()
	if strings.Contains(lines, secret) {
		t.Error("le mot de passe est dans le journal")
	}
	i := strings.Index(lines, `"action":"confirmation","resultat":"ok"`)
	j := strings.Index(lines, `"action":"queue.delete","soap":["MailQueueAction"],"cible":{"type":"server","nom":"mail.exemple.test"}`)
	if i < 0 || j < i {
		t.Fatal("journal : la confirmation, puis l'intention")
	}
	if !strings.Contains(lines[j:], `"de":"louis.moreau@exemple.test"`) || !strings.Contains(lines[j:], `"id":"7C1E0D5B2A"`) {
		t.Error("journal : le message dès l'intention")
	}
}

// Within the five minutes, requeueing goes from the summary straight to the server.
func TestQueueRequeueWithinWindow(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/files/" + mta + "/hold")
	form := url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"hold"}, "op": {"requeue"}, "id": {"5D6C7B8A9F"}}
	if res, body := h.post("/ngadmin/files/action", form); res.StatusCode != http.StatusOK || !strings.Contains(body, "Relancer ce message ?") {
		t.Fatalf("récapitulatif : %d", res.StatusCode)
	}
	form.Set("certain", "1")
	res, _ := h.post("/ngadmin/files/action", form)
	if res.StatusCode != http.StatusSeeOther || h.queueCalls() != 1 || !strings.Contains(h.auditLines(), `"action":"queue.requeue"`) {
		t.Errorf("relance : %d, %d appel(s)", res.StatusCode, h.queueCalls())
	}
}

// The server reads the single id ALL as the whole queue: the console sends only ids of messages.
func TestQueueRefusesWhatIsNotAMessageID(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/files/" + mta + "/deferred")
	for _, id := range []string{"ALL", "all", "4B3F2A1C9D,7C1E0D5B2A", "../4B3F", "", "4B3F 2A1C"} {
		for _, certain := range []string{"", "1"} {
			res, _ := h.post("/ngadmin/files/action", url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"deferred"}, "op": {"delete"},
				"id": {id}, "certain": {certain}})
			if res.StatusCode != http.StatusBadRequest {
				t.Errorf("id %q : %d", id, res.StatusCode)
			}
		}
	}
	for _, bad := range []url.Values{{"op": {"flush"}}, {"file": {"maildrop"}}} {
		form := url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"deferred"}, "op": {"delete"}, "id": {"4B3F2A1C9D"}, "certain": {"1"}}
		for k, v := range bad {
			form[k] = v
		}
		if res, _ := h.post("/ngadmin/files/action", form); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%v : %d", bad, res.StatusCode)
		}
	}
	if h.queueCalls() != 0 {
		t.Errorf("%d appel(s)", h.queueCalls())
	}
	if _, body := h.get("/ngadmin/files/" + mta + "/deferred"); !strings.Contains(body, ">4 messages<") {
		t.Error("la file doit être intacte")
	}
}

func TestQueueMessageGone(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/files/" + mta + "/deferred")
	res, body := h.post("/ngadmin/files/action", url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"deferred"}, "op": {"delete"},
		"id": {"FFFFFFFFFF"}, "certain": {"1"}})
	if res.StatusCode != http.StatusNotFound || !strings.Contains(body, "plus dans la file") || h.queueCalls() != 0 {
		t.Errorf("message parti : %d", res.StatusCode)
	}
}

// A visit does not read the queue again while the last reading is recent, nor while one runs: the
// server empties its index during a reading. An old reading, or the button, reads it again.
func TestQueueReadAgainOnlyWhenOld(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	scans := func(set func(*spy), path string) []bool {
		h.spy.mu.Lock()
		h.spy.queueScans = nil
		set(h.spy)
		h.spy.mu.Unlock()
		h.get(path)
		h.spy.mu.Lock()
		defer h.spy.mu.Unlock()
		return slices.Clone(h.spy.queueScans)
	}
	now := h.server.now()
	page := "/ngadmin/files/" + mta + "/deferred"
	for _, c := range []struct {
		label string
		set   func(*spy)
		path  string
		want  []bool
	}{
		{"lecture récente", func(s *spy) { s.scannedAt = now.Add(-time.Minute) }, page, []bool{false}},
		{"lecture ancienne", func(s *spy) { s.scannedAt = now.Add(-3 * time.Minute) }, page, []bool{false, true}},
		{"lecture en cours", func(s *spy) { s.scannedAt, s.scanFlag = now.Add(-3*time.Minute), true }, page, []bool{false}},
		{"bouton Relire", func(s *spy) { s.scannedAt, s.scanFlag = now.Add(-time.Minute), false }, page + "?relire=1", []bool{true}},
		{"filtre, lecture ancienne", func(s *spy) { s.scannedAt = now.Add(-3 * time.Minute) }, page + "?champ=todomain&valeur=fournisseur.test", []bool{false}},
		{"page suivante, lecture ancienne", func(s *spy) {}, page + "?debut=30", []bool{false}},
	} {
		if got := scans(c.set, c.path); !slices.Equal(got, c.want) {
			t.Errorf("%s : lectures %v, attendu %v", c.label, got, c.want)
		}
	}
}

// While the server reads the queue again, its index is empty: a message not found is not said gone,
// and nothing is asked of the server.
func TestQueueActionWhileTheServerReads(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/files/" + mta + "/deferred")
	h.spy.mu.Lock()
	h.spy.scanning = true
	h.spy.mu.Unlock()
	res, body := h.post("/ngadmin/files/action", url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"deferred"}, "op": {"delete"},
		"id": {"FFFFFFFFFF"}, "certain": {"1"}})
	if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "relit la file") || strings.Contains(body, "plus dans la file") ||
		h.queueCalls() != 0 {
		t.Errorf("pendant la lecture : %d, %d action(s)", res.StatusCode, h.queueCalls())
	}
	// Found while the server still reads: the message is there, the summary is shown.
	h.spy.mu.Lock()
	h.spy.scanning, h.spy.scanFlag = false, true
	h.spy.mu.Unlock()
	res, body = h.post("/ngadmin/files/action", url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"deferred"}, "op": {"delete"},
		"id": {"7C1E0D5B2A"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "louis.moreau@exemple.test") || h.queueCalls() != 0 {
		t.Errorf("trouvé pendant la lecture : %d", res.StatusCode)
	}
}

// A reading the server never finishes: past queueStuck, the
// page says the reading has most likely failed, where to see it and what to do; a message absent
// from the last reading is said the same way. The time a server gives while it reads is the current
// time: never shown as the time of a reading. Each queue is counted apart, from the first answer
// that said it reads, and forgotten once one says it is over.
func TestQueueReadingThatNeverEnds(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/files/" + mta + "/deferred")
	h.spy.mu.Lock()
	h.spy.scanning = true
	h.spy.mu.Unlock()
	const stuck = "sans doute échoué"
	_, body := h.get("/ngadmin/files/" + mta + "/deferred")
	if !strings.Contains(body, "Le serveur la lit encore") || strings.Contains(body, stuck) || strings.Contains(body, "lue le") {
		t.Fatal("début de la lecture")
	}
	h.later(queueStuck - time.Minute)
	if _, body := h.get("/ngadmin/files/" + mta + "/deferred"); strings.Contains(body, stuck) {
		t.Error("échec dit avant queueStuck")
	}
	h.later(queueStuck + time.Minute)
	_, body = h.get("/ngadmin/files/" + mta + "/deferred")
	if !strings.Contains(body, stuck) || !strings.Contains(body, "au moins 16 minutes") || !strings.Contains(body, "zmmailboxdctl restart") ||
		!strings.Contains(body, "mailbox.log") || strings.Contains(body, "Le serveur la lit encore") || strings.Contains(body, "lue le") {
		t.Error("lecture bloquée non dite")
	}
	// Another queue of the same server is counted apart: its reading has just been seen.
	if _, body := h.get("/ngadmin/files/" + mta + "/hold"); strings.Contains(body, stuck) {
		t.Error("hold : l'échec de deferred dit")
	}
	res, body := h.post("/ngadmin/files/action", url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"deferred"}, "op": {"delete"},
		"id": {"FFFFFFFFFF"}, "certain": {"1"}})
	if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, stuck) || h.queueCalls() != 0 {
		t.Errorf("action pendant une lecture bloquée : %d", res.StatusCode)
	}
	// Over: forgotten. A new reading starts its own count.
	h.spy.mu.Lock()
	h.spy.scanning = false
	h.spy.mu.Unlock()
	if _, body := h.get("/ngadmin/files/" + mta + "/deferred"); strings.Contains(body, stuck) || !strings.Contains(body, "lue le") {
		t.Error("fin de la lecture")
	}
	h.spy.mu.Lock()
	h.spy.scanning = true
	h.spy.mu.Unlock()
	if _, body := h.get("/ngadmin/files/" + mta + "/deferred"); strings.Contains(body, stuck) {
		t.Error("nouvelle lecture : l'ancienne comptée")
	}
}

func TestQueueFlush(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/files/" + mta)
	form := url.Values{"csrf": {tok}, "serveur": {mta}}
	if res, body := h.post("/ngadmin/files/relancer", form); res.StatusCode != http.StatusOK || !strings.Contains(body, "les 4 message(s) en attente") ||
		h.queueCalls() != 0 {
		t.Fatalf("récapitulatif : %d", res.StatusCode)
	}
	// More than five minutes after the code: the password and a code again, before anything leaves.
	h.later(confirmWindow + time.Minute)
	form.Set("certain", "1")
	res, body := h.post("/ngadmin/files/relancer", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.queueCalls() != 0 {
		t.Fatalf("confirmation attendue : %d, %d appel(s)", res.StatusCode, h.queueCalls())
	}
	res, _ = h.post("/ngadmin/files/relancer", confirmWith(form, "x", demo.Code))
	if res.StatusCode != http.StatusSeeOther || h.queueCalls() != 1 {
		t.Fatalf("relance : %d", res.StatusCode)
	}
	if _, body := h.get("/ngadmin/files/" + mta); !strings.Contains(body, "File relancée") || !strings.Contains(body, `<td class="num">3</td>`) {
		t.Error("la boîte pleine est partie, les trois autres attendent encore")
	}
	if !strings.Contains(h.auditLines(), `"action":"queue.requeue_all","soap":["MailQueueFlush"]`) {
		t.Error("journal : relance de la file")
	}
}

// A delegated administrator without manageMailQueue: the server refuses, reading as well.
func TestQueueDelegated(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	if _, body := h.get("/ngadmin/files"); !strings.Contains(body, "Aucun MTA visible") {
		t.Error("liste des MTA d'un délégué")
	}
	if res, body := h.get("/ngadmin/files/" + mta); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "manageMailQueue") {
		t.Errorf("comptes : %d", res.StatusCode)
	}
	tok := h.csrf("/ngadmin/administrateurs")
	res, _ := h.post("/ngadmin/files/action", url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"deferred"}, "op": {"delete"},
		"id": {"4B3F2A1C9D"}, "certain": {"1"}})
	if res.StatusCode != http.StatusForbidden || h.queueCalls() != 0 {
		t.Errorf("suppression par un délégué : %d, %d appel(s)", res.StatusCode, h.queueCalls())
	}
}

func TestQueueAuditDownMeansNoAction(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/files/" + mta)
	h.server.audit.Close()
	res, _ := h.post("/ngadmin/files/action", url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"deferred"}, "op": {"delete"},
		"id": {"4B3F2A1C9D"}, "certain": {"1"}})
	res2, _ := h.post("/ngadmin/files/relancer", url.Values{"csrf": {tok}, "serveur": {mta}, "certain": {"1"}})
	if res.StatusCode != http.StatusServiceUnavailable || res2.StatusCode != http.StatusServiceUnavailable || h.queueCalls() != 0 {
		t.Errorf("journal fermé : %d, %d, %d appel(s)", res.StatusCode, res2.StatusCode, h.queueCalls())
	}
}

// mailboxd reads the queue on the MTA over SSH: when it cannot, its words are shown.
func TestQueueServerFailure(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.spy.queueErr = errors.New("zimbra : service.FAILURE (system failure: exception executing command: zmqstat all)")
	res, body := h.get("/ngadmin/files/" + mta)
	if res.StatusCode != http.StatusBadGateway || !strings.Contains(body, "par SSH") || !strings.Contains(body, "zmqstat all") {
		t.Errorf("panne : %d", res.StatusCode)
	}
}

// Holding and releasing take the path of the other actions: the message as the server sees it first,
// then the server, within the five minutes. The queue it goes to is the one the server puts it in.
func TestQueueHoldThenRelease(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/files/" + mta + "/deferred")
	form := url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"deferred"}, "op": {"hold"}, "id": {"7C1E0D5B2A"}}
	res, body := h.post("/ngadmin/files/action", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Retenir ce message ?") || !strings.Contains(body, "file des messages retenus") || !strings.Contains(body, "n’expire pas") ||
		!strings.Contains(body, "louis.moreau@exemple.test") || h.queueCalls() != 0 {
		t.Fatalf("récapitulatif : %d, %d appel(s)", res.StatusCode, h.queueCalls())
	}
	form.Set("certain", "1")
	if res, _ = h.post("/ngadmin/files/action", form); res.StatusCode != http.StatusSeeOther || h.queueCalls() != 1 ||
		!strings.Contains(h.auditLines(), `"action":"queue.hold","soap":["MailQueueAction"]`) {
		t.Fatalf("retenue : %d, %d appel(s)", res.StatusCode, h.queueCalls())
	}
	if _, body = h.get("/ngadmin/files/" + mta + "/hold"); !strings.Contains(body, `name="id" value="7C1E0D5B2A"`) {
		t.Fatal("le message doit être dans la file des retenus")
	}
	// Released: the page says that it goes to the waiting messages, and may expire again.
	tok = h.csrf("/ngadmin/files/" + mta + "/hold")
	form = url.Values{"csrf": {tok}, "serveur": {mta}, "file": {"hold"}, "op": {"release"}, "id": {"7C1E0D5B2A"}}
	res, body = h.post("/ngadmin/files/action", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Libérer ce message ?") || !strings.Contains(body, "peut de nouveau expirer") {
		t.Fatalf("récapitulatif de la libération : %d", res.StatusCode)
	}
	form.Set("certain", "1")
	if res, _ = h.post("/ngadmin/files/action", form); res.StatusCode != http.StatusSeeOther || h.queueCalls() != 2 ||
		!strings.Contains(h.auditLines(), `"action":"queue.release","soap":["MailQueueAction"]`) {
		t.Fatalf("libération : %d, %d appel(s)", res.StatusCode, h.queueCalls())
	}
	if _, body = h.get("/ngadmin/files/" + mta + "/deferred"); !strings.Contains(body, `name="id" value="7C1E0D5B2A"`) {
		t.Error("le message libéré doit être dans la file des messages en attente")
	}
}

// An action is for the queues it means: holding is from a queue that delivers, releasing from the hold
// queue alone. Any other pair is refused whole, before the message is read and with nothing sent.
func TestQueueRefusesAnActionOnTheWrongQueue(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/files/" + mta + "/deferred")
	for _, c := range []struct{ op, queue string }{
		{"hold", "hold"}, {"hold", "corrupt"},
		{"release", "deferred"}, {"release", "incoming"}, {"release", "active"}, {"release", "corrupt"},
	} {
		for _, certain := range []string{"", "1"} {
			res, body := h.post("/ngadmin/files/action", url.Values{"csrf": {tok}, "serveur": {mta}, "file": {c.queue}, "op": {c.op},
				"id": {"7C1E0D5B2A"}, "certain": {certain}})
			if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "ne s’applique pas") {
				t.Errorf("%s sur %s : %d", c.op, c.queue, res.StatusCode)
			}
		}
	}
	if h.queueCalls() != 0 {
		t.Errorf("%d appel(s)", h.queueCalls())
	}
}

// The page of a queue offers the actions that fit it.
func TestQueuePageOffersTheActionsThatFit(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	for _, c := range []struct {
		queue         string
		hold, release bool
	}{{"deferred", true, false}, {"hold", false, true}, {"corrupt", false, false}} {
		_, body := h.get("/ngadmin/files/" + mta + "/" + c.queue)
		if strings.Contains(body, `name="op" value="hold"`) != c.hold || strings.Contains(body, `name="op" value="release"`) != c.release {
			t.Errorf("file %s : retenir %v, libérer %v attendus", c.queue, c.hold, c.release)
		}
	}
}

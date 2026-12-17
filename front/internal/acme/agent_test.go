// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/fluid-ng/modules/front/internal/auditchain"
)

// testAgent: an agent on m, with a journal and a state of its own. stops gets each call of Stop.
type testAgent struct {
	*Agent
	journal string
	state   string
	mu      sync.Mutex
	stops   []error
}

func newTestAgent(t *testing.T, m *mailboxd) *testAgent {
	t.Helper()
	dir := t.TempDir()
	ta := &testAgent{journal: filepath.Join(dir, "acme.jsonl"), state: filepath.Join(dir, "etat")}
	if err := os.Mkdir(ta.state, 0o700); err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(ta.journal, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	ta.Agent = &Agent{Rights: m.rights(t), Store: &StateStore{Dir: ta.state}, Journal: j, Stop: func(err error) {
		ta.mu.Lock()
		ta.stops = append(ta.stops, err)
		ta.mu.Unlock()
	}}
	return ta
}

func (ta *testAgent) stopCalls() []error {
	ta.mu.Lock()
	defer ta.mu.Unlock()
	return append([]error(nil), ta.stops...)
}

// do sends a request of the console, with token when it is not empty.
func (ta *testAgent) do(method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set(TokenHeader, token)
	}
	w := httptest.NewRecorder()
	ta.Handler().ServeHTTP(w, r)
	return w
}

// lines: the journal's lines, decoded; none when the file is empty.
func (ta *testAgent) lines(t *testing.T) []Event {
	t.Helper()
	var out []Event
	for _, l := range fileLines(t, ta.journal) {
		if l == "" {
			continue
		}
		var e Event
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatalf("ligne illisible %q : %v", l, err)
		}
		out = append(out, e)
	}
	return out
}

// stateWritten: whether etat.json exists.
func (ta *testAgent) stateWritten(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(ta.state, stateFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func refusalOf(t *testing.T, w *httptest.ResponseRecorder) refusal {
	t.Helper()
	var r refusal
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
		t.Fatalf("refus illisible %q : %v", w.Body.String(), err)
	}
	return r
}

var commandID = regexp.MustCompile(`^[0-9a-f]{18}$`)

// The window changes: two lines, the asked one before the state, the done one after, both with the
// request's id and the administrator Zimbra named.
func TestAgentWindow(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta := newTestAgent(t, m)
	w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":2,"duree":2}`)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"fenetre":{"heure":2,"duree":2}}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	id := w.Header().Get(CommandHeader)
	if !commandID.MatchString(id) {
		t.Fatalf("X-Commande %q", id)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type %q", ct)
	}
	st, err := ta.Store.Load()
	if err != nil || st.Window != (Window{Hour: 2, Hours: 2}) {
		t.Fatalf("état %+v %v", st, err)
	}
	lines := ta.lines(t)
	if len(lines) != 2 {
		t.Fatalf("%d lignes : %+v", len(lines), lines)
	}
	want := Admin{Name: "admin@example.org", ID: adminID}
	for i, e := range lines {
		if e.Command != id || e.Admin == nil || *e.Admin != want || e.Action != ActionWindow {
			t.Errorf("ligne %d : %+v", i, e)
		}
	}
	if lines[0].Step != StepAsked || lines[0].Result != "" || lines[0].Detail != "requested window: 02:00 for 2 h" {
		t.Errorf("demande : %+v", lines[0])
	}
	if lines[1].Step != StepDone || lines[1].Result != ResultOK || lines[1].Detail != "from 03:00 for 1 h to 02:00 for 2 h" {
		t.Errorf("fin : %+v", lines[1])
	}
	if n, _, err := auditchain.Verify([]string{ta.journal}); err != nil || n != 2 {
		t.Errorf("chaîne : %d %v", n, err)
	}
	seen := m.asked()
	if len(seen) != 3 || seen[1].Body["right"].(map[string]any)["_content"] != RightCSR ||
		seen[2].Body["right"].(map[string]any)["_content"] != RightInstall {
		t.Errorf("droits demandés : %+v", seen)
	}
	if s := ta.stopCalls(); len(s) != 0 {
		t.Errorf("Stop : %v", s)
	}
	// A second action after it: the first gave the agent back.
	if w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":3,"duree":1}`); w.Code != http.StatusOK {
		t.Errorf("seconde action : %d %s", w.Code, w.Body)
	}
	if n := len(ta.lines(t)); n != 4 {
		t.Errorf("%d lignes après la seconde action", n)
	}
}

// Reading asks for the reading right only, and writes no line.
func TestAgentState(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta := newTestAgent(t, m)
	w := ta.do("GET", "/etat", "jeton-essai", "")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"fenetre":{"heure":3,"duree":1}}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	seen := m.asked()
	if len(seen) != 2 || seen[1].Body["right"].(map[string]any)["_content"] != RightRead {
		t.Errorf("droits demandés : %+v", seen)
	}
	if l := ta.lines(t); len(l) != 0 {
		t.Errorf("lignes : %+v", l)
	}
}

// Without a token, Zimbra is not asked, and nothing is read, done or written.
func TestAgentWithoutToken(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta := newTestAgent(t, m)
	for _, q := range [][2]string{{"GET", "/etat"}, {"PUT", "/fenetre"}} {
		w := ta.do(q[0], q[1], "", `{"heure":2,"duree":2}`)
		if r := refusalOf(t, w); w.Code != http.StatusUnauthorized || r.Reason != ReasonSession {
			t.Errorf("%s %s : %d %+v", q[0], q[1], w.Code, r)
		}
	}
	if len(m.asked()) != 0 || ta.stateWritten(t) || len(ta.lines(t)) != 0 {
		t.Errorf("mailboxd %d, état %v, lignes %d", len(m.asked()), ta.stateWritten(t), len(ta.lines(t)))
	}
}

// A right missing: 403 names it, the refusal is in the journal, and the state is not touched.
func TestAgentRightRefused(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, map[string]string{RightInstall: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
	ta := newTestAgent(t, m)
	w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":2,"duree":2}`)
	r := refusalOf(t, w)
	if w.Code != http.StatusForbidden || r.Reason != ReasonRight || r.Right != RightInstall {
		t.Fatalf("%d %+v", w.Code, r)
	}
	if ta.stateWritten(t) {
		t.Error("état écrit")
	}
	lines := ta.lines(t)
	if len(lines) != 1 || lines[0].Result != ResultRefused || lines[0].Code != ReasonRight ||
		lines[0].Command != w.Header().Get(CommandHeader) || lines[0].Admin == nil || lines[0].Admin.ID != adminID {
		t.Errorf("lignes : %+v", lines)
	}
}

// A session Zimbra refuses, or rights it cannot say: nothing is done, and no one is named.
func TestAgentZimbraSaysNo(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer func(string, map[string]any) (int, string)
		code   int
		reason string
	}{
		{"jeton échu", func(string, map[string]any) (int, string) { return 500, fault("service.AUTH_EXPIRED") }, 401, ReasonSession},
		{"panne", func(string, map[string]any) (int, string) { return 500, fault("service.FAILURE") }, 502, ReasonZimbra},
	} {
		t.Run(c.name, func(t *testing.T) {
			ta := newTestAgent(t, newMailboxd(t, c.answer))
			w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":2,"duree":2}`)
			if r := refusalOf(t, w); w.Code != c.code || r.Reason != c.reason {
				t.Fatalf("%d %+v", w.Code, r)
			}
			if ta.stateWritten(t) || len(ta.lines(t)) != 0 {
				t.Errorf("état %v, lignes %+v", ta.stateWritten(t), ta.lines(t))
			}
		})
	}
}

// A request the agent does not take: 400, after the rights, and nothing written.
func TestAgentBadRequest(t *testing.T) {
	for _, body := range []string{
		``, `{`, `[]`, `{"heure":2,"duree":2,"autre":1}`, `{"heure":2,"duree":2}{}`, `{"heure":24,"duree":1}`,
		`{"heure":3,"duree":0}`, `{"heure":3,"duree":5}`, `{"heure":"3","duree":1}`, strings.Repeat(" ", maxRequest) + `{"heure":2,"duree":2}`,
	} {
		ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
		w := ta.do("PUT", "/fenetre", "jeton-essai", body)
		if r := refusalOf(t, w); w.Code != http.StatusBadRequest || r.Reason != ReasonRequest {
			t.Errorf("%.40q : %d %+v", body, w.Code, r)
		}
		if ta.stateWritten(t) || len(ta.lines(t)) != 0 {
			t.Errorf("%.40q : état %v, lignes %d", body, ta.stateWritten(t), len(ta.lines(t)))
		}
	}
}

// Another method, another path: refused before Zimbra is asked.
func TestAgentRoutes(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta := newTestAgent(t, m)
	for _, q := range []struct {
		method, path string
		code         int
	}{{"POST", "/etat", 405}, {"GET", "/fenetre", 405}, {"DELETE", "/fenetre", 405}, {"GET", "/controles", 405},
		{"GET", "/", 404}, {"GET", "/healthz", 404}} {
		if w := ta.do(q.method, q.path, "jeton-essai", ""); w.Code != q.code {
			t.Errorf("%s %s : %d", q.method, q.path, w.Code)
		}
	}
	if len(m.asked()) != 0 {
		t.Errorf("mailboxd : %+v", m.asked())
	}
}

// One action at a time: the second does not wait.
func TestAgentBusy(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	ta.act.Lock()
	w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":2,"duree":2}`)
	ta.act.Unlock()
	if r := refusalOf(t, w); w.Code != http.StatusConflict || r.Reason != ReasonBusy {
		t.Fatalf("%d %+v", w.Code, r)
	}
	if ta.stateWritten(t) || len(ta.lines(t)) != 0 {
		t.Errorf("état %v, lignes %d", ta.stateWritten(t), len(ta.lines(t)))
	}
}

// The state cannot be written: the done line says so, and the console gets the error.
func TestAgentStateFails(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	if err := os.Chmod(ta.state, 0o755); err != nil {
		t.Fatal(err)
	}
	w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":2,"duree":2}`)
	if r := refusalOf(t, w); w.Code != http.StatusInternalServerError || r.Reason != ReasonState {
		t.Fatalf("%d %+v", w.Code, r)
	}
	lines := ta.lines(t)
	if len(lines) != 2 || lines[1].Step != StepDone || lines[1].Result != ResultError || lines[1].Code != ReasonState {
		t.Errorf("lignes : %+v", lines)
	}
	if s := ta.stopCalls(); len(s) != 0 {
		t.Errorf("Stop : %v", s)
	}
	w = ta.do("GET", "/etat", "jeton-essai", "")
	if r := refusalOf(t, w); w.Code != http.StatusInternalServerError || r.Reason != ReasonState {
		t.Errorf("lecture : %d %+v", w.Code, r)
	}
}

// The journal no longer writes: the window is not changed, Stop is called once, and nothing passes
// after it, not even a request Zimbra is no longer asked about.
func TestAgentJournalFails(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta := newTestAgent(t, m)
	if err := ta.Journal.Close(); err != nil {
		t.Fatal(err)
	}
	w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":2,"duree":2}`)
	if r := refusalOf(t, w); w.Code != http.StatusServiceUnavailable || r.Reason != ReasonJournal ||
		r.Message != errNothingDone.Error() {
		t.Fatalf("%d %+v", w.Code, r)
	}
	if ta.stateWritten(t) {
		t.Fatal("la fenêtre est changée sans sa ligne")
	}
	asked := len(m.asked())
	for _, q := range [][2]string{{"PUT", "/fenetre"}, {"GET", "/etat"}} {
		w = ta.do(q[0], q[1], "jeton-essai", `{"heure":2,"duree":2}`)
		if r := refusalOf(t, w); w.Code != http.StatusServiceUnavailable || r.Reason != ReasonJournal {
			t.Errorf("%s %s après l'échec : %d %+v", q[0], q[1], w.Code, r)
		}
	}
	if len(m.asked()) != asked || ta.stateWritten(t) {
		t.Errorf("après l'échec : mailboxd %d → %d, état %v", asked, len(m.asked()), ta.stateWritten(t))
	}
	if s := ta.stopCalls(); len(s) != 1 || s[0] == nil {
		t.Errorf("Stop : %v", s)
	}
	if fi, err := os.Stat(ta.journal); err != nil || fi.Size() != 0 {
		t.Errorf("journal : %v %v", fi, err)
	}
}

// A line the writer refuses stops the agent too, though the writer would still write: a defect of
// the caller, which must show.
func TestAgentRefusedLineStops(t *testing.T) {
	info := `{"Body":{"GetInfoResponse":{"id":"PRIVATE KEY","name":"admin@example.org"}}}`
	ta := newTestAgent(t, newMailboxd(t, granting(info, nil)))
	w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":2,"duree":2}`)
	if r := refusalOf(t, w); w.Code != http.StatusServiceUnavailable || r.Reason != ReasonJournal {
		t.Fatalf("%d %+v", w.Code, r)
	}
	if err := ta.Trace(Event{Action: "essai"}); !errors.Is(err, errStopped) {
		t.Errorf("Trace après le refus : %v", err)
	}
	if ta.stateWritten(t) || len(ta.lines(t)) != 0 || len(ta.stopCalls()) != 1 {
		t.Errorf("état %v, lignes %d, Stop %v", ta.stateWritten(t), len(ta.lines(t)), ta.stopCalls())
	}
}

// The refusal of a right that cannot be written: the agent stops, and says nothing was done.
func TestAgentRefusalUntraced(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, map[string]string{RightCSR: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
	ta := newTestAgent(t, m)
	ta.Journal.Close()
	w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":2,"duree":2}`)
	if r := refusalOf(t, w); w.Code != http.StatusServiceUnavailable || r.Reason != ReasonJournal {
		t.Fatalf("%d %+v", w.Code, r)
	}
	if len(ta.stopCalls()) != 1 {
		t.Errorf("Stop : %v", ta.stopCalls())
	}
}

// A rotation that fails stops the agent: nothing more would be written.
func TestAgentReopenFails(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	if err := os.Rename(ta.journal, ta.journal+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(ta.journal, 0o700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := ta.Reopen(); err == nil {
			t.Fatal("Reopen sur un répertoire")
		}
	}
	if len(ta.stopCalls()) != 1 {
		t.Fatalf("Stop : %v", ta.stopCalls())
	}
	w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":2,"duree":2}`)
	if r := refusalOf(t, w); w.Code != http.StatusServiceUnavailable || r.Reason != ReasonJournal || ta.stateWritten(t) {
		t.Errorf("%d %+v, état %v", w.Code, r, ta.stateWritten(t))
	}
}

// A rotation that works: the agent goes on, and its lines follow in the new file.
func TestAgentReopen(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	if err := ta.Trace(Event{Action: ActionStart}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(ta.journal, ta.journal+".1"); err != nil {
		t.Fatal(err)
	}
	if err := ta.Reopen(); err != nil {
		t.Fatal(err)
	}
	if w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":2,"duree":2}`); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if n, _, err := auditchain.Verify([]string{ta.journal + ".1", ta.journal}); err != nil || n != 4 {
		t.Errorf("chaîne : %d %v", n, err)
	}
	if len(ta.stopCalls()) != 0 {
		t.Errorf("Stop : %v", ta.stopCalls())
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// The agent's side of console.sock (docs/admin/certificats.md, § 3.7): what the console asks, over
// HTTP on the socket, with the administrator's token. Nothing is read or done without a yes of
// Zimbra, and nothing is done without its line in the journal: when a line cannot be written, the
// action does not take place, and the agent stops.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fluid-ng/modules/front/internal/dialect"
	"github.com/fluid-ng/modules/front/internal/maildns"
)

const (
	// TokenHeader carries the administrator's token, as for fluid-ng-eas.
	TokenHeader = "X-Admin-Token"
	// CommandHeader gives back the id of the request, which each of its lines carries.
	CommandHeader = "X-Commande"
	// maxRequest bounds the body of a request of the console.
	maxRequest = 4 << 10
)

// The reasons of a refusal, in its "raison".
const (
	ReasonSession = "session" // no token, or Zimbra refuses it: sign in again
	ReasonRight   = "right"   // a right is missing, named in "droit"
	ReasonZimbra  = "zimbra"  // the rights could not be checked
	ReasonRequest = "request" // not a request the agent takes
	ReasonBusy    = "busy"    // another action is under way
	ReasonState   = "state"   // the agent's state could not be read or written
	ReasonJournal = "journal" // the journal no longer writes: the agent stops
	ReasonRead    = "read"    // the journal could not be read: its events are not shown
	ReasonStop    = "stop"    // the agent stops: the step under way is cut, and nothing follows
)

// The actions, steps and results of the agent's lines.
const (
	ActionStart   = "agent.start"
	ActionStop    = "agent.stop"
	ActionRead    = "certificate.state"
	ActionWindow  = "certificate.window"
	ActionAccount = "certificate.acme.account"

	StepAsked = "request"
	StepDone  = "end"

	ResultOK      = "ok"
	ResultRefused = "refused"
	ResultError   = "error"
)

// errStopped: a line could not be written earlier, and the agent is stopping.
var errStopped = errors.New("the agent's journal is no longer written: the agent stops")

// cut gives what an action says of a step that the agent's stop cut (Base ended), instead of the
// words of the call cut, such as « l'autorité ne répond pas : context canceled ». It is false for
// any other error.
func (a *Agent) cut(err error) (*issueError, bool) {
	if a.Base == nil || a.Base.Err() == nil || !errors.Is(err, context.Canceled) {
		return nil, false
	}
	var ns *NotSent
	if errors.As(err, &ns) {
		return failed(http.StatusServiceUnavailable, ReasonStop, fmt.Errorf("the agent is stopping: the \"%s\" gesture did not leave, "+
			"and nothing follows", ns.Gesture)), true
	}
	return failed(http.StatusServiceUnavailable, ReasonStop, errors.New("the agent is stopping: the step under way is cut, and "+
		"nothing follows")), true
}

// Agent answers the console.
type Agent struct {
	Rights  *Rights
	Store   *StateStore
	Journal *Journal
	// CA makes the clients of the ACME directories.
	CA *Authority
	// Challenges is the server behind defi.sock: it serves the tokens of an order, and the probes.
	Challenges *Challenges
	// Gestures sends the gestures.
	Gestures *Gestures
	// Names makes the rule of the names for one run of the controls (Views.Rule).
	Names func() (*Rule, error)
	// Mail makes the checker of what a domain's mail needs, for one run (Views.Mail).
	Mail func() *maildns.Checker
	// Route is the model of the probes: each run copies it, with Challenges and the addresses of the
	// server's name.
	Route Route
	// Ports reads what the ports of the server serve, before and after a gesture (§ 6.11).
	Ports *Prober
	// Base is the life of the agent: when it ends, the step under way of an order is cut and nothing
	// follows, until deployer is sent; nil never ends.
	Base context.Context
	// Stop is called once, with the error, when the journal no longer writes: the agent then stops
	// in error.
	Stop func(error)

	act     sync.Mutex  // one action at a time
	stopped atomic.Bool // set at the first failure of the journal: nothing passes after it
	once    sync.Once
	// summary is the last summary of the controls, kept for "Obtenir". Who holds act alone reads
	// and writes it.
	summary *summary
	// mailTurn: the mail checks that run at once (maxMailChecks).
	mailTurn chan struct{}
	mailOnce sync.Once
	// orders: the order under way in the background, which holds act.
	orders sync.WaitGroup
	// op is the last order, for GET /etat, under opMu.
	opMu sync.Mutex
	op   *Operation
	// checkPace and checkSpan: the pace and the length of the check after a reload or a restart; 0
	// is checkEvery, and checkFor or restartFor. For the tests.
	checkPace, checkSpan time.Duration
	// said: the alerts of the timer written while they last, by key, so that each is said once. The
	// timer alone reads and writes it. saidPassage and saidRenew are the same for the passage of the
	// state from version 1 (passage.go) and for the automatic renewal (automatique.go).
	said, saidPassage, saidRenew map[string]bool
	// For the tests: the timer's clock and step, nil and 0 being time.Now and tickEvery; and the
	// machine's addresses for LDAP, nil being LocalAddrs.
	now    func() time.Time
	tick   time.Duration
	locals func() ([]netip.Addr, error)
	// rnd draws a duration between 0 and n for the tests; nil is math/rand/v2 (Agent.draw).
	rnd func(n time.Duration) time.Duration
}

// Wait returns once no order runs in the background.
func (a *Agent) Wait() { a.orders.Wait() }

// Trace writes e to the journal, with a fresh id. When it cannot, the agent stops, and the caller
// does not act. After a first failure, no line is written any more: the agent is stopping.
func (a *Agent) Trace(e Event) error {
	if a.stopped.Load() {
		return errStopped
	}
	e.ID = newEventID()
	if err := a.Journal.Record(e); err != nil {
		a.fail(err)
		return err
	}
	return nil
}

// Reopen follows a rotation of the journal. When it fails, nothing more is written (Writer.Reopen):
// the agent stops.
func (a *Agent) Reopen() error {
	if err := a.Journal.Reopen(); err != nil {
		a.fail(err)
		return err
	}
	return nil
}

func (a *Agent) fail(err error) {
	a.stopped.Store(true)
	a.once.Do(func() {
		if a.Stop != nil {
			a.Stop(err)
		}
	})
}

// Handler serves console.sock. A method other than the route's is refused (405) before anything.
func (a *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	// Each route has its name and the one it had before: a console that was not restarted since the update
	// still calls the former ones.
	for _, rt := range []struct {
		method, path, former string
		h                    http.HandlerFunc
	}{
		{"GET", HealthPath, "/sante", a.health},
		{"GET", "/state", "/etat", a.readState},
		{"PUT", "/window", "/fenetre", a.setWindow},
		{"PUT", "/mode", "", a.setMode},
		{"GET", "/account", "/compte", a.readAccount},
		{"POST", "/account", "/compte", a.register},
		{"GET", "/events", "/evenements", a.readEvents},
		{"GET", "/certificates", "/certificats", a.readCertificates},
		{"POST", "/checks", "/controles", a.controls},
		{"POST", "/obtain", "/obtenir", a.obtain},
		{"POST", "/try", "/essai", a.try},
		{"POST", "/renew", "/renouveler", a.renew},
		{"POST", "/restart", "/redemarrer", a.restartNow},
		{"POST", "/reload", "/recharger", a.reload},
		{"POST", "/self-signed", "/autosigne", a.selfSigned},
		{"POST", "/withdraw", "/retirer", a.withdraw},
		{"POST", "/mail-checks", "", a.mailChecks},
		{"POST", "/dkim", "", a.dkim},
	} {
		mux.HandleFunc(rt.method+" "+rt.path, rt.h)
		if rt.former != "" {
			// A former route answers in the former names and words, as the console that calls it reads them.
			h := rt.h
			mux.HandleFunc(rt.method+" "+rt.former, func(w http.ResponseWriter, r *http.Request) {
				h(formerWriter{w}, r)
			})
		}
	}
	return mux
}

// request is one request of the console: its id, and the administrator Zimbra names for its token.
type request struct {
	id    string
	admin Admin
	// alone: a request of the agent itself, the timer's. Its lines name no administrator.
	alone bool
}

// event is a line of the request.
func (q *request) event(action, step string) Event {
	e := Event{Command: q.id, Action: action, Step: step}
	if !q.alone {
		admin := q.admin
		e.Admin = &admin
	}
	return e
}

// begin asks Zimbra whether the token holds rights. When it does not, begin answers the refusal
// and returns false. A refusal of a right is written to the journal: Zimbra named the administrator.
func (a *Agent) begin(w http.ResponseWriter, r *http.Request, action string, rights []string) (*request, bool) {
	if a.stopped.Load() {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errStopped)
		return nil, false
	}
	q := &request{id: newEventID()}
	w.Header().Set(CommandHeader, q.id)
	admin, err := a.Rights.Check(r.Context(), r.Header.Get(TokenHeader), rights...)
	var refused *Refused
	switch {
	case err == nil:
		q.admin = admin
		return q, true
	case errors.Is(err, ErrSession):
		refuse(w, http.StatusUnauthorized, ReasonSession, "", err)
	case errors.As(err, &refused):
		q.admin = admin
		e := q.event(action, StepAsked)
		e.Result, e.Code, e.Detail = ResultRefused, ReasonRight, err.Error()
		if a.Trace(e) != nil {
			refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
			return nil, false
		}
		refuse(w, http.StatusForbidden, ReasonRight, refused.Right, err)
	default:
		refuse(w, http.StatusBadGateway, ReasonZimbra, "", err)
	}
	return nil, false
}

var (
	errNothingDone  = errors.New("the agent's journal is no longer written: nothing is done, and the agent stops")
	errDoneUntraced = errors.New("it is done, but the agent's journal is no longer written: the agent stops")
	errBusy         = errors.New("another action of the agent is under way")
)

// readState: GET /etat, the state the console shows: the window, the restart that waits for it,
// the record of the agent's certificate, and the last order.
func (a *Agent) readState(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.begin(w, r, ActionRead, ReadRights); !ok {
		return
	}
	st, err := a.Store.Load()
	if err != nil {
		refuse(w, http.StatusInternalServerError, ReasonState, "", err)
		return
	}
	writeJSON(w, http.StatusOK, stateAnswer{Window: st.Window, Restart: st.Restart, Renewal: st.Renewal,
		Operation: a.lastOperation()})
}

type stateAnswer struct {
	Window    Window     `json:"window" former:"fenetre"`
	Restart   *Restart   `json:"restart,omitempty" former:"redemarrage"`
	Renewal   *Renewal   `json:"renewal,omitempty" former:"renouvellement"`
	Operation *Operation `json:"operation,omitempty"`
}

// eventsAnswer is the answer of GET /evenements.
type eventsAnswer struct {
	Events []Event `json:"events" former:"evenements"`
	// Unread: the lines read that are not lines of the journal; they are not given.
	Unread int `json:"unreadable" former:"illisibles"`
}

// readEvents: GET /evenements, the last lines of the journal, the latest first, for the page
// (§ 7). A reading writes nothing, as GET /etat.
func (a *Agent) readEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.begin(w, r, ActionRead, ReadRights); !ok {
		return
	}
	events, unread, err := a.Journal.Tail(MaxEvents)
	if err != nil {
		refuse(w, http.StatusInternalServerError, ReasonRead, "", fmt.Errorf("the agent's journal cannot be read: %w", err))
		return
	}
	writeJSON(w, http.StatusOK, eventsAnswer{Events: events, Unread: unread})
}

// setWindow: PUT /fenetre, {"heure": 3, "duree": 1}. The asked line comes before the state is
// touched, the done line after.
func (a *Agent) setWindow(w http.ResponseWriter, r *http.Request) {
	q, ok := a.begin(w, r, ActionWindow, ActRights)
	if !ok {
		return
	}
	var want Window
	if err := readRequest(w, r, &want); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	if err := want.Check(); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	if !a.act.TryLock() {
		refuse(w, http.StatusConflict, ReasonBusy, "", errBusy)
		return
	}
	defer a.act.Unlock()

	start := time.Now()
	asked := q.event(ActionWindow, StepAsked)
	asked.Detail = "requested window: " + windowText(want)
	if a.Trace(asked) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
		return
	}
	done := q.event(ActionWindow, StepDone)
	st, err := a.Store.Load()
	if err == nil {
		before := st.Window
		st.Window = want
		err = a.Store.Save(st)
		done.Detail = "from " + windowText(before) + " to " + windowText(want)
	}
	done.DurationMS = time.Since(start).Milliseconds()
	done.Result = ResultOK
	if err != nil {
		done.Result, done.Code, done.Detail = ResultError, ReasonState, err.Error()
	}
	if a.Trace(done) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errDoneUntraced)
		return
	}
	if err != nil {
		refuse(w, http.StatusInternalServerError, ReasonState, "", err)
		return
	}
	writeJSON(w, http.StatusOK, stateAnswer{Window: want})
}

func windowText(w Window) string {
	return fmt.Sprintf("%02d:00 for %d h", w.Hour, w.Hours)
}

// readRequest reads one JSON object of known fields, of at most maxRequest bytes.
func readRequest(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequest))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return fmt.Errorf("unreadable request: %w", err)
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return errors.New("unreadable request: a single object expected")
	}
	// A console that was not restarted since the update still speaks the former names.
	if err := dialect.Unmarshal(raw, v, dialect.Both, true); err != nil {
		return fmt.Errorf("unreadable request: %w", err)
	}
	return nil
}

// refusal is the body of a refusal.
type refusal struct {
	Reason  string `json:"reason" former:"raison" vocab:"reason"`
	Right   string `json:"right,omitempty" former:"droit"`
	Message string `json:"message"`
	// Terms: the terms of the moment, when those accepted are no longer them (ReasonTerms).
	Terms string `json:"terms,omitempty" former:"conditions"`
}

func refuse(w http.ResponseWriter, code int, reason, right string, err error) {
	writeJSON(w, code, refusal{Reason: reason, Right: right, Message: err.Error()})
}

// formerWriter is the answer to a former route: writeJSON gives it the former names.
type formerWriter struct{ http.ResponseWriter }

func writeJSON(w http.ResponseWriter, code int, v any) {
	_, former := w.(formerWriter)
	b, err := dialect.Marshal(v, former)
	if err != nil {
		code, b = http.StatusInternalServerError, []byte(`{"reason":"state","message":"response impossible"}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(append(b, '\n'))
}

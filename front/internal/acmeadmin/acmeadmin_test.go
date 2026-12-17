// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme"
	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

const token = "0_jeton-de-l-administrateur"

// fakeAgent answers on a Unix socket as the agent's console interface does.
type fakeAgent struct {
	mu     sync.Mutex
	seen   []*http.Request
	bodies []string
	answer func(w http.ResponseWriter, r *http.Request)
}

func (f *fakeAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.seen = append(f.seen, r)
	f.bodies = append(f.bodies, string(b))
	answer := f.answer
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	answer(w, r)
}

func (f *fakeAgent) set(answer func(w http.ResponseWriter, r *http.Request)) {
	f.mu.Lock()
	f.answer = answer
	f.mu.Unlock()
}

func serve(t *testing.T, answer func(w http.ResponseWriter, r *http.Request)) (*fakeAgent, *Client, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "acme") // short: a socket's name has about a hundred bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "console.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAgent{answer: answer}
	srv := &http.Server{Handler: f}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return f, New(path), path
}

func reply(code int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code); io.WriteString(w, body) }
}

func replyJSON(t *testing.T, code int, v any) func(http.ResponseWriter, *http.Request) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return reply(code, string(b))
}

var caller = Caller{Token: token}

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// agentState is an answer of GET /etat, made of the agent's own types, every field set.
func agentState(message string) map[string]any {
	return map[string]any{
		"fenetre": acme.Window{Hour: 3, Hours: 1},
		"redemarrage": &acme.Restart{Since: at("2026-11-28T02:10:00Z"), Expires: at("2026-12-07T00:00:00Z"), Cert: "aa",
			Tried: at("2026-11-29T03:00:00Z"), Forced: true, Missed: at("2026-11-29T03:00:00Z")},
		"operation": &acme.Operation{Command: "c1", Action: "certificate.acme.obtain", Env: "production",
			Names: []string{"mail.exemple.test", "a\x07b"}, Started: at("2026-11-28T02:09:30Z"), Step: "fin",
			Ended: at("2026-11-28T02:10:00Z"), Result: "erreur", Reason: "verification", Message: message, Cert: "aa",
			Previous: "bb", Rollback: &acmegestes.Rollback{To: "bb", Fingerprint: "bb", OK: true},
			Ports: []acme.Checked{
				{Served: acme.Served{Port: 443, Fingerprint: "aa", NotAfter: at("2027-02-26T00:00:00Z")}, OK: true},
				{Served: acme.Served{Port: 993, Error: "refusé\x00"}, Skipped: true},
			}},
		"renouvellement": &acme.Renewal{Cert: "aa", Env: "production", KeyBits: 2048,
			Names: []string{"mail.exemple.test", "webmail.exemple.test"}, Typed: []string{"webmail.exemple.test", "c\x07d"},
			Unchecked: []string{"autodiscover.exemple.test"}, NotBefore: at("2026-11-28T01:10:00Z"),
			NotAfter: at("2027-02-26T01:10:00Z"), Mode: "automatique", ModeBy: &acme.Admin{Name: "admin@exemple.test\n", ID: "u1"},
			ModeAt: at("2026-11-28T02:10:00Z"), Due: at("2027-01-27T09:00:00Z"), Look: at("2026-11-28T14:00:00Z"),
			Failures: 2, Retry: at("2027-01-27T12:00:00Z"), Drift: &acme.Drift{At: at("2027-01-27T11:00:00Z"), Cert: "cc\x00"},
			Withdrawn: at("2027-01-28T00:00:00Z"), TakenOver: at("2026-11-28T02:10:00Z")},
	}
}

// agentEvent is a line of the agent's journal, every field set.
func agentEvent(id, detail string) acme.Event {
	return acme.Event{T: "2026-11-28T02:10:00.123Z", ID: id, Prev: "i0", Command: "c1",
		Admin: &acme.Admin{Name: "admin@exemple.test\n", ID: "u1"}, Action: "certificate.acme.obtain", Step: "fin",
		Env: "production", Names: []string{"mail.exemple.test"}, Cert: "aa", Result: "ok", Code: "c", Detail: detail,
		DurationMS: 10}
}

// The state and the lines, as the agent gives them; what is shown is clipped and printable.
func TestRead(t *testing.T) {
	f, c, _ := serve(t, nil)
	f.set(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case StatePath:
			replyJSON(t, 200, agentState(strings.Repeat("é", 600)))(w, r)
		case EventsPath:
			replyJSON(t, 200, map[string]any{"evenements": []acme.Event{agentEvent("i2", strings.Repeat("x", 3000)),
				agentEvent("i1", "")}, "illisibles": 2})(w, r)
		}
	})
	if !c.Available() {
		t.Fatal("socket là, et pas disponible")
	}
	st, err := c.State(context.Background(), caller)
	if err != nil {
		t.Fatal(err)
	}
	if st.Window != (Window{Hour: 3, Hours: 1}) || st.Restart == nil || st.Restart.Cert != "aa" || !st.Restart.Forced ||
		st.Operation == nil {
		t.Fatalf("état : %+v", st)
	}
	op := st.Operation
	if r := []rune(op.Message); len(r) != maxMessage+4 || !strings.HasSuffix(op.Message, " […]") {
		t.Errorf("message de %d caractères", len(r))
	}
	if op.Names[1] != "ab" || op.Ports[1].Error != "refusé" || !op.Ports[1].Skipped || op.Rollback == nil ||
		!op.Rollback.OK || !op.Ports[0].OK || op.Ports[0].NotAfter.IsZero() || op.Reason != ReasonCheck {
		t.Errorf("opération : %+v", op)
	}
	if r := st.Renewal; r == nil || r.Typed[1] != "cd" || r.ModeBy.Name != "admin@exemple.test" || r.Drift.Cert != "cc" ||
		r.Failures != 2 || !r.Stopped() || r.Mode != ModeAuto || r.TakenOver.IsZero() || len(r.Unchecked) != 1 {
		t.Errorf("renouvellement : %+v", st.Renewal)
	}

	ev, err := c.Events(context.Background(), caller)
	if err != nil {
		t.Fatal(err)
	}
	if len(ev.List) != 2 || ev.Unread != 2 || ev.List[0].ID != "i2" || ev.List[0].T.Nanosecond() != 123e6 {
		t.Fatalf("événements : %+v", ev)
	}
	if e := ev.List[0]; len(e.Detail) != maxShown || e.Admin.Name != "admin@exemple.test" || e.DurationMS != 10 {
		t.Errorf("ligne : %d %q", len(e.Detail), e.Admin.Name)
	}

	// Two GETs, the token in its header and nowhere else, no body.
	if len(f.seen) != 2 {
		t.Fatalf("%d requêtes", len(f.seen))
	}
	for i, r := range f.seen {
		if r.Method != http.MethodGet || r.Header.Get(TokenHeader) != token || f.bodies[i] != "" ||
			strings.Contains(r.URL.String(), token) {
			t.Errorf("requête %d : %s %s %v", i, r.Method, r.URL, r.Header)
		}
	}
}

func TestErrors(t *testing.T) {
	f, c, path := serve(t, nil)
	refusal := func(code int, raison, droit, message string) func(http.ResponseWriter, *http.Request) {
		return replyJSON(t, code, map[string]string{"raison": raison, "droit": droit, "message": message})
	}
	for _, tc := range []struct {
		name    string
		answer  func(http.ResponseWriter, *http.Request)
		reason  string
		right   string
		message string
		refused bool
	}{
		{"droit", refusal(403, "droit", RightRead, "il manque le droit "+RightRead), ReasonRight, RightRead,
			"il manque le droit " + RightRead, true},
		{"droit illisible", refusal(403, "droit", "<b>x</b>", ""), ReasonRight, "", "", true},
		{"droit hors d'un refus de droit", refusal(409, "occupe", RightRead, "occupé"), ReasonBusy, "", "occupé", true},
		{"session", refusal(401, "session", "", "jeton refusé"), ReasonSession, "", "jeton refusé", true},
		{"zimbra", refusal(502, "zimbra", "", "rien\x01"), ReasonZimbra, "", "rien", false},
		{"lecture", refusal(500, "lecture", "", ""), ReasonRead, "", "", false},
		{"journal", refusal(503, "journal", "", ""), ReasonJournal, "", "", false},
		{"raison inconnue", refusal(403, "<b>autre</b>", "", "x"), ReasonAnswer, "", "", true},
		{"pas une réponse de l'agent", reply(404, "404 page not found\n"), ReasonAnswer, "", "", false},
		{"réponse illisible", reply(200, `{"fenetre":`), ReasonAnswer, "", "", false},
		{"réponse trop longue", reply(200, `{"fenetre":{}}`+strings.Repeat(" ", maxAnswer)), ReasonAnswer, "", "",
			false},
	} {
		f.set(tc.answer)
		for _, read := range []func() error{
			func() error { _, err := c.State(context.Background(), caller); return err },
			func() error { _, err := c.Events(context.Background(), caller); return err },
		} {
			err := read()
			var e *Error
			if !errors.As(err, &e) || e.Reason != tc.reason || e.Right != tc.right || e.Message != tc.message ||
				e.Refused() != tc.refused || ReasonOf(err) != tc.reason || RightOf(err) != tc.right ||
				MessageOf(err) != tc.message {
				t.Errorf("%s : %#v", tc.name, err)
			}
			if err != nil && strings.Contains(err.Error(), token) {
				t.Errorf("%s : le jeton dans l'erreur", tc.name)
			}
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.State(ctx, caller); !errors.Is(err, context.Canceled) {
		t.Errorf("annulé : %v", err)
	}

	os.Remove(path)
	if c.Available() {
		t.Error("socket retiré, et disponible")
	}
	// A new client: the first one may still hold a connection to the server, which goes on.
	_, err := New(path).Events(context.Background(), caller)
	var e *Error
	if !errors.As(err, &e) || e.Reason != ReasonUnreachable || e.Status != 0 || e.Refused() {
		t.Errorf("rien n'écoute : %v", err)
	}
	if ReasonOf(errors.New("autre")) != "" || RightOf(nil) != "" || MessageOf(nil) != "" {
		t.Error("raison d'une erreur qui n'est pas de l'agent")
	}
}

func TestNotASocket(t *testing.T) {
	p := filepath.Join(t.TempDir(), "console.sock")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if New(p).Available() {
		t.Error("un fichier ordinaire pris pour le socket")
	}
	if New(filepath.Join(t.TempDir(), "absent")).Available() {
		t.Error("un socket absent pris pour là")
	}
}

// jsonNames lists the names a type has in JSON, those of an embedded struct with them.
func jsonNames(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			out = append(out, jsonNames(f.Type)...)
			continue
		}
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" {
			name = f.Name
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// The console's types have the names of the agent's, and read every field of its answers.
func TestSameNames(t *testing.T) {
	for _, p := range []struct{ agent, console any }{
		{acme.Window{}, Window{}},
		{acme.Restart{}, Restart{}},
		{acmegestes.Rollback{}, Rollback{}},
		{acme.Checked{}, Checked{}},
		{acme.Operation{}, Operation{}},
		{acme.Admin{}, Admin{}},
		{acme.Event{}, Event{}},
		{acme.CertificatesAnswer{}, Certificates{}},
		{acme.SelfChoice{}, SelfOffer{}},
		{acme.Renewal{}, Renewal{}},
		{acme.Drift{}, Drift{}},
	} {
		a, c := jsonNames(reflect.TypeOf(p.agent)), jsonNames(reflect.TypeOf(p.console))
		if !slices.Equal(a, c) {
			t.Errorf("%T : agent %v, console %v", p.console, a, c)
		}
	}
	// The answers: decoded strictly, then given back, they say the same.
	for _, tc := range []struct {
		answer any
		into   any
	}{
		{agentState("message"), &State{}},
		{map[string]any{"evenements": []acme.Event{agentEvent("i1", "d")}, "illisibles": 1}, &Events{}},
		{agentCertificates(), &Certificates{}},
	} {
		raw, err := json.Marshal(tc.answer)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(tc.into); err != nil {
			t.Fatalf("%T : %v", tc.into, err)
		}
		back, err := json.Marshal(tc.into)
		if err != nil {
			t.Fatal(err)
		}
		var x, y any
		if json.Unmarshal(raw, &x) != nil || json.Unmarshal(back, &y) != nil || !reflect.DeepEqual(x, y) {
			t.Errorf("%T :\n%s\n%s", tc.into, raw, back)
		}
	}
	// The same empty answer as the agent's (TestReadEvents in internal/acme).
	if b, _ := json.Marshal(Events{List: []Event{}}); string(b) != `{"evenements":[],"illisibles":0}` {
		t.Errorf("vide : %s", b)
	}
}

// The demo judges as the agent: getCertificateInfo on the server, or a refusal that names it.
func TestDemo(t *testing.T) {
	allow := true
	now := at("2026-11-30T12:00:00Z")
	d := NewDemo(now, func(_ context.Context, tok, right string) (bool, error) {
		if tok != token {
			return false, errors.New("jeton inconnu")
		}
		return allow && right == RightRead, nil
	}, "mail.exemple.test")
	ctx := context.Background()
	if !d.Available() {
		t.Error("démo absente")
	}
	st, err := d.State(ctx, caller)
	if err != nil {
		t.Fatal(err)
	}
	if st.Window != (Window{Hour: 3, Hours: 1}) || st.Restart == nil || st.Operation == nil || st.Operation.Result != "ok" ||
		len(st.Operation.Ports) != 9 || st.Operation.Names[0] != "mail.exemple.test" || !st.Restart.Since.Before(now) {
		t.Fatalf("état : %+v", st)
	}
	// What is given is a copy.
	st.Operation.Names[0], st.Operation.Ports[0].Port, st.Restart.Cert = "x", 1, "x"
	if st2, _ := d.State(ctx, caller); st2.Operation.Names[0] != "mail.exemple.test" || st2.Operation.Ports[0].Port != 443 ||
		st2.Restart.Cert == "x" {
		t.Error("l'état de la démo changé par la page")
	}

	ev, err := d.Events(ctx, caller)
	if err != nil {
		t.Fatal(err)
	}
	if len(ev.List) < 15 || len(ev.List) > acme.MaxEvents || ev.Unread != 0 || ev.List[0].Step != "fin" {
		t.Fatalf("%d lignes : %+v", len(ev.List), ev.List[0])
	}
	ids := map[string]bool{}
	for i, e := range ev.List {
		if ids[e.ID] || e.Action == "" || e.T.After(now) || i > 0 && e.T.After(ev.List[i-1].T) {
			t.Errorf("ligne %d : %+v", i, e)
		}
		ids[e.ID] = true
	}
	if ev.List[0].Names != nil {
		ev.List[0].Names[0] = "x"
	}
	if ev2, _ := d.Events(ctx, caller); ev2.List[0].Names[0] == "x" {
		t.Error("les lignes de la démo changées par la page")
	}

	allow = false
	for _, err := range []error{
		func() error { _, err := d.State(ctx, caller); return err }(),
		func() error { _, err := d.Events(ctx, caller); return err }(),
	} {
		var e *Error
		if !errors.As(err, &e) || e.Status != http.StatusForbidden || e.Reason != ReasonRight || e.Right != RightRead ||
			!strings.HasSuffix(e.Message, "sur le serveur mail.exemple.test") || !e.Refused() {
			t.Errorf("sans le droit : %#v", err)
		}
	}
	if _, err := d.State(ctx, Caller{Token: "autre"}); ReasonOf(err) != ReasonZimbra || err.(*Error).Refused() {
		t.Errorf("droit impossible à vérifier : %v", err)
	}
}

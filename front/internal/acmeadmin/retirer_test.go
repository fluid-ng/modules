// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme"
	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// agentCertificates is an answer of GET /certificats, made of the agent's own types, every field
// set.
func agentCertificates() acme.CertificatesAnswer {
	cert := acmegestes.CertInfo{Fingerprint: strings.Repeat("a", 64), Names: []string{"mail.exemple.test"}, OtherNames: 1,
		Issuer: "CN=R11\x07", NotBefore: at("2026-09-01T00:00:00Z"), NotAfter: at("2026-12-01T00:00:00Z")}
	return acme.CertificatesAnswer{Deployed: &cert, Previous: []acmegestes.CertInfo{cert},
		Self: acme.SelfChoice{Names: []string{"mail.exemple.test", "a\x07b"}, Message: "m"}}
}

// What a withdrawal would put, read by a GET without a body; what is shown is printable; an answer
// without the list, or with both or neither of names and message, is not the agent's.
func TestCertificates(t *testing.T) {
	f, c, _ := serve(t, nil)
	ctx := context.Background()
	answer := agentCertificates()
	answer.Self.Message = ""
	f.set(replyJSON(t, http.StatusOK, answer))
	cs, err := c.Certificates(ctx, caller)
	if err != nil {
		t.Fatal(err)
	}
	if cs.Deployed == nil || cs.Deployed.Issuer != "CN=R11" || len(cs.Previous) != 1 || cs.Previous[0].Issuer != "CN=R11" ||
		!slices.Equal(cs.Self.Names, []string{"mail.exemple.test", "ab"}) || cs.Self.Message != "" {
		t.Errorf("%+v", cs)
	}
	if r := f.seen[0]; r.Method != http.MethodGet || r.URL.Path != CertificatesPath || r.Header.Get(TokenHeader) != token ||
		f.bodies[0] != "" {
		t.Errorf("%s %s, %q", r.Method, r.URL.Path, f.bodies[0])
	}
	// No previous set, and names that do not go to a self-signed certificate.
	f.set(reply(http.StatusOK, `{"precedents":[],"autosigne":{"message":"pas un nom\u0007 DNS"}}`))
	if cs, err := c.Certificates(ctx, caller); err != nil || cs.Deployed != nil || cs.Previous == nil ||
		len(cs.Previous) != 0 || cs.Self.Message != "pas un nom DNS" {
		t.Errorf("sans précédent : %+v, %v", cs, err)
	}
	for name, body := range map[string]string{
		"sans la liste":       `{"autosigne":{"names":["mail.exemple.test"]}}`,
		"liste nulle":         `{"precedents":null,"autosigne":{"names":["mail.exemple.test"]}}`,
		"noms et message":     `{"precedents":[],"autosigne":{"names":["mail.exemple.test"],"message":"m"}}`,
		"ni noms ni message":  `{"precedents":[],"autosigne":{}}`,
		"pas un objet":        `[]`,
		"auto-signé sans nom": `{"precedents":[],"autosigne":{"names":[]}}`,
	} {
		f.set(reply(http.StatusOK, body))
		if _, err := c.Certificates(ctx, caller); ReasonOf(err) != ReasonAnswer {
			t.Errorf("%s : %v", name, err)
		}
	}
	f.set(replyJSON(t, http.StatusConflict, map[string]string{"raison": "busy", "message": "occupé"}))
	if _, err := c.Certificates(ctx, caller); ReasonOf(err) != ReasonBusy {
		t.Errorf("occupé : %v", err)
	}
	f.set(replyJSON(t, http.StatusBadGateway, map[string]string{"raison": "actions", "message": "etat : délai"}))
	if _, err := c.Certificates(ctx, caller); ReasonOf(err) != ReasonGestures {
		t.Errorf("geste en échec : %v", err)
	}
	// The gesture state has its bound, longer than a reading's.
	if c.certificates < c.read+25*time.Second {
		t.Errorf("borne : %v, lecture %v", c.certificates, c.read)
	}
	f.set(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		replyJSON(t, http.StatusOK, answer)(w, r)
	})
	c.certificates = 50 * time.Millisecond
	if _, err := c.Certificates(ctx, caller); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("hors borne : %v", err)
	}
}

// The withdrawal goes to /retirer with the agent's body; its 202 has no names, which etat gives
// after. A body the agent would not take is not sent.
func TestPutWithdraw(t *testing.T) {
	f, c, _ := serve(t, nil)
	ctx := context.Background()
	fp := strings.Repeat("0a", 32)
	for i, tc := range []struct {
		req  PutRequest
		body string
	}{
		{PutRequest{To: ToPrevious, Fingerprint: fp}, `{"to":"previous","fingerprint":"` + fp + `"}`},
		{PutRequest{To: ToSelf, Days: 365, KeyBits: 2048}, `{"to":"self-signed","days":365,"key_bits":2048}`},
		{PutRequest{To: ToSelf}, `{"to":"self-signed"}`},
	} {
		f.set(withCommand(command, replyJSON(t, http.StatusAccepted, agentOperation(ActionWithdraw))))
		op, id, err := c.Put(ctx, caller, ActionWithdraw, tc.req)
		if err != nil || id != command || op.Action != ActionWithdraw {
			t.Fatalf("%+v : %+v, %q, %v", tc.req, op, id, err)
		}
		if r := f.seen[i]; r.Method != http.MethodPost || r.URL.Path != WithdrawPath || strings.TrimSpace(f.bodies[i]) != tc.body {
			t.Errorf("%+v : %s %s, %s", tc.req, r.Method, r.URL.Path, f.bodies[i])
		}
	}
	f.set(replyJSON(t, http.StatusAccepted, agentOperation(ActionSelf, "mail.exemple.test")))
	if _, _, err := c.Put(ctx, caller, ActionWithdraw, PutRequest{To: ToSelf}); ReasonOf(err) != ReasonAnswer {
		t.Errorf("autre action : %v", err)
	}
	sent := len(f.seen)
	for _, tc := range []struct {
		action string
		req    PutRequest
	}{
		{ActionWithdraw, PutRequest{}},
		{ActionWithdraw, PutRequest{To: "ailleurs"}},
		{ActionWithdraw, PutRequest{To: ToPrevious}},
		{ActionWithdraw, PutRequest{To: ToPrevious, Fingerprint: strings.ToUpper(fp)}},
		{ActionWithdraw, PutRequest{To: ToPrevious, Fingerprint: fp[:62]}},
		{ActionWithdraw, PutRequest{To: ToPrevious, Fingerprint: fp, Days: 30}},
		{ActionWithdraw, PutRequest{To: ToPrevious, Fingerprint: fp, KeyBits: 2048}},
		{ActionWithdraw, PutRequest{To: ToPrevious, Fingerprint: fp, Names: []string{"mail.exemple.test"}}},
		{ActionWithdraw, PutRequest{To: ToSelf, Fingerprint: fp}},
		{ActionWithdraw, PutRequest{To: ToSelf, Names: []string{"mail.exemple.test"}}},
		{ActionSelf, PutRequest{To: ToSelf}},
		{ActionSelf, PutRequest{Fingerprint: fp}},
		{ActionReload, PutRequest{To: ToPrevious}},
		{ActionRestart, PutRequest{Fingerprint: fp}},
	} {
		if _, id, err := c.Put(ctx, caller, tc.action, tc.req); ReasonOf(err) != ReasonRequest || id != "" {
			t.Errorf("%s %+v : %q, %v", tc.action, tc.req, id, err)
		}
	}
	if len(f.seen) != sent {
		t.Errorf("%d demandes envoyées en trop", len(f.seen)-sent)
	}
}

// The gesture revert takes a previous set valid seven days more, to the second.
func TestRevertible(t *testing.T) {
	now := at("2026-11-30T12:00:00Z")
	for end, want := range map[time.Time]bool{
		now.Add(RevertMargin):               true,
		now.Add(RevertMargin + time.Second): true,
		now.Add(RevertMargin - time.Second): false,
		now:                                 false,
		now.AddDate(-1, 0, 0):               false,
	} {
		if got := Revertible(Cert{NotAfter: end}, now); got != want {
			t.Errorf("fin %s : %v", end, got)
		}
	}
}

// The demo reads as the agent's etat, busy while an action runs. Its withdrawal refuses at once what
// etat refuses after the agent's 202; to the self-signed certificate, it keeps the set replaced; to
// the previous set, revenir copies nothing, and the demo keeps no previous set after.
func TestDemoWithdraw(t *testing.T) {
	clock := at("2026-11-30T12:00:00Z")
	d, rights := demoAt(t, &clock)
	ctx := context.Background()
	rights[RightRead] = false
	if _, err := d.Certificates(ctx, caller); ReasonOf(err) != ReasonRight {
		t.Errorf("lecture sans droit : %v", err)
	}
	rights[RightRead] = true
	cs, err := d.Certificates(ctx, caller)
	if err != nil {
		t.Fatal(err)
	}
	le := d.deployed
	if cs.Deployed == nil || cs.Deployed.Fingerprint != le.Fingerprint || len(cs.Previous) != 1 ||
		cs.Previous[0].Fingerprint != d.previous.Fingerprint || Revertible(cs.Previous[0], clock) ||
		!slices.Equal(cs.Self.Names, []string{"mail.exemple.test", "autodiscover.exemple.test", "webmail.exemple.test"}) ||
		cs.Self.Message != "" {
		t.Fatalf("%+v", cs)
	}
	// What is shown is a copy.
	cs.Deployed.Names[0], cs.Previous[0].Names[0] = "x", "x"
	if d.deployed.Names[0] != "mail.exemple.test" || d.previous.Names[0] != "mail.exemple.test" {
		t.Error("la lecture partage ses noms avec la démonstration")
	}
	for _, tc := range []struct {
		req    PutRequest
		reason string
		want   string
	}{
		{PutRequest{To: ToPrevious, Fingerprint: d.previous.Fingerprint}, ReasonGestures, "moins de 7 jours"},
		{PutRequest{To: ToPrevious, Fingerprint: strings.Repeat("c", 64)}, ReasonPrevious, "rien n'est fait"},
		{PutRequest{To: ToPrevious, Fingerprint: "C" + strings.Repeat("c", 63)}, ReasonRequest, "demande illisible"},
		{PutRequest{To: ToPrevious, Fingerprint: d.previous.Fingerprint, Days: 30}, ReasonRequest, "demande illisible"},
		{PutRequest{To: ToSelf, Names: []string{"mail.exemple.test"}}, ReasonRequest, "demande illisible"},
		{PutRequest{To: ToSelf, Days: MaxSelfDays + 1}, ReasonRequest, "de 1 à 3650"},
		{PutRequest{To: ToSelf, KeyBits: 1024}, ReasonRequest, "2048, 3072 ou 4096"},
		{PutRequest{To: "ailleurs"}, ReasonRequest, "demande illisible"},
	} {
		var refused *Error
		if _, _, err := d.Put(ctx, caller, ActionWithdraw, tc.req); !errors.As(err, &refused) || refused.Reason != tc.reason ||
			!strings.Contains(refused.Message, tc.want) {
			t.Errorf("%+v : %v", tc.req, err)
		}
	}
	for _, tc := range []struct {
		action string
		req    PutRequest
	}{
		{ActionSelf, PutRequest{To: ToSelf}}, {ActionSelf, PutRequest{Fingerprint: d.previous.Fingerprint}},
		{ActionReload, PutRequest{To: ToSelf}}, {ActionRestart, PutRequest{Fingerprint: d.previous.Fingerprint}},
	} {
		if _, _, err := d.Put(ctx, caller, tc.action, tc.req); ReasonOf(err) != ReasonRequest {
			t.Errorf("%s %+v : %v", tc.action, tc.req, err)
		}
	}
	// Names deployed that do not go to a self-signed certificate: the reading says why, the
	// withdrawal refuses.
	names := d.deployed.Names
	d.deployed.Names = append(slices.Clone(names), "*.exemple.test")
	if cs, err := d.Certificates(ctx, caller); err != nil || len(cs.Self.Names) != 0 || !strings.Contains(cs.Self.Message,
		"ne vont pas à un auto-signé") {
		t.Errorf("noms impossibles : %+v, %v", cs.Self, err)
	}
	if _, _, err := d.Put(ctx, caller, ActionWithdraw, PutRequest{To: ToSelf}); ReasonOf(err) != ReasonNames {
		t.Errorf("retrait aux noms impossibles : %v", err)
	}
	d.deployed.Names = names
	rights["installCertificate"] = false
	if _, _, err := d.Put(ctx, caller, ActionWithdraw, PutRequest{To: ToSelf}); ReasonOf(err) != ReasonRight {
		t.Errorf("retrait sans droit : %v", err)
	}
	rights["installCertificate"] = true

	// « Maintenant » first: no restart waits, and the withdrawal's sets one, to the end of the set
	// it replaces.
	if _, _, err := d.Put(ctx, caller, ActionRestart, PutRequest{}); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(10 * time.Second)
	if st, _ := d.State(ctx, caller); st.Restart != nil {
		t.Fatalf("redémarrage : %+v", st.Restart)
	}
	op, id, err := d.Put(ctx, caller, ActionWithdraw, PutRequest{To: ToSelf, Days: 30})
	if err != nil || op.Action != ActionWithdraw || !op.Ended.IsZero() {
		t.Fatalf("%+v, %v", op, err)
	}
	if _, err := d.Certificates(ctx, caller); ReasonOf(err) != ReasonBusy {
		t.Errorf("pendant le retrait : %v", err)
	}
	clock = clock.Add(10 * time.Second)
	st, _ := d.State(ctx, caller)
	o := st.Operation
	if o == nil || o.Command != id || o.Result != "ok" || o.Previous != le.Fingerprint || o.Cert == le.Fingerprint ||
		len(o.Ports) != 8 {
		t.Fatalf("fini : %+v", o)
	}
	self := d.deployed
	if self.Issuer != "CN=mail.exemple.test,OU=Zimbra Collaboration Server" || !slices.Equal(self.Names, le.Names) ||
		!self.NotAfter.Equal(op.Started.AddDate(0, 0, 30)) || d.previous.Fingerprint != le.Fingerprint {
		t.Errorf("déployé %+v, précédent %+v", self, d.previous)
	}
	if r := st.Restart; r == nil || r.Cert != self.Fingerprint || !r.Expires.Equal(le.NotAfter) {
		t.Errorf("redémarrage : %+v", st.Restart)
	}
	want := []string{"request", "state", "before", "withdrawal", "pending", "reload", "verification", "end"}
	if got := demoSteps(t, ctx, d, id, self.Fingerprint); !slices.Equal(got, want) {
		t.Errorf("lignes : %v", got)
	}

	// Back to the Let's Encrypt set, now the previous one: revenir does not keep a self-signed
	// certificate.
	cs, err = d.Certificates(ctx, caller)
	if err != nil || len(cs.Previous) != 1 || cs.Previous[0].Fingerprint != le.Fingerprint || !Revertible(cs.Previous[0], clock) {
		t.Fatalf("%+v, %v", cs, err)
	}
	if _, id, err = d.Put(ctx, caller, ActionWithdraw, PutRequest{To: ToPrevious, Fingerprint: le.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(10 * time.Second)
	st, _ = d.State(ctx, caller)
	if o := st.Operation; o == nil || o.Command != id || o.Cert != le.Fingerprint || o.Previous != "" ||
		d.deployed.Fingerprint != le.Fingerprint || d.previous.Fingerprint != "" {
		t.Errorf("revenu : %+v, précédent %+v", st.Operation, d.previous)
	}
	if r := st.Restart; r == nil || r.Cert != le.Fingerprint {
		t.Errorf("redémarrage : %+v", st.Restart)
	}
	if got := demoSteps(t, ctx, d, id, le.Fingerprint); !slices.Equal(got, want) {
		t.Errorf("lignes : %v", got)
	}
	if got := demoDetail(t, ctx, d, id, "withdrawal"); got != "le précédent est remis en service ; aucun jeu en service à garder "+
		"comme précédent" {
		t.Errorf("retrait : %q", got)
	}
	cs, err = d.Certificates(ctx, caller)
	if err != nil || cs.Previous == nil || len(cs.Previous) != 0 {
		t.Errorf("sans précédent : %+v, %v", cs, err)
	}
	if _, _, err := d.Put(ctx, caller, ActionWithdraw, PutRequest{To: ToPrevious, Fingerprint: self.Fingerprint}); ReasonOf(err) != ReasonPrevious {
		t.Errorf("l'auto-signé remplacé : %v", err)
	}
	// The controls list no empty previous set.
	if s, _, err := d.Controls(ctx, caller, ControlsRequest{Env: EnvProduction}); err != nil || s.Installed == nil ||
		len(s.Installed.Previous) != 0 || s.Installed.Deployed == nil || s.Installed.Deployed.Fingerprint != le.Fingerprint {
		t.Errorf("contrôles : %+v, %v", s.Installed, err)
	}

	// Back from a commercial set: revenir keeps it as the previous one, as the gestures do.
	other := cloneCert(le)
	other.Fingerprint = strings.Repeat("d", 64)
	d.previous = other
	if _, id, err = d.Put(ctx, caller, ActionWithdraw, PutRequest{To: ToPrevious, Fingerprint: other.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(10 * time.Second)
	st, _ = d.State(ctx, caller)
	if o := st.Operation; o == nil || o.Command != id || o.Cert != other.Fingerprint || o.Previous != le.Fingerprint ||
		d.deployed.Fingerprint != other.Fingerprint || d.previous.Fingerprint != le.Fingerprint {
		t.Errorf("revenu d'un jeu commercial : %+v, précédent %+v", st.Operation, d.previous)
	}
	if got := demoDetail(t, ctx, d, id, "withdrawal"); got != "le précédent est remis en service ; le jeu qu'il remplace est "+
		"gardé comme précédent : "+le.Fingerprint {
		t.Errorf("retrait : %q", got)
	}
}

// demoDetail: the detail of command's line of step.
func demoDetail(t *testing.T, ctx context.Context, d *Demo, command, step string) string {
	t.Helper()
	ev, _ := d.Events(ctx, caller)
	i := slices.IndexFunc(ev.List, func(e Event) bool { return e.Command == command && e.Step == step })
	if i < 0 {
		t.Fatalf("pas de ligne %s pour %s", step, command)
	}
	return ev.List[i].Detail
}

// demoSteps: the steps of command's lines, oldest first. Its demande line has no names; etat, no
// certificate; the others from retrait on, fp.
func demoSteps(t *testing.T, ctx context.Context, d *Demo, command, fp string) []string {
	t.Helper()
	ev, _ := d.Events(ctx, caller)
	var steps []string
	from := false
	for _, e := range slices.Backward(ev.List) {
		if e.Command != command {
			continue
		}
		steps = append(steps, e.Step)
		from = from || e.Step == "withdrawal"
		if e.Step == "request" && len(e.Names) != 0 || e.Step == "state" && e.Cert != "" || from && e.Cert != fp {
			t.Errorf("ligne %s : noms %v, certificat %q", e.Step, e.Names, e.Cert)
		}
	}
	return steps
}

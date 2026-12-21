// SPDX-License-Identifier: AGPL-3.0-or-later

package easadmin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const token = "0_jeton-de-l-administrateur"

// fakeEAS answers as internal/eas ServeAdmin and ServeDomain do (eas-zcsng9, 3173bb6), on a Unix socket.
type fakeEAS struct {
	mu      sync.Mutex
	seen    []*http.Request
	bodies  []string
	answer  func(w http.ResponseWriter, r *http.Request) // overrides the normal answer
	allowed bool
}

func (f *fakeEAS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.seen = append(f.seen, r)
	f.bodies = append(f.bodies, string(b))
	answer := f.answer
	f.mu.Unlock()
	if answer != nil {
		answer(w, r)
		return
	}
	if r.Header.Get("X-Admin-Token") != token {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	switch {
	case r.URL.Path == DevicesPath && r.Method == http.MethodGet:
		json.NewEncoder(w).Encode(map[string]any{"effacement_permis": f.allowed, "appareils": []map[string]string{
			{"appareil": "ApplF17XK2Q9", "type": "iPhone", "vu": "2026-10-01T08:00:00Z", "dernier": "2026-11-08T22:15:00Z"},
			{"appareil": "androidc1f2", "type": "Android\x01" + strings.Repeat("x", 100), "vu": "2026-09-01T08:00:00Z",
				"dernier": "2026-11-07T10:00:00Z", "effacement": "complet"},
			{"appareil": "bad id\n<script>", "type": "iPhone", "vu": "2026-09-01T08:00:00Z", "dernier": "2026-11-07T10:00:00Z"},
			{"appareil": long128, "type": "Outlook", "vu": "2026-09-01T08:00:00Z", "dernier": "2026-11-07T10:00:00Z"},
			{"appareil": long128 + "x", "type": "Outlook", "vu": "2026-09-01T08:00:00Z", "dernier": "2026-11-07T10:00:00Z"},
		}})
	case r.URL.Path == DevicesPath && r.Method == http.MethodPost:
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == DomainPath && r.Method == http.MethodGet:
		json.NewEncoder(w).Encode(map[string]bool{"allow_wipe": f.allowed})
	case r.URL.Path == DomainPath && r.Method == http.MethodPost:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func serve(t *testing.T) (*fakeEAS, *Client, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "eas") // short: a socket's name has about a hundred bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "admin.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeEAS{}
	srv := &http.Server{Handler: f}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return f, New(path), path
}

var caller = Caller{Token: token, Admin: "admin@exemple.test"}

// long128: as long an identifier as fluid-ng-eas takes (some ActiveSync clients go past 64).
var long128 = strings.Repeat("Ab1.", 32)

func TestDevices(t *testing.T) {
	f, c, _ := serve(t)
	f.allowed = true
	if !c.Available() {
		t.Fatal("socket présent, et indisponible")
	}
	d, err := c.Devices(context.Background(), caller, "camille.bernard@exemple.test")
	if err != nil {
		t.Fatal(err)
	}
	if !d.WipeAllowed || len(d.List) != 3 {
		t.Fatalf("liste : %+v", d)
	}
	// The whole identifier, up to 128 characters: a wipe must name it. One more, and it is left out.
	if d.List[2].ID != long128 {
		t.Errorf("identifiant de 128 caractères : %q", d.List[2].ID)
	}
	if d.List[0].ID != "ApplF17XK2Q9" || d.List[0].Type != "iPhone" || !d.List[0].Last.Equal(time.Date(2026, 11, 8, 22, 15, 0, 0, time.UTC)) {
		t.Errorf("premier appareil : %+v", d.List[0])
	}
	// What a device says of itself is shown without its control characters, and bounded.
	if d.List[1].Wipe != KindFull || strings.ContainsRune(d.List[1].Type, 1) || len(d.List[1].Type) > 64 {
		t.Errorf("second appareil : %+v", d.List[1])
	}
	r := f.seen[0]
	if r.URL.Query().Get("compte") != "camille.bernard@exemple.test" || r.Header.Get("X-Admin-Account") != "admin@exemple.test" {
		t.Errorf("requête : %s %v", r.URL, r.Header)
	}
	if strings.Contains(r.URL.String(), token) {
		t.Error("le jeton dans l'adresse")
	}
}

func TestWipeAndDomain(t *testing.T) {
	f, c, _ := serve(t)
	if err := c.Wipe(context.Background(), caller, "camille.bernard@exemple.test", "ApplF17XK2Q9", KindFull); err != nil {
		t.Fatal(err)
	}
	var body map[string]string
	json.Unmarshal([]byte(f.bodies[0]), &body)
	if f.seen[0].Method != http.MethodPost || body["appareil"] != "ApplF17XK2Q9" || body["type"] != KindFull {
		t.Errorf("effacement : %s %s", f.seen[0].Method, f.bodies[0])
	}
	// An identifier that no device could give is not sent; the longest one fluid-ng-eas takes is.
	if err := c.Wipe(context.Background(), caller, "x@exemple.test", "a/../b", KindFull); ReasonOf(err) != ReasonBody || len(f.seen) != 1 {
		t.Errorf("identifiant refusé avant l'envoi : %v, %d requêtes", err, len(f.seen))
	}
	if err := c.Wipe(context.Background(), caller, "x@exemple.test", long128+"x", KindFull); ReasonOf(err) != ReasonBody || len(f.seen) != 1 {
		t.Errorf("129 caractères, refusé avant l'envoi : %v, %d requêtes", err, len(f.seen))
	}
	if err := c.Wipe(context.Background(), caller, "x@exemple.test", long128, KindFull); err != nil || len(f.seen) != 2 {
		t.Errorf("128 caractères, envoyé : %v, %d requêtes", err, len(f.seen))
	}
	f.allowed = true
	if ok, err := c.DomainWipe(context.Background(), caller, "exemple.test"); !ok || err != nil {
		t.Errorf("réglage du domaine : %v %v", ok, err)
	}
	if err := c.SetDomainWipe(context.Background(), caller, "exemple.test", false); err != nil {
		t.Fatal(err)
	}
	last := len(f.bodies) - 1
	if f.seen[last].URL.Query().Get("domaine") != "exemple.test" || strings.TrimSpace(f.bodies[last]) != `{"allow_wipe":false}` {
		t.Errorf("réglage envoyé : %s %s", f.seen[last].URL, f.bodies[last])
	}
}

func TestErrors(t *testing.T) {
	f, c, path := serve(t)
	reply := func(code int, body string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code); io.WriteString(w, body) }
	}
	for _, tc := range []struct {
		name    string
		answer  func(http.ResponseWriter, *http.Request)
		reason  string
		refused bool
	}{
		{"droit", reply(403, `{"raison":"droit"}`), ReasonRight, true},
		{"domaine", reply(403, `{"raison":"domaine"}`), ReasonDomain, true},
		{"protocole", reply(409, `{"raison":"protocole"}`), ReasonProtocol, true},
		{"appareil", reply(404, `{"raison":"appareil"}`), ReasonDevice, true},
		{"type", reply(400, `{"raison":"type"}`), ReasonKind, true},
		{"corps vide", reply(400, ``), ReasonBody, true},
		{"interface éteinte", reply(404, "console interface off\n"), ReasonOff, false},
		{"vérification", reply(502, ``), ReasonCheck, false},
		{"raison inconnue, refus quand même", reply(403, `{"raison":"<b>autre</b>"}`), ReasonAnswer, true},
		{"réponse illisible", reply(200, `{"appareils": [`), ReasonAnswer, false},
		{"réponse trop longue", reply(200, `{"appareils":[`+strings.Repeat(" ", maxAnswer)+`]}`), ReasonAnswer, false},
		{"erreur", reply(500, ``), ReasonAnswer, false},
	} {
		f.answer = tc.answer
		_, err := c.Devices(context.Background(), caller, "camille.bernard@exemple.test")
		var e *Error
		if !errors.As(err, &e) || e.Reason != tc.reason || e.Refused() != tc.refused {
			t.Errorf("%s : %v (refus %v)", tc.name, err, e != nil && e.Refused())
		}
		if err != nil && strings.Contains(err.Error(), token) {
			t.Errorf("%s : le jeton dans l'erreur", tc.name)
		}
	}
	os.Remove(path)
	if c.Available() {
		t.Error("socket retiré, et disponible")
	}
	// A new client: the first one may still hold a connection to the server, which goes on.
	if _, err := New(path).Devices(context.Background(), caller, "x@exemple.test"); ReasonOf(err) != ReasonUnreachable {
		t.Errorf("rien n'écoute : %v", err)
	}
}

func TestNotASocket(t *testing.T) {
	p := filepath.Join(t.TempDir(), "admin.sock")
	os.WriteFile(p, nil, 0o600)
	if New(p).Available() {
		t.Error("un fichier ordinaire pris pour le socket")
	}
}

func TestDemo(t *testing.T) {
	rights := map[string]bool{"account:a@oui.test": true, "domain:oui.test": true, "account:b@non.test": true}
	d := NewDemo(time.Now(), func(_ context.Context, tok, typ, target, right string) (bool, error) {
		if tok != token {
			return false, errors.New("jeton inconnu")
		}
		ok := typ == "account" && right == RightAccountDevices || typ == "domain" && (right == RightReadDomain || right == RightModifyDomain)
		return ok && rights[typ+":"+target], nil
	}, "oui.test")
	ctx := context.Background()
	var list Devices
	for _, a := range []string{"a@oui.test", "a1@oui.test", "a2@oui.test", "a3@oui.test"} {
		rights["account:"+a] = true
		if l, err := d.Devices(ctx, caller, a); err == nil && len(l.List) > 0 {
			list = l
			if err := d.Wipe(ctx, caller, a, l.List[0].ID, KindAccountOnly); ReasonOf(err) != ReasonProtocol {
				t.Errorf("compte seul : %v", err)
			}
			if err := d.Wipe(ctx, caller, a, l.List[0].ID, KindFull); err != nil {
				t.Fatal(err)
			}
			if l2, _ := d.Devices(ctx, caller, a); l2.List[0].Wipe != KindFull {
				t.Error("effacement demandé, et pas dit")
			}
			break
		}
	}
	if len(list.List) == 0 || !list.WipeAllowed {
		t.Fatalf("démo sans appareil : %+v", list)
	}
	if _, err := d.Devices(ctx, caller, "c@oui.test"); ReasonOf(err) != ReasonRight {
		t.Errorf("sans modifyAccount : %v", err)
	}
	if err := d.Wipe(ctx, caller, "b@non.test", "X", KindFull); ReasonOf(err) != ReasonDomain {
		t.Errorf("domaine sans l'option : %v", err)
	}
	if _, err := d.Devices(ctx, Caller{Token: "autre"}, "a@oui.test"); ReasonOf(err) != ReasonCheck {
		t.Errorf("droit impossible à vérifier : %v", err)
	}
	if err := d.SetDomainWipe(ctx, caller, "non.test", true); ReasonOf(err) != ReasonRight || RightOf(err) != RightModifyDomain {
		t.Errorf("sans modifyDomain : %v", err)
	}
	if _, err := d.DomainWipe(ctx, caller, "non.test"); RightOf(err) != RightReadDomain {
		t.Errorf("sans getDomain : %v", err)
	}
	if err := d.SetDomainWipe(ctx, caller, "oui.test", false); err != nil {
		t.Fatal(err)
	}
	if ok, _ := d.DomainWipe(ctx, caller, "oui.test"); ok {
		t.Error("option retirée, et toujours là")
	}
}

// A refusal for want of a right names it; a name that is not a right's is dropped, as it is shown.
func TestRefusalRight(t *testing.T) {
	f, c, _ := serve(t)
	for body, want := range map[string]string{
		`{"raison":"droit","droit":"set.account.zimbraFeatureMobileSyncEnabled"}`: "set.account.zimbraFeatureMobileSyncEnabled",
		`{"raison":"droit","droit":"getDomain"}`:                                  "getDomain",
		`{"raison":"droit"}`:                                                      "",
		`{"raison":"droit","droit":"<b>getDomain</b>"}`:                           "",
		`{"raison":"domaine","droit":"getDomain"}`:                                "",
	} {
		f.mu.Lock()
		f.answer = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403); io.WriteString(w, body) }
		f.mu.Unlock()
		_, err := c.Devices(context.Background(), caller, "a@f.test")
		if got := RightOf(err); got != want {
			t.Errorf("%s : droit %q, attendu %q", body, got, want)
		}
	}
}

// EAS says its refusals and its devices under English names; the former ones are read as well, as the
// tests above show, for the length of an upgrade.
func TestEnglishNames(t *testing.T) {
	f, c, _ := serve(t)
	reply := func(code int, body string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code); io.WriteString(w, body) }
	}
	for body, want := range map[string]string{
		`{"reason":"right","right":"getDomain"}`: ReasonRight,
		`{"reason":"domain"}`:                    ReasonDomain,
		`{"reason":"protocol"}`:                  ReasonProtocol,
		`{"reason":"device"}`:                    ReasonDevice,
		`{"reason":"body"}`:                      ReasonBody,
		`{"reason":"type"}`:                      ReasonKind,
		`{"reason":"mismatch"}`:                  ReasonMismatch,
		`{"raison":"incoherent"}`:                ReasonMismatch,
		`{"reason":"<b>other</b>"}`:              ReasonAnswer,
	} {
		f.answer = reply(403, body)
		_, err := c.Devices(context.Background(), caller, "camille.bernard@exemple.test")
		if ReasonOf(err) != want {
			t.Errorf("%s : %v", body, err)
		}
	}
	f.answer = reply(403, `{"reason":"right","right":"getDomain"}`)
	if _, err := c.Devices(context.Background(), caller, "x@exemple.test"); RightOf(err) != "getDomain" {
		t.Errorf("the right is not read: %v", err)
	}
	f.answer = reply(200, `{"devices":[{"device":"ApplF17XK2Q9","type":"iPhone","first_seen":"2026-11-01T08:00:00Z","last_seen":"2026-11-08T22:15:00Z","wipe":"full"}],"allow_wipe":true}`)
	d, err := c.Devices(context.Background(), caller, "x@exemple.test")
	if err != nil || !d.WipeAllowed || len(d.List) != 1 || d.List[0].ID != "ApplF17XK2Q9" || d.List[0].Wipe != "full" ||
		!d.List[0].Last.Equal(time.Date(2026, 11, 8, 22, 15, 0, 0, time.UTC)) {
		t.Errorf("devices: %+v %v", d, err)
	}
}

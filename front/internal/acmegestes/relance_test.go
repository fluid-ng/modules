// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/fakeexec"
)

// running: a fake tool whose every verb works, status included.
const running = "exit 0"

// fakeBin writes fake tools of Zimbra into a directory. Each writes its name and its arguments to
// the log, then runs its body (sh).
func fakeBin(t *testing.T, tools map[string]string) (dir, log string) {
	t.Helper()
	dir = t.TempDir()
	log = filepath.Join(dir, "journal")
	for name, body := range tools {
		script := "#!/bin/sh\necho \"" + name + " $*\" >> '" + log + "'\n" + body + "\n"
		if err := fakeexec.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir, log
}

func calls(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// zimbra: the tools of a reload and of a restart, all working, with the given bodies in their
// place. sudo stands for /usr/bin/sudo.
func zimbra(bodies map[string]string) map[string]string {
	tools := map[string]string{"ldap": running, "zmmailboxdctl": running, "zmproxyctl": running, "sudo": running}
	for k, v := range bodies {
		tools[k] = v
	}
	return tools
}

// relance: the set of the relance on the fake tools of dir, alone in a fake group of its own.
func relance(dir string) *Gestures {
	self, root := fakeCgroup(dir, "0::"+testGroup+"\n", strconv.Itoa(os.Getpid())+"\n")
	return &Gestures{Set: SetRelance, Bin: dir, Sudo: filepath.Join(dir, "sudo"), Libexec: dir, ProcSelf: self, Cgroup: root,
		outputWait: 200 * time.Millisecond}
}

const testGroup = "/system.slice/system-zcs\\x2dng.slice/zcs-ng-admin-acme-relance@0-1234-997.service"

// fakeCgroup writes, under dir, a /proc/self/cgroup that holds line, and a hierarchy where the
// group testGroup holds procs; "" for procs writes no cgroup.procs.
func fakeCgroup(dir, line, procs string) (procSelf, root string) {
	procSelf, root = filepath.Join(dir, ".cgroupe", "self"), filepath.Join(dir, ".cgroupe", "racine")
	group := filepath.Join(root, testGroup)
	for _, d := range []string{procSelf, group} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			panic(err)
		}
	}
	if err := os.WriteFile(filepath.Join(procSelf, "cgroup"), []byte(line), 0o644); err != nil {
		panic(err)
	}
	if procs != "" {
		if err := os.WriteFile(filepath.Join(group, "cgroup.procs"), []byte(procs), 0o644); err != nil {
			panic(err)
		}
	}
	return procSelf, root
}

var allStatus = []string{"ldap status", "zmmailboxdctl status"}

func TestRestart(t *testing.T) {
	cases := []struct {
		name   string
		bodies map[string]string
		// calls: the commands run, in order; daemons: the state after a stop, nil when it went
		// through; err: what the error says.
		calls   []string
		daemons map[string]bool
		err     string
	}{
		{
			// The MTA is not restarted (§ 6.10): no tool of it is run.
			name:  "tout passe",
			calls: []string{"ldap restart", "ldap status", "zmmailboxdctl restart", "zmmailboxdctl status"},
		},
		{
			// zmmailboxdctl restart under the default KillMode: code 0, mailboxd dead with the unit (V6).
			name: "code 0, mailboxd mort",
			bodies: map[string]string{
				"zmmailboxdctl": `[ "$1" = status ] && { echo "mailboxd is not running."; exit 1; }; exit 0`,
			},
			calls: append([]string{"ldap restart", "ldap status", "zmmailboxdctl restart", "zmmailboxdctl status"},
				allStatus...),
			daemons: map[string]bool{"ldap": true, "mailboxd": false},
			err:     "mailboxd is not running",
		},
		{
			// ldap restart under the default KillMode: code 0, slapd dead with the unit (V6).
			name: "code 0, slapd mort",
			bodies: map[string]string{
				"ldap": `[ "$1" = status ] && exit 1; exit 0`,
			},
			calls:   append([]string{"ldap restart", "ldap status"}, allStatus...),
			daemons: map[string]bool{"ldap": false, "mailboxd": true},
			err:     "ldap is not running",
		},
		{
			name: "mailboxd échoue",
			bodies: map[string]string{
				"zmmailboxdctl": `[ "$1" = restart ] && exit 1; [ "$1" = status ] && exit 1; exit 0`,
			},
			calls:   append([]string{"ldap restart", "ldap status", "zmmailboxdctl restart"}, allStatus...),
			daemons: map[string]bool{"ldap": true, "mailboxd": false},
			err:     "\"zmmailboxdctl restart\" (code 1)",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir, log := fakeBin(t, zimbra(c.bodies))
			resp, _ := serve(t, relance(dir), map[string]string{"gesture": GestureRestart})
			if got := calls(t, log); !reflect.DeepEqual(got, c.calls) {
				t.Errorf("commandes\n%q\nattendu\n%q", got, c.calls)
			}
			if c.daemons == nil {
				if !resp.OK || resp.Daemons != nil {
					t.Fatalf("réponse %+v, attendu un succès sans état", resp)
				}
				if len(resp.Steps) != len(c.calls) {
					t.Errorf("%d étapes, attendu %d", len(resp.Steps), len(c.calls))
				}
				return
			}
			if resp.OK || !strings.Contains(resp.Error, c.err) {
				t.Fatalf("erreur %q, attendu %q", resp.Error, c.err)
			}
			got := map[string]bool{}
			for _, d := range resp.Daemons {
				got[d.Name] = d.Running
			}
			if !reflect.DeepEqual(got, c.daemons) {
				t.Errorf("état %v, attendu %v", got, c.daemons)
			}
			if n := len(c.calls) - len(allStatus); len(resp.Steps) != n {
				t.Errorf("%d étapes, attendu %d", len(resp.Steps), n)
			}
		})
	}
}

func TestRestartOutputKept(t *testing.T) {
	dir, _ := fakeBin(t, zimbra(map[string]string{
		"zmmailboxdctl": `[ "$1" = restart ] && echo "Starting mailboxd...done."; exit 0`,
	}))
	resp, _ := serve(t, relance(dir), map[string]string{"gesture": GestureRestart})
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	if s := resp.Steps[2]; s.Command != "zmmailboxdctl restart" || s.Code != 0 || s.Output != "Starting mailboxd...done." {
		t.Errorf("étape %+v", s)
	}
}

// postfixReload: the second step of recharger, as the log and the answer give it (V12).
const postfixReload = "sudo -n /opt/zimbra/common/sbin/postfix reload"

func TestReload(t *testing.T) {
	dir, log := fakeBin(t, zimbra(nil))
	resp, _ := serve(t, relance(dir), map[string]string{"gesture": GestureReload})
	if !resp.OK || len(resp.Steps) != 2 || resp.Steps[0].Command != "zmproxyctl reload" || resp.Steps[1].Command != postfixReload {
		t.Fatalf("réponse %+v", resp)
	}
	if got := calls(t, log); !reflect.DeepEqual(got, []string{"zmproxyctl reload", postfixReload}) {
		t.Errorf("commandes %q", got)
	}
	// The proxy fails: the MTA is not reloaded.
	dir, log = fakeBin(t, zimbra(map[string]string{"zmproxyctl": "echo nginx: failed; exit 1"}))
	resp, _ = serve(t, relance(dir), map[string]string{"gesture": GestureReload})
	if resp.OK || !strings.Contains(resp.Error, "code 1") || !strings.Contains(resp.Error, "the MTA was not reloaded") ||
		len(resp.Steps) != 1 || resp.Steps[0].Output != "nginx: failed" {
		t.Fatalf("réponse %+v", resp)
	}
	if got := calls(t, log); !reflect.DeepEqual(got, []string{"zmproxyctl reload"}) {
		t.Errorf("commandes %q", got)
	}
	// sudo asks for a password: -n makes it fail at once, and the gesture says so.
	dir, _ = fakeBin(t, zimbra(map[string]string{"sudo": "echo 'sudo: a password is required' >&2; exit 1"}))
	resp, _ = serve(t, relance(dir), map[string]string{"gesture": GestureReload})
	if resp.OK || !strings.HasPrefix(resp.Error, "Reloading the MTA failed (\""+postfixReload+"\", code 1)") ||
		len(resp.Steps) != 2 || resp.Steps[1].Output != "sudo: a password is required" {
		t.Fatalf("réponse %+v", resp)
	}
}

// On the product's Zimbra, sudoers grants zimbra the wrapper zmpostfix and not Postfix: the reload goes through it, and "sudo -n postfix
// reload" would be refused (the MTA would keep serving the old certificate). Without the wrapper (stock Zimbra), Postfix's own command.
func TestReloadUsesTheWrapperOfTheProduct(t *testing.T) {
	dir, log := fakeBin(t, zimbra(map[string]string{"zmpostfix": "exit 0"}))
	resp, _ := serve(t, relance(dir), map[string]string{"gesture": GestureReload})
	want := "sudo -n " + filepath.Join(dir, "zmpostfix") + " reload"
	if !resp.OK || len(resp.Steps) != 2 || resp.Steps[1].Command != want {
		t.Fatalf("réponse %+v, attendu l'étape %q", resp, want)
	}
	// Nothing else ran: the proxy's reload, then sudo with the wrapper.
	if got := calls(t, log); len(got) < 2 || got[1] != want {
		t.Errorf("commandes %q", got)
	}
	// The wrapper refuses (its own checks): the answer says it, as for any step.
	dir, _ = fakeBin(t, zimbra(map[string]string{"zmpostfix": "echo 'zmpostfix: REFUSED' >&2; exit 1", "sudo": "exec \"$2\" \"$3\""}))
	resp, _ = serve(t, relance(dir), map[string]string{"gesture": GestureReload})
	if resp.OK || !strings.Contains(resp.Error, "Reloading the MTA failed") || len(resp.Steps) != 2 {
		t.Fatalf("réponse %+v", resp)
	}
}

// TestSets: each set serves its gestures and refuses the others' before running anything; the
// relance reads nothing but the gesture's name.
func TestSets(t *testing.T) {
	dir, log := fakeBin(t, zimbra(nil))
	refused := []struct {
		g   *Gestures
		req string
	}{
		{relance(dir), `{"gesture":"request","names":["mail.example.org"]}`},
		{relance(dir), `{"gesture":"request"}`},
		{relance(dir), `{"gesture":"restart","names":[]}`},
		{relance(dir), `{"gesture":"reload","key_bits":2048}`},
		{relance(dir), `{"gesture":"reload","autre":1}`},
		{relance(dir), `{"gesture":""}`},
		{relance(dir), `{"gesture":"deploy"}`},
		{relance(dir), `{"gesture":"revert"}`},
		{relance(dir), `{"gesture":"state"}`},
		{relance(dir), `{"gesture":"self-signed"}`},
		{relance(dir), `{"gesture":"domains"}`},
		{&Gestures{Set: SetGestures, Store: newStore(t), Bin: dir}, `{"gesture":"restart"}`},
		{&Gestures{Set: SetGestures, Store: newStore(t), Bin: dir}, `{"gesture":"reload"}`},
		{&Gestures{Bin: dir}, `{"gesture":"reload"}`},
		{&Gestures{Set: "autre", Bin: dir}, `{"gesture":"reload"}`},
	}
	for _, r := range refused {
		resp, _ := serve(t, r.g, r.req)
		if resp.OK || resp.Error == "" {
			t.Errorf("%s %s : %+v, attendu un refus", r.g.Set, r.req, resp)
		}
	}
	if got := calls(t, log); got != nil {
		t.Errorf("commandes lancées : %q", got)
	}
	if _, err := ParseSet("autre"); err == nil {
		t.Error("jeu inconnu accepté")
	}
	for _, s := range []Set{SetGestures, SetRelance} {
		if got, err := ParseSet(string(s)); err != nil || got != s {
			t.Errorf("%s: %v %v", s, got, err)
		}
	}
	// The English names of the sets are read as the sets' own.
	for name, want := range map[string]Set{"actions": SetGestures, "renewal": SetRelance} {
		if got, err := ParseSet(name); err != nil || got != want {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	// The relance has no store: its gestures never look for one.
	if g := relance(dir); g.Store != nil {
		t.Fatal("magasin")
	}
	if resp, _ := serve(t, relance(dir), `{"gesture":"reload"}`); !resp.OK {
		t.Errorf("recharger : %+v", resp)
	}
}

// TestOutputHeld: a relaunched daemon that keeps the output pipe does not hold the gesture.
func TestOutputHeld(t *testing.T) {
	dir, _ := fakeBin(t, zimbra(map[string]string{"zmproxyctl": "sleep 3 &\necho rechargé\nexit 0"}))
	start := time.Now()
	resp, _ := serve(t, relance(dir), map[string]string{"gesture": GestureReload})
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("geste rendu en %v", d)
	}
	if !resp.OK || !strings.HasPrefix(resp.Steps[0].Output, "rechargé\n[output kept open") {
		t.Fatalf("réponse %+v", resp)
	}
}

// TestBound: a step killed at the bound of the gesture stops it, and the state is still read.
func TestBound(t *testing.T) {
	dir, log := fakeBin(t, zimbra(map[string]string{"ldap": `[ "$1" = restart ] && sleep 5; exit 0`}))
	g := relance(dir)
	g.bounds = map[string]time.Duration{GestureRestart: 300 * time.Millisecond}
	start := time.Now()
	resp, _ := serve(t, g, map[string]string{"gesture": GestureRestart})
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("geste rendu en %v", d)
	}
	if resp.OK || resp.Steps[0].Code != -1 || !strings.Contains(resp.Steps[0].Output, "the gesture's time limit is exceeded") {
		t.Fatalf("réponse %+v", resp)
	}
	if len(resp.Daemons) != len(allDaemons) {
		t.Errorf("état %+v", resp.Daemons)
	}
	if got := calls(t, log); !reflect.DeepEqual(got, append([]string{"ldap restart"}, allStatus...)) {
		t.Errorf("commandes %q", got)
	}
}

func TestNotStarted(t *testing.T) {
	g := relance(t.TempDir())
	resp, _ := serve(t, g, map[string]string{"gesture": GestureReload})
	if resp.OK || resp.Steps[0].Code != -1 || !strings.Contains(resp.Steps[0].Output, "[not started") {
		t.Fatalf("réponse %+v", resp)
	}
}

func TestCleanOutput(t *testing.T) {
	cases := []struct{ in, want string }{
		{"ok\n", "ok"},
		{"a\n-----BEGIN RSA PRIVATE KEY-----\nMIIE\nabcd\n-----END RSA PRIVATE KEY-----\nb", "a\n[removed]\nb"},
		{"a\n-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n-----BEGIN CERTIFICATE-----\nMIIC\n-----END CERTIFICATE-----\nb", "a\n[removed]\nb"},
		{"a\nkey: PRIVATE KEY here\nb", "a\n[removed]\nb"},
		{"a\n-----BEGIN PRIVATE KEY-----\nMIIE\nsans fin\nencore", "a\n[removed]"},
		{"x-----BEGIN CERTIFICATE----- y -----END CERTIFICATE-----\nb", "[removed]\nb"},
		{"cloche\a et \x1b[31m rouge\ttab", "cloche? et ?[31m rouge\ttab"},
		{"mauvais \xff\xfe octets", "mauvais ?? octets"},
		{"c1 \u0085 fin", "c1 ? fin"},
	}
	for _, c := range cases {
		if got := cleanOutput([]byte(c.in), maxOutput); got != c.want {
			t.Errorf("%q : %q, attendu %q", c.in, got, c.want)
		}
	}
	long := strings.Repeat("é", 3000)
	got := cleanOutput([]byte(long), maxOutput)
	if len(got) > maxOutput || !utf8.ValidString(got) || !strings.HasSuffix(got, "\n[truncated]") {
		t.Errorf("tronqué : %d octets, valide %v, fin %q", len(got), utf8.ValidString(got), got[len(got)-12:])
	}
	var c capture
	big := bytes.Repeat([]byte("x"), 100<<10)
	if n, err := c.Write(big); n != len(big) || err != nil || c.buf.Len() != captureMax {
		t.Errorf("capture : %d %v %d", n, err, c.buf.Len())
	}
}

// TestResponseBound: the worst answer of a restart stays under MaxResponse.
func TestResponseBound(t *testing.T) {
	worst := strings.Repeat(`"\`, 2<<10)
	resp := Response{Error: strings.Repeat("e", 200)}
	for range 3 {
		resp.Steps = append(resp.Steps, Step{Command: "zmmailboxdctl restart", Code: 1, Output: cleanOutput([]byte(worst), maxOutput)})
	}
	for range 5 {
		resp.Steps = append(resp.Steps, Step{Command: "zmmailboxdctl status", Code: 1, Output: cleanOutput([]byte(worst), maxStatus)})
	}
	for range allDaemons {
		resp.Daemons = append(resp.Daemons, Daemon{Name: "mailboxd"})
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(resp); err != nil {
		t.Fatal(err)
	}
	if b.Len() > MaxResponse {
		t.Errorf("réponse de %d octets, borne %d", b.Len(), MaxResponse)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// dkimZimbra is a fake Zimbra for the key of a domain: its tool writes the two files as opendkim-genkey does,
// and "puts" the key into a file that the fake zmprov reads.
type dkimZimbra struct {
	*Gestures
	log, tmp, dir string
}

const (
	// makes: what a good tool does; $5 is the selector.
	makes = `printf -- '-----BEGIN RSA PRIVATE KEY-----\nSECRET603\n' > "@T@/$5.private"
printf '%s._domainkey\tIN\tTXT\t( "v=DKIM1; k=rsa; "\n\t  "p=QUJD" )  ; ----- DKIM key %s for x\n' "$5" "$5" > "@T@/$5.txt"
`
	writes  = `printf 'DKIMPublicKey: ' > "@D@/annuaire"; cat "@T@/$5.txt" >> "@D@/annuaire"; printf 'DKIMSelector: %s\n' "$5" >> "@D@/annuaire"` + "\n"
	cleans  = `rm "@T@/$5.private" "@T@/$5.txt"` + "\n"
	prints  = `echo "Public signature to enter into DNS:"` + "\n"
	zmprovs = `case "$1" in
-l) printf '# name %s\n' "$3"; cat "@D@/annuaire" 2>/dev/null; echo; exit 0 ;;
fc) exit 0 ;;
esac
exit 9`
)

func newDKIMZimbra(t *testing.T, tool, zmprov string) *dkimZimbra {
	t.Helper()
	z := &dkimZimbra{dir: t.TempDir(), tmp: t.TempDir()}
	fill := strings.NewReplacer("@T@", z.tmp, "@D@", z.dir)
	bin, log := fakeBin(t, map[string]string{dkimTool: fill.Replace(tool), "zmprov": fill.Replace(zmprov)})
	z.log = log
	z.Gestures = &Gestures{Set: SetGestures, Store: newStore(t), Bin: bin, Libexec: bin, Tmp: z.tmp, Deployed: filepath.Join(bin, "absent.crt")}
	return z
}

func (z *dkimZimbra) make(t *testing.T, domain string) Response {
	t.Helper()
	return z.perform(context.Background(), z.set(), Request{Gesture: GestureDKIM, Domain: domain})
}

func (z *dkimZimbra) set() map[string]time.Duration {
	if z.bounds != nil {
		return z.bounds
	}
	return bounds[SetGestures]
}

func (z *dkimZimbra) left(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(z.tmp)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestDKIM(t *testing.T) {
	z := newDKIMZimbra(t, makes+writes+cleans+prints, zmprovs)
	resp := z.make(t, "example.org")
	if !resp.OK || resp.DKIM == nil || !resp.DKIM.Created || !dkimFile.MatchString(resp.DKIM.Selector+".txt") ||
		!strings.Contains(resp.DKIM.Record, `"p=QUJD"`) {
		t.Fatalf("%+v %+v", resp, resp.DKIM)
	}
	sel := resp.DKIM.Selector
	want := []string{"zmdkimkeyutil -a -d example.org -s " + sel, "zmprov -l gd example.org DKIMSelector DKIMPublicKey", "zmprov fc -a domain example.org"}
	if got := calls(t, z.log); !slices.Equal(got, want) {
		t.Errorf("commandes : %q", got)
	}
	if l := z.left(t); len(l) != 0 {
		t.Errorf("restes : %v", l)
	}
	// The next one draws another selector; the domain keeps its key, and the answer says it was there.
	z2 := newDKIMZimbra(t, `echo "Error: Domain example.org already has DKIM enabled."; exit 1`, zmprovs)
	if err := os.WriteFile(filepath.Join(z2.dir, "annuaire"), []byte("DKIMSelector: ancien\nDKIMPublicKey: ancien._domainkey\tIN\tTXT\t( \"v=DKIM1; p=QUJD\" )\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp = z2.make(t, "example.org")
	if !resp.OK || resp.DKIM == nil || resp.DKIM.Created || resp.DKIM.Selector != "ancien" {
		t.Errorf("domaine qui a déjà une clé : %+v %+v", resp, resp.DKIM)
	}
}

// Anything but a DNS name in lower case stops before any command.
func TestDKIMNames(t *testing.T) {
	z := newDKIMZimbra(t, makes+writes+cleans, zmprovs)
	for _, d := range []string{"", "org", "Example.org", "a.org)(cn=*", "a.org;id", "a.org $(id)", "a.org`id`", "-a.org", "-q.org", "a.org\n", "é.org",
		"*.org", strings.Repeat("a.", 126) + "org"} {
		if resp := z.make(t, d); resp.OK || resp.DKIM != nil {
			t.Errorf("accepté : %q", d)
		}
	}
	if got := calls(t, z.log); len(got) != 0 {
		t.Errorf("des commandes sont parties : %q", got)
	}
}

// Whatever the end of the tool, its files go, and the answer is what the directory holds.
func TestDKIMEnds(t *testing.T) {
	for _, c := range []struct {
		what, tool, zmprov string
		ok, key            bool
		text               string
	}{
		{"l'annuaire refuse la clé", makes + `echo "Error: Failed to update LDAP: x"; exit 1`, zmprovs, false, false, "was not made"},
		{"tué après l'écriture", makes + writes + "sleep 60", zmprovs, true, true, ""},
		{"tué avant l'écriture", makes + "sleep 60", zmprovs, false, false, "was not made"},
		{"un enfant qui survit", makes + "(sleep 60; echo tard > @T@/tard) & sleep 60", zmprovs, false, false, "was not made"},
		{"faite, mais illisible", makes + writes + cleans, "exit 1", false, false, "is made"},
		{"rien de connu", makes + "sleep 60", "exit 1", false, false, "not known"},
		{"le cache ne se vide pas", makes + writes + cleans, strings.Replace(zmprovs, "fc) exit 0", "fc) exit 1", 1), true, true, ""},
		{"l'outil bavard", makes + writes + `cat "@T@/$5.private"` + "\n" + cleans, zmprovs, true, true, ""},
	} {
		z := newDKIMZimbra(t, c.tool, c.zmprov)
		z.bounds = map[string]time.Duration{GestureDKIM: 700 * time.Millisecond}
		z.outputWait = 200 * time.Millisecond
		resp := z.make(t, "example.org")
		if resp.OK != c.ok || (resp.DKIM != nil) != c.key || !strings.Contains(resp.Error, c.text) {
			t.Errorf("%s : %+v %+v", c.what, resp, resp.DKIM)
		}
		if l := z.left(t); len(l) != 0 {
			t.Errorf("%s, restes : %v", c.what, l)
		}
		if b, err := encode(resp, false); err != nil || strings.Contains(string(b), "SECRET603") || strings.Contains(string(b), "PRIVATE KEY") {
			t.Errorf("%s : la clé privée est dans la réponse : %s %v", c.what, b, err)
		}
	}
}

// The files of a gesture killed outright go at the next one; those of anybody else stay.
func TestDKIMSweep(t *testing.T) {
	z := newDKIMZimbra(t, makes+writes+cleans, zmprovs)
	for _, n := range []string{"fluid-0123456789abcdef.private", "fluid-0123456789abcdef.txt", "autre.private", "fluid-0123.private", "fluid-0123456789abcdef.private.bak"} {
		if err := os.WriteFile(filepath.Join(z.tmp, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if resp := z.make(t, "example.org"); !resp.OK {
		t.Fatalf("%+v", resp)
	}
	if got, want := z.left(t), []string{"autre.private", "fluid-0123.private", "fluid-0123456789abcdef.private.bak"}; !slices.Equal(got, want) {
		t.Errorf("restes : %v", got)
	}
}

// A directory that cannot be swept: no command leaves.
func TestDKIMNoSweep(t *testing.T) {
	z := newDKIMZimbra(t, makes+writes+cleans, zmprovs)
	z.Tmp = filepath.Join(z.dir, "absent")
	if resp := z.make(t, "example.org"); resp.OK || len(calls(t, z.log)) != 0 {
		t.Errorf("%+v, %v", resp, calls(t, z.log))
	}
}

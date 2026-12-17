// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSelfSign(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		call string
	}{
		{"par défaut", Request{Gesture: GestureSelf, Names: testNames},
			"zmcertmgr createcrt -new -days 365 -subjectAltNames mail.example.org,autodiscover.example.org -keysize 2048"},
		{"durée et taille", Request{Gesture: GestureSelf, Names: testNames[:1], Days: 30, KeyBits: 4096},
			"zmcertmgr createcrt -new -days 30 -subjectAltNames mail.example.org -keysize 4096"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			z := newFakeZimbra(t)
			// A copy an earlier auto-signe left behind goes first.
			if err := os.Mkdir(filepath.Join(z.g.Store.Dir, returnDir), 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(z.g.Store.Dir, returnDir, serverKey), []byte("ancienne"), 0o600)
			resp, raw := serve(t, z.g, c.req)
			noKey(t, raw)
			if !resp.OK || resp.Fingerprint != Fingerprint(z.fresh) || len(resp.Steps) != 2 || resp.Previous != "" || resp.Rollback != nil {
				t.Fatalf("%+v", resp)
			}
			if got := z.calls(); len(got) != 2 || got[0] != c.call || got[1] != "zmcertmgr deploycrt self" {
				t.Fatalf("appels %q", got)
			}
			emptyReturn(t, z)
		})
	}
	t.Run("jeu commercial en service", func(t *testing.T) {
		z := newFakeZimbra(t)
		s := z.newSet(testNames, testNow.AddDate(0, 0, 60))
		z.putCommercial(s, 0o640, true)
		resp, _ := serve(t, z.g, Request{Gesture: GestureSelf, Names: testNames})
		fp := Fingerprint(s.leaf)
		if !resp.OK || resp.Previous != fp || resp.Fingerprint != Fingerprint(z.fresh) {
			t.Fatalf("%+v", resp)
		}
		if _, err := os.Stat(filepath.Join(z.g.Store.Dir, previousDir, fp, previousKey)); err != nil {
			t.Fatalf("précédent : %v", err)
		}
		emptyReturn(t, z)
	})
}

// emptyReturn: returnDir holds nothing.
func emptyReturn(t *testing.T, z *fakeZimbra) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(z.g.Store.Dir, returnDir))
	if err != nil || len(entries) != 0 {
		t.Errorf("retour/ : %v %v", entries, err)
	}
}

// TestSelfSignBack: an auto-signe that fails deploys back what was in service (§ 6.8).
func TestSelfSignBack(t *testing.T) {
	selfBack := func(t *testing.T, z *fakeZimbra, resp Response, calls int) {
		t.Helper()
		want := Rollback{To: RollbackSelf, Fingerprint: Fingerprint(z.self), OK: true}
		if resp.OK || resp.Rollback == nil || *resp.Rollback != want || !strings.Contains(resp.Error, "The self-signed one that was in service is back.") {
			t.Fatalf("%+v", resp)
		}
		got := z.calls()
		if len(got) != calls || len(resp.Steps) != calls || got[calls-1] != "zmcertmgr deploycrt self" {
			t.Fatalf("appels %q", got)
		}
		// deploycrt self saw the self-signed certificate put back, and deployed it.
		n := strconv.Itoa(calls)
		if !bytes.Equal(readFile(t, filepath.Join(z.base, "appel-"+n+"-self")), z.selfPEM) ||
			!bytes.Equal(readFile(t, filepath.Join(z.base, "appel-"+n+"-selfcle")), z.selfKey) {
			t.Fatal("deploycrt self n'a pas vu l'auto-signé d'avant")
		}
		if !bytes.Equal(readFile(t, z.deployed), z.selfPEM) {
			t.Error("nginx.crt ne tient pas l'auto-signé d'avant")
		}
		if m := mode(t, filepath.Join(z.server, serverCert)); m != 0o640 {
			t.Errorf("server.crt en %04o", m)
		}
		if m := mode(t, filepath.Join(z.server, serverKey)); m != 0o600 {
			t.Errorf("server.key en %04o", m)
		}
		emptyReturn(t, z)
	}
	t.Run("createcrt échoue", func(t *testing.T) {
		z := newFakeZimbra(t)
		z.mark("echec", 1)
		resp, raw := serve(t, z.g, Request{Gesture: GestureSelf, Names: testNames})
		noKey(t, raw)
		if !strings.HasPrefix(resp.Error, "The self-signed certificate was not made (\"zmcertmgr createcrt\", code 1).") {
			t.Fatalf("%+v", resp)
		}
		selfBack(t, z, resp, 2)
	})
	t.Run("deploycrt échoue", func(t *testing.T) {
		z := newFakeZimbra(t)
		z.mark("echec", 2)
		resp, _ := serve(t, z.g, Request{Gesture: GestureSelf, Names: testNames})
		if !strings.HasPrefix(resp.Error, "Deploying the self-signed certificate failed (\"zmcertmgr deploycrt self\", code 1).") {
			t.Fatalf("%+v", resp)
		}
		selfBack(t, z, resp, 3)
	})
	t.Run("le retour échoue", func(t *testing.T) {
		z := newFakeZimbra(t)
		z.mark("echec", 2)
		z.mark("echec", 3)
		resp, _ := serve(t, z.g, Request{Gesture: GestureSelf, Names: testNames})
		if resp.OK || resp.Rollback == nil || resp.Rollback.OK || !strings.Contains(resp.Error, "failed too") ||
			!strings.Contains(resp.Error, "retour/") || len(z.calls()) != 3 {
			t.Fatalf("%+v, appels %q", resp, z.calls())
		}
		// The copy stays, whole.
		dir := filepath.Join(z.g.Store.Dir, returnDir)
		if !bytes.Equal(readFile(t, filepath.Join(dir, serverCert)), z.selfPEM) ||
			!bytes.Equal(readFile(t, filepath.Join(dir, serverKey)), z.selfKey) {
			t.Fatal("la copie de retour/ n'est pas l'auto-signé d'avant")
		}
		if m := mode(t, filepath.Join(dir, serverKey)); m != 0o600 {
			t.Errorf("copie de la clé en %04o", m)
		}
	})
	t.Run("le jeu commercial revient", func(t *testing.T) {
		z := newFakeZimbra(t)
		s := z.newSet(testNames, testNow.AddDate(0, 0, 60))
		z.putCommercial(s, 0o640, true)
		crt := readFile(t, z.deployed)
		z.mark("echec", 1)
		resp, raw := serve(t, z.g, Request{Gesture: GestureSelf, Names: testNames})
		noKey(t, raw)
		fp := Fingerprint(s.leaf)
		want := Rollback{To: RollbackPrevious, Fingerprint: fp, OK: true}
		if resp.OK || resp.Rollback == nil || *resp.Rollback != want || resp.Previous != fp ||
			!strings.Contains(resp.Error, "The commercial set that was in service is back.") {
			t.Fatalf("%+v", resp)
		}
		if got := z.calls(); len(got) != 2 || !strings.HasPrefix(got[1], "zmcertmgr deploycrt comm ") {
			t.Fatalf("appels %q", got)
		}
		if !bytes.Equal(readFile(t, filepath.Join(z.base, "appel-2-cle")), s.key) || !bytes.Equal(readFile(t, z.deployed), crt) {
			t.Error("le jeu commercial n'est pas revenu tel quel")
		}
		emptyReturn(t, z)
	})
	t.Run("le retour au jeu commercial échoue", func(t *testing.T) {
		z := newFakeZimbra(t)
		z.putCommercial(z.newSet(testNames, testNow.AddDate(0, 0, 60)), 0o640, true)
		z.mark("echec", 1)
		z.mark("echec", 2)
		resp, _ := serve(t, z.g, Request{Gesture: GestureSelf, Names: testNames})
		if resp.OK || resp.Rollback == nil || resp.Rollback.OK || !strings.Contains(resp.Error, "The return to the commercial set failed too") {
			t.Fatalf("%+v", resp)
		}
	})
	nothing := map[string]func(z *fakeZimbra){
		// nginx.crt serves another certificate than server.crt.
		"autre certificat en service": func(z *fakeZimbra) {
			writeFile(t, z.deployed, pemOf(z.fresh), 0o640)
		},
		"clé qui ne va pas": func(z *fakeZimbra) {
			writeFile(t, filepath.Join(z.server, serverKey), readFile(t, filepath.Join(z.base, "neuf.key")), 0o600)
		},
		"nginx.crt illisible": func(z *fakeZimbra) {
			writeFile(t, z.deployed, []byte("rien"), 0o640)
		},
		// The commercial set is in service, but it cannot be copied: its chain is gone.
		"jeu commercial sans chaîne": func(z *fakeZimbra) {
			z.putCommercial(z.newSet(testNames, testNow.AddDate(0, 0, 60)), 0o640, true)
			os.Remove(filepath.Join(z.commercial, commercialChain))
		},
	}
	for name, edit := range nothing {
		t.Run(name, func(t *testing.T) {
			z := newFakeZimbra(t)
			edit(z)
			z.mark("echec", 2)
			resp, _ := serve(t, z.g, Request{Gesture: GestureSelf, Names: testNames})
			if resp.OK || resp.Rollback != nil || !strings.Contains(resp.Error, "Nothing was in service to return to") || len(z.calls()) != 2 {
				t.Fatalf("%+v, appels %q", resp, z.calls())
			}
			emptyReturn(t, z)
		})
	}
	t.Run("rien en service, le geste se fait", func(t *testing.T) {
		z := newFakeZimbra(t)
		writeFile(t, z.deployed, pemOf(z.fresh), 0o640)
		os.Remove(filepath.Join(z.server, serverKey))
		resp, _ := serve(t, z.g, Request{Gesture: GestureSelf, Names: testNames})
		if !resp.OK || resp.Fingerprint != Fingerprint(z.fresh) {
			t.Fatalf("%+v", resp)
		}
	})
}

func TestSelfSignFails(t *testing.T) {
	refused := map[string]Request{
		"sans nom":        {Gesture: GestureSelf},
		"un joker":        {Gesture: GestureSelf, Names: []string{"*.example.org"}},
		"trop de jours":   {Gesture: GestureSelf, Names: testNames, Days: maxDays + 1},
		"jours négatifs":  {Gesture: GestureSelf, Names: testNames, Days: -1},
		"taille inconnue": {Gesture: GestureSelf, Names: testNames, KeyBits: 1024},
	}
	for name, req := range refused {
		t.Run(name, func(t *testing.T) {
			z := newFakeZimbra(t)
			resp, _ := serve(t, z.g, req)
			if resp.OK || resp.Error == "" || z.calls() != nil {
				t.Fatalf("%+v, appels %q", resp, z.calls())
			}
		})
	}
}

func TestDomains(t *testing.T) {
	run := func(t *testing.T, body string) (Response, []string) {
		t.Helper()
		bin, log := fakeBin(t, map[string]string{"zmprov": body})
		g := &Gestures{Set: SetGestures, Store: newStore(t), Bin: bin, outputWait: 200 * time.Millisecond}
		resp, raw := serve(t, g, Request{Gesture: GestureDomains})
		noKey(t, raw)
		return resp, calls(t, log)
	}
	t.Run("la liste", func(t *testing.T) {
		resp, got := run(t, `printf 'example.org\nxn--bcher-kva.example\n\nWARN: une ligne de Java\nExample.NET\nexample.net\r\n'`)
		want := []string{"example.org", "xn--bcher-kva.example", "example.net"}
		if !resp.OK || strings.Join(resp.Domains, " ") != strings.Join(want, " ") || resp.Skipped != 2 || resp.Steps != nil {
			t.Fatalf("%+v", resp)
		}
		if len(got) != 1 || got[0] != "zmprov -l gad" {
			t.Fatalf("appels %q", got)
		}
	})
	t.Run("échec", func(t *testing.T) {
		resp, _ := run(t, `echo "ERROR: service.FAILURE"; exit 2`)
		if resp.OK || len(resp.Steps) != 1 || resp.Steps[0].Code != 2 || !strings.Contains(resp.Error, "code 2") {
			t.Fatalf("%+v", resp)
		}
	})
	t.Run("trop long", func(t *testing.T) {
		resp, _ := run(t, `i=0; while [ $i -lt 6000 ]; do echo "domaine$i.example.org"; i=$((i+1)); done`)
		if resp.OK || !strings.Contains(resp.Error, "exceeds") || resp.Domains != nil {
			t.Fatalf("%+v", resp)
		}
	})
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

var testNames = []string{"mail.example.org", "autodiscover.example.org"}

// fakeZmcertmgr stands for zmcertmgr: deploycrt comm copies the certificate and the chain where
// Zimbra does (V2), deploycrt self puts server.crt in the proxy's copy, and createcrt -new
// replaces server.crt and server.key with a new self-signed certificate, before it fails or not
// (V5).
// Each call is numbered; it keeps what it was given, and the key commercial.key held then, or
// server.crt and server.key. A file echec-<n> makes call n fail, and pend-<n> makes it hang with a
// child.
const fakeZmcertmgr = `D='@D@'; C='@C@'; N='@N@'; S='@S@'
n=$(cat "$D/n" 2>/dev/null || echo 0); n=$((n+1)); echo "$n" > "$D/n"
case "$1 $2" in
"deploycrt comm")
	if [ $# -ne 4 ] || [ ! -s "$3" ] || [ ! -s "$4" ]; then echo "sans fichiers"; exit 9; fi
	cp "$3" "$D/appel-$n-cert"; cp "$4" "$D/appel-$n-chaine"
	[ -f "$C/commercial.key" ] && cp "$C/commercial.key" "$D/appel-$n-cle"
	if [ -f "$D/echec-$n" ]; then echo "ERROR: échec voulu"; exit 1; fi
	if [ -f "$D/pend-$n" ]; then sleep 30 & echo $! > "$D/enfant"; sleep 30; fi
	cp "$3" "$C/commercial.crt" && cat "$4" >> "$C/commercial.crt" && cp "$4" "$C/commercial_ca.crt" && cp "$C/commercial.crt" "$N" ;;
"deploycrt self")
	cp "$S/server.crt" "$D/appel-$n-self"; cp "$S/server.key" "$D/appel-$n-selfcle"
	if [ -f "$D/echec-$n" ]; then echo "ERROR: échec voulu"; exit 1; fi
	cp "$S/server.crt" "$N" ;;
"createcrt -new")
	cp "$D/neuf.crt" "$S/server.crt" && cp "$D/neuf.key" "$S/server.key"
	if [ -f "$D/echec-$n" ]; then echo "ERROR: échec voulu"; exit 1; fi ;;
*)
	echo "geste inconnu du faux"; exit 2 ;;
esac`

type fakeZimbra struct {
	t                                  *testing.T
	base, commercial, deployed, server string
	log                                string
	root, inter                        *testCA
	// self: the self-signed certificate in service, its file and its key as server/ holds them;
	// fresh: the one createcrt makes.
	self, fresh      *x509.Certificate
	selfPEM, selfKey []byte
	g                *Gestures
}

func newFakeZimbra(t *testing.T) *fakeZimbra {
	t.Helper()
	base := t.TempDir()
	z := &fakeZimbra{t: t, base: base, commercial: filepath.Join(base, "commercial"),
		deployed: filepath.Join(base, "nginx.crt"), server: filepath.Join(base, "server")}
	for _, d := range []string{z.commercial, z.server} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	year := testNow.AddDate(1, 0, 0)
	z.root = issue(t, "Racine d'essai", true, nil, year)
	z.inter = issue(t, "Intermédiaire d'essai", true, z.root, year)
	zca := issue(t, "Autorité de Zimbra", true, nil, year)
	self := issue(t, "mail.example.org", false, zca, year)
	z.self, z.selfPEM, z.selfKey = self.cert, pemOf(self.cert, zca.cert), ecKeyPEM(t, self.key)
	writeFile(t, filepath.Join(z.server, serverCert), z.selfPEM, 0o640)
	writeFile(t, filepath.Join(z.server, serverKey), z.selfKey, 0o600)
	writeFile(t, z.deployed, z.selfPEM, 0o640)
	fresh := issue(t, "mail.example.org", false, zca, year)
	z.fresh = fresh.cert
	writeFile(t, filepath.Join(base, "neuf.crt"), pemOf(fresh.cert, zca.cert), 0o640)
	writeFile(t, filepath.Join(base, "neuf.key"), ecKeyPEM(t, fresh.key), 0o600)
	body := strings.NewReplacer("@D@", base, "@C@", z.commercial, "@N@", z.deployed, "@S@", z.server).Replace(fakeZmcertmgr)
	bin, log := fakeBin(t, map[string]string{"zmcertmgr": body})
	z.log = log
	z.g = &Gestures{Set: SetGestures, Store: newStore(t), Bin: bin, Commercial: z.commercial, Deployed: z.deployed,
		Server: z.server, Now: func() time.Time { return testNow }, outputWait: 200 * time.Millisecond}
	return z
}

// ecKeyPEM writes an EC key in the form openssl writes.
func ecKeyPEM(t *testing.T, k *ecdsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
}

func writeFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (z *fakeZimbra) calls() []string { return calls(z.t, z.log) }

// mark makes call n of zmcertmgr fail (echec) or hang (pend).
func (z *fakeZimbra) mark(what string, n int) {
	writeFile(z.t, filepath.Join(z.base, what+"-"+strconv.Itoa(n)), nil, 0o600)
}

// pending asks for a key, as the agent does, and gives its id, its public key and the key.
func (z *fakeZimbra) pending(names []string) (string, crypto.PublicKey, []byte) {
	z.t.Helper()
	resp, _ := serve(z.t, z.g, Request{Gesture: GestureRequest, Names: names})
	if !resp.OK {
		z.t.Fatalf("demande : %s", resp.Error)
	}
	block, _ := pem.Decode([]byte(resp.CSR))
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		z.t.Fatal(err)
	}
	return resp.ID, csr.PublicKey, readFile(z.t, filepath.Join(z.g.Store.Dir, pendingDir, resp.ID+".key"))
}

// leafFor issues a server certificate for a public key, signed by the intermediate; edit changes
// the template first.
func (z *fakeZimbra) leafFor(pub crypto.PublicKey, names []string, edit func(*x509.Certificate)) *x509.Certificate {
	z.t.Helper()
	serial++
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: names[0]},
		NotBefore:    testNow.Add(-time.Hour),
		NotAfter:     testNow.AddDate(0, 0, 90),
		DNSNames:     names,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if edit != nil {
		edit(tmpl)
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, z.inter.cert, pub, z.inter.key)
	if err != nil {
		z.t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		z.t.Fatal(err)
	}
	return c
}

// newSet makes a commercial set signed by the intermediate, its key in the EC form openssl writes.
func (z *fakeZimbra) newSet(names []string, notAfter time.Time) *certSet {
	z.t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		z.t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		z.t.Fatal(err)
	}
	leaf := z.leafFor(&k.PublicKey, names, func(c *x509.Certificate) { c.NotAfter = notAfter })
	return &certSet{leaf: leaf, chain: []*x509.Certificate{z.inter.cert, z.root.cert},
		key: pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})}
}

// putCommercial lays a set as Zimbra's commercial set, deployed or not.
func (z *fakeZimbra) putCommercial(s *certSet, keyMode os.FileMode, deployed bool) {
	z.t.Helper()
	crt := pemOf(append([]*x509.Certificate{s.leaf}, s.chain...)...)
	writeFile(z.t, filepath.Join(z.commercial, commercialCert), crt, 0o640)
	writeFile(z.t, filepath.Join(z.commercial, commercialChain), pemOf(s.chain...), 0o640)
	writeFile(z.t, filepath.Join(z.commercial, commercialKey), s.key, keyMode)
	if deployed {
		writeFile(z.t, z.deployed, crt, 0o640)
	}
}

func (z *fakeZimbra) chain() string { return string(pemOf(z.inter.cert, z.root.cert)) }

func deployReq(id string, leaf *x509.Certificate, chain string) Request {
	return Request{Gesture: GestureDeploy, ID: id, Certificate: string(pemOf(leaf)), Chain: chain}
}

func noKey(t *testing.T, raw string) {
	t.Helper()
	if strings.Contains(raw, "PRIVATE KEY") {
		t.Fatal("la réponse porte une clé")
	}
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func gone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s: %v, attendu absent", filepath.Base(path), err)
	}
}

func TestDeployFresh(t *testing.T) {
	z := newFakeZimbra(t)
	id, pub, key := z.pending(testNames)
	leaf := z.leafFor(pub, []string{testNames[1], testNames[0]}, nil)
	resp, raw := serve(t, z.g, deployReq(id, leaf, z.chain()))
	noKey(t, raw)
	if !resp.OK || resp.Fingerprint != Fingerprint(leaf) || resp.Previous != "" || resp.Rollback != nil {
		t.Fatalf("%+v", resp)
	}
	got := z.calls()
	if len(got) != 1 || len(strings.Fields(got[0])) != 5 || !strings.HasPrefix(got[0], "zmcertmgr deploycrt comm ") {
		t.Fatalf("appels %q", got)
	}
	for _, f := range strings.Fields(got[0])[3:] {
		gone(t, f)
	}
	keyPath := filepath.Join(z.commercial, commercialKey)
	if !bytes.Equal(readFile(t, keyPath), key) || mode(t, keyPath) != 0o640 {
		t.Fatalf("commercial.key en %04o, ou pas la clé en attente", mode(t, keyPath))
	}
	if !bytes.Equal(readFile(t, filepath.Join(z.base, "appel-1-cle")), key) {
		t.Fatal("deploycrt n'a pas vu la pending key dans commercial.key")
	}
	if !bytes.Equal(readFile(t, filepath.Join(z.base, "appel-1-cert")), pemOf(leaf)) ||
		!bytes.Equal(readFile(t, filepath.Join(z.base, "appel-1-chaine")), pemOf(z.inter.cert, z.root.cert)) {
		t.Fatal("deploycrt n'a pas reçu le certificat seul, puis sa chaîne")
	}
	gone(t, filepath.Join(z.g.Store.Dir, pendingDir, id+".key"))
	gone(t, filepath.Join(z.g.Store.Dir, pendingDir, id+".csr"))
	if entries, _ := os.ReadDir(filepath.Join(z.g.Store.Dir, previousDir)); len(entries) != 0 {
		t.Fatalf("%d précédents, sans jeu commercial avant", len(entries))
	}
}

func TestDeployKeepsPrevious(t *testing.T) {
	z := newFakeZimbra(t)
	old := z.newSet(testNames, testNow.AddDate(0, 0, 30))
	z.putCommercial(old, 0o600, true)
	id, pub, key := z.pending(testNames)
	leaf := z.leafFor(pub, testNames, nil)
	resp, raw := serve(t, z.g, deployReq(id, leaf, z.chain()))
	noKey(t, raw)
	if !resp.OK || resp.Previous != Fingerprint(old.leaf) {
		t.Fatalf("%+v", resp)
	}
	keyPath := filepath.Join(z.commercial, commercialKey)
	if !bytes.Equal(readFile(t, keyPath), key) || mode(t, keyPath) != 0o600 {
		t.Fatalf("commercial.key en %04o (attendu le mode d'avant, 0600), ou pas la clé en attente", mode(t, keyPath))
	}
	dir := filepath.Join(z.g.Store.Dir, previousDir, Fingerprint(old.leaf))
	if mode(t, dir) != 0o700 {
		t.Fatalf("précédent en %04o", mode(t, dir))
	}
	for name, want := range map[string][]byte{previousCert: pemOf(old.leaf), previousChain: pemOf(old.chain...), previousKey: old.key} {
		p := filepath.Join(dir, name)
		if !bytes.Equal(readFile(t, p), want) || mode(t, p) != 0o600 {
			t.Errorf("%s : pas le jeu d'avant, ou en %04o", name, mode(t, p))
		}
	}
}

func TestDeployNotCopied(t *testing.T) {
	cases := map[string]func(z *fakeZimbra){
		"demande commerciale en attente": func(z *fakeZimbra) {
			s := z.newSet(testNames, testNow.AddDate(0, 0, 30))
			s.key = z.newSet(testNames, testNow.AddDate(0, 0, 30)).key
			z.putCommercial(s, 0o640, true)
		},
		"pas en service": func(z *fakeZimbra) {
			z.putCommercial(z.newSet(testNames, testNow.AddDate(0, 0, 30)), 0o640, false)
		},
		"échu": func(z *fakeZimbra) {
			z.putCommercial(z.newSet(testNames, testNow.Add(-time.Minute)), 0o640, true)
		},
		"sans chaîne": func(z *fakeZimbra) {
			z.putCommercial(z.newSet(testNames, testNow.AddDate(0, 0, 30)), 0o640, true)
			os.Remove(filepath.Join(z.commercial, commercialChain))
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			z := newFakeZimbra(t)
			setup(z)
			id, pub, _ := z.pending(testNames)
			resp, _ := serve(t, z.g, deployReq(id, z.leafFor(pub, testNames, nil), z.chain()))
			if !resp.OK || resp.Previous != "" {
				t.Fatalf("%+v", resp)
			}
			if entries, _ := os.ReadDir(filepath.Join(z.g.Store.Dir, previousDir)); len(entries) != 0 {
				t.Fatalf("%d précédents copiés", len(entries))
			}
		})
	}
}

func TestDeployRollback(t *testing.T) {
	t.Run("vers le jeu d'avant", func(t *testing.T) {
		z := newFakeZimbra(t)
		old := z.newSet(testNames, testNow.AddDate(0, 0, 30))
		z.putCommercial(old, 0o600, true)
		oldCrt := readFile(t, filepath.Join(z.commercial, commercialCert))
		id, pub, _ := z.pending(testNames)
		z.mark("echec", 1)
		resp, raw := serve(t, z.g, deployReq(id, z.leafFor(pub, testNames, nil), z.chain()))
		noKey(t, raw)
		want := Rollback{To: RollbackPrevious, Fingerprint: Fingerprint(old.leaf), OK: true}
		if resp.OK || resp.Rollback == nil || *resp.Rollback != want || !strings.Contains(resp.Error, "that was in service before is back") {
			t.Fatalf("%+v", resp)
		}
		got := z.calls()
		if len(got) != 2 || !strings.HasPrefix(got[0], "zmcertmgr deploycrt comm ") || !strings.HasPrefix(got[1], "zmcertmgr deploycrt comm ") {
			t.Fatalf("appels %q", got)
		}
		if !bytes.Equal(readFile(t, filepath.Join(z.base, "appel-2-cle")), old.key) ||
			!bytes.Equal(readFile(t, filepath.Join(z.base, "appel-2-cert")), pemOf(old.leaf)) {
			t.Fatal("le retour n'a pas redéployé le jeu d'avant avec sa clé")
		}
		keyPath := filepath.Join(z.commercial, commercialKey)
		if !bytes.Equal(readFile(t, keyPath), old.key) || mode(t, keyPath) != 0o600 {
			t.Fatal("commercial.key n'est pas revenu")
		}
		if !bytes.Equal(readFile(t, filepath.Join(z.commercial, commercialCert)), oldCrt) {
			t.Fatal("commercial.crt n'est pas revenu")
		}
		if _, err := os.Stat(filepath.Join(z.g.Store.Dir, pendingDir, id+".key")); err != nil {
			t.Fatal("la pending key a été effacée sur un échec")
		}
	})
	t.Run("vers l'auto-signé", func(t *testing.T) {
		z := newFakeZimbra(t)
		id, pub, _ := z.pending(testNames)
		z.mark("echec", 1)
		resp, _ := serve(t, z.g, deployReq(id, z.leafFor(pub, testNames, nil), z.chain()))
		want := Rollback{To: RollbackSelf, OK: true}
		if resp.OK || resp.Rollback == nil || *resp.Rollback != want || !strings.Contains(resp.Error, "self-signed certificate in place is back") {
			t.Fatalf("%+v", resp)
		}
		if got := z.calls(); len(got) != 2 || got[1] != "zmcertmgr deploycrt self" {
			t.Fatalf("appels %q", got)
		}
		gone(t, filepath.Join(z.commercial, commercialKey))
	})
	t.Run("demande commerciale gardée", func(t *testing.T) {
		z := newFakeZimbra(t)
		s := z.newSet(testNames, testNow.AddDate(0, 0, 30))
		waiting := z.newSet(testNames, testNow.AddDate(0, 0, 30)).key
		s.key = waiting
		z.putCommercial(s, 0o640, true)
		id, pub, _ := z.pending(testNames)
		z.mark("echec", 1)
		resp, _ := serve(t, z.g, deployReq(id, z.leafFor(pub, testNames, nil), z.chain()))
		if resp.OK || resp.Rollback == nil || resp.Rollback.To != RollbackSelf {
			t.Fatalf("%+v", resp)
		}
		if !bytes.Equal(readFile(t, filepath.Join(z.commercial, commercialKey)), waiting) {
			t.Fatal("la clé de la demande commerciale n'est pas revenue")
		}
	})
	t.Run("le retour échoue aussi", func(t *testing.T) {
		z := newFakeZimbra(t)
		id, pub, _ := z.pending(testNames)
		z.mark("echec", 1)
		z.mark("echec", 2)
		resp, _ := serve(t, z.g, deployReq(id, z.leafFor(pub, testNames, nil), z.chain()))
		if resp.OK || resp.Rollback == nil || resp.Rollback.OK || !strings.Contains(resp.Error, "failed too") || len(resp.Steps) != 2 {
			t.Fatalf("%+v", resp)
		}
	})
}

// TestDeployBound: a deploycrt that hangs is killed at the bound, with the child it started, and
// the going back runs after it.
func TestDeployBound(t *testing.T) {
	z := newFakeZimbra(t)
	z.g.bounds = map[string]time.Duration{GestureRequest: 10 * time.Second, GestureDeploy: 500 * time.Millisecond}
	id, pub, _ := z.pending(testNames)
	z.mark("pend", 1)
	start := time.Now()
	resp, _ := serve(t, z.g, deployReq(id, z.leafFor(pub, testNames, nil), z.chain()))
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("le geste a pris %v", took)
	}
	if resp.OK || len(resp.Steps) != 2 || !strings.Contains(resp.Steps[0].Output, "the gesture's time limit is exceeded") ||
		resp.Rollback == nil || !resp.Rollback.OK {
		t.Fatalf("%+v", resp)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(readFile(t, filepath.Join(z.base, "enfant")))))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			break
		}
		if i == 50 {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("l'enfant du deploycrt arrêté tourne encore")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestDeployRefusals(t *testing.T) {
	cases := []struct {
		name string
		req  func(z *fakeZimbra, id string, pub crypto.PublicKey) Request
		err  string
	}{
		{"id inconnu", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq(strings.Repeat("0", 32), z.leafFor(pub, testNames, nil), z.chain())
		}, "No key waits"},
		{"id illisible", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq("../"+id, z.leafFor(pub, testNames, nil), z.chain())
		}, "Unknown"},
		{"une autre clé", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq(id, z.newSet(testNames, testNow.AddDate(0, 0, 30)).leaf, z.chain())
		}, "does not carry this request's key"},
		{"un nom de plus", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq(id, z.leafFor(pub, append([]string{"mail.example.net"}, testNames...), nil), z.chain())
		}, "are not the request's"},
		{"un nom de moins", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq(id, z.leafFor(pub, testNames[:1], nil), z.chain())
		}, "are not the request's"},
		{"une adresse", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq(id, z.leafFor(pub, testNames, func(c *x509.Certificate) { c.IPAddresses = []net.IP{net.ParseIP("192.0.2.1")} }), z.chain())
		}, "names other than DNS names"},
		{"pas pour un serveur", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq(id, z.leafFor(pub, testNames, func(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth} }), z.chain())
		}, "serverAuth"},
		{"une autorité", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq(id, z.leafFor(pub, testNames, func(c *x509.Certificate) {
				c.BasicConstraintsValid, c.IsCA, c.KeyUsage = true, true, x509.KeyUsageCertSign
			}), z.chain())
		}, "an authority's"},
		{"échu", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq(id, z.leafFor(pub, testNames, func(c *x509.Certificate) { c.NotAfter = testNow.Add(-time.Minute) }), z.chain())
		}, "is not valid now"},
		{"sans racine", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq(id, z.leafFor(pub, testNames, nil), string(pemOf(z.inter.cert)))
		}, "does not end with a root"},
		{"dans le désordre", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq(id, z.leafFor(pub, testNames, nil), string(pemOf(z.root.cert, z.inter.cert)))
		}, "is not signed by"},
		{"chaîne vide", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			return deployReq(id, z.leafFor(pub, testNames, nil), "")
		}, "No certificate"},
		{"certificat avec sa chaîne", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			r := deployReq(id, z.leafFor(pub, testNames, nil), z.chain())
			r.Certificate += z.chain()
			return r
		}, "come alone"},
		{"une clé dans la chaîne", func(z *fakeZimbra, id string, pub crypto.PublicKey) Request {
			r := deployReq(id, z.leafFor(pub, testNames, nil), z.chain())
			r.Chain += "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"
			return r
		}, "Unreadable chain"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			z := newFakeZimbra(t)
			old := z.newSet(testNames, testNow.AddDate(0, 0, 30))
			z.putCommercial(old, 0o640, true)
			id, pub, _ := z.pending(testNames)
			resp, _ := serve(t, z.g, c.req(z, id, pub))
			if resp.OK || !strings.Contains(resp.Error, c.err) {
				t.Fatalf("%+v, attendu « %s »", resp, c.err)
			}
			if got := z.calls(); got != nil {
				t.Fatalf("appels %q avant le refus", got)
			}
			if !bytes.Equal(readFile(t, filepath.Join(z.commercial, commercialKey)), old.key) {
				t.Fatal("commercial.key a changé")
			}
			if _, err := os.Stat(filepath.Join(z.g.Store.Dir, pendingDir, id+".key")); err != nil {
				t.Fatal("la pending key a été effacée")
			}
		})
	}
}

func TestKeepTwo(t *testing.T) {
	z := newFakeZimbra(t)
	s := z.g.Store
	if err := s.check(); err != nil {
		t.Fatal(err)
	}
	sets := []*certSet{
		z.newSet(testNames, testNow.AddDate(0, 0, 30)),
		z.newSet(testNames, testNow.AddDate(0, 0, 30)),
		z.newSet(testNames, testNow.AddDate(0, 0, 30)),
	}
	for i, set := range sets {
		if err := s.keep(set, testNow.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	list := func() []string {
		l, err := s.listPrevious()
		if err != nil {
			t.Fatal(err)
		}
		var fps []string
		for _, p := range l {
			fps = append(fps, p.fp)
		}
		return fps
	}
	fp := func(i int) string { return Fingerprint(sets[i].leaf) }
	if got := list(); len(got) != 2 || got[0] != fp(2) || got[1] != fp(1) {
		t.Fatalf("gardés %q, attendu les deux derniers", got)
	}
	if err := s.keep(sets[1], testNow.Add(5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := list(); len(got) != 2 || got[0] != fp(1) || got[1] != fp(2) {
		t.Fatalf("gardés %q, attendu le jeu recopié en premier", got)
	}
	// The expired one and a copy a crash left behind go with the purge.
	tmp := filepath.Join(s.Dir, previousDir, "."+fp(0)+"."+strings.Repeat("a", 32))
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.purge(sets[2].leaf.NotAfter.Add(time.Minute), fp(1)); err != nil {
		t.Fatal(err)
	}
	if got := list(); len(got) != 0 {
		t.Fatalf("gardés %q après leur expiration", got)
	}
	gone(t, tmp)
}

func TestRevert(t *testing.T) {
	setup := func(t *testing.T, notAfter time.Time) (*fakeZimbra, *certSet, *certSet) {
		z := newFakeZimbra(t)
		if err := z.g.Store.check(); err != nil {
			t.Fatal(err)
		}
		prev := z.newSet(testNames, notAfter)
		if err := z.g.Store.keep(prev, testNow); err != nil {
			t.Fatal(err)
		}
		cur := z.newSet(testNames, testNow.AddDate(0, 0, 60))
		z.putCommercial(cur, 0o640, true)
		return z, prev, cur
	}
	t.Run("passe", func(t *testing.T) {
		z, prev, _ := setup(t, testNow.AddDate(0, 0, 8))
		resp, raw := serve(t, z.g, Request{Gesture: GestureRevert, Fingerprint: Fingerprint(prev.leaf)})
		noKey(t, raw)
		if !resp.OK || resp.Fingerprint != Fingerprint(prev.leaf) {
			t.Fatalf("%+v", resp)
		}
		if !bytes.Equal(readFile(t, filepath.Join(z.base, "appel-1-cle")), prev.key) ||
			!bytes.Equal(readFile(t, filepath.Join(z.base, "appel-1-cert")), pemOf(prev.leaf)) {
			t.Fatal("pas redéployé avec les fichiers du précédent")
		}
	})
	t.Run("à within 7 days", func(t *testing.T) {
		z, prev, _ := setup(t, testNow.AddDate(0, 0, 6))
		resp, _ := serve(t, z.g, Request{Gesture: GestureRevert, Fingerprint: Fingerprint(prev.leaf)})
		if resp.OK || !strings.Contains(resp.Error, "within 7 days") || z.calls() != nil {
			t.Fatalf("%+v", resp)
		}
	})
	t.Run("inconnu", func(t *testing.T) {
		z, _, _ := setup(t, testNow.AddDate(0, 0, 30))
		resp, _ := serve(t, z.g, Request{Gesture: GestureRevert, Fingerprint: strings.Repeat("a", 64)})
		if resp.OK || !strings.Contains(resp.Error, "No previous one") {
			t.Fatalf("%+v", resp)
		}
		resp, _ = serve(t, z.g, Request{Gesture: GestureRevert, Fingerprint: "../" + strings.Repeat("a", 61)})
		if resp.OK || !strings.Contains(resp.Error, "Unreadable fingerprint") || z.calls() != nil {
			t.Fatalf("%+v", resp)
		}
	})
	t.Run("échec, retour au jeu en service", func(t *testing.T) {
		z, prev, cur := setup(t, testNow.AddDate(0, 0, 30))
		z.mark("echec", 1)
		resp, _ := serve(t, z.g, Request{Gesture: GestureRevert, Fingerprint: Fingerprint(prev.leaf)})
		if resp.OK || resp.Rollback == nil || resp.Rollback.Fingerprint != Fingerprint(cur.leaf) || !resp.Rollback.OK {
			t.Fatalf("%+v", resp)
		}
		if !bytes.Equal(readFile(t, filepath.Join(z.commercial, commercialKey)), cur.key) {
			t.Fatal("commercial.key n'est pas revenu")
		}
	})
}

// TestRevertKeepsReplaced: revenir copies the set it replaces, as deployer does. The set in service
// is not shown as a previous one, and the set that goes back does not count in the two kept.
func TestRevertKeepsReplaced(t *testing.T) {
	// older, then prev, were replaced; cur is in service.
	setup := func(t *testing.T) (z *fakeZimbra, older, prev, cur *certSet) {
		z = newFakeZimbra(t)
		if err := z.g.Store.check(); err != nil {
			t.Fatal(err)
		}
		older = z.newSet(testNames, testNow.AddDate(0, 0, 50))
		prev = z.newSet(testNames, testNow.AddDate(0, 0, 40))
		if err := z.g.Store.keep(older, testNow.Add(-2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := z.g.Store.keep(prev, testNow.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		cur = z.newSet(testNames, testNow.AddDate(0, 0, 60))
		z.putCommercial(cur, 0o640, true)
		return z, older, prev, cur
	}
	// shown: what etat shows, the deployed certificate and the previous sets, the most recent first.
	shown := func(t *testing.T, z *fakeZimbra) (string, []string) {
		t.Helper()
		resp, _ := serve(t, z.g, Request{Gesture: GestureState})
		if !resp.OK || resp.State == nil || resp.State.Deployed == nil {
			t.Fatalf("etat : %+v", resp)
		}
		var fps []string
		for _, p := range resp.State.Previous {
			fps = append(fps, p.Fingerprint)
		}
		return resp.State.Deployed.Fingerprint, fps
	}
	t.Run("passe", func(t *testing.T) {
		z, older, prev, cur := setup(t)
		resp, raw := serve(t, z.g, Request{Gesture: GestureRevert, Fingerprint: Fingerprint(prev.leaf)})
		noKey(t, raw)
		if !resp.OK || resp.Fingerprint != Fingerprint(prev.leaf) || resp.Previous != Fingerprint(cur.leaf) {
			t.Fatalf("%+v", resp)
		}
		deployed, fps := shown(t, z)
		want := []string{Fingerprint(cur.leaf), Fingerprint(older.leaf)}
		if deployed != Fingerprint(prev.leaf) || !slices.Equal(fps, want) {
			t.Fatalf("déployé %.16s…, précédents %.16q ; attendu %.16q", deployed, fps, want)
		}
		dir := filepath.Join(z.g.Store.Dir, previousDir, Fingerprint(cur.leaf))
		for name, want := range map[string][]byte{previousCert: pemOf(cur.leaf), previousChain: pemOf(cur.chain...), previousKey: cur.key} {
			if p := filepath.Join(dir, name); !bytes.Equal(readFile(t, p), want) || mode(t, p) != 0o600 {
				t.Errorf("%s : pas le jeu remplacé, ou en %04o", name, mode(t, p))
			}
		}
	})
	t.Run("échec, retour au jeu en service", func(t *testing.T) {
		z, older, prev, cur := setup(t)
		z.mark("echec", 1)
		resp, _ := serve(t, z.g, Request{Gesture: GestureRevert, Fingerprint: Fingerprint(prev.leaf)})
		if resp.OK || resp.Rollback == nil || resp.Rollback.Fingerprint != Fingerprint(cur.leaf) || !resp.Rollback.OK {
			t.Fatalf("%+v", resp)
		}
		deployed, fps := shown(t, z)
		want := []string{Fingerprint(prev.leaf), Fingerprint(older.leaf)}
		if deployed != Fingerprint(cur.leaf) || !slices.Equal(fps, want) {
			t.Fatalf("déployé %.16s…, précédents %.16q ; attendu %.16q", deployed, fps, want)
		}
	})
	t.Run("déjà en service", func(t *testing.T) {
		z, _, _, cur := setup(t)
		if err := z.g.Store.keep(cur, testNow); err != nil {
			t.Fatal(err)
		}
		resp, _ := serve(t, z.g, Request{Gesture: GestureRevert, Fingerprint: Fingerprint(cur.leaf)})
		if resp.OK || !strings.Contains(resp.Error, "already the certificate in service") || z.calls() != nil {
			t.Fatalf("%+v", resp)
		}
	})
}

func TestState(t *testing.T) {
	z := newFakeZimbra(t)
	resp, _ := serve(t, z.g, Request{Gesture: GestureState})
	if !resp.OK || resp.State == nil || resp.State.Commercial != nil || resp.State.Deployed == nil ||
		resp.State.Deployed.Fingerprint != Fingerprint(z.self) {
		t.Fatalf("sans jeu commercial : %+v", resp.State)
	}
	cur := z.newSet(testNames, testNow.AddDate(0, 0, 30))
	z.putCommercial(cur, 0o640, true)
	if err := z.g.Store.check(); err != nil {
		t.Fatal(err)
	}
	prev := z.newSet(testNames, testNow.AddDate(0, 0, 40))
	if err := z.g.Store.keep(prev, testNow); err != nil {
		t.Fatal(err)
	}
	resp, raw := serve(t, z.g, Request{Gesture: GestureState})
	noKey(t, raw)
	c := resp.State.Commercial
	if c == nil || !c.KeyMatches || !c.InService || !c.Copyable || c.Fingerprint != Fingerprint(cur.leaf) ||
		resp.State.Deployed.Fingerprint != c.Fingerprint || len(resp.State.Previous) != 1 ||
		resp.State.Previous[0].Fingerprint != Fingerprint(prev.leaf) || !resp.State.Previous[0].NotAfter.Equal(prev.leaf.NotAfter) {
		t.Fatalf("en service : %+v", resp.State)
	}
	waiting := *cur
	waiting.key = z.newSet(testNames, testNow.AddDate(0, 0, 30)).key
	z.putCommercial(&waiting, 0o640, true)
	resp, _ = serve(t, z.g, Request{Gesture: GestureState})
	if c := resp.State.Commercial; c == nil || c.KeyMatches || c.Copyable || !strings.Contains(c.Reason, "commercial request") {
		t.Fatalf("demande en attente : %+v", resp.State.Commercial)
	}
	if got := z.calls(); got != nil {
		t.Fatalf("etat a lancé %q", got)
	}
}

// TestStateBound: the state of four certificates of MaxNames names of 253 characters stays under
// MaxResponse.
func TestStateBound(t *testing.T) {
	name := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 57) + ".org"
	names := make([]string, MaxNames)
	for i := range names {
		names[i] = name
	}
	info := CertInfo{Fingerprint: strings.Repeat("f", 64), Names: names, Issuer: strings.Repeat("é", 128)}
	resp := Response{OK: true, State: &State{
		Commercial: &CommercialInfo{CertInfo: info, Reason: strings.Repeat("r", 400)},
		Deployed:   &info,
		Previous:   []CertInfo{info, info},
	}}
	b, err := encode(resp, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > MaxResponse {
		t.Errorf("réponse de %d octets, borne %d", len(b), MaxResponse)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme"
)

// What parse gives build: every flag in its field, the server's name in lower case, and the
// system's files for the rule.
func TestParse(t *testing.T) {
	dir := t.TempDir()
	conf := writeConf(t, dir, noDirectory)
	journal := filepath.Join(dir, "journal.jsonl")
	var stderr strings.Builder
	o, ok := parse([]string{"-etat", dir, "-journal", journal, "-zimbra-nom", "Example.COM", "-zimbra-port", "7072",
		"-acme-conf", conf, "-ecoute", "unix:/essai/console.sock", "-defi", "unix:/essai/defi.sock",
		"-dns-racines", "127.0.0.1:8053, 127.0.0.2:8053", "-plages-publiques", "10.1.0.0/16, fd00::/8"}, &stderr)
	if !ok {
		t.Fatalf("refusé : %s", stderr.String())
	}
	roots := []netip.AddrPort{netip.MustParseAddrPort("127.0.0.1:8053"), netip.MustParseAddrPort("127.0.0.2:8053")}
	public := []netip.Prefix{netip.MustParsePrefix("10.1.0.0/16"), netip.MustParsePrefix("fd00::/8")}
	if o.listening != "unix:/essai/console.sock" || o.challenge != "unix:/essai/defi.sock" || o.dir != dir ||
		o.journalPath != journal || o.server != "example.com" || o.port != 7072 || o.roots == nil ||
		o.dirs.Production != "https://127.0.0.1:1/dir" || o.dirs.Staging != "https://127.0.0.1:1/dir" ||
		o.dnsRoots != "127.0.0.1:8053, 127.0.0.2:8053" || !slices.Equal(o.rootServers, roots) ||
		!slices.Equal(o.public, public) {
		t.Errorf("options : %+v", o)
	}
	if o.resolvConf != acme.ResolvConf || o.resolvedConf != acme.ResolvedConf {
		t.Errorf("fichiers du système : %q %q", o.resolvConf, o.resolvedConf)
	}
	if stderr.Len() != 0 {
		t.Errorf("sortie d'erreur : %s", stderr.String())
	}
}

// What build wires: one challenge server for the orders and defi.sock, the gestures, the ports
// read on the server's name, and the rule from the files it is given, in their order, with the
// roots given. The files are test files: nothing is read under the system's directories.
func TestBuild(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	resolv := write("resolv.conf", "nameserver 192.0.2.1\n")
	resolved := write("resolved.conf", "nameserver 198.51.100.1\n")
	loopback := write("loopback.conf", "nameserver 127.0.0.53\n")
	roots := []netip.AddrPort{netip.MustParseAddrPort("127.0.0.1:8053")}
	pool := x509.NewCertPool()
	dirs := acme.Directories{Production: "https://production.example/dir", Staging: "https://essai.example/dir"}
	o := options{dir: dir, server: "example.com", port: 7072, roots: pool, dirs: dirs, rootServers: roots,
		resolvConf: resolv, resolvedConf: resolved}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stopped error
	w := build(ctx, o, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), func(err error) { stopped = err })
	a := w.agent

	// The token an order puts in is what defi.sock serves.
	tok := strings.Repeat("a", 43)
	if !a.Challenges.Put(tok, "valeur-du-defi", []string{"example.com"}, time.Minute) {
		t.Fatal("jeton refusé")
	}
	r := httptest.NewRequest(http.MethodGet, acme.ChallengePrefix+tok, nil)
	r.Host = "example.com"
	rec := httptest.NewRecorder()
	w.challenge.Handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK || rec.Body.String() != "valeur-du-defi" {
		t.Errorf("defi.sock : %d %q", rec.Code, rec.Body.String())
	}
	if w.console.Handler == nil || w.console.ErrorLog == nil || w.challenge.ErrorLog == nil {
		t.Error("serveurs incomplets")
	}

	if a.Gestures == nil || a.Journal != nil || a.CA == nil || a.CA.Dirs != dirs || a.Store == nil || a.Store.Dir != dir {
		t.Errorf("agent : %+v", a)
	}
	if a.Rights == nil || a.Rights.Server != "example.com" || a.Rights.Port != 7072 || a.Rights.Roots != pool {
		t.Errorf("droits : %+v", a.Rights)
	}
	if a.Ports == nil || a.Ports.ServerName != "example.com" || a.Ports.Dial != nil {
		t.Errorf("ports : %+v", a.Ports)
	}
	if a.Base != ctx {
		t.Error("vie de l'agent : autre contexte")
	}
	if a.Stop == nil {
		t.Fatal("sans arrêt")
	}
	a.Stop(errors.New("staging"))
	if stopped == nil || stopped.Error() != "staging" {
		t.Errorf("arrêt : %v", stopped)
	}

	rule, err := a.Names()
	if err != nil {
		t.Fatal(err)
	}
	internal, ok := rule.Internal.(*acme.DNS)
	if !ok || !slices.Equal(internal.Servers, []netip.AddrPort{netip.MustParseAddrPort("192.0.2.1:53")}) {
		t.Errorf("vue interne : %+v", rule.Internal)
	}
	public, ok := rule.Public.(*acme.Iterative)
	if !ok || !slices.Equal(public.Roots, roots) || !public.RootsAnswer {
		t.Errorf("vue publique : %+v", rule.Public)
	}
	if rule.IsPublic != nil || public.IsPublic != nil {
		t.Error("sans -plages-publiques : un test d'adresse posé")
	}

	// The second file is read when the first has only the loopback.
	o.resolvConf = loopback
	if rule, err = build(ctx, o, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), nil).agent.Names(); err != nil {
		t.Fatal(err)
	}
	internal, ok = rule.Internal.(*acme.DNS)
	if !ok || !slices.Equal(internal.Servers, []netip.AddrPort{netip.MustParseAddrPort("198.51.100.1:53")}) || rule.Local {
		t.Errorf("vue interne, second fichier : %+v", rule)
	}

	// The ranges of -plages-publiques: public for the rule and for the public view, and no other
	// private address.
	o.public = []netip.Prefix{netip.MustParsePrefix("10.1.0.0/16")}
	if rule, err = build(ctx, o, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), nil).agent.Names(); err != nil {
		t.Fatal(err)
	}
	public, ok = rule.Public.(*acme.Iterative)
	if !ok || rule.IsPublic == nil || public.IsPublic == nil {
		t.Fatalf("plages sans effet : %+v", rule)
	}
	in, out := netip.MustParseAddr("10.1.2.3"), netip.MustParseAddr("10.2.0.1")
	if !rule.IsPublic(in) || !public.IsPublic(in) || rule.IsPublic(out) || public.IsPublic(out) {
		t.Errorf("plages : %v %v %v %v", rule.IsPublic(in), public.IsPublic(in), rule.IsPublic(out), public.IsPublic(out))
	}
}

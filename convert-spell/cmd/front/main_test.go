// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
)

func TestAuthorities(t *testing.T) {
	if pool, err := authorities(""); pool != nil || err != nil {
		t.Errorf("sans fichier : %v, %v", pool, err)
	}
	dir := t.TempDir()
	empty := filepath.Join(dir, "vide.pem")
	os.WriteFile(empty, []byte("pas un certificat\n"), 0o600)
	if _, err := authorities(empty); err == nil || !strings.Contains(err.Error(), "no PEM certificate") {
		t.Errorf("fichier sans certificat : %v", err)
	}
	if _, err := authorities(filepath.Join(dir, "absent.pem")); err == nil {
		t.Error("fichier absent accepté")
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	ca := filepath.Join(dir, "ca.pem")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600)
	pool, err := authorities(ca)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Certificate().Verify(x509.VerifyOptions{Roots: pool, DNSName: "127.0.0.1"}); err != nil {
		t.Errorf("l'autorité du fichier ne compte pas : %v", err)
	}
	// The system's authorities stay: Zimbra's certificate may come from a public one.
	want, err := x509.SystemCertPool()
	if err != nil {
		t.Skip(err)
	}
	want.AddCert(srv.Certificate())
	if !pool.Equal(want) {
		t.Error("les autorités du système sont perdues")
	}
}

func probe(status int, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz/zimbra" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	})
}

func TestHealth(t *testing.T) {
	ok := httptest.NewServer(probe(http.StatusOK, "ok\n"))
	defer ok.Close()
	if err := health(strings.TrimPrefix(ok.URL, "http://"), time.Second); err != nil {
		t.Errorf("front sain : %v", err)
	}
	ko := httptest.NewServer(probe(http.StatusServiceUnavailable, "connexion refusée par le pare-feu de l'unité\n"))
	defer ko.Close()
	if err := health(strings.TrimPrefix(ko.URL, "http://"), time.Second); err == nil || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "pare-feu de l'unité") {
		t.Errorf("Zimbra ne répond pas au front : %v", err)
	}

	// A socket's path must stay short (104 bytes on macOS): not under the test's temporary folder.
	dir, err := os.MkdirTemp("/tmp", "sante")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "front.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	unix := &http.Server{Handler: probe(http.StatusOK, "ok\n")}
	go unix.Serve(ln)
	defer unix.Close()
	if err := health("unix:"+sock, time.Second); err != nil {
		t.Errorf("par le socket : %v", err)
	}
	if err := health("unix:"+filepath.Join(dir, "absent.sock"), time.Second); err == nil {
		t.Error("socket absent : sain")
	}
}

// The key file is made once, never over another: that would log everyone out.
func TestCreateKeyFile(t *testing.T) {
	name := filepath.Join(t.TempDir(), "session.key")
	if err := createKeyFile(name); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(name)
	keys, err := httpsec.ReadKeys(data)
	if err != nil || len(keys) != 1 {
		t.Fatalf("%q : %v", data, err)
	}
	if info, _ := os.Stat(name); info.Mode().Perm()&0o007 != 0 {
		t.Errorf("droits %v", info.Mode())
	}
	if err := createKeyFile(name); err == nil {
		t.Error("fichier existant remplacé")
	}
	if again, _ := os.ReadFile(name); string(again) != string(data) {
		t.Error("fichier existant modifié")
	}
}

// main, as systemd starts it: -office-dial is refused without -office, and when it names a host
// instead of an address; -zimbra-ca is read with -demo too; -passerelle wants an absolute path. The
// test runs main in a child process, which exits in 2.
func TestMainOfficeDial(t *testing.T) {
	if args, ok := os.LookupEnv("FRONT_MAIN_ARGS"); ok {
		os.Args = append([]string{"fluid-ng-front"}, strings.Split(args, "\x1f")...)
		main()
		return
	}
	dir := t.TempDir()
	secret, key := filepath.Join(dir, "office.secret"), filepath.Join(dir, "office.key")
	if err := os.WriteFile(secret, []byte(strings.Repeat("ab", 24)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := createKeyFile(key); err != nil {
		t.Fatal(err)
	}
	office := []string{"-office", "https://mail.exemple.fr/ds", "-office-front", "https://mail.exemple.fr/ng", "-office-secret", secret, "-office-key", key}
	for _, c := range []struct {
		args []string
		said string
	}{
		{[]string{"-demo", "-office-dial", "127.0.0.1:443"}, "-office-dial err=\"without -office"},
		{append(append([]string{"-demo"}, office...), "-office-dial", "mail.exemple.fr:443"), "-office-dial err=\"\\\"mail.exemple.fr:443\\\": an IP address and its port"},
		// -zimbra-ca is read with -demo too: its client is Document Server's.
		{[]string{"-demo", "-zimbra-ca", filepath.Join(dir, "absente.pem")}, "-zimbra-ca err="},
		{[]string{"-demo", "-gateway", "front.sock"}, "-gateway err=\"an absolute path expected\""},
	} {
		// Never the default port: a front that would start listens anywhere free, and is stopped.
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMainOfficeDial$")
		c.args = append([]string{"-listen", "127.0.0.1:0"}, c.args...)
		cmd.Env = append(os.Environ(), "FRONT_MAIN_ARGS="+strings.Join(c.args, "\x1f"))
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		cancel()
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(string(out), c.said) {
			t.Errorf("%q : %v\n%s", c.args, err, out)
		}
	}
}

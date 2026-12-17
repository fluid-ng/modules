// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testCert: a self-signed certificate for mail.example.org, and its fingerprint.
func testCert(t *testing.T, serial int64) (tls.Certificate, string) {
	t.Helper()
	return testCertUntil(t, serial, time.Now().Add(time.Hour))
}

// testCertUntil: the same, ending at end.
func testCertUntil(t *testing.T, serial int64, end time.Time) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: "mail.example.org"},
		DNSNames:     []string{"mail.example.org"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     end,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, hex.EncodeToString(sum[:])
}

// server is what answers on one address: it speaks its protocol on the server's end of a pipe.
type server func(c net.Conn)

// fakePorts: the addresses that answer, and the count of dials.
type fakePorts struct {
	servers map[netip.AddrPort]server
	dials   atomic.Int32
}

func (n *fakePorts) dial(_ context.Context, ap netip.AddrPort) (net.Conn, error) {
	n.dials.Add(1)
	s, ok := n.servers[ap]
	if !ok {
		return nil, errors.New("connection refused")
	}
	client, srv := net.Pipe()
	go func() {
		defer srv.Close()
		s(srv)
	}()
	return client, nil
}

func hp(s string) netip.AddrPort { return netip.MustParseAddrPort(s) }

// script: lines sent and lines expected before TLS; "<" reads a line that must start with the
// rest, anything else is written as is. tls, when set, is served after.
func script(t *testing.T, cert *tls.Certificate, steps ...string) server {
	return func(c net.Conn) {
		r := bufio.NewReader(c)
		for _, s := range steps {
			if want, ok := strings.CutPrefix(s, "<"); ok {
				l, err := r.ReadString('\n')
				if err != nil || !strings.HasPrefix(l, want) {
					return
				}
				continue
			}
			if _, err := io.WriteString(c, s); err != nil {
				return
			}
		}
		if cert != nil {
			_ = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{*cert}}).Handshake()
		}
	}
}

// ldapServer reads StartTLS, writes answer, then serves cert.
func ldapServer(cert *tls.Certificate, answer []byte) server {
	return func(c net.Conn) {
		b := make([]byte, len(startTLSRequest))
		if _, err := io.ReadFull(c, b); err != nil || string(b) != string(startTLSRequest) {
			return
		}
		if _, err := c.Write(answer); err != nil {
			return
		}
		if cert != nil {
			_ = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{*cert}}).Handshake()
		}
	}
}

var (
	ldapOK      = []byte{0x30, 0x0c, 0x02, 0x01, 0x01, 0x78, 0x07, 0x0a, 0x01, 0x00, 0x04, 0x00, 0x04, 0x00}
	ldapRefused = []byte{0x30, 0x0c, 0x02, 0x01, 0x01, 0x78, 0x07, 0x0a, 0x01, 0x02, 0x04, 0x00, 0x04, 0x00}
	ldapOther   = []byte{0x30, 0x0c, 0x02, 0x01, 0x02, 0x78, 0x07, 0x0a, 0x01, 0x00, 0x04, 0x00, 0x04, 0x00}
	ldapBadTag  = []byte{0x31, 0x0c, 0x02, 0x01, 0x01, 0x78, 0x07, 0x0a, 0x01, 0x00, 0x04, 0x00, 0x04, 0x00}
	ldapHuge    = []byte{0x30, 0x82, 0xff, 0xff}
)

func prober(n *fakePorts, local ...string) *Prober {
	p := &Prober{ServerName: "mail.example.org", Dial: n.dial, Timeout: 2 * time.Second}
	for _, a := range local {
		p.Local = append(p.Local, netip.MustParseAddr(a))
	}
	return p
}

func TestProbe(t *testing.T) {
	a, fa := testCert(t, 1)
	smtpOK := []string{"220-mail.example.org\r\n220 ESMTP\r\n", "<EHLO mail.example.org", "250-mail.example.org\r\n250-PIPELINING\r\n250 STARTTLS\r\n", "<STARTTLS", "220 2.0.0 Ready\r\n"}
	cases := []struct {
		name   string
		port   Port
		local  []string
		at     string
		server server
		err    string
	}{
		{"direct", Port{443, Direct}, nil, "127.0.0.1:443", script(t, &a), ""},
		{"smtp", Port{25, SMTP}, nil, "127.0.0.1:25", script(t, &a, smtpOK...), ""},
		{"smtp sans STARTTLS", Port{587, SMTP}, nil, "127.0.0.1:587",
			script(t, &a, "220 ESMTP\r\n", "<EHLO", "250-mail.example.org\r\n250 PIPELINING\r\n"), "is not offered"},
		{"smtp STARTTLS refusé", Port{25, SMTP}, nil, "127.0.0.1:25",
			script(t, &a, "220 ESMTP\r\n", "<EHLO", "250 STARTTLS\r\n", "<STARTTLS", "454 4.7.0 TLS not available\r\n"), "unexpected response"},
		{"smtp accueil 554", Port{25, SMTP}, nil, "127.0.0.1:25", script(t, nil, "554 non\r\n"), "220 expected"},
		{"imap", Port{143, IMAP}, nil, "127.0.0.1:143",
			script(t, &a, "* OK IMAP4rev1 prêt\r\n", "<a1 STARTTLS", "* CAPABILITY IMAP4rev1\r\n", "a1 OK Begin TLS\r\n"), ""},
		{"imap refusé", Port{7143, IMAP}, nil, "127.0.0.1:7143",
			script(t, &a, "* OK prêt\r\n", "<a1 STARTTLS", "a1 NO non\r\n"), "STARTTLS refused"},
		{"pop3", Port{110, POP3}, nil, "127.0.0.1:110", script(t, &a, "+OK POP3\r\n", "<STLS", "+OK Begin TLS\r\n"), ""},
		{"pop3 refusé", Port{7110, POP3}, nil, "127.0.0.1:7110", script(t, &a, "+OK POP3\r\n", "<STLS", "-ERR non\r\n"), "STLS refused"},
		{"pop3 parle avant TLS", Port{110, POP3}, nil, "127.0.0.1:110", script(t, &a, "+OK POP3\r\n", "<STLS", "+OK Begin TLS\r\nreste"), "before TLS"},
		{"line too long", Port{143, IMAP}, nil, "127.0.0.1:143", script(t, nil, "* OK "+strings.Repeat("x", 2000)+"\r\n"), "too long"},
		{"ldap, seconde adresse", Port{389, LDAP}, []string{"127.0.0.1", "192.0.2.10"}, "192.0.2.10:389", ldapServer(&a, ldapOK), ""},
		{"ldap refusé", Port{389, LDAP}, []string{"192.0.2.10"}, "192.0.2.10:389", ldapServer(&a, ldapRefused), "code 2"},
		{"ldap autre message", Port{389, LDAP}, []string{"192.0.2.10"}, "192.0.2.10:389", ldapServer(&a, ldapOther), "another message"},
		{"ldap mauvais élément", Port{389, LDAP}, []string{"192.0.2.10"}, "192.0.2.10:389", ldapServer(&a, ldapBadTag), "0x30 expected"},
		{"ldap trop long", Port{389, LDAP}, []string{"192.0.2.10"}, "192.0.2.10:389", ldapServer(&a, ldapHuge), "at most"},
		{"ldap sans adresse", Port{389, LDAP}, nil, "192.0.2.10:389", ldapServer(&a, ldapOK), "no address"},
		{"ldaps", Port{636, Direct}, []string{"192.0.2.10"}, "192.0.2.10:636", script(t, &a), ""},
		{"rien n'écoute", Port{993, Direct}, nil, "127.0.0.1:9", script(t, &a), "cannot connect"},
		{"pas de TLS", Port{995, Direct}, nil, "127.0.0.1:995", script(t, nil, "bonjour\r\n"), "TLS"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := &fakePorts{servers: map[netip.AddrPort]server{hp(c.at): c.server}}
			got := prober(n, c.local...).Probe(context.Background(), []Port{c.port})
			if len(got) != 1 || got[0].Port != c.port.Port {
				t.Fatalf("%+v", got)
			}
			s := got[0]
			if c.err == "" {
				if !s.Answered() || s.Fingerprint != fa {
					t.Fatalf("%+v", s)
				}
				return
			}
			if s.Answered() || !strings.Contains(s.Error, c.err) {
				t.Fatalf("%+v, attendu %q", s, c.err)
			}
		})
	}
}

// TestProbeDestinations: 127.0.0.1 only, and LDAP only at an address of the machine; nothing else
// is dialled.
func TestProbeDestinations(t *testing.T) {
	n := &fakePorts{servers: map[netip.AddrPort]server{}}
	p := prober(n, "192.0.2.10")
	refused := []netip.AddrPort{hp("192.0.2.10:443"), hp("192.0.2.11:389"), hp("127.0.0.2:443"), hp("[::1]:443"),
		hp("127.0.0.1:389"), hp("198.51.100.1:636")}
	for _, a := range refused {
		if p.allowed(a) {
			t.Errorf("%s permis", a)
		}
		if _, err := p.dial(context.Background(), a); !errors.Is(err, ErrDestination) {
			t.Errorf("%s : %v", a, err)
		}
	}
	for _, a := range []netip.AddrPort{hp("127.0.0.1:443"), hp("192.0.2.10:389"), hp("192.0.2.10:636"), hp("[::ffff:127.0.0.1]:25")} {
		if !p.allowed(a) {
			t.Errorf("%s refusé", a)
		}
	}
	if d := n.dials.Load(); d != 0 {
		t.Errorf("%d connexions", d)
	}
}

// certEnd is the end of c's leaf, as a port that serves it gives it.
func certEnd(t *testing.T, c tls.Certificate) time.Time {
	t.Helper()
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return leaf.NotAfter.UTC()
}

// TestCheck: the stale ports, and the ports that did not answer before the gesture; each port
// read gives the end of what it serves.
func TestCheck(t *testing.T) {
	a, fa := testCert(t, 1)
	b, fb := testCert(t, 2)
	n := &fakePorts{servers: map[netip.AddrPort]server{
		hp("127.0.0.1:443"):  script(t, &b),
		hp("127.0.0.1:9071"): script(t, &a),
		hp("127.0.0.1:993"):  script(t, &a),
	}}
	p := prober(n)
	ports := []Port{{443, Direct}, {9071, Direct}, {993, Direct}, {995, Direct}}
	before := []Served{{Port: 443, Fingerprint: fb}, {Port: 9071, Fingerprint: fb}, {Port: 993, Error: "rien"}}
	got := p.Check(context.Background(), ports, fa, before)
	ea, eb := certEnd(t, a), certEnd(t, b)
	want := []Checked{
		{Served: Served{Port: 443, Fingerprint: fb, NotAfter: eb}},
		{Served: Served{Port: 9071, Fingerprint: fa, NotAfter: ea}, OK: true},
		{Served: Served{Port: 993, Fingerprint: fa, NotAfter: ea}, OK: true, Skipped: true},
		{Served: Served{Port: 995}},
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		g := got[i]
		g.Error = ""
		if g != want[i] {
			t.Errorf("port %d : %+v, attendu %+v", want[i].Port, got[i], want[i])
		}
	}
	if got[3].Error == "" {
		t.Error("995 : aucune erreur")
	}
	// 443 sert l'ancien ; 995 n'a pas été lu avant : il compte.
	if s := Stale(got); !slices.Equal(s, []int{443, 995}) {
		t.Errorf("Stale %v", s)
	}
	if s := Stale(p.Check(context.Background(), ports[:1], fa, nil)); !slices.Equal(s, []int{443}) {
		t.Errorf("sans relevé d'avant : %v", s)
	}
}

// TestProbeTimeout: a server that never speaks holds the probe no longer than its bound.
func TestProbeTimeout(t *testing.T) {
	n := &fakePorts{servers: map[netip.AddrPort]server{hp("127.0.0.1:143"): func(c net.Conn) { _, _ = io.Copy(io.Discard, c) }}}
	p := prober(n)
	p.Timeout = 300 * time.Millisecond
	start := time.Now()
	got := p.Probe(context.Background(), []Port{{143, IMAP}})
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("rendu en %v", d)
	}
	if got[0].Answered() || got[0].Error == "" {
		t.Fatalf("%+v", got[0])
	}
}

func TestLocalAddrs(t *testing.T) {
	addrs, err := LocalAddrs()
	if err != nil {
		t.Fatal(err)
	}
	seenOther := false
	for _, a := range addrs {
		if a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
			t.Errorf("%s gardée", a)
		}
		if !a.IsLoopback() {
			seenOther = true
		} else if seenOther {
			t.Errorf("boucle locale %s après une autre adresse", a)
		}
	}
}

func TestStartTLSRequest(t *testing.T) {
	want := "301d02010177188016" + hex.EncodeToString([]byte("1.3.6.1.4.1.1466.20037"))
	if got := hex.EncodeToString(startTLSRequest); got != want {
		t.Errorf("%s", got)
	}
}

// TestPortLists: the ports of each gesture, as § 6.11 gives them, and none in both lists.
func TestPortLists(t *testing.T) {
	want := map[string][]Port{
		"recharger": {{443, Direct}, {9071, Direct}, {993, Direct}, {995, Direct}, {465, Direct},
			{143, IMAP}, {110, POP3}, {25, SMTP}, {587, SMTP}},
		"redemarrer": {{389, LDAP}, {636, Direct}, {7071, Direct}, {7073, Direct}, {8443, Direct}, {7993, Direct},
			{7995, Direct}, {7143, IMAP}, {7110, POP3}},
	}
	got := map[string][]Port{"recharger": AfterReload, "redemarrer": AfterRestart}
	seen := map[int]string{}
	for gesture, ports := range got {
		if !slices.Equal(ports, want[gesture]) {
			t.Errorf("%s : %v, attendu %v", gesture, ports, want[gesture])
		}
		for _, p := range ports {
			if other, ok := seen[p.Port]; ok {
				t.Errorf("%d dans %s et dans %s", p.Port, other, gesture)
			}
			seen[p.Port] = gesture
		}
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorder answers HTTP for a fake address and keeps what it saw: the Host of each request, and
// the name sent in SNI.
type recorder struct {
	mu    sync.Mutex
	hosts []string
	sni   []string
}

func (rec *recorder) saw() (hosts, sni []string) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return slices.Clone(rec.hosts), slices.Clone(rec.sni)
}

// httpServer answers one request with h, over TLS when cert is set.
func (rec *recorder) httpServer(cert *tls.Certificate, h http.HandlerFunc) server {
	return func(c net.Conn) {
		if cert != nil {
			tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{*cert},
				GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
					rec.mu.Lock()
					rec.sni = append(rec.sni, hello.ServerName)
					rec.mu.Unlock()
					return nil, nil
				}})
			if tc.Handshake() != nil {
				return
			}
			c = tc
		}
		req, err := http.ReadRequest(bufio.NewReader(c))
		if err != nil {
			return
		}
		rec.mu.Lock()
		rec.hosts = append(rec.hosts, req.Host)
		rec.mu.Unlock()
		w := &answer{header: http.Header{}, code: http.StatusOK}
		h(w, req)
		fmt.Fprintf(c, "HTTP/1.1 %d %s\r\n", w.code, http.StatusText(w.code))
		w.header.Set("Content-Length", fmt.Sprint(w.body.Len()))
		w.header.Set("Connection", "close")
		_ = w.header.Write(c)
		fmt.Fprint(c, "\r\n")
		_, _ = c.Write(w.body.Bytes())
	}
}

// answer is a ResponseWriter that keeps the answer, for the fake servers.
type answer struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (a *answer) Header() http.Header         { return a.header }
func (a *answer) WriteHeader(code int)        { a.code = code }
func (a *answer) Write(b []byte) (int, error) { return a.body.Write(b) }

// redirect answers as the proxy does in its redirect (query "") and mixed modes, or to target
// when it is set.
func redirect(query, target string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		loc := target
		if loc == "" {
			loc = "https://" + r.Host + r.URL.Path + query
		}
		w.Header().Set("Location", loc)
		w.WriteHeader(http.StatusFound)
	}
}

func status(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

const probed = "mail.example.org"

func TestRouteLocal(t *testing.T) {
	cert, _ := testCert(t, 1)
	cases := []struct {
		name       string
		on80       func(ch *Challenges) http.HandlerFunc
		on443      func(ch *Challenges) http.HandlerFunc
		ok         bool
		redirected bool
		dials      int32
		err        string
	}{
		{"mode http", serve, nil, true, false, 1, ""},
		{"mode redirect", fixed(redirect("", "")), serve, true, true, 2, ""},
		{"mode mixed", fixed(redirect("?zminitmode=http", "")), serve, true, true, 2, ""},
		{"vers 443 nommé", fixed(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://"+r.Host+":443"+r.URL.Path)
			w.WriteHeader(http.StatusMovedPermanently)
		}), serve, true, true, 2, ""},
		{"vers un autre nom", fixed(redirect("", "https://autre.example.org/")), serve, false, false, 1, "a redirection to"},
		{"vers http", fixed(redirect("", "http://mail.example.org/")), serve, false, false, 1, "a redirection to"},
		{"vers http, même chemin", fixed(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "http://"+r.Host+r.URL.Path)
			w.WriteHeader(http.StatusFound)
		}), serve, false, false, 1, "a redirection to"},
		{"avec un identifiant", fixed(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://moi@"+r.Host+r.URL.Path)
			w.WriteHeader(http.StatusFound)
		}), serve, false, false, 1, "a redirection to"},
		{"avec un fragment", fixed(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://"+r.Host+r.URL.Path+"#x")
			w.WriteHeader(http.StatusFound)
		}), serve, false, false, 1, "a redirection to"},
		{"vers un autre chemin", fixed(redirect("", "https://mail.example.org/")), serve, false, false, 1, "a redirection to"},
		{"vers 8443", fixed(redirect("", "https://mail.example.org:8443/")), serve, false, false, 1, "a redirection to"},
		{"relative", fixed(redirect("", "/ailleurs")), serve, false, false, 1, "a redirection to"},
		{"seconde redirection", fixed(redirect("", "")), fixed(redirect("", "")), false, true, 2, "a second redirection"},
		{"la route manque", fixed(status(http.StatusNotFound, "")), nil, false, false, 1, "404, the route does not lead"},
		{"le socket manque", fixed(status(http.StatusBadGateway, "")), nil, false, false, 1, "the route answered 502"},
		{"un autre répond", fixed(status(http.StatusOK, "bonjour")), nil, false, false, 1, "without the probe's value"},
		{"trop long", fixed(status(http.StatusOK, strings.Repeat("a", 2048))), nil, false, false, 1, "more than 1024 bytes"},
		{"rien sur 80", nil, nil, false, false, 1, "connection refused"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ch := NewChallenges()
			rec := &recorder{}
			n := &fakePorts{servers: map[netip.AddrPort]server{}}
			if c.on80 != nil {
				n.servers[hp("127.0.0.1:80")] = rec.httpServer(nil, c.on80(ch))
			}
			if c.on443 != nil {
				n.servers[hp("127.0.0.1:443")] = rec.httpServer(&cert, c.on443(ch))
			}
			r := &Route{Challenges: ch, Dial: n.dial, Timeout: 2 * time.Second}
			got := r.Local(context.Background(), probed)
			if got.OK != c.ok || got.Redirected != c.redirected || !strings.Contains(got.Error, c.err) {
				t.Fatalf("%+v ; attendu ok=%v redirige=%v erreur « %s »", got, c.ok, c.redirected, c.err)
			}
			if got.Addr != "127.0.0.1" {
				t.Errorf("adresse %q", got.Addr)
			}
			if d := n.dials.Load(); d != c.dials {
				t.Errorf("%d connexions, attendu %d", d, c.dials)
			}
			hosts, sni := rec.saw()
			for _, h := range hosts {
				if h != probed {
					t.Errorf("Host %q", h)
				}
			}
			for _, s := range sni {
				if s != probed {
					t.Errorf("SNI %q", s)
				}
			}
			if c.redirected && len(sni) == 0 {
				t.Error("443 joint sans TLS")
			}
			if len(ch.tokens) != 0 {
				t.Errorf("sonde encore servie : %d jetons", len(ch.tokens))
			}
		})
	}
}

// serve: the agent's own challenge server.
func serve(ch *Challenges) http.HandlerFunc { return ch.ServeHTTP }

func fixed(h http.HandlerFunc) func(*Challenges) http.HandlerFunc {
	return func(*Challenges) http.HandlerFunc { return h }
}

func TestRoutePublic(t *testing.T) {
	ours := []netip.Addr{netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("2001:db8::10")}
	cases := []struct {
		name  string
		addrs []string
		up    map[string]func(*Challenges) http.HandlerFunc
		ok    bool
		addr  string
		dials int32
		err   string
	}{
		{"une adresse du serveur", []string{"192.0.2.10"}, map[string]func(*Challenges) http.HandlerFunc{"192.0.2.10:80": serve},
			true, "192.0.2.10", 1, ""},
		{"une adresse hors du serveur, écartée", []string{"198.51.100.1", "192.0.2.10"},
			map[string]func(*Challenges) http.HandlerFunc{"198.51.100.1:80": serve, "192.0.2.10:80": serve}, true, "192.0.2.10", 1, ""},
		{"aucune du serveur", []string{"198.51.100.1"}, map[string]func(*Challenges) http.HandlerFunc{"198.51.100.1:80": serve},
			false, "", 0, "no address of the name"},
		{"la première muette, la seconde répond", []string{"2001:db8::10", "192.0.2.10"},
			map[string]func(*Challenges) http.HandlerFunc{"192.0.2.10:80": serve}, true, "192.0.2.10", 2, ""},
		{"la première répond mal, la seconde n'est pas jointe", []string{"192.0.2.10", "2001:db8::10"},
			map[string]func(*Challenges) http.HandlerFunc{"192.0.2.10:80": fixed(status(http.StatusNotFound, "")), "[2001:db8::10]:80": serve},
			false, "192.0.2.10", 1, "404"},
		{"redirigée, à la même adresse", []string{"2001:db8::10"},
			map[string]func(*Challenges) http.HandlerFunc{"[2001:db8::10]:80": fixed(redirect("", "")), "[2001:db8::10]:443": serve},
			true, "2001:db8::10", 2, ""},
		{"aucune", nil, nil, false, "", 0, "no address of the name"},
	}
	cert, _ := testCert(t, 2)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ch := NewChallenges()
			rec := &recorder{}
			n := &fakePorts{servers: map[netip.AddrPort]server{}}
			for ap, h := range c.up {
				var tc *tls.Certificate
				if strings.HasSuffix(ap, ":443") {
					tc = &cert
				}
				n.servers[hp(ap)] = rec.httpServer(tc, h(ch))
			}
			var addrs []netip.Addr
			for _, a := range c.addrs {
				addrs = append(addrs, netip.MustParseAddr(a))
			}
			r := &Route{Challenges: ch, Server: ours, Dial: n.dial, Timeout: 2 * time.Second}
			got := r.Public(context.Background(), probed, addrs)
			if got.OK != c.ok || got.Addr != c.addr || !strings.Contains(got.Error, c.err) {
				t.Fatalf("%+v ; attendu ok=%v adresse %q erreur « %s »", got, c.ok, c.addr, c.err)
			}
			if d := n.dials.Load(); d != c.dials {
				t.Errorf("%d connexions, attendu %d", d, c.dials)
			}
			if len(ch.tokens) != 0 {
				t.Errorf("sonde encore servie : %d jetons", len(ch.tokens))
			}
		})
	}
}

// The destinations are checked before any dial. The dial is a stub that fails the test: even with
// the check broken, nothing reaches the network.
func TestRouteDestinations(t *testing.T) {
	r := &Route{Challenges: NewChallenges(), Server: []netip.Addr{netip.MustParseAddr("192.0.2.10"),
		netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("fe80::1")}}
	r.Dial = func(_ context.Context, ap netip.AddrPort) (net.Conn, error) {
		t.Errorf("%s joint", ap)
		return nil, errors.New("joint")
	}
	ctx := context.Background()
	for _, ap := range []string{"192.0.2.10:80", "127.0.0.1:22", "127.0.0.1:8080", "[::1]:80", "127.0.0.2:80"} {
		if _, err := r.dial(ctx, hp(ap), allowedLocal); !errors.Is(err, ErrDestination) {
			t.Errorf("locale %s : %v", ap, err)
		}
	}
	for _, ap := range []string{"192.0.2.10:8080", "192.0.2.11:80", "127.0.0.1:80", "169.254.169.254:80", "[fe80::1]:443"} {
		if _, err := r.dial(ctx, hp(ap), r.allowedPublic); !errors.Is(err, ErrDestination) {
			t.Errorf("publique %s : %v", ap, err)
		}
	}
	for _, ap := range []string{"127.0.0.1:80", "127.0.0.1:443", "[::ffff:127.0.0.1]:80"} {
		if !allowedLocal(hp(ap)) {
			t.Errorf("locale %s refusée", ap)
		}
	}
	for _, ap := range []string{"192.0.2.10:80", "192.0.2.10:443"} {
		if !r.allowedPublic(hp(ap)) {
			t.Errorf("publique %s refusée", ap)
		}
	}
}

type failingRand struct{}

func (failingRand) Read([]byte) (int, error) { return 0, errors.New("plus d'entropie") }

func TestRouteRefusals(t *testing.T) {
	n := &fakePorts{servers: map[netip.AddrPort]server{}}
	ch := NewChallenges()
	r := &Route{Challenges: ch, Dial: n.dial, Rand: failingRand{}}
	if got := r.Local(context.Background(), probed); got.OK || !strings.Contains(got.Error, "plus d'entropie") {
		t.Errorf("aléa en panne : %+v", got)
	}
	r.Rand = nil
	if got := r.Local(context.Background(), "Mail.Example.org"); got.OK || !strings.Contains(got.Error, "is not a lowercase DNS name") {
		t.Errorf("nom en majuscules : %+v", got)
	}
	for i := range maxChallenges {
		if !ch.Put(fmt.Sprintf("jeton-de-la-commande-%04d", i), "v", []string{probed}, time.Minute) {
			t.Fatal(i)
		}
	}
	if got := r.Local(context.Background(), probed); got.OK || !strings.Contains(got.Error, "too many challenges") {
		t.Errorf("défis pleins : %+v", got)
	}
	if d := n.dials.Load(); d != 0 {
		t.Errorf("%d connexions", d)
	}
}

func TestRouteAll(t *testing.T) {
	ch := NewChallenges()
	rec := &recorder{}
	n := &fakePorts{servers: map[netip.AddrPort]server{
		hp("127.0.0.1:80"):  rec.httpServer(nil, ch.ServeHTTP),
		hp("192.0.2.10:80"): rec.httpServer(nil, ch.ServeHTTP),
	}}
	a := netip.MustParseAddr("192.0.2.10")
	other := netip.MustParseAddr("198.51.100.1")
	names := []Name{
		{Name: probed, Public: Seen{Asked: true, Addrs: []netip.Addr{a}}},
		// The public view did not answer: the internal one is aimed at.
		{Name: "autodiscover.example.org", Public: Seen{Asked: true, Err: errors.New("muette")},
			Internal: Seen{Asked: true, Addrs: []netip.Addr{a}}},
		// The public view answered: it is aimed at, even when the internal one differs.
		{Name: "webmail.example.org", Public: Seen{Asked: true, Addrs: []netip.Addr{other}},
			Internal: Seen{Asked: true, Addrs: []netip.Addr{a}}},
	}
	r := &Route{Challenges: ch, Server: []netip.Addr{a}, Dial: n.dial, Timeout: 2 * time.Second}
	got := r.All(context.Background(), names)
	if len(got) != 3 || got[0].Name != probed || got[1].Name != "autodiscover.example.org" || got[2].Name != "webmail.example.org" {
		t.Fatalf("%+v", got)
	}
	for i, g := range got {
		if !g.Local.OK {
			t.Errorf("%d locale : %+v", i, g.Local)
		}
	}
	if !got[0].Public.OK || !got[1].Public.OK {
		t.Errorf("publiques : %+v %+v", got[0].Public, got[1].Public)
	}
	if got[2].Public.OK || !strings.Contains(got[2].Public.Error, "no address of the name") {
		t.Errorf("publique hors du serveur : %+v", got[2].Public)
	}
	if len(ch.tokens) != 0 {
		t.Errorf("sondes encore servies : %d", len(ch.tokens))
	}
	if got := r.All(context.Background(), nil); len(got) != 0 {
		t.Errorf("sans nom : %+v", got)
	}
}

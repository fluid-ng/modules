// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// LDAP is read at every address of the machine (Local). They are dialled all at once, under the
// one deadline of the port: silent addresses cost no more than the bound of the port, and a silent
// address does not hide a good one behind it. The first connection made goes on to TLS; the others
// are closed, and the reading returns only once every dial has ended. The tests say no time: the
// bound of the port only ends a reading that fails.

// dialer: what each address does when dialled.
type dialer map[netip.AddrPort]func(ctx context.Context) (net.Conn, error)

func (d dialer) dial(ctx context.Context, ap netip.AddrPort) (net.Conn, error) {
	f, ok := d[ap]
	if !ok {
		return nil, errors.New("connection refused")
	}
	return f(ctx)
}

// noted: a connection that notes its closing.
type noted struct {
	net.Conn
	closed atomic.Bool
}

func (c *noted) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

var (
	ldapA = hp("198.51.100.10:389")
	ldapB = hp("198.51.100.11:389")
)

func ldapProber(d dialer) *Prober {
	return &Prober{ServerName: "mail.example.org", Local: []netip.Addr{ldapA.Addr(), ldapB.Addr()}, Dial: d.dial,
		Timeout: probeTimeout}
}

// Two silent addresses are dialled under the same deadline, that of the port. One after the
// other, the second would have a later one. The error is the last address's, as before.
func TestLDAPSilentOneDeadline(t *testing.T) {
	var mu sync.Mutex
	seen := map[netip.AddrPort]time.Time{}
	silent := func(ap netip.AddrPort) func(context.Context) (net.Conn, error) {
		return func(ctx context.Context) (net.Conn, error) {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Errorf("%s composée sans échéance", ap)
			}
			mu.Lock()
			seen[ap] = deadline
			mu.Unlock()
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}
	p := ldapProber(dialer{ldapA: silent(ldapA), ldapB: silent(ldapB)})
	p.Timeout = probeTimeout / 20
	got := p.Probe(context.Background(), []Port{{389, LDAP}})
	if len(got) != 1 || got[0].Answered() || !strings.HasPrefix(got[0].Error, "cannot connect to "+ldapB.String()+": ") {
		t.Fatalf("%+v, attendu l'erreur de %s", got, ldapB)
	}
	if len(seen) != 2 || !seen[ldapA].Equal(seen[ldapB]) {
		t.Errorf("échéances %v, attendu la même pour les deux adresses", seen)
	}
}

// A silent address first, then a good one: the good one is dialled while the silent one still
// waits, and its certificate is read.
func TestLDAPSilentThenGood(t *testing.T) {
	c, fc := testCert(t, 1)
	n := &fakePorts{servers: map[netip.AddrPort]server{ldapB: ldapServer(&c, ldapOK)}}
	waiting, left := make(chan struct{}), make(chan struct{})
	p := ldapProber(dialer{
		ldapA: func(ctx context.Context) (net.Conn, error) {
			close(waiting)
			defer close(left)
			<-ctx.Done()
			return nil, ctx.Err()
		},
		ldapB: func(ctx context.Context) (net.Conn, error) {
			select {
			case <-waiting:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			select {
			case <-left:
				t.Error("la bonne adresse est composée une fois la muette finie")
			default:
			}
			return n.dial(ctx, ldapB)
		},
	})
	got := p.Probe(context.Background(), []Port{{389, LDAP}})
	if len(got) != 1 || !got[0].Answered() || got[0].Fingerprint != fc {
		t.Fatalf("%+v", got)
	}
}

// The first connection made goes on to TLS, and gives the reading, good or bad. One made after it
// is closed without being read. Every connection is closed, and every dial has ended, once the
// reading returns.
func TestLDAPLosersClosed(t *testing.T) {
	c, fc := testCert(t, 1)
	cases := []struct {
		name   string
		answer []byte
		err    string
	}{
		{"gagnante bonne", ldapOK, ""},
		{"gagnante qui refuse", ldapRefused, "code 2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := &fakePorts{servers: map[netip.AddrPort]server{
				ldapA: ldapServer(&c, tc.answer),
				ldapB: ldapServer(&c, ldapOK),
			}}
			won := make(chan struct{})
			var first, late *noted
			var dialled, ended atomic.Int32
			p := ldapProber(dialer{
				ldapA: func(ctx context.Context) (net.Conn, error) {
					dialled.Add(1)
					defer ended.Add(1)
					defer close(won)
					conn, err := n.dial(ctx, ldapA)
					if err != nil {
						return nil, err
					}
					first = &noted{Conn: conn}
					return first, nil
				},
				// Made once the first is, and once the dial is called off: after the winner.
				ldapB: func(ctx context.Context) (net.Conn, error) {
					dialled.Add(1)
					defer ended.Add(1)
					<-won
					<-ctx.Done()
					conn, err := n.dial(context.Background(), ldapB)
					if err != nil {
						return nil, err
					}
					late = &noted{Conn: conn}
					return late, nil
				},
			})
			got := p.Probe(context.Background(), []Port{{389, LDAP}})
			if len(got) != 1 {
				t.Fatalf("%+v", got)
			}
			if tc.err == "" && (!got[0].Answered() || got[0].Fingerprint != fc) {
				t.Errorf("%+v", got[0])
			}
			if tc.err != "" && (got[0].Answered() || !strings.Contains(got[0].Error, tc.err)) {
				t.Errorf("%+v, attendu %q", got[0], tc.err)
			}
			if d, e := dialled.Load(), ended.Load(); d != 2 || e != 2 {
				t.Fatalf("%d composition(s), %d finie(s) au retour : attendu 2 et 2", d, e)
			}
			if first == nil || !first.closed.Load() {
				t.Error("la connexion lue est restée ouverte")
			}
			if late == nil || !late.closed.Load() {
				t.Error("la connexion faite après la gagnante est restée ouverte")
			}
			if n.dials.Load() != 2 {
				t.Errorf("%d connexions faites, attendu 2", n.dials.Load())
			}
		})
	}
}

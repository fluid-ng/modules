// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// The rule of the names asks DNS itself, never /etc/hosts (docs/admin/certificats.md, § 5.2): behind a
// NAT, the server's name is often there with its private address, while autodiscover.<domain> has
// only the public one.

const (
	// maxServers: the resolver of the C library takes three, and so do we.
	maxServers = 3
	// maxCNAME bounds a chain of aliases, across answers.
	maxCNAME = 8
	// dnsAttempts: each server is tried this many times, in turn.
	dnsAttempts = 2
	// dnsTimeout bounds one exchange with one server.
	dnsTimeout = 3 * time.Second
	// ednsSize: the UDP size we accept, the one that avoids fragments.
	ednsSize = 1232
	// maxMessage: a DNS message never holds more, over UDP or over TCP.
	maxMessage = 65535
)

var (
	// ErrNoServer: no DNS server to ask. The rule cannot conclude.
	ErrNoServer = errors.New("no DNS server to query")
	// errNoAnswer: every server stayed silent, failed or refused.
	errNoAnswer = errors.New("no DNS server answered")
	errCNAME    = errors.New("alias chain too long or looping")
	// errAbsent: the name asked does not exist, NXDOMAIN without an alias. It is an answer.
	errAbsent = errors.New("the name does not exist in the DNS")
)

// Exchange sends one query to one server, over "udp" or "tcp", and returns its answer.
type Exchange func(ctx context.Context, network string, server netip.AddrPort, query []byte) ([]byte, error)

// DNS is a Resolver that asks Servers itself, in order.
type DNS struct {
	Servers []netip.AddrPort
	// Exchange is nil for the network.
	Exchange Exchange
	// Timeout bounds one exchange; zero means dnsTimeout.
	Timeout time.Duration
}

// LookupNetIP returns the addresses of host after its CNAMEs: A for "ip4", AAAA for "ip6", both for
// "ip". A family that gets no answer is an error, never an empty list: the rule of the names is a
// test of inclusion, and a missing address would make it wrong both ways. A host that does not exist
// is IsNotFound, and AAAA is not asked after it; an alias towards a name that does not exist is no
// address.
func (d *DNS) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	types, err := familyTypes(network)
	if err != nil {
		return nil, err
	}
	if len(d.Servers) == 0 {
		return nil, ErrNoServer
	}
	if host = dnsName(host); host == "" {
		return nil, errors.New("empty name")
	}
	var out []netip.Addr
	for i, qt := range types {
		found, err := d.lookup(ctx, host, qt)
		if err != nil && (i == 0 || !errors.Is(err, errAbsent)) {
			return nil, lookupErr(host, err)
		}
		out = append(out, addrsOf(found)...)
	}
	return out, nil
}

// Records returns the records of one type of name, after its CNAMEs, for the checks of the mail
// (docs/admin/courrier-recu.md). A name without such a record is an empty list; a name that does not
// exist is IsNotFound.
func (d *DNS) Records(ctx context.Context, name string, qt dnsmessage.Type) ([]dnsmessage.ResourceBody, error) {
	if len(d.Servers) == 0 {
		return nil, ErrNoServer
	}
	if name = dnsName(name); name == "" {
		return nil, errors.New("empty name")
	}
	found, err := d.lookup(ctx, name, qt)
	if err != nil {
		return nil, lookupErr(name, err)
	}
	return found, nil
}

// addrsOf gives the addresses of A and AAAA records.
func addrsOf(records []dnsmessage.ResourceBody) []netip.Addr {
	var out []netip.Addr
	for _, r := range records {
		switch b := r.(type) {
		case *dnsmessage.AResource:
			out = append(out, netip.AddrFrom4(b.A))
		case *dnsmessage.AAAAResource:
			out = append(out, netip.AddrFrom16(b.AAAA))
		}
	}
	return out
}

// lookupErr is the error of LookupNetIP for host: IsNotFound alone when host does not exist,
// IsTemporary otherwise, with IsTimeout at a deadline.
func lookupErr(host string, err error) *net.DNSError {
	if errors.Is(err, errAbsent) {
		return &net.DNSError{Err: err.Error(), Name: host, IsNotFound: true, UnwrapErr: err}
	}
	return &net.DNSError{Err: err.Error(), Name: host, IsTemporary: true, IsTimeout: errors.Is(err, context.DeadlineExceeded), UnwrapErr: err}
}

// familyTypes gives the record types of a network of LookupNetIP: A for "ip4", AAAA for "ip6", both
// for "ip".
func familyTypes(network string) ([]dnsmessage.Type, error) {
	switch network {
	case "ip":
		return []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA}, nil
	case "ip4":
		return []dnsmessage.Type{dnsmessage.TypeA}, nil
	case "ip6":
		return []dnsmessage.Type{dnsmessage.TypeAAAA}, nil
	}
	return nil, fmt.Errorf("unknown network: %q", network)
}

// dnsName is a name as the clients compare names: lower case, without the final dot. The root is "".
func dnsName(s string) string {
	return strings.ToLower(strings.TrimSuffix(s, "."))
}

// lookup follows the aliases of name for one type. A recursive server usually gives the whole chain
// in one answer; when the chain stops on an alias without its records, the alias is asked in turn.
// Its error is errAbsent when name itself does not exist.
func (d *DNS) lookup(ctx context.Context, name string, qt dnsmessage.Type) ([]dnsmessage.ResourceBody, error) {
	seen := map[string]bool{name: true}
	hops := 0
	for {
		m, err := d.ask(ctx, name, qt)
		if err != nil {
			return nil, err
		}
		found, end, n, err := follow(m, name, qt, seen)
		if err != nil {
			return nil, err
		}
		if hops += n; hops > maxCNAME {
			return nil, errCNAME
		}
		// NXDOMAIN is the code of the last name of the chain (RFC 6604): name itself does not exist
		// only when no alias led there.
		if m.Header.RCode == dnsmessage.RCodeNameError {
			if hops == 0 {
				return nil, errAbsent
			}
			return nil, nil
		}
		if len(found) > 0 || end == name {
			return found, nil
		}
		name = end
	}
}

// follow walks the answer from name through its aliases and returns the records of type qt of the last name,
// that name, and the number of aliases crossed. Records for any other name are ignored.
func follow(m *dnsmessage.Message, name string, qt dnsmessage.Type, seen map[string]bool) ([]dnsmessage.ResourceBody, string, int, error) {
	alias := map[string]string{}
	found := map[string][]dnsmessage.ResourceBody{}
	for _, rr := range m.Answers {
		if rr.Header.Class != dnsmessage.ClassINET {
			continue
		}
		owner := dnsName(rr.Header.Name.String())
		if b, ok := rr.Body.(*dnsmessage.CNAMEResource); ok {
			alias[owner] = dnsName(b.CNAME.String())
		} else if rr.Header.Type == qt {
			found[owner] = append(found[owner], rr.Body)
		}
	}
	n := 0
	for {
		next, ok := alias[name]
		if !ok {
			break
		}
		if seen[next] || n == maxCNAME {
			return nil, "", 0, errCNAME
		}
		seen[next] = true
		name = next
		n++
	}
	return found[name], name, n, nil
}

// ask puts the question to the servers in order, dnsAttempts rounds, and returns the first good
// answer, NXDOMAIN included. A truncated answer is asked again over TCP.
func (d *DNS) ask(ctx context.Context, name string, qt dnsmessage.Type) (*dnsmessage.Message, error) {
	exchange := d.Exchange
	if exchange == nil {
		exchange = netExchange
	}
	timeout := d.Timeout
	if timeout == 0 {
		timeout = dnsTimeout
	}
	last := errNoAnswer
	for range dnsAttempts {
		for _, server := range d.Servers {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			m, err := exchangeOnce(ctx, exchange, timeout, "udp", server, name, qt, true)
			if err == nil && m.Header.Truncated {
				m, err = exchangeOnce(ctx, exchange, timeout, "tcp", server, name, qt, true)
				if err == nil && m.Header.Truncated {
					err = errors.New("response truncated over TCP")
				}
			}
			if err != nil {
				last = fmt.Errorf("%s: %w", server, err)
				continue
			}
			switch m.Header.RCode {
			case dnsmessage.RCodeSuccess:
				if lame(m) {
					last = fmt.Errorf("%s: does not recurse", server)
					continue
				}
				return m, nil
			case dnsmessage.RCodeNameError:
				return m, nil
			default:
				last = fmt.Errorf("%s: %s", server, m.Header.RCode)
			}
		}
	}
	return nil, last
}

// lame: an answer that is neither authoritative nor recursive, with nothing in it, is a referral from
// a server that does not do recursion. Its silence says nothing about the name.
func lame(m *dnsmessage.Message) bool {
	return !m.Header.Authoritative && !m.Header.RecursionAvailable && len(m.Answers) == 0
}

// exchangeOnce makes one exchange and checks that the answer is the answer to this question: the
// same ID, the same question, and no more than a DNS message can hold. recursive sets RD: the
// servers of the system resolve for us, while the public view asks the authoritative servers.
func exchangeOnce(ctx context.Context, exchange Exchange, timeout time.Duration, network string, server netip.AddrPort, name string, qt dnsmessage.Type, recursive bool) (*dnsmessage.Message, error) {
	var idb [2]byte
	if _, err := rand.Read(idb[:]); err != nil {
		return nil, err
	}
	id := binary.BigEndian.Uint16(idb[:])
	qname, err := dnsmessage.NewName(name + ".")
	if err != nil {
		return nil, fmt.Errorf("unreadable name: %w", err)
	}
	q := dnsmessage.Question{Name: qname, Type: qt, Class: dnsmessage.ClassINET}
	var opt dnsmessage.ResourceHeader
	if err := opt.SetEDNS0(ednsSize, dnsmessage.RCodeSuccess, false); err != nil {
		return nil, err
	}
	query, err := (&dnsmessage.Message{
		Header:      dnsmessage.Header{ID: id, RecursionDesired: recursive},
		Questions:   []dnsmessage.Question{q},
		Additionals: []dnsmessage.Resource{{Header: opt, Body: &dnsmessage.OPTResource{}}},
	}).Pack()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := exchange(ctx, network, server, query)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxMessage {
		return nil, fmt.Errorf("response of %d bytes, beyond %d", len(raw), maxMessage)
	}
	var m dnsmessage.Message
	if err := m.Unpack(raw); err != nil {
		return nil, fmt.Errorf("unreadable response: %w", err)
	}
	if !m.Header.Response || m.Header.ID != id || len(m.Questions) != 1 ||
		m.Questions[0].Type != q.Type || m.Questions[0].Class != q.Class ||
		!strings.EqualFold(m.Questions[0].Name.String(), q.Name.String()) {
		return nil, errors.New("response to another question")
	}
	return &m, nil
}

// netExchange is Exchange over the network. Over UDP, datagrams that do not carry the query's ID are
// skipped until the deadline; over TCP, messages have their two-byte length.
func netExchange(ctx context.Context, network string, server netip.AddrPort, query []byte) ([]byte, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, network, server.String())
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(dl); err != nil {
			return nil, err
		}
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if network == "tcp" {
		msg := binary.BigEndian.AppendUint16(nil, uint16(len(query)))
		if _, err := conn.Write(append(msg, query...)); err != nil {
			return nil, err
		}
		var size [2]byte
		if _, err := io.ReadFull(conn, size[:]); err != nil {
			return nil, err
		}
		out := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err := io.ReadFull(conn, out); err != nil {
			return nil, err
		}
		return out, nil
	}
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	buf := make([]byte, 65535)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return nil, err
		}
		if n >= 2 && buf[0] == query[0] && buf[1] == query[1] {
			return slices.Clone(buf[:n]), nil
		}
	}
}

// SystemServers returns the servers the rule asks (docs/admin/certificats.md, § 5.2), three at most,
// in order. A server on the loopback often has the whole game of a resolver, /etc/hosts included:
// the relay of systemd-resolved does, and so does dnsmasq. So the servers are those of resolvConf off
// the loopback; without any, those of resolvedConf, the ones systemd-resolved asks itself, off the
// loopback too; without any again, as a last resort, the loopback ones of resolvConf, and local says
// so: the names are then seen by a server that may read /etc/hosts. Link-local servers are left out:
// the unit refuses them.
func SystemServers(resolvConf, resolvedConf string) (servers []netip.AddrPort, local bool, err error) {
	addrs, err := readResolvConf(resolvConf)
	if err != nil {
		return nil, false, err
	}
	use := slices.DeleteFunc(slices.Clone(addrs), netip.Addr.IsLoopback)
	if len(use) == 0 {
		more, err := readResolvConf(resolvedConf)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, false, err
		}
		use = slices.DeleteFunc(more, netip.Addr.IsLoopback)
	}
	if len(use) == 0 {
		use, local = addrs, true
	}
	if len(use) == 0 {
		return nil, false, ErrNoServer
	}
	for _, a := range use[:min(len(use), maxServers)] {
		servers = append(servers, netip.AddrPortFrom(a, 53))
	}
	return servers, local, nil
}

// readResolvConf reads the nameserver lines of a resolv.conf, in order, without duplicates.
func readResolvConf(path string) ([]netip.Addr, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []netip.Addr
	sc := bufio.NewScanner(io.LimitReader(f, 64<<10))
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "nameserver" {
			continue
		}
		a, err := netip.ParseAddr(fields[1])
		if a = a.Unmap(); err != nil || a.Zone() != "" || a.IsLinkLocalUnicast() || a.IsUnspecified() || a.IsMulticast() {
			continue
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out, sc.Err()
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// The public view of DNS (docs/admin/certificats.md, § 5.2) is the one Let's Encrypt has: the
// agent resolves the names itself, from the root servers, from delegation to delegation, down to
// the servers that are authoritative. It never asks a recursive server, so neither /etc/hosts nor
// an internal DNS answer for it.

const (
	// maxDelegations bounds the zone cuts crossed for one name, those of its servers' names included.
	maxDelegations = 16
	// nameQuestions bounds the questions asked for one name, both families and its servers' names
	// included.
	nameQuestions = 64
	// orderQuestions bounds the questions of one order, all names together: a hundred names whose
	// servers are slow must not hold the agent for hours.
	orderQuestions = 1024
	// zoneServers: for one zone, at most this many servers of each family are asked, IPv4 first. A
	// closed port 53 then costs 4 × 3 s per family, not 13 × 3 s at the root.
	zoneServers = 4
	// zoneNS bounds the server names taken from one delegation, and maxCuts the delegations kept.
	zoneNS  = 16
	maxCuts = 256
)

// rootServers are the thirteen root servers, from the IANA root hints file (named.root, version
// 2026111201), IPv4 first.
var rootServers = func() []netip.AddrPort {
	var out []netip.AddrPort
	for _, s := range []string{
		"198.41.0.4", "170.247.170.2", "192.33.4.12", "199.7.91.13", "192.203.230.10", "192.5.5.241", "192.112.36.4",
		"198.97.190.53", "192.36.148.17", "192.58.128.30", "193.0.14.129", "199.7.83.42", "202.12.27.33",
		"2001:503:ba3e::2:30", "2801:1b8:10::b", "2001:500:2::c", "2001:500:2d::d", "2001:500:a8::e", "2001:500:2f::f",
		"2001:500:12::d0d", "2001:500:1::53", "2001:7fe::53", "2001:503:c27::2:30", "2001:7fd::1", "2001:500:9f::42",
		"2001:dc3::35",
	} {
		out = append(out, netip.AddrPortFrom(netip.MustParseAddr(s), 53))
	}
	return out
}()

var (
	errBudget      = errors.New("too many questions for the public view")
	errDelegations = errors.New("too many delegations")
	errNoAuthority = errors.New("no server of the zone answered with authority")
)

// Iterative is the public view: a Resolver that starts from the roots and asks only authoritative
// servers, without recursion. One Iterative serves one order: its budget of questions and the
// delegations it has learnt are those of the order. It is safe for concurrent use.
type Iterative struct {
	// Roots replace the root servers; nil means the thirteen of the IANA. The bench gives
	// pebble-challtestsrv (--dns-racines).
	Roots []netip.AddrPort
	// RootsAnswer: the given roots answer for every name themselves, as pebble-challtestsrv does,
	// which never sets the authoritative bit. Their answers then count, authoritative or not.
	RootsAnswer bool
	// Exchange is nil for the network.
	Exchange Exchange
	// Timeout bounds one question; zero means dnsTimeout.
	Timeout time.Duration
	// IsPublic tells which servers of a delegation may be asked; nil means PublicAddr. The roots are
	// always asked.
	IsPublic func(netip.Addr) bool
	// MaxQuestions bounds the questions of the order; zero means orderQuestions.
	MaxQuestions int

	mu    sync.Mutex
	asked int
	cuts  map[string]*zone
}

// zone is a zone and the servers that are authoritative for it.
type zone struct {
	name string // lower case, without the final dot; "" for the root
	// addrs are the glue addresses, IPv4 first.
	addrs []netip.AddrPort
	// glueless are the servers without glue, to resolve in turn; none of them is inside the zone.
	glueless []string
	root     bool
}

// walk is the account of one name.
type walk struct {
	questions   int
	delegations int
	// pending are the servers' names being resolved, so that two zones whose servers are in each
	// other do not send the walk round.
	pending map[string]bool
}

// reply is what a zone's server gave: no such name, with the aliases that led there, an answer, or
// a delegation.
type reply struct {
	nx     bool
	answer *dnsmessage.Message
	cut    *zone
}

// LookupNetIP returns the addresses of host in the public view, after its CNAMEs. As with DNS, a
// family that gets no answer is an error, never an empty list. An authoritative NXDOMAIN for host
// itself is IsNotFound, and AAAA is not asked after it; one at the end of an alias is no address.
func (it *Iterative) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	types, err := familyTypes(network)
	if err != nil {
		return nil, err
	}
	if host = dnsName(host); host == "" {
		return nil, errors.New("empty name")
	}
	w := &walk{pending: map[string]bool{}}
	var out []netip.Addr
	for i, qt := range types {
		found, err := it.resolve(ctx, host, qt, w)
		if err != nil && (i == 0 || !errors.Is(err, errAbsent)) {
			return nil, lookupErr(host, err)
		}
		out = append(out, addrsOf(found)...)
	}
	return out, nil
}

// Records returns the records of one type of name in the public view, after its CNAMEs, as
// DNS.Records does.
func (it *Iterative) Records(ctx context.Context, name string, qt dnsmessage.Type) ([]dnsmessage.ResourceBody, error) {
	if name = dnsName(name); name == "" {
		return nil, errors.New("empty name")
	}
	found, err := it.resolve(ctx, name, qt, &walk{pending: map[string]bool{}})
	if err != nil {
		return nil, lookupErr(name, err)
	}
	return found, nil
}

// resolve follows name through its aliases. An alias that leaves the zone that gave it is resolved
// afresh, from the closest zone known. Its error is errAbsent when name itself does not exist; an
// alias towards a name that does not exist is no record.
func (it *Iterative) resolve(ctx context.Context, name string, qt dnsmessage.Type, w *walk) ([]dnsmessage.ResourceBody, error) {
	seen := map[string]bool{name: true}
	aliases := 0
	for {
		found, end, n, err := it.chase(ctx, name, qt, w, seen)
		aliases += n
		switch {
		case errors.Is(err, errAbsent) && aliases > 0:
			return nil, nil
		case err != nil:
			return nil, err
		case aliases > maxCNAME:
			return nil, errCNAME
		}
		if len(found) > 0 || end == name {
			return found, nil
		}
		name = end
	}
}

// chase walks down the delegations to the zone of name and returns its answer, as follow does. Its
// error is errAbsent when the zone says the end of the chain does not exist, with the aliases that
// led there counted.
func (it *Iterative) chase(ctx context.Context, name string, qt dnsmessage.Type, w *walk, seen map[string]bool) ([]dnsmessage.ResourceBody, string, int, error) {
	z := it.closest(name)
	for {
		r, err := it.askZone(ctx, z, name, qt, w)
		if err != nil {
			return nil, "", 0, err
		}
		switch {
		case r.nx:
			// RFC 6604: the code is that of the last name of the chain.
			_, end, n, err := follow(inZone(r.answer, z.name), name, qt, seen)
			if err != nil {
				return nil, "", 0, err
			}
			return nil, end, n, errAbsent
		case r.answer != nil:
			return follow(inZone(r.answer, z.name), name, qt, seen)
		}
		if w.delegations++; w.delegations > maxDelegations {
			return nil, "", 0, errDelegations
		}
		it.learn(r.cut)
		z = r.cut
	}
}

// inZone keeps the answers whose owner is inside the zone: a server speaks only for its zone. An
// alias towards another zone stays, and its target is asked of that zone.
func inZone(m *dnsmessage.Message, zone string) *dnsmessage.Message {
	out := *m
	out.Answers = slices.DeleteFunc(slices.Clone(m.Answers), func(rr dnsmessage.Resource) bool {
		return !within(dnsName(rr.Header.Name.String()), zone)
	})
	return &out
}

// within reports whether name is zone or below it.
func within(name, zone string) bool {
	return zone == "" || name == zone || strings.HasSuffix(name, "."+zone)
}

// askZone asks the servers of z in turn, glue first, then the servers without glue once resolved,
// zoneServers of each family at most, and returns the first reply that counts. Resolving a server
// without glue costs a question of the name, whether it asks one or not: two zones whose servers are
// in each other cannot send the walk round without end. At the deadline, its error is the context's.
func (it *Iterative) askZone(ctx context.Context, z *zone, name string, qt dnsmessage.Type, w *walk) (*reply, error) {
	last := errNoAuthority
	asked := map[bool]int{} // by family: true for IPv4
	// try returns a reply, or the error that ends the walk, or neither to go on with the next server.
	try := func(server netip.AddrPort) (*reply, error) {
		a := server.Addr().Unmap()
		if asked[a.Is4()] == zoneServers || (!z.root && !it.public(a)) {
			return nil, nil
		}
		asked[a.Is4()]++
		r, err := it.ask(ctx, z, server, name, qt, w)
		if err == nil {
			return r, nil
		}
		if errors.Is(err, errBudget) || ctx.Err() != nil {
			return nil, err
		}
		last = fmt.Errorf("%s: %w", server, err)
		return nil, nil
	}
	for _, s := range z.addrs {
		if r, err := try(s); r != nil || err != nil {
			return r, err
		}
	}
	for _, ns := range z.glueless {
		if w.pending[ns] {
			continue
		}
		if err := it.spend(w); err != nil {
			return nil, err
		}
		w.pending[ns] = true
		addrs, err := it.serverAddrs(ctx, ns, w)
		delete(w.pending, ns)
		if errors.Is(err, errBudget) {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, a := range addrs {
			if r, err := try(netip.AddrPortFrom(a, 53)); r != nil || err != nil {
				return r, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, last
}

// serverAddrs resolves the name of a server without glue, IPv4 first; not AAAA when it does not
// exist.
func (it *Iterative) serverAddrs(ctx context.Context, ns string, w *walk) ([]netip.Addr, error) {
	var out []netip.Addr
	var last error
	for _, qt := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
		found, err := it.resolve(ctx, ns, qt, w)
		if errors.Is(err, errBudget) || ctx.Err() != nil {
			return nil, err
		}
		if err != nil {
			last = err
		}
		if errors.Is(err, errAbsent) {
			break
		}
		out = append(out, addrsOf(found)...)
	}
	if len(out) == 0 {
		return nil, last
	}
	return out, nil
}

// ask puts one question to one server of z, without recursion, and sorts its answer. A truncated
// answer is asked again over TCP. What does not count leaves the place to the next server: an error,
// an answer that is not authoritative, a delegation that does not lead down towards name.
func (it *Iterative) ask(ctx context.Context, z *zone, server netip.AddrPort, name string, qt dnsmessage.Type, w *walk) (*reply, error) {
	exchange := it.Exchange
	if exchange == nil {
		exchange = netExchange
	}
	timeout := it.Timeout
	if timeout == 0 {
		timeout = dnsTimeout
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := it.spend(w); err != nil {
		return nil, err
	}
	m, err := exchangeOnce(ctx, exchange, timeout, "udp", server, name, qt, false)
	if err == nil && m.Header.Truncated {
		if err := it.spend(w); err != nil {
			return nil, err
		}
		m, err = exchangeOnce(ctx, exchange, timeout, "tcp", server, name, qt, false)
		if err == nil && m.Header.Truncated {
			err = errors.New("response truncated over TCP")
		}
	}
	if err != nil {
		return nil, err
	}
	authoritative := m.Header.Authoritative || (z.root && it.RootsAnswer)
	switch m.Header.RCode {
	case dnsmessage.RCodeSuccess:
	case dnsmessage.RCodeNameError:
		if authoritative {
			return &reply{nx: true, answer: m}, nil
		}
		return nil, errors.New("NXDOMAIN without authority")
	default:
		return nil, errors.New(m.Header.RCode.String())
	}
	if authoritative {
		return &reply{answer: m}, nil
	}
	if cut := delegation(m, z.name, name); cut != nil {
		return &reply{cut: cut}, nil
	}
	return nil, errors.New("is not authoritative")
}

// delegation reads a referral. It is followed only towards a zone that holds name and that the
// current zone holds, strictly. A glue address is taken only for a server of the delegation that is
// inside the current zone, the one whose servers answer: the root gives the addresses of com's
// servers, which are in net. It stays the address of the delegated zone's server, never learnt as
// that of the server's name. A server inside the delegated zone without glue cannot be reached and
// is left out.
func delegation(m *dnsmessage.Message, current, name string) *zone {
	cut, found := "", false
	var servers []string
	for _, rr := range m.Authorities {
		ns, ok := rr.Body.(*dnsmessage.NSResource)
		if !ok || rr.Header.Class != dnsmessage.ClassINET {
			continue
		}
		owner := dnsName(rr.Header.Name.String())
		if !found {
			if owner == current || !within(name, owner) || !within(owner, current) {
				continue
			}
			cut, found = owner, true
		}
		target := dnsName(ns.NS.String())
		if owner == cut && target != "" && !slices.Contains(servers, target) && len(servers) < zoneNS {
			servers = append(servers, target)
		}
	}
	if !found {
		return nil
	}
	glue := map[string][]netip.Addr{}
	for _, rr := range m.Additionals {
		owner := dnsName(rr.Header.Name.String())
		if rr.Header.Class != dnsmessage.ClassINET || !within(owner, current) || !slices.Contains(servers, owner) {
			continue
		}
		switch b := rr.Body.(type) {
		case *dnsmessage.AResource:
			glue[owner] = append(glue[owner], netip.AddrFrom4(b.A))
		case *dnsmessage.AAAAResource:
			glue[owner] = append(glue[owner], netip.AddrFrom16(b.AAAA).Unmap())
		}
	}
	z := &zone{name: cut}
	var v6 []netip.AddrPort
	for _, s := range servers {
		addrs, ok := glue[s]
		if !ok {
			if !within(s, cut) {
				z.glueless = append(z.glueless, s)
			}
			continue
		}
		for _, a := range addrs {
			if a.Is4() {
				z.addrs = append(z.addrs, netip.AddrPortFrom(a, 53))
			} else {
				v6 = append(v6, netip.AddrPortFrom(a, 53))
			}
		}
	}
	z.addrs = append(z.addrs, v6...)
	return z
}

// closest returns the deepest zone known that holds name, the root at least.
func (it *Iterative) closest(name string) *zone {
	it.mu.Lock()
	defer it.mu.Unlock()
	for n := name; n != ""; {
		if z, ok := it.cuts[n]; ok {
			return z
		}
		if i := strings.IndexByte(n, '.'); i >= 0 {
			n = n[i+1:]
		} else {
			n = ""
		}
	}
	roots := it.Roots
	if roots == nil {
		roots = rootServers
	}
	return &zone{root: true, addrs: roots}
}

// learn keeps a delegation for the next names of the order.
func (it *Iterative) learn(z *zone) {
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.cuts == nil {
		it.cuts = map[string]*zone{}
	}
	if _, ok := it.cuts[z.name]; !ok && len(it.cuts) < maxCuts {
		it.cuts[z.name] = z
	}
}

// spend counts one question, against the name and against the order.
func (it *Iterative) spend(w *walk) error {
	if w.questions++; w.questions > nameQuestions {
		return errBudget
	}
	it.mu.Lock()
	defer it.mu.Unlock()
	limit := it.MaxQuestions
	if limit == 0 {
		limit = orderQuestions
	}
	if it.asked++; it.asked > limit {
		return errBudget
	}
	return nil
}

func (it *Iterative) public(a netip.Addr) bool {
	if it.IsPublic != nil {
		return it.IsPublic(a)
	}
	return PublicAddr(a)
}

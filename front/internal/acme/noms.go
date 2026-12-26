// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// Resolver is what the rule of the names asks of DNS: the addresses of a name, after its CNAMEs.
// *net.Resolver is one.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// View names the view of DNS that decided for a name.
type View string

const (
	// ViewPublic is the view of Let's Encrypt, from the roots (Iterative).
	ViewPublic View = "public"
	// ViewInternal is the view of the servers of the system (DNS), when the public one did not answer.
	ViewInternal View = "internal only"
)

// Seen is what one view gave for a name.
type Seen struct {
	// Asked: the view was asked for this name.
	Asked bool
	// Addrs are the addresses, A and AAAA, after the CNAMEs.
	Addrs []netip.Addr
	// Missing: the view says the name itself does not exist (NXDOMAIN, without an alias). It is an
	// answer: Err stays nil.
	Missing bool
	// Err: the view did not answer. Its silence is never read as no address.
	Err error
}

// Answered reports whether the view was asked and answered.
func (s Seen) Answered() bool { return s.Asked && s.Err == nil }

// Name is a candidate name and the verdict of the rule (docs/admin/certificats.md, § 5.2).
type Name struct {
	Name string
	// Kept: the name points at the server and may enter the order.
	Kept bool
	// Reason says why a name is left out, for the administrator.
	Reason string
	// View is the view that decided; empty when no view was asked.
	View View
	// Public and Internal are what each view gave, for the list.
	Public, Internal Seen
}

// Differ reports whether both views answered for the name and gave different addresses: an internal
// DNS that answers otherwise than the public one. The list shows both.
func (n Name) Differ() bool {
	if !n.Public.Answered() || !n.Internal.Answered() {
		return false
	}
	a, b := slices.Clone(n.Public.Addrs), slices.Clone(n.Internal.Addrs)
	slices.SortFunc(a, netip.Addr.Compare)
	slices.SortFunc(b, netip.Addr.Compare)
	return !slices.Equal(slices.Compact(a), slices.Compact(b))
}

// Candidates lists the names offered with the server's own: autodiscover.<domain> for each domain, then the
// names the administrator gave, then autoconfig.<domain> for each domain (the address Thunderbird asks first,
// which must have a valid certificate for that name). The order decides who passes the bounds the names share
// (100 names, the questions of the public view, the time of the rule): a name that the certificate already
// carries and a phone depends on must not be pushed out by one that is new, so the autoconfig names come last
// and take only the room that is left. The server's name comes first and is never repeated;
// names that are not DNS names by the commercial flow's rule are left out with their reason.
func Candidates(server string, domains, extra []string) []Name {
	out := []Name{{Name: server, Kept: true}}
	seen := map[string]bool{server: true}
	add := func(n string) {
		n = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(n), "."))
		if n == "" || seen[n] {
			return
		}
		seen[n] = true
		if err := acmegestes.CheckNames([]string{n}); err != nil {
			out = append(out, Name{Name: n, Reason: err.Error()})
			return
		}
		out = append(out, Name{Name: n, Kept: true})
	}
	for _, d := range domains {
		add("autodiscover." + strings.TrimSuffix(d, "."))
	}
	for _, n := range extra {
		add(n)
	}
	for _, d := range domains {
		add("autoconfig." + strings.TrimSuffix(d, "."))
	}
	return out
}

var (
	// ErrServerName: the server's own name has no address. Nothing can be ordered.
	ErrServerName = errors.New("the server's name has no address")
	// ErrServerDNS: DNS did not answer for the server's own name. Nothing can be ordered either: a
	// family without an answer is never read as empty.
	ErrServerDNS = errors.New("the DNS did not answer for the server's name")
	// ErrServerNotPublic: in the public view, the server's own name has an address that is not
	// public. Let's Encrypt could not validate it, and nothing is ordered.
	ErrServerNotPublic = errors.New("the server's name has a non-public address in the public DNS: Let's Encrypt will not be able to validate it")
)

// The sentences of the console (docs/admin/certificats.md, § 5.2).
const (
	// NotePublicSilent: the public view did not answer for the server's name.
	NotePublicSilent = "The DNS public view did not answer, probably because port 53 does not go out to the Internet. " +
		"The names are seen by the internal DNS only. In automatic mode, only the server's name is ordered, " +
		"without the autodiscover names, as long as the public view does not answer."
	// noteServerPrivate: the internal view alone gives the server's name an address that is not public.
	noteServerPrivate = "According to the internal DNS, %s is not a public address of %s. The public DNS perhaps gives " +
		"another, and that is the one Let's Encrypt reads: check it before ordering."
	// NoteLocal: the names were seen by a local server, the last resort of SystemServers.
	NoteLocal = "The names are seen by a local DNS server, which may read /etc/hosts."
)

const (
	// ruleTimeout bounds each view for a whole order.
	ruleTimeout = 2 * time.Minute
	// nameTimeout bounds one name in the public view. A zone whose servers are all silent costs
	// zoneServers × dnsTimeout per family, 24 s for A, and A fails without AAAA; a descent that
	// answers costs milliseconds. The bound cuts a name that must first resolve servers without glue
	// through another silent zone, or whose A and AAAA each wait behind five silent servers. The
	// internal view has no such bound: its constants hold it, 36 s at worst.
	nameTimeout = 30 * time.Second
	// ruleWorkers: the names asked at the same time, in each view.
	ruleWorkers = 8
	// errText bounds the error of a view in a reason.
	errText = 120
)

// Rule applies the rule of the names with the two views of DNS (docs/admin/certificats.md, § 5.2).
type Rule struct {
	// Public is the public view, one Iterative per order; nil when it is not asked.
	Public Resolver
	// Internal is the view of the servers of the system.
	Internal Resolver
	// Local: the internal servers are on the loopback, the last resort of SystemServers.
	Local bool
	// IsPublic tells the public addresses; nil means PublicAddr. The tests take the documentation
	// ranges as public.
	IsPublic func(netip.Addr) bool
	// Timeout bounds each view for the order; zero means ruleTimeout.
	Timeout time.Duration
	// NameTimeout bounds each name in the public view; zero means nameTimeout.
	NameTimeout time.Duration
}

// Result is the verdict for an order.
type Result struct {
	// Names are the candidates, the server's first, with their verdicts.
	Names []Name
	// Notes are sentences for the console, in the order they arose.
	Notes []string
}

// Kept returns the names that passed, the server's first: those of a manual order.
func (r *Result) Kept() []string { return Kept(r.Names) }

// Auto returns the names of an automatic renewal: the server's, and the candidates the public view
// kept. A name the internal view alone has seen may differ from what Let's Encrypt sees, and one
// wrong name would fail the whole order, the server's renewal with it.
func (r *Result) Auto() []string {
	var out []string
	for i, n := range r.Names {
		if n.Kept && (i == 0 || n.View == ViewPublic) {
			out = append(out, n.Name)
		}
	}
	return out
}

// Point applies the rule to the candidates. A name points at the server when, after its CNAMEs, it
// has one address at least, all of them public, and all of them among those of the server's name.
// All, in both families: Let's Encrypt may validate by either.
//
// The public view decides when it answers, and the internal view when it does not. The comparison
// stays inside one view: the public view decides for a candidate when it answered both for it and
// for the server's name. The server's name is the first candidate and is always kept; when it has
// no address, or one that is not public in the public view, nothing can be ordered. Past
// acmegestes.MaxNames kept names, the others are left out and say so.
//
// Each view asks the server's name, then the candidates, under its own deadline, and neither waits
// for the other: the rule lasts as long as the slower view. The public view asks the candidates only
// when it answered for the server's name. Point decides once both are done.
func (r *Rule) Point(ctx context.Context, names []Name) (*Result, error) {
	if len(names) == 0 {
		return nil, ErrServerName
	}
	res := &Result{Names: slices.Clone(names)}
	server := &res.Names[0]
	server.Kept = true
	var cands []*Name
	for i := range res.Names[1:] {
		if n := &res.Names[i+1]; n.Kept {
			cands = append(cands, n)
		}
	}
	timeout := cmp.Or(r.Timeout, ruleTimeout)
	var wg sync.WaitGroup
	if r.Public != nil {
		wg.Go(func() {
			r.suite(ctx, r.Public, true, timeout, cmp.Or(r.NameTimeout, nameTimeout), server, cands, func(n *Name) *Seen { return &n.Public })
		})
	}
	wg.Go(func() {
		r.suite(ctx, r.Internal, false, timeout, 0, server, cands, func(n *Name) *Seen { return &n.Internal })
	})
	wg.Wait()

	publicUp := server.Public.Answered()
	if publicUp {
		server.View = ViewPublic
		if len(server.Public.Addrs) == 0 {
			return nil, fmt.Errorf("%w: %s", ErrServerName, server.Name)
		}
		if a, bad := r.notPublic(server.Public.Addrs); bad {
			return nil, fmt.Errorf("%w: %s: %s", ErrServerNotPublic, server.Name, a)
		}
	} else {
		server.View = ViewInternal
		switch {
		case server.Internal.Err != nil:
			return nil, fmt.Errorf("%w: %s: %w", ErrServerDNS, server.Name, server.Internal.Err)
		case len(server.Internal.Addrs) == 0:
			return nil, fmt.Errorf("%w: %s", ErrServerName, server.Name)
		}
		if r.Public != nil {
			res.Notes = append(res.Notes, NotePublicSilent)
		}
		if a, bad := r.notPublic(server.Internal.Addrs); bad {
			res.Notes = append(res.Notes, fmt.Sprintf(noteServerPrivate, a, server.Name))
		}
	}

	internalOnly := server.View == ViewInternal
	kept := 1
	for _, n := range cands {
		r.decide(n, server, publicUp)
		internalOnly = internalOnly || n.View == ViewInternal
		if n.Kept {
			if kept == acmegestes.MaxNames {
				n.Kept, n.Reason = false, fmt.Sprintf("beyond %d names, Let's Encrypt's limit", acmegestes.MaxNames)
				continue
			}
			kept++
		}
	}
	if r.Local && internalOnly {
		res.Notes = append(res.Notes, NoteLocal)
	}
	return res, nil
}

// decide gives the verdict for one candidate, in the view that decides for it.
func (r *Rule) decide(n, server *Name, publicUp bool) {
	seen, own := n.Internal, server.Internal
	n.View = ViewInternal
	if publicUp && n.Public.Answered() {
		seen, own = n.Public, server.Public
		n.View = ViewPublic
	}
	reason := ""
	switch {
	case seen.Err != nil:
		reason = silence(n)
	case seen.Missing:
		reason = errAbsent.Error()
	case !own.Answered() || len(own.Addrs) == 0:
		reason = "the internal DNS did not answer for the server's name"
	case len(seen.Addrs) == 0:
		reason = "no A or AAAA address"
	default:
		if a, bad := r.notPublic(seen.Addrs); bad {
			reason = fmt.Sprintf("%s is not a public address", a)
		} else if a, ok := foreign(seen.Addrs, own.Addrs); ok {
			reason = fmt.Sprintf("%s is not an address of %s", a, server.Name)
		}
	}
	if reason != "" {
		n.Kept, n.Reason = false, reason
	}
}

// silence is the reason of a name that no view answered for: the error of each view asked.
func silence(n *Name) string {
	var parts []string
	if n.Public.Asked && n.Public.Err != nil {
		parts = append(parts, "public view: "+viewError(n.Public.Err))
	}
	if n.Internal.Asked && n.Internal.Err != nil {
		parts = append(parts, "internal view: "+viewError(n.Internal.Err))
	}
	return "the DNS did not answer (" + strings.Join(parts, "; ") + ")"
}

// viewError is the error of a view, cut short: that of DNS without the name, which the line gives.
func viewError(err error) string {
	text := err.Error()
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		text = dnsErr.Err
	}
	if r := []rune(text); len(r) > errText {
		text = string(r[:errText-1]) + "…"
	}
	return text
}

// noAnswer: a view, or one name in it, reached its deadline.
type noAnswer struct{ after time.Duration }

func (e *noAnswer) Error() string { return "no answer in " + durationText(e.after) }

func (e *noAnswer) Unwrap() error { return context.DeadlineExceeded }

// durationText writes d in the largest unit that holds it whole: 2 min, 30 s, 200 ms.
func durationText(d time.Duration) string {
	switch {
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%d min", d/time.Minute)
	case d >= time.Second && d%time.Second == 0:
		return fmt.Sprintf("%d s", d/time.Second)
	}
	return fmt.Sprintf("%d ms", d.Milliseconds())
}

// suite asks one view for the server's name, then for the candidates, ruleWorkers names at a time,
// under the view's deadline, and each name under perName when it is not zero. A name cut by one of
// these deadlines says which. The public view asks the candidates only when it answered for the
// server's name; the internal view asks them always, for the names the public view does not see.
func (r *Rule) suite(ctx context.Context, res Resolver, public bool, timeout, perName time.Duration, server *Name, cands []*Name, field func(*Name) *Seen) {
	vctx, cancel := context.WithTimeoutCause(ctx, timeout, &noAnswer{timeout})
	defer cancel()
	see := func(n *Name) {
		nctx, ncancel := vctx, context.CancelFunc(func() {})
		if perName > 0 {
			nctx, ncancel = context.WithTimeoutCause(vctx, perName, &noAnswer{perName})
		}
		defer ncancel()
		s := field(n)
		s.Asked = true
		s.Addrs, s.Missing, s.Err = addresses(nctx, res, n.Name)
		var late *noAnswer
		if s.Err != nil && errors.As(context.Cause(nctx), &late) {
			s.Err = late
		}
	}
	see(server)
	if public && !field(server).Answered() {
		return
	}
	jobs := make(chan *Name)
	var wg sync.WaitGroup
	for range min(ruleWorkers, len(cands)) {
		wg.Go(func() {
			for n := range jobs {
				see(n)
			}
		})
	}
	for _, n := range cands {
		jobs <- n
	}
	close(jobs)
	wg.Wait()
}

// notPublic returns an address of addrs that is not public.
func (r *Rule) notPublic(addrs []netip.Addr) (netip.Addr, bool) {
	isPublic := r.IsPublic
	if isPublic == nil {
		isPublic = PublicAddr
	}
	for _, a := range addrs {
		if !isPublic(a) {
			return a, true
		}
	}
	return netip.Addr{}, false
}

// Kept returns the names that passed, the server's first.
func Kept(names []Name) []string {
	var out []string
	for _, n := range names {
		if n.Kept {
			out = append(out, n.Name)
		}
	}
	return out
}

// addresses asks r for the addresses of name; missing when r says the name does not exist.
func addresses(ctx context.Context, r Resolver, name string) (addrs []netip.Addr, missing bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	addrs, err = r.LookupNetIP(ctx, "ip", name)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return nil, true, nil
		}
		return nil, false, err
	}
	for i, a := range addrs {
		addrs[i] = a.Unmap()
	}
	return addrs, false, nil
}

// foreign returns an address of addrs that own does not hold.
func foreign(addrs, own []netip.Addr) (netip.Addr, bool) {
	for _, a := range addrs {
		if !slices.Contains(own, a) {
			return a, true
		}
	}
	return netip.Addr{}, false
}

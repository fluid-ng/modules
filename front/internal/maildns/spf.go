// SPDX-License-Identifier: AGPL-3.0-or-later

package maildns

import (
	"context"
	"errors"
	"net/netip"
	"strconv"
	"strings"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/fluid-ng/modules/front/internal/mailcheck"
)

// The evaluation of SPF (RFC 7208) for one address of the server and the domain of the sender. It says
// "covered" only when a receiver that follows the RFC would.

const (
	// maxTerms and maxVoid: RFC 7208, § 4.6.4. The terms that ask DNS, include and redirect included,
	// then the lookups without an answer.
	maxTerms = 10
	maxVoid  = 2
	// maxMX: the names of one "mx" (§ 4.6.4).
	maxMX = 10
)

// spfResult is a result of § 2.6, and two of ours: macro, for a record that cannot be judged without a
// message, and void, past maxVoid, which the RFC leaves to each receiver.
type spfResult string

const (
	spfNone      spfResult = "none"
	spfNeutral   spfResult = "neutral"
	spfPass      spfResult = "pass"
	spfFail      spfResult = "fail"
	spfSoftfail  spfResult = "softfail"
	spfTempError spfResult = "temperror"
	spfSyntax    spfResult = "syntax"  // permerror: a record that cannot be read
	spfSeveral   spfResult = "several" // permerror: more than one record
	spfTooMany   spfResult = "toomany" // permerror: more than maxTerms
	spfMacro     spfResult = "macro"
	spfVoid      spfResult = "void"
)

// spfTerm is a mechanism of a record.
type spfTerm struct {
	result spfResult // that of its qualifier
	name   string
	domain string // "": the domain of the record
	net    netip.Prefix
	v4, v6 int // the lengths of "a" and "mx"
}

type spfRecord struct {
	terms    []spfTerm
	redirect string
}

// spf is one evaluation.
type spf struct {
	view  *view
	addr  netip.Addr
	terms int
	void  int
}

// open: the result comes from an "all" that lets everybody send.
type spfVerdict struct {
	result spfResult
	open   bool
	record string // the record of the domain itself
}

func checkSPF(ctx context.Context, v *view, addr netip.Addr, domain string) spfVerdict {
	e := &spf{view: v, addr: addr.Unmap()}
	return e.host(ctx, domain)
}

// host is check_host (§ 4) for one domain.
func (e *spf) host(ctx context.Context, domain string) spfVerdict {
	texts, err := e.view.txt(ctx, domain)
	if err != nil && !isAbsent(err) {
		return spfVerdict{result: spfTempError}
	}
	var found []string
	for _, t := range texts {
		if v, _, _ := strings.Cut(t, " "); strings.EqualFold(v, "v=spf1") {
			found = append(found, t)
		}
	}
	switch len(found) {
	case 0:
		return spfVerdict{result: spfNone}
	case 1:
	default:
		return spfVerdict{result: spfSeveral, record: strings.Join(found, "\n")}
	}
	r := e.record(ctx, found[0], domain)
	r.record = found[0]
	return r
}

func (e *spf) record(ctx context.Context, text, domain string) spfVerdict {
	// A record that cannot be read is refused whole, before any of its terms counts (§ 4.6).
	rec, bad := parseSPF(text)
	if bad != "" {
		return spfVerdict{result: bad}
	}
	for _, t := range rec.terms {
		matched, open, stop := e.match(ctx, t, domain)
		if stop != "" {
			return spfVerdict{result: stop}
		}
		if matched {
			return spfVerdict{result: t.result, open: open && t.result == spfPass}
		}
	}
	if rec.redirect == "" {
		return spfVerdict{result: spfNeutral}
	}
	if stop := e.spend(rec.redirect); stop != "" {
		return spfVerdict{result: stop}
	}
	r := e.host(ctx, rec.redirect)
	if r.result == spfNone {
		r.result = spfSyntax // § 6.1: a redirect without a record is a permanent error
	}
	return r
}

// spend counts a term that asks DNS. A name with a macro cannot be asked.
func (e *spf) spend(domain string) spfResult {
	if e.terms++; e.terms > maxTerms {
		return spfTooMany
	}
	if strings.Contains(domain, "%") {
		return spfMacro
	}
	return ""
}

// match says whether t matches the address, or the result that stops the evaluation.
func (e *spf) match(ctx context.Context, t spfTerm, domain string) (matched, open bool, stop spfResult) {
	if t.domain != "" {
		domain = t.domain
	}
	switch t.name {
	case "all":
		return true, true, ""
	case "ip4", "ip6":
		return t.net.Contains(e.addr), false, ""
	}
	if stop = e.spend(t.domain); stop != "" {
		return false, false, stop
	}
	switch t.name {
	case "include":
		r := e.host(ctx, domain)
		switch r.result {
		case spfPass:
			return true, r.open, ""
		case spfFail, spfSoftfail, spfNeutral:
			return false, false, ""
		case spfNone:
			return false, false, spfSyntax // § 5.2: a permanent error
		}
		return false, false, r.result
	case "a":
		matched, stop = e.within(ctx, domain, t)
		return matched, false, stop
	case "mx":
		found, err := e.view.records(ctx, domain, dnsmessage.TypeMX)
		if stop = e.lookup(len(found), err); stop != "" {
			return false, false, stop
		}
		if len(found) > maxMX {
			return false, false, spfTooMany
		}
		for _, b := range found {
			name := lower(b.(*dnsmessage.MXResource).MX.String())
			if name == "" { // a null MX (RFC 7505)
				continue
			}
			if matched, stop = e.within(ctx, name, t); matched || stop != "" {
				return matched, false, stop
			}
		}
		return false, false, ""
	case "exists":
		found, err := e.view.records(ctx, domain, dnsmessage.TypeA)
		stop = e.lookup(len(found), err)
		return len(found) > 0, false, stop
	}
	// "ptr", that § 5.5 asks not to publish and that receivers may skip: not judged.
	return false, false, spfMacro
}

// within: one address of name, in the family of the server's, holds it at the length of t.
func (e *spf) within(ctx context.Context, name string, t spfTerm) (bool, spfResult) {
	qt, bits := dnsmessage.TypeA, t.v4
	if e.addr.Is6() {
		qt, bits = dnsmessage.TypeAAAA, t.v6
	}
	found, err := e.view.records(ctx, name, qt)
	if stop := e.lookup(len(found), err); stop != "" {
		return false, stop
	}
	for _, a := range addrs(found) {
		if p, err := a.Prefix(bits); err == nil && p.Contains(e.addr) {
			return true, ""
		}
	}
	return false, ""
}

// lookup judges the answer of a lookup of n records.
func (e *spf) lookup(n int, err error) spfResult {
	if err != nil && !isAbsent(err) {
		return spfTempError
	}
	if n == 0 {
		if e.void++; e.void > maxVoid {
			return spfVoid
		}
	}
	return ""
}

var qualifiers = map[byte]spfResult{'+': spfPass, '-': spfFail, '~': spfSoftfail, '?': spfNeutral}

// parseSPF reads a record that begins with v=spf1 (§ 4.6.1, § 12).
func parseSPF(text string) (spfRecord, spfResult) {
	var rec spfRecord
	seen := map[string]bool{}
	for _, term := range strings.Split(text, " ")[1:] {
		if term == "" {
			continue
		}
		if name, value, ok := modifier(term); ok {
			if name == "redirect" || name == "exp" {
				if seen[name] || !domainSpec(value) {
					return rec, spfSyntax
				}
				seen[name] = true
			}
			if name == "redirect" {
				rec.redirect = lower(value)
			}
			continue // unknown modifiers are ignored (§ 6)
		}
		t, err := parseTerm(term)
		if err != nil {
			return rec, spfSyntax
		}
		rec.terms = append(rec.terms, t)
	}
	return rec, ""
}

// modifier: a name, "=", a value; the "=" comes before any ":" or "/".
func modifier(term string) (name, value string, ok bool) {
	i := strings.IndexAny(term, "=:/")
	if i <= 0 || term[i] != '=' {
		return "", "", false
	}
	for j, c := range []byte(term[:i]) {
		letter := c|0x20 >= 'a' && c|0x20 <= 'z'
		if !letter && (j == 0 || !(c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.')) {
			return "", "", false
		}
	}
	return strings.ToLower(term[:i]), term[i+1:], true
}

var errTerm = errors.New("unreadable term")

func parseTerm(term string) (spfTerm, error) {
	t := spfTerm{result: spfPass, v4: 32, v6: 128}
	if q, ok := qualifiers[term[0]]; ok {
		t.result, term = q, term[1:]
	}
	i := strings.IndexAny(term, ":/")
	rest := ""
	if i < 0 {
		i = len(term)
	} else {
		rest = term[i:]
	}
	t.name = strings.ToLower(term[:i])
	switch t.name {
	case "all":
		if rest != "" {
			return t, errTerm
		}
		return t, nil
	case "ip4", "ip6":
		return t, t.network(rest)
	case "a", "mx", "ptr", "include", "exists":
	default:
		return t, errTerm
	}
	if t.name == "a" || t.name == "mx" {
		var err error
		if rest, err = t.lengths(rest); err != nil {
			return t, err
		}
	}
	if rest == "" {
		if t.name == "include" || t.name == "exists" {
			return t, errTerm
		}
		return t, nil
	}
	if rest[0] != ':' || !domainSpec(rest[1:]) {
		return t, errTerm
	}
	t.domain = lower(rest[1:])
	return t, nil
}

// network reads ":" and the address or range of ip4 and ip6.
func (t *spfTerm) network(rest string) error {
	if len(rest) < 2 || rest[0] != ':' {
		return errTerm
	}
	addr, bits, cut := strings.Cut(rest[1:], "/")
	a, err := netip.ParseAddr(addr)
	if err != nil || a.Zone() != "" || a.Is4() != (t.name == "ip4") {
		return errTerm
	}
	n := a.BitLen()
	if cut {
		if n, err = length(bits, a.BitLen()); err != nil {
			return err
		}
	}
	t.net, err = a.Prefix(n)
	return err
}

// lengths takes "/n", "//n" or "/n//n" off the end of what follows a and mx.
func (t *spfTerm) lengths(rest string) (string, error) {
	// A macro may hold a "/" between braces: the lengths come after the last one.
	from := strings.LastIndexByte(rest, '}') + 1
	i := strings.IndexByte(rest[from:], '/')
	if i < 0 {
		return rest, nil
	}
	head, tail := rest[:from+i], rest[from+i+1:]
	v4, v6, both := strings.Cut(tail, "//")
	if strings.HasPrefix(tail, "/") {
		v4, v6, both = "", tail[1:], true
	}
	var err error
	if v4 != "" || !both {
		if t.v4, err = length(v4, 32); err != nil {
			return "", err
		}
	}
	if both {
		if t.v6, err = length(v6, 128); err != nil {
			return "", err
		}
	}
	return head, nil
}

func length(s string, limit int) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > limit || strconv.Itoa(n) != s {
		return 0, errTerm
	}
	return n, nil
}

// domainSpec: a name that may be asked, or one with a macro, which is not judged further.
func domainSpec(s string) bool {
	for _, c := range []byte(s) {
		if c <= 0x20 || c >= 0x7f {
			return false
		}
	}
	return strings.Contains(s, "%") || mailcheck.Name(lower(s))
}

// SPDX-License-Identifier: AGPL-3.0-or-later

// Package maildns finds in DNS what the mail of a domain needs to be well received (internal/mailcheck says it):
// the DKIM key published, SPF, DMARC and the reverse name. Only the agent links it.
package maildns

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/fluid-ng/modules/front/internal/mailcheck"
)

// Lookup asks DNS for the records of a name, after its aliases. A name that does not exist is a
// *net.DNSError with IsNotFound.
type Lookup interface {
	Records(ctx context.Context, name string, qt dnsmessage.Type) ([]dnsmessage.ResourceBody, error)
}

// Checker runs the checks for one server.
type Checker struct {
	Server string
	// Public is the view of the receivers, and decides when it answers; Internal, the servers of the
	// system, stands in for it when it does not. Internal may be nil.
	Public, Internal Lookup
	// IsPublic tells the addresses a receiver may see.
	IsPublic func(netip.Addr) bool
	// Timeout bounds the whole; zero is mailcheck.Timeout.
	Timeout time.Duration
}

const (
	// maxFound and maxText bound what a verdict repeats of DNS, which anyone may write.
	maxFound = 5
	maxText  = 600
	// maxAddresses bounds the server's addresses judged.
	maxAddresses = 4
)

func lower(s string) string { return strings.ToLower(strings.TrimSuffix(s, ".")) }

func isAbsent(err error) bool {
	var d *net.DNSError
	return errors.As(err, &d) && d.IsNotFound
}

// Run makes the checks of domain. key is the public record of the domain, or its zero value when the
// domain has no key.
func (c *Checker) Run(ctx context.Context, domain string, key mailcheck.Record) mailcheck.Report {
	limit := c.Timeout
	if limit == 0 {
		limit = mailcheck.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	r := mailcheck.Report{Server: c.Server}
	d := &dead{}
	var wg sync.WaitGroup
	wg.Go(func() { r.DKIM = c.dkim(ctx, d, key) })
	wg.Go(func() { r.DMARC = c.dmarc(ctx, d, domain) })
	wg.Go(func() {
		v := c.view(d)
		addresses, code := c.addresses(ctx, v)
		if code != "" {
			one := mailcheck.Check{State: mailcheck.StateUnknown, Code: code, Internal: v.internal}
			r.SPF, r.Reverse = []mailcheck.Check{one}, []mailcheck.Check{one}
			return
		}
		r.SPF, r.Reverse = make([]mailcheck.Check, len(addresses)), make([]mailcheck.Check, len(addresses))
		var each sync.WaitGroup
		for i, a := range addresses {
			each.Go(func() { r.SPF[i] = c.spf(ctx, d, a, domain) })
			each.Go(func() { r.Reverse[i] = c.reverse(ctx, d, a, v.internal) })
		}
		each.Wait()
	})
	wg.Wait()
	return r
}

// addresses are the public ones of the server's name, IPv4 first.
func (c *Checker) addresses(ctx context.Context, v *view) ([]netip.Addr, string) {
	var out []netip.Addr
	for _, qt := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
		found, err := v.records(ctx, c.Server, qt)
		if isAbsent(err) {
			break
		}
		if err != nil {
			return nil, mailcheck.CodeSilent
		}
		for _, a := range addrs(found) {
			if c.IsPublic(a) && len(out) < maxAddresses {
				out = append(out, a)
			}
		}
	}
	if len(out) == 0 {
		return nil, mailcheck.CodeNoAddress
	}
	return out, ""
}

func (c *Checker) dkim(ctx context.Context, d *dead, key mailcheck.Record) mailcheck.Check {
	if key == (mailcheck.Record{}) {
		return mailcheck.Check{State: mailcheck.StateTodo, Code: mailcheck.CodeNoKey}
	}
	want, err := mailcheck.Key(key.Value)
	if err != nil {
		return mailcheck.Check{State: mailcheck.StateUnknown, Code: mailcheck.CodeUnreadable}
	}
	v := c.view(d)
	texts, err := v.txt(ctx, key.Name)
	if err != nil && !isAbsent(err) {
		return mailcheck.Check{State: mailcheck.StateUnknown, Code: mailcheck.CodeSilent}
	}
	return v.verdict(judgeDKIM(texts, want), texts)
}

func (c *Checker) spf(ctx context.Context, d *dead, a netip.Addr, domain string) mailcheck.Check {
	v := c.view(d)
	r := checkSPF(ctx, v, a, domain)
	code := mailcheck.CodeNotCovered // neutral, softfail, fail
	switch r.result {
	case spfPass:
		code = mailcheck.CodeOK
		if r.open {
			code = mailcheck.CodeOpen
		}
	case spfNone:
		code = mailcheck.CodeAbsent
	case spfSeveral:
		code = mailcheck.CodeSeveral
	case spfSyntax:
		code = mailcheck.CodeUnreadable
	case spfTooMany:
		code = mailcheck.CodeTooMany
	case spfMacro, spfVoid:
		code = mailcheck.CodeMacro
	case spfTempError:
		code = mailcheck.CodeSilent
	}
	var found []string
	if r.record != "" {
		found = strings.Split(r.record, "\n")
	}
	out := v.verdict(code, found)
	out.Address = a.String()
	return out
}

func (c *Checker) reverse(ctx context.Context, d *dead, a netip.Addr, internal bool) mailcheck.Check {
	v := c.view(d)
	found, err := v.records(ctx, reverseName(a), dnsmessage.TypePTR)
	code, names := mailcheck.CodeAbsent, []string(nil)
	switch {
	case err != nil && !isAbsent(err):
		code = mailcheck.CodeSilent
	case len(found) > 0:
		code = mailcheck.CodeOther
		for _, b := range found {
			name := lower(b.(*dnsmessage.PTRResource).PTR.String())
			names = append(names, name)
			// The address comes from the server's own name: the way back is already known.
			if name == lower(c.Server) {
				code = mailcheck.CodeOK
			}
		}
	}
	out := v.verdict(code, names)
	out.Address, out.Internal = a.String(), out.Internal || internal
	return out
}

// reverseName is the name of an address in in-addr.arpa or ip6.arpa.
func reverseName(a netip.Addr) string {
	const digits = "0123456789abcdef"
	a = a.Unmap()
	b := a.AsSlice()
	var out strings.Builder
	for i := len(b) - 1; i >= 0; i-- {
		if a.Is4() {
			out.WriteString(netipByte(b[i]) + ".")
			continue
		}
		out.Write([]byte{digits[b[i]&15], '.', digits[b[i]>>4], '.'})
	}
	if a.Is4() {
		return out.String() + "in-addr.arpa"
	}
	return out.String() + "ip6.arpa"
}

func addrs(records []dnsmessage.ResourceBody) []netip.Addr {
	var out []netip.Addr
	for _, r := range records {
		switch b := r.(type) {
		case *dnsmessage.AResource:
			out = append(out, netip.AddrFrom4(b.A))
		case *dnsmessage.AAAAResource:
			out = append(out, netip.AddrFrom16(b.AAAA).Unmap())
		}
	}
	return out
}

// judgeDKIM compares what is published for the selector with the key of the domain.
func judgeDKIM(published []string, key []byte) string {
	switch len(published) {
	case 0:
		return mailcheck.CodeAbsent
	case 1:
	default:
		return mailcheck.CodeSeveral // § 3.6.2.2: what a receiver does of them is undefined
	}
	got, err := mailcheck.Key(published[0])
	switch {
	case errors.Is(err, mailcheck.ErrRevoked):
		return mailcheck.CodeRevoked
	case err != nil:
		return mailcheck.CodeUnreadable
	case !bytes.Equal(got, key):
		return mailcheck.CodeOther
	}
	return mailcheck.CodeOK
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package maildns

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/fluid-ng/modules/front/internal/mailcheck"
)

// publicFor bounds one question of the public view, so that the internal one has its turn: behind a
// firewall that keeps port 53, the roots stay silent until the end.
const publicFor = 10 * time.Second

// dead says, for one run, that the public view has never answered: the next questions do not wait for
// it again.
type dead struct {
	mu            sync.Mutex
	lived, silent bool
}

func (d *dead) skip() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.silent && !d.lived
}

func (d *dead) heard(answered bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if answered {
		d.lived = true
	} else {
		d.silent = true
	}
}

// view asks for one check, and keeps whether the internal view answered for it. It is not safe for
// concurrent use.
type view struct {
	c        *Checker
	dead     *dead
	internal bool
}

func (c *Checker) view(d *dead) *view { return &view{c: c, dead: d} }

func (v *view) records(ctx context.Context, name string, qt dnsmessage.Type) ([]dnsmessage.ResourceBody, error) {
	var err error
	if !v.dead.skip() || v.c.Internal == nil {
		pctx, cancel := context.WithTimeout(ctx, publicFor)
		var found []dnsmessage.ResourceBody
		found, err = v.c.Public.Records(pctx, name, qt)
		cancel()
		answered := err == nil || isAbsent(err)
		v.dead.heard(answered)
		if answered || v.c.Internal == nil {
			return found, err
		}
	}
	found, ierr := v.c.Internal.Records(ctx, name, qt)
	if ierr == nil || isAbsent(ierr) {
		v.internal = true
	}
	return found, ierr
}

// txt are the TXT records of name, each one's strings put end to end.
func (v *view) txt(ctx context.Context, name string) ([]string, error) {
	found, err := v.records(ctx, name, dnsmessage.TypeTXT)
	var out []string
	for _, b := range found {
		out = append(out, strings.Join(b.(*dnsmessage.TXTResource).TXT, ""))
	}
	return out, err
}

// verdict gives the state of a code, and what was found.
func (v *view) verdict(code string, found []string) mailcheck.Check {
	state := mailcheck.StateTodo
	switch code {
	case mailcheck.CodeOK, mailcheck.CodeParent:
		state = mailcheck.StateOK
	case mailcheck.CodeSilent, mailcheck.CodeMacro:
		state = mailcheck.StateUnknown
	}
	c := mailcheck.Check{State: state, Code: code, Internal: v.internal}
	for _, f := range found[:min(len(found), maxFound)] {
		c.Found = append(c.Found, shown(f))
	}
	return c
}

// shown is a text of DNS, which anyone may have written, as a page may show it.
func shown(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || r < 0x20 || r >= 0x7f {
			return '?'
		}
		return r
	}, s)
	if len(s) > maxText {
		s = s[:maxText] + "…"
	}
	return s
}

func netipByte(b byte) string { return strconv.Itoa(int(b)) }

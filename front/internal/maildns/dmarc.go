// SPDX-License-Identifier: AGPL-3.0-or-later

package maildns

import (
	"context"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mailcheck"
)

// The rule of DMARC for a domain is found as RFC 9989 says (§ 4.10.1, the DNS tree walk, which took the
// place of the list of public suffixes of RFC 7489): at the domain, or else at its parents.

// maxLabels: beyond eight labels, the walk goes on from the last seven (§ 4.10).
const maxLabels = 8

func (c *Checker) dmarc(ctx context.Context, d *dead, domain string) mailcheck.Check {
	v := c.view(d)
	at := domain
	// What the domain itself publishes wrong is what its administrator can put right: it is said, unless
	// a parent's rule covers the domain.
	own := mailcheck.Check{State: mailcheck.StateTodo, Code: mailcheck.CodeAbsent}
	var covered *mailcheck.Check
	for {
		texts, err := v.txt(ctx, "_dmarc."+at)
		if err != nil && !isAbsent(err) {
			return mailcheck.Check{State: mailcheck.StateUnknown, Code: mailcheck.CodeSilent}
		}
		rule, code := dmarcRule(texts)
		if code == mailcheck.CodeOK && at == domain {
			return v.verdict(mailcheck.CodeOK, rule.texts)
		}
		if at == domain {
			own = v.verdict(code, rule.texts)
		} else if code == mailcheck.CodeOK && !rule.suffix {
			// The highest one is that of the organization (§ 4.10.2); psd=n says it is reached.
			found := v.verdict(mailcheck.CodeParent, rule.texts)
			found.At = at
			covered = &found
		}
		if rule.ends {
			break
		}
		labels := strings.Split(at, ".")
		labels = labels[max(1, len(labels)-maxLabels+1):]
		// A rule at the top level is that of its registry (psd=y): it does not speak for the domain.
		if len(labels) < 2 {
			break
		}
		at = strings.Join(labels, ".")
	}
	if own.Code == mailcheck.CodeAbsent && covered != nil {
		return *covered
	}
	own.Internal = v.internal
	return own
}

type dmarcFound struct {
	texts  []string
	suffix bool // psd=y: the rule of a registry
	ends   bool // psd=y or psd=n: the walk stops
}

// dmarcRule reads the records of one name. Those that do not begin with v=DMARC1 are not rules.
func dmarcRule(texts []string) (dmarcFound, string) {
	var r dmarcFound
	for _, t := range texts {
		tag, value, _ := strings.Cut(t, "=")
		value, _, _ = strings.Cut(value, ";")
		if strings.TrimSpace(tag) == "v" && strings.TrimSpace(value) == "DMARC1" {
			r.texts = append(r.texts, t)
		}
	}
	switch len(r.texts) {
	case 0:
		return r, mailcheck.CodeAbsent
	case 1:
	default:
		return r, mailcheck.CodeSeveral // § 4.10, step 2: they are all discarded
	}
	tags, _, err := mailcheck.Tags(r.texts[0])
	if err != nil {
		return r, mailcheck.CodeUnreadable
	}
	psd := strings.ToLower(tags["psd"])
	r.suffix, r.ends = psd == "y", psd == "y" || psd == "n"
	// Without p=, a receiver of RFC 7489 ignores the rule unless it has rua=: it is asked for.
	switch strings.ToLower(tags["p"]) {
	case "none", "quarantine", "reject":
		return r, mailcheck.CodeOK
	}
	return r, mailcheck.CodeUnreadable
}

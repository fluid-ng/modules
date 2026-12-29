// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mailcheck"
)

// ActionDKIM: the DKIM key of a domain is made, on the agent's journal and on the console's.
const ActionDKIM = "domain.dkim"

const (
	mailChecksPath = "/mail-checks"
	dkimPath       = "/dkim"
	// mailTimeout: the checks in DNS, those of another administrator before them, and the rights.
	mailTimeout = 2*mailcheck.Timeout + requestTimeout
	// dkimTimeout: the agent's wait for its gesture, 135 s, and the rights.
	dkimTimeout = 135*time.Second + requestTimeout
)

// DKIMKey is the public side of the key of a domain, as the agent gives it: Record in the form of a zone file
// (mailcheck.ParseZone). Created: the key was made now; otherwise the domain had it.
type DKIMKey struct {
	Selector string `json:"selector"`
	Record   string `json:"record"`
	Created  bool   `json:"created"`
}

type mailBody struct {
	Domain   string `json:"domain"`
	Selector string `json:"selector"`
	Record   string `json:"record"`
}

type dkimBody struct {
	Domain string `json:"domain"`
}

// MailChecks has the agent check in DNS what the mail of domain needs. key is the public record of its key,
// or its zero value.
func (c *Client) MailChecks(ctx context.Context, caller Caller, domain string, key mailcheck.Record) (mailcheck.Report, error) {
	b := mailBody{Domain: domain, Record: key.Value}
	b.Selector, _, _ = strings.Cut(key.Name, "._domainkey.")
	var r mailcheck.Report
	if _, err := c.do(ctx, mailTimeout, http.MethodPost, mailChecksPath, caller, b, &r); err != nil {
		return mailcheck.Report{}, err
	}
	if len(r.SPF) == 0 || len(r.Reverse) == 0 || r.DKIM.State == "" || r.DMARC.State == "" {
		return mailcheck.Report{}, &Error{Status: http.StatusOK, Reason: ReasonAnswer}
	}
	return r, nil
}

// MakeDKIM has the agent make the key of domain, and returns the agent's id of the request.
func (c *Client) MakeDKIM(ctx context.Context, caller Caller, domain string) (DKIMKey, string, error) {
	var k DKIMKey
	command, err := c.do(ctx, dkimTimeout, http.MethodPost, dkimPath, caller, dkimBody{Domain: domain}, &k)
	if err != nil {
		return DKIMKey{}, command, err
	}
	if _, err := mailcheck.ParseZone(k.Record, k.Selector, domain); err != nil {
		return DKIMKey{}, command, &Error{Status: http.StatusOK, Reason: ReasonAnswer}
	}
	return k, command, nil
}

// --- The demo ---

// demoKey is a public key of nobody.
const demoKey = "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAdemo"

// MailChecks of the demo: nothing is asked of DNS. The key is published once made, SPF is good, and the two
// others show what is to be done.
func (d *Demo) MailChecks(ctx context.Context, c Caller, domain string, key mailcheck.Record) (mailcheck.Report, error) {
	if err := d.judge(ctx, c, RightRead); err != nil {
		return mailcheck.Report{}, err
	}
	const addr = "203.0.113.10"
	r := mailcheck.Report{Server: d.server,
		DKIM:    mailcheck.Check{State: mailcheck.StateTodo, Code: mailcheck.CodeNoKey},
		SPF:     []mailcheck.Check{{State: mailcheck.StateOK, Code: mailcheck.CodeOK, Address: addr, Found: []string{"v=spf1 mx ~all"}}},
		DMARC:   mailcheck.Check{State: mailcheck.StateTodo, Code: mailcheck.CodeAbsent},
		Reverse: []mailcheck.Check{{State: mailcheck.StateTodo, Code: mailcheck.CodeOther, Address: addr, Found: []string{"vm12.hebergeur.example"}}}}
	if key != (mailcheck.Record{}) {
		r.DKIM.Code = mailcheck.CodeAbsent
	}
	return r, nil
}

// MakeDKIM of the demo gives a key that is not kept.
func (d *Demo) MakeDKIM(ctx context.Context, c Caller, domain string) (DKIMKey, string, error) {
	command := demoCommand()
	if err := d.judge(ctx, c, RightsAct...); err != nil {
		return DKIMKey{}, command, err
	}
	const sel = "fluid-0123456789abcdef"
	return DKIMKey{Selector: sel, Created: true, Record: sel + "._domainkey\tIN\tTXT\t( \"v=DKIM1; k=rsa; \"\n\t  \"p=" + demoKey + "\" )"}, command, nil
}

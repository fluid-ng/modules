// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

// The account of an environment and the controls before an order (docs/admin/certificats.md,
// § 6.1 and § 6.3), as the console asks them of the agent.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// The environments of Let's Encrypt.
const (
	EnvProduction = "production"
	EnvTry        = "staging"
)

// Env tells an environment the agent knows.
func Env(s string) bool { return s == EnvProduction || s == EnvTry }

// MaxNames: the names the agent takes in a request, as its gestures.
const MaxNames = 100

// KeySizes: the sizes of RSA key the gestures make.
var KeySizes = []int{2048, 3072, 4096}

// Account is the account of an environment (§ 6.1).
type Account struct {
	Env        string `json:"environment" former:"environnement" vocab:"env"`
	Registered bool   `json:"registered" former:"enregistre"`
	Contact    string `json:"contact,omitempty"`
	// Terms: the address of the terms accepted. TermsNow: those of the moment, to accept, when the
	// account is not registered; "" when the directory gives none the console takes.
	Terms    string    `json:"terms,omitempty" former:"conditions"`
	TermsNow string    `json:"terms_now,omitempty" former:"conditions_du_moment"`
	At       time.Time `json:"at,omitzero" former:"le"`
	By       string    `json:"by,omitempty" former:"par"`
}

// Registration is the body of POST /compte.
type Registration struct {
	Env     string `json:"environment" former:"environnement" vocab:"env"`
	Terms   string `json:"terms" former:"conditions"`
	Contact string `json:"contact"`
}

// ControlsRequest is the body of POST /controles. Names are those the administrator typed: the
// agent adds the server's name and the autodiscover and autoconfig names itself.
type ControlsRequest struct {
	Env     string   `json:"environment" former:"environnement" vocab:"env"`
	Names   []string `json:"names" former:"noms"`
	KeyBits int      `json:"key_bits" former:"taille"`
}

// Fits tells whether the request is one the agent reads, before anything is written or sent.
func (r ControlsRequest) Fits() error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(b) > maxRequest {
		return fmt.Errorf("the names make %d bytes with the request, and the agent reads only %d: fewer names, or shorter names",
			len(b), maxRequest)
	}
	return nil
}

// Summary is what the controls give, before the second confirmation (§ 6.3).
type Summary struct {
	ID      string        `json:"id"`
	Expires time.Time     `json:"expires" former:"expire"`
	Env     string        `json:"environment" former:"environnement" vocab:"env"`
	KeyBits int           `json:"key_bits" former:"taille"`
	Names   []SummaryName `json:"names" former:"noms"`
	// Notes are the sentences of the rule. Skipped: the lines of zmprov that are not a domain.
	Notes   []string `json:"notes,omitempty"`
	Skipped int      `json:"skipped,omitempty" former:"lignes_ecartees"`
	// Limit: the limit of § 6.4 is reached for the names proposed.
	Limit *Limit `json:"limit,omitempty" former:"limite"`
	// Installed is what the gesture state read.
	Installed *Installed `json:"state" former:"etat"`
	// Window, and the start of the next one; ServedUntil, the end of what LDAP and mailboxd still
	// serve, and NowFirst when it ends before the next window.
	Window      Window    `json:"window" former:"fenetre"`
	NextWindow  time.Time `json:"next_window" former:"prochaine_fenetre"`
	ServedUntil time.Time `json:"served_until,omitzero" former:"servi_jusqu_au"`
	NowFirst    bool      `json:"now_first" former:"maintenant_d_abord"`
	// Changes: the names that change against the certificate deployed; nil when none is.
	Changes *Changes `json:"changes,omitempty" former:"changements"`
}

// SummaryName is one candidate name, with what decided it.
type SummaryName struct {
	Name        string    `json:"name" former:"nom"`
	Proposed    bool      `json:"proposed" former:"propose"`
	Reason      string    `json:"reason,omitempty" former:"raison"`
	View        string    `json:"view,omitempty" former:"vue"`
	Public      *SeenView `json:"public,omitempty" former:"publique"`
	Internal    *SeenView `json:"internal,omitempty" former:"interne"`
	Differ      bool      `json:"differs,omitempty" former:"differe"`
	LocalProbe  *Routed   `json:"local_probe,omitempty" former:"sonde_locale"`
	PublicProbe *Routed   `json:"public_probe,omitempty" former:"sonde_publique"`
}

// SeenView is what one view of the DNS gave for a name.
type SeenView struct {
	Addrs []string `json:"addresses,omitempty" former:"adresses"`
	Error string   `json:"error,omitempty" former:"erreur"`
}

// Routed is what one probe of the challenge route gave.
type Routed struct {
	OK         bool   `json:"ok"`
	Addr       string `json:"address,omitempty" former:"adresse"`
	Redirected bool   `json:"redirected,omitempty" former:"redirige"`
	Error      string `json:"error,omitempty" former:"erreur"`
}

// Limit is the limit of § 6.4, reached.
type Limit struct {
	Message string    `json:"message"`
	Again   time.Time `json:"again" former:"possible_le"`
}

// Changes are the names that change against the certificate deployed.
type Changes struct {
	In      []string `json:"entering,omitempty" former:"entrent"`
	Out     []string `json:"leaving,omitempty" former:"sortent"`
	Partial bool     `json:"incomplete,omitempty" former:"incomplet"`
}

// Installed is what the gesture state read: Zimbra's commercial set, the certificate deployed, the
// previous sets, the most recent first.
type Installed struct {
	Commercial *Commercial `json:"commercial,omitempty"`
	Deployed   *Cert       `json:"deployed,omitempty" former:"deploye"`
	Previous   []Cert      `json:"previous,omitempty" former:"precedents"`
}

// Cert describes a certificate.
type Cert struct {
	Fingerprint string    `json:"fingerprint" former:"empreinte"`
	Names       []string  `json:"names,omitempty" former:"noms"`
	OtherNames  int       `json:"other_names,omitempty" former:"autres_noms"`
	Issuer      string    `json:"issuer" former:"emetteur"`
	NotBefore   time.Time `json:"not_before" former:"debut"`
	NotAfter    time.Time `json:"not_after" former:"fin"`
}

// Commercial is Zimbra's commercial set.
type Commercial struct {
	Cert
	KeyMatches bool   `json:"key_matches" former:"cle_va"`
	InService  bool   `json:"in_service" former:"en_service"`
	Copyable   bool   `json:"copyable" former:"copiable"`
	Reason     string `json:"reason,omitempty" former:"raison"`
}

func (c *Client) Account(ctx context.Context, caller Caller, env string) (Account, error) {
	var a Account
	if _, err := c.do(ctx, c.account, http.MethodGet, AccountPath+"?environment="+url.QueryEscape(env), caller, nil, &a); err != nil {
		return Account{}, err
	}
	if a.Env != env {
		return Account{}, &Error{Status: http.StatusOK, Reason: ReasonAnswer}
	}
	return a.shown(), nil
}

func (c *Client) Register(ctx context.Context, caller Caller, r Registration) (Account, string, error) {
	var a Account
	command, err := c.do(ctx, c.account, http.MethodPost, AccountPath, caller, r, &a)
	if err != nil {
		return Account{}, command, err
	}
	if a.Env != r.Env || !a.Registered {
		return Account{}, command, &Error{Status: http.StatusOK, Reason: ReasonAnswer}
	}
	return a.shown(), command, nil
}

func (c *Client) Controls(ctx context.Context, caller Caller, r ControlsRequest) (Summary, string, error) {
	var s Summary
	command, err := c.do(ctx, c.controls, http.MethodPost, ControlsPath, caller, r, &s)
	if err != nil {
		return Summary{}, command, err
	}
	if s.Env != r.Env || !summaryID.MatchString(s.ID) {
		return Summary{}, command, &Error{Status: http.StatusOK, Reason: ReasonAnswer}
	}
	return s.shown(), command, nil
}

// summaryID: the agent's ids of a summary are those of its requests.
var summaryID = commandID

// shown keeps of an account what the console shows: printable, bounded, the terms as links only
// when they are https addresses.
func (a Account) shown() Account {
	a.Contact, a.By = clip(a.Contact, 256), clip(a.By, 256)
	a.Terms, a.TermsNow = TermsURL(a.Terms), TermsURL(a.TermsNow)
	return a
}

// shown keeps of a summary what the console shows: every text printable and bounded.
func (s Summary) shown() Summary {
	for i := range s.Names {
		n := &s.Names[i]
		n.Name, n.Reason, n.View = clip(n.Name, maxShown), clip(n.Reason, maxShown), clip(n.View, 64)
		for _, v := range []*SeenView{n.Public, n.Internal} {
			if v != nil {
				v.Error = clip(v.Error, maxShown)
				for j, a := range v.Addrs {
					v.Addrs[j] = clip(a, 64)
				}
			}
		}
		for _, p := range []*Routed{n.LocalProbe, n.PublicProbe} {
			if p != nil {
				p.Addr, p.Error = clip(p.Addr, 64), clip(p.Error, maxShown)
			}
		}
	}
	for i, n := range s.Notes {
		s.Notes[i] = message(n)
	}
	if s.Limit != nil {
		s.Limit.Message = message(s.Limit.Message)
	}
	if c := s.Changes; c != nil {
		for i, n := range c.In {
			c.In[i] = clip(n, maxShown)
		}
		for i, n := range c.Out {
			c.Out[i] = clip(n, maxShown)
		}
	}
	if in := s.Installed; in != nil {
		if in.Commercial != nil {
			in.Commercial.Cert = in.Commercial.Cert.shown()
			in.Commercial.Reason = message(in.Commercial.Reason)
		}
		if in.Deployed != nil {
			d := in.Deployed.shown()
			in.Deployed = &d
		}
		for i := range in.Previous {
			in.Previous[i] = in.Previous[i].shown()
		}
	}
	return s
}

func (c Cert) shown() Cert {
	c.Fingerprint, c.Issuer = clip(c.Fingerprint, 128), clip(c.Issuer, 256)
	for i, n := range c.Names {
		c.Names[i] = clip(n, maxShown)
	}
	return c
}

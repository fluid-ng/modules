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
	EnvTry        = "essai"
)

// Env tells an environment the agent knows.
func Env(s string) bool { return s == EnvProduction || s == EnvTry }

// MaxNames: the names the agent takes in a request, as its gestures.
const MaxNames = 100

// KeySizes: the sizes of RSA key the gestures make.
var KeySizes = []int{2048, 3072, 4096}

// Account is the account of an environment (§ 6.1).
type Account struct {
	Env        string `json:"environnement"`
	Registered bool   `json:"enregistre"`
	Contact    string `json:"contact,omitempty"`
	// Terms: the address of the terms accepted. TermsNow: those of the moment, to accept, when the
	// account is not registered; "" when the directory gives none the console takes.
	Terms    string    `json:"conditions,omitempty"`
	TermsNow string    `json:"conditions_du_moment,omitempty"`
	At       time.Time `json:"le,omitzero"`
	By       string    `json:"par,omitempty"`
}

// Registration is the body of POST /compte.
type Registration struct {
	Env     string `json:"environnement"`
	Terms   string `json:"conditions"`
	Contact string `json:"contact"`
}

// ControlsRequest is the body of POST /controles. Names are those the administrator typed: the
// agent adds the server's name and the autodiscover names itself.
type ControlsRequest struct {
	Env     string   `json:"environnement"`
	Names   []string `json:"noms"`
	KeyBits int      `json:"taille"`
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
	Expires time.Time     `json:"expire"`
	Env     string        `json:"environnement"`
	KeyBits int           `json:"taille"`
	Names   []SummaryName `json:"noms"`
	// Notes are the sentences of the rule. Skipped: the lines of zmprov that are not a domain.
	Notes   []string `json:"notes,omitempty"`
	Skipped int      `json:"lignes_ecartees,omitempty"`
	// Limit: the limit of § 6.4 is reached for the names proposed.
	Limit *Limit `json:"limite,omitempty"`
	// Installed is what the gesture etat read.
	Installed *Installed `json:"etat"`
	// Window, and the start of the next one; ServedUntil, the end of what LDAP and mailboxd still
	// serve, and NowFirst when it ends before the next window.
	Window      Window    `json:"fenetre"`
	NextWindow  time.Time `json:"prochaine_fenetre"`
	ServedUntil time.Time `json:"servi_jusqu_au,omitzero"`
	NowFirst    bool      `json:"maintenant_d_abord"`
	// Changes: the names that change against the certificate deployed; nil when none is.
	Changes *Changes `json:"changements,omitempty"`
}

// SummaryName is one candidate name, with what decided it.
type SummaryName struct {
	Name        string    `json:"nom"`
	Proposed    bool      `json:"propose"`
	Reason      string    `json:"raison,omitempty"`
	View        string    `json:"vue,omitempty"`
	Public      *SeenView `json:"publique,omitempty"`
	Internal    *SeenView `json:"interne,omitempty"`
	Differ      bool      `json:"differe,omitempty"`
	LocalProbe  *Routed   `json:"sonde_locale,omitempty"`
	PublicProbe *Routed   `json:"sonde_publique,omitempty"`
}

// SeenView is what one view of the DNS gave for a name.
type SeenView struct {
	Addrs []string `json:"adresses,omitempty"`
	Error string   `json:"erreur,omitempty"`
}

// Routed is what one probe of the challenge route gave.
type Routed struct {
	OK         bool   `json:"ok"`
	Addr       string `json:"adresse,omitempty"`
	Redirected bool   `json:"redirige,omitempty"`
	Error      string `json:"erreur,omitempty"`
}

// Limit is the limit of § 6.4, reached.
type Limit struct {
	Message string    `json:"message"`
	Again   time.Time `json:"possible_le"`
}

// Changes are the names that change against the certificate deployed.
type Changes struct {
	In      []string `json:"entrent,omitempty"`
	Out     []string `json:"sortent,omitempty"`
	Partial bool     `json:"incomplet,omitempty"`
}

// Installed is what the gesture etat read: Zimbra's commercial set, the certificate deployed, the
// previous sets, the most recent first.
type Installed struct {
	Commercial *Commercial `json:"commercial,omitempty"`
	Deployed   *Cert       `json:"deploye,omitempty"`
	Previous   []Cert      `json:"precedents,omitempty"`
}

// Cert describes a certificate.
type Cert struct {
	Fingerprint string    `json:"empreinte"`
	Names       []string  `json:"noms,omitempty"`
	OtherNames  int       `json:"autres_noms,omitempty"`
	Issuer      string    `json:"emetteur"`
	NotBefore   time.Time `json:"debut"`
	NotAfter    time.Time `json:"fin"`
}

// Commercial is Zimbra's commercial set.
type Commercial struct {
	Cert
	KeyMatches bool   `json:"cle_va"`
	InService  bool   `json:"en_service"`
	Copyable   bool   `json:"copiable"`
	Reason     string `json:"raison,omitempty"`
}

func (c *Client) Account(ctx context.Context, caller Caller, env string) (Account, error) {
	var a Account
	if _, err := c.do(ctx, c.account, http.MethodGet, AccountPath+"?environnement="+url.QueryEscape(env), caller, nil, &a); err != nil {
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

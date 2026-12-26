// SPDX-License-Identifier: AGPL-3.0-or-later

// Package demo is an in-memory directory for the administration console: fictitious domains,
// accounts and classes of service, and administrators whose rights it enforces the way Zimbra
// does, so that the console's handling of refusals can be seen without a server.
//
// Sign-in: any non-empty password. Code: 123456.
//   - admin@exemple.test: global administrator, with a second factor;
//   - domaine@filiale.test: delegated administrator of filiale.test (domainAdminRights);
//   - sans2fa@exemple.test: global administrator without a second factor;
//   - zcs-ng-exporter@exemple.test: system account, without a second factor.
package demo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// Code is the second-factor code the demo accepts.
const Code = "123456"

// delegatedMaxQuota is zimbraDomainAdminMaxMailQuota of domaine@filiale.test: 100 MB.
const delegatedMaxQuota = 100 << 20

// Directory implements admin.Directory in memory.
type Directory struct {
	mu       sync.Mutex
	domains  map[string]*admin.Domain        // by name
	accounts map[string]*admin.Account       // by name
	cos      map[string]*admin.COS           // by name
	tokens   map[string]string               // token → account name
	pending  map[string]string               // provisional token → account name
	grants   []admin.Grant                   // what the screen of rights shows; the rights above stay as they are
	groups   map[string]*admin.Group         // by name
	queues   map[string][]admin.QueueMessage // the MTA's queues, by name
	sessions []demoSession                   // the open sessions of the demo's mailboxd, the console's own aside
	servers  []*admin.Server                 // the servers of the directory, their own attributes
	config   admin.Attrs                     // the global configuration
	certs    []admin.Certificate             // the certificates deployed, by server and service
	csrs     map[string]*demoCSR             // the commercial requests waiting, by server id
	ca       *demoAuthority                  // signs the requests for the demo, made when first needed
	seq      int
}

// New returns a directory filled with fictitious data.
func New(now time.Time) *Directory {
	d := &Directory{domains: map[string]*admin.Domain{}, accounts: map[string]*admin.Account{},
		cos: map[string]*admin.COS{}, tokens: map[string]string{}, pending: map[string]string{}, groups: map[string]*admin.Group{}}
	def := d.addCOS("default", admin.Attrs{"description": {"Classe par défaut"}, "zimbraMailQuota": {"2147483648"},
		"zimbraPasswordMinLength": {"8"}, "zimbraFeatureCalendarEnabled": {"TRUE"}, "zimbraFeatureContactsEnabled": {"TRUE"},
		"zimbraFeatureBriefcasesEnabled": {"TRUE"}, "zimbraFeatureTasksEnabled": {"TRUE"}, "zimbraFeatureTwoFactorAuthAvailable": {"TRUE"},
		"zimbraFeatureTwoFactorAuthRequired": {"FALSE"}, "zimbraPasswordMaxAge": {"0"}, "zimbraPasswordLockoutEnabled": {"TRUE"},
		"zimbraPasswordLockoutMaxFailures": {"10"}, "zimbraPasswordLockoutDuration": {"1h"},
		"zimbraDumpsterEnabled": {"FALSE"}, "zimbraMailDumpsterLifetime": {"30d"}, "zimbraFeatureMailForwardingEnabled": {"TRUE"},
		"zimbraFeatureMobileSyncEnabled": {"FALSE"}})
	dir := d.addCOS("direction", admin.Attrs{"description": {"Direction : quota large, double authentification exigée"},
		"zimbraMailQuota": {"10737418240"}, "zimbraPasswordMinLength": {"12"}, "zimbraFeatureCalendarEnabled": {"TRUE"},
		"zimbraFeatureContactsEnabled": {"TRUE"}, "zimbraFeatureBriefcasesEnabled": {"TRUE"}, "zimbraFeatureTasksEnabled": {"TRUE"},
		"zimbraFeatureTwoFactorAuthAvailable": {"TRUE"}, "zimbraFeatureTwoFactorAuthRequired": {"TRUE"}, "zimbraPasswordMaxAge": {"0"},
		"zimbraPasswordLockoutEnabled": {"TRUE"}, "zimbraPasswordLockoutMaxFailures": {"5"}, "zimbraPasswordLockoutDuration": {"30m"},
		"zimbraDumpsterEnabled": {"TRUE"}, "zimbraMailDumpsterLifetime": {"90d"}, "zimbraFeatureMailForwardingEnabled": {"FALSE"},
		"zimbraFeatureMobileSyncEnabled": {"TRUE"}})
	created := now.Add(-400 * 24 * time.Hour).UTC().Format("20060102150405Z")
	d.addDomain("exemple.test", admin.Attrs{"description": {"Siège"}, "zimbraDomainStatus": {"active"},
		"zimbraDomainDefaultCOSId": {def.ID}, "zimbraCreateTimestamp": {created}})
	d.addDomain("filiale.test", admin.Attrs{"description": {"Filiale, administrée par délégation"}, "zimbraDomainStatus": {"active"},
		"zimbraDomainDefaultCOSId": {def.ID}, "zimbraDomainMaxAccounts": {"25"}, "zimbraCreateTimestamp": {created}})

	first := []string{"Camille", "Louis", "Inès", "Hugo", "Léa", "Gabriel", "Chloé", "Nathan", "Manon", "Jules",
		"Sarah", "Arthur", "Emma", "Raphaël", "Zoé", "Paul", "Alice", "Tom", "Lina", "Adam", "Jade", "Noah",
		"Louise", "Ethan", "Rose", "Malo", "Anna", "Sacha", "Clara", "Victor", "Lucie", "Mathis"}
	last := []string{"Bernard", "Martin", "Petit", "Robert", "Richard", "Durand", "Dubois", "Moreau", "Laurent", "Simon",
		"Michel", "Lefèvre", "Leroy", "Roux", "David", "Bertrand", "Morel", "Fournier", "Girard", "Bonnet", "Dupont",
		"Lambert", "Fontaine", "Rousseau", "Vincent", "Muller", "Faure", "André", "Mercier", "Blanc", "Guérin", "Boyer"}
	statuses := []string{"active", "active", "active", "active", "active", "active", "locked", "active", "closed", "active", "lockout"}
	for i := range len(first) {
		f, l := first[i%len(first)], last[(i*7)%len(last)]
		dom := "exemple.test"
		if i%4 == 3 {
			dom = "filiale.test"
		}
		name := strings.ToLower(ascii(f)+"."+ascii(l)) + "@" + dom
		cosID := def.ID
		if i%9 == 0 {
			cosID = dir.ID
		}
		a := admin.Attrs{"displayName": {f + " " + l}, "givenName": {f}, "sn": {l}, "zimbraAccountStatus": {statuses[i%len(statuses)]},
			"zimbraCOSId": {cosID}, "zimbraCreateTimestamp": {created},
			"zimbraLastLogonTimestamp": {now.Add(-time.Duration(i*13) * time.Hour).UTC().Format("20060102150405Z")}}
		if i%5 == 0 {
			a.Set("zimbraMailQuota", strconv.Itoa((i+1)*50<<20))
		}
		if i%6 == 1 {
			a["zimbraMailAlias"] = []string{strings.ToLower(ascii(f)) + "@" + dom}
		}
		if i%3 == 0 {
			// GetAccount says that the secret, the codes and the passwords exist, never their value.
			a.Set("zimbraTwoFactorAuthEnabled", "TRUE")
			a.Set("zimbraTwoFactorAuthSecret", "VALUE-BLOCKED")
			a.Set("zimbraTwoFactorAuthScratchCodes", "VALUE-BLOCKED")
			if i%6 == 0 {
				a.Set("zimbraAppSpecificPassword", "VALUE-BLOCKED")
			}
		}
		if i == 7 {
			// What remains of a second factor once disabled.
			a.Set("zimbraTwoFactorAuthTrustedDevices", "VALUE-BLOCKED")
		}
		d.addAccount(name, a)
	}
	d.addAccount("admin@exemple.test", admin.Attrs{"displayName": {"Administratrice"}, "zimbraAccountStatus": {"active"},
		"zimbraIsAdminAccount": {"TRUE"}, "zimbraCOSId": {dir.ID}, "zimbraTwoFactorAuthEnabled": {"TRUE"},
		"zimbraFeatureTwoFactorAuthRequired": {"TRUE"}, "zimbraCreateTimestamp": {created}})
	d.addAccount("sans2fa@exemple.test", admin.Attrs{"displayName": {"Admin sans second facteur"}, "zimbraAccountStatus": {"active"},
		"zimbraIsAdminAccount": {"TRUE"}, "zimbraCOSId": {def.ID}, "zimbraCreateTimestamp": {created}})
	d.addAccount("zcs-ng-exporter@exemple.test", admin.Attrs{"displayName": {"Prometheus exporter"}, "zimbraAccountStatus": {"active"},
		"zimbraIsDelegatedAdminAccount": {"TRUE"}, "zimbraIsSystemAccount": {"TRUE"}, "zimbraHideInGal": {"TRUE"},
		"zimbraCOSId": {def.ID}, "zimbraCreateTimestamp": {created}})
	d.addAccount("domaine@filiale.test", admin.Attrs{"displayName": {"Admin de la filiale"}, "zimbraAccountStatus": {"active"},
		"zimbraIsDelegatedAdminAccount": {"TRUE"}, "zimbraCOSId": {def.ID}, "zimbraTwoFactorAuthEnabled": {"TRUE"},
		"zimbraFeatureTwoFactorAuthRequired": {"TRUE"}, "zimbraDomainAdminMaxMailQuota": {strconv.Itoa(delegatedMaxQuota)},
		"zimbraCreateTimestamp": {created}})
	d.addAccount("assistance@exemple.test", admin.Attrs{"displayName": {"Assistance du siège"}, "zimbraAccountStatus": {"active"},
		"zimbraIsDelegatedAdminAccount": {"TRUE"}, "zimbraCOSId": {def.ID}, "zimbraTwoFactorAuthEnabled": {"TRUE"},
		"zimbraFeatureTwoFactorAuthRequired": {"TRUE"}, "zimbraCreateTimestamp": {created}})
	d.groups["support@exemple.test"] = &admin.Group{ID: d.id(), Name: "support@exemple.test",
		Attrs:   admin.Attrs{"zimbraIsAdminGroup": {"TRUE"}, "displayName": {"Rôle Assistance"}, "description": {"Réinitialiser un mot de passe, débloquer un compte"}},
		Members: []string{"assistance@exemple.test"}, Total: 1}
	d.seedGrants()
	d.seedQueues(now)
	d.seedSessions(now)
	d.seedServers()
	d.seedCertificates(now)
	return d
}

// ascii drops the accents of a demo name, for its address.
func ascii(s string) string {
	r := strings.NewReplacer("é", "e", "è", "e", "ë", "e", "ê", "e", "ï", "i", "î", "i", "ô", "o", "à", "a", "ç", "c", "É", "E")
	return r.Replace(s)
}

func (d *Directory) id() string {
	d.seq++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", d.seq)
}

func (d *Directory) addCOS(name string, a admin.Attrs) *admin.COS {
	c := &admin.COS{ID: d.id(), Name: name, Attrs: a}
	c.Attrs.Set("cn", name)
	d.cos[name] = c
	return c
}

func (d *Directory) addDomain(name string, a admin.Attrs) *admin.Domain {
	x := &admin.Domain{ID: d.id(), Name: name, Attrs: a}
	x.Attrs.Set("zimbraDomainName", name)
	d.domains[name] = x
	return x
}

func (d *Directory) addAccount(name string, a admin.Attrs) *admin.Account {
	x := &admin.Account{ID: d.id(), Name: name, Attrs: a}
	x.Attrs.Set("zimbraMailDeliveryAddress", name)
	x.Attrs.Set("zimbraId", x.ID)
	d.accounts[name] = x
	return x
}

// --- Sign-in ---

func newToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Login accepts any non-empty password for an administrator, like a server whose administrators
// would all share it: it is a demo.
func (d *Directory) Login(_ context.Context, account, password string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a := d.accounts[strings.ToLower(account)]
	if a == nil || password == "" || !(a.Attrs.Bool("zimbraIsAdminAccount") || a.Attrs.Bool("zimbraIsDelegatedAdminAccount")) {
		return "", admin.ErrCredentials
	}
	if a.Attrs.Get("zimbraAccountStatus") != "active" {
		return "", admin.ErrCredentials
	}
	t := newToken()
	if a.Attrs.Bool("zimbraTwoFactorAuthEnabled") && !a.Attrs.Bool("zimbraIsSystemAccount") {
		d.pending[t] = a.Name
		return "", &admin.SecondFactor{Token: t}
	}
	d.tokens[t] = a.Name
	return t, nil
}

func (d *Directory) LoginCode(_ context.Context, account, provisional, code string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	name, ok := d.pending[provisional]
	if !ok {
		return "", admin.ErrSession
	}
	if !strings.EqualFold(name, account) || code != Code {
		return "", admin.ErrCredentials
	}
	delete(d.pending, provisional)
	t := newToken()
	d.tokens[t] = name
	return t, nil
}

func (d *Directory) Logout(_ context.Context, token string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.tokens, token)
	return nil
}

// me returns the signed-in account, under the lock.
func (d *Directory) me(ctx context.Context) (*admin.Account, error) {
	name, ok := d.tokens[admin.Token(ctx)]
	if !ok {
		return nil, admin.ErrSession
	}
	a := d.accounts[name]
	if a == nil {
		return nil, admin.ErrSession
	}
	return a, nil
}

func (d *Directory) Whoami(ctx context.Context) (admin.Identity, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a, err := d.me(ctx)
	if err != nil {
		return admin.Identity{}, err
	}
	return admin.Identity{ID: a.ID, Name: a.Name, Global: a.Attrs.Bool("zimbraIsAdminAccount"),
		Delegated: a.Attrs.Bool("zimbraIsDelegatedAdminAccount"), System: a.Attrs.Bool("zimbraIsSystemAccount"), SystemRead: true,
		Locale: a.Attrs.Get("zimbraPrefLocale")}, nil
}

// --- Rights: what domainAdminRights gives, in short ---

var (
	domainAdminDomainPresets = []string{"createAccount", "listAccount", "listDomain", "getDomain", "createAlias", "deleteAlias", "countAccount"}
	domainAdminAccountPreset = []string{"getAccount", "listAccount", "setAccountPassword", "addAccountAlias", "removeAccountAlias", "renameAccount", "deleteAccount"}
	domainAdminAccountAttrs  = []string{"displayName", "givenName", "sn", "description", "zimbraAccountStatus", "zimbraCOSId",
		"zimbraMailQuota", "zimbraPasswordMustChange", "zimbraIsDelegatedAdminAccount", "zimbraAuthTokenValidityValue",
		"zimbraFeatureMobileSyncEnabled", "zimbraFeatureMailForwardingEnabled", "zimbraPrefMailForwardingAddress",
		"zimbraPrefMailLocalDeliveryDisabled", "zimbraMailForwardingAddress"}
	// zimbraDomainDefaultCOSId: on a class it may assign only, as ModifyDomain checks below.
	domainAdminDomainAttrs = []string{"description", "zimbraDomainDefaultCOSId"}
)

func global(a *admin.Account) bool { return a.Attrs.Bool("zimbraIsAdminAccount") }

func domainOf(name string) string {
	_, dom, _ := strings.Cut(name, "@")
	return dom
}

func refused(right, targetType, target string) error {
	return &admin.Refused{Reason: "permission denied: need right: " + right + " for " + targetType + " " + target}
}

func (d *Directory) Rights(ctx context.Context, targetType, target string) (admin.Rights, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return admin.Rights{}, err
	}
	if global(me) {
		return admin.AllRights, nil
	}
	r := admin.Rights{Known: true, Presets: map[string]bool{}, Set: map[string]bool{}, Get: map[string]bool{}}
	switch {
	case targetType == admin.TargetDomain && d.administers(me, target):
		// getDomain reads every attribute of the domain, zimbraACE included: viewGrants, as a VM showed.
		r.GetAll = true
		for _, p := range domainAdminDomainPresets {
			r.Presets[p] = true
		}
		for _, a := range domainAdminDomainAttrs {
			r.Set[a] = true
		}
	case targetType == admin.TargetAccount && d.administers(me, domainOf(target)):
		// getAccount, in domainAdminRights, reads every attribute of the account (getAttrs all).
		r.GetAll = true
		for _, p := range domainAdminAccountPreset {
			r.Presets[p] = true
		}
		for _, a := range domainAdminAccountAttrs {
			r.Set[a] = true
		}
		// The two-factor data ClearTwoFactorAuthData changes, and the setting of the application passwords: each asks its right, which
		// domainAdminRights does not give.
		for _, a := range append(slices.Clone(twoFactorAttrs), "zimbraFeatureAppSpecificPasswordsEnabled") {
			if d.holds(me.Name, admin.TargetDomain, domainOf(target), "set.account."+a) {
				r.Set[a] = true
			}
		}
	case targetType == admin.TargetDL && d.administers(me, domainOf(strings.ToLower(target))):
		// getDistributionList reads every attribute of the list; domainAdminDistributionListRights (listes.go).
		r.GetAll = true
		for _, p := range domainAdminDLPresets {
			r.Presets[p] = true
		}
		for _, a := range domainAdminDLAttrs {
			r.Set[a] = true
		}
	}
	return r, nil
}

// twoFactorAttrs: what ClearTwoFactorAuthData changes on an account, each asking its right.
var twoFactorAttrs = []string{"zimbraTwoFactorAuthEnabled", "zimbraTwoFactorAuthSecret", "zimbraTwoFactorAuthScratchCodes",
	"zimbraAppSpecificPassword", "zimbraTwoFactorAuthTrustedDevices"}

// holds: a grant of the right on the target, to the account or to an administrator group it belongs to,
// directly or through another group, and no refusal of the same right there among them.
func (d *Directory) holds(account, targetType, target, right string) bool {
	who := d.holders(account, admin.GranteeAccount)
	mine := func(g admin.Grant) bool {
		if t, ok := who[strings.ToLower(g.Grantee)]; !ok || t != g.GranteeType || g.Right != right || !sameTarget(g, targetType, target) {
			return false
		}
		gr := d.groups[strings.ToLower(g.Grantee)]
		return g.GranteeType != admin.GranteeGroup || (gr != nil && gr.AdminGroup())
	}
	return slices.ContainsFunc(d.grants, func(g admin.Grant) bool { return mine(g) && !g.Deny }) &&
		!slices.ContainsFunc(d.grants, func(g admin.Grant) bool { return mine(g) && g.Deny })
}

// administers: a global administrator, or one who holds domainAdminRights on the domain. What a
// delegated administrator of the demo may do on a domain and its entries follows from its grants, as
// on a server: its own, and its roles'.
func (d *Directory) administers(me *admin.Account, domain string) bool {
	return global(me) || d.holds(me.Name, admin.TargetDomain, domain, "domainAdminRights")
}

// mayAssign: assignCos on the class, which domainAdminCosRights holds, as setting zimbraCOSId asks.
func (d *Directory) mayAssign(me *admin.Account, c *admin.COS) bool {
	return global(me) || d.holds(me.Name, admin.TargetCOS, c.Name, "domainAdminCosRights") ||
		d.holds(me.Name, admin.TargetCOS, c.Name, "assignCos")
}

// quotaAllowed: what a delegated administrator may give as a quota, after its
// zimbraDomainAdminMaxMailQuota: unset, nothing; 0, anything; otherwise up to it, never unlimited.
func quotaAllowed(me *admin.Account, quota int64) bool {
	s := me.Attrs.Get("zimbraDomainAdminMaxMailQuota")
	ceiling, err := strconv.ParseInt(s, 10, 64)
	switch {
	case s == "" || err != nil:
		return false
	case ceiling == 0:
		return true
	}
	return quota != 0 && quota <= ceiling
}

// ClearTwoFactorAuth: a delegate needs, on the account's domain, the right to set each of the five
// attributes; never on a global administrator's account (HardRules).
func (d *Directory) ClearTwoFactorAuth(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	a := d.byID(id)
	if a == nil {
		return admin.ErrNotFound
	}
	if !global(me) {
		dom := domainOf(a.Name)
		denied := !d.administers(me, dom) || global(a)
		for _, n := range twoFactorAttrs {
			denied = denied || !d.holds(me.Name, admin.TargetDomain, dom, "set.account."+n)
		}
		if denied {
			return &admin.Refused{Reason: "permission denied: cannot set attrs on account " + a.Name}
		}
	}
	a.Attrs.Set("zimbraTwoFactorAuthEnabled", "FALSE")
	for _, n := range twoFactorAttrs[1:] {
		delete(a.Attrs, n)
	}
	return nil
}

// Reach: the demo's delegated administrator holds no right on the servers nor on the global
// configuration, as « Admin de domaine » does not.
func (d *Directory) Reach(ctx context.Context) (admin.Reach, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return admin.Reach{}, err
	}
	if global(me) {
		return admin.FullReach, nil
	}
	return admin.Reach{Known: true}, nil
}

// --- Domains ---

func (d *Directory) Domains(ctx context.Context) ([]admin.Domain, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	var out []admin.Domain
	for _, x := range d.domains {
		if d.administers(me, x.Name) {
			out = append(out, admin.Domain{ID: x.ID, Name: x.Name, Attrs: x.Attrs.Clone()})
		}
	}
	slices.SortFunc(out, func(a, b admin.Domain) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (d *Directory) Domain(ctx context.Context, name string) (*admin.Domain, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	x := d.domains[strings.ToLower(name)]
	if x == nil {
		return nil, admin.ErrNotFound
	}
	if !d.administers(me, x.Name) {
		return nil, refused("getDomain", "domain", x.Name)
	}
	return &admin.Domain{ID: x.ID, Name: x.Name, Attrs: x.Attrs.Clone()}, nil
}

func (d *Directory) CreateDomain(ctx context.Context, name string, attrs admin.Attrs) (*admin.Domain, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	if !global(me) {
		return nil, &admin.Refused{Reason: "permission denied: need right: createTopDomain"}
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if !strings.Contains(name, ".") || strings.ContainsAny(name, " @/") {
		return nil, &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "invalid domain name: " + name}
	}
	if d.domains[name] != nil {
		return nil, admin.ErrExists
	}
	a := attrs.Clone()
	if a.Get("zimbraDomainStatus") == "" {
		a.Set("zimbraDomainStatus", "active")
	}
	a.Set("zimbraCreateTimestamp", time.Now().UTC().Format("20060102150405Z"))
	x := d.addDomain(name, a)
	return &admin.Domain{ID: x.ID, Name: x.Name, Attrs: x.Attrs.Clone()}, nil
}

var domainStatuses = []string{"active", "maintenance", "locked", "closed", "suspended", "shutdown"}

func (d *Directory) ModifyDomain(ctx context.Context, id string, attrs admin.Attrs) (*admin.Domain, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	var x *admin.Domain
	for _, v := range d.domains {
		if v.ID == id {
			x = v
		}
	}
	if x == nil {
		return nil, admin.ErrNotFound
	}
	for n := range attrs {
		if !global(me) && (!d.administers(me, x.Name) || !slices.Contains(domainAdminDomainAttrs, n)) {
			return nil, &admin.Refused{Reason: "permission denied: cannot set attrs on domain " + x.Name}
		}
	}
	if c := attrs.Get("zimbraDomainDefaultCOSId"); c != "" {
		cos := d.cosByID(c)
		if cos == nil {
			return nil, &admin.Invalid{Code: "account.INVALID_ATTR_VALUE", Reason: "invalid COS id: " + c}
		}
		if !d.mayAssign(me, cos) {
			return nil, refused("assignCos", "cos", cos.Name)
		}
	}
	if s := attrs.Get("zimbraDomainStatus"); s != "" && !slices.Contains(domainStatuses, s) {
		return nil, &admin.Invalid{Code: "account.INVALID_ATTR_VALUE", Reason: "zimbraDomainStatus must be one of: " + strings.Join(domainStatuses, ",")}
	}
	if err := d.checkNumbers(attrs, "zimbraDomainMaxAccounts", "zimbraDomainAggregateQuota"); err != nil {
		return nil, err
	}
	apply(x.Attrs, attrs)
	return &admin.Domain{ID: x.ID, Name: x.Name, Attrs: x.Attrs.Clone()}, nil
}

// DeleteDomain deletes an empty domain, as LdapProvisioning.deleteDomain does: an entry left in it
// refuses the request; the empty alias domains that aim at it go with it; the configuration's
// default domain is emptied when it was this one. domainAdminRights gives no deleteDomain.
func (d *Directory) DeleteDomain(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	var x *admin.Domain
	for _, v := range d.domains {
		if v.ID == id {
			x = v
		}
	}
	if x == nil {
		return fmt.Errorf("%w (account.NO_SUCH_DOMAIN)", admin.ErrNotFound)
	}
	if !global(me) {
		return refused("deleteDomain", "domain", x.Name)
	}
	if x.Attrs.Get("zimbraDomainStatus") == "shutdown" {
		return &admin.Refused{Reason: "can not access domain, domain is in shutdown status"}
	}
	if left := d.entriesIn(x.Name); len(left) > 0 {
		return &admin.Invalid{Code: "account.DOMAIN_NOT_EMPTY",
			Reason: "domain not empty: " + x.Name + " (remaining entries: " + strings.Join(left, ", ") + ")"}
	}
	for name, v := range d.domains {
		if v.Attrs.Get("zimbraDomainAliasTargetId") == x.ID && len(d.entriesIn(name)) == 0 {
			delete(d.domains, name)
		}
	}
	delete(d.domains, x.Name)
	if strings.EqualFold(d.config.Get("zimbraDefaultDomainName"), x.Name) {
		delete(d.config, "zimbraDefaultDomainName")
	}
	return nil
}

// entriesIn names, sorted, at most five of the entries a domain still holds: accounts, aliases,
// groups. Zimbra names a few the same way.
func (d *Directory) entriesIn(domain string) []string {
	var out []string
	for _, a := range d.accounts {
		for _, n := range append([]string{a.Name}, a.Attrs.All("zimbraMailAlias")...) {
			if domainOf(n) == domain {
				out = append(out, n)
			}
		}
	}
	for n := range d.groups {
		if domainOf(n) == domain {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out[:min(len(out), 5)]
}

func (d *Directory) checkNumbers(attrs admin.Attrs, names ...string) error {
	for _, n := range names {
		if v := attrs.Get(n); v != "" {
			if _, err := strconv.ParseInt(v, 10, 64); err != nil {
				return &admin.Invalid{Code: "account.INVALID_ATTR_VALUE", Reason: n + " must be a valid long: " + v}
			}
		}
	}
	return nil
}

// apply writes attributes the way Zimbra does: an empty value unsets.
func apply(dst, src admin.Attrs) {
	for n, v := range src {
		if len(v) == 0 || (len(v) == 1 && v[0] == "") {
			delete(dst, n)
			continue
		}
		dst[n] = slices.Clone(v)
	}
}

// --- Accounts ---

func (d *Directory) Accounts(ctx context.Context, domain, query string, offset, limit int) (admin.AccountPage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return admin.AccountPage{}, err
	}
	if domain != "" && !d.administers(me, domain) {
		// SearchDirectory skips the entries it may not list: no refusal, an empty answer.
		return admin.AccountPage{}, nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var all []admin.Account
	for _, a := range d.accounts {
		// No domain: every domain the caller may list, none of the others.
		if domain != "" && domainOf(a.Name) != domain || domain == "" && !d.administers(me, domainOf(a.Name)) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(a.Name+" "+a.Attrs.Get("displayName")+" "+strings.Join(a.Attrs.All("zimbraMailAlias"), " ")), q) {
			continue
		}
		all = append(all, admin.Account{ID: a.ID, Name: a.Name, Attrs: a.Attrs.Clone()})
	}
	slices.SortFunc(all, func(a, b admin.Account) int { return strings.Compare(a.Name, b.Name) })
	p := admin.AccountPage{Total: len(all)}
	if offset < len(all) {
		end := min(len(all), offset+limit)
		p.Accounts = all[offset:end]
		p.More = end < len(all)
	}
	return p, nil
}

func (d *Directory) account(me *admin.Account, name, right string) (*admin.Account, error) {
	a := d.accounts[strings.ToLower(name)]
	if a == nil {
		return nil, admin.ErrNotFound
	}
	if !d.administers(me, domainOf(a.Name)) {
		return nil, refused(right, "account", a.Name)
	}
	return a, nil
}

func (d *Directory) byID(id string) *admin.Account {
	for _, a := range d.accounts {
		if a.ID == id {
			return a
		}
	}
	return nil
}

func (d *Directory) Account(ctx context.Context, name string) (*admin.Account, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	a, err := d.account(me, name, "getAccount")
	if err != nil {
		return nil, err
	}
	return &admin.Account{ID: a.ID, Name: a.Name, Attrs: a.Attrs.Clone()}, nil
}

var accountStatuses = []string{"active", "maintenance", "locked", "closed", "lockout", "pending"}

func (d *Directory) CreateAccount(ctx context.Context, name, password string, attrs admin.Attrs) (*admin.Account, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	name = strings.ToLower(strings.TrimSpace(name))
	local, dom, ok := strings.Cut(name, "@")
	if !ok || local == "" || strings.ContainsAny(local, " ()<>,;:\\\"[]") {
		return nil, &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "invalid email address: " + name}
	}
	x := d.domains[dom]
	if x == nil {
		return nil, fmt.Errorf("%w (account.NO_SUCH_DOMAIN)", admin.ErrNotFound)
	}
	if !d.administers(me, dom) {
		return nil, refused("createAccount", "domain", dom)
	}
	if d.accounts[name] != nil || d.aliasOwner(name) != nil || d.groups[name] != nil {
		return nil, admin.ErrExists
	}
	if max, _ := strconv.Atoi(x.Attrs.Get("zimbraDomainMaxAccounts")); max > 0 {
		n := 0
		for _, a := range d.accounts {
			if domainOf(a.Name) == dom {
				n++
			}
		}
		if n >= max {
			return nil, &admin.Invalid{Code: "account.TOO_MANY_ACCOUNTS", Reason: "number of accounts reached the limit: domain=" + dom + " (" + strconv.Itoa(max) + ")"}
		}
	}
	if err := d.checkAccountAttrs(me, nil, attrs); err != nil {
		return nil, err
	}
	a := attrs.Clone()
	if a.Get("zimbraCOSId") == "" {
		a.Set("zimbraCOSId", x.Attrs.Get("zimbraDomainDefaultCOSId"))
	}
	if password != "" {
		if err := d.checkPassword(a.Get("zimbraCOSId"), password); err != nil {
			return nil, err
		}
	}
	if a.Get("zimbraAccountStatus") == "" {
		a.Set("zimbraAccountStatus", "active")
	}
	a.Set("zimbraCreateTimestamp", time.Now().UTC().Format("20060102150405Z"))
	n := d.addAccount(name, a)
	return &admin.Account{ID: n.ID, Name: n.Name, Attrs: n.Attrs.Clone()}, nil
}

// checkAccountAttrs is the part of ModifyAccount's checks the demo plays: rights on attributes,
// values of the status, the delegated administrator's quota ceiling.
func (d *Directory) checkAccountAttrs(me, target *admin.Account, attrs admin.Attrs) error {
	if !global(me) {
		for n := range attrs {
			// What domainAdminRights does not give is set only under its own right, granted on the account's domain.
			granted := target != nil && n == "zimbraFeatureAppSpecificPasswordsEnabled" &&
				d.holds(me.Name, admin.TargetDomain, domainOf(target.Name), "set.account."+n)
			if !slices.Contains(domainAdminAccountAttrs, n) && !granted {
				t := ""
				if target != nil {
					t = target.Name
				}
				return &admin.Refused{Reason: "permission denied: cannot set attrs on account " + t}
			}
		}
	}
	if s := attrs.Get("zimbraAccountStatus"); s != "" && !slices.Contains(accountStatuses, s) {
		return &admin.Invalid{Code: "account.INVALID_ATTR_VALUE", Reason: "zimbraAccountStatus must be one of: " + strings.Join(accountStatuses, ",")}
	}
	if c := attrs.Get("zimbraCOSId"); c != "" {
		cos := d.cosByID(c)
		if cos == nil {
			return &admin.Invalid{Code: "account.INVALID_ATTR_VALUE", Reason: "invalid COS id: " + c}
		}
		if !d.mayAssign(me, cos) {
			return refused("assignCos", "cos", cos.Name)
		}
	}
	if err := d.checkNumbers(attrs, "zimbraMailQuota"); err != nil {
		return err
	}
	if q, ok := attrs["zimbraMailQuota"]; ok && !global(me) {
		v, _ := strconv.ParseInt(strings.Join(q, ""), 10, 64)
		if !quotaAllowed(me, v) {
			return &admin.Refused{Reason: "can not modify mail quota, domain admin can only modify quota if zimbraDomainAdminMaxMailQuota is set to 0 or set to a certain value and quota is less than that value."}
		}
	}
	return nil
}

func (d *Directory) checkPassword(cosID, password string) error {
	min := 6
	if c := d.cosByID(cosID); c != nil {
		if n, err := strconv.Atoi(c.Attrs.Get("zimbraPasswordMinLength")); err == nil {
			min = n
		}
	}
	if len([]rune(password)) < min {
		return &admin.Invalid{Code: "account.INVALID_PASSWORD", Reason: "too short: must be at least " + strconv.Itoa(min) + " characters"}
	}
	return nil
}

func (d *Directory) ModifyAccount(ctx context.Context, id string, attrs admin.Attrs) (*admin.Account, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	a := d.byID(id)
	if a == nil {
		return nil, admin.ErrNotFound
	}
	if !d.administers(me, domainOf(a.Name)) {
		return nil, &admin.Refused{Reason: "permission denied: cannot set attrs on account " + a.Name}
	}
	if err := d.checkAccountAttrs(me, a, attrs); err != nil {
		return nil, err
	}
	// The AccountStatus callback of Zimbra: back to active, the lockout is forgotten.
	if attrs.Get("zimbraAccountStatus") == "active" && a.Attrs.Get("zimbraAccountStatus") == "lockout" {
		delete(a.Attrs, "zimbraPasswordLockoutFailureTime")
		delete(a.Attrs, "zimbraPasswordLockoutLockedTime")
	}
	// A new validity value: the tokens of the account no longer open anything.
	if _, ok := attrs["zimbraAuthTokenValidityValue"]; ok {
		d.endTokens(a.Name)
	}
	apply(a.Attrs, attrs)
	return &admin.Account{ID: a.ID, Name: a.Name, Attrs: a.Attrs.Clone()}, nil
}

func (d *Directory) SetPassword(ctx context.Context, id, password string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	a := d.byID(id)
	if a == nil {
		return admin.ErrNotFound
	}
	if !d.administers(me, domainOf(a.Name)) {
		return refused("setAccountPassword", "account", a.Name)
	}
	if err := d.checkPassword(d.effectiveCOS(a), password); err != nil {
		return err
	}
	// As Zimbra does: a new password ends every token of the account, the caller's own included.
	d.endTokens(a.Name)
	return nil
}

// endTokens ends what an account has opened, under the lock: IMAP sessions hold no token.
func (d *Directory) endTokens(name string) {
	for t, n := range d.tokens {
		if n == name {
			delete(d.tokens, t)
		}
	}
	d.sessions = slices.DeleteFunc(d.sessions, func(s demoSession) bool { return s.Account == name && s.Type != "imap" })
}

// effectiveCOS is the account's class, or its domain's when it has none.
func (d *Directory) effectiveCOS(a *admin.Account) string {
	if c := a.Attrs.Get("zimbraCOSId"); c != "" {
		return c
	}
	if x := d.domains[domainOf(a.Name)]; x != nil {
		return x.Attrs.Get("zimbraDomainDefaultCOSId")
	}
	return ""
}

func (d *Directory) aliasOwner(alias string) *admin.Account {
	for _, a := range d.accounts {
		if slices.Contains(a.Attrs.All("zimbraMailAlias"), alias) {
			return a
		}
	}
	return nil
}

func (d *Directory) AddAlias(ctx context.Context, id, alias string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	a := d.byID(id)
	if a == nil {
		return admin.ErrNotFound
	}
	alias = strings.ToLower(strings.TrimSpace(alias))
	local, dom, ok := strings.Cut(alias, "@")
	if !ok || local == "" {
		return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "invalid alias: " + alias}
	}
	if d.domains[dom] == nil {
		return fmt.Errorf("%w (account.NO_SUCH_DOMAIN)", admin.ErrNotFound)
	}
	// Two rights, on two targets: addAccountAlias on the account, createAlias in the alias domain.
	if !d.administers(me, domainOf(a.Name)) {
		return refused("addAccountAlias", "account", a.Name)
	}
	if !d.administers(me, dom) {
		return refused("createAlias", "domain", dom)
	}
	if d.accounts[alias] != nil || d.aliasOwner(alias) != nil {
		return admin.ErrExists
	}
	a.Attrs["zimbraMailAlias"] = append(a.Attrs["zimbraMailAlias"], alias)
	return nil
}

func (d *Directory) RemoveAlias(ctx context.Context, id, alias string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	a := d.byID(id)
	if a == nil {
		return admin.ErrNotFound
	}
	if !global(me) && (!d.administers(me, domainOf(a.Name)) || !d.administers(me, domainOf(alias))) {
		return refused("removeAccountAlias", "account", a.Name)
	}
	l := a.Attrs["zimbraMailAlias"]
	i := slices.Index(l, alias)
	if i < 0 {
		return fmt.Errorf("%w (account.NO_SUCH_ALIAS)", admin.ErrNotFound)
	}
	a.Attrs["zimbraMailAlias"] = slices.Delete(slices.Clone(l), i, i+1)
	if len(a.Attrs["zimbraMailAlias"]) == 0 {
		delete(a.Attrs, "zimbraMailAlias")
	}
	return nil
}

// DeleteAccount deletes an account, as LdapProvisioning.deleteAccount does: it leaves its groups,
// its aliases go with it, the grants it held are revoked, and its tokens open nothing any more.
// Zimbra refuses neither one's own account nor the last global administrator; a delegated
// administrator never touches a global administrator's account (HardRules).
func (d *Directory) DeleteAccount(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	a := d.byID(id)
	if a == nil {
		return fmt.Errorf("%w (account.NO_SUCH_ACCOUNT)", admin.ErrNotFound)
	}
	if !global(me) && (!d.administers(me, domainOf(a.Name)) || global(a)) {
		return refused("deleteAccount", "account", a.Name)
	}
	delete(d.accounts, a.Name)
	addrs := append([]string{a.Name}, a.Attrs.All("zimbraMailAlias")...)
	for _, g := range d.groups {
		n := len(g.Members)
		g.Members = slices.DeleteFunc(g.Members, func(m string) bool { return slices.Contains(addrs, m) })
		g.Total -= n - len(g.Members)
	}
	d.grants = slices.DeleteFunc(d.grants, func(g admin.Grant) bool {
		return g.GranteeType == admin.GranteeAccount && (g.GranteeID == a.ID || g.Grantee == a.Name)
	})
	d.renameHolders(a.Name, "")
	return nil
}

// RenameAccount renames an account, as LdapProvisioning.renameAccount does: the old address is not
// kept; to another domain, the aliases of the old one go along with their local part; the groups
// follow. renameAccount on the account, createAccount in the new domain. The tokens stay valid: a
// Zimbra token names its account by its id.
func (d *Directory) RenameAccount(ctx context.Context, id, newName string) (*admin.Account, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	a := d.byID(id)
	if a == nil {
		return nil, fmt.Errorf("%w (account.NO_SUCH_ACCOUNT)", admin.ErrNotFound)
	}
	newName = strings.ToLower(strings.TrimSpace(newName))
	local, dom, ok := strings.Cut(newName, "@")
	if !ok || local == "" || strings.ContainsAny(local, " ()<>,;:\\\"[]") || strings.Contains(dom, "@") {
		return nil, &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "bad value for newName"}
	}
	if d.domains[dom] == nil {
		return nil, fmt.Errorf("%w (account.NO_SUCH_DOMAIN)", admin.ErrNotFound)
	}
	if !global(me) && (!d.administers(me, domainOf(a.Name)) || global(a)) {
		return nil, refused("renameAccount", "account", a.Name)
	}
	if !d.administers(me, dom) {
		return nil, refused("createAccount", "domain", dom)
	}
	old, oldDom := a.Name, domainOf(a.Name)
	if d.accounts[newName] != nil || d.aliasOwner(newName) != nil || d.groups[newName] != nil {
		return nil, fmt.Errorf("%w (account.ACCOUNT_EXISTS)", admin.ErrExists)
	}
	moved := map[string]string{old: newName}
	var aliases []string
	for _, al := range a.Attrs.All("zimbraMailAlias") {
		if l, ad, _ := strings.Cut(al, "@"); ad == oldDom && dom != oldDom {
			moved[al] = l + "@" + dom
			if d.accounts[moved[al]] != nil || d.aliasOwner(moved[al]) != nil {
				return nil, fmt.Errorf("%w (account.ALIAS_EXISTS)", admin.ErrExists)
			}
			al = moved[al]
		}
		aliases = append(aliases, al)
	}
	delete(d.accounts, old)
	a.Name = newName
	a.Attrs.Set("zimbraMailDeliveryAddress", newName)
	if len(aliases) > 0 {
		a.Attrs["zimbraMailAlias"] = aliases
	}
	d.accounts[newName] = a
	for _, g := range d.groups {
		for i, m := range g.Members {
			if n, ok := moved[m]; ok {
				g.Members[i] = n
			}
		}
	}
	for i := range d.grants {
		if d.grants[i].GranteeType == admin.GranteeAccount && d.grants[i].Grantee == old {
			d.grants[i].Grantee = newName
		}
	}
	d.renameHolders(old, newName)
	return &admin.Account{ID: a.ID, Name: a.Name, Attrs: a.Attrs.Clone()}, nil
}

// renameHolders gives the demo's tokens and sessions of an account its new name, or ends them when
// the name is empty: the account is gone.
func (d *Directory) renameHolders(old, name string) {
	for _, m := range []map[string]string{d.tokens, d.pending} {
		for t, n := range m {
			if n != old {
				continue
			}
			if name == "" {
				delete(m, t)
			} else {
				m[t] = name
			}
		}
	}
	if name == "" {
		d.sessions = slices.DeleteFunc(d.sessions, func(s demoSession) bool { return s.Account == old })
		return
	}
	for i := range d.sessions {
		if d.sessions[i].Account == old {
			d.sessions[i].Account = name
		}
	}
}

// DomainEntries lists a domain as SearchDirectory does: its accounts, its groups, and the aliases
// that carry its name, whatever their target. The demo has no calendar resource. A delegated
// administrator lists only their domain: the search skips the rest, without refusing.
func (d *Directory) DomainEntries(ctx context.Context, domain string, limit int) ([]admin.Entry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	if !d.administers(me, domain) {
		return nil, nil
	}
	var out []admin.Entry
	aliases := func(target, kind, id string, a admin.Attrs) {
		for _, al := range a.All("zimbraMailAlias") {
			if domainOf(al) == domain {
				out = append(out, admin.Entry{Kind: admin.EntryAlias, Name: al, Attrs: admin.Attrs{"zimbraAliasTargetId": {id}},
					TargetName: target, TargetType: kind, TargetID: id})
			}
		}
	}
	for _, a := range d.accounts {
		if domainOf(a.Name) == domain {
			out = append(out, admin.Entry{Kind: admin.EntryAccount, ID: a.ID, Name: a.Name, Attrs: a.Attrs.Clone()})
		}
		aliases(a.Name, "account", a.ID, a.Attrs)
	}
	for _, g := range d.groups {
		if domainOf(g.Name) == domain {
			out = append(out, admin.Entry{Kind: admin.EntryGroup, ID: g.ID, Name: g.Name, Attrs: g.Attrs.Clone()})
		}
		aliases(g.Name, "dl", g.ID, g.Attrs)
	}
	if len(out) > limit {
		return nil, admin.ErrTooMany
	}
	slices.SortFunc(out, func(a, b admin.Entry) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// DeleteResource: the demo has no calendar resource.
func (d *Directory) DeleteResource(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, err := d.me(ctx); err != nil {
		return err
	}
	return fmt.Errorf("%w (account.NO_SUCH_CALENDAR_RESOURCE)", admin.ErrNotFound)
}

// DeleteGroup deletes a group as LdapProvisioning.deleteDistributionList does: it leaves the
// groups it belonged to, its aliases go with it, the grants it held are revoked.
func (d *Directory) DeleteGroup(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	g := d.groupByID(id)
	if g == nil {
		return fmt.Errorf("%w (account.NO_SUCH_DISTRIBUTION_LIST)", admin.ErrNotFound)
	}
	if !d.administers(me, domainOf(g.Name)) {
		return refused("deleteDistributionList", "dl", g.Name)
	}
	delete(d.groups, g.Name)
	addrs := append([]string{g.Name}, g.Attrs.All("zimbraMailAlias")...)
	for _, o := range d.groups {
		n := len(o.Members)
		o.Members = slices.DeleteFunc(o.Members, func(m string) bool { return slices.Contains(addrs, m) })
		o.Total -= n - len(o.Members)
	}
	d.grants = slices.DeleteFunc(d.grants, func(x admin.Grant) bool {
		return x.GranteeType == admin.GranteeGroup && (x.GranteeID == g.ID || x.Grantee == g.Name)
	})
	return nil
}

// RemoveGroupAlias removes an alias of a group: removeDistributionListAlias on the group,
// deleteAlias in the alias's domain.
func (d *Directory) RemoveGroupAlias(ctx context.Context, id, alias string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	g := d.groupByID(id)
	if g == nil {
		return fmt.Errorf("%w (account.NO_SUCH_DISTRIBUTION_LIST)", admin.ErrNotFound)
	}
	if !global(me) && (!d.administers(me, domainOf(g.Name)) || !d.administers(me, domainOf(alias))) {
		return refused("removeDistributionListAlias", "dl", g.Name)
	}
	l := g.Attrs["zimbraMailAlias"]
	i := slices.Index(l, alias)
	if i < 0 {
		return fmt.Errorf("%w (account.NO_SUCH_ALIAS)", admin.ErrNotFound)
	}
	g.Attrs["zimbraMailAlias"] = slices.Delete(slices.Clone(l), i, i+1)
	if len(g.Attrs["zimbraMailAlias"]) == 0 {
		delete(g.Attrs, "zimbraMailAlias")
	}
	return nil
}

// --- Classes of service ---

func (d *Directory) cosByID(id string) *admin.COS {
	for _, c := range d.cos {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// visibleCOS: a delegated administrator sees the classes it holds domainAdminCosRights on, its own
// grant or its roles'.
func (d *Directory) visibleCOS(me *admin.Account, c *admin.COS) bool {
	return global(me) || d.holds(me.Name, admin.TargetCOS, c.Name, "domainAdminCosRights")
}

func (d *Directory) AllCOS(ctx context.Context) ([]admin.COS, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	var out []admin.COS
	for _, c := range d.cos {
		if d.visibleCOS(me, c) {
			out = append(out, admin.COS{ID: c.ID, Name: c.Name, Attrs: c.Attrs.Clone()})
		}
	}
	slices.SortFunc(out, func(a, b admin.COS) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (d *Directory) COS(ctx context.Context, name string) (*admin.COS, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	c := d.cos[strings.ToLower(name)]
	if c == nil {
		return nil, admin.ErrNotFound
	}
	if !d.visibleCOS(me, c) {
		return nil, refused("getCos", "cos", c.Name)
	}
	return &admin.COS{ID: c.ID, Name: c.Name, Attrs: c.Attrs.Clone()}, nil
}

func (d *Directory) ModifyCOS(ctx context.Context, id string, attrs admin.Attrs) (*admin.COS, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	c := d.cosByID(id)
	if c == nil {
		return nil, admin.ErrNotFound
	}
	if !global(me) {
		return nil, &admin.Refused{Reason: "permission denied: cannot set attrs on cos " + c.Name}
	}
	if err := d.checkNumbers(attrs, "zimbraMailQuota", "zimbraPasswordMinLength"); err != nil {
		return nil, err
	}
	apply(c.Attrs, attrs)
	return &admin.COS{ID: c.ID, Name: c.Name, Attrs: c.Attrs.Clone()}, nil
}

func (d *Directory) RenameCOS(ctx context.Context, id, newName string) (*admin.COS, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	if !global(me) {
		return nil, &admin.Refused{Reason: "permission denied: need right: renameCos"}
	}
	c := d.cosByID(id)
	if c == nil {
		return nil, admin.ErrNotFound
	}
	newName = strings.ToLower(strings.TrimSpace(newName))
	if newName == "" || strings.ContainsAny(newName, " @/") {
		return nil, &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "invalid cos name: " + newName}
	}
	if d.cos[newName] != nil {
		return nil, admin.ErrExists
	}
	// A grant is on the entry, which keeps its identity: it follows the new name.
	for i := range d.grants {
		if sameTarget(d.grants[i], admin.TargetCOS, c.Name) {
			d.grants[i].Target = newName
		}
	}
	delete(d.cos, c.Name)
	c.Name = newName
	c.Attrs.Set("cn", newName)
	d.cos[newName] = c
	return &admin.COS{ID: c.ID, Name: c.Name, Attrs: c.Attrs.Clone()}, nil
}

func (d *Directory) DeleteCOS(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	if !global(me) {
		return &admin.Refused{Reason: "permission denied: need right: deleteCos"}
	}
	c := d.cosByID(id)
	if c == nil {
		return admin.ErrNotFound
	}
	delete(d.cos, c.Name)
	return nil
}

// COSHolders: the accounts whose zimbraCOSId is the class, counted up to limit, and the domains whose
// default class it is.
func (d *Directory) COSHolders(ctx context.Context, id string, limit int) (admin.COSHolders, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return admin.COSHolders{}, err
	}
	var h admin.COSHolders
	for _, a := range d.accounts {
		// What the caller's token may list: a delegated administrator sees its own domains only.
		if a.Attrs.Get("zimbraCOSId") == id && d.administers(me, domainOf(a.Name)) {
			h.Accounts++
		}
	}
	if h.Accounts > limit {
		h.More, h.Accounts = true, limit
	}
	for _, x := range d.domains {
		if (x.Attrs.Get("zimbraDomainDefaultCOSId") == id || x.Attrs.Get("zimbraDomainDefaultExternalUserCOSId") == id) && d.administers(me, x.Name) {
			h.Domains = append(h.Domains, x.Name)
		}
	}
	slices.Sort(h.Domains)
	return h, nil
}

func (d *Directory) CopyCOS(ctx context.Context, source, name string) (*admin.COS, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	if !global(me) {
		return nil, &admin.Refused{Reason: "permission denied: need right: createCos"}
	}
	src := d.cos[strings.ToLower(source)]
	if src == nil {
		return nil, admin.ErrNotFound
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || strings.ContainsAny(name, " @/") {
		return nil, &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "invalid cos name: " + name}
	}
	if d.cos[name] != nil {
		return nil, admin.ErrExists
	}
	c := d.addCOS(name, src.Attrs.Clone())
	c.Attrs.Set("cn", name)
	return &admin.COS{ID: c.ID, Name: c.Name, Attrs: c.Attrs.Clone()}, nil
}

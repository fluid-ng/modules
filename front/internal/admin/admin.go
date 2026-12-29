// SPDX-License-Identifier: AGPL-3.0-or-later

// Package admin is the administration console's view of a Zimbra directory: domains, accounts,
// classes of service, and the rights the signed-in administrator holds on them.
//
// The server judges every request. Nothing here grants or checks a right: Rights only tells the
// console what to show, and a refusal from the server comes back as ErrRefused.
package admin

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Attrs holds LDAP attributes, multi-valued, as Zimbra returns them.
type Attrs map[string][]string

// Get returns the first value of an attribute, or "".
func (a Attrs) Get(name string) string {
	if v := a[name]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// All returns every value of an attribute.
func (a Attrs) All(name string) []string { return a[name] }

// Bool reads a Zimbra boolean (TRUE/FALSE).
func (a Attrs) Bool(name string) bool { return strings.EqualFold(a.Get(name), "TRUE") }

// Set replaces an attribute with one value. An empty value unsets it, as Zimbra does.
func (a Attrs) Set(name, value string) { a[name] = []string{value} }

// Clone returns a copy that can be changed without touching the original.
func (a Attrs) Clone() Attrs {
	c := make(Attrs, len(a))
	for k, v := range a {
		c[k] = slices.Clone(v)
	}
	return c
}

// Domain is a Zimbra domain.
type Domain struct {
	ID     string
	Name   string
	Attrs  Attrs
	Denied []string // the attributes the server did not show
}

// Account is a Zimbra account.
type Account struct {
	ID    string
	Name  string
	Attrs Attrs
}

// Aliases returns the account's aliases (zimbraMailAlias), without its main address.
func (a Account) Aliases() []string {
	var out []string
	for _, v := range a.Attrs.All("zimbraMailAlias") {
		if !strings.EqualFold(v, a.Name) {
			out = append(out, v)
		}
	}
	return out
}

// COSHolders is what holds a class of service.
type COSHolders struct {
	Accounts int      // accounts and resources, up to the limit asked
	More     bool     // more than the limit
	Domains  []string // domains that name the class as a default, or in a quota
}

// Held says whether anything holds the class.
func (h COSHolders) Held() bool { return h.Accounts > 0 || h.More || len(h.Domains) > 0 }

// COS is a class of service.
type COS struct {
	ID    string
	Name  string
	Attrs Attrs
}

// Entry is what a domain holds, as DomainEntries lists it.
type Entry struct {
	Kind  string // EntryAccount, EntryResource, EntryGroup, EntryAlias
	ID    string
	Name  string
	Attrs Attrs
	// What an alias aims at, as the server names it: its address, its type (account, calresource,
	// dl, group) and its id (zimbraAliasTargetId). A target that is gone leaves them empty.
	TargetName, TargetType, TargetID string
}

// The kinds of Entry.
const (
	EntryAccount  = "account"
	EntryResource = "resource"
	EntryGroup    = "group"
	EntryAlias    = "alias"
)

// AccountPage is one page of a search in a domain.
type AccountPage struct {
	Accounts []Account
	Total    int  // as counted by the server
	More     bool // more results after this page
}

// Identity is who the server says is signed in. It never comes from what the browser sent.
type Identity struct {
	ID        string
	Name      string
	Global    bool // zimbraIsAdminAccount: the server checks no ACL for this account
	Delegated bool // zimbraIsDelegatedAdminAccount
	System    bool // zimbraIsSystemAccount: refused by the console whatever its rights
	// SystemRead: the attribute was read. An administrator with few rights may not read its own, and System then stays
	// false as on any failure: false is then no answer, and the console does not take it for one.
	SystemRead bool
	Locale     string // zimbraPrefLocale, the effective one: the language of the console for this account; "" when not told
}

// Rights are the effective rights of the signed-in administrator on one target, as the server
// computed them (GetEffectiveRightsRequest). Known is false when the server would not say: the
// console then shows everything and lets the server refuse.
type Rights struct {
	Known   bool
	Presets map[string]bool
	SetAll  bool
	Set     map[string]bool
	GetAll  bool
	Get     map[string]bool
}

// Can tells whether a preset right (createAccount, setAccountPassword…) is held. « * » stands for
// all of them: a global administrator's.
func (r Rights) Can(right string) bool { return !r.Known || r.Presets[right] || r.Presets["*"] }

// CanSet tells whether an attribute can be modified.
func (r Rights) CanSet(attr string) bool { return !r.Known || r.SetAll || r.Set[attr] }

// CanSetAll tells whether every attribute can be modified: what modifyAccount, modifyDomain and the
// like give.
func (r Rights) CanSetAll() bool { return !r.Known || r.SetAll }

// ViewGrants tells whether the grants of the target can be read. viewGrants is not a preset right
// but a getAttrs one, on zimbraACE (zimbra-rights.xml): GetEffectiveRights never lists it among the
// preset rights, and a domain administrator holds it through getDomain, which reads every attribute.
func (r Rights) ViewGrants() bool {
	return !r.Known || r.Presets["*"] || r.Presets["viewGrants"] || r.GetAll || r.Get["zimbraACE"]
}

// AllRights is what a global administrator holds.
var AllRights = Rights{Known: true, SetAll: true, GetAll: true, Presets: map[string]bool{"*": true}}

// Reach is what the server-wide entries of the menu need, read once at sign-in from the effective
// rights of the signed-in administrator on every target (GetAllEffectiveRightsRequest): a right held on
// one server at least, or an attribute of the global configuration to read. Known is false when the
// server would not say: the menu then shows every entry, and the server judges each page.
type Reach struct {
	Known         bool
	ListServer    bool // listServer: servers, certificates
	ServiceStatus bool // getServiceStatus: services
	MailQueue     bool // manageMailQueue: the queues, which reading needs
	ReadConfig    bool // the global configuration
}

// FullReach is a global administrator's.
var FullReach = Reach{Known: true, ListServer: true, ServiceStatus: true, MailQueue: true, ReadConfig: true}

// The entries of the menu: each is shown unless the server said the right is missing.
func (r Reach) Servers() bool  { return !r.Known || r.ListServer }
func (r Reach) Services() bool { return !r.Known || r.ServiceStatus }
func (r Reach) Queues() bool   { return !r.Known || r.MailQueue }
func (r Reach) Config() bool   { return !r.Known || r.ReadConfig }

// Target types for Rights, as Zimbra names them.
const (
	TargetGlobal  = "global"
	TargetDomain  = "domain"
	TargetAccount = "account"
	TargetCOS     = "cos"
	TargetServer  = "server"
	TargetDL      = "dl"
)

// Directory is what the console asks of Zimbra. The administrator's token travels in the
// context (WithToken), never in the arguments.
type Directory interface {
	// Login checks a password. With a second factor, it returns a *SecondFactor error holding a
	// provisional token, which opens nothing until LoginCode.
	Login(ctx context.Context, account, password string) (string, error)
	LoginCode(ctx context.Context, account, provisional, code string) (string, error)
	Logout(ctx context.Context, token string) error
	Whoami(ctx context.Context) (Identity, error)

	Rights(ctx context.Context, targetType, target string) (Rights, error)

	Domains(ctx context.Context) ([]Domain, error)
	Domain(ctx context.Context, name string) (*Domain, error)
	CreateDomain(ctx context.Context, name string, attrs Attrs) (*Domain, error)
	ModifyDomain(ctx context.Context, id string, attrs Attrs) (*Domain, error)
	// DeleteDomain deletes a domain, by its id (DeleteDomainRequest; deleteDomain). The server refuses
	// a domain that still holds an entry (account.DOMAIN_NOT_EMPTY).
	DeleteDomain(ctx context.Context, id string) error

	Accounts(ctx context.Context, domain, query string, offset, limit int) (AccountPage, error)
	Account(ctx context.Context, name string) (*Account, error)
	CreateAccount(ctx context.Context, name, password string, attrs Attrs) (*Account, error)
	ModifyAccount(ctx context.Context, id string, attrs Attrs) (*Account, error)
	SetPassword(ctx context.Context, id, password string) error
	AddAlias(ctx context.Context, id, alias string) error
	RemoveAlias(ctx context.Context, id, alias string) error
	// DeleteAccount deletes an account and its mailbox, by its id (DeleteAccountRequest; deleteAccount).
	// The server relays it to the mailbox's server; the account leaves its lists, its aliases go.
	DeleteAccount(ctx context.Context, id string) error
	// RenameAccount gives an account a new address, by its id (RenameAccountRequest; renameAccount on
	// the account, createAccount in the new address's domain). The old address is not kept. It
	// returns the account read again.
	RenameAccount(ctx context.Context, id, newName string) (*Account, error)
	// ClearTwoFactorAuth resets an account's second factor, by its id (ClearTwoFactorAuthDataRequest
	// of the second factor extension, urn:zimbraAdmin): disabled, its secret, recovery codes,
	// application passwords and trusted devices erased. The server asks the right to set each of
	// those five attributes, as ModifyAccount does.
	ClearTwoFactorAuth(ctx context.Context, id string) error

	// DomainEntries lists what a domain holds: accounts, calendar resources, groups, static and
	// dynamic, and aliases (SearchDirectoryRequest, every type, at most limit). Beyond, ErrTooMany.
	// The server leaves out what the administrator may not list.
	DomainEntries(ctx context.Context, domain string, limit int) ([]Entry, error)
	// DeleteResource deletes a calendar resource and its mailbox, by its id
	// (DeleteCalendarResourceRequest; deleteCalendarResource).
	DeleteResource(ctx context.Context, id string) error
	// DeleteGroup deletes a group, static or dynamic, by its id (DeleteDistributionListRequest;
	// deleteDistributionList or deleteGroup).
	DeleteGroup(ctx context.Context, id string) error
	// RemoveGroupAlias removes an alias of a group (RemoveDistributionListAliasRequest). RemoveAlias,
	// for an account, with no id removes an alias whose target is gone.
	RemoveGroupAlias(ctx context.Context, id, alias string) error

	AllCOS(ctx context.Context) ([]COS, error)
	COS(ctx context.Context, name string) (*COS, error)
	ModifyCOS(ctx context.Context, id string, attrs Attrs) (*COS, error)
	CopyCOS(ctx context.Context, source, name string) (*COS, error)
	// RenameCOS renames a class of service (RenameCosRequest, right renameCos). Its id stays: what
	// names it by id (the classes of accounts and domains, the grants on it) is not touched.
	RenameCOS(ctx context.Context, id, newName string) (*COS, error)
	// DeleteCOS deletes a class of service (DeleteCosRequest, right deleteCos). The grants on it go.
	DeleteCOS(ctx context.Context, id string) error
	// COSHolders says who holds a class of service: the accounts and resources whose zimbraCOSId it
	// is, counted up to limit, and the domains that name it as their default class, for internal or
	// external users, or in a quota of accounts per class. The count is read with the caller's token:
	// a delegated administrator would see only what it may list, so its answer settles nothing.
	COSHolders(ctx context.Context, id string, limit int) (COSHolders, error)

	// Grants lists the grants on a target (GetGrantsRequest), in the order of SortGrants. target is
	// "" for TargetGlobal.
	Grants(ctx context.Context, targetType, target string) ([]Grant, error)
	GrantRight(ctx context.Context, g Grant) error
	// RevokeRight removes a grant: the server matches it with its modifiers (Deny, CanDelegate…).
	RevokeRight(ctx context.Context, g Grant) error
	// RightCatalog lists the administration rights the server declares that can be granted on a
	// target type (GetAllRightsRequest, rightClass ADMIN), sorted by name. A right on one attribute
	// (set.account.…) is not declared, and is not in it.
	RightCatalog(ctx context.Context, targetType string) ([]RightInfo, error)

	// Admins lists the administrator accounts, global and delegated, that the server lets the
	// signed-in administrator see (SearchDirectory).
	Admins(ctx context.Context) ([]Account, error)
	// AdminGroups lists the groups marked zimbraIsAdminGroup: the roles (conception § 3.2).
	AdminGroups(ctx context.Context) ([]Group, error)
	// Group returns a group with its members (GetDistributionListRequest).
	Group(ctx context.Context, name string) (*Group, error)
	// Memberships lists the groups an account belongs to, directly or through another group.
	Memberships(ctx context.Context, account string) ([]Membership, error)
	// GranteeGrants lists the grants a grantee holds, on every target; with groups, also those of
	// the groups an account belongs to (GetGrantsRequest by grantee, all). In the order of SortGrants.
	GranteeGrants(ctx context.Context, granteeType, grantee string, groups bool) ([]Grant, error)
	// EffectiveRightsOf is Rights for another administrator: what the server would let them do on a
	// target (GetEffectiveRightsRequest with a grantee; the server checks checkRightUsr).
	EffectiveRightsOf(ctx context.Context, account, targetType, target string) (Rights, error)
	// Reach reads what the server-wide menu needs from the signed-in administrator's effective rights
	// on every target (GetAllEffectiveRightsRequest, for the authenticated account).
	Reach(ctx context.Context) (Reach, error)

	// CreateGroup creates a distribution list with its attributes (CreateDistributionListRequest);
	// with zimbraIsAdminGroup, a role.
	CreateGroup(ctx context.Context, name string, attrs Attrs) (*Group, error)
	// AddGroupMembers and RemoveGroupMembers change the members of a group, by its id
	// (AddDistributionListMemberRequest, RemoveDistributionListMemberRequest).
	AddGroupMembers(ctx context.Context, groupID string, members []string) error
	RemoveGroupMembers(ctx context.Context, groupID string, members []string) error

	// Groups searches the groups of a domain, static and dynamic, roles included
	// (SearchDirectoryRequest), as Accounts does. The server leaves out what the administrator may not
	// list (listDistributionList).
	Groups(ctx context.Context, domain, query string, offset, limit int) (GroupPage, error)
	// GroupMembers returns a group with one page of its members, in the server's order, and its
	// owners (GetDistributionListRequest, limit and offset). An offset beyond the last member is
	// refused (*Invalid); offset 0 never is.
	GroupMembers(ctx context.Context, name string, offset, limit int) (*Group, error)
	// GroupMemberships lists the groups a group belongs to, directly or through another
	// (GetDistributionListMembershipRequest), each with whether it is a role. That response does not
	// say it: it is read in one search, and a group the search does not show is Unsure.
	GroupMemberships(ctx context.Context, name string) ([]Membership, error)
	// GroupsAmong tells which of these addresses name a group, by its address or an alias, static or
	// dynamic (one SearchDirectoryRequest). A group the administrator may not list is not among them.
	GroupsAmong(ctx context.Context, addrs []string) ([]string, error)
	// ModifyGroup changes attributes of a group, by its id (ModifyDistributionListRequest). The server
	// checks modifyDistributionList and the right to set each attribute. It returns the group read
	// again, without its members.
	ModifyGroup(ctx context.Context, id string, attrs Attrs) (*Group, error)
	// AddGroupAlias adds an alias to a group, by its id (AddDistributionListAliasRequest;
	// addDistributionListAlias, and createAlias in the alias's domain).
	AddGroupAlias(ctx context.Context, id, alias string) error
	// RenameGroup gives a group a new address, by its id (RenameDistributionListRequest;
	// renameDistributionList, createDistributionList in the new address's domain). The old address is
	// not kept. It returns the group read again, without its members.
	RenameGroup(ctx context.Context, id, newName string) (*Group, error)

	// ServiceStatus is the state of the services of every server, as the monitoring host last read
	// it (GetServiceStatusRequest: zmstatuslog, every two minutes). The server leaves out the
	// servers on which the administrator has no getServiceStatus.
	ServiceStatus(ctx context.Context) ([]ServiceState, error)

	// MailServers lists the servers that run the MTA (GetAllServersRequest, service mta): the queues
	// are read on one of them, never on « this server » (conception § 7).
	MailServers(ctx context.Context) ([]string, error)
	// QueueCounts gives the number of messages of each queue of a server (GetMailQueueInfoRequest).
	// Reading a queue needs manageMailQueue, which also allows deleting: FOSS has no read-only right.
	QueueCounts(ctx context.Context, server string) ([]QueueCount, error)
	// Queue reads one page of a queue (GetMailQueueRequest); scan asks the server to read the queue
	// again first. The filter is a term of the server's own summary.
	Queue(ctx context.Context, server, queue string, scan bool, filter QueueFilter, offset, limit int) (QueuePage, error)
	// QueueAction requeues, holds, releases or deletes messages by their ids (MailQueueActionRequest).
	QueueAction(ctx context.Context, server, queue, op string, ids []string) error
	// QueueFlush asks the MTA to try every deferred message again (MailQueueFlushRequest).
	QueueFlush(ctx context.Context, server string) error

	// Sessions lists the open sessions of one type (soap, imap, admin) on the mailboxd the console
	// talks to (GetSessionsRequest; the server checks getSessions on that server).
	Sessions(ctx context.Context, sessionType string) ([]Session, error)

	// Servers lists the servers of the directory with their own attributes (GetAllServersRequest,
	// applyConfig false). The server leaves out those without listServer.
	Servers(ctx context.Context) ([]Server, error)
	// Server reads a server by its name: its own attributes, and the effective ones, the global
	// configuration applied (GetServerRequest, applyConfig false then true).
	Server(ctx context.Context, name string) (*Server, error)
	// ModifyServer changes attributes of a server, by its id (ModifyServerRequest); an empty value
	// unsets the server's own one, the global configuration then applies. It returns the server
	// read again.
	ModifyServer(ctx context.Context, id string, attrs Attrs) (*Server, error)
	// GlobalConfig reads the global configuration (GetAllConfigRequest); what the administrator may
	// not read is in Denied.
	GlobalConfig(ctx context.Context) (*Config, error)
	// ModifyConfig changes attributes of the global configuration (ModifyConfigRequest), and returns
	// it read again.
	ModifyConfig(ctx context.Context, attrs Attrs) (*Config, error)
	// Volumes lists the volumes of a server, by its id (GetAllVolumesRequest, sent to that server:
	// the server checks manageVolume there).
	Volumes(ctx context.Context, serverID string) ([]Volume, error)

	// Certificates reads the certificates deployed on a server, by its id: ldap, mailboxd, mta and
	// proxy (GetCertRequest, type all: the server runs zmcertmgr viewdeployedcrt there, and checks
	// getCertificateInfo). A service whose certificate is not on that server is left out.
	Certificates(ctx context.Context, serverID string) ([]Certificate, error)
	// CSR reads the commercial certificate request waiting on a server, by its id, as PEM
	// (GetCSRRequest type comm says whether there is one, the certificate manager's downloadcsr
	// handler gives the file; getCSR). None: nil, nil.
	CSR(ctx context.Context, serverID string) (*CSR, error)
	// GenerateCSR makes a new key and a new commercial request on the server (GenCSRRequest, new 1,
	// type comm; generateCSR). The key stays on the server: zmcertmgr keeps it there and in the
	// directory, in place of the previous one.
	GenerateCSR(ctx context.Context, serverID string, req CSRRequest) error
	// DeployCommercial sends the certificate, its intermediates and its root, one upload each under
	// the administrator's token (an upload belongs to the account that sent it), then
	// InstallCertRequest type comm (installCertificate): the server checks the chain and that the
	// certificate matches its key, and deploys it. It restarts nothing.
	DeployCommercial(ctx context.Context, serverID string, chain CertChain) error
}

// CSRRequest is what a new commercial request carries, checked by the console first.
type CSRRequest struct {
	CN, O, OU, L, ST, C string
	Names               []string // subjectAltName: DNS names
	KeySize             int      // RSA, in bits
	Digest              string   // sha256, sha384 or sha512
}

// CSR is a commercial request waiting on a server.
type CSR struct {
	PEM string // one CERTIFICATE REQUEST block
}

// CertChain is a certificate, its intermediates from the one that signed it, and the root: each a
// single PEM CERTIFICATE block, re-encoded by the console.
type CertChain struct {
	Cert          string
	Intermediates []string
	Root          string
}

// Certificate is a certificate deployed for a service of a server, as zmcertmgr reads it.
type Certificate struct {
	Server, Service   string
	Subject, Issuer   string
	Names             []string // subjectAltName
	NotBefore, Expiry time.Time
}

// Server is a Zimbra server. Attrs holds its own values; Effective, when read, those it runs with,
// the global configuration applied. Denied names the attributes the server did not show.
type Server struct {
	ID        string
	Name      string
	Attrs     Attrs
	Effective Attrs
	Denied    []string
}

// Config is the global configuration, as the administrator may read it.
type Config struct {
	Attrs  Attrs
	Denied []string
}

// Volume is where a mailbox server keeps blobs or indexes.
type Volume struct {
	ID        string
	Name      string
	Path      string
	Type      int // 1 messages, 2 secondary messages, 10 index
	Compress  bool
	Threshold int64
	Current   bool
}

// Session is an open session of an account on a mailboxd.
type Session struct {
	AccountID string
	Account   string
	ID        string
	Created   time.Time
	Accessed  time.Time
}

// QueueCount is a queue and its number of messages.
type QueueCount struct {
	Name string
	N    int
}

// QueueFilter keeps the messages whose field (from, to, todomain, fromdomain, reason…) is this value.
type QueueFilter struct{ Field, Value string }

// QueueMessage is a message waiting in a queue, as the server indexed it (lower case).
type QueueMessage struct {
	ID       string
	From     string
	To       []string
	Time     time.Time
	Size     int64
	Reason   string
	Host     string
	Received string
}

// QueueTerm is an entry of the server's summary: a value and how many messages have it.
type QueueTerm struct {
	Value string
	N     int
}

// QueuePage is one page of a queue, with the server's summary of the whole queue.
type QueuePage struct {
	ScannedAt time.Time
	Scanning  bool // the server is still reading the queue: the page may be incomplete
	Total     int
	More      bool
	Messages  []QueueMessage
	Summary   map[string][]QueueTerm // by field: todomain, reason, from…
}

// ServiceState is one service of one server.
type ServiceState struct {
	Server  string
	Service string
	Up      bool
	At      time.Time // when it was read
}

// Group is a distribution list or a dynamic group; an admin group (zimbraIsAdminGroup) is a role.
type Group struct {
	ID      string
	Name    string
	Dynamic bool
	Attrs   Attrs
	Members []string // when the server sent them
	Total   int      // members counted by the server
	More    bool     // members after this page
	Hidden  bool     // the server keeps the members from this administrator
	Owners  []Owner  // who holds ownDistList on it, as GetDistributionList reports them
	Denied  []string // the attributes the server did not show
}

// Aliases returns the group's aliases (zimbraMailAlias), without its own address: a server lists it among them.
func (g Group) Aliases() []string {
	var out []string
	for _, v := range g.Attrs.All("zimbraMailAlias") {
		if !strings.EqualFold(v, g.Name) {
			out = append(out, v)
		}
	}
	return out
}

// Owner is an owner of a group: an account (GranteeAccount) or a group (GranteeGroup).
type Owner struct {
	Type string
	ID   string
	Name string
}

// GroupPage is one page of a search of groups in a domain.
type GroupPage struct {
	Groups []Group
	Total  int  // as counted by the server
	More   bool // more results after this page
}

// AdminGroup tells whether the group is a role.
func (g Group) AdminGroup() bool { return g.Attrs.Bool("zimbraIsAdminGroup") }

// RoleUnknown tells whether the server keeps zimbraIsAdminGroup back from this administrator: the
// group may be a role.
func (g Group) RoleUnknown() bool { return slices.Contains(g.Denied, "zimbraIsAdminGroup") }

// Membership is a group an account, or a group, belongs to.
type Membership struct {
	ID         string
	Name       string
	Via        string // the group through which the account belongs to this one; "" when direct
	AdminGroup bool
	Unsure     bool // whether it is a role could not be read (GroupMemberships): take it for one
}

// Grant is one grant on a target (an ACE in zimbraACE): who holds which right, as the server
// reports it. The console grants admin rights to administrators and to admin groups only. It grants
// two user rights on a list: ownDistList to an account or a list, its owners, and
// sendToDistList, who may write to it, to any grantee type below.
type Grant struct {
	TargetType  string // TargetGlobal, TargetDomain, TargetCOS, TargetDL
	Target      string // the target's name; "" for TargetGlobal
	GranteeType string // one of the Grantee constants; the server may report others (egp, gst, key)
	Grantee     string // the grantee's name
	GranteeID   string
	Right       string
	Deny        bool // an explicit refusal; it wins only over a grant at the same place to as precise a grantee
	CanDelegate bool // the grantee may grant this right in turn
	SubDomain   bool // the grant also covers the subdomains (reported, not set by the console)
}

// SortGrants puts grants in one order: target type and target, grantee type, grantee and its id,
// right, then its modifiers. Two readings of the same grants are then the same list, whatever
// order they came in: what is built from them (a plan and its sum, a screen) reads the same.
func SortGrants(gs []Grant) {
	flag := func(a, b bool) int {
		switch {
		case a == b:
			return 0
		case !a:
			return -1
		}
		return 1
	}
	slices.SortStableFunc(gs, func(a, b Grant) int {
		return cmp.Or(cmp.Compare(a.TargetType, b.TargetType), cmp.Compare(strings.ToLower(a.Target), strings.ToLower(b.Target)),
			cmp.Compare(a.GranteeType, b.GranteeType), cmp.Compare(strings.ToLower(a.Grantee), strings.ToLower(b.Grantee)),
			cmp.Compare(a.GranteeID, b.GranteeID), cmp.Compare(a.Right, b.Right),
			flag(a.Deny, b.Deny), flag(a.CanDelegate, b.CanDelegate), flag(a.SubDomain, b.SubDomain))
	})
}

// RightInfo is a right the server declares, as GetAllRights describes it.
type RightInfo struct {
	Name       string
	Type       string // preset, getAttrs, setAttrs, combo
	TargetType string // the type of entry it bears on, as the server writes it
	Desc       string // in the administrator's language when the server has it
}

// Grantee types, as Zimbra names them (GranteeType.java). The last five serve sendToDistList, who may
// write to a list: all and pub have no name, and the server ignores the one it is sent.
const (
	GranteeAccount   = "usr"
	GranteeGroup     = "grp"
	GranteeDomain    = "dom"   // the accounts of a domain of the server
	GranteeAll       = "all"   // any account of the server, signed in
	GranteePublic    = "pub"   // anyone, from outside too
	GranteeExtDomain = "edom"  // a domain outside the server
	GranteeEmail     = "email" // one address
)

// SecondFactor is returned by Login when the account must also give a code.
type SecondFactor struct{ Token string }

func (*SecondFactor) Error() string { return "second factor expected" }

var (
	// ErrSession: the token is missing, expired or revoked.
	ErrSession = i18n.New("session expired")
	// ErrCredentials: wrong address, password or code.
	ErrCredentials = i18n.New("credentials refused")
	// ErrPasswordExpired: the account must change its password first.
	ErrPasswordExpired = i18n.New("password to change")
	// ErrTwoFactorSetup: the account must activate its second factor first.
	ErrTwoFactorSetup = i18n.New("second factor to set up")
	// ErrNotFound: no such domain, account or class of service.
	ErrNotFound = i18n.New("not found")
	// ErrExists: the name is taken.
	ErrExists = i18n.New("already exists")
	// ErrTooMany: the search holds more entries than asked for.
	ErrTooMany = i18n.New("too many entries")
)

// Refused is the server's refusal (service.PERM_DENIED): the administrator lacks the right.
// Reason is the server's own wording, shown as a detail.
type Refused struct{ Reason string }

func (r *Refused) Error() string { return "refused by the server: " + r.Reason }

// Invalid is a value the server rejected (attribute value, password policy, limits).
type Invalid struct{ Code, Reason string }

func (e *Invalid) Error() string { return "refused by the server (" + e.Code + "): " + e.Reason }

type ctxKey int

const (
	keyToken ctxKey = iota
	keyClientIP
	keyRequestID
)

// WithToken attaches the administrator's Zimbra token to a context.
func WithToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, keyToken, token)
}

// Token returns the token attached by WithToken.
func Token(ctx context.Context) string {
	s, _ := ctx.Value(keyToken).(string)
	return s
}

// WithClientIP records the browser's address, forwarded to Zimbra in X-Forwarded-For.
func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, keyClientIP, ip)
}

// ClientIP returns the address recorded by WithClientIP.
func ClientIP(ctx context.Context) string {
	s, _ := ctx.Value(keyClientIP).(string)
	return s
}

// WithRequestID records the audit identifier of the request, sent to Zimbra in the user agent
// so that its logs can be matched with the console's audit log.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, keyRequestID, id)
}

// RequestID returns the identifier recorded by WithRequestID.
func RequestID(ctx context.Context) string {
	s, _ := ctx.Value(keyRequestID).(string)
	return s
}

// Changes returns the attributes of next that differ from cur, for the given names only. Values are
// compared as sets: Zimbra does not keep the order of multi-valued attributes.
func Changes(cur, next Attrs, names ...string) Attrs {
	out := Attrs{}
	for _, n := range names {
		a, b := cur[n], next[n]
		if sameValues(a, b) {
			continue
		}
		if len(b) == 0 {
			out[n] = []string{""}
			continue
		}
		out[n] = slices.Clone(b)
	}
	return out
}

func sameValues(a, b []string) bool {
	norm := func(v []string) []string {
		var o []string
		for _, s := range v {
			if s != "" {
				o = append(o, s)
			}
		}
		slices.Sort(o)
		return o
	}
	return slices.Equal(norm(a), norm(b))
}

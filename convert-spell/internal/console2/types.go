// SPDX-License-Identifier: AGPL-3.0-or-later

// Package console2 is the console of the core of zcs-ng: its screens, and the client of the two sockets it talks to,
// the core's (the administrators' login) and zcsng-admin's (the gestures, /admin/v1). The contract of the second is
// contrat/admin-v1.yaml, as the core renders it; contrat_test.go holds the client to it.
package console2

// The shapes of the answers of zcsng-admin (admin-v1.yaml, components/schemas). A field that may be null is a pointer.

// DomainLine is a line of the list of the domains.
type DomainLine struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Status  string  `json:"status"`
	AliasOf *string `json:"alias_of"`
	Closing bool    `json:"closing"`
	// Accounts is how many accounts the domain holds.
	Accounts int `json:"accounts"`
}

// DomainList is a page of domains.
type DomainList struct {
	Domains []DomainLine `json:"domains"`
	Next    *string      `json:"next"`
}

// DomainDocument is a domain, and the addresses that its closing tells.
type DomainDocument struct {
	Domain          string   `json:"domain"`
	ID              string   `json:"id"`
	Changed         bool     `json:"changed"`
	Status          string   `json:"status"`
	ClosedAt        *string  `json:"closed_at"`
	DeleteAfter     *string  `json:"delete_after"`
	ContractContact *string  `json:"contract_contact"`
	Client          []string `json:"client"`
	ClientAddresses int      `json:"client_addresses"`
	LeftInDomain    int      `json:"left_in_domain"`
	Warning         string   `json:"warning"`
	SupportWarning  string   `json:"support_warning"`
}

// AccountLine is a line of the list of the accounts of a domain.
type AccountLine struct {
	ID          string `json:"id"`
	Address     string `json:"address"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
}

// AccountList is a page of accounts.
type AccountList struct {
	Accounts []AccountLine `json:"accounts"`
	Next     *string       `json:"next"`
}

// Account states, as the contract says them. LockedUntil is another thing: the password locked after wrong ones.
const (
	StatusActive      = "active"
	StatusMaintenance = "maintenance"
	StatusLocked      = "locked"
	StatusClosed      = "closed"
)

// AccountDocument is an account.
type AccountDocument struct {
	ID           string        `json:"id"`
	Domain       string        `json:"domain"`
	Address      string        `json:"address"`
	Aliases      []string      `json:"aliases"`
	DisplayName  string        `json:"display_name"`
	Status       string        `json:"status"`
	CreatedAt    string        `json:"created_at"`
	ClosedAt     *string       `json:"closed_at"`
	ClosedFrom   *string       `json:"closed_from"`
	FactorSince  *string       `json:"factor_since"`
	AppPasswords int           `json:"app_passwords"`
	PasswordSet  *string       `json:"password_set"`
	LockedUntil  *string       `json:"locked_until"`
	Quota        *AccountQuota `json:"quota"` // its own limit of its mail; nil: the server's
	Admin        bool          `json:"admin"`
	Changed      bool          `json:"changed"`
}

// AccountQuota is an account's own limit of its mail.
type AccountQuota struct {
	Octets int64 `json:"octets"` // what its mail may take; 0 for no limit
}

// ListLine is a distribution list in the page of a domain's lists.
type ListLine struct {
	ID          string `json:"id"`
	Address     string `json:"address"`
	DisplayName string `json:"display_name"`
	Members     int    `json:"members"`
	Hidden      bool   `json:"hidden"`
}

// ListList is a page of a domain's lists.
type ListList struct {
	Lists []ListLine `json:"lists"`
	Next  *string    `json:"next"`
}

// ListDocument is a distribution list.
type ListDocument struct {
	ID          string   `json:"id"`
	Domain      string   `json:"domain"`
	Address     string   `json:"address"`
	Aliases     []string `json:"aliases"`
	DisplayName string   `json:"display_name"`
	Description string   `json:"description"`
	Hidden      bool     `json:"hidden"`
	CreatedAt   string   `json:"created_at"`
	Members     int      `json:"members"`   // how many addresses are its members
	Expansion   int      `json:"expansion"` // how many addresses the MTA makes of it, its lists' members included
	Shares      int      `json:"shares"`    // how many shares are given to it, which its deletion takes away
	Changed     bool     `json:"changed"`
}

// ListChange is what a list's change sets: a nil field is left as it is.
type ListChange struct {
	DisplayName *string `json:"display_name,omitempty"`
	Description *string `json:"description,omitempty"`
	Hidden      *bool   `json:"hidden,omitempty"`
}

// ListGone is a list deleted: what went with it.
type ListGone struct {
	ID      string `json:"id"`
	Members int    `json:"members"`
	Shares  int    `json:"shares"`
	Changed bool   `json:"changed"`
}

// MemberList is a page of a list's members, as the directory keeps them.
type MemberList struct {
	Members []string `json:"members"`
	Next    *string  `json:"next"`
}

// MembersAdded says which addresses became members and which were already.
type MembersAdded struct {
	Added     []string     `json:"added"`
	Unchanged []string     `json:"unchanged"`
	List      ListDocument `json:"list"`
}

// SearchLine is an address found by the search, aliases included.
type SearchLine struct {
	Address string `json:"address"`
	Primary bool   `json:"primary"`
	Account string `json:"account"`
	Domain  string `json:"domain"`
	Status  string `json:"status"`
}

// SearchList is what the search found.
type SearchList struct {
	Addresses []SearchLine `json:"addresses"`
}

// AdminLine is an administrator of the console.
type AdminLine struct {
	Account      string `json:"account"`
	Domain       string `json:"domain"`
	Address      string `json:"address"`
	Status       string `json:"status"`
	DomainStatus string `json:"domain_status"`
	AddedAt      string `json:"added_at"`
	AddedBy      string `json:"added_by"`
}

// AdminList is the administrators.
type AdminList struct {
	Admins []AdminLine `json:"admins"`
}

// ServiceLine is a unit of the server, as systemd says it.
type ServiceLine struct {
	Unit     string  `json:"unit"`
	Load     string  `json:"load"`
	Active   string  `json:"active"`
	Sub      string  `json:"sub"`
	Since    *string `json:"since"`
	Restarts int     `json:"restarts"`
}

// ServiceList is the units.
type ServiceList struct {
	Services []ServiceLine `json:"services"`
}

// JournalLine is a line of the console's journal.
type JournalLine struct {
	Seq     int64   `json:"seq"`
	At      string  `json:"at"`
	Actor   string  `json:"actor"`
	Gesture string  `json:"gesture"`
	Target  *string `json:"target"`
	Outcome string  `json:"outcome"`
	Request string  `json:"request"`
}

// JournalList is a page of the journal.
type JournalList struct {
	Lines []JournalLine `json:"lines"`
	Next  *string       `json:"next"`
}

// SettingsShown is the settings of the store and of its backups, as the core says them. The backups' are shown as they
// come, field by field, as the core may add to them.
type SettingsShown struct {
	Store    StoreShown     `json:"store"`
	Backup   map[string]any `json:"backup"`
	DBBackup map[string]any `json:"db_backup"`
}

// StoreShown is the store of the messages.
type StoreShown struct {
	Kind     string         `json:"kind"`
	Dir      string         `json:"dir"`
	Spool    string         `json:"spool"`
	S3       map[string]any `json:"s3"`
	ColdDays *int           `json:"cold_days"`
	ID       *string        `json:"id"`
	ColdID   *string        `json:"cold_id"`
}

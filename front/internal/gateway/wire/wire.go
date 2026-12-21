// SPDX-License-Identifier: AGPL-3.0-or-later

// Package wire holds the types the gateway's administration socket speaks (internal/gateway/adminapi answers them, the console's
// client internal/gwadmin reads them). It imports the standard library only: a console that reads the wire does not link the
// gateway behind it.
package wire

import "time"

// TokenHeader carries the administrator's Zimbra token.
const TokenHeader = "X-Admin-Token"

// Failure is an error the console reads: a status, a code it can switch on, and words for the log or an administrator.
type Failure struct {
	Status int            `json:"-"`
	Code   string         `json:"code"`
	Detail string         `json:"detail,omitempty"`
	Fields map[string]any `json:"fields,omitempty"`
}

type WireGrant struct {
	ID       string    `json:"id"`
	Account  string    `json:"account"`
	Address  string    `json:"address"`
	Name     string    `json:"name"`
	Scopes   []string  `json:"scopes"`
	Shares   bool      `json:"shares"`
	Created  time.Time `json:"created"`
	Expires  time.Time `json:"expires"`
	End      time.Time `json:"end"` // the instant it is refused from: its end, or its domain's bound
	LastUsed time.Time `json:"last_used,omitzero"`
	LastFrom string    `json:"last_from,omitempty"`
	Dead     string    `json:"dead,omitempty"`
	Live     bool      `json:"live"`
	// Credential is what the grant holds in the account: CredentialMCP or CredentialAppPassword.
	Credential string `json:"credential"`
}

// The two kinds of credential a grant holds in the account, as the administration socket names them.
const (
	CredentialMCP         = "mcp"
	CredentialAppPassword = "app_password"
)

type WireDoor struct {
	Domains []WireDomain  `json:"domains"`
	Closed  []string      `json:"closed"` // accounts closed one by one: by address, then by identifier
	Active  []WireAccount `json:"active"`
	Dropped []WireAccount `json:"dropped,omitempty"`
	Closure []WireAccount `json:"closed_by_id,omitempty"`
	Bad     []string      `json:"unreadable_activations,omitempty"`
}

type WireDomain struct {
	Name    string `json:"name"`
	Shares  bool   `json:"shares"`
	MaxDays int    `json:"max_days"`
	// Can is what a delegated administrator may do on the domain, as the server says it: only for one, and only on the rows
	// it is shown. The page offers what the gateway will accept; the gateway judges every gesture again.
	Can *WireCan `json:"can,omitempty"`
}

// WireCan: Set, to open, close or change the domain (the server gives it setAttrs all); List, to close it (the server lets it list
// the domain's accounts).
type WireCan struct {
	Set  bool `json:"set"`
	List bool `json:"list"`
}

type WireAccount struct {
	ID      string `json:"id,omitempty"`
	Address string `json:"address"`
	Grants  int    `json:"grants,omitempty"`
}

// ListAnswer is what /v1/list answers.
type ListAnswer struct {
	Door     *WireDoor   `json:"door"`
	DoorErr  string      `json:"door_error,omitempty"`
	Grants   []WireGrant `json:"grants"`
	Problems []string    `json:"problems,omitempty"`
	Partial  string      `json:"partial,omitempty"`
	// Credential is the kind the grants made from now on hold: CredentialMCP asks no second factor
	// of the account, CredentialAppPassword asks the class of service's.
	Credential string `json:"credential"`
}

// DoorBody is the body of a door gesture.
type DoorBody struct {
	Domain  string `json:"domain"`
	Account string `json:"account"`
	Shares  *bool  `json:"shares"`
	MaxDays *int   `json:"max_days"`
}

type WireNote struct {
	Kind   string      `json:"kind"`
	Domain string      `json:"domain,omitempty"`
	Given  string      `json:"given,omitempty"`
	Name   string      `json:"name,omitempty"`
	ID     string      `json:"id,omitempty"`
	List   []string    `json:"list,omitempty"`
	Before *WireDomain `json:"before,omitempty"`
	After  *WireDomain `json:"after,omitempty"`
	Error  string      `json:"error,omitempty"`
}

type WireRevoked struct {
	ID      string `json:"id"`
	Account string `json:"account"`
	Address string `json:"address"`
	Name    string `json:"name"`
	Why     string `json:"why,omitempty"`
	// Credential is what the grant held in the account: CredentialAppPassword, or CredentialMCP, a secret. Empty from a gateway that does not
	// say it: an application password, as before.
	Credential string `json:"credential,omitempty"`
}

// DoorAnswer is what a door gesture answers when it is done. AuditErr says its lines could not all be written: the gesture is
// done all the same.
type DoorAnswer struct {
	Early    []WireNote    `json:"early"`
	Late     []WireNote    `json:"late"`
	Revoked  []WireRevoked `json:"revoked"`
	Door     *WireDoor     `json:"door,omitempty"`
	Unread   string        `json:"unread,omitempty"`
	AuditErr bool          `json:"audit_error,omitempty"`
}

// RevokeBody is the body of /v1/revoke.
type RevokeBody struct {
	ID      string `json:"id"`
	Account string `json:"account"`
	Name    string `json:"name"`
	// Credential, with Account, keeps the revocation to the grants of that kind (CredentialAppPassword
	// or CredentialMCP); empty: every grant of the account.
	Credential string `json:"credential,omitempty"`
}

// RevokeAnswer is what /v1/revoke answers.
type RevokeAnswer struct {
	Revoked    []WireRevoked `json:"revoked"`
	Unreadable string        `json:"unreadable,omitempty"`
	Left       []string      `json:"left,omitempty"`
	AuditErr   bool          `json:"audit_error,omitempty"`
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"slices"
	"strings"
)

// Signature is a named text to append to messages. A persona refers to it by ID, and several
// personas may share one.
type Signature struct {
	ID, Name string
	HTML     string
	// Text is the plain text of the signature, for a message in plain text. A source that keeps
	// both forms (the core's identities) takes it from the page, which derives it from HTML.
	Text string
	// ContactID: a contact of the account whose card (vCard) goes with the signature, as
	// Classic's « Joindre une carte de visite »; empty, none.
	ContactID string
}

// Persona is one way for the account to present itself: an address, a display name and signatures.
// Default is the account's own persona: it can be changed, not renamed or removed.
type Persona struct {
	ID, Name                    string
	Default                     bool
	FromName, FromAddress       string
	ReplyToName, ReplyToAddress string
	// Bcc: the addresses an identity of the core copies each message to, if any. The front does
	// not write them; it only offers them on a new composition.
	Bcc              []string
	SignatureID      string // for new messages
	ReplySignatureID string // for replies and forwards

	// AutoReply makes this the persona to answer with when a message was sent to AutoAddresses.
	AutoReply     bool
	AutoAddresses []string

	// FolderRule makes this the persona for messages in FolderIDs and in what those folders contain,
	// when no address has decided. A new message follows the folder it is written from.
	FolderRule bool
	FolderIDs  []string
}

// AnswersTo says whether a message sent to this address calls for this persona.
func (p Persona) AnswersTo(address string) bool {
	return p.AutoReply && slices.ContainsFunc(p.AutoAddresses, func(a string) bool { return strings.EqualFold(a, address) })
}

// RulesFolder says whether this persona's folder rule names this folder.
func (p Persona) RulesFolder(id string) bool {
	return p.FolderRule && slices.Contains(p.FolderIDs, id)
}

// SendAddresses are the From addresses the server honours. It does not refuse any other: it sends
// from the account's own address without a word, so a persona must never rest on one.
type SendAddresses struct {
	Addresses []string
	Any       bool // zimbraAllowAnyFromAddress
}

// Allows says whether a message from this address would really leave from it.
func (a SendAddresses) Allows(address string) bool {
	return a.Any || slices.ContainsFunc(a.Addresses, func(x string) bool { return strings.EqualFold(x, address) })
}

// Personas is what, in a Store, manages personas and signatures.
type Personas interface {
	// Personas lists the personas, the account's own first.
	Personas(ctx context.Context) ([]Persona, error)
	// SavePersona creates a persona, or updates the one with this ID. ErrExistsAlready if the name is taken.
	SavePersona(ctx context.Context, p Persona) error
	DeletePersona(ctx context.Context, id string) error
	Signatures(ctx context.Context) ([]Signature, error)
	// SaveSignature creates a signature, or updates the one with this ID. ErrExistsAlready if the name is taken.
	SaveSignature(ctx context.Context, s Signature) error
	DeleteSignature(ctx context.Context, id string) error
	SendAddresses(ctx context.Context) (SendAddresses, error)
}

// IdentityBased is what a source whose personas are the identities of the account says of itself
// (the core's): an identity is an address with a display name, a reply address and one
// signature. It has no name of its own, no choice of signatures, no automatic choice by address
// or by folder, and no card; its address is chosen when it is created and does not change.
type IdentityBased interface {
	IdentityBased() bool
}

// IsIdentityBased says whether this source keeps its personas as identities.
func IsIdentityBased(store any) bool {
	i, ok := store.(IdentityBased)
	return ok && i.IdentityBased()
}

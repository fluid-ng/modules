// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "github.com/fluid-ng/modules/front/internal/i18n"

// FilterSet says which messages a list of rules applies to.
type FilterSet string

const (
	Incoming FilterSet = ""
	Outgoing FilterSet = "outgoing"
)

// What a sorting condition applies to.
const (
	FieldFrom        = "de"
	FieldTo          = "a"
	FieldCc          = "cc"
	FieldToOrCc      = "dest" // to or cc
	FieldBcc         = "cci"
	FieldSubject     = "objet"
	FieldBody        = "corps"
	FieldHeader      = "entete" // a named header, List-Id for example
	FieldAttachment  = "pj"
	FieldSize        = "taille"
	FieldDate        = "date"
	FieldReceipt     = "accuse"     // read receipt
	FieldAddressBook = "carnet"     // Header says which: FieldFrom, FieldTo, FieldCc or FieldToOrCc
	FieldInvitation  = "invitation" // invitation d'agenda
	FieldExchange    = "echange"    // nature of the message: see Comp* below
)

// Comparisons. Except inverts them all.
const (
	CompContains     = "contient"
	CompIs           = "est"
	CompPattern      = "motif" // with * and ?
	CompExists       = "existe"
	CompPlus         = "plus"
	CompMinus        = "moins"
	CompBefore       = "avant"
	CompAfter        = "apres"
	CompContacts     = "contacts" // FieldAddressBook
	CompMe           = "moi"
	CompFrequent     = "frequent"
	CompRequest      = "demande" // FieldInvitation: a received invitation
	CompResponse     = "reponse" // a reply to an invitation
	CompLance        = "lance"   // FieldExchange: the exchange comes from me
	CompParticipates = "participe"
	CompBulk         = "masse" // envoi en nombre
	CompList         = "liste" // liste de diffusion
	CompHigh         = "haute" // importance
	CompNormal       = "normale"
	CompLow          = "basse"
	CompFlagged      = "suivi"
	CompRead         = "lu"
	CompHighPriority = "prioritaire"
)

// Parts of an address that a comparison applies to.
const (
	PartDomain = "domaine"
	PartLocal  = "locale"
)

// Condition is a test of a sorting rule.
type Condition struct {
	Field      string
	Header     string // FieldHeader: the header name; FieldAddressBook: whom the test applies to
	Comparison string // not applicable to the attachment and the size
	Except     bool   // inverted condition
	Value      string // FieldDate : AAAA-MM-JJ
	LetterCase bool   // respect case
	Part       string // vide : toute l'adresse
}

// Rule is a sorting rule. Advanced: it contains what the screen cannot represent
// (nested rule, notification...), and Unknown says what. It is enabled, moved and deleted,
// but its content remains intact.
type Rule struct {
	Name       string
	Active     bool
	All        bool // all the conditions, otherwise at least one
	Conditions []Condition

	Folder       string // path of the folder to file into, as the server knows it
	Tag          string
	Redirect     string // adresse
	Flagged      bool
	Read         bool
	HighPriority bool
	Keep         bool // also keep in the inbox
	Delete       bool // discard without keeping
	Stop         bool // do not apply the following rules

	Advanced bool
	Unknown  []string // keys of the names (UnknownReply…), which the page translates
}

// The names of what the server's rules hold that the front leaves out, and its rules reader says: keys.
var (
	UnknownReply  = i18n.Mark("automatic reply")
	UnknownNotify = i18n.Mark("notification")
	UnknownReject = i18n.Mark("rejection")
)

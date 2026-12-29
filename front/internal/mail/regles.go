// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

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

	// Print is what a source that guards its rules says of the rule when it is read: the print of its block. A page hands it back with the
	// gesture (RulesSeen); empty when the source does not guard.
	Print string

	Advanced bool
	Unknown  []string // keys of the names (UnknownReply…), which the page translates
}

// The names of what the server's rules hold that the front leaves out, and its rules reader says: keys.
var (
	UnknownReply  = i18n.Mark("automatic reply")
	UnknownNotify = i18n.Mark("notification")
	UnknownReject = i18n.Mark("rejection")
	// UnknownBlock is a block of a Sieve script that the screen does not represent.
	UnknownBlock = i18n.Mark("a block of the sorting script that this page does not represent")
)

// SieveRules is what a source whose sorting rules are a Sieve script (the core's) says of itself. A rule there is what the script can
// say: no rules for sent mail, no redirection (the core cannot send it), no condition on the date, the address book, an invitation or a
// priority, no action « high priority »; the rules are not applied to the messages that are already there; a rule files into a folder
// by its name (Folder.RulePath). The junk folder is not filtered.
type SieveRules interface {
	SieveRules() bool
	// RuleStatus says what the delivery last met running the script, when the source can tell.
	RuleStatus(ctx context.Context) (RuleStatus, error)
}

// RuleStatus is the state of the rules script.
type RuleStatus struct {
	// Error is the last error the delivery met running the script, as the server says it; empty when there was none. While it stands, no rule
	// of the script is applied: the messages go to the inbox.
	Error   string
	ErrorAt time.Time
}

// RulesSeen is what a page read of the rules when it was built, handed back with a gesture on one of them: the print of the rule (Rule.Print).
// A source that guards its rules refuses the gesture when the rule is no longer what the page showed, instead of acting on whichever rule
// bears that name now. An empty print guards nothing.
type RulesSeen struct{ Print string }

type rulesSeenKey struct{}

// WithRulesSeen carries what the page read to the gesture.
func WithRulesSeen(ctx context.Context, s RulesSeen) context.Context {
	return context.WithValue(ctx, rulesSeenKey{}, s)
}

// RulesSeenIn is what the page read, if it said.
func RulesSeenIn(ctx context.Context) RulesSeen {
	s, _ := ctx.Value(rulesSeenKey{}).(RulesSeen)
	return s
}

// ErrRulesChanged is what a gesture on a rule says when the rule is no longer what the page showed.
var ErrRulesChanged = Say(i18n.New("The rules were changed elsewhere meanwhile: reload the page."))

// RulePrint is the print of a rule: what a page hands back with a gesture (RulesSeen), made of the parts of the rule (its name, its text), each
// with its length so that two cuts of the same text are two prints.
func RulePrint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

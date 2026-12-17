// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"errors"
	"fmt"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Refusal is what a socket says when it says no: the status, the code the console translates, the English message for
// its log, and, for a weak password, the rule it breaks and the number the rule asks for.
type Refusal struct {
	Status  int
	Code    string
	Message string
	Rule    string
	N       int
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("core: refused (%d, %s): %s", r.Status, r.Code, r.Message)
}

// IsReauth says a gesture wants a fresh proof of the administrator: the password and a code again (/auth/reauth).
func IsReauth(err error) bool {
	var r *Refusal
	return errors.As(err, &r) && r.Code == "reauth"
}

// ErrUnreachable is what the console says when a socket does not answer: it is not a refusal of the core.
var ErrUnreachable = i18n.New("the server does not answer")

// ErrVersion is a contract of another major than the console's: it does not guess.
var ErrVersion = i18n.New("the server speaks another version of its interface")

// ErrBadAnswer is an answer that is not what the contract says.
var ErrBadAnswer = i18n.New("the server's answer is not understood")

// The codes of refusal of zcsng-admin (admin-v1.yaml, the "Refused (…)" of each answer), and those of the core's socket
// of the console, with the sentence the console shows for each. The keys are the English sentences, translated by the
// catalogue. A code that is not here is shown by its status alone, and logged.
var refusalText = map[string]string{
	// zcsng-admin
	"admin":            i18n.Mark("An administrator's account cannot be closed here."),
	"alias_domain":     i18n.Mark("This domain is another's alias: act on the domain it points to."),
	"bad_address":      i18n.Mark("This address is not valid here."),
	"bad_name":         i18n.Mark("This name is not valid."),
	"bad_quota":        i18n.Mark("This limit is not valid: a whole number of bytes, 0 for none."),
	"bad_request":      i18n.Mark("The request was not understood."),
	"core_down":        i18n.Mark("The core does not answer. Try again in a moment."),
	"eraser_down":      i18n.Mark("The eraser does not answer. Nothing was changed."),
	"eraser_timeout":   i18n.Mark("The eraser did not answer in time. Look at the domain before trying again."),
	"exists":           i18n.Mark("This already exists."),
	"failed":           i18n.Mark("The server could not do it. The journal of the server says why."),
	"forbidden":        i18n.Mark("This is kept to the administrators of the server."),
	"in_domain":        i18n.Mark("This address is in the domain itself or in one of its alias domains: the contact of the contract must be outside them."),
	"last_admin":       i18n.Mark("This would leave the server with no administrator."),
	"not_found":        i18n.Mark("This is not there any more."),
	"access_failed":    i18n.Mark("The server could not use this access. Check the endpoint, the keys and the bucket."),
	"busy":             i18n.Mark("The backup is busy with something else. Try again in a moment."),
	"known_target":     i18n.Mark("The server already holds this target."),
	"nested":           i18n.Mark("This prefix is inside another one, or holds another: keep them apart."),
	"no_access":        i18n.Mark("The server holds no access for this target."),
	"other_store":      i18n.Mark("This access opens another store than this server's."),
	"other_target":     i18n.Mark("These keys open another target than this one."),
	"same_bucket":      i18n.Mark("This is the bucket of the store or of another target: a backup does not share a bucket."),
	"same_target":      i18n.Mark("The backup is on this target already."),
	"settings_down":    i18n.Mark("The agent of the settings is not installed or does not answer: this stays with the operator."),
	"settings_timeout": i18n.Mark("The agent of the settings did not answer in time. The gesture may have been done: read the settings again before trying again."),
	"unmarked":         i18n.Mark("What the server finds at this access does not carry its mark: it is not what the server keeps there."),
	"not_tiered":       i18n.Mark("This store has one tier only: there is no age for a cold tier to set."),
	"primary":          i18n.Mark("The primary address cannot be removed."),
	"reauth":           i18n.Mark("Give your password and a code again to do this."),
	"self":             i18n.Mark("A list cannot be its own member."),
	"state":            i18n.Mark("This is not in a state that allows it."),
	"state_known":      i18n.Mark("Reopening this account takes no choice of state."),
	"state_unknown":    i18n.Mark("Say which state the account comes back in: active or locked."),
	"token":            i18n.Mark("Your session ended. Sign in again."),
	"weak":             i18n.Mark("This password is too weak."),
	// the core's socket of the console
	"invalid":       i18n.Mark("Wrong address, password or code."),
	"disabled":      i18n.Mark("This account cannot sign in."),
	"blocked":       i18n.Mark("Too many wrong codes. Try again later."),
	"unavailable":   i18n.Mark("The core does not answer. Try again in a moment."),
	"code":          i18n.Mark("This code is not right."),
	"step":          i18n.Mark("This step ended. Start again."),
	"enrol":         i18n.Mark("Set up your second factor first."),
	"not-enrolling": i18n.Mark("This account has nothing to set up."),
	"server":        i18n.Mark("The server failed."),
	"request":       i18n.Mark("The request was not understood."),
	"not-found":     i18n.Mark("This is not there any more."),
}

// The sentences for the rules a weak password breaks (the core's auth.go: short, long, name, leaked).
var (
	weakShort  = i18n.Mark("This password is too short: at least %d characters.")
	weakLong   = i18n.Mark("This password is too long: at most %d bytes.")
	weakName   = i18n.Mark("This password holds a name of the account.")
	weakLeaked = i18n.Mark("This password is known from leaks, or too common.")
)

// WeakText says in a sentence the rule a weak password breaks, with the number the rule asks for; for a rule the console
// does not know, the general sentence with the rule and its number as the core gave them.
func WeakText(l *i18n.Lang, rule string, n int) string {
	switch rule {
	case "short":
		return l.Tf(weakShort, n)
	case "long":
		return l.Tf(weakLong, n)
	case "name":
		return l.T(weakName)
	case "leaked":
		return l.T(weakLeaked)
	}
	return l.Tf("%s (rule %s, %d)", l.T(RefusalText("weak")), rule, n)
}

// RefusalText is the sentence for a refusal's code, in the key the catalogue translates; "" for a code the console does
// not know.
func RefusalText(code string) string { return refusalText[code] }

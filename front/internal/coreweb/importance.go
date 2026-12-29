// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"log/slog"
	"sync"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The importance of the messages of a list is read in the requests of the list: the core keeps the two header fields that say it, X-Priority and
// Importance, from the arrival of the message (a row of its own), and gives them in the same Email/get as the other properties, without opening the
// file, when no other header field and no property of the body is asked in the call (RFC 8621, 4.1.3). A message that has no row yet, or a field longer
// than the row keeps, is read in its file: the answer is slower, and a file the core cannot read fails the whole call (serverFail; serverUnavailable
// when the room of the raw messages is taken; requestTooLarge when a message as large as the room comes after another that has no row). The page is
// then read again without the two fields: no mark, the list whole.
var markProperties = []string{"header:X-Priority:asText", "header:Importance:asText"}

// withMarks adds the properties of the importance to those of a list's call.
func withMarks(props []string, marks bool) []string {
	if !marks {
		return props
	}
	return append(append([]string{}, props...), markProperties...)
}

// keptFieldsFailed says whether the core failed a call because it could not read a file for a header field.
func keptFieldsFailed(err error) bool {
	var me *MethodError
	return errors.As(err, &me) && (me.Type == "serverFail" || me.Type == "serverUnavailable" || me.Type == "requestTooLarge" || me.Type == "invalidArguments")
}

// importance is what the header fields of a message say of it; without them (none asked, none kept), normal.
func (e coreEmail) importance() mail.Importance {
	return mail.ImportanceOfFields(e.XPriority, e.ImportanceHeader)
}

// worstOf is the importance of a conversation from those of its messages: high if one is, else low if one is.
func worstOf(all []mail.Importance) mail.Importance {
	out := mail.ImportanceNormal
	for _, p := range all {
		if p == mail.ImportanceHigh {
			return p
		}
		if p == mail.ImportanceLow {
			out = p
		}
	}
	return out
}

// isInvalidArguments says whether the core refused the call as it was written (invalidArguments): for the importance, a core that does not give a
// header field in a list (RFC 8621, 4.1.3 asks it of every core; one from before it did not).
func isInvalidArguments(err error) bool {
	var me *MethodError
	return errors.As(err, &me) && me.Type == "invalidArguments"
}

// refusedMarks remembers the connections for which the log has said that the core refuses the header fields of a list: once each, so that a
// list a minute does not fill the journal. A connection is the SHA-256 of its cookie's value: the value itself is not kept in the clear. It is
// bounded: past a thousand connections it drops them.
type refusedMarks struct {
	mu   sync.Mutex
	seen map[[32]byte]bool
}

func (r *refusedMarks) say(connection [32]byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen[connection] {
		return
	}
	if r.seen == nil || len(r.seen) >= 1000 {
		r.seen = map[[32]byte]bool{}
	}
	r.seen[connection] = true
	slog.Warn("importance: the core refuses the header fields of a list; the lists are read without the importance (the front and the core go together)")
}

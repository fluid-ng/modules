// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	zmail "github.com/fluid-ng/modules/front/internal/mail"
)

// The sorting rules of a source whose rules are a Sieve script (the core's, mail.SieveRules) are what the script can say: the screen
// offers no more, and says what it leaves.

// sieveRules says whether the rules of this source are a Sieve script.
func (s *Server) sieveRules() bool { return s.sieve != nil && s.sieve.SieveRules() }

// sieveFields are the fields of a condition a script says: the others (the date, the address book, an invitation, the attachment, the Bcc) have
// no test the core runs.
var sieveFields = []string{zmail.FieldFrom, zmail.FieldTo, zmail.FieldCc, zmail.FieldToOrCc, zmail.FieldSubject, zmail.FieldBody, zmail.FieldHeader,
	zmail.FieldSize, zmail.FieldExchange, zmail.FieldReceipt}

// sieveExchange are the comparisons of « the message » a script says: a list's, and a bulk mailing's.
var sieveExchange = []string{zmail.CompList, zmail.CompBulk}

// ruleFields are the fields the form offers.
func (s *Server) ruleFields() []Option {
	if !s.sieveRules() {
		return fieldsRule
	}
	var out []Option
	for _, o := range fieldsRule {
		if contains(sieveFields, o.Value) {
			out = append(out, o)
		}
	}
	return out
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// ruleComparisons are the comparisons the form offers for each field.
func (s *Server) ruleComparisons() map[string][]Option {
	if !s.sieveRules() {
		return comparisonsRule
	}
	out := map[string][]Option{}
	for _, f := range sieveFields {
		l := comparisonsRule[f]
		if f == zmail.FieldExchange {
			var kept []Option
			for _, o := range l {
				if contains(sieveExchange, strings.TrimPrefix(o.Value, "!")) {
					kept = append(kept, o)
				}
			}
			l = kept
		}
		out[f] = l
	}
	return out
}

// sieveGate says what in a rule a script cannot say, as a person reads it; empty when it can.
func (s *Server) sieveGate(lg *i18n.Lang, e zmail.Rule) string {
	if !s.sieveRules() {
		return ""
	}
	if e.Redirect != "" {
		return lg.T("This server does not redirect messages yet.")
	}
	if e.HighPriority {
		return lg.T("This server has no way to mark a message as high priority.")
	}
	table := s.ruleComparisons()
	for _, c := range e.Conditions {
		cmp := c.Comparison
		if c.Except {
			cmp = "!" + cmp
		}
		ok := false
		for _, o := range table[c.Field] {
			ok = ok || o.Value == cmp
		}
		if !ok {
			return lg.T("This server cannot sort on this condition.")
		}
	}
	return ""
}

// folderTargets are the names the folders are filed into, with the name each is shown by.
func (s *Server) folderTargets(ctx context.Context) map[string]string {
	names := map[string]string{}
	folders, err := s.store.Folders(ctx)
	if err != nil {
		return names
	}
	for _, d := range folders {
		if p := s.targetOf(d); p != "" {
			names[p] = d.Name
		}
	}
	return names
}

// targetOf is the name a rule files a folder under: the rule's path, or, for the rules of a script, the name the script reads.
func (s *Server) targetOf(d zmail.Folder) string {
	if s.sieveRules() {
		if d.IsTag || d.Share || d.View != "" {
			return ""
		}
		return d.RulePath
	}
	return d.Path
}

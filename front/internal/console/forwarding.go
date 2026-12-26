// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The forwarding of an account, as Classic's tab has it: what the user sees and changes in their
// preferences, and the hidden forwarding, which they do not see. The hidden forwarding sends
// someone's mail elsewhere without their knowing: a reading of their mailbox. Adding an address to
// it goes through a summary that says so, then through the second confirmation.

const (
	fwdEnabled = "zimbraFeatureMailForwardingEnabled"  // inherited from the class of service
	fwdUser    = "zimbraPrefMailForwardingAddress"     // comma-separated, the user's own
	fwdNoCopy  = "zimbraPrefMailLocalDeliveryDisabled" // no copy kept in the mailbox
	fwdHidden  = "zimbraMailForwardingAddress"         // one address per value, unseen by the user

	// The server's own bounds, by default: zimbraMailForwardingAddressMaxNumAddrs and
	// zimbraMailForwardingAddressMaxLength. It checks them again.
	maxUserForwards   = 100
	maxUserForwardLen = 4096
	maxHiddenForwards = 256
)

// forwardAttrs: all four go to the journal, before and after, whatever changed.
var forwardAttrs = admin.Attrs{fwdEnabled: nil, fwdUser: nil, fwdNoCopy: nil, fwdHidden: nil}

// forwardFields: the card's form names and their attributes, in the order of the card.
var forwardFields = [][2]string{{"permis", fwdEnabled}, {"adresses", fwdUser}, {"sanscopie", fwdNoCopy}, {"cache", fwdHidden}}

// splitAddresses reads addresses separated by commas, semicolons, spaces or lines, each kept once
// (the case aside), in the order given.
func splitAddresses(v string) []string {
	var out []string
	for _, x := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || unicode.IsSpace(r) }) {
		if !slices.ContainsFunc(out, func(y string) bool { return strings.EqualFold(x, y) }) {
			out = append(out, x)
		}
	}
	return out
}

func sameAddresses(a, b []string) bool {
	return slices.EqualFunc(a, b, strings.EqualFold)
}

// forwardingForm reads the card: the fields the form says it sent and the administrator may set.
func forwardingForm(l *i18n.Lang, r *http.Request, rg admin.Rights) (admin.Attrs, []string, error) {
	offered := map[string]bool{}
	for _, f := range strings.Fields(r.PostFormValue("champs")) {
		offered[f] = true
	}
	next := admin.Attrs{}
	var names []string
	for _, f := range forwardFields {
		form, attr := f[0], f[1]
		if !offered[form] || !rg.CanSet(attr) {
			continue
		}
		v := r.PostFormValue(form)
		switch attr {
		case fwdEnabled:
			v = strings.TrimSpace(v)
			if v != "" && v != "TRUE" && v != "FALSE" {
				return nil, nil, errors.New(l.Tf("unexpected value for %s", form))
			}
			next[attr] = nil
			if v != "" {
				next[attr] = []string{v}
			}
		case fwdUser:
			list := splitAddresses(v)
			if err := checkAddresses(l, list, maxUserForwards, fwdUser); err != nil {
				return nil, nil, err
			}
			joined := strings.Join(list, ",")
			if len(joined) > maxUserForwardLen {
				return nil, nil, errors.New(l.Tf("%s: %d characters at most", l.T(forwardLabels[fwdUser]), maxUserForwardLen))
			}
			next[attr] = nil
			if joined != "" {
				next[attr] = []string{joined}
			}
		case fwdNoCopy:
			next[attr] = []string{"FALSE"}
			if v == "on" || v == "1" || v == "TRUE" {
				next[attr] = []string{"TRUE"}
			}
		case fwdHidden:
			list := splitAddresses(v)
			if err := checkAddresses(l, list, maxHiddenForwards, fwdHidden); err != nil {
				return nil, nil, err
			}
			next[attr] = list
		}
		names = append(names, attr)
	}
	return next, names, nil
}

func checkAddresses(l *i18n.Lang, list []string, max int, attr string) error {
	label := l.T(forwardLabels[attr])
	if len(list) > max {
		return errors.New(l.Tf("%s: %d addresses at most", label, max))
	}
	for _, a := range list {
		if !validAddress(a) {
			return errors.New(l.Tf("%s: “%s” is not an address", label, a))
		}
	}
	return nil
}

// forwardingChanges compares the card with the account. The user's addresses compare as a list:
// « a, b » and « a,b » are the same. An unchecked box over an attribute that is not set changes
// nothing, as on the other forms.
func forwardingChanges(cur, next admin.Attrs, names []string) admin.Attrs {
	changes := admin.Changes(cur, next, names...)
	if _, ok := changes[fwdUser]; ok && sameAddresses(splitAddresses(cur.Get(fwdUser)), splitAddresses(next.Get(fwdUser))) {
		delete(changes, fwdUser)
	}
	if _, ok := changes[fwdHidden]; ok && sameAddresses(cur.All(fwdHidden), next.All(fwdHidden)) {
		delete(changes, fwdHidden)
	}
	if len(cur[fwdNoCopy]) == 0 && changes.Get(fwdNoCopy) == "FALSE" {
		delete(changes, fwdNoCopy)
	}
	return changes
}

// forwardsNowhere: no copy kept, and no address to send the mail to.
func forwardsNowhere(cur, changes admin.Attrs) bool {
	_, user := changes[fwdUser]
	_, noCopy := changes[fwdNoCopy]
	_, hidden := changes[fwdHidden]
	if !user && !noCopy && !hidden {
		return false
	}
	final := typed(cur, changes)
	return final.Bool(fwdNoCopy) && len(splitAddresses(final.Get(fwdUser))) == 0 && len(splitAddresses(strings.Join(final.All(fwdHidden), " "))) == 0
}

// addedHidden: the addresses the changes add to the hidden forwarding.
func addedHidden(cur, changes admin.Attrs) []string {
	if _, ok := changes[fwdHidden]; !ok {
		return nil
	}
	var out []string
	for _, a := range changes.All(fwdHidden) {
		if a != "" && !slices.ContainsFunc(cur.All(fwdHidden), func(b string) bool { return strings.EqualFold(a, b) }) {
			out = append(out, a)
		}
	}
	return out
}

func ouiNon(l *i18n.Lang, v string) string {
	if strings.EqualFold(v, "TRUE") {
		return l.T("yes")
	}
	return l.T("no")
}

// forwardWords says a value of the card as the summary shows it.
func forwardWords(l *i18n.Lang, attr string, a admin.Attrs, class string) string {
	switch attr {
	case fwdEnabled:
		if v := a.Get(attr); v != "" {
			return ouiNon(l, v)
		}
		if class != "" {
			return l.Tf("that of the class (%s)", class)
		}
		return l.T("that of the class")
	case fwdUser:
		if list := splitAddresses(a.Get(attr)); len(list) > 0 {
			return strings.Join(list, ", ")
		}
		return l.T("no address")
	case fwdNoCopy:
		return ouiNon(l, a.Get(attr))
	default:
		if list := splitAddresses(strings.Join(a.All(attr), " ")); len(list) > 0 {
			return strings.Join(list, ", ")
		}
		return l.T("none")
	}
}

var forwardLabels = map[string]string{
	fwdEnabled: i18n.Mark("The user can forward their mail"),
	fwdUser:    i18n.Mark("Forward to"),
	fwdNoCopy:  i18n.Mark("Do not keep a copy in the mailbox"),
	fwdHidden:  i18n.Mark("Hidden forwarding"),
}

// forwardingView: the card on the account page.
type forwardingView struct {
	Champs  string // the fields the administrator may set; empty: the card only reads
	Can     map[string]bool
	Enabled string // the account's own value: "", TRUE or FALSE
	Class   string // the class's value, in words; empty when the console cannot read it
	User    string
	NoCopy  bool
	Hidden  []string
}

// Show: the card appears to whom can change something, or when there is something to read.
func (f forwardingView) Show() bool {
	return f.Champs != "" || f.Enabled != "" || f.User != "" || f.NoCopy || len(f.Hidden) > 0
}

func (f forwardingView) HiddenText() string { return strings.Join(f.Hidden, "\n") }

// classValue reads an attribute in the class of the account: its own, or its domain's, or
// « default »; "" when the console cannot read it.
func classValue(a *admin.Account, cos []admin.COS, domainDefault, attr string) string {
	id := a.Attrs.Get("zimbraCOSId")
	if id == "" {
		id = domainDefault
	}
	for _, c := range cos {
		if (id != "" && c.ID == id) || (id == "" && c.Name == "default") {
			return c.Attrs.Get(attr)
		}
	}
	return ""
}

// classForwarding: whether the class lets the user forward, « oui » or « non »; "" when unknown.
func classForwarding(l *i18n.Lang, a *admin.Account, cos []admin.COS, domainDefault string) string {
	if v := classValue(a, cos, domainDefault, fwdEnabled); v != "" {
		return ouiNon(l, v)
	}
	return ""
}

func newForwardingView(a *admin.Account, rg admin.Rights, class string) forwardingView {
	v := forwardingView{Can: map[string]bool{}, Enabled: strings.ToUpper(a.Attrs.Get(fwdEnabled)), Class: class,
		User: strings.Join(splitAddresses(a.Attrs.Get(fwdUser)), ", "), NoCopy: a.Attrs.Bool(fwdNoCopy), Hidden: a.Attrs.All(fwdHidden)}
	var champs []string
	for _, f := range forwardFields {
		if rg.CanSet(f[1]) {
			v.Can[f[0]] = true
			champs = append(champs, f[0])
		}
	}
	v.Champs = strings.Join(champs, " ")
	return v
}

func (s *Server) setForwarding(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	v := s.accountView(r, se, a)
	next, names, err := forwardingForm(lang(r), r, v.Rights)
	if err != nil {
		s.accountAgain(w, r, se, a, http.StatusBadRequest, &problem{i18n.In(lang(r), err), ""}, nil)
		return
	}
	changes := forwardingChanges(a.Attrs, next, names)
	target := s.prefix + "/comptes/" + url.PathEscape(a.Name)
	if len(changes) == 0 {
		s.done(w, r, se, lang(r).T("Nothing to save."), target)
		return
	}
	if forwardsNowhere(a.Attrs, changes) {
		s.accountAgain(w, r, se, a, http.StatusBadRequest, &problem{lang(r).Tf("“%s” needs a forwarding address: without one, the mail would go nowhere.", lang(r).T(forwardLabels[fwdNoCopy])), ""}, next)
		return
	}
	carried := []string{"champs", "certain"}
	for _, f := range forwardFields {
		carried = append(carried, f[0])
	}
	added := addedHidden(a.Attrs, changes)
	switch {
	case len(added) > 0:
		to := strings.Join(added, ", ")
		warning := lang(r).Tf("The mail of %s also goes to %s, without %s seeing it.", a.Name, to, a.Name)
		if r.PostFormValue("certain") == "" {
			var fields [][2]string
			for _, n := range carried {
				if x := r.PostFormValue(n); x != "" && n != "certain" {
					fields = append(fields, [2]string{n, x})
				}
			}
			var recap []changeView
			shown := typed(a.Attrs, changes)
			for _, f := range forwardFields {
				if _, ok := changes[f[1]]; ok {
					recap = append(recap, changeView{Label: lang(r).T(forwardLabels[f[1]]), Before: forwardWords(lang(r), f[1], a.Attrs, v.Forwarding.Class),
						After: forwardWords(lang(r), f[1], shown, v.Forwarding.Class)})
				}
			}
			s.render(w, r, se, http.StatusOK, "serveur-recap", page{Section: "domaines", Title: "Check the changes", Data: serverRecapView{
				Where: a.Name, Fil: [2]string{v.Domain, s.prefix + "/domaines/" + url.PathEscape(v.Domain)}, Rows: len(recap), Changes: recap,
				Warnings: []string{warning}, Fields: fields, Back: target, Action: target + "/transfert", Fresh: s.fresh(se)}})
			return
		}
		if !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: target, Fields: carried}, lang(r).Tf("Hidden forwarding of %s: the mail also goes to %s, without %s seeing it.", a.Name, to, a.Name)) {
			return
		}
	case s.adminAccount(r, se, a):
		if !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: target, Fields: carried},
			lang(r).Tf("Change the forwarding of the administrator %s: %s.", a.Name, strings.Join(changedLabels(lang(r), changes), ", "))) {
			return
		}
	}
	t := &Target{Type: "account", ID: a.ID, Name: a.Name}
	act, err := s.begin(r, se, "account.forwarding", []string{"ModifyAccount"}, t, before(a.Attrs, forwardAttrs))
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	na, err := s.dir.ModifyAccount(ctx, a.ID, changes)
	act.End(err, after(na, forwardAttrs))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.accountAgain(w, r, se, a, status, pb, next)
		}
		return
	}
	s.done(w, r, se, lang(r).T("Forwarding saved."), target)
}

func changedLabels(l *i18n.Lang, changes admin.Attrs) []string {
	var out []string
	for _, f := range forwardFields {
		if _, ok := changes[f[1]]; ok {
			label := l.T(forwardLabels[f[1]])
			out = append(out, strings.ToLower(label[:1])+label[1:])
		}
	}
	return out
}

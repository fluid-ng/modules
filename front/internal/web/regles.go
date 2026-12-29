// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
	zmail "github.com/fluid-ng/modules/front/internal/mail"
)

// Option is a choice of a dropdown list.
type Option struct {
	Value, Name string
	Chosen      bool
}

// RuleView is a rule displayed in the settings.
type RuleView struct {
	zmail.Rule
	If, Then string
	// Absent: the folder the rule files into is not one of the account's (a script makes it again).
	Absent bool
}

// RowCondition is a condition as the form presents it: the missing attachment is a field, and an
// inverted condition a comparison.
type RowCondition struct {
	Field, Comparison, Header, Value string
	Subject, Part, LetterCase        string
	Comparisons                      []Option
	WithoutValue                     bool
}

// RuleFormView is a rule's form.
type RuleFormView struct {
	SettingsHeader
	Old            string
	Direction      string // "envoi" for rules on sent mail
	Back           string // the mail this filter was started from
	Rule           zmail.Rule
	Rows           []RowCondition
	Fields, Topics []Option
	Parts          []Option
	Table          string // comparisons by field, for reglages.js
	Folders, Tags  []Option
}

func option(value, name string) Option { return Option{Value: value, Name: name} }

var (
	fieldsRule = []Option{option(zmail.FieldFrom, i18n.Mark("From")), option(zmail.FieldTo, i18n.Mark("To")), option(zmail.FieldCc, i18n.Mark("Cc")), option(zmail.FieldToOrCc, i18n.Mark("To or Cc")),
		option(zmail.FieldBcc, i18n.Mark("Bcc")), option(zmail.FieldSubject, i18n.Mark("Subject")), option(zmail.FieldBody, i18n.Mark("Message body")), option(zmail.FieldHeader, i18n.Mark("Header")),
		option(zmail.FieldAttachment, i18n.Mark("Attachment")), option(zmail.FieldSize, i18n.Mark("Size")), option(zmail.FieldDate, i18n.Mark("Date")), option(zmail.FieldAddressBook, i18n.Mark("Address book")),
		option(zmail.FieldInvitation, i18n.Mark("Invitation")), option(zmail.FieldExchange, i18n.Mark("Message")), option(zmail.FieldReceipt, i18n.Mark("Read receipt"))}
	topicsRule = []Option{option(zmail.FieldFrom, i18n.Mark("From")), option(zmail.FieldTo, i18n.Mark("To")), option(zmail.FieldCc, i18n.Mark("Cc")), option(zmail.FieldToOrCc, i18n.Mark("To or Cc"))}
	partsRule  = []Option{option("", i18n.Mark("Whole address")), option(zmail.PartDomain, i18n.Mark("Domain")), option(zmail.PartLocal, i18n.Mark("Before the @"))}

	textRule = []Option{option(zmail.CompContains, i18n.Mark("contains")), option("!"+zmail.CompContains, i18n.Mark("does not contain")),
		option(zmail.CompIs, i18n.Mark("is")), option("!"+zmail.CompIs, i18n.Mark("is not")),
		option(zmail.CompPattern, i18n.Mark("matches")), option("!"+zmail.CompPattern, i18n.Mark("does not match"))}
	presenceRule = []Option{option(zmail.CompExists, i18n.Mark("exists")), option("!"+zmail.CompExists, i18n.Mark("does not exist"))}

	// comparisonsRule lists what each field can be compared with.
	comparisonsRule = map[string][]Option{
		zmail.FieldFrom: textRule, zmail.FieldTo: textRule, zmail.FieldCc: textRule, zmail.FieldToOrCc: textRule, zmail.FieldBcc: textRule,
		zmail.FieldSubject:    slices.Concat(textRule, presenceRule),
		zmail.FieldHeader:     slices.Concat(textRule, presenceRule),
		zmail.FieldBody:       {option(zmail.CompContains, i18n.Mark("contains")), option("!"+zmail.CompContains, i18n.Mark("does not contain"))},
		zmail.FieldAttachment: {option(zmail.CompExists, i18n.Mark("present")), option("!"+zmail.CompExists, i18n.Mark("absent"))},
		zmail.FieldSize: {option(zmail.CompPlus, i18n.Mark("larger than")), option("!"+zmail.CompPlus, i18n.Mark("not larger than")),
			option(zmail.CompMinus, i18n.Mark("smaller than")), option("!"+zmail.CompMinus, i18n.Mark("not smaller than"))},
		zmail.FieldDate: {option(zmail.CompBefore, i18n.Mark("before")), option("!"+zmail.CompBefore, i18n.Mark("on or after")),
			option(zmail.CompAfter, i18n.Mark("after")), option("!"+zmail.CompAfter, i18n.Mark("on or before"))},
		zmail.FieldAddressBook: {option(zmail.CompContacts, i18n.Mark("is in my contacts")), option("!"+zmail.CompContacts, i18n.Mark("is not in my contacts")),
			option(zmail.CompFrequent, i18n.Mark("is a frequent contact")), option("!"+zmail.CompFrequent, i18n.Mark("is not a frequent contact")),
			option(zmail.CompMe, i18n.Mark("is me")), option("!"+zmail.CompMe, i18n.Mark("is not me"))},
		zmail.FieldInvitation: {option(zmail.CompRequest, i18n.Mark("is an invitation")), option("!"+zmail.CompRequest, i18n.Mark("is not an invitation")),
			option(zmail.CompResponse, i18n.Mark("is a reply to an invitation")), option("!"+zmail.CompResponse, i18n.Mark("is not a reply to an invitation"))},
		zmail.FieldExchange: {option(zmail.CompLance, i18n.Mark("in an exchange I started")), option("!"+zmail.CompLance, i18n.Mark("not in an exchange I started")),
			option(zmail.CompParticipates, i18n.Mark("in an exchange I wrote in")), option("!"+zmail.CompParticipates, i18n.Mark("not in an exchange I wrote in")),
			option(zmail.CompBulk, i18n.Mark("is a bulk mailing")), option("!"+zmail.CompBulk, i18n.Mark("is not a bulk mailing")),
			option(zmail.CompList, i18n.Mark("comes from a mailing list")), option("!"+zmail.CompList, i18n.Mark("does not come from a mailing list")),
			option(zmail.CompHigh, i18n.Mark("of high importance")), option(zmail.CompNormal, i18n.Mark("of normal importance")), option(zmail.CompLow, i18n.Mark("of low importance")),
			option(zmail.CompFlagged, i18n.Mark("is flagged")), option("!"+zmail.CompFlagged, i18n.Mark("is not flagged")),
			option(zmail.CompHighPriority, i18n.Mark("is high priority")), option("!"+zmail.CompHighPriority, i18n.Mark("is not high priority")),
			option(zmail.CompRead, i18n.Mark("is read")), option("!"+zmail.CompRead, i18n.Mark("is not read"))},
		zmail.FieldReceipt: {option(zmail.CompExists, i18n.Mark("is a read receipt")), option("!"+zmail.CompExists, i18n.Mark("is not a read receipt"))},
	}

	sizeRule   = regexp.MustCompile(`^\d{1,10}[KMG]?$`)
	nameHeader = regexp.MustCompile(`^[A-Za-z0-9-]{1,100}$`)
)

// optionsIn is a list of options with their names in the language of the page: the lists above are in
// English, the key of each name.
func optionsIn(l *i18n.Lang, in []Option) []Option {
	out := make([]Option, len(in))
	for i, o := range in {
		out[i] = Option{Value: o.Value, Name: l.T(o.Name), Chosen: o.Chosen}
	}
	return out
}

// comparisonTable is what reglages.js needs to follow a change of field.
func comparisonTable(l *i18n.Lang) string { return comparisonTableOf(l, comparisonsRule) }

func comparisonTableOf(l *i18n.Lang, all map[string][]Option) string {
	table := make(map[string][]Option, len(all))
	for field, options := range all {
		table[field] = optionsIn(l, options)
	}
	b, _ := json.Marshal(table)
	return string(b)
}

func hasValue(field, comparison string) bool {
	switch field {
	case zmail.FieldAttachment, zmail.FieldReceipt, zmail.FieldAddressBook, zmail.FieldInvitation, zmail.FieldExchange:
		return false
	}
	return strings.TrimPrefix(comparison, "!") != zmail.CompExists
}

func nameOption(lg *i18n.Lang, l []Option, value string) string {
	if i := slices.IndexFunc(l, func(o Option) bool { return o.Value == value }); i >= 0 {
		return lg.T(l[i].Name)
	}
	return value
}

func rowOf(c zmail.Condition) RowCondition {
	l := RowCondition{Field: c.Field, Comparison: c.Comparison, Header: c.Header, Value: c.Value, Part: c.Part}
	if c.Except {
		l.Comparison = "!" + c.Comparison
	}
	if c.Field == zmail.FieldAddressBook {
		l.Subject, l.Header = c.Header, ""
	}
	if c.LetterCase {
		l.LetterCase = "1"
	}
	return l
}

// ifRule summarizes a rule's conditions in one line.
func ifRule(lg *i18n.Lang, r zmail.Rule) string {
	chunks := make([]string, 0, len(r.Conditions))
	for _, c := range r.Conditions {
		l := rowOf(c)
		subject := nameOption(lg, fieldsRule, c.Field)
		switch c.Field {
		case zmail.FieldHeader:
			subject = c.Header
		case zmail.FieldAddressBook:
			subject = nameOption(lg, topicsRule, c.Header)
		case zmail.FieldExchange, zmail.FieldInvitation, zmail.FieldReceipt:
			subject = lg.T("The message")
		}
		chunk := subject + " " + nameOption(lg, comparisonsRule[c.Field], l.Comparison)
		if c.Part != "" {
			chunk = subject + " (" + strings.ToLower(nameOption(lg, partsRule, c.Part)) + ") " + nameOption(lg, comparisonsRule[c.Field], l.Comparison)
		}
		switch {
		case c.Field == zmail.FieldSize || c.Field == zmail.FieldDate:
			chunk += " " + c.Value
		case hasValue(c.Field, c.Comparison):
			chunk += " " + lg.Tf("\"%s\"", c.Value)
		}
		if c.LetterCase {
			chunk += " (" + lg.T("exact case") + ")"
		}
		chunks = append(chunks, chunk)
	}
	if r.All {
		return strings.Join(chunks, " "+lg.T("and")+" ")
	}
	return strings.Join(chunks, " "+lg.T("or")+" ")
}

// thenRule summarizes what it does.
func thenRule(lg *i18n.Lang, r zmail.Rule, names map[string]string) string {
	var l []string
	if r.Folder != "" {
		name := names[r.Folder]
		if name == "" {
			name = strings.TrimPrefix(r.Folder, "/")
		}
		l = append(l, lg.Tf("file in %s", name))
	}
	if r.Tag != "" {
		l = append(l, lg.Tf("apply the label %s", r.Tag))
	}
	if r.Redirect != "" {
		l = append(l, lg.Tf("redirect to %s", r.Redirect))
	}
	if r.Flagged {
		l = append(l, lg.T("flag it"))
	}
	if r.Read {
		l = append(l, lg.T("mark it as read"))
	}
	if r.HighPriority {
		l = append(l, lg.T("mark it as high priority"))
	}
	if r.Keep {
		l = append(l, lg.T("keep it"))
	}
	if r.Delete {
		l = append(l, lg.T("delete it"))
	}
	if r.Stop {
		l = append(l, lg.T("stop there"))
	}
	return strings.Join(l, ", ")
}

// namesFolders gives the displayed name of each path. An unreadable folder list must not close the
// settings: the path will be displayed.
func (s *Server) namesFolders(ctx context.Context) map[string]string {
	return s.folderTargets(ctx)
}

// optionsRule prepares the form's lists. A folder or label that has disappeared remains offered:
// saving another change must not silently erase them.
func (s *Server) optionsRule(ctx context.Context, v *RuleFormView) error {
	folders, err := s.store.Folders(ctx)
	if err != nil {
		return err
	}
	folder, tag := v.Rule.Folder, v.Rule.Tag
	for _, d := range folders {
		switch {
		case d.IsTag:
			v.Tags = append(v.Tags, Option{Value: d.Name, Name: d.Name, Chosen: d.Name == tag})
			if d.Name == tag {
				tag = ""
			}
		case s.targetOf(d) != "" && (s.sieveRules() || mailFolder(d)):
			p := s.targetOf(d)
			v.Folders = append(v.Folders, Option{Value: p, Name: d.Name, Chosen: p == folder})
			if p == folder {
				folder = ""
			}
		}
	}
	if folder != "" {
		v.Folders = append(v.Folders, Option{Value: folder, Name: strings.TrimPrefix(folder, "/"), Chosen: true})
	}
	if tag != "" {
		v.Tags = append(v.Tags, Option{Value: tag, Name: tag, Chosen: true})
	}
	return nil
}

func (s *Server) renderFormRule(w http.ResponseWriter, r *http.Request, v RuleFormView, code int) {
	if err := s.optionsRule(r.Context(), &v); err != nil {
		s.failure(w, r, err)
		return
	}
	failure := v.Error
	lg := lang(r)
	v.SettingsHeader, v.Fields, v.Topics, v.Parts, v.Table = s.settingsHeader(w, r, "filtres"), optionsIn(lg, s.ruleFields()), optionsIn(lg, topicsRule), optionsIn(lg, partsRule), comparisonTableOf(lg, s.ruleComparisons())
	v.Error = failure
	if len(v.Rows) == 0 {
		v.Rows = []RowCondition{{Field: zmail.FieldFrom, Comparison: zmail.CompContains}}
	}
	for i := range v.Rows {
		l := &v.Rows[i]
		l.Comparisons, l.WithoutValue = optionsIn(lg, s.ruleComparisons()[l.Field]), !hasValue(l.Field, l.Comparison)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, r, "regle-form", v)
}

// filterSetOf reads which rules a page is about.
func filterSetOf(r *http.Request) (zmail.FilterSet, string) {
	if r.FormValue("sens") == "envoi" {
		return zmail.Outgoing, "envoi"
	}
	return zmail.Incoming, ""
}

func (s *Server) rulesPage(direction, ok string) string {
	q := url.Values{}
	if direction != "" {
		q.Set("sens", direction)
	}
	if ok != "" {
		q.Set("ok", ok)
	}
	if len(q) == 0 {
		return s.prefix + "/reglages/filtres"
	}
	return s.prefix + "/reglages/filtres?" + q.Encode()
}

// formRule opens a rule, or an empty form without a name in the address.
func (s *Server) formRule(w http.ResponseWriter, r *http.Request) {
	// A rare page, opened often just after a folder was made elsewhere: its list of folders is read anew (the kept one is good for 20 seconds).
	r = r.WithContext(zmail.WithFreshFolders(r.Context()))
	set, direction := filterSetOf(r)
	name := r.URL.Query().Get("nom")
	if folder, conv := r.URL.Query().Get("fil"), r.URL.Query().Get("conv"); name == "" && conv != "" {
		m, err := s.mailInFolder(r.Context(), folder, conv)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		c, name, sent := filterFromMail(lang(r), m)
		v := RuleFormView{Rule: zmail.Rule{Active: true, Name: name}, Rows: []RowCondition{rowOf(c)},
			Back: s.prefix + "/d/" + url.PathEscape(folder) + "/m/" + url.PathEscape(conv)}
		if sent {
			v.Direction = "envoi"
		}
		s.renderFormRule(w, r, v, http.StatusOK)
		return
	}
	if email, label, ok := addressOfPalette(r.URL.Query().Get("de") + "|" + r.URL.Query().Get("nomde")); name == "" && ok {
		// From the menu of an address: its mails.
		c := zmail.Condition{Field: zmail.FieldFrom, Comparison: zmail.CompContains, Value: email}
		ruleName := lang(r).Tf("Messages from %s", cmp.Or(label, email))
		if rs := []rune(ruleName); len(rs) > 128 {
			ruleName = string(rs[:128])
		}
		s.renderFormRule(w, r, RuleFormView{Direction: direction, Rule: zmail.Rule{Active: true, Name: ruleName}, Rows: []RowCondition{rowOf(c)}}, http.StatusOK)
		return
	}
	if name == "" {
		s.renderFormRule(w, r, RuleFormView{Direction: direction, Rule: zmail.Rule{Active: true}}, http.StatusOK)
		return
	}
	rules, err := s.store.Rules(r.Context(), set)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	// The page hands back the print of the rule it showed: two rules can bear the same name (Zimbra keeps them), and the rule may have changed.
	seenPrint := r.URL.Query().Get("empreinte")
	i := slices.IndexFunc(rules, func(e zmail.Rule) bool { return e.Name == name && (seenPrint == "" || e.Print == seenPrint) })
	if i < 0 && seenPrint != "" {
		s.failure(w, r, zmail.ErrRulesChanged)
		return
	}
	if i < 0 || rules[i].Advanced {
		// An advanced rule does not open: saving it would truncate it.
		s.failure(w, r, zmail.ErrNotFound)
		return
	}
	v := RuleFormView{Old: name, Direction: direction, Rule: rules[i]}
	for _, c := range rules[i].Conditions {
		v.Rows = append(v.Rows, rowOf(c))
	}
	s.renderFormRule(w, r, v, http.StatusOK)
}

// ruleFromMailLink opens the filter form filled from a conversation.
func (s *Server) ruleFromMailLink(folder, conv string) string {
	return s.prefix + "/reglages/regles/modifier?fil=" + url.QueryEscape(folder) + "&conv=" + url.QueryEscape(conv)
}

// filterFromMail proposes what mail like this one has in common: its mailing list when it has one,
// its sender otherwise, and for mail we sent, its first recipient, in the rules on sent mail.
// Classic adds the Cc and the exact subject, and such a filter never matches again.
func filterFromMail(lg *i18n.Lang, m *zmail.Message) (c zmail.Condition, name string, sent bool) {
	switch {
	case m.ListID != "":
		c, name = zmail.Condition{Field: zmail.FieldHeader, Header: "List-Id", Comparison: zmail.CompContains, Value: m.ListID}, lg.Tf("List %s", m.ListID)
	case m.FolderID == zmail.FolderSent && len(m.ListTo) > 0:
		a := m.ListTo[0]
		c, name, sent = zmail.Condition{Field: zmail.FieldTo, Comparison: zmail.CompContains, Value: a.Email}, lg.Tf("Messages to %s", cmp.Or(a.Name, a.Email)), true
	default:
		c, name = zmail.Condition{Field: zmail.FieldFrom, Comparison: zmail.CompContains, Value: m.Email}, lg.Tf("Messages from %s", cmp.Or(m.From, m.Email))
	}
	if r := []rune(name); len(r) > 128 {
		name = string(r[:128])
	}
	return c, name, sent
}

// conditionOf translates a form line, and says what is wrong.
func conditionOf(lg *i18n.Lang, l RowCondition) (zmail.Condition, string) {
	options, known := comparisonsRule[l.Field]
	if !known {
		return zmail.Condition{Field: l.Field}, lg.T("This field does not exist.")
	}
	if !slices.ContainsFunc(options, func(o Option) bool { return o.Value == l.Comparison }) {
		return zmail.Condition{Field: l.Field}, lg.T("This comparison does not exist for this field.")
	}
	c := zmail.Condition{Field: l.Field, Comparison: strings.TrimPrefix(l.Comparison, "!"), Except: strings.HasPrefix(l.Comparison, "!")}
	switch l.Field {
	case zmail.FieldFrom, zmail.FieldTo, zmail.FieldCc, zmail.FieldToOrCc, zmail.FieldBcc:
		c.Value, c.LetterCase = strings.TrimSpace(l.Value), l.LetterCase != ""
		if l.Part == zmail.PartDomain || l.Part == zmail.PartLocal {
			c.Part = l.Part
		}
	case zmail.FieldSubject, zmail.FieldBody:
		c.Value, c.LetterCase = strings.TrimSpace(l.Value), l.LetterCase != ""
	case zmail.FieldHeader:
		c.Header, c.Value, c.LetterCase = strings.TrimSpace(l.Header), strings.TrimSpace(l.Value), l.LetterCase != ""
		if !nameHeader.MatchString(c.Header) {
			return c, lg.T("Write the name of the header, for instance List-Id.")
		}
	case zmail.FieldSize:
		c.Value = strings.ToUpper(strings.TrimSpace(l.Value))
		if !sizeRule.MatchString(c.Value) {
			return c, lg.T("Write a size such as 500K, 5M or 2G.")
		}
	case zmail.FieldDate:
		c.Value = strings.TrimSpace(l.Value)
		if _, err := time.Parse(time.DateOnly, c.Value); err != nil {
			return c, lg.T("Choose a date.")
		}
	case zmail.FieldAddressBook:
		c.Header = l.Subject
		if !slices.ContainsFunc(topicsRule, func(o Option) bool { return o.Value == l.Subject }) {
			return c, lg.T("Choose the address to check.")
		}
	}
	if c.Comparison == zmail.CompExists {
		c.Value, c.LetterCase = "", false
	}
	return c, ""
}

// ruleOfForm reads and checks the form. Without a reason for refusal, the rule is ready to go.
func ruleOfForm(r *http.Request) (zmail.Rule, []RowCondition, string) {
	lg := lang(r)
	f := r.PostForm
	e := zmail.Rule{Name: strings.TrimSpace(f.Get("nom")), Active: f.Get("active") != "", All: f.Get("mode") == "toutes",
		Folder: f.Get("dossier"), Tag: f.Get("etiquette"), Redirect: strings.TrimSpace(f.Get("rediriger")),
		Flagged: f.Get("suivi") != "", Read: f.Get("lu") != "", HighPriority: f.Get("prioritaire") != "", Keep: f.Get("garder") != "", Delete: f.Get("supprimer") != "", Stop: f.Get("arreter") != ""}
	fields, cmps, headers, values := f["champ"], f["comparaison"], f["entete"], f["valeur"]
	topics, parts, letterCases := f["sujet"], f["partie"], f["casse"]
	if len(cmps) != len(fields) || len(headers) != len(fields) || len(values) != len(fields) ||
		len(topics) != len(fields) || len(parts) != len(fields) || len(letterCases) != len(fields) {
		return e, nil, lg.T("Incomplete form.")
	}
	var rows []RowCondition
	pattern := ""
	for i := range fields {
		l := RowCondition{Field: fields[i], Comparison: cmps[i], Header: headers[i], Value: values[i],
			Subject: topics[i], Part: parts[i], LetterCase: letterCases[i]}
		if strings.TrimSpace(l.Value) == "" && hasValue(l.Field, l.Comparison) {
			continue // line left empty
		}
		rows = append(rows, l)
		c, m := conditionOf(lg, l)
		if m != "" && pattern == "" {
			pattern = m
		}
		e.Conditions = append(e.Conditions, c)
	}
	switch {
	case pattern != "":
	case e.Name == "":
		pattern = lg.T("Give this filter a name.")
	case utf8.RuneCountInString(e.Name) > 128 || strings.ContainsAny(e.Name, "\r\n"):
		pattern = lg.T("This name will not do: one line of 128 characters at most.")
	case len(e.Conditions) == 0:
		pattern = lg.T("Add at least one condition.")
	case e.Folder == "" && e.Tag == "" && e.Redirect == "" && !e.Flagged && !e.Read && !e.HighPriority && !e.Keep && !e.Delete:
		pattern = lg.T("Choose what this filter does.")
	case e.Delete && (e.Folder != "" || e.Keep):
		pattern = lg.T("A deleted message cannot also be filed or kept.")
	case e.Redirect != "":
		a, err := mail.ParseAddress(e.Redirect)
		if err != nil {
			pattern = lg.T("This redirection address is not valid.")
		} else {
			e.Redirect = a.Address
		}
	}
	return e, rows, pattern
}

func (s *Server) saveRule(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	old := r.PostFormValue("ancien")
	ctx := zmail.WithRulesSeen(r.Context(), zmail.RulesSeen{Print: r.PostFormValue("empreinte")})
	set, direction := filterSetOf(r)
	e, rows, pattern := ruleOfForm(r)
	e.Print = r.PostFormValue("empreinte") // the form that comes back after a refusal keeps it
	if pattern == "" {
		pattern = s.sieveGate(lang(r), e)
	}
	if pattern == "" {
		err := s.store.SaveRule(ctx, set, old, e)
		var said *zmail.Said
		switch {
		case errors.As(err, &said):
			pattern = i18n.In(lang(r), said.Err)
		case errors.Is(err, zmail.ErrExistsAlready):
			pattern = lang(r).T("A filter already has this name.")
		case errors.Is(err, zmail.ErrSession):
			s.failure(w, r, err)
			return
		case err != nil:
			// Nothing is lost: the form comes back with what was typed, and the list on the server
			// is untouched.
			s.log.Warn("filter refused", "err", err)
			pattern = lang(r).T("The server refused this filter. Nothing has changed.")
		}
	}
	if pattern != "" {
		s.renderFormRule(w, r, RuleFormView{SettingsHeader: SettingsHeader{Error: pattern}, Old: old, Direction: direction, Rule: e, Rows: rows}, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, s.rulesPage(direction, "regle"), http.StatusSeeOther)
}

// actRule enables, moves or deletes a rule, without touching its content.
func (s *Server) actRule(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx, name, ok := zmail.WithRulesSeen(r.Context(), zmail.RulesSeen{Print: r.PostFormValue("empreinte")}), r.PostFormValue("nom"), "regle"
	set, direction := filterSetOf(r)
	var err error
	switch r.PostFormValue("op") {
	case "activer":
		err = s.store.ActivateRule(ctx, set, name, true)
	case "desactiver":
		err = s.store.ActivateRule(ctx, set, name, false)
	case "monter":
		err = s.store.MoveRule(ctx, set, name, -1)
	case "descendre":
		err = s.store.MoveRule(ctx, set, name, 1)
	case "supprimer":
		err, ok = s.store.DeleteRule(ctx, set, name), "regle-supprimee"
	default:
		http.Error(w, lang(r).T("Unknown action."), http.StatusBadRequest)
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	http.Redirect(w, r, s.rulesPage(direction, ok), http.StatusSeeOther)
}

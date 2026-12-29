// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// rulesZ reads the complete list of rules, raw: ModifyFilterRules replaces the whole list, and what
// the front cannot read must go back unchanged.
func (s *Store) rulesZ(ctx context.Context, set mail.FilterSet) ([]map[string]any, error) {
	var rep struct {
		FilterRules []struct {
			FilterRule []map[string]any `json:"filterRule"`
		} `json:"filterRules"`
	}
	if err := s.call(ctx, filterRequest("Get", set), map[string]any{"_jsns": nsMail}, &rep); err != nil {
		return nil, err
	}
	if len(rep.FilterRules) == 0 {
		return nil, nil
	}
	return rep.FilterRules[0].FilterRule, nil
}

// filterRequest names a request: rules for sent mail have their own, with the same content.
func filterRequest(verb string, set mail.FilterSet) string {
	if set == mail.Outgoing {
		return verb + "OutgoingFilterRules"
	}
	return verb + "FilterRules"
}

// writeRules writes the whole list. SOAP has no write that holds to what was read (nothing like the core's ifInState): ModifyFilterRules
// replaces the list. Each gesture reads the list just before, in the same call, and judges what the page showed against it (seenRule); what
// remains is the time between that reading and this writing, one round trip, in which a change made by another client is overwritten.
func (s *Store) writeRules(ctx context.Context, set mail.FilterSet, rules []map[string]any) error {
	if rules == nil {
		rules = []map[string]any{}
	}
	return s.call(ctx, filterRequest("Modify", set), map[string]any{"_jsns": nsMail, "filterRules": []any{map[string]any{"filterRule": rules}}}, nil)
}

// rulePrint is the print of a rule as the server keeps it: its name and its text, the same make as the core's (mail.RulePrint). The text is
// the JSON of the rule, whose keys are sorted: the same rule is the same print.
func rulePrint(z map[string]any) string {
	b, _ := json.Marshal(z)
	return mail.RulePrint(fieldText(z, "name"), string(b))
}

// seenRule finds the rule a gesture is about. A page hands back the print of the rule it showed: the rule is the one that has it, and none
// other, whatever its name: Zimbra keeps two rules of the same name, and one can have been changed elsewhere since the page. Without a print,
// by the name, the first that bears it.
func seenRule(ctx context.Context, rules []map[string]any, name string) (int, error) {
	if p := mail.RulesSeenIn(ctx).Print; p != "" {
		if i := slices.IndexFunc(rules, func(z map[string]any) bool { return rulePrint(z) == p }); i >= 0 {
			return i, nil
		}
		return -1, mail.ErrRulesChanged
	}
	if i := rankRule(rules, name); i >= 0 {
		return i, nil
	}
	return -1, mail.ErrNotFound
}

// CreateRule adds a rule that labels a sender's messages.
func (s *Store) CreateRule(ctx context.Context, name, sender, tag string) error {
	rules, err := s.rulesZ(ctx, mail.Incoming)
	if err != nil {
		return err
	}
	return s.writeRules(ctx, mail.Incoming, append(rules, writeRule(mail.Rule{Name: name, Active: true, Tag: tag,
		Conditions: []mail.Condition{{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: sender}}})))
}

// Rules lists the sorting rules.
func (s *Store) Rules(ctx context.Context, set mail.FilterSet) ([]mail.Rule, error) {
	rules, err := s.rulesZ(ctx, set)
	if err != nil {
		return nil, err
	}
	out := make([]mail.Rule, 0, len(rules))
	for _, r := range rules {
		rule := readRule(r)
		rule.Print = rulePrint(r)
		out = append(out, rule)
	}
	return out, nil
}

func rankRule(rules []map[string]any, name string) int {
	return slices.IndexFunc(rules, func(r map[string]any) bool { return r["name"] == name })
}

// SaveRule creates a rule, or replaces the one that was called old without changing its rank.
func (s *Store) SaveRule(ctx context.Context, set mail.FilterSet, old string, r mail.Rule) error {
	rules, err := s.rulesZ(ctx, set)
	if err != nil {
		return err
	}
	for _, e := range rules {
		if name := fieldText(e, "name"); strings.EqualFold(name, r.Name) && name != old {
			return mail.ErrExistsAlready
		}
	}
	if old == "" {
		return s.writeRules(ctx, set, append(rules, writeRule(r)))
	}
	i, err := seenRule(ctx, rules, old)
	if err != nil {
		return err
	}
	rules[i] = writeRule(r)
	return s.writeRules(ctx, set, rules)
}

// ActivateRule turns a rule on or off, without touching the rest.
func (s *Store) ActivateRule(ctx context.Context, set mail.FilterSet, name string, active bool) error {
	rules, err := s.rulesZ(ctx, set)
	if err != nil {
		return err
	}
	i, err := seenRule(ctx, rules, name)
	if err != nil {
		return err
	}
	rules[i]["active"] = active
	return s.writeRules(ctx, set, rules)
}

// MoveRule changes its rank: rules apply in the order of the list.
func (s *Store) MoveRule(ctx context.Context, set mail.FilterSet, name string, direction int) error {
	rules, err := s.rulesZ(ctx, set)
	if err != nil {
		return err
	}
	i, err := seenRule(ctx, rules, name)
	if err != nil {
		return err
	}
	j := i + direction
	if j < 0 || j >= len(rules) {
		return nil
	}
	rules[i], rules[j] = rules[j], rules[i]
	return s.writeRules(ctx, set, rules)
}

// DeleteRule removes a rule, and keeps all the others, those of the same name too.
func (s *Store) DeleteRule(ctx context.Context, set mail.FilterSet, name string) error {
	rules, err := s.rulesZ(ctx, set)
	if err != nil {
		return err
	}
	i, err := seenRule(ctx, rules, name)
	if err != nil {
		return err
	}
	return s.writeRules(ctx, set, slices.Delete(rules, i, i+1))
}

// ApplyRule runs a rule on messages of the account, by their identifiers: never a query, which the
// server would run on the whole folder before refusing a batch above zimbraFilterBatchSize. Only
// numbers go, the account's own items: a share's message is not filtered by this account's rules.
func (s *Store) ApplyRule(ctx context.Context, set mail.FilterSet, name string, ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	for _, id := range ids {
		if !ownItem.MatchString(id) {
			return 0, mail.ErrNotFound
		}
	}
	var rep struct {
		M []struct {
			IDs string `json:"ids"`
		} `json:"m"`
	}
	request := "ApplyFilterRules"
	if set == mail.Outgoing {
		request = "ApplyOutgoingFilterRules"
	}
	err := s.call(ctx, request, map[string]any{"_jsns": nsMail, "m": map[string]any{"ids": strings.Join(ids, ",")},
		"filterRules": []any{map[string]any{"filterRule": []any{map[string]any{"name": name}}}}}, &rep)
	if err != nil {
		return 0, err
	}
	if len(rep.M) == 0 || rep.M[0].IDs == "" {
		return 0, nil
	}
	return len(strings.Split(rep.M[0].IDs, ",")), nil
}

// FolderMessages lists a folder's messages by identifier, the most recent first, as Classic's
// ZmProgressController does: identifiers only, and the next page after a cursor (the last message
// and its date), which holds when the rule has moved the messages listed out of the folder. The
// folder goes into a query: only an item identifier does; the position, only « id:date ».
func (s *Store) FolderMessages(ctx context.Context, folderID, after string, limit int) ([]string, string, error) {
	if !itemID.MatchString(folderID) || after != "" && !position.MatchString(after) {
		return nil, "", mail.ErrNotFound
	}
	req := map[string]any{"_jsns": nsMail, "types": "message", "query": `inid:"` + folderID + `"`, "sortBy": "dateDesc",
		"limit": limit, "resultMode": "IDS"}
	if after != "" {
		id, date, _ := strings.Cut(after, ":")
		req["cursor"] = map[string]any{"id": id, "sortVal": date}
	}
	var rep struct {
		Hit []struct {
			ID string `json:"id"`
			SF string `json:"sf"`
		} `json:"hit"`
		More flag `json:"more"`
	}
	if err := s.call(ctx, "Search", req, &rep); err != nil {
		return nil, "", err
	}
	ids := make([]string, 0, len(rep.Hit))
	for _, h := range rep.Hit {
		ids = append(ids, h.ID)
	}
	if !rep.More || len(rep.Hit) == 0 {
		return ids, "", nil
	}
	last := rep.Hit[len(rep.Hit)-1]
	next := last.ID + ":" + last.SF
	if !position.MatchString(next) {
		return nil, "", fmt.Errorf("zimbra: unreadable search position: %q", next)
	}
	return ids, next, nil
}

// FilterBatch reads zimbraFilterBatchSize; unsaid, the class of service's default.
func (s *Store) FilterBatch(ctx context.Context) (int, error) {
	var rep struct {
		Attrs struct {
			Attrs struct {
				Batch whole `json:"zimbraFilterBatchSize"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs"}, &rep); err != nil {
		return 0, err
	}
	if n := int(rep.Attrs.Attrs.Batch); n > 0 {
		return n, nil
	}
	return filterBatchDefault, nil
}

// filterBatchDefault is zimbraFilterBatchSize's default in the class of service.
const filterBatchDefault = 10000

var (
	// ownItem is a message of the account itself: its number.
	ownItem = regexp.MustCompile(`^[0-9]{1,10}$`)
	// position is where a listing of a folder resumes: a message and its date, in milliseconds.
	position = regexp.MustCompile(`^[0-9]{1,10}:[0-9]{1,15}$`)
)

// itemID is an item's identifier: its number, in a share the owner's account first.
var itemID = regexp.MustCompile(`^(?:[0-9a-fA-F-]{1,64}:)?[0-9]{1,10}$`)

// elements reads an object or a list of objects: Zimbra's JSON does not always use an array.
func elements(v any) []map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return []map[string]any{t}
	case []any:
		out := make([]map[string]any, 0, len(t))
		for _, e := range t {
			if m, ok := e.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case []map[string]any:
		return t
	}
	return nil
}

func fieldText(m map[string]any, lookupKey string) string {
	switch v := m[lookupKey].(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

// truthy reads a Zimbra boolean, written true, "true" or 1 depending on the responses.
func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "1" || strings.EqualFold(t, "true")
	case float64:
		return t != 0
	}
	return false
}

func rank(m map[string]any) float64 {
	n, _ := m["index"].(float64)
	return n
}

// The address headers that the screen can name.
var fieldsAddress = map[string]string{"from": mail.FieldFrom, "to": mail.FieldTo, "cc": mail.FieldCc, "to,cc": mail.FieldToOrCc, "bcc": mail.FieldBcc}

func headerAddress(field string) string {
	for h, c := range fieldsAddress {
		if c == field {
			return h
		}
	}
	return ""
}

func fieldAddress(t map[string]any) (string, bool) {
	c, ok := fieldsAddress[strings.ToLower(strings.ReplaceAll(fieldText(t, "header"), " ", ""))]
	return c, ok
}

var comparisons = map[string]string{"contains": mail.CompContains, "is": mail.CompIs, "matches": mail.CompPattern}

// comparison reads a text comparison. Numeric or by count: the screen does not represent them.
func comparison(t map[string]any) (string, bool) {
	if t["valueComparison"] != nil || t["countComparison"] != nil {
		return "", false
	}
	c, ok := comparisons[strings.ToLower(fieldText(t, "stringComparison"))]
	return c, ok
}

// A date rule holds a day. The server reduces what it receives to a day in its own time zone, and
// answers with midnight in that zone. 11:00 UTC falls on the same day from UTC-11 to UTC+12, and
// twelve hours after any such midnight is still that day. Whatever the browser's zone, the day
// holds.
const (
	sentHour = 11 * time.Hour
	readHour = 12 * time.Hour
)

// dayOf reads a date: the server writes a number, which JSON hands over as a float, or a string.
func dayOf(v any) (string, bool) {
	var seconds int64
	switch t := v.(type) {
	case float64:
		seconds = int64(t)
	case string:
		n, err := strconv.ParseInt(t, 10, 64)
		if err != nil {
			return "", false
		}
		seconds = n
	default:
		return "", false
	}
	return time.Unix(seconds, 0).UTC().Add(readHour).Format(time.DateOnly), true
}

func secondsOf(day string) int64 {
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return 0
	}
	return d.Add(sentHour).Unix()
}

// Read receipts, as Classic writes them.
const (
	receiptHeader = "Content-Type"
	receiptValue  = "message/disposition-notification"
)

var (
	addressBookTests = map[string]string{"addressBookTest": mail.CompContacts, "meTest": mail.CompMe, "contactRankingTest": mail.CompFrequent}
	inviteMethods    = map[string]string{"anyrequest": mail.CompRequest, "anyreply": mail.CompResponse}
	conversations    = map[string]string{"started": mail.CompLance, "participated": mail.CompParticipates}
	importances      = map[string]string{"high": mail.CompHigh, "normal": mail.CompNormal, "low": mail.CompLow}
	flaggedAs        = map[string]string{"flagged": mail.CompFlagged, "read": mail.CompRead, "priority": mail.CompHighPriority}
)

func keyOf(m map[string]string, value string) string {
	for k, v := range m {
		if v == value {
			return k
		}
	}
	return ""
}

// textOf reads a value the JSON of Zimbra writes either as text or as {"_content": text}.
func textOf(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		return fieldText(t, "_content")
	case []any:
		if len(t) == 1 {
			return textOf(t[0])
		}
	}
	return ""
}

func readTest(lookupKey string, t map[string]any) (mail.Condition, bool) {
	c := mail.Condition{Except: truthy(t["negative"]), Value: fieldText(t, "value"), LetterCase: truthy(t["caseSensitive"])}
	var ok bool
	switch lookupKey {
	case "addressTest":
		switch fieldText(t, "part") {
		case "", "all":
		case "domain":
			c.Part = mail.PartDomain
		case "localpart":
			c.Part = mail.PartLocal
		default:
			return c, false
		}
		if c.Field, ok = fieldAddress(t); !ok {
			return c, false
		}
		c.Comparison, ok = comparison(t)
	case "headerTest":
		c.Field, c.Header = mail.FieldHeader, fieldText(t, "header")
		if strings.EqualFold(c.Header, "subject") {
			c.Field, c.Header = mail.FieldSubject, ""
		}
		if strings.Contains(c.Header, ",") {
			return c, false
		}
		c.Comparison, ok = comparison(t)
	case "headerExistsTest":
		c.Field, c.Header, c.Comparison, c.Value = mail.FieldHeader, fieldText(t, "header"), mail.CompExists, ""
		if strings.EqualFold(c.Header, "subject") {
			c.Field, c.Header = mail.FieldSubject, ""
		}
		ok = !strings.Contains(c.Header, ",")
	case "bodyTest":
		c.Field, c.Comparison, ok = mail.FieldBody, mail.CompContains, true
	case "attachmentTest":
		c.Field, c.Comparison, ok = mail.FieldAttachment, mail.CompExists, true
	case "sizeTest":
		c.Field, c.Value = mail.FieldSize, fieldText(t, "s")
		switch fieldText(t, "numberComparison") {
		case "over":
			c.Comparison, ok = mail.CompPlus, true
		case "under":
			c.Comparison, ok = mail.CompMinus, true
		}
	case "dateTest":
		c.Field = mail.FieldDate
		if c.Value, ok = dayOf(t["d"]); !ok {
			return c, false
		}
		switch fieldText(t, "dateComparison") {
		case "before":
			c.Comparison = mail.CompBefore
		case "after":
			c.Comparison = mail.CompAfter
		default:
			return c, false
		}
	case "mimeHeaderTest":
		c.Field, c.Comparison, c.Value = mail.FieldReceipt, mail.CompExists, ""
		ok = strings.EqualFold(fieldText(t, "header"), receiptHeader) && strings.EqualFold(fieldText(t, "value"), receiptValue)
	case "addressBookTest", "meTest", "contactRankingTest":
		c.Field, c.Comparison, c.Value = mail.FieldAddressBook, addressBookTests[lookupKey], ""
		c.Header, ok = fieldAddress(t)
	case "inviteTest":
		c.Field, c.Value = mail.FieldInvitation, ""
		c.Comparison, ok = inviteMethods[strings.ToLower(textOf(t["method"]))]
	case "conversationTest":
		c.Field, c.Value = mail.FieldExchange, ""
		c.Comparison, ok = conversations[fieldText(t, "where")]
	case "bulkTest":
		c.Field, c.Comparison, c.Value, ok = mail.FieldExchange, mail.CompBulk, "", true
	case "listTest":
		c.Field, c.Comparison, c.Value, ok = mail.FieldExchange, mail.CompList, "", true
	case "importanceTest":
		c.Field, c.Value = mail.FieldExchange, ""
		c.Comparison, ok = importances[fieldText(t, "imp")]
	case "flaggedTest":
		c.Field, c.Value = mail.FieldExchange, ""
		c.Comparison, ok = flaggedAs[fieldText(t, "flagName")]
	}
	return c, ok
}

// unknownNames says in words what makes a rule advanced.
var unknownNames = map[string]string{"nestedRule": i18n.Mark("nested rule"), "filterVariables": i18n.Mark("variables"), "actionReply": mail.UnknownReply,
	"actionNotify": mail.UnknownNotify, "actionRFCCompliantNotify": mail.UnknownNotify, "actionReject": mail.UnknownReject, "actionEreject": mail.UnknownReject,
	"actionLog": i18n.Mark("log"), "actionAddheader": i18n.Mark("header added"), "actionDeleteheader": i18n.Mark("header removed"), "actionReplaceheader": i18n.Mark("header replaced"),
	"facebookTest": i18n.Mark("social network"), "linkedinTest": i18n.Mark("social network"), "twitterTest": i18n.Mark("social network"), "socialcastTest": i18n.Mark("social network"),
	"communityRequestsTest": i18n.Mark("community"), "communityContentTest": i18n.Mark("community"), "communityConnectionsTest": i18n.Mark("community"),
	"currentDayOfWeekTest": i18n.Mark("day of the week"), "currentTimeTest": i18n.Mark("time of day"), "envelopeTest": i18n.Mark("envelope"), "trueTest": i18n.Mark("always true")}

func unknownName(key string) string {
	if n, ok := unknownNames[key]; ok {
		return n
	}
	return i18n.Mark("option this screen does not handle")
}

var actionsKnown = map[string]bool{"actionFileInto": true, "actionTag": true, "actionRedirect": true, "actionFlag": true,
	"actionKeep": true, "actionDiscard": true, "actionStop": true}

// readActions fills in the rule. It returns false as soon as it meets what the screen does not
// represent, a duplicate action included.
func readActions(r *mail.Rule, a map[string]any) bool {
	for lookupKey, v := range a {
		if !actionsKnown[lookupKey] {
			r.Unknown = append(r.Unknown, unknownName(lookupKey))
			return false
		}
		for _, e := range elements(v) {
			switch lookupKey {
			case "actionFileInto":
				if r.Folder != "" || truthy(e["copy"]) {
					return false
				}
				r.Folder = fieldText(e, "folderPath")
			case "actionTag":
				if r.Tag != "" {
					return false
				}
				r.Tag = fieldText(e, "tagName")
			case "actionRedirect":
				if r.Redirect != "" || truthy(e["copy"]) {
					return false
				}
				r.Redirect = fieldText(e, "a")
			case "actionFlag":
				switch fieldText(e, "flagName") {
				case "flagged":
					r.Flagged = true
				case "read":
					r.Read = true
				case "priority":
					r.HighPriority = true
				default:
					return false
				}
			case "actionKeep":
				r.Keep = true
			case "actionDiscard":
				r.Delete = true
			case "actionStop":
				r.Stop = true
			}
		}
	}
	return true
}

// readRule translates a rule for the screen. Anything it does not know makes it advanced: we do not
// offer to modify what we could not rewrite.
func readRule(z map[string]any) mail.Rule {
	r := mail.Rule{Name: fieldText(z, "name"), Active: true}
	if a, ok := z["active"]; ok {
		r.Active = truthy(a)
	}
	note := func(key string) {
		r.Advanced = true
		if n := unknownName(key); !slices.Contains(r.Unknown, n) {
			r.Unknown = append(r.Unknown, n)
		}
	}
	for k := range z {
		if k != "name" && k != "active" && k != "filterTests" && k != "filterActions" {
			note(k)
		}
	}
	tests, actions := elements(z["filterTests"]), elements(z["filterActions"])
	if len(tests) != 1 || len(actions) != 1 {
		r.Advanced, r.Delete = true, holds(z, "actionDiscard")
		return r
	}
	r.All = fieldText(tests[0], "condition") != "anyof"
	type ranked struct {
		rank float64
		c    mail.Condition
	}
	var l []ranked
	for lookupKey, v := range tests[0] {
		if lookupKey == "condition" {
			continue
		}
		for _, t := range elements(v) {
			c, ok := readTest(lookupKey, t)
			if !ok {
				note(lookupKey)
				continue
			}
			l = append(l, ranked{rank(t), c})
		}
		if len(elements(v)) == 0 {
			note(lookupKey)
		}
	}
	sort.SliceStable(l, func(i, j int) bool { return l[i].rank < l[j].rank })
	for _, e := range l {
		r.Conditions = append(r.Conditions, e.c)
	}
	if !readActions(&r, actions[0]) {
		r.Advanced = true
		if len(r.Unknown) == 0 {
			r.Unknown = append(r.Unknown, unknownName(""))
		}
	}
	sort.Strings(r.Unknown)
	r.Delete = r.Delete || r.Advanced && holds(z, "actionDiscard")
	return r
}

// holds says whether a key appears anywhere in a rule, a nested rule's included: an advanced
// rule's deletion counts even where the screen does not read the rest.
func holds(v any, key string) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			if k == key || holds(e, key) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(t, func(e any) bool { return holds(e, key) })
	}
	return false
}

// writeRule translates a rule from the screen for ModifyFilterRules.
func writeRule(r mail.Rule) map[string]any {
	tests := map[string]any{"condition": "anyof"}
	if r.All {
		tests["condition"] = "allof"
	}
	add := func(l map[string]any, lookupKey string, e map[string]any, i int) {
		e["index"] = i
		list, _ := l[lookupKey].([]any)
		l[lookupKey] = append(list, e)
	}
	inverse := map[string]string{mail.CompContains: "contains", mail.CompIs: "is", mail.CompPattern: "matches"}
	for i, c := range r.Conditions {
		var lookupKey string
		t := map[string]any{}
		switch c.Field {
		case mail.FieldSubject, mail.FieldHeader:
			header := c.Header
			if c.Field == mail.FieldSubject {
				header = "subject"
			}
			t["header"] = header
			lookupKey = "headerExistsTest"
			if c.Comparison != mail.CompExists {
				lookupKey = "headerTest"
				t["stringComparison"], t["value"] = inverse[c.Comparison], c.Value
			}
		case mail.FieldBody:
			lookupKey = "bodyTest"
			t["value"] = c.Value
		case mail.FieldAttachment:
			lookupKey = "attachmentTest"
		case mail.FieldSize:
			lookupKey = "sizeTest"
			t["s"], t["numberComparison"] = c.Value, "over"
			if c.Comparison == mail.CompMinus {
				t["numberComparison"] = "under"
			}
		case mail.FieldDate:
			lookupKey = "dateTest"
			t["d"], t["dateComparison"] = secondsOf(c.Value), "before"
			if c.Comparison == mail.CompAfter {
				t["dateComparison"] = "after"
			}
		case mail.FieldReceipt:
			lookupKey = "mimeHeaderTest"
			t["header"], t["stringComparison"], t["value"] = receiptHeader, "contains", receiptValue
		case mail.FieldAddressBook:
			lookupKey = keyOf(addressBookTests, c.Comparison)
			t["header"] = headerAddress(c.Header)
		case mail.FieldInvitation:
			lookupKey = "inviteTest"
			t["method"] = []any{content{keyOf(inviteMethods, c.Comparison)}}
		case mail.FieldExchange:
			switch c.Comparison {
			case mail.CompLance, mail.CompParticipates:
				lookupKey = "conversationTest"
				t["where"] = keyOf(conversations, c.Comparison)
			case mail.CompBulk:
				lookupKey = "bulkTest"
			case mail.CompList:
				lookupKey = "listTest"
			case mail.CompHigh, mail.CompNormal, mail.CompLow:
				lookupKey = "importanceTest"
				t["imp"] = keyOf(importances, c.Comparison)
			default:
				lookupKey = "flaggedTest"
				t["flagName"] = keyOf(flaggedAs, c.Comparison)
			}
		default:
			lookupKey = "addressTest"
			t["header"], t["part"], t["stringComparison"], t["value"] = headerAddress(c.Field), "all", inverse[c.Comparison], c.Value
			switch c.Part {
			case mail.PartDomain:
				t["part"] = "domain"
			case mail.PartLocal:
				t["part"] = "localpart"
			}
		}
		if c.Except {
			t["negative"] = true
		}
		if c.LetterCase {
			t["caseSensitive"] = true
		}
		add(tests, lookupKey, t, i)
	}
	actions := map[string]any{}
	i := 0
	action := func(lookupKey string, e map[string]any) {
		add(actions, lookupKey, e, i)
		i++
	}
	if r.Tag != "" {
		action("actionTag", map[string]any{"tagName": r.Tag})
	}
	if r.Flagged {
		action("actionFlag", map[string]any{"flagName": "flagged"})
	}
	if r.Read {
		action("actionFlag", map[string]any{"flagName": "read"})
	}
	if r.HighPriority {
		action("actionFlag", map[string]any{"flagName": "priority"})
	}
	if r.Redirect != "" {
		action("actionRedirect", map[string]any{"a": r.Redirect})
	}
	if r.Keep {
		action("actionKeep", map[string]any{})
	}
	if r.Folder != "" {
		action("actionFileInto", map[string]any{"folderPath": r.Folder})
	}
	if r.Delete {
		action("actionDiscard", map[string]any{})
	}
	if r.Stop {
		action("actionStop", map[string]any{})
	}
	return map[string]any{"name": r.Name, "active": r.Active, "filterTests": []any{tests}, "filterActions": []any{actions}}
}

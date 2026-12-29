// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/sieverules"
)

// The sorting rules are the account's Sieve script (RFC 9661, on RFC 5228): the one the delivery runs, which the webmail writes in one
// form (package sieverules) and reads back; what a script holds that it does not represent stays as it is.
const (
	capSieve       = "urn:ietf:params:jmap:sieve"
	capSieveErrors = "https://fluid-ng.com/ns/jmap/sieveerrors"
	// rulesScriptName is the name of the script the webmail makes, when the account has none that runs.
	rulesScriptName = "fluid-ng"
	maxScriptSize   = 64 << 10
)

var (
	errRulesChanged    = mail.ErrRulesChanged
	errRulesBroken     = mail.Say(i18n.New("The sorting script of this account is written in a way this page cannot read: its rules go on applying, but they cannot be changed here."))
	errRulesBusy       = mail.Say(i18n.New("The rules could not be saved: the account kept changing meanwhile. Try again."))
	errRulesInvalid    = mail.Say(i18n.New("The server refused these rules: one of them says what its sorting script cannot."))
	errRulesTooLarge   = mail.Say(i18n.New("The rules are too long: the server keeps 64 KiB of script at most."))
	errRulesFull       = mail.Say(i18n.New("The account has as many scripts as it can have."))
	errRuleNotWritable = mail.Say(i18n.New("A condition or an action of this rule cannot be written in the account's sorting script."))
	errRuleTarget      = mail.Say(i18n.New("A rule does not file into the trash or into the junk folder."))
	errRuleNoTag       = mail.Say(i18n.New("This label no longer exists."))
	errRuleAdvanced    = mail.Say(i18n.New("This block of the sorting script was written elsewhere: it can be moved or deleted here, not turned on or off."))
	errRulesNotUpdated = mail.Say(i18n.New("The folder was changed, but the rules that name it could not be updated: check them in Settings › Filters."))
)

// SieveRules tells the pages that the rules here are a Sieve script.
func (s *Store) SieveRules() bool { return true }

type sieveObject struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	BlobID    string `json:"blobId"`
	IsActive  bool   `json:"isActive"`
	LastError *struct {
		Text string `json:"text"`
		At   string `json:"at"`
	} `json:"lastError"`
}

func (j *jmapSession) sieveUsing() []string {
	if j.offers(capSieveErrors) {
		return []string{capCore, capSieve, capSieveErrors}
	}
	return []string{capCore, capSieve}
}

// sieveScripts reads the account's scripts, and the state they are in (RFC 8620, 5.1).
func (s *Store) sieveScripts(ctx context.Context, j *jmapSession) ([]sieveObject, string, error) {
	_, rs, err := s.api(ctx, j.sieveUsing(), call("SieveScript/get", map[string]any{"accountId": j.mailAccount()}, "g"))
	if err != nil {
		return nil, "", notOffered(err)
	}
	var got struct {
		State string        `json:"state"`
		List  []sieveObject `json:"list"`
	}
	if err := decode(rs[0], "SieveScript/get", &got); err != nil {
		return nil, "", notOffered(err)
	}
	return got.List, got.State, nil
}

// rulePrint is the print of a block of the script: its name (the one it has, or the one the page gave it) and its text, with its comments. A
// page hands it back with a gesture, so that the gesture lands on the block the page showed and not on the one that bears its name now: the
// name of a block that has none is its rank, and an insertion elsewhere changes it.
func rulePrint(it sieverules.Item) string {
	text := it.Source
	if it.Rule == nil {
		text = it.Raw
	}
	return mail.RulePrint(append([]string{it.Name, text}, it.Comments...)...)
}

// rulesState is the account's script as the page changes it: the script that runs (or the webmail's own, not yet running), its text and
// what the webmail reads of it.
type rulesState struct {
	j      *jmapSession
	token  string
	script *sieveObject
	src    string
	sc     sieverules.Script
	status mail.RuleStatus
}

// rulesScript is the script the rules are: the one that runs; else the webmail's, by its name; else none (the first rule makes one). The
// writing makes the same choice again on what it reads, and writes only if it comes to the same script.
func rulesScript(scripts []sieveObject) *sieveObject {
	if i := slices.IndexFunc(scripts, func(o sieveObject) bool { return o.IsActive }); i >= 0 {
		return &scripts[i]
	}
	if i := slices.IndexFunc(scripts, func(o sieveObject) bool { return o.Name == rulesScriptName }); i >= 0 {
		return &scripts[i]
	}
	return nil
}

// loadRules reads the script the rules are: the one that runs; else the webmail's, by its name; else none (the first rule makes one).
func (s *Store) loadRules(ctx context.Context) (*rulesState, error) {
	j, t, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if !j.offers(capSieve) {
		return nil, mail.ErrNotOffered
	}
	scripts, _, err := s.sieveScripts(ctx, j)
	if err != nil {
		return nil, err
	}
	st := &rulesState{j: j, token: t, script: rulesScript(scripts)}
	if st.script == nil {
		return st, nil
	}
	if e := st.script.LastError; e != nil && st.script.IsActive {
		st.status.Error = e.Text
		st.status.ErrorAt, _ = time.Parse(time.RFC3339, e.At)
	}
	blob, err := s.download(ctx, j.mailAccount(), st.script.BlobID, "script.sieve", "application/sieve")
	if err != nil {
		return nil, err
	}
	defer blob.Body.Close()
	b, err := io.ReadAll(io.LimitReader(blob.Body, maxScriptSize+1))
	if err != nil {
		return nil, jmapError(err)
	}
	if len(b) > maxScriptSize {
		return nil, errRulesBroken
	}
	st.src = string(b)
	if st.sc, err = sieverules.Read(st.src); err != nil {
		return st, errRulesBroken
	}
	nameBlocks(ctx, &st.sc)
	return st, nil
}

// nameBlocks gives a name to the blocks that have none, « Rule 3 » by their rank in the language of the session, and another to a name already
// taken: the webmail writes them at its next writing, so that they hold.
func nameBlocks(ctx context.Context, sc *sieverules.Script) {
	l := i18n.From(ctx)
	// The first block of a name keeps it; a block with none, and one whose name is taken (compared without case, as the pages find a rule), gets
	// a name of its own, which the webmail writes at its next writing.
	taken := map[string]bool{}
	for i := range sc.Items {
		if k := strings.ToLower(sc.Items[i].Name); k != "" && !taken[k] {
			taken[k] = true
			continue
		}
		sc.Items[i].Name = ""
	}
	for i := range sc.Items {
		if sc.Items[i].Name != "" {
			continue
		}
		n := i + 1
		name := l.Tf("Rule %d", n)
		for taken[strings.ToLower(name)] {
			n++
			name = l.Tf("Rule %d", n)
		}
		taken[strings.ToLower(name)] = true
		sc.Items[i].Name = name
	}
}

// RuleStatus says what the delivery last met running the script.
func (s *Store) RuleStatus(ctx context.Context) (mail.RuleStatus, error) {
	st, err := s.loadRules(ctx)
	if st == nil {
		return mail.RuleStatus{}, err
	}
	if err != nil && !errors.Is(err, errRulesBroken) {
		return mail.RuleStatus{}, err
	}
	return st.status, nil
}

// tagNames reads the labels: the keyword of a name, and the name of a keyword.
func (s *Store) tagNames(ctx context.Context) (byName, byKeyword map[string]string) {
	byName, byKeyword = map[string]string{}, map[string]string{}
	if _, m, err := s.mailboxes(ctx); err == nil {
		for _, t := range m.tags {
			if t.shown() {
				byName[t.Name], byKeyword[t.Keyword] = t.Keyword, t.Name
			}
		}
	}
	return byName, byKeyword
}

// rereadTags reads the labels again, the cache of the folders and labels emptied: a label another client has just made (a rule written
// elsewhere, a mail filed) is not in what this connection kept for folderTTL, and a name or a keyword missing from it is not yet a label
// that does not exist.
func (s *Store) rereadTags(ctx context.Context) (byName, byKeyword map[string]string) {
	if j, _, err := s.jmapSession(ctx); err == nil {
		j.staleFolders()
	}
	return s.tagNames(ctx)
}

// Rules lists the rules of the script, in the order they run. The rules of sent mail do not exist here.
func (s *Store) Rules(ctx context.Context, set mail.FilterSet) ([]mail.Rule, error) {
	if set != mail.Incoming {
		return nil, mail.ErrNotOffered
	}
	st, err := s.loadRules(ctx)
	if err != nil {
		return nil, err
	}
	_, byKeyword := s.tagNames(ctx)
	// A rule written elsewhere may wear a label made a moment ago, that this connection's folders do not hold yet: read them once more.
	for _, it := range st.sc.Items {
		if it.Rule != nil && it.Rule.Tag != "" && byKeyword[it.Rule.Tag] == "" {
			_, byKeyword = s.rereadTags(ctx)
			break
		}
	}
	out := make([]mail.Rule, 0, len(st.sc.Items))
	for _, it := range st.sc.Items {
		if it.Rule == nil {
			out = append(out, mail.Rule{Name: it.Name, Active: true, Advanced: true, Unknown: []string{mail.UnknownBlock}, Print: rulePrint(it)})
			continue
		}
		r := *it.Rule
		r.Folder = inboxFirst(r.Folder)
		r.Name, r.Print = it.Name, rulePrint(it)
		if r.Tag != "" {
			if name, ok := byKeyword[r.Tag]; ok {
				r.Tag = name
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// seenRule refuses a gesture on a rule that is no longer the one the page showed: the page hands back the print of the block it read, and a
// block that bears the name now but is another (one inserted elsewhere, a rule changed meanwhile) is not touched.
func seenRule(ctx context.Context, sc *sieverules.Script, i int) error {
	if p := mail.RulesSeenIn(ctx).Print; p != "" && p != rulePrint(sc.Items[i]) {
		return errRulesChanged
	}
	return nil
}

func rankOf(sc *sieverules.Script, name string) int {
	return slices.IndexFunc(sc.Items, func(it sieverules.Item) bool { return strings.EqualFold(it.Name, name) })
}

// writeTries bounds how many times a write is made again when the core says its state moved (stateMismatch).
const writeTries = 4

// writeScript writes the script, and makes it the one that runs. The content goes up first; the scripts are then read, and the writing holds to
// the state of that reading (ifInState, RFC 8620, 5.3), so that nothing slips in between: one that is not the one the change was made on is not
// overwritten. The state the core gives for SieveScript is the account's own counter, which moves with every message, its sorting, a folder, a
// label, a contact: a stateMismatch is therefore not a change of the script. The scripts are read again, and if the one the change was made on
// is the same (same identifier, same content), the writing is made again with the new state, a few times at most; else the rules changed
// elsewhere. The page does not hand back this state, for the same reason: what it hands back is the print of the rule (Rule.Print).
func (s *Store) writeScript(ctx context.Context, st *rulesState) error {
	out, err := sieverules.Write(st.sc)
	if err != nil {
		return errRuleNotWritable
	}
	if len(out) > maxScriptSize {
		return errRulesTooLarge
	}
	blob, err := s.putBlob(ctx, st.j, st.token, "application/sieve", strings.NewReader(out))
	if err != nil {
		return err
	}
	for range writeTries {
		scripts, state, err := s.sieveScripts(ctx, st.j)
		if err != nil {
			return err
		}
		// The same choice as the reading made: the one that runs, else the webmail's, else none. Another client may have turned another script on
		// meanwhile (we would write in the one that no longer runs and say it went), or made and turned on the account's first script (ours would
		// be turned on in its place).
		if now := rulesScript(scripts); !sameScript(now, st.script) {
			return errRulesChanged
		}
		args := map[string]any{"accountId": st.j.mailAccount(), "ifInState": state}
		key := "n"
		if st.script == nil {
			args["create"] = map[string]any{key: map[string]any{"name": rulesScriptName, "blobId": blob}}
			args["onSuccessActivateScript"] = "#" + key
		} else {
			key = st.script.ID
			args["update"] = map[string]any{key: map[string]any{"blobId": blob}}
			if !st.script.IsActive {
				args["onSuccessActivateScript"] = key
			}
		}
		_, rs, err := s.api(ctx, st.j.sieveUsing(), call("SieveScript/set", args, "s"))
		if err != nil {
			return notOffered(err)
		}
		var got struct {
			NotCreated map[string]setRefusal `json:"notCreated"`
			NotUpdated map[string]setRefusal `json:"notUpdated"`
		}
		if err := decode(rs[0], "SieveScript/set", &got); err != nil {
			if me := new(MethodError); errors.As(err, &me) && me.Type == "stateMismatch" {
				continue // the account moved since the reading: read again, and judge the script itself
			}
			return setError(err)
		}
		for _, list := range []map[string]setRefusal{got.NotCreated, got.NotUpdated} {
			if r, bad := list[key]; bad {
				switch r.Type {
				case "invalidSieve":
					return errRulesInvalid
				case "tooLarge":
					return errRulesTooLarge
				case "overQuota":
					return errRulesFull
				case "alreadyExists":
					return errRulesChanged
				}
				return r.err()
			}
		}
		return nil
	}
	return errRulesBusy
}

// forbidden says whether a folder is one a rule does not file into, by the name the script would give it.
func (s *Store) forbiddenTarget(ctx context.Context, path string) bool {
	_, m, err := s.mailboxes(ctx)
	if err != nil {
		return false
	}
	_, banned := rulePaths(m.boxes)
	// A name that begins with one of them files under it, and :create would make the folder there.
	parts := strings.Split(strings.ToLower(path), "/")
	for i := 1; i <= len(parts); i++ {
		if banned[strings.Join(parts[:i], "/")] {
			return true
		}
	}
	return false
}

// ruleForScript is a rule of the page as the script writes it: the label by its keyword.
func (s *Store) ruleForScript(ctx context.Context, r mail.Rule) (mail.Rule, error) {
	if r.Tag != "" {
		byName, _ := s.tagNames(ctx)
		if _, ok := byName[r.Tag]; !ok {
			byName, _ = s.rereadTags(ctx)
		}
		kw, ok := byName[r.Tag]
		if !ok {
			return r, errRuleNoTag
		}
		r.Tag = kw
	}
	// A script names a folder from the top of the tree: the form Zimbra writes, with a slash first, would make a folder of that name.
	r.Folder = inboxFirst(strings.TrimLeft(r.Folder, "/"))
	// An empty part (« Work/ », « A//B ») is no folder's name: the core would make the whole script an error at the delivery.
	if r.Folder != "" && slices.Contains(strings.Split(r.Folder, "/"), "") {
		return r, errRuleNotWritable
	}
	if r.Folder != "" && s.forbiddenTarget(ctx, r.Folder) {
		return r, errRuleTarget
	}
	r.Name, r.Advanced, r.Unknown = "", false, nil
	return r, nil
}

// SaveRule makes a rule, at the end, or replaces in its place the one that was called old. ErrExistsAlready if the name is taken.
func (s *Store) SaveRule(ctx context.Context, set mail.FilterSet, old string, r mail.Rule) error {
	if set != mail.Incoming {
		return mail.ErrNotOffered
	}
	st, err := s.loadRules(ctx)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(r.Name)
	if name == "" || strings.ContainsAny(name, "\r\n") {
		return mail.ErrNotOffered
	}
	if i := rankOf(&st.sc, name); i >= 0 && !strings.EqualFold(old, name) {
		return mail.ErrExistsAlready
	}
	conv, err := s.ruleForScript(ctx, r)
	if err != nil {
		return err
	}
	item := sieverules.Item{Name: name, Rule: &conv}
	if old == "" {
		st.sc.Items = append(st.sc.Items, item)
	} else {
		i := rankOf(&st.sc, old)
		if i < 0 {
			return mail.ErrNotFound
		}
		if err := seenRule(ctx, &st.sc, i); err != nil {
			return err
		}
		if st.sc.Items[i].Rule == nil {
			return errRuleAdvanced // a block written elsewhere is not replaced by a rule
		}
		item.Comments = st.sc.Items[i].Comments
		st.sc.Items[i] = item
	}
	return s.writeScript(ctx, st)
}

// CreateRule adds a rule that labels the messages of a sender, after the others.
func (s *Store) CreateRule(ctx context.Context, name, sender, tag string) error {
	return s.SaveRule(ctx, mail.Incoming, "", mail.Rule{Name: name, Active: true, All: true, Tag: tag,
		Conditions: []mail.Condition{{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: sender}}})
}

// ActivateRule turns a rule on or off.
func (s *Store) ActivateRule(ctx context.Context, set mail.FilterSet, name string, active bool) error {
	if set != mail.Incoming {
		return mail.ErrNotOffered
	}
	st, err := s.loadRules(ctx)
	if err != nil {
		return err
	}
	i := rankOf(&st.sc, name)
	if i < 0 {
		return mail.ErrNotFound
	}
	if err := seenRule(ctx, &st.sc, i); err != nil {
		return err
	}
	if st.sc.Items[i].Rule == nil {
		return errRuleAdvanced
	}
	if st.sc.Items[i].Rule.Active == active {
		return nil
	}
	r := *st.sc.Items[i].Rule
	r.Active = active
	if active && r.Folder != "" && s.forbiddenTarget(ctx, r.Folder) {
		return errRuleTarget
	}
	st.sc.Items[i].Rule = &r
	return s.writeScript(ctx, st)
}

// MoveRule moves a rule up (negative direction) or down by one rank.
func (s *Store) MoveRule(ctx context.Context, set mail.FilterSet, name string, direction int) error {
	if set != mail.Incoming {
		return mail.ErrNotOffered
	}
	st, err := s.loadRules(ctx)
	if err != nil {
		return err
	}
	i := rankOf(&st.sc, name)
	if i < 0 {
		return mail.ErrNotFound
	}
	if err := seenRule(ctx, &st.sc, i); err != nil {
		return err
	}
	to := i + direction
	if direction == 0 || to < 0 || to >= len(st.sc.Items) {
		return nil
	}
	st.sc.Items[i], st.sc.Items[to] = st.sc.Items[to], st.sc.Items[i]
	return s.writeScript(ctx, st)
}

// DeleteRule deletes a rule, or a block written elsewhere.
func (s *Store) DeleteRule(ctx context.Context, set mail.FilterSet, name string) error {
	if set != mail.Incoming {
		return mail.ErrNotOffered
	}
	st, err := s.loadRules(ctx)
	if err != nil {
		return err
	}
	i := rankOf(&st.sc, name)
	if i < 0 {
		return mail.ErrNotFound
	}
	if err := seenRule(ctx, &st.sc, i); err != nil {
		return err
	}
	st.sc.Items = slices.Delete(st.sc.Items, i, i+1)
	return s.writeScript(ctx, st)
}

// rulePaths gives the name a script files into for each folder of the account (by the core's identifier), from the tree of the core: the
// folder's name under its parents, the inbox INBOX. A folder in the trash or the junk folder, or under one, has none: banned lists their
// names, in lower case, which the script would read as theirs.
func rulePaths(boxes []coreMailbox) (paths map[string]string, banned map[string]bool) {
	byID := map[string]coreMailbox{}
	for _, b := range boxes {
		byID[b.ID] = b
	}
	paths, banned = map[string]string{}, map[string]bool{}
	var full func(b coreMailbox, depth int) (string, bool)
	full = func(b coreMailbox, depth int) (string, bool) {
		name, out := b.Name, false
		if b.Role != nil {
			switch *b.Role {
			case "inbox":
				name = "INBOX"
			case "trash", "junk":
				out = true
			}
		}
		if b.ParentID != nil && depth < 64 {
			if p, ok := byID[*b.ParentID]; ok {
				pp, pout := full(p, depth+1)
				return pp + "/" + name, out || pout
			}
		}
		return name, out
	}
	for _, b := range boxes {
		p, out := full(b, 0)
		if out {
			banned[strings.ToLower(p)] = true
			paths[b.ID] = ""
		} else {
			paths[b.ID] = p
		}
	}
	return paths, banned
}

// withRules does a gesture on the folders, and then makes the rules that name a folder follow it: a folder that was renamed or moved has
// its new name in the rules, one that went to the trash, was destroyed or was emptied out of its place has its rules turned off, and the page
// says so. A folder that comes back from the trash turns nothing back on.
func (s *Store) withRules(ctx context.Context, do func() error) error {
	j, _, err := s.jmapSession(ctx)
	var before map[string]string
	if err == nil && j.offers(capSieve) {
		if _, m, err := s.mailboxes(ctx); err == nil {
			before, _ = rulePaths(m.boxes)
		}
	}
	if err := do(); err != nil || before == nil {
		return err
	}
	_, m, err := s.mailboxes(ctx)
	if err != nil {
		return nil // the gesture is done; what it did to the rules shows at the next page
	}
	after, _ := rulePaths(m.boxes)
	moves := map[string]string{} // old name → new name; "" is turned off
	for id, b := range before {
		if b == "" {
			continue
		}
		if a := after[id]; a != b {
			moves[b] = a
		}
	}
	if len(moves) == 0 {
		return nil
	}
	if err := s.followFolders(ctx, moves); err != nil {
		return errRulesNotUpdated
	}
	return nil
}

func (s *Store) followFolders(ctx context.Context, moves map[string]string) error {
	st, err := s.loadRules(ctx)
	if errors.Is(err, errRulesBroken) || errors.Is(err, mail.ErrNotOffered) || err == nil && st.script == nil {
		return nil // no script the webmail can change: nothing names a folder for it
	}
	if err != nil {
		return err
	}
	changed := false
	for i, it := range st.sc.Items {
		if it.Rule == nil || it.Rule.Folder == "" {
			continue
		}
		to, ok := moves[inboxFirst(it.Rule.Folder)]
		if !ok {
			continue
		}
		r := *it.Rule
		if to == "" {
			r.Active = false
		} else {
			r.Folder = to
		}
		st.sc.Items[i].Rule = &r
		changed = true
	}
	if !changed {
		return nil
	}
	return s.writeScript(ctx, st)
}

// inboxFirst writes the first part of a folder's name as the core's tree does: INBOX is the inbox in any case (RFC 9051, 5.1).
func inboxFirst(p string) string {
	first, rest, cut := strings.Cut(p, "/")
	if !strings.EqualFold(first, "INBOX") {
		return p
	}
	if !cut {
		return "INBOX"
	}
	return "INBOX/" + rest
}

// sameScript says whether two readings are of the same script, as it runs and as it is written.
func sameScript(a, b *sieveObject) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ID == b.ID && a.IsActive == b.IsActive && a.BlobID == b.BlobID
}

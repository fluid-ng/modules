// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// A rule applied to the messages already in a folder, as Classic's « Appliquer le filtre »
// (ZmFilterRulesController, ZmProgressController): a folder chosen, a confirmation that names it
// and says how many messages it holds, then a batch at a time, the most recent first. The server
// refuses one request above zimbraFilterBatchSize, after searching the whole folder, and takes a
// pause between two messages (zimbraFilterSleepInterval): the front never sends it the folder's
// query, but the identifiers of a batch, never more than that size. A run goes on until the folder
// is done, as Classic's, whatever its size: the confirmation of a folder above it says in how many
// batches, and the page how long the rest should take, once it has timed the first ones.

// ruleBatch is what one request applies the rule to, as Classic's batches, below
// zimbraFilterBatchSize when the account's is lower: the page asks for the next one once this one
// is done, and stops between two.
const ruleBatch = 100

// ApplyForm asks which folder to run a rule on, confirms it, then follows the run.
type ApplyForm struct {
	SettingsHeader
	Name, Direction string
	Folders         []Option
	Folder          mail.Folder
	Total           int    // messages of the folder when confirmed
	Limit           int    // zimbraFilterBatchSize: above it, the confirmation says in how many batches
	Batch, Batches  int    // messages per request, and requests for the folder
	Seen, Changed   int    // messages the rule has run on, and those it changed
	Next            string // where the next batch starts; empty once the folder is done
	Running         bool
	Does            string // what the rule does, as the list of filters says it; unsaid for an advanced rule
	Deletes         bool   // the rule discards: on a message already there, at once and for good
	Ignored         bool   // forwarding, replying, notifying, rejecting: only for a message arriving
	Message         string
}

// ruleRun is a batch's outcome, for the page's script.
type ruleRun struct {
	Seen    int    `json:"vus"`
	Total   int    `json:"total"`
	Changed int    `json:"modifies"`
	Next    string `json:"depuis"`
	Message string `json:"message"`
	Stopped string `json:"arret"`
}

// ignoredHere names what the server leaves out on a message already received.
var ignoredHere = []string{mail.UnknownReply, mail.UnknownNotify, mail.UnknownReject}

// ruleFolders are the folders a rule may run on: the account's own mail folders that hold
// messages, neither a share, as Classic (bug 42725), nor what lies in the trash.
func (s *Server) ruleFolders(ctx context.Context) ([]mail.Folder, error) {
	all, err := s.store.Folders(ctx)
	var out []mail.Folder
	for _, d := range all {
		if !d.IsTag && d.View == "" && !d.Share && !d.Trash && d.Count > 0 {
			out = append(out, d)
		}
	}
	return out, err
}

// errRuleNameTwice is said when two rules bear the name an application is asked for: the server applies a rule by its name, and which of the two it
// would run is not known, a rule can delete messages.
var errRuleNameTwice = mail.Say(i18n.New("Two filters have this name: rename one of them before applying it."))

// ruleNamed reads the rule the request names.
func (s *Server) ruleNamed(ctx context.Context, set mail.FilterSet, name string) (mail.Rule, error) {
	rules, err := s.store.Rules(ctx, set)
	if err != nil {
		return mail.Rule{}, err
	}
	i := slices.IndexFunc(rules, func(r mail.Rule) bool { return r.Name == name })
	if i >= 0 && slices.ContainsFunc(rules[i+1:], func(r mail.Rule) bool { return r.Name == name }) {
		return mail.Rule{}, errRuleNameTwice
	}
	if i < 0 {
		return mail.Rule{}, mail.ErrNotFound
	}
	return rules[i], nil
}

func (s *Server) applyRuleForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	set, direction := filterSetOf(r)
	rule, err := s.ruleNamed(ctx, set, r.URL.Query().Get("nom"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	folders, err := s.ruleFolders(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	f := ApplyForm{SettingsHeader: s.settingsHeader(w, r, "filtres"), Name: rule.Name, Direction: direction}
	for _, d := range folders {
		f.Folders = append(f.Folders, Option{Value: d.ID, Name: lang(r).Tf("%s · %s", d.Name, lang(r).Nf(d.Count, "%d mail", "%d mails"))})
	}
	s.render(w, r, "rule-apply", f)
}

// applyRule confirms (no step), or runs a batch (etape=lancer): the page's script then gets the
// outcome in JSON, a page without it the next batch's form.
func (s *Server) applyRule(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	set, direction := filterSetOf(r)
	running := r.PostFormValue("etape") == "lancer"
	var seen, changed, total int
	if running {
		var ok bool
		if seen, changed, total, ok = runCounts(r); !ok {
			s.badRequest(w, r, lang(r).T("Unreadable filtering state."))
			return
		}
	}
	rule, err := s.ruleNamed(ctx, set, r.PostFormValue("nom"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	folders, err := s.ruleFolders(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	i := slices.IndexFunc(folders, func(d mail.Folder) bool { return d.ID == r.PostFormValue("dossier") })
	if i < 0 {
		s.refuse(w, r, lang(r).T("Choose one of your folders that holds mails."))
		return
	}
	limit, err := s.store.FilterBatch(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	f := ApplyForm{SettingsHeader: s.settingsHeader(w, r, "filtres"), Name: rule.Name, Direction: direction, Folder: folders[i],
		Total: folders[i].Count, Deletes: rule.Delete,
		Ignored: rule.Redirect != "" || slices.ContainsFunc(rule.Unknown, func(u string) bool { return slices.Contains(ignoredHere, u) })}
	f.Limit, f.Batch = limit, min(ruleBatch, limit)
	if !running {
		f.Batches = (f.Total + f.Batch - 1) / f.Batch
		if !rule.Advanced {
			f.Does = thenRule(lang(r), rule, s.namesFolders(ctx))
		}
		s.render(w, r, "rule-apply-confirm", f)
		return
	}
	ids, next, err := s.store.FolderMessages(ctx, f.Folder.ID, r.PostFormValue("depuis"), f.Batch)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	n, err := s.store.ApplyRule(ctx, set, rule.Name, ids)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	f.Running, f.Seen, f.Changed, f.Next = true, seen+len(ids), changed+n, next
	f.Total = max(total, f.Seen) // messages arrived since the confirmation
	f.Message = runMessage(lang(r), f)
	if fromScript(r) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ruleRun{Seen: f.Seen, Total: f.Total, Changed: f.Changed, Next: f.Next, Message: f.Message,
			Stopped: lang(r).Tf("Filtering stopped: %s of %d, %s.", lang(r).Nf(f.Seen, "%d mail processed", "%d mails processed"), f.Total, lang(r).Nf(f.Changed, "%d modified", "%d modified|plural"))})
		return
	}
	s.render(w, r, "rule-apply-confirm", f)
}

// runCounts reads where a run stands, as the page sends it back: whole numbers, the changed ones
// among those seen.
func runCounts(r *http.Request) (seen, changed, total int, ok bool) {
	var err [3]error
	seen, err[0] = strconv.Atoi(r.PostFormValue("vus"))
	changed, err[1] = strconv.Atoi(r.PostFormValue("modifies"))
	total, err[2] = strconv.Atoi(r.PostFormValue("total"))
	return seen, changed, total, err == [3]error{} && changed >= 0 && changed <= seen && total >= 0
}

// runMessage says where a run stands, or how it ended.
func runMessage(l *i18n.Lang, f ApplyForm) string {
	seen, changed := l.Nf(f.Seen, "%d mail processed", "%d mails processed"), l.Nf(f.Changed, "%d modified", "%d modified|plural")
	if f.Next != "" {
		return l.Tf("%s of %d, %s…", seen, f.Total, changed)
	}
	return l.Tf("Filtering finished: %s, %s.", seen, changed)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The mail queues (docs/admin/conception.md, § 4, slice 3): read on the MTA the administrator
// picks among those of the directory, never on « this server » (§ 7). Requeueing or deleting a
// message, or trying the whole queue again, goes through a summary of what will happen, then the
// second confirmation, as an action on rights does: a deleted message is gone. Reading needs
// manageMailQueue as well (FOSS has no read-only right on the queues): the server judges.

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// queueLabels: the queues of Postfix, as zmqstat names them.
var queueLabels = map[string]string{
	"deferred": i18n.Mark("Waiting for a new attempt"), "active": i18n.Mark("Being sent"), "incoming": i18n.Mark("Arrived"),
	"hold": i18n.Mark("Held"), "corrupt": i18n.Mark("Unreadable"),
}

var queueOrder = []string{"deferred", "hold", "active", "incoming", "corrupt"}

// queueOps: what the console asks of MailQueueAction, and in what words.
var queueOps = map[string]struct{ Verb, Done, Action string }{
	"requeue": {i18n.Mark("Requeue"), i18n.Mark("requeued"), "queue.requeue"},
	"delete":  {i18n.Mark("Delete permanently"), i18n.Mark("deleted"), "queue.delete"},
	"hold":    {i18n.Mark("Hold"), i18n.Mark("held"), "queue.hold"},
	"release": {i18n.Mark("Release"), i18n.Mark("released"), "queue.release"},
}

// queueOpQueues: the queues an action applies to, when it is not any of them. A message is held
// from a queue that tries to deliver it (postsuper -h), and released only from the hold queue
// (postsuper -H): holding a held or an unreadable message, or releasing one that is not held, is
// not what the action means, and the handler of the server would answer it however it can.
var queueOpQueues = map[string][]string{
	"hold":    {"incoming", "active", "deferred"},
	"release": {"hold"},
}

// opFitsQueue says whether an action applies to a message of that queue.
func opFitsQueue(op, queue string) bool {
	queues, restricted := queueOpQueues[op]
	return !restricted || slices.Contains(queues, queue)
}

// Can says whether the action applies to the messages of this queue: the page offers only those.
func (v queueView) Can(op string) bool { return opFitsQueue(op, v.Queue) }

// queueOpsIn is queueOps in the language l.
func queueOpsIn(l *i18n.Lang) map[string]struct{ Verb, Done, Action string } {
	out := map[string]struct{ Verb, Done, Action string }{}
	for k, o := range queueOps {
		out[k] = struct{ Verb, Done, Action string }{l.T(o.Verb), l.T(o.Done), o.Action}
	}
	return out
}

// queueFields: the fields of the forms on queues, the only ones the confirmation carries.
var queueFields = []string{"serveur", "file", "op", "id", "certain"}

// summaryFields: the parts of the server's summary the queue page shows, as filters.
var summaryFields = []struct{ Field, Label string }{
	{"todomain", i18n.Mark("Recipient domains")}, {"reason", i18n.Mark("Reasons")}, {"from", i18n.Mark("Senders")},
}

// queueID: an id of the Postfix queue (short: hex; long: base 52). The handler takes the single
// id ALL as the whole queue: the console never sends it, nor anything that is not an id.
var queueID = regexp.MustCompile(`^[0-9A-Za-z]{6,32}$`)

func validQueueID(id string) bool { return queueID.MatchString(id) && !strings.EqualFold(id, "ALL") }

const queuePageSize = 30

// queueFresh: a reading of the queue younger than this serves the first page again. The server
// reads a queue in the background, and empties its index of it first (RemoteMailQueue: zmqstat
// through the remote manager): a reading at each visit would show an empty page for as long as one
// lasts, again and again.
const queueFresh = 2 * time.Minute

// queueStuck: how long the console sees a reading run before it says the reading has most likely
// failed. A remote command is cut after zimbra_remote_cmd_channel_timeout_min (10 minutes by
// default), and a large queue takes a while longer to index. A reading that fails (SSH to the MTA,
// zmqstat ending in error, the command cut) is seen as one that runs on: the server keeps saying it
// reads, serves the index of the last reading that ended, gives the current time as the time of its
// reading, and refuses any new one (ALREADY_IN_PROGRESS), until mailboxd restarts.
const queueStuck = 15 * time.Minute

// readingFor: how long the console has seen the server read this queue, from the first answer that
// said so; zero, and forgotten, once an answer says the reading is over. Zimbra gives no start.
// Called only after the server answered for this server and queue: the map holds real ones only.
func (s *Server) readingFor(server, queue string, scanning bool) time.Duration {
	key := server + "\x00" + queue
	s.mu.Lock()
	defer s.mu.Unlock()
	if !scanning {
		delete(s.readings, key)
		return 0
	}
	since, ok := s.readings[key]
	if !ok {
		s.readings[key] = s.now()
		return 0
	}
	return s.now().Sub(since)
}

func (s *Server) queueURL(server, queue string) string {
	return s.prefix + "/files/" + url.PathEscape(server) + "/" + url.PathEscape(queue)
}

// --- Servers and counts ---

func (s *Server) queueServersPage(w http.ResponseWriter, r *http.Request, se *session) {
	servers, err := s.dir.MailServers(r.Context())
	if err != nil {
		s.notFound(w, r, se, "files", err)
		return
	}
	if len(servers) == 1 {
		http.Redirect(w, r, s.prefix+"/files/"+url.PathEscape(servers[0]), http.StatusSeeOther)
		return
	}
	slices.Sort(servers)
	s.render(w, r, se, http.StatusOK, "files-serveurs", page{Section: "files", Title: "Mail queues", Data: servers})
}

type queueCountRow struct {
	admin.QueueCount
	Label string
	URL   string
}

type queueServerView struct {
	Server   string
	Counts   []queueCountRow
	Deferred int
	Fresh    int
}

func (s *Server) queueServerPage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderQueueServer(w, r, se, r.PathValue("serveur"), http.StatusOK, nil)
}

func (s *Server) renderQueueServer(w http.ResponseWriter, r *http.Request, se *session, server string, status int, pb *problem) {
	counts, err := s.dir.QueueCounts(r.Context(), server)
	if err != nil {
		s.queueTrouble(w, r, se, err)
		return
	}
	v := queueServerView{Server: server, Fresh: s.fresh(se)}
	for _, c := range counts {
		v.Counts = append(v.Counts, queueCountRow{QueueCount: c, Label: lang(r).T(queueLabels[c.Name]), URL: s.queueURL(server, c.Name)})
		if c.Name == "deferred" {
			v.Deferred = c.N
		}
	}
	slices.SortFunc(v.Counts, func(a, b queueCountRow) int {
		return slices.Index(queueOrder, a.Name) - slices.Index(queueOrder, b.Name)
	})
	s.render(w, r, se, status, "files", page{Section: "files", Title: "Files de " + server, Problem: pb, Data: v})
}

// queueTrouble: a refusal of the server is said as usual; anything else (the remote manager could
// not reach the MTA over SSH, most often) is shown with the server's own words.
func (s *Server) queueTrouble(w http.ResponseWriter, r *http.Request, se *session, err error) {
	var refused *admin.Refused
	var invalid *admin.Invalid
	if errors.Is(err, admin.ErrSession) || errors.As(err, &refused) || errors.As(err, &invalid) || errors.Is(err, admin.ErrNotFound) {
		s.notFound(w, r, se, "files", err)
		return
	}
	s.log.Warn("mail queues", "err", err)
	s.render(w, r, se, http.StatusBadGateway, "erreur", page{Section: "files", Title: "Mail queues",
		Problem: &problem{lang(r).T("The server could not read the queue: it reads it on the MTA, over SSH."), err.Error()}})
}

// --- A queue ---

type summaryBlock struct {
	Field, Label string
	Terms        []admin.QueueTerm
}

type queueView struct {
	Server, Queue, Label string
	Page                 admin.QueuePage
	Filter               admin.QueueFilter
	FilterLabel          string
	Summary              []summaryBlock
	Offset, Prev, Next   int
	Fresh                int
	Ops                  map[string]struct{ Verb, Done, Action string }
	// Stuck: the server has said it reads this queue for longer than queueStuck, Minutes of it.
	Stuck   bool
	Minutes int
	Here    hereView // read when Stuck: the server whose mailboxd is to restart
}

func (s *Server) queuePage(w http.ResponseWriter, r *http.Request, se *session) {
	server, queue := r.PathValue("serveur"), r.PathValue("file")
	if _, ok := queueLabels[queue]; !ok {
		s.render(w, r, se, http.StatusNotFound, "erreur", page{Section: "files", Title: "Not found",
			Problem: &problem{lang(r).T("This queue does not exist."), ""}})
		return
	}
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("debut"))
	offset = max(offset, 0)
	f := admin.QueueFilter{Field: q.Get("champ"), Value: q.Get("valeur")}
	label := ""
	if f.Field != "" {
		i := slices.IndexFunc(summaryFields, func(x struct{ Field, Label string }) bool { return x.Field == f.Field })
		if i < 0 && f.Field != "id" {
			f = admin.QueueFilter{}
		} else if i >= 0 {
			label = lang(r).T(summaryFields[i].Label)
		}
	}
	// The queue is read again when asked, or on the first page when the last reading is older than
	// queueFresh and none runs; filters and following pages keep the reading.
	relire := q.Get("relire") != ""
	p, err := s.dir.Queue(r.Context(), server, queue, relire, f, offset, queuePageSize)
	if err == nil && !relire && offset == 0 && f.Field == "" && !p.Scanning && s.now().Sub(p.ScannedAt) > queueFresh {
		p, err = s.dir.Queue(r.Context(), server, queue, true, f, offset, queuePageSize)
	}
	if err != nil {
		s.queueTrouble(w, r, se, err)
		return
	}
	// The messages shown carry senders, recipients and subjects: each page shown is a reading, with
	// its filter.
	detail := fmt.Sprintf("queue %s, from %d", queue, offset)
	if f.Field != "" {
		detail += ", filter " + f.Field + " = " + f.Value
	}
	s.readRecordDetail(r, se, "queue.view", &Target{Type: "server", Name: server}, detail)
	reading := s.readingFor(server, queue, p.Scanning)
	v := queueView{Server: server, Queue: queue, Label: lang(r).T(queueLabels[queue]), Page: p, Filter: f, FilterLabel: label,
		Offset: offset, Prev: max(offset-queuePageSize, 0), Next: offset + queuePageSize, Fresh: s.fresh(se), Ops: queueOpsIn(lang(r)),
		Stuck: reading > queueStuck, Minutes: int(reading / time.Minute)}
	if v.Stuck {
		v.Here = s.here(r.Context(), se)
	}
	for _, sf := range summaryFields {
		if terms := p.Summary[sf.Field]; len(terms) > 0 {
			v.Summary = append(v.Summary, summaryBlock{Field: sf.Field, Label: lang(r).T(sf.Label), Terms: terms[:min(len(terms), 5)]})
		}
	}
	s.render(w, r, se, http.StatusOK, "file", page{Section: "files", Title: lang(r).T(queueLabels[queue]) + " · " + server, Data: v})
}

// --- Acting on a message ---

type queueActionView struct {
	Server, Queue, Label, Op, ID string
	Verb                         string
	Message                      admin.QueueMessage
	Back                         string
	Fresh                        int
}

func (s *Server) queueAction(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	server, queue := strings.TrimSpace(r.PostFormValue("serveur")), r.PostFormValue("file")
	op, id := r.PostFormValue("op"), strings.TrimSpace(r.PostFormValue("id"))
	what, okOp := queueOpsIn(lang(r))[op]
	_, okQueue := queueLabels[queue]
	if !okOp || !okQueue || server == "" || !validQueueID(id) || !opFitsQueue(op, queue) {
		said := lang(r).T("Incomplete request: a server, a queue, an action and the identifier of a message.")
		if okOp && okQueue && !opFitsQueue(op, queue) {
			said = lang(r).T("This action does not apply to a message of that queue.")
		}
		s.render(w, r, se, http.StatusBadRequest, "erreur", page{Section: "files", Title: "Mail queues", Problem: &problem{said, ""}})
		return
	}
	back := s.queueURL(server, queue)
	// The message as the server sees it now: the summary and the audit say what it is, not what the
	// form said.
	p, err := s.dir.Queue(ctx, server, queue, false, admin.QueueFilter{Field: "id", Value: id}, 0, 1)
	if err != nil {
		s.queueTrouble(w, r, se, err)
		return
	}
	i := slices.IndexFunc(p.Messages, func(m admin.QueueMessage) bool { return m.ID == id })
	if s.readingFor(server, queue, p.Scanning) > queueStuck && i < 0 {
		s.renderQueueServer(w, r, se, server, http.StatusServiceUnavailable, &problem{lang(r).Tf("The server says it has been reading the queue %s for more than %d minutes: its reading has probably failed (see the queue page), and this message is not in the last one it finished.", queue, int(queueStuck/time.Minute)), ""})
		return
	}
	if i < 0 && p.Scanning {
		// The server empties its index of the queue when it reads it again: absent says nothing yet.
		s.renderQueueServer(w, r, se, server, http.StatusServiceUnavailable, &problem{lang(r).Tf("The server is reading the queue %s right now: try again in a moment.", queue), ""})
		return
	}
	if i < 0 {
		s.renderQueueServer(w, r, se, server, http.StatusNotFound, &problem{lang(r).Tf("This message is no longer in the queue %s: it may have left.", queue), ""})
		return
	}
	m := p.Messages[i]
	if r.PostFormValue("certain") == "" {
		s.render(w, r, se, http.StatusOK, "file-action", page{Section: "files", Title: what.Verb, Data: queueActionView{
			Server: server, Queue: queue, Label: lang(r).T(queueLabels[queue]), Op: op, ID: id, Verb: what.Verb, Message: m, Back: back, Fresh: s.fresh(se)}})
		return
	}
	summary := lang(r).Tf("%s the message %s from %s to %s, in the queue “%s” of %s.", what.Verb, id, m.From, strings.Join(m.To, ", "), lang(r).T(queueLabels[queue]), server)
	if !s.secondConfirmation(w, r, se, confirmable{Section: "files", Back: back, Fields: queueFields}, summary) {
		return
	}
	detail := map[string]any{"file": queue, "id": id, "de": m.From, "a": m.To, "raison": m.Reason}
	// The intention says which message, before the server is asked.
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: what.Action, SOAP: []string{"MailQueueAction"}, Target: &Target{Type: "server", Name: server},
		After: detail})
	if err != nil {
		s.auditDown(w, r, se, "files", err)
		return
	}
	err = s.dir.QueueAction(ctx, server, queue, op, []string{id})
	act.End(err, detail)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderQueueServer(w, r, se, server, status, pb)
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("Message %s %s.", id, what.Done), back)
}

// queueFlush tries every deferred message of a server again (postqueue -f).
func (s *Server) queueFlush(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	server := strings.TrimSpace(r.PostFormValue("serveur"))
	if server == "" {
		s.render(w, r, se, http.StatusBadRequest, "erreur", page{Section: "files", Title: "Mail queues",
			Problem: &problem{lang(r).T("Give the server."), ""}})
		return
	}
	counts, err := s.dir.QueueCounts(ctx, server)
	if err != nil {
		s.queueTrouble(w, r, se, err)
		return
	}
	n := 0
	for _, c := range counts {
		if c.Name == "deferred" {
			n = c.N
		}
	}
	back := s.prefix + "/files/" + url.PathEscape(server)
	if r.PostFormValue("certain") == "" {
		s.render(w, r, se, http.StatusOK, "file-relance", page{Section: "files", Title: "Requeue the queue", Data: map[string]any{
			"Server": server, "N": n, "Back": back, "Fresh": s.fresh(se)}})
		return
	}
	summary := lang(r).Tf("Requeue the whole queue “%s” of %s: %d message(s) will be tried again.", lang(r).T(queueLabels["deferred"]), server, n)
	if !s.secondConfirmation(w, r, se, confirmable{Section: "files", Back: back, Fields: queueFields}, summary) {
		return
	}
	detail := map[string]any{"file": "deferred", "messages": n}
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: "queue.requeue_all", SOAP: []string{"MailQueueFlush"}, Target: &Target{Type: "server", Name: server},
		After: detail})
	if err != nil {
		s.auditDown(w, r, se, "files", err)
		return
	}
	err = s.dir.QueueFlush(ctx, server)
	act.End(err, detail)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderQueueServer(w, r, se, server, status, pb)
		}
		return
	}
	s.done(w, r, se, lang(r).T("Queue requeued: the MTA tries the waiting messages again."), back)
}

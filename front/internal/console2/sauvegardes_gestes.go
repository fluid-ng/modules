// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The five gestures of the agent of the settings, and the page that follows a move. The two keys of an access, and the
// secret above all, are typed in a form that is never given back: the secret lives in the server's memory in the gesture that
// waits for the proof (as a new password does), until the proof is given, or until what follows its expiry (the next reading of
// the proof page, another gesture, the sweep of the session) takes it away. It is in no page, no draft, no message, no log of
// the console.

var (
	msgTargetAdded   = i18n.Mark("The target %s is added: the server holds its access, and the backup has never written to it.")
	msgTargetUpdated = i18n.Mark("The access of the target %s is updated.")
	msgTargetSkew    = i18n.Mark("The clock of the server and the target's differ by %d ms.")
	msgTargetKeys    = i18n.Mark("The keys of the target %s are changed.")
	msgStoreKeys     = i18n.Mark("The keys of the store's access are changed (%s tier): they apply %s.")
	msgBackupStarted = i18n.Mark("The backup is on the target %s (state: %s).")
	msgMoveAsked     = i18n.Mark("The move of the backup to the target %s is asked: this page follows it.")
	msgKeysMissing   = i18n.Mark("Give both keys.")
	msgTargetMissing = i18n.Mark("Give the endpoint, the region, the bucket and both keys of the target.")
	msgTargetUnknown = i18n.Mark("This target is not one the server holds.")

	proofKeys   = i18n.Mark("To change these keys, give your password and a code again.")
	proofTarget = i18n.Mark("To add this target, give your password and a code again.")
	proofStart  = i18n.Mark("To put the backup on this target, give your password and a code again.")
	proofMove   = i18n.Mark("To move the backup, give your password and a code again.")

	msgStarting = i18n.Mark("Putting the backup on the target %s: the server writes it there from now on, and the target keeps what it holds. The access is checked first.")
	msgMoving   = i18n.Mark("Moving the backup to the target %s: the backup stops writing to the target it is on, which is kept until its date, and writes to this one. The move goes on without this page: it is followed here, and its end is in the journal.")
)

const (
	pageBackups = "/reglages/sauvegardes"
	pageStore   = "/reglages/magasin"
	pageMove    = "/reglages/sauvegardes/deplacement"
)

func (s *Server) routesBackups(mux *http.ServeMux) {
	p := s.prefix
	mux.HandleFunc("POST "+p+pageBackups+"/cible", s.require(s.serverOnly(s.targetAdd)))
	mux.HandleFunc("POST "+p+pageBackups+"/cles", s.require(s.serverOnly(s.targetKeys)))
	mux.HandleFunc("GET "+p+pageBackups+"/mise-en-marche/{cible}", s.require(s.serverOnly(s.startPage)))
	mux.HandleFunc("POST "+p+pageBackups+"/mise-en-marche", s.require(s.serverOnly(s.backupStart)))
	mux.HandleFunc("GET "+p+pageBackups+"/deplacer/{cible}", s.require(s.serverOnly(s.movePage)))
	mux.HandleFunc("POST "+p+pageBackups+"/deplacer", s.require(s.serverOnly(s.backupMove)))
	mux.HandleFunc("GET "+p+pageMove, s.require(s.serverOnly(s.followMove)))
	mux.HandleFunc("POST "+p+pageStore+"/cles", s.require(s.serverOnly(s.storeKeys)))
}

// keysOf reads the two keys of a form: both, untouched but for the edges of a pasted line.
func keysOf(r *http.Request) (access, secret string, ok bool) {
	access, secret = strings.TrimSpace(r.PostFormValue("access_key")), strings.TrimSpace(r.PostFormValue("secret_key"))
	return access, secret, access != "" && secret != ""
}

func (s *Server) flashBack(w http.ResponseWriter, r *http.Request, se *session, back, msg string) {
	s.setFlash(se, "!"+lang(r).T(msg))
	http.Redirect(w, r, s.prefix+back, http.StatusSeeOther)
}

func (s *Server) storeKeys(w http.ResponseWriter, r *http.Request, se *session) {
	access, secret, ok := keysOf(r)
	if !ok {
		s.flashBack(w, r, se, pageStore, msgKeysMissing)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, s.prefix+pageStore, proofKeys, func(ctx context.Context, who Caller) (string, error) {
		res, err := s.admin.SetStoreKeys(ctx, who, access, secret)
		if err != nil {
			return "", err
		}
		return l.Tf(msgStoreKeys, res.Tier, res.Applies), nil
	})
}

func (s *Server) targetKeys(w http.ResponseWriter, r *http.Request, se *session) {
	target := strings.TrimSpace(r.PostFormValue("cible"))
	access, secret, ok := keysOf(r)
	switch {
	case !coreID.MatchString(target):
		s.flashBack(w, r, se, pageBackups, msgTargetUnknown)
		return
	case !ok:
		s.flashBack(w, r, se, pageBackups, msgKeysMissing)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, s.prefix+pageBackups, proofKeys, func(ctx context.Context, who Caller) (string, error) {
		res, err := s.admin.SetTargetKeys(ctx, who, target, access, secret)
		if err != nil {
			return "", err
		}
		return l.Tf(msgTargetKeys, res.Target), nil
	})
}

// targetAdd adds a target. What is typed but the keys comes back with a refusal, once; the keys never do.
func (s *Server) targetAdd(w http.ResponseWriter, r *http.Request, se *session) {
	in := TargetIn{Endpoint: strings.TrimSpace(r.PostFormValue("endpoint")), Region: strings.TrimSpace(r.PostFormValue("region")),
		Bucket: strings.TrimSpace(r.PostFormValue("bucket")), Prefix: strings.TrimSpace(r.PostFormValue("prefix")),
		CAPEM: strings.TrimSpace(r.PostFormValue("ca_pem")), AccessKey: strings.TrimSpace(r.PostFormValue("access_key")),
		SecretKey: strings.TrimSpace(r.PostFormValue("secret_key"))}
	s.mu.Lock()
	se.draft, se.draftOf = map[string]string{"kind": "target", "endpoint": in.Endpoint, "region": in.Region, "bucket": in.Bucket,
		"prefix": in.Prefix, "ca_pem": in.CAPEM}, "backups"
	s.mu.Unlock()
	if in.Endpoint == "" || in.Region == "" || in.Bucket == "" || in.AccessKey == "" || in.SecretKey == "" {
		s.flashBack(w, r, se, pageBackups, msgTargetMissing)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, s.prefix+pageBackups, proofTarget, func(ctx context.Context, who Caller) (string, error) {
		res, err := s.admin.AddBackupTarget(ctx, who, in)
		if err != nil {
			return "", err
		}
		s.mu.Lock()
		se.draft, se.draftOf = nil, "" // done: the form comes back empty
		s.mu.Unlock()
		msg := l.Tf(msgTargetAdded, res.Target)
		if !res.New {
			msg = l.Tf(msgTargetUpdated, res.Target)
		}
		if res.ClockSkewMS != nil && (*res.ClockSkewMS > 5000 || *res.ClockSkewMS < -5000) {
			msg += " " + l.Tf(msgTargetSkew, *res.ClockSkewMS)
		}
		return msg, nil
	})
}

// settingsOf reads the settings as the backup, or says why it cannot: the page it was asked for is then the failure.
func (s *Server) settingsOf(w http.ResponseWriter, r *http.Request, se *session, section string) (BackupView, bool) {
	st, err := s.admin.Settings(r.Context(), s.caller(r, se))
	if err == nil {
		var b BackupView
		if b, err = st.BackupView(); err == nil {
			return b, true
		}
	}
	s.failed(w, r, se, section, err)
	return BackupView{}, false
}

func readyHas(b BackupView, id string) bool {
	return slices.ContainsFunc(b.Ready, func(t ReadyView) bool { return t.Target == id })
}

func leftHas(b BackupView, id string) bool {
	return slices.ContainsFunc(b.Targets, func(t LeftView) bool { return t.Target == id })
}

func (s *Server) startPage(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "cible")
	b, ok := s.settingsOf(w, r, se, "sauvegardes")
	if !ok {
		return
	}
	if id == "" || !readyHas(b, id) {
		s.flashBack(w, r, se, pageBackups, msgTargetUnknown)
		return
	}
	l := lang(r)
	s.render(w, r, se, http.StatusOK, tplConfirm, view{Title: l.Tf("Put the backup on %s", id), Section: "reglages", Data: confirmView{
		Intro: l.Tf(msgStarting, id), Action: s.prefix + pageBackups + "/mise-en-marche", Label: l.T("Put the backup on this target"),
		Back: s.prefix + pageBackups, Plain: true, Fields: []kv{{Key: "cible", Value: id}}}})
}

// errBackupRunning is what the console says to a start that the core refuses for the state: the backup is not off.
var errBackupRunning = i18n.New("The backup is already running on a target: to put it elsewhere, move it.")

func (s *Server) backupStart(w http.ResponseWriter, r *http.Request, se *session) {
	id := strings.TrimSpace(r.PostFormValue("cible"))
	if !coreID.MatchString(id) {
		s.flashBack(w, r, se, pageBackups, msgTargetUnknown)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, s.prefix+pageBackups, proofStart, func(ctx context.Context, who Caller) (string, error) {
		res, err := s.admin.StartBackup(ctx, who, id)
		var rf *Refusal
		if errors.As(err, &rf) && rf.Code == "state" {
			return "", errBackupRunning // the core starts only a backup that is off: seeding or on, it is on a target already
		}
		if err != nil {
			return "", err
		}
		return l.Tf(msgBackupStarted, res.Target, res.State), nil
	})
}

func (s *Server) movePage(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "cible")
	b, ok := s.settingsOf(w, r, se, "sauvegardes")
	if !ok {
		return
	}
	if id == "" || (!readyHas(b, id) && !leftHas(b, id)) {
		s.flashBack(w, r, se, pageBackups, msgTargetUnknown)
		return
	}
	l := lang(r)
	s.render(w, r, se, http.StatusOK, tplConfirm, view{Title: l.Tf("Move the backup to %s", id), Section: "reglages", Data: confirmView{
		Intro: l.Tf(msgMoving, id), Action: s.prefix + pageBackups + "/deplacer", Label: l.T("Move the backup to this target"),
		Back: s.prefix + pageBackups, Plain: true, Fields: []kv{{Key: "cible", Value: id}}}})
}

// moveFollow is the move that this session asked, kept to follow it: the target, the id of the request (which the journal
// carries on the line of its end), and when it was accepted. It is read by the page that follows, and by no other.
type moveFollow struct {
	Target    string
	RequestID string
	Accepted  string // when the server says it asked the backup's process
	Since     time.Time
}

// followFor is how long the page follows a move that shows no sign: the agent waits for the backup's lock for a while.
const followFor = 4 * time.Minute

func (s *Server) backupMove(w http.ResponseWriter, r *http.Request, se *session) {
	id := strings.TrimSpace(r.PostFormValue("cible"))
	if !coreID.MatchString(id) {
		s.flashBack(w, r, se, pageBackups, msgTargetUnknown)
		return
	}
	l := lang(r)
	// The id is drawn once, here: a proof that waits replays the gesture with it, and the journal's line is found by it.
	rid := NewRequestID()
	s.gesture(w, r, se, s.prefix+pageMove, proofMove, func(ctx context.Context, who Caller) (string, error) {
		res, err := s.admin.MoveBackup(WithRequestID(ctx, rid), who, id)
		if err != nil {
			return "", err
		}
		s.mu.Lock()
		se.move = &moveFollow{Target: id, RequestID: rid, Accepted: res.RequestedAt, Since: s.now()}
		s.mu.Unlock()
		return l.Tf(msgMoveAsked, id), nil
	})
}

// moveOutcomes are the issues of a move that the agent writes at its end, in words.
var moveOutcomes = map[string]string{
	"ok":           i18n.Mark("done"),
	"move_timeout": i18n.Mark("the backup did not let go of its lock in time"),
	"interrupted":  i18n.Mark("interrupted"),
}

// The settings and the journal, as the page that follows a move reads them.
type moveView struct {
	Move     moveFollow
	State    string // pending, done, ended (without the binding), waiting
	Bound    string // the target the backup writes to now
	Asked    *MoveView
	End      *JournalLine // the line of its end, when the journal has it
	Refresh  int
	Seen     bool // the journal's first page was read
	Settings *BackupView
}

func (s *Server) followMove(w http.ResponseWriter, r *http.Request, se *session) {
	s.mu.Lock()
	var mv moveFollow
	if se.move != nil {
		mv = *se.move
	}
	s.mu.Unlock()
	if mv.Target == "" {
		http.Redirect(w, r, s.prefix+pageBackups, http.StatusSeeOther)
		return
	}
	b, ok := s.settingsOf(w, r, se, "sauvegardes")
	if !ok {
		return
	}
	v := moveView{Move: mv, Settings: &b, Asked: b.MoveRequest}
	if b.Target != nil {
		v.Bound = b.Target.Target
	}
	over := s.now().Sub(mv.Since) > followFor
	switch {
	case v.Bound == mv.Target && b.MoveRequest == nil: // the new binding is what says it was done
		v.State = "done"
	case b.MoveRequest == nil: // the core takes the request off at every end: with no binding, it ended without success
		v.State = "ended"
	case over:
		v.State = "waiting"
	default:
		v.State = "pending"
		v.Refresh = 5
	}
	// The end the agent wrote, found by the request the gesture was made with: it says how, never whether (the agent may
	// have died after the commit): 100 lines while it follows, 500 at the last display.
	limit := 100
	if v.State != "pending" {
		limit = 500
	}
	if list, err := s.admin.Journal(r.Context(), s.caller(r, se), "", limit); err == nil {
		v.Seen = true
		for i := range list.Lines {
			if l := list.Lines[i]; l.Gesture == "backup-move-end" && l.Request == mv.RequestID {
				v.End = &l
				break
			}
		}
	}
	s.render(w, r, se, http.StatusOK, "deplacement", view{Title: i18n.Mark("Move of the backup"), Section: "reglages", Refresh: v.Refresh, Data: v})
}

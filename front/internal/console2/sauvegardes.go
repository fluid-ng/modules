// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The pages of the backups and of the store, under the settings, for the administrators of the server alone (serverOnly),
// like the settings. They say what the core says, read afresh at each page: the retention set and the one that holds,
// the age of the cold tier, the targets. What stays with the operator (the first access of the store, the endpoint,
// the bucket and the prefix of an access, the keys of the backup and of the server, restoring) is named, and sent to the
// README, by its section.
var (
	msgRetentionSet   = i18n.Mark("The retention of the backups is set to %d days.")
	msgRetentionLater = i18n.Mark("The retention of the backups is set to %d days: %d days hold until %s, when the older backups are past what they were taken under.")
	msgColdSet        = i18n.Mark("The cold tier takes the messages older than %d days: the server's mover takes it at its next round.")
	msgBadDays        = i18n.Mark("This is not a number of days: a whole number from 1 to 3650.")
	proofRetention    = i18n.Mark("To set the retention, give your password and a code again.")
	proofColdDays     = i18n.Mark("To set the age of the cold tier, give your password and a code again.")
)

// backupsView is what the page of the backups reads.
type backupsView struct {
	Backup BackupView
	Draft  map[string]string // what a refused target had, but its keys: given back once
}

// storeView is what the page of the store reads.
type storeView struct {
	Store  StoreShown
	Tiered bool
}

func (s *Server) backupsPage(w http.ResponseWriter, r *http.Request, se *session) {
	st, err := s.admin.Settings(r.Context(), s.caller(r, se))
	if err != nil {
		s.failed(w, r, se, "sauvegardes", err)
		return
	}
	b, err := st.BackupView()
	if err != nil {
		s.failed(w, r, se, "sauvegardes", err)
		return
	}
	v := backupsView{Backup: b}
	s.mu.Lock()
	if se.draftOf == "backups" && se.draft["kind"] == "target" {
		v.Draft, se.draft, se.draftOf = se.draft, nil, ""
	}
	s.mu.Unlock()
	s.render(w, r, se, http.StatusOK, "sauvegardes", view{Title: i18n.Mark("Backups"), Section: "reglages", Data: v})
}

func (s *Server) storePage(w http.ResponseWriter, r *http.Request, se *session) {
	st, err := s.admin.Settings(r.Context(), s.caller(r, se))
	if err != nil {
		s.failed(w, r, se, "magasin", err)
		return
	}
	s.render(w, r, se, http.StatusOK, "magasin", view{Title: i18n.Mark("Store"), Section: "reglages", Data: storeView{Store: st.Store, Tiered: st.Store.Tiered()}})
}

// daysOf reads a number of days of the form: a whole number from 1 to 3650, nothing else.
func daysOf(v string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	return n, err == nil && n >= MinDays && n <= MaxDays
}

func (s *Server) retentionSet(w http.ResponseWriter, r *http.Request, se *session) {
	back := s.prefix + "/reglages/sauvegardes"
	days, ok := daysOf(r.PostFormValue("jours"))
	if !ok {
		s.setFlash(se, "!"+lang(r).T(msgBadDays))
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, back, proofRetention, func(ctx context.Context, who Caller) (string, error) {
		res, err := s.admin.SetRetention(ctx, who, days)
		if err != nil {
			return "", err
		}
		if res.Until != nil && res.EffectiveDays != res.RetentionDays {
			return l.Tf(msgRetentionLater, res.RetentionDays, res.EffectiveDays, dayOf(*res.Until)), nil
		}
		return l.Tf(msgRetentionSet, res.RetentionDays), nil
	})
}

func (s *Server) coldDaysSet(w http.ResponseWriter, r *http.Request, se *session) {
	back := s.prefix + "/reglages/magasin"
	days, ok := daysOf(r.PostFormValue("jours"))
	if !ok {
		s.setFlash(se, "!"+lang(r).T(msgBadDays))
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, back, proofColdDays, func(ctx context.Context, who Caller) (string, error) {
		res, err := s.admin.SetColdDays(ctx, who, days)
		if err != nil {
			return "", err
		}
		return l.Tf(msgColdSet, res.ColdDays), nil
	})
}

// dayOf is the day of a date of the core (RFC 3339): its first ten characters, as it writes them.
func dayOf(t string) string {
	if len(t) >= 10 {
		return t[:10]
	}
	return t
}

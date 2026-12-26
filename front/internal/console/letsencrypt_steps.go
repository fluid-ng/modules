// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The steps of « Continue » and « Check » as the agent writes them: the form's request stays one
// request, which takes seconds; a part of the page beside the form reads the agent's journal every
// second meanwhile, by htmx, without any script of the console. The answer of the form replaces the
// page, and that part with it.

import (
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
)

// stepsFor: how long the part reads the journal again, when no last line comes.
const stepsFor = 3 * time.Minute

// stepDetail: the runes of a line's detail the part shows.
const stepDetail = 100

// The actions of the agent's journal that the steps list, under their present names.
const (
	actionAccount = "certificate.acme.account"
	actionChecks  = "certificate.acme.checks"
)

type stepsView struct {
	Rows []acmeadmin.Event
	// Next: the address the part reads itself again from; "" once it is over.
	Next string
}

// markRun keeps when the sign-in last sent the checks, from which the steps are listed; the zero
// time while a new sending is judged.
func (s *Server) markRun(se *session, at time.Time) {
	s.mu.Lock()
	se.acmeRun = at
	s.mu.Unlock()
}

// stepsOf are the lines of the account and of the checks that the administrator id asked for since
// then, the oldest first, and whether the last one is there.
func stepsOf(events []acmeadmin.Event, id string, since time.Time) (rows []acmeadmin.Event, over bool) {
	// The journal dates to the second at best.
	since = since.Truncate(time.Second)
	for _, e := range slices.Backward(events) {
		action := acmeadmin.ActionOf(e.Action)
		if e.Admin == nil || e.Admin.ID != id || e.T.Before(since) || (action != actionAccount && action != actionChecks) {
			continue
		}
		step, result := acmeadmin.WordOf(e.Step), acmeadmin.WordOf(e.Result)
		// A refusal ends it; so does the end of the checks, and that of an account that failed, after
		// which no check follows.
		if result == "refused" || step == "end" && (action == actionChecks || result != "ok") {
			over = true
		}
		if d := []rune(e.Detail); len(d) > stepDetail {
			e.Detail = string(d[:stepDetail]) + "…"
		}
		rows = append(rows, e)
	}
	return rows, over
}

// letsEncryptSteps: GET …/letsencrypt/etapes. « from » is when the part started to read.
func (s *Server) letsEncryptSteps(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptFragment(w, r, se)
	if !ok {
		return
	}
	now := s.now()
	from, err := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	if err != nil {
		from = now.Unix()
	}
	s.mu.Lock()
	since := se.acmeRun
	s.mu.Unlock()
	var v stepsView
	over := !s.acme.Available()
	if !over && !since.IsZero() {
		events, err := s.acme.Events(r.Context(), s.acmeCaller(se))
		if err != nil {
			s.refusedReading(r, se, "certificate.state", serverTarget(sv), err)
			if acmeadmin.ReasonOf(err) == acmeadmin.ReasonSession {
				s.expired(w, r, se)
				return
			}
			over = true
		} else {
			v.Rows, over = stepsOf(events.List, se.who.ID, since)
		}
	}
	if !over && now.Unix()-from < int64(stepsFor/time.Second) {
		v.Next = s.letsEncryptURL(sv) + "/etapes?from=" + strconv.FormatInt(from, 10)
	}
	s.renderFragment(w, r, se, "certificate-steps", v)
}

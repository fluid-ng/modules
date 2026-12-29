// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
	"github.com/fluid-ng/modules/front/internal/mailcheck"
	"github.com/fluid-ng/modules/front/internal/maildns"
)

// What a domain needs for its mail to be well received (docs/admin/courrier-recu.md): the agent asks DNS,
// which the console may not reach, and has the DKIM key made.

// ActionDKIM: the DKIM key of a domain is made.
const ActionDKIM = "domain.dkim"

// maxMailChecks: the checks that run at once, all administrators together; another one waits.
const maxMailChecks = 2

// MailChecksRequest is the body of POST /mail-checks: the domain, and the public record of its key, whose
// two fields are empty when it has none.
type MailChecksRequest struct {
	Domain   string `json:"domain"`
	Selector string `json:"selector"`
	Record   string `json:"record"`
}

// DKIMRequest is the body of POST /dkim.
type DKIMRequest struct {
	Domain string `json:"domain"`
}

// Mail makes the checker of one run, on the views of the names: a fresh public view, and the servers of the
// system, without which the public view is alone.
func (v Views) Mail(server string) *maildns.Checker {
	public := &Iterative{Roots: v.Roots, RootsAnswer: len(v.Roots) > 0}
	c := &maildns.Checker{Server: server, Public: public, IsPublic: PublicAddr}
	if len(v.Public) > 0 {
		public.IsPublic, c.IsPublic = v.isPublic, v.isPublic
	}
	if servers, _, err := SystemServers(v.ResolvConf, v.ResolvedConf); err == nil {
		c.Internal = &DNS{Servers: servers}
	}
	return c
}

// mailChecks: POST /mail-checks. A reading: it writes no line, and does not wait for an action under way.
func (a *Agent) mailChecks(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.begin(w, r, ActionRead, ReadRights); !ok {
		return
	}
	var req MailChecksRequest
	if err := readRequest(w, r, &req); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	var key mailcheck.Record
	switch {
	case !mailcheck.Domain(req.Domain):
		refuse(w, http.StatusBadRequest, ReasonRequest, "", errors.New("not the name of a domain"))
		return
	case req.Selector == "" && req.Record == "":
	case !mailcheck.Selector(req.Selector) || req.Record == "":
		refuse(w, http.StatusBadRequest, ReasonRequest, "", errors.New("not a DKIM selector and its record"))
		return
	default:
		key = mailcheck.Record{Name: req.Selector + "._domainkey." + req.Domain, Value: req.Record}
	}
	a.mailOnce.Do(func() { a.mailTurn = make(chan struct{}, maxMailChecks) })
	select {
	case a.mailTurn <- struct{}{}:
	case <-r.Context().Done():
		refuse(w, statusClosed, ReasonClosed, "", errClosed)
		return
	}
	defer func() { <-a.mailTurn }()
	writeJSON(w, http.StatusOK, a.Mail().Run(r.Context(), req.Domain, key))
}

// dkim: POST /dkim. The console has checked that the administrator may change the domain.
func (a *Agent) dkim(w http.ResponseWriter, r *http.Request) {
	q, ok := a.begin(w, r, ActionDKIM, ActRights)
	if !ok {
		return
	}
	var req DKIMRequest
	if err := readRequest(w, r, &req); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	if !mailcheck.Domain(req.Domain) {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", errors.New("not the name of a domain"))
		return
	}
	if !a.act.TryLock() {
		refuse(w, http.StatusConflict, ReasonBusy, "", errBusy)
		return
	}
	defer a.act.Unlock()
	start := time.Now()
	asked := q.event(ActionDKIM, StepAsked)
	asked.Names = []string{req.Domain}
	if a.Trace(asked) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
		return
	}
	// The gesture runs to its end even when the browser is gone: its line says what came of it.
	resp, err := a.Gestures.Do(context.WithoutCancel(r.Context()), acmegestes.Request{Gesture: acmegestes.GestureDKIM, Domain: req.Domain})
	var ie *issueError
	switch {
	case err != nil:
		ie = failed(http.StatusBadGateway, ReasonGestures, err)
	case resp.DKIM == nil:
		ie = failed(http.StatusBadGateway, ReasonGestures, errors.New("the dkim gesture returned nothing"))
	}
	done := q.event(ActionDKIM, StepDone)
	done.Names, done.DurationMS = asked.Names, time.Since(start).Milliseconds()
	switch {
	case ie != nil:
		done.result(ie)
	case resp.DKIM.Created:
		done.Result, done.Detail = ResultOK, fmt.Sprintf("key made, selector %.63s", resp.DKIM.Selector)
	default:
		done.Result, done.Detail = ResultOK, fmt.Sprintf("the domain had a key already, selector %.63s: nothing changed", resp.DKIM.Selector)
	}
	if a.Trace(done) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errDoneUntraced)
		return
	}
	if ie != nil {
		refuse(w, ie.status, ie.reason, "", ie.err)
		return
	}
	writeJSON(w, http.StatusOK, resp.DKIM)
}

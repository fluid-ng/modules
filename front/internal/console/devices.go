// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The ActiveSync devices of an account and their remote wipe, and a domain's opt-in to it
// (docs/admin/conception.md, § 4.1 and § 4.4). fluid-ng-eas keeps the registry and judges each request:
// the console passes the administrator's own token, and EAS checks by CheckRight the right to set
// zimbraFeatureMobileSyncEnabled on the account, getDomain or modifyDomain on the domain (modifyAccount
// and modifyDomain before 0.1.0-zcsng15). The console asks, and shows; it offers only what the
// administrator's effective rights allow.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/easadmin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// UseEAS gives the console fluid-ng-eas's interface. Without it, or while its socket is not there,
// the console shows no device.
func (s *Server) UseEAS(e easadmin.Service) { s.eas = e }

func (s *Server) easThere() bool { return s.eas != nil && s.eas.Available() }

func (s *Server) caller(se *session) easadmin.Caller {
	return easadmin.Caller{Token: se.token, Admin: se.who.Name}
}

// easProblem says an error of EAS in words; on names what EAS checked the right on.
func easProblem(l *i18n.Lang, err error, on, domain string) (int, *problem) {
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout, &problem{l.T("fluid-ng-eas did not answer in time. Try again in a moment."), ""}
	}
	switch easadmin.ReasonOf(err) {
	case easadmin.ReasonRight:
		// The right EAS names; an EAS before 0.1.0-zcsng15 names none, and checked these.
		right, where := easadmin.RightOf(err), l.T("the account")
		if on == "domain" {
			where = l.T("the domain")
		}
		if right == "" {
			right = map[bool]string{true: "modifyDomain", false: "modifyAccount"}[on == "domain"]
		}
		return http.StatusForbidden, &problem{l.Tf("Your rights do not allow it: fluid-ng-eas asks for the right %s on %s.", right, where), ""}
	case easadmin.ReasonDomain:
		return http.StatusForbidden, &problem{l.Tf("Remote wipe is not allowed for the accounts of %s: it is allowed on the “ActiveSync devices” page of the domain.", domain), ""}
	case easadmin.ReasonProtocol:
		return http.StatusConflict, &problem{l.T(msgAccountOnly), ""}
	case easadmin.ReasonDevice:
		return http.StatusNotFound, &problem{l.T("This device is no longer in the fluid-ng-eas register: it may have acknowledged a wipe, or no longer be known."), ""}
	case easadmin.ReasonBody, easadmin.ReasonKind:
		return http.StatusBadRequest, &problem{l.T("fluid-ng-eas refused the request as malformed."), ""}
	case easadmin.ReasonCheck:
		return http.StatusBadGateway, &problem{l.T("fluid-ng-eas could not check your rights with Zimbra. Try again in a moment."), ""}
	case easadmin.ReasonOff, easadmin.ReasonUnreachable:
		return http.StatusServiceUnavailable, &problem{l.T("fluid-ng-eas does not answer on its interface for the console: “fluid-ng-eas-config status” says whether it is active (console=yes)."), ""}
	}
	return http.StatusBadGateway, &problem{l.T("fluid-ng-eas answered in a way the console does not read."), ""}
}

var msgAccountOnly = i18n.Mark("“Account only” needs a protocol upgrade of ActiveSync (16.1), planned: only the full wipe can be requested.")

// refusedReading journals a reading that was refused or failed, whether EAS refused it or the
// directory did before EAS was even asked: the console journals every refusal, with the code that
// says where it came from (eas.* for EAS, service.PERM_DENIED for the directory).
func (s *Server) refusedReading(r *http.Request, se *session, action string, t *Target, err error) {
	result, code, _ := outcome(err)
	if err := s.audit.Record(Event{ID: admin.RequestID(r.Context()), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated},
		Session: sessionHash(se.id), IP: se.ip, Action: action, Target: t, Result: result, Code: code}); err != nil {
		s.log.Error("audit journal", "err", err)
	}
}

func (s *Server) noEAS(w http.ResponseWriter, r *http.Request, se *session) {
	s.render(w, r, se, http.StatusNotFound, "erreur", page{Section: "domaines", Title: "Not found", Problem: &problem{
		"fluid-ng-eas, the ActiveSync module, is not on this server, or its interface for the console is not there.", ""}})
}

// --- The devices of an account ---

type deviceRow struct {
	easadmin.Device
	Short string
}

type devicesView struct {
	Account     *admin.Account
	Domain      string
	Read        bool // EAS gave the list
	ListError   *problem
	Devices     []deviceRow
	WipeAllowed bool
	ActiveSync  activeSyncView // whether the account may sync at all
}

func (s *Server) devicesPage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderDevices(w, r, se, r.PathValue("compte"), http.StatusOK, nil)
}

func (s *Server) renderDevices(w http.ResponseWriter, r *http.Request, se *session, name string, status int, pb *problem) {
	if !s.easThere() {
		s.noEAS(w, r, se)
		return
	}
	ctx := r.Context()
	a, err := s.dir.Account(ctx, name)
	if err != nil {
		// A refusal before EAS is even asked — the admin cannot read the account — is journaled a
		// refused consultation too, not only one that EAS refuses. A gone session is not a refusal.
		if !errors.Is(err, admin.ErrSession) {
			s.refusedReading(r, se, "account.devices.view", &Target{Type: "account", Name: name}, err)
		}
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	v := devicesView{Account: a, Domain: domainPart(a.Name)}
	v.ActiveSync = s.activeSyncOf(ctx, a, s.rights(ctx, se, admin.TargetAccount, a.Name))
	t := &Target{Type: "account", ID: a.ID, Name: a.Name}
	list, err := s.eas.Devices(ctx, s.caller(se), a.Name)
	if err != nil {
		st, p := easProblem(lang(r), err, "account", v.Domain)
		v.ListError = p
		if status == http.StatusOK {
			status = st
		}
		s.refusedReading(r, se, "account.devices.view", t, err)
	} else {
		v.Read, v.WipeAllowed = true, list.WipeAllowed
		for _, d := range list.List {
			v.Devices = append(v.Devices, deviceRow{Device: d, Short: easadmin.Short(d.ID)})
		}
		slices.SortStableFunc(v.Devices, func(x, y deviceRow) int { return y.Last.Compare(x.Last) })
		s.readRecordDetail(r, se, "account.devices.view", t, fmt.Sprintf("%d device(s)", len(v.Devices)))
	}
	s.render(w, r, se, status, "appareils", page{Section: "domaines", Title: lang(r).Tf("Devices of %s", a.Name), Problem: pb, Data: v})
}

// wipeDevice asks EAS to wipe a device: the phone goes back to its factory state. What the summary
// names is the device as EAS has it at this moment; the second confirmation is asked every time.
func (s *Server) wipeDevice(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.easThere() {
		s.noEAS(w, r, se)
		return
	}
	ctx := r.Context()
	a, err := s.dir.Account(ctx, r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	back := s.prefix + "/comptes/" + url.PathEscape(a.Name) + "/appareils"
	id, kind := r.PostFormValue("appareil"), r.PostFormValue("type")
	switch kind {
	case easadmin.KindFull:
	case easadmin.KindAccountOnly:
		// Never sent: EAS would refuse it, and the console says why first.
		s.renderDevices(w, r, se, a.Name, http.StatusConflict, &problem{lang(r).T(msgAccountOnly), ""})
		return
	default:
		s.renderDevices(w, r, se, a.Name, http.StatusBadRequest, &problem{"Unknown wipe type.", ""})
		return
	}
	list, err := s.eas.Devices(ctx, s.caller(se), a.Name)
	if err != nil {
		st, pb := easProblem(lang(r), err, "account", domainPart(a.Name))
		s.renderDevices(w, r, se, a.Name, st, pb)
		return
	}
	i := slices.IndexFunc(list.List, func(d easadmin.Device) bool { return d.ID == id })
	if i < 0 {
		_, pb := easProblem(lang(r), &easadmin.Error{Status: http.StatusNotFound, Reason: easadmin.ReasonDevice}, "account", "")
		s.renderDevices(w, r, se, a.Name, http.StatusNotFound, pb)
		return
	}
	dev := list.List[i]
	if dev.Wipe != "" {
		s.done(w, r, se, lang(r).T("A wipe is already requested for this device: it will happen at its next synchronisation."), back)
		return
	}
	if !list.WipeAllowed {
		_, pb := easProblem(lang(r), &easadmin.Error{Status: http.StatusForbidden, Reason: easadmin.ReasonDomain}, "account", domainPart(a.Name))
		s.renderDevices(w, r, se, a.Name, http.StatusForbidden, pb)
		return
	}
	model := dev.Type
	if model == "" {
		model = lang(r).T("device of unknown type")
	}
	summary := lang(r).Tf("Wipe the device %s (identifier %s, last synchronisation on %s) of the account %s. The device goes back to its factory state, with no way back: everything on it is erased, not only the mail.",
		model, dev.ID, dev.Last.Local().Format("02/01/2006 15:04"), a.Name)
	if !s.reauthenticated(w, r, se, confirmable{Section: "domaines", Back: back, Fields: []string{"appareil", "type"}}, summary) {
		return
	}
	// The intention says the device as it was, by the start of its identifier only.
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: "account.device.wipe", Detail: "fluid-ng-eas",
		Target: &Target{Type: "account", ID: a.ID, Name: a.Name},
		Before: map[string]any{"appareil": easadmin.Short(dev.ID), "modele": dev.Type, "type": kind}})
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	err = s.eas.Wipe(ctx, s.caller(se), a.Name, dev.ID, kind)
	var done map[string]any
	if err == nil {
		done = map[string]any{"effacement": kind}
	}
	act.End(err, done)
	if err != nil {
		st, pb := easProblem(lang(r), err, "account", domainPart(a.Name))
		s.renderDevices(w, r, se, a.Name, st, pb)
		return
	}
	s.done(w, r, se, lang(r).Tf("Wipe requested for %s (%s…): it will happen at the next synchronisation of the device, which will then disappear from the list.", model, easadmin.Short(dev.ID)), back)
}

// --- A domain's opt-in ---

type domainDevicesView struct {
	Domain    *admin.Domain
	Read      bool
	ReadError *problem
	Allowed   bool
	CanChange bool // modifyDomain, which changing the opt-in needs: setting every attribute of the domain
	Fresh     int
}

func (s *Server) domainDevicesPage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderDomainDevices(w, r, se, r.PathValue("domaine"), http.StatusOK, nil)
}

func (s *Server) renderDomainDevices(w http.ResponseWriter, r *http.Request, se *session, name string, status int, pb *problem) {
	if !s.easThere() {
		s.noEAS(w, r, se)
		return
	}
	ctx := r.Context()
	d, err := s.domainFor(ctx, se, name)
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	v := domainDevicesView{Domain: d, Fresh: s.fresh(se), CanChange: s.rights(ctx, se, admin.TargetDomain, d.Name).CanSetAll()}
	allowed, err := s.eas.DomainWipe(ctx, s.caller(se), d.Name)
	if err != nil {
		st, p := easProblem(lang(r), err, "domain", d.Name)
		v.ReadError = p
		if status == http.StatusOK {
			status = st
		}
	} else {
		v.Read, v.Allowed = true, allowed
	}
	s.render(w, r, se, status, "domaine-appareils", page{Section: "domaines", Title: lang(r).Tf("ActiveSync devices of %s", d.Name), Problem: pb, Data: v})
}

// setDomainWipe allows or forbids remote wipe for a domain's accounts, under the second
// confirmation, with the setting before and after in the log.
func (s *Server) setDomainWipe(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.easThere() {
		s.noEAS(w, r, se)
		return
	}
	ctx := r.Context()
	d, err := s.domainFor(ctx, se, r.PathValue("domaine"))
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	var want bool
	switch r.PostFormValue("effacement") {
	case "permis":
		want = true
	case "refuse":
	default:
		s.renderDomainDevices(w, r, se, d.Name, http.StatusBadRequest, &problem{"That choice is unknown.", ""})
		return
	}
	back := s.prefix + "/domaines/" + url.PathEscape(d.Name) + "/appareils"
	before, err := s.eas.DomainWipe(ctx, s.caller(se), d.Name)
	if err != nil {
		st, pb := easProblem(lang(r), err, "domain", d.Name)
		s.renderDomainDevices(w, r, se, d.Name, st, pb)
		return
	}
	if before == want {
		s.done(w, r, se, lang(r).T("Nothing to change."), back)
		return
	}
	summary := lang(r).Tf("Allow the remote wipe of the ActiveSync devices of the accounts of %s: an administrator who can open ActiveSync to an account (the “Domain admin” role can) will be able to put its phones back to their factory state.", d.Name)
	if !want {
		summary = lang(r).Tf("No longer allow the remote wipe of the ActiveSync devices of the accounts of %s.", d.Name)
	}
	if !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: back, Fields: []string{"effacement"}}, summary) {
		return
	}
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: "domain.remote_wipe", Detail: "fluid-ng-eas",
		Target: &Target{Type: "domain", ID: d.ID, Name: d.Name}, Before: map[string]any{"effacement_permis": before}})
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	err = s.eas.SetDomainWipe(ctx, s.caller(se), d.Name, want)
	var after map[string]any
	if err == nil {
		after = map[string]any{"effacement_permis": want}
	}
	act.End(err, after)
	if err != nil {
		st, pb := easProblem(lang(r), err, "domain", d.Name)
		s.renderDomainDevices(w, r, se, d.Name, st, pb)
		return
	}
	if want {
		s.done(w, r, se, lang(r).Tf("Remote wipe is allowed for the accounts of %s.", d.Name), back)
		return
	}
	s.done(w, r, se, lang(r).Tf("Remote wipe is no longer allowed for the accounts of %s.", d.Name), back)
}

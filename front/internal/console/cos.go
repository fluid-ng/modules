// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// cosReserved says whether a class is one Zimbra finds by its name: "default" for the accounts and
// domains that name no class, "defaultExternal" for external users. They are neither renamed nor
// deleted.
func cosReserved(name string) bool {
	return strings.EqualFold(name, "default") || strings.EqualFold(name, "defaultExternal")
}

// Reserved says whether the class of the page is one of those.
func (v cosView) Reserved() bool { return v.COS != nil && cosReserved(v.COS.Name) }

// holdersLimit is how many accounts of a class are counted: enough to say how many, or "more than".
const holdersLimit = 100

// cosHeld says, in words, who holds a class, for the refusal of its deletion.
func (s *Server) cosHeld(r *http.Request, h admin.COSHolders) string {
	l := lang(r)
	var parts []string
	switch {
	case h.More:
		parts = append(parts, l.Tf("more than %d accounts or resources", holdersLimit))
	case h.Accounts == 1:
		parts = append(parts, l.T("1 account or resource"))
	case h.Accounts > 1:
		parts = append(parts, l.Tf("%d accounts or resources", h.Accounts))
	}
	if len(h.Domains) > 0 {
		parts = append(parts, l.Tf("the domains %s", strings.Join(h.Domains, ", ")))
	}
	return strings.Join(parts, " "+l.T("and")+" ")
}

// renameCOS gives a class another name. The class keeps its id, so what names it by id is
// untouched; "default" and "defaultExternal" are found by name and are not renamed, nor given.
func (s *Server) renameCOS(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	c, err := s.dir.COS(ctx, r.PathValue("cos"))
	if err != nil {
		s.notFound(w, r, se, "cos", err)
		return
	}
	rg := s.rights(ctx, se, admin.TargetCOS, c.Name)
	name := strings.ToLower(strings.TrimSpace(r.PostFormValue("nom")))
	again := func(status int, pb *problem) {
		s.render(w, r, se, status, "cos", page{Section: "cos", Title: c.Name, Problem: pb, Data: cosView{COS: c, Rights: rg, MCPKind: s.mcpKind(r, se), EWSOffered: s.ewsOffered()}})
	}
	switch {
	case !rg.Can("renameCos"):
		again(http.StatusForbidden, &problem{lang(r).T("Your rights do not allow renaming this class."), ""})
		return
	case cosReserved(c.Name) || cosReserved(name):
		again(http.StatusBadRequest, &problem{lang(r).T("The classes “default” and “defaultExternal” are found by their name: they are neither renamed nor given as a name."), ""})
		return
	case name == "" || strings.ContainsAny(name, " @/") || name == strings.ToLower(c.Name):
		again(http.StatusBadRequest, &problem{lang(r).T("Give another name, with no space, @ or /."), ""})
		return
	}
	act, err := s.begin(r, se, "cos.rename", []string{"RenameCos"}, &Target{Type: "cos", ID: c.ID, Name: c.Name}, admin.Attrs{"name": {c.Name}})
	if err != nil {
		s.auditDown(w, r, se, "cos", err)
		return
	}
	nc, err := s.dir.RenameCOS(ctx, c.ID, name)
	if nc != nil {
		act.End(nil, map[string]any{"name": nc.Name})
	} else {
		act.End(err, nil)
	}
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("Class %s renamed to %s.", c.Name, nc.Name), s.prefix+"/cos/"+url.PathEscape(nc.Name))
}

// deleteCOS deletes a class that nothing holds. The count is the global administrator's own: a
// delegated administrator sees only part of the directory, and a class that is held outside its view
// would read as free, so the gesture is the global administrator's alone. The count is made again,
// in the same request, just before the deletion; what can still change in between is a class given to
// an account at that very moment, which the server then puts back on the default class.
func (s *Server) deleteCOS(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	c, err := s.dir.COS(ctx, r.PathValue("cos"))
	if err != nil {
		s.notFound(w, r, se, "cos", err)
		return
	}
	rg := s.rights(ctx, se, admin.TargetCOS, c.Name)
	lg := lang(r)
	target := s.prefix + "/cos/" + url.PathEscape(c.Name)
	again := func(status int, pb *problem) {
		s.render(w, r, se, status, "cos", page{Section: "cos", Title: c.Name, Problem: pb, Data: cosView{COS: c, Rights: rg, MCPKind: s.mcpKind(r, se), EWSOffered: s.ewsOffered()}})
	}
	switch {
	case !se.who.Global || !rg.Can("deleteCos"):
		again(http.StatusForbidden, &problem{lg.T("Only a global administrator with the right to delete classes can delete one."), ""})
		return
	case cosReserved(c.Name):
		again(http.StatusBadRequest, &problem{lg.T("The classes “default” and “defaultExternal” are never deleted."), ""})
		return
	}
	held := func() (bool, string, bool) {
		h, err := s.dir.COSHolders(ctx, c.ID, holdersLimit)
		if err != nil {
			if status, pb, ok := s.fail(w, r, se, err); ok {
				again(status, pb)
			}
			return false, "", false
		}
		return h.Held(), s.cosHeld(r, h), true
	}
	isHeld, who, ok := held()
	if !ok {
		return
	}
	if isHeld {
		again(http.StatusConflict, &problem{lg.Tf("The class %s is still held by %s. Move them to another class first: the class of an account is changed on its page, the default class of a domain on its page.", c.Name, who), ""})
		return
	}
	summary := lg.Tf("Delete the class of service %s, with no way back. Nothing holds it. The rights granted on it to delegated administrators go with it.", c.Name)
	if !s.reauthenticated(w, r, se, confirmable{Section: "cos", Back: target}, summary) {
		return
	}
	// The count again, as late as it can be.
	if isHeld, who, ok = held(); !ok {
		return
	} else if isHeld {
		again(http.StatusConflict, &problem{lg.Tf("The class %s is held by %s since the confirmation: it is not deleted.", c.Name, who), ""})
		return
	}
	act, err := s.begin(r, se, "cos.delete", []string{"DeleteCos"}, &Target{Type: "cos", ID: c.ID, Name: c.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "cos", err)
		return
	}
	err = s.dir.DeleteCOS(ctx, c.ID)
	act.End(err, nil)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	s.done(w, r, se, lg.Tf("Class %s deleted.", c.Name), s.prefix+"/cos")
}

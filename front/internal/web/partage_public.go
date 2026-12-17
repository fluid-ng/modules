// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// A public access, as Classic's « Public » (ZmShare.TYPE_PUBLIC): read only, without a password,
// at the folder's address. The front offers it for a calendar or a folder of files, and only when
// the account's class of service allows it (zimbraPublicSharingEnabled). It refuses it otherwise,
// whatever the request says; an attribute it cannot read counts as a refusal. Two steps: the dialog
// says first what it opens, subfolders included.

// PublicLink is an address of a public folder, and what it is for. Href is the address the page
// links to: html/template would blank out webcals:, which the front writes itself from an https one.
type PublicLink struct {
	Label, URL string
	Href       template.URL
}

// publicLink keeps an address of the server's, http or https, or its webcals: counterpart.
func publicLink(label, address string) (PublicLink, bool) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "webcals" {
		return PublicLink{}, false
	}
	return PublicLink{label, address, template.URL(address)}, true
}

// publicRefusal says why the folder cannot be made public, or nothing when it can.
func (s *Server) publicRefusal(ctx context.Context, f mail.Folder, access []mail.Access) string {
	l := i18n.From(ctx)
	switch {
	case !mail.PublicView(f.View):
		return l.T("Only a calendar or a folder of files can be made public.")
	case slices.ContainsFunc(access, func(a mail.Access) bool { return a.Type == mail.GranteePublic }):
		return l.T("This folder is already public.")
	}
	if info, err := s.store.Info(ctx); err != nil || !info.PublicSharing {
		return l.T("Public sharing is not allowed for this account.")
	}
	return ""
}

// sharePublic asks, then opens the folder to the public.
func (s *Server) sharePublic(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	f, ok := s.shareRequest(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	access, err := s.store.Access(ctx, f.ID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := ShareView{Folder: f}
	if v.Error = s.publicRefusal(ctx, f, access); v.Error != "" {
		s.renderShare(w, r, v)
		return
	}
	if r.PostFormValue("op") != "oui" {
		v.ConfirmPublic = true
		if v.Below, err = s.inheritors(ctx, f); err != nil {
			s.failure(w, r, err)
			return
		}
		s.renderShare(w, r, v)
		return
	}
	switch err := s.store.SharePublic(ctx, f.ID); {
	case errors.Is(err, mail.ErrRefused):
		v.Error = lang(r).T("The server refuses to make this folder public.")
	case err != nil:
		s.failure(w, r, err)
		return
	default:
		v.Done = lang(r).Tf("“%s” is public.", f.Name)
	}
	s.renderShare(w, r, v)
}

// inheritors are the subfolders that become public with the folder: those below it, but a subfolder
// with its own shares, and what is below it, which keep theirs.
func (s *Server) inheritors(ctx context.Context, f mail.Folder) ([]string, error) {
	read := s.store.Calendars
	if f.View == "document" {
		read = s.store.FoldersFiles
	}
	folders, err := read(ctx)
	if err != nil {
		return nil, err
	}
	given, err := s.store.SharesGiven(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(folders, func(x mail.Folder) bool { return x.ID == f.ID })
	if i < 0 {
		return nil, nil
	}
	var out []string
	blocked := -1 // the depth of a subfolder with its own shares: what is below it is skipped
	for _, d := range folders[i+1:] {
		if d.Share || d.Trash || d.Depth <= folders[i].Depth {
			break
		}
		if blocked >= 0 && d.Depth > blocked {
			continue
		}
		blocked = -1
		if len(given[d.ID]) > 0 {
			blocked = d.Depth
			continue
		}
		out = append(out, d.Name)
	}
	return out, nil
}

// publicLinks are the addresses of a public folder: the folder itself, and for a calendar its
// iCalendar file, its page and, in https, its subscription address (webcals:), as Classic gives
// them (ZmSharePropsDialog).
func (s *Server) publicLinks(ctx context.Context, f mail.Folder) []PublicLink {
	link, err := s.store.PublicLink(ctx, f.ID)
	if err != nil {
		s.log.Warn("public share: folder address", "err", err)
		return nil
	}
	l := i18n.From(ctx)
	wanted := [][2]string{{l.T("Folder address"), link}}
	if f.View == "appointment" {
		wanted = [][2]string{{l.T("iCalendar file"), link + ".ics"}, {l.T("Calendar page"), link + ".html"}}
		if rest, ok := strings.CutPrefix(link, "https:"); ok {
			wanted = append(wanted, [2]string{l.T("Subscription"), "webcals:" + rest})
		}
	}
	var out []PublicLink
	for _, w := range wanted {
		if l, ok := publicLink(w[0], w[1]); ok {
			out = append(out, l)
		}
	}
	return out
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"html"
	"html/template"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Sending a file's link, as Classic's « Envoyer le lien » does (ZmBriefcaseController.
// _sendFileListener): a new message, the file's name as subject, its address at the top of the
// body, before the signature. The address opens only for who may read the folder: unless it is
// shared with the public, Classic says so first (errorPermissionRequired), the panel says it here.

// linkFile fills a new message with a file's link.
func (s *Server) linkFile(ctx context.Context, v *ComposeView, id string) error {
	f, err := s.store.File(ctx, id)
	if err != nil {
		return err
	}
	link, err := s.store.FileLink(ctx, *f)
	if err != nil {
		return err
	}
	v.Subject = f.Name
	if v.Plain {
		v.Text = link + v.Text
	} else {
		a := html.EscapeString(link)
		v.Body = template.HTML(`<div><a href="`+a+`">`+a+`</a></div>`) + v.Body
	}
	// The shares this account gives are of its own folders. A file of a share mounted here is in
	// the owner's folder: what the owner gives is not known, and the share is named as it is here.
	public := false
	if f.Remote == "" {
		given, err := s.store.SharesGiven(ctx)
		if err != nil {
			s.log.Warn("shares, for the link of a file", "err", err)
		}
		public = slices.ContainsFunc(given[f.FolderID], func(a mail.Access) bool { return a.Type == mail.GranteePublic })
	}
	if !public {
		name := i18n.From(ctx).T("this folder")
		in := func(d mail.Folder) bool { return d.ID == f.FolderID }
		if f.Remote != "" {
			in = func(d mail.Folder) bool { return d.Remote == f.Remote } // the share mounted here
		}
		if folders, err := s.store.FoldersFiles(ctx); err == nil {
			if i := slices.IndexFunc(folders, in); i >= 0 {
				name = i18n.From(ctx).Tf("“%s”", strings.TrimSpace(folders[i].Name))
			}
		}
		v.Notice = i18n.From(ctx).Tf("Only the people who may read %s will be able to open this link.", name)
	}
	return nil
}

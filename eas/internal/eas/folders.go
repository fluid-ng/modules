// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"errors"
	"strconv"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// firstUserFolder is the first identifier of a folder created by the user at Zimbra.
const firstUserFolder = 256

func isSystemFolder(id string) bool {
	n, err := strconv.Atoi(id)
	return err != nil || n < firstUserFolder
}

// advance records a change made by the device itself: it already knows the result, and the next
// FolderSync need not tell it again.
func advance(a *Device, write func() error) (string, error) {
	a.Key = nextKey(a.Key)
	a.PrevKey, a.PrevFolders = "", nil
	return a.Key, write()
}

// createFolder answers FolderCreate, for mail only.
func (s *Server) createFolder(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageFolderHierarchy
	status := func(c string) (*wbxml.Element, error) { return wbxml.E(p, "FolderCreate", e(p, "Status", c)), nil }
	a, write, release, err := s.store.Open(rq.owner, rq.device)
	if err != nil {
		return nil, err
	}
	defer release()
	parent, name := text(rq.doc, "ParentId"), text(rq.doc, "DisplayName")
	if text(rq.doc, "SyncKey") != a.Key || a.Folders == nil {
		return status("9")
	}
	if _, ok := a.Folders[parent]; !ok && parent != "0" {
		return status("5")
	}
	kind := text(rq.doc, "Type")
	if name == "" || (kind != strconv.Itoa(typeUser) && kind != strconv.Itoa(typeUserCalendar)) {
		return status("10")
	}
	var id string
	folderType := typeUser
	if kind == strconv.Itoa(typeUserCalendar) {
		id, err = s.src.CreateCalendar(rq.ctx, name)
		folderType, parent = typeUserCalendar, "0" // calendars stay at the root, as FolderSync shows them
	} else {
		id, err = s.src.CreateFolder(rq.ctx, name, parent)
	}
	switch {
	case errors.Is(err, mail.ErrExistsAlready):
		return status("2")
	case errors.Is(err, mail.ErrNameRefused):
		return status("10")
	case err != nil:
		return nil, err
	}
	a.Folders[id] = Folder{ID: id, Parent: parent, Name: name, Type: folderType}
	key, err := advance(a, write)
	if err != nil {
		return nil, err
	}
	return wbxml.E(p, "FolderCreate", e(p, "Status", "1"), e(p, "SyncKey", key), e(p, "ServerId", id)), nil
}

// updateFolder answers FolderUpdate.
func (s *Server) updateFolder(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageFolderHierarchy
	status := func(c string) (*wbxml.Element, error) { return wbxml.E(p, "FolderUpdate", e(p, "Status", c)), nil }
	a, write, release, err := s.store.Open(rq.owner, rq.device)
	if err != nil {
		return nil, err
	}
	defer release()
	id, parent, name := text(rq.doc, "ServerId"), text(rq.doc, "ParentId"), text(rq.doc, "DisplayName")
	if text(rq.doc, "SyncKey") != a.Key || a.Folders == nil {
		return status("9")
	}
	d, ok := a.Folders[id]
	switch {
	case !ok:
		return status("4")
	case isSystemFolder(id):
		return status("2")
	}
	if _, ok := a.Folders[parent]; !ok && parent != "0" {
		return status("5")
	}
	switch err := s.src.UpdateFolder(rq.ctx, id, name, parent); {
	case errors.Is(err, mail.ErrExistsAlready), errors.Is(err, mail.ErrNameRefused):
		return status("10")
	case errors.Is(err, mail.ErrNotFound):
		return status("4")
	case err != nil:
		return nil, err
	}
	d.Name, d.Parent = name, parent
	a.Folders[id] = d
	key, err := advance(a, write)
	if err != nil {
		return nil, err
	}
	return wbxml.E(p, "FolderUpdate", e(p, "Status", "1"), e(p, "SyncKey", key)), nil
}

// deleteFolder answers FolderDelete. The folder goes to the trash: the POC destroys nothing.
func (s *Server) deleteFolder(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageFolderHierarchy
	status := func(c string) (*wbxml.Element, error) { return wbxml.E(p, "FolderDelete", e(p, "Status", c)), nil }
	a, write, release, err := s.store.Open(rq.owner, rq.device)
	if err != nil {
		return nil, err
	}
	defer release()
	id := text(rq.doc, "ServerId")
	if text(rq.doc, "SyncKey") != a.Key || a.Folders == nil {
		return status("9")
	}
	if _, ok := a.Folders[id]; !ok {
		return status("4")
	}
	if isSystemFolder(id) {
		return status("3")
	}
	switch err := s.src.TrashFolder(rq.ctx, id); {
	case errors.Is(err, mail.ErrNotFound):
		return status("4")
	case err != nil:
		return nil, err
	}
	delete(a.Folders, id)
	delete(a.Collections, id)
	key, err := advance(a, write)
	if err != nil {
		return nil, err
	}
	return wbxml.E(p, "FolderDelete", e(p, "Status", "1"), e(p, "SyncKey", key)), nil
}

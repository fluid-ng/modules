// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// cookieFront keeps, for the session, the front's own settings of the account (mail.FrontPrefs),
// as cookieOrder keeps the order: read once from the account (box), dropped when one of them is
// written, so that the next page reads them again. The account holds them; this is only so that
// opening a mail does not cost a call more. Eight parts: « 1 » or « 0 », the quick reply offered or
// not; its place; « e » or « a », the main button Envoyer or Envoyer et archiver; the folder to
// archive into, empty for Archives; « 1 » or « 0 », the small calendar in Courrier; the accent
// color, empty for blue; « 1 » or « 0 », the shortcuts of a single key working or not; the folders folded in its column, by identifier, joined by dots (a share's
// has dashes: the last part is the rest). A copy of an earlier form is no copy: the account is read
// again. Folded folders too many for a cookie are not copied: each page then reads the account.
const cookieFront = "front_reglages"

var archiveKept = regexp.MustCompile(`^[0-9]{0,10}$`)

// frontKept reads the session's copy, and whether there is one; an unreadable one is none.
func frontKept(r *http.Request) (mail.FrontPrefs, bool) {
	c, err := r.Cookie(cookieFront)
	if err != nil {
		return mail.FrontPrefs{}, false
	}
	p := strings.SplitN(c.Value, "-", 8)
	if len(p) != 8 || (p[0] != "0" && p[0] != "1") || !mail.QuickPlaceKnown(p[1]) || (p[2] != "e" && p[2] != "a") || !archiveKept.MatchString(p[3]) ||
		(p[4] != "0" && p[4] != "1") || !mail.ColorKnown(p[5]) || (p[6] != "0" && p[6] != "1") {
		return mail.FrontPrefs{}, false
	}
	var folded []string
	if p[7] != "" {
		folded = strings.Split(p[7], ".")
		if len(folded) > mail.MaxFolded || slices.ContainsFunc(folded, func(id string) bool { return !mail.FolderIDKnown(id) }) {
			return mail.FrontPrefs{}, false
		}
	}
	return mail.FrontPrefs{QuickOff: p[0] == "0", QuickPlace: p[1], SendArchive: p[2] == "a", ArchiveFolder: p[3], MiniCalendar: p[4] == "1", Color: p[5], NoKeys: p[6] == "0", Folded: folded}, true
}

// maxFoldedKept bounds the folded folders a copy carries, so that the cookie stays well under the
// browsers' 4 KB.
const maxFoldedKept = 1500

// keepFront writes it, for the session.
func (s *Server) keepFront(w http.ResponseWriter, r *http.Request, p mail.FrontPrefs) {
	s.tellKeys(w, r, p.NoKeys) // whatever the session's copy comes to: front.js reads this one, and the account says it
	on, button := map[bool]string{true: "0", false: "1"}[p.QuickOff], map[bool]string{true: "a", false: "e"}[p.SendArchive]
	mini, folded := map[bool]string{true: "1", false: "0"}[p.MiniCalendar], strings.Join(p.Folded, ".")
	keys := map[bool]string{true: "0", false: "1"}[p.NoKeys]
	if len(folded) > maxFoldedKept {
		s.dropFront(w, r)
		return
	}
	s.setCookie(w, r, cookieFront, strings.Join([]string{on, p.QuickPlace, button, p.ArchiveFolder, mini, p.Color, keys, folded}, "-"), 0)
}

// cookieKeys tells front.js, which reads it, that the account turned the shortcuts of a single key off (WCAG 2.1.4). It is the
// only cookie of the front that script reads: it holds « off », or is not there. It is set when the settings are read from the
// account (keepFront) and when the choice is written, and it ends with the session.
const cookieKeys = "front_touches"

func (s *Server) tellKeys(w http.ResponseWriter, r *http.Request, off bool) {
	c := &http.Cookie{Name: cookieKeys, Path: s.prefix + "/", Secure: onHTTPS(r), SameSite: http.SameSiteLaxMode}
	if off {
		c.Value = "off"
	} else {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// dropFront forgets it: the next page reads the account again.
func (s *Server) dropFront(w http.ResponseWriter, r *http.Request) {
	s.setCookie(w, r, cookieFront, "", -1)
}

// archiveTargets are the folders « Archiver » may file into: the account's own mail folders, outside
// the trash and Indésirables; neither a share, nor a label, nor a view, nor a system folder.
func archiveTargets(l []mail.Folder) []mail.Folder {
	var out []mail.Folder
	for _, f := range l {
		if _, err := strconv.Atoi(f.ID); err == nil && (f.Icon == "folder" || f.Icon == "archive") && !f.Share && !f.Link && !f.Trash && !f.IsTag && f.View == "" {
			out = append(out, f)
		}
	}
	return out
}

type frontKey struct{}

// frontReadKey marks a request whose settings were read from the account, the session having no
// copy: the mail's page keeps one.
type frontReadKey struct{}

// withFront gives the request the account's settings, the archive folder to the store too.
func withFront(ctx context.Context, p mail.FrontPrefs) context.Context {
	return mail.WithArchiveFolder(context.WithValue(ctx, frontKey{}, p), p.ArchiveFolder)
}

func frontOf(ctx context.Context) mail.FrontPrefs {
	p, _ := ctx.Value(frontKey{}).(mail.FrontPrefs)
	return p
}

// QuickAbove says whether the quick reply comes above the open conversation's messages: chosen, or
// by default when the most recent is on top. Turned off, nowhere.
func (v View) QuickAbove() bool {
	return !v.Front.QuickOff && (v.Front.QuickPlace == mail.QuickAbove || v.Front.QuickPlace == mail.QuickByOrder && v.NewestFirst)
}

// QuickArchive says whether the quick reply offers « Envoyer et archiver »: the message it answers is
// the account's own; a share's is never filed into the account's archives.
func (v View) QuickArchive() bool {
	return v.Current != nil && v.Current.Last() != nil && !remote(v.Current.Last().ID)
}

// QuickBelow says whether it comes below them.
func (v View) QuickBelow() bool {
	return !v.Front.QuickOff && (v.Front.QuickPlace == mail.QuickBelow || v.Front.QuickPlace == mail.QuickByOrder && !v.NewestFirst)
}

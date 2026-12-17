// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Réglages › Importer/Exporter: the account's archive, as Classic's preferences make and read it
// (ZmExportView, ZmImportView). An export flows from the server to the browser, an import from the
// browser to the server: the front keeps neither, and bounds the import itself, the server having no
// limit on this path.

// defaultImportMax: what an archive may weigh unless the command line says otherwise (-import-max).
const defaultImportMax = 2 << 30

// LimitImport sets the largest archive an import takes, in bytes.
func (s *Server) LimitImport(n int64) error {
	if n <= 0 {
		return errors.New("the largest size of an import must be positive")
	}
	s.importMax = n
	return nil
}

// archiveKindLabels: Classic's checkboxes, by application.
var archiveKindLabels = map[string]string{"message,conversation": i18n.Mark("Mail"), "contact": i18n.Mark("Contacts"), "appointment": i18n.Mark("Calendar"),
	"task": i18n.Mark("Tasks"), "document": i18n.Mark("Files")}

// ArchiveChoice is an option of the section's lists and checkboxes.
type ArchiveChoice struct {
	Value, Label string
	Checked      bool
}

// ArchiveView is the section: both forms, the export as it was typed after a refusal.
type ArchiveView struct {
	Rights          mail.ArchiveRights
	Folders         []ArchiveChoice // the whole account first; the export's choice is checked
	Kinds           []ArchiveChoice // the export's data types
	ImportKinds     []ArchiveChoice // the import's, all checked
	From, To, Query string
	WithoutMeta     bool
	Advanced        bool // the export's advanced settings open
	ImportMax       string
	ImportMaxBytes  int64
}

func (s *Server) archiveView(ctx context.Context) (*ArchiveView, []mail.Folder, error) {
	rights, err := s.store.ArchiveRights(ctx)
	if err != nil {
		return nil, nil, err
	}
	folders, err := s.store.ArchiveFolders(ctx)
	if err != nil {
		return nil, nil, err
	}
	v := &ArchiveView{Rights: rights, Advanced: rights.MaxDays > 0, ImportMax: inGo(i18n.From(ctx), s.importMax), ImportMaxBytes: s.importMax,
		Folders: []ArchiveChoice{{Value: "", Label: i18n.From(ctx).T("Whole account"), Checked: true}}}
	for _, f := range folders {
		v.Folders = append(v.Folders, ArchiveChoice{Value: f.ID, Label: f.Name})
	}
	for _, k := range mail.ArchiveKinds {
		v.Kinds = append(v.Kinds, ArchiveChoice{Value: k, Label: i18n.From(ctx).T(archiveKindLabels[k]), Checked: true})
		v.ImportKinds = append(v.ImportKinds, ArchiveChoice{Value: k, Label: i18n.From(ctx).T(archiveKindLabels[k]), Checked: true})
	}
	return v, folders, nil
}

// archiveTypes reads the checked types: all of them is none, as Classic sends it, so that the server
// also takes the folders and tags; none is refused.
func archiveTypes(checked []string) ([]string, bool) {
	var out []string
	for _, k := range mail.ArchiveKinds {
		if slices.Contains(checked, k) {
			out = append(out, k)
		}
	}
	switch len(out) {
	case 0:
		return nil, false
	case len(mail.ArchiveKinds):
		return nil, true
	}
	return out, true
}

// keepExport puts what was typed back in the form.
func (v *ArchiveView) keepExport(q url.Values) {
	for i := range v.Folders {
		v.Folders[i].Checked = v.Folders[i].Value == q.Get("dossier")
	}
	for i := range v.Kinds {
		v.Kinds[i].Checked = slices.Contains(q["types"], v.Kinds[i].Value)
	}
	v.From, v.To, v.Query, v.WithoutMeta = q.Get("du"), q.Get("au"), q.Get("requete"), q.Get("sans-meta") == "1"
	v.Advanced = true
}

// exportOfForm reads the export form; a refusal says why, in the form's words. The days are the
// account's: the period ends the day after the last one, as Classic sends it.
func exportOfForm(l *i18n.Lang, q url.Values, rights mail.ArchiveRights, folders []mail.Folder, loc *time.Location) (mail.ArchiveExport, string) {
	e := mail.ArchiveExport{Folder: q.Get("dossier"), Query: strings.TrimSpace(q.Get("requete")), WithoutMeta: q.Get("sans-meta") == "1"}
	if len(e.Query) > maxQuery {
		return e, l.Tf("The search is over %d characters: shorten it.", maxQuery)
	}
	if e.Folder != "" && !slices.ContainsFunc(folders, func(f mail.Folder) bool { return f.ID == e.Folder }) {
		return e, l.T("This folder no longer exists: choose another.")
	}
	var ok bool
	if e.Types, ok = archiveTypes(q["types"]); !ok {
		return e, l.T("Tick at least one type of data.")
	}
	if len(e.Query) > 1000 {
		return e, l.T("This search is too long.")
	}
	day := func(name string) (time.Time, bool) {
		v := strings.TrimSpace(q.Get(name))
		if v == "" {
			return time.Time{}, true
		}
		t, err := time.ParseInLocation("2006-01-02", v, loc)
		return t, err == nil
	}
	if e.From, ok = day("du"); !ok {
		return e, l.T("Give the first day in the format dd/mm/yyyy.")
	}
	last, ok := day("au")
	if !ok {
		return e, l.T("Give the last day in the format dd/mm/yyyy.")
	}
	if !last.IsZero() {
		e.To = last.AddDate(0, 0, 1)
	}
	if !e.From.IsZero() && !e.To.IsZero() && !e.To.After(e.From) {
		return e, l.T("The last day comes before the first.")
	}
	// The server's own rule (ArchiveFormatter): both days, and no longer than the limit.
	if n := rights.MaxDays; n > 0 && (e.From.IsZero() || e.To.IsZero() || e.To.Sub(e.From) > time.Duration(n)*24*time.Hour) {
		return e, l.Tf("Your class of service limits an export to %d days: give a period, from the first to the last day.", n)
	}
	return e, ""
}

// exportArchive sends the archive as the server writes it.
func (s *Server) exportArchive(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	v, folders, err := s.archiveView(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	refuse := func(problem string) {
		s.refuseSetting(w, r, "archive", problem, func(sv *SettingsView) {
			if sv.Archive != nil {
				sv.Archive.keepExport(q)
			}
		})
	}
	if !v.Rights.Export {
		refuse(lang(r).T("Your class of service does not allow exporting the account."))
		return
	}
	loc := s.store.Timezone(ctx)
	e, problem := exportOfForm(lang(r), q, v.Rights, folders, loc)
	if problem != "" {
		refuse(problem)
		return
	}
	blob, err := s.store.ExportArchive(ctx, e)
	if errors.Is(err, mail.ErrNothingToExport) {
		refuse(lang(r).T("Nothing to export with these choices."))
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	defer blob.Body.Close()
	name := "compte"
	if i := slices.IndexFunc(folders, func(f mail.Folder) bool { return f.ID == e.Folder }); i >= 0 {
		name = cmp.Or(folders[i].Short, folders[i].Name)
	}
	h := w.Header()
	h.Set("Content-Type", "application/x-compressed-tar")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": mail.NameFile(name + "-" + s.now().In(loc).Format("2006-01-02") + ".tgz")}))
	h.Set("X-Content-Type-Options", "nosniff")
	if _, err := io.Copy(w, blob.Body); err != nil && !errors.Is(err, context.Canceled) {
		// The headers are gone: the browser keeps a truncated file, which its download list shows.
		s.log.Warn("account export interrupted", "err", err)
	}
}

// importAnswer is what the import script shows. Stopped: the import did not reach the archive's end.
type importAnswer struct {
	Message  string   `json:"message"`
	Warnings []string `json:"avertissements"`
	Stopped  bool     `json:"interrompu"`
}

// maxWarningsShown: beyond, the rest is counted.
const maxWarningsShown = 50

// importWarningText says a warning in French, from its code, as Classic does from ZMsg.
func importWarningText(l *i18n.Lang, a mail.ImportWarning) string {
	text := map[string]string{
		"formatter.INVALID_TYPE":         i18n.Mark("this folder does not take this type of item"),
		"formatter.MISMATCHED_META":      i18n.Mark("the item does not match its description in the archive"),
		"formatter.MISMATCHED_SIZE":      i18n.Mark("the item is not the size the archive states"),
		"formatter.MISMATCHED_TYPE":      i18n.Mark("an item of another type already has this name"),
		"formatter.MISSING_BLOB":         i18n.Mark("the content of the item is missing from the archive"),
		"formatter.MISSING_META":         i18n.Mark("the description of the item is missing from the archive"),
		"formatter.MISSING_VCARD_FIELDS": i18n.Mark("no readable contact card"),
		mail.CodeQuota:                   i18n.Mark("the account has reached its quota"),
	}[a.Code]
	if text != "" {
		text = l.T(text)
	}
	if text == "" {
		text = cmp.Or(a.Message, a.Code)
	}
	if a.Path == "" {
		return text
	}
	return l.Tf("%s: %s", a.Path, text)
}

func answerOfImport(l *i18n.Lang, warnings []mail.ImportWarning) importAnswer {
	a := importAnswer{Message: l.T("Import finished."), Warnings: []string{}}
	switch n := len(warnings); {
	case n == 1:
		a.Message = l.T("Import finished, with one warning:")
	case n > 1:
		a.Message = l.Tf("Import finished, with %d warnings:", n)
	}
	if slices.ContainsFunc(warnings, func(w mail.ImportWarning) bool { return w.Code == mail.CodeQuota }) {
		a.Message, a.Stopped = l.T("Import stopped: the account has reached its quota. What comes before in the archive was imported."), true
	}
	for i, w := range warnings {
		if i == maxWarningsShown {
			a.Warnings = append(a.Warnings, l.Tf("… and %d others, in the server's journal.", len(warnings)-i))
			break
		}
		a.Warnings = append(a.Warnings, importWarningText(l, w))
	}
	return a
}

// importArchive passes the archive on to the server as the browser sends it: the request's own body,
// whose length is known before the first byte. A form would be read whole before the CSRF check.
func (s *Server) importArchive(w http.ResponseWriter, r *http.Request) {
	refuse := func(code int, message string) { http.Error(w, message, code) }
	// Every answer is text for the script, which shows it: never the login page, which it would
	// take for a success.
	failed := func(err error) {
		switch {
		case errors.Is(err, mail.ErrSession):
			refuse(http.StatusUnauthorized, lang(r).T("Your session has expired: sign in again, then try again."))
		case errors.Is(err, mail.ErrNotFound):
			refuse(http.StatusUnprocessableEntity, lang(r).T("This folder no longer exists: reload the page."))
		case errors.Is(err, context.Canceled):
		default:
			s.log.Warn("account import", "err", err)
			refuse(http.StatusBadGateway, lang(r).T("The mail server could not import the archive. Part of it may have been: check the account before trying again."))
		}
	}
	if !verifyCSRF(r) {
		refuse(http.StatusForbidden, lang(r).T("CSRF token missing or invalid"))
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); strings.HasPrefix(kind, "multipart/") || kind == "application/x-www-form-urlencoded" {
		refuse(http.StatusUnsupportedMediaType, lang(r).T("Import goes through Settings > Import/Export, with JavaScript."))
		return
	}
	switch {
	case r.ContentLength <= 0:
		refuse(http.StatusLengthRequired, lang(r).T("The size of the archive must be known before it is sent."))
		return
	case r.ContentLength > s.importMax:
		refuse(http.StatusRequestEntityTooLarge, lang(r).Tf("This archive is over %s, the limit of this server.", inGo(lang(r), s.importMax)))
		return
	}
	rights, err := s.store.ArchiveRights(ctx)
	if err != nil {
		failed(err)
		return
	}
	if !rights.Import {
		refuse(http.StatusForbidden, lang(r).T("Your class of service does not allow importing."))
		return
	}
	folders, err := s.store.ArchiveFolders(ctx)
	if err != nil {
		failed(err)
		return
	}
	i := mail.ArchiveImport{Folder: q.Get("dossier"), Duplicates: mail.Duplicates(q.Get("doublons")), Size: r.ContentLength}
	var ok bool
	switch {
	case i.Folder != "" && !slices.ContainsFunc(folders, func(f mail.Folder) bool { return f.ID == i.Folder }):
		refuse(http.StatusUnprocessableEntity, lang(r).T("This folder no longer exists: reload the page."))
		return
	case !slices.Contains([]mail.Duplicates{mail.DuplicatesIgnore, mail.DuplicatesModify, mail.DuplicatesReplace, mail.DuplicatesReset}, i.Duplicates):
		refuse(http.StatusUnprocessableEntity, lang(r).T("Choose what to do with the items already there."))
		return
	case i.Duplicates == mail.DuplicatesReset && q.Get("confirmer") != "1":
		refuse(http.StatusUnprocessableEntity, lang(r).T("Tick the box that confirms the reset: it deletes the content of the destination before the import."))
		return
	}
	if i.Types, ok = archiveTypes(q["types"]); !ok {
		refuse(http.StatusUnprocessableEntity, lang(r).T("Tick at least one type of data."))
		return
	}
	// The first bytes are gzip's, or this is no archive: said before the server is bothered, and
	// before a reset empties anything.
	body := bufio.NewReader(http.MaxBytesReader(w, r.Body, s.importMax))
	if magic, err := body.Peek(2); err != nil || magic[0] != 0x1f || magic[1] != 0x8b {
		refuse(http.StatusUnprocessableEntity, lang(r).T("This file is not a .tgz archive."))
		return
	}
	warnings, err := s.store.ImportArchive(ctx, i, body)
	if errors.Is(err, mail.ErrUnreadable) {
		refuse(http.StatusUnprocessableEntity, lang(r).T("The server could not read this archive: it is not in Zimbra's format, or it is damaged."))
		return
	}
	if err != nil {
		failed(err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(answerOfImport(lang(r), warnings))
}

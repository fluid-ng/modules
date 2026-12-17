// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The account's archive goes through the REST service, as Classic's does
// (ZmImportExportController._doExport and _doImport, the server's ArchiveFormatter): there is no
// SOAP request for it. The token travels in the cookie, as for downloads; the front checks its
// own CSRF token on the form that starts it.

// ArchiveRights reads the class of service (GetInfo, attrs). Unset, a feature is on: that is the
// server's default (zimbra-attrs.xml), and Classic's.
func (s *Store) ArchiveRights(ctx context.Context) (mail.ArchiveRights, error) {
	var rep struct {
		Attrs struct {
			Attrs struct {
				Export  string `json:"zimbraFeatureExportFolderEnabled"`
				Import  string `json:"zimbraFeatureImportFolderEnabled"`
				MaxDays whole  `json:"zimbraExportMaxDays"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "attrs"}, &rep); err != nil {
		return mail.ArchiveRights{}, err
	}
	a := rep.Attrs.Attrs
	return mail.ArchiveRights{Export: !strings.EqualFold(a.Export, "FALSE"), Import: !strings.EqualFold(a.Import, "FALSE"),
		MaxDays: int(max(a.MaxDays, 0))}, nil
}

// archiveNames: the server's system folders, by their identifier, with the name the front gives
// each (a key, translated for the reader).
var archiveNames = map[string]string{idInbox: i18n.Mark("Inbox"), idSpam: i18n.Mark("Junk"), idSent: i18n.Mark("Sent"), idDrafts: i18n.Mark("Drafts"),
	mail.AddressBookContacts: i18n.Mark("Contacts"), idEmailed: i18n.Mark("Emitted Contacts"), mail.PrimaryCalendar: i18n.Mark("Calendar"), mail.TaskList: i18n.Mark("Tasks"), mail.FolderFiles: i18n.Mark("Files")}

// ArchiveFolders walks the whole tree (GetFolder, without a view): the folders of every kind, each
// level sorted by name. Shares are links, not folders, and stay out; so does the trash, which
// Classic's folder chooser leaves out too.
func (s *Store) ArchiveFolders(ctx context.Context) ([]mail.Folder, error) {
	var rep struct {
		Folder []folderZ `json:"folder"`
	}
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail}, &rep); err != nil {
		return nil, err
	}
	if len(rep.Folder) == 0 {
		return nil, fmt.Errorf("zimbra: GetFolderResponse without a root")
	}
	var out []mail.Folder
	var walk func(d *folderZ, label, path string, depth int)
	walk = func(d *folderZ, label, path string, depth int) {
		children := append([]folderZ(nil), d.Folder...)
		sort.SliceStable(children, func(i, j int) bool { return mail.Fold(children[i].Name) < mail.Fold(children[j].Name) })
		for i := range children {
			e := &children[i]
			if e.ID == idTrash {
				continue
			}
			name := e.Name
			if n, ok := archiveNames[e.ID]; ok && depth == 0 {
				name = i18n.From(ctx).T(n)
			}
			out = append(out, mail.Folder{ID: e.ID, Name: label + name, Short: name, Path: path + "/" + e.Name, Depth: depth, View: e.View})
			walk(e, label+name+" / ", path+"/"+e.Name, depth+1)
		}
	}
	walk(&rep.Folder[0], "", "", 0)
	return out, nil
}

// ExportArchive asks for the archive as Classic does, with its parameters: the folder by its
// identifier, which saves escaping its path. Without a callback the server answers by its status:
// 204 when nothing matches, and the archive flows as it writes it.
func (s *Store) ExportArchive(ctx context.Context, e mail.ArchiveExport) (*mail.AttachmentBlob, error) {
	q := url.Values{"auth": {"co"}, "fmt": {"tgz"}}
	if e.Folder != "" {
		q.Set("id", e.Folder)
	}
	if len(e.Types) > 0 {
		q.Set("types", strings.Join(e.Types, ","))
	}
	if !e.From.IsZero() {
		q.Set("start", strconv.FormatInt(e.From.UnixMilli(), 10))
	}
	if !e.To.IsZero() {
		q.Set("end", strconv.FormatInt(e.To.UnixMilli(), 10))
	}
	if e.Query != "" {
		q.Set("query", e.Query)
	}
	if e.WithoutMeta {
		q.Set("meta", "0")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.c.Base+"/service/home/~/?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.AddCookie(&http.Cookie{Name: "ZM_AUTH_TOKEN", Value: mail.Token(ctx)})
	res, err := httpsec.Do(s.c.Stream, req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		switch res.StatusCode {
		case http.StatusNoContent:
			return nil, mail.ErrNothingToExport
		case http.StatusUnauthorized, http.StatusForbidden:
			return nil, mail.ErrSession
		case http.StatusNotFound:
			return nil, mail.ErrNotFound
		}
		return nil, fmt.Errorf("zimbra: export: HTTP %d", res.StatusCode)
	}
	name := "compte.tgz"
	if _, p, err := mime.ParseMediaType(res.Header.Get("Content-Disposition")); err == nil && p["filename"] != "" {
		name = p["filename"]
	}
	return &mail.AttachmentBlob{Name: mail.NameFile(name), Type: res.Header.Get("Content-Type"), Body: res.Body}, nil
}

// importCallback names the function of the server's answer: with one, the server reports what it
// did not take; without, it keeps that for its log.
const importCallback = "ngImport"

// ImportArchive sends the archive as the request's own body, which the server reads as it arrives
// (UserServletContext.getRequestInputStream): the front passes it on without keeping it. Classic
// sends a form; the server takes both. The server sets no size limit on this path: the front does.
func (s *Store) ImportArchive(ctx context.Context, i mail.ArchiveImport, archive io.Reader) ([]mail.ImportWarning, error) {
	q := url.Values{"auth": {"co"}, "fmt": {"tgz"}, "callback": {importCallback}, "charset": {"UTF-8"}}
	if i.Folder != "" {
		q.Set("id", i.Folder)
	}
	if len(i.Types) > 0 {
		q.Set("types", strings.Join(i.Types, ","))
	}
	// « Ignorer » is no value for the server, which then skips what it has: Classic leaves it out.
	if i.Duplicates != mail.DuplicatesIgnore {
		q.Set("resolve", string(i.Duplicates))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.c.Base+"/service/home/~/?"+q.Encode(), archive)
	if err != nil {
		return nil, err
	}
	if i.Size > 0 {
		req.ContentLength = i.Size
	}
	req.Header.Set("Content-Type", "application/x-compressed-tar")
	req.Header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "archive.tgz"}))
	req.AddCookie(&http.Cookie{Name: "ZM_AUTH_TOKEN", Value: mail.Token(ctx)})
	res, err := httpsec.Do(s.c.Stream, req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, mail.ErrSession
	case http.StatusNotFound:
		return nil, mail.ErrNotFound
	default:
		return nil, fmt.Errorf("zimbra: import: HTTP %d", res.StatusCode)
	}
	text, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return importReport(string(text))
}

// importReport reads the server's answer (Formatter.updateClient): a page whose script calls
// ngImport('success'), ngImport('warn', fault…) or ngImport('fail', fault…), each fault as a
// SOAP fault in JSON. With 'fail', the first one is what stopped the import.
func importReport(text string) ([]mail.ImportWarning, error) {
	call := importCallback + "('"
	at := strings.Index(text, call)
	if at < 0 {
		return nil, fmt.Errorf("zimbra: import: unreadable response: %.120s", text)
	}
	rest := text[at+len(call):]
	end := strings.IndexByte(rest, '\'')
	if end < 0 {
		return nil, fmt.Errorf("zimbra: import: truncated response")
	}
	result, rest := rest[:end], rest[end+1:]
	var faults []Fault
	for {
		rest = strings.TrimLeft(rest, ", \t\r\n")
		if !strings.HasPrefix(rest, "{") {
			break
		}
		d := json.NewDecoder(strings.NewReader(rest))
		var f struct {
			Reason struct{ Text string }
			Detail struct {
				Error struct {
					Code string
					A    []struct {
						N       string `json:"n"`
						Content string `json:"_content"`
					} `json:"a"`
				}
			}
		}
		if err := d.Decode(&f); err != nil {
			return nil, fmt.Errorf("zimbra: import: unreadable warning: %w", err)
		}
		rest = rest[d.InputOffset():]
		args := map[string]string{}
		for _, a := range f.Detail.Error.A {
			args[a.N] = a.Content
		}
		faults = append(faults, Fault{Code: f.Detail.Error.Code, Reason: f.Reason.Text, Args: args})
	}
	var warnings []mail.ImportWarning
	for _, f := range faults {
		warnings = append(warnings, mail.ImportWarning{Code: f.Code, Path: cmp.Or(f.Args["path"], f.Args["filename"]), Message: f.Reason})
	}
	switch result {
	case "success", "warn":
		return warnings, nil
	case "fail":
		if len(faults) == 0 {
			return nil, fmt.Errorf("zimbra: import refused")
		}
		switch f := faults[0]; {
		case f.Code == mail.CodeQuota:
			// What came before the quota is in the account: said as a stop, not a failure.
			return warnings, nil
		case f.Code == "formatter.INVALID_FORMAT":
			return nil, mail.ErrUnreadable
		case codesSession[f.Code]:
			return nil, mail.ErrSession
		default:
			return nil, &f
		}
	}
	return nil, fmt.Errorf("zimbra: import: unknown result %q", result)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// exportable says whether an address book can be downloaded: reading suffices, except for the
// directory and the trash (ContactsView.Exportable).
func exportable(id string) bool {
	return id != mail.AddressBookDirectory && id != mail.AddressBookTrash
}

// addressBookOf finds an address book by its identifier.
func (s *Server) addressBookOf(ctx context.Context, id string) (mail.Folder, error) {
	l, err := s.store.AddressBooks(ctx)
	if err != nil {
		return mail.Folder{}, err
	}
	for _, f := range l {
		if f.ID == id && exportable(f.ID) && !f.Trash {
			return f, nil
		}
	}
	return mail.Folder{}, mail.ErrNotFound
}

// formatsCSV are the server's CSV formats in Classic's order.
func (s *Server) formatsCSV(ctx context.Context) ([]string, error) {
	l, err := s.store.FormatsCSV(ctx)
	mail.SortCSV(l)
	return l, err
}

// paletteExport offers an address book's formats: vCard, then the server's CSV ones, as
// Classic's Préférences › Importer/Exporter lists them.
func (s *Server) paletteExport(w http.ResponseWriter, r *http.Request, q string) {
	f, err := s.addressBookOf(r.Context(), r.URL.Query().Get("dossier"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	base := s.prefix + "/contacts/c/" + url.PathEscape(f.ID)
	v := PaletteView{Query: q, TitleSection: lang(r).Tf("Export %s", cmp.Or(f.Short, f.Name))}
	choices := []Result{{Title: []Segment{{Text: "vCard (.vcf)"}}, Detail: lang(r).T("For a phone, Thunderbird or another Zimbra"), Icon: "down", Link: base + "/export.vcf"}}
	formats, err := s.formatsCSV(r.Context())
	if err != nil {
		s.log.Warn("CSV formats", "err", err) // vCard remains
	}
	for _, c := range formats {
		choices = append(choices, Result{Title: []Segment{{Text: lang(r).Tf("CSV: %s", mail.LabelCSV(lang(r), c))}}, Icon: "down", Link: base + "/export.csv?format=" + url.QueryEscape(c)})
	}
	for _, a := range choices {
		if q == "" || strings.Contains(mail.Fold(a.Title[0].Text), mail.Fold(q)) {
			a.Title = highlight(a.Title[0].Text, q)
			v.Choice = append(v.Choice, a)
		}
	}
	s.render(w, r, "palette", v)
}

// exportAddressBookCSV downloads an address book in one of the server's CSV formats, under its
// name. A format the server does not offer is refused, as Classic only offers those.
func (s *Server) exportAddressBookCSV(w http.ResponseWriter, r *http.Request) {
	f, err := s.addressBookOf(r.Context(), r.PathValue("carnet"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	format := cmp.Or(r.URL.Query().Get("format"), mail.CSVZimbra)
	formats, err := s.formatsCSV(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !slices.Contains(formats, format) {
		http.Error(w, lang(r).T("The server does not offer this format."), http.StatusBadRequest)
		return
	}
	p, err := s.store.ExportAddressBookCSV(r.Context(), f.ID, format)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	defer p.Body.Close()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": mail.NameFile(f.Name) + ".csv"}))
	_, _ = io.Copy(w, p.Body)
}

// isCSV says whether an uploaded file is meant as CSV: its extension, or the type the browser
// gives it (Windows says Excel's for a .csv).
func isCSV(name, typeMIME string) bool {
	t, _, _ := mime.ParseMediaType(typeMIME)
	return strings.EqualFold(path.Ext(name), ".csv") || t == "text/csv" || t == "text/comma-separated-values" || t == "application/vnd.ms-excel"
}

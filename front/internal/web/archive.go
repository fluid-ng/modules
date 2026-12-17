// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"archive/zip"
	"cmp"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// attachmentsArchive serves all of a message's attachments in one zip archive, as Classic's
// « Tout télécharger » does (ZmMailMsgView._addAllAttachmentsLinks, which has the server zip
// them). The front writes it itself, from the parts it serves one by one: the same in the demo
// and on Zimbra. The list comes from the message, never from the address.
func (s *Server) attachmentsArchive(w http.ResponseWriter, r *http.Request) {
	ctx, msg := r.Context(), r.PathValue("msg")
	m, err := s.store.Message(ctx, msg)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if len(m.Attachments) == 0 {
		s.failure(w, r, mail.ErrNotFound)
		return
	}
	// The first part is read before anything is written: a failure is still a page.
	first, err := s.store.AttachmentBlob(ctx, msg, m.Attachments[0].Part)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": archiveName(m.Subject, "pieces-jointes")}))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	z := zip.NewWriter(w)
	taken := map[string]bool{}
	for i, a := range m.Attachments {
		p := first
		if i > 0 {
			if p, err = s.store.AttachmentBlob(ctx, msg, a.Part); err != nil {
				s.abortArchive(err)
			}
		}
		// Named as one downloaded alone.
		err = func() error {
			defer p.Body.Close()
			f, err := z.CreateHeader(&zip.FileHeader{Name: freeName(taken, zipName(p.Name)), Method: zip.Deflate, Modified: m.Date})
			if err == nil {
				_, err = io.Copy(f, p.Body)
			}
			return err
		}()
		if err != nil {
			s.abortArchive(err)
		}
	}
	if err := z.Close(); err != nil {
		s.log.Info("attachments archive", "err", err)
	}
}

// maxArchiveFiles bounds the files of one archive: the list comes from the address.
const maxArchiveFiles = 200

// filesArchive serves several files in one zip archive, as Classic's download of a selection in
// the briefcase (ZmBriefcaseController.downloadFile, which has the server zip them). The front
// writes it itself, as for a message's attachments. The list comes from the address: bounded, and
// each file read with the account's rights, every record before a byte is written.
func (s *Server) filesArchive(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var ids []string
	for _, id := range r.URL.Query()["f"] {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > maxArchiveFiles {
		http.Error(w, lang(r).Tf("Tick from 1 to %d files.", maxArchiveFiles), http.StatusBadRequest)
		return
	}
	files := make([]*mail.File, len(ids))
	for i, id := range ids {
		f, err := s.store.File(ctx, id)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		files[i] = f
	}
	name := "fichiers"
	if tree, err := s.store.FoldersFiles(ctx); err == nil {
		if i := slices.IndexFunc(tree, func(f mail.Folder) bool { return f.ID == r.PathValue("dossier") }); i >= 0 {
			name = tree[i].Name
		}
	}
	// The first file is opened before anything is written: a failure is still a page.
	first, err := s.store.ReadFile(ctx, files[0].ID, 0)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": archiveName(name, "fichiers")}))
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	z := zip.NewWriter(w)
	taken := map[string]bool{}
	for i, f := range files {
		p := first
		if i > 0 {
			if p, err = s.store.ReadFile(ctx, f.ID, 0); err != nil {
				s.abortArchive(err)
			}
		}
		err = func() error {
			defer p.Body.Close()
			out, err := z.CreateHeader(&zip.FileHeader{Name: freeName(taken, zipName(f.Name)), Method: zip.Deflate, Modified: f.Modified})
			if err == nil {
				_, err = io.Copy(out, p.Body)
			}
			return err
		}()
		if err != nil {
			s.abortArchive(err)
		}
	}
	if err := z.Close(); err != nil {
		s.log.Info("files archive", "err", err)
	}
}

// abortArchive cuts the answer short: half sent, an archive cannot become an error page, and a
// download that fails is better than a truncated archive that looks whole.
func (s *Server) abortArchive(err error) {
	s.log.Info("attachments archive interrupted", "err", err)
	panic(http.ErrAbortHandler)
}

// archiveName names the archive after the message's subject or the folder's name, without what a
// file system refuses, as Classic does (ZmMailMsgView.FILENAME_INV_CHARS_RE); empty, after
// otherwise.
func archiveName(subject, otherwise string) string {
	n := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`./\:*?"<>|`, r) || unicode.IsControl(r) {
			return -1
		}
		return r
	}, subject)
	n = strings.TrimSpace(n)
	if r := []rune(n); len(r) > 100 {
		n = strings.TrimSpace(string(r[:100]))
	}
	return cmp.Or(n, otherwise) + ".zip"
}

// zipName is a file's name in the archive: no directory, so that nothing is written outside where
// it is unpacked, and no control character.
func zipName(name string) string {
	n := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, mail.NameFile(name))
	if strings.Trim(n, ". ") == "" {
		return "piece-jointe"
	}
	return n
}

// freeName numbers a name already in the archive, « rapport (2).pdf », regardless of case: Windows
// and macOS would unpack both into one file.
func freeName(taken map[string]bool, name string) string {
	base, ext := name, ""
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		base, ext = name[:i], name[i:]
	}
	out := name
	for n := 2; taken[strings.ToLower(out)]; n++ {
		out = base + " (" + strconv.Itoa(n) + ")" + ext
	}
	taken[strings.ToLower(out)] = true
	return out
}

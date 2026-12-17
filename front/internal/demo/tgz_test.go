// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func countIn(t *testing.T, s *Store, folder string) int {
	t.Helper()
	l, err := s.Search(t.Context(), "inid:"+folder, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return len(l)
}

// What one demo exports, another imports: the inbox, with its messages.
func TestArchiveRoundTrip(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	from, to := New(now), New(now)
	a, err := from.ExportArchive(t.Context(), mail.ArchiveExport{Folder: mail.FolderInbox, Types: []string{"message,conversation"}})
	if err != nil {
		t.Fatal(err)
	}
	archive, _ := io.ReadAll(a.Body)
	n := 0 // the inbox's messages: each one comes back as a conversation of its own
	for _, c := range from.convs {
		for _, m := range c.Messages {
			if m.FolderID == mail.FolderInbox {
				n++
			}
		}
	}
	// Into an emptied inbox: each message comes back, once.
	w, err := to.ImportArchive(t.Context(), mail.ArchiveImport{Folder: mail.FolderInbox, Duplicates: mail.DuplicatesReset}, bytes.NewReader(archive))
	if err != nil || len(w) != 0 {
		t.Fatalf("%v %v", w, err)
	}
	if got := countIn(t, to, mail.FolderInbox); n == 0 || got != n {
		t.Errorf("boîte de réception : %d messages exportés, %d importés", n, got)
	}
	// The contacts asked of a mail folder: the server refuses each one.
	cards := "BEGIN:VCARD\r\nFN:A\r\nEND:VCARD\r\n"
	var b bytes.Buffer
	if _, err := b.Write(archiveOf(t, map[string]string{"Contacts/a.vcf": cards})); err != nil {
		t.Fatal(err)
	}
	if w, err := to.ImportArchive(t.Context(), mail.ArchiveImport{Folder: mail.FolderInbox}, &b); err != nil || len(w) != 1 || w[0].Code != "formatter.INVALID_TYPE" {
		t.Errorf("type refusé : %v %v", w, err)
	}
	// A message already there: kept as it is (« Ignorer »), or replaced; the metadata is not a file.
	one := archiveOf(t, map[string]string{"Inbox/1.eml": "Subject: Une fois\r\nMessage-ID: <une@fois>\r\n\r\nx", "Inbox/1.eml.meta": "{}"})
	ids := func() []string {
		var out []string
		for _, c := range to.convs {
			if c.Subject == "Une fois" {
				out = append(out, c.ID)
			}
		}
		return out
	}
	_, _ = to.ImportArchive(t.Context(), mail.ArchiveImport{}, bytes.NewReader(one))
	first := ids()
	_, _ = to.ImportArchive(t.Context(), mail.ArchiveImport{}, bytes.NewReader(one))
	kept := ids()
	_, _ = to.ImportArchive(t.Context(), mail.ArchiveImport{Duplicates: mail.DuplicatesReplace}, bytes.NewReader(one))
	replaced := ids()
	if len(first) != 1 || len(kept) != 1 || kept[0] != first[0] || len(replaced) != 1 || replaced[0] == first[0] {
		t.Errorf("doublons : %v, ignoré %v, remplacé %v", first, kept, replaced)
	}
	for _, f := range to.files {
		if strings.HasSuffix(f.Name, ".meta") {
			t.Errorf("métadonnées importées comme un fichier : %s", f.Name)
		}
	}
	if _, err := to.ImportArchive(t.Context(), mail.ArchiveImport{}, strings.NewReader("pas une archive")); !errors.Is(err, mail.ErrUnreadable) {
		t.Errorf("illisible : %v", err)
	}
	// Nothing in the period: nothing to export.
	if _, err := from.ExportArchive(t.Context(), mail.ArchiveExport{Types: []string{"message,conversation"}, From: now.AddDate(1, 0, 0)}); !errors.Is(err, mail.ErrNothingToExport) {
		t.Errorf("rien : %v", err)
	}
}

func archiveOf(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var l []archiveEntry
	for n, b := range entries {
		l = append(l, archiveEntry{name: n, body: []byte(b)})
	}
	out, err := writeArchive(l)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

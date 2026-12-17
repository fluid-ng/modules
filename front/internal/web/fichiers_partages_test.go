// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// withFilesShared has the server's « Files shared with me », as the real store names it.
type withFilesShared struct{ *demo.Store }

func (s withFilesShared) FoldersFiles(context.Context) ([]mail.Folder, error) {
	return []mail.Folder{{ID: mail.FolderFiles, Name: "Fichiers", Icon: "fichiers", View: "document"},
		{ID: "300", Name: "Devis", Short: "Devis", Icon: "folder", Depth: 1, View: "document"},
		{ID: mail.FolderFilesShared, Name: french.T(mail.NameFilesShared), Short: french.T(mail.NameFilesShared), Icon: "user", View: "document"},
		{ID: mail.FolderTrashFiles, Name: "Corbeille", Icon: "trash", View: "document"}}, nil
}

// The server's folder is shown under its French name, with nothing to rename, share or delete; a
// folder of the account's keeps them.
func TestFilesSharedWithMe(t *testing.T) {
	h := serverWith(t, withFilesShared{demo.New(time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC))})
	_, page := get(t, h, "/ng/fichiers/d/"+mail.FolderFilesShared, nil)
	if !strings.Contains(page, `<span class="nom">Fichiers partagés avec moi</span>`) || strings.Contains(page, "Files shared") ||
		strings.Contains(page, `aria-label="Actions sur Fichiers partagés avec moi"`) || !strings.Contains(page, `aria-label="Actions sur Devis"`) {
		t.Errorf("colonne : %.2000q", page)
	}
	_, pal := get(t, h, "/ng/palette?mode=dossier&dossier="+mail.FolderFilesShared, nil)
	for _, refused := range []string{"Renommer", "Supprimer", "Partager", "Déplacer"} {
		if strings.Contains(pal, refused) {
			t.Errorf("palette du dossier du serveur : %q proposé (%.1500q)", refused, pal)
		}
	}
	if _, pal = get(t, h, "/ng/palette?mode=dossier&dossier=300", nil); !strings.Contains(pal, "Renommer") || !strings.Contains(pal, "Supprimer") {
		t.Errorf("palette d'un dossier du compte : %.1500q", pal)
	}
	if shareable(mail.Folder{ID: mail.FolderFilesShared, Icon: "user", View: "document"}) || !shareable(mail.Folder{ID: "300", Icon: "folder", View: "document"}) {
		t.Error("partage : le dossier du serveur ne se partage pas, celui du compte si")
	}
}

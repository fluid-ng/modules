// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// unreadOf counts a label's unread mails, and those of the account.
func unreadOf(t *testing.T, s *demo.Store, id string) (int, int) {
	t.Helper()
	l, err := s.Folders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(l, func(f mail.Folder) bool { return f.ID == id })
	all := 0
	for _, f := range l {
		if !f.IsTag && f.ID != "flag" {
			all += f.Unread
		}
	}
	if i < 0 {
		return -1, all
	}
	return l[i].Unread, all
}

// « Marquer tous les mails lus » on a label that has unread mails, as Classic's tag menu: every mail
// it is on, nothing else.
func TestTagMarkedRead(t *testing.T) {
	s, h := serverAccount(t)
	tag := ""
	l, _ := s.Folders(t.Context())
	for _, f := range l {
		if f.IsTag && f.Unread > 0 {
			tag = f.ID
		}
	}
	if tag == "" {
		t.Fatal("aucune étiquette avec des non lus dans la démo")
	}
	before, allBefore := unreadOf(t, s, tag)
	_, body := get(t, h, "/ng/palette?mode=dossier&dossier="+tag, nil)
	if !strings.Contains(body, "Marquer tous les mails lus") || !strings.Contains(body, `/ng/d/`+tag+`/lu`) {
		t.Errorf("palette de %s : %.500s", tag, body)
	}
	if _, body := get(t, h, "/ng/palette?dossier="+tag, nil); !strings.Contains(body, "Tout marquer comme lu") {
		t.Error("la palette de la vue de l'étiquette : tout marquer comme lu")
	}
	res, _ := sendForm(t, h, "/ng/d/"+tag+"/lu", nil)
	after, allAfter := unreadOf(t, s, tag)
	if res.StatusCode != http.StatusOK || after != 0 || allAfter != allBefore-before || allAfter == 0 {
		t.Errorf("%d : étiquette %d → %d, compte %d → %d", res.StatusCode, before, after, allBefore, allAfter)
	}
	// A folder with unread mails: its own menu, not the label's.
	if n, _ := unreadOf(t, s, "2"); n == 0 {
		t.Fatal("la réception de la démo a des non lus")
	} else if _, body := get(t, h, "/ng/palette?mode=dossier&dossier=2", nil); strings.Contains(body, "Marquer tous les mails lus") {
		t.Error("un dossier : pas l'action d'une étiquette")
	}
	// Nothing left unread: not offered.
	if _, body := get(t, h, "/ng/palette?mode=dossier&dossier="+tag, nil); strings.Contains(body, "Marquer tous les mails lus") {
		t.Error("plus de non lus : rien à marquer")
	}
}

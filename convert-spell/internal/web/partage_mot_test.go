// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func lastNotice(t *testing.T, s *demo.Store) demo.ShareNotice {
	t.Helper()
	l := s.Notices()
	if len(l) == 0 {
		t.Fatal("aucun avis")
	}
	return l[len(l)-1]
}

// A note in the notice of a new share, as Classic's « Ajouter une note au mail standard ».
func TestShareWithNote(t *testing.T) {
	s, h := serverAccount(t)
	if _, body := get(t, h, "/ng/partage/257", nil); !strings.Contains(body, `<textarea id="partage-mot" name="mot"`) {
		t.Fatalf("%.600s", body)
	}
	form := url.Values{"adresse": {"julien.roux@exemple.fr"}, "droits": {"r"}, "mot": {"  Bonjour,\r\nvoici le dossier. \n"}}
	if _, body := sendScript(t, h, "/ng/partage/257", "/ng/d/2", form); !strings.Contains(body, "Accès donné") || strings.Contains(body, "voici le dossier") {
		t.Errorf("le mot part, et le dialogue se vide : %.500s", body)
	}
	if n := lastNotice(t, s); n != (demo.ShareNotice{Folder: "257", Address: "julien.roux@exemple.fr", Action: mail.ShareNew, Note: "Bonjour,\nvoici le dossier."}) {
		t.Errorf("%+v", n)
	}
	// A refusal keeps the note in the dialog; one past 2000 characters is refused, nothing opened.
	form = url.Values{"adresse": {"pas une adresse"}, "droits": {"r"}, "mot": {"garde-moi"}}
	if _, body := sendScript(t, h, "/ng/partage/257", "/ng/d/2", form); !strings.Contains(body, ">garde-moi</textarea>") {
		t.Errorf("%.600s", body)
	}
	before := len(s.Notices())
	form = url.Values{"adresse": {"claire.martin@exemple.fr"}, "droits": {"r"}, "mot": {strings.Repeat("é", 2001)}}
	if _, body := sendScript(t, h, "/ng/partage/257", "/ng/d/2", form); !strings.Contains(body, "2000 caractères") || len(s.Notices()) != before {
		t.Errorf("%.300s", body)
	}
	if l, _ := s.Access(t.Context(), "257"); len(l) != 1 {
		t.Errorf("rien d'ouvert pour une note trop longue : %+v", l)
	}
	form.Set("mot", strings.Repeat("é", 2000))
	if _, body := sendScript(t, h, "/ng/partage/257", "/ng/d/2", form); !strings.Contains(body, "Accès donné") || len(lastNotice(t, s).Note) != 4000 {
		t.Errorf("2000 caractères passent : %.300s", body)
	}
}

// Outside the server, the note goes through the confirmation.
func TestShareExternalWithNote(t *testing.T) {
	s, h := serverAccount(t)
	form := url.Values{"adresse": {"amie@ailleurs.test"}, "droits": {"r"}, "mot": {"Pour le projet."}}
	_, body := sendScript(t, h, "/ng/partage/257", "/ng/d/2", form)
	if !strings.Contains(body, `<input type="hidden" name="mot" value="Pour le projet.">`) {
		t.Fatalf("%.800s", body)
	}
	form.Set("externe", "amie@ailleurs.test")
	if _, body = sendScript(t, h, "/ng/partage/257", "/ng/d/2", form); !strings.Contains(body, "Invitation envoyée") {
		t.Fatalf("%.400s", body)
	}
	if n := lastNotice(t, s); n.Address != "amie@ailleurs.test" || n.Note != "Pour le projet." {
		t.Errorf("%+v", n)
	}
}

// « Ne pas envoyer de mail à propos de ce partage »: the access is given, nobody is told, and the
// note, greyed, is not read.
func TestShareSilently(t *testing.T) {
	s, h := serverAccount(t)
	form := url.Values{"adresse": {"julien.roux@exemple.fr"}, "droits": {"r"}, "silence": {"1"}, "mot": {strings.Repeat("é", 2001)}}
	_, body := sendScript(t, h, "/ng/partage/257", "/ng/d/2", form)
	if !strings.Contains(body, "Accès donné à julien.roux@exemple.fr, sans mail.") || strings.Contains(body, "data-silence checked") || len(s.Notices()) != 0 {
		t.Errorf("%d avis : %.500s", len(s.Notices()), body)
	}
	if l, _ := s.Access(t.Context(), "257"); len(l) != 1 || l[0].Name != "julien.roux@exemple.fr" {
		t.Errorf("%+v", l)
	}
	// A refusal keeps the box ticked, the note greyed.
	form.Set("adresse", "pas une adresse")
	if _, body = sendScript(t, h, "/ng/partage/257", "/ng/d/2", form); !strings.Contains(body, "data-silence checked") || !strings.Contains(body, " disabled></textarea>") {
		t.Errorf("%.900s", body)
	}
	// Outside the server, the mail carries the way in: it goes all the same.
	form = url.Values{"adresse": {"amie@ailleurs.test"}, "droits": {"r"}, "silence": {"1"}, "externe": {"amie@ailleurs.test"}}
	if _, body = sendScript(t, h, "/ng/partage/257", "/ng/d/2", form); !strings.Contains(body, "Invitation envoyée") || len(s.Notices()) != 1 {
		t.Errorf("%d avis : %.300s", len(s.Notices()), body)
	}
}

// noticeFails grants, but its message does not leave.
type noticeFails struct{ *demo.Store }

func (noticeFails) NotifyShare(context.Context, string, string, string, string) error {
	return errors.New("envoi refusé")
}

// The message that fails leaves the access as it is, and says so.
func TestShareNoticeFails(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	s, err := New(noticeFails{account}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"adresse": {"julien.roux@exemple.fr"}, "droits": {"r"}}
	if _, body := sendScript(t, s.Handler(), "/ng/partage/257", "/ng/d/2", form); !strings.Contains(body, "Accès donné à julien.roux@exemple.fr. Le mail qui l’annonce n’a pas pu partir.") {
		t.Errorf("%.400s", body)
	}
	if l, _ := account.Access(t.Context(), "257"); len(l) != 1 {
		t.Errorf("%+v", l)
	}
}

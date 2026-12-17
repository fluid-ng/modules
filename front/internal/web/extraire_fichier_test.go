// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// stuckLock is an account whose files, once extracted, cannot be released.
type stuckLock struct{ *demo.Store }

func (s stuckLock) LockFile(ctx context.Context, id string, lock bool) error {
	if !lock {
		return errors.New("verrou tenu")
	}
	return s.Store.LockFile(ctx, id, lock)
}

// Classic's check-out of a file, as its briefcase: « Extraire » locks it to the account and
// downloads it; extracted, « Enregistrer le fichier » takes its new version and releases it, and
// « Annuler l'extraction » releases it as it is.
func TestFileCheckout(t *testing.T) {
	account, h := serverAccount(t)
	ctx := t.Context()
	file := func() *mail.File {
		t.Helper()
		f, err := account.File(ctx, "f1")
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	_, page := get(t, h, "/ng/fichiers/d/16/f/f1", nil)
	if !strings.Contains(page, `hx-vals='{"op":"lock"}' hx-target="#lecture" data-apres-telecharger="/ng/fichiers/d/16/f/f1/contenu?telecharger=1" aria-label="Extraire"`) ||
		!strings.Contains(page, `aria-label="Nouvelle version"`) || strings.Contains(page, `aria-label="Annuler l’extraction"`) || strings.Contains(page, "Enregistrer le fichier") ||
		strings.Contains(page, "Extrait par") {
		t.Errorf("libre : extraire, une nouvelle version : %.4000s", page)
	}
	res, page := sendForm(t, h, "/ng/fichiers/d/16/f/f1/action", url.Values{"op": {"lock"}})
	v := strconv.Itoa(file().Version)
	if res.StatusCode != http.StatusOK || file().Lock == "" || !strings.Contains(page, "Extrait par ") ||
		!strings.Contains(page, `data-url="/ng/fichiers/d/16/f/f1/version?ver=`+v+`&amp;liberer=1" data-titre="Enregistrer le fichier"`) ||
		!strings.Contains(page, `hx-vals='{"op":"unlock"}' hx-target="#lecture" aria-label="Annuler l’extraction"`) ||
		strings.Contains(page, `aria-label="Nouvelle version"`) || strings.Contains(page, `aria-label="Extraire"`) {
		t.Errorf("extrait : enregistrer, annuler l'extraction : %d %.4000s", res.StatusCode, page)
	}
	if _, list := get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(list, `title="Extrait par `) {
		t.Error("la liste le dit extrait")
	}
	// Saved: its new version, and released.
	if res, body := uploadTest(t, h, "/ng/fichiers/d/16/f/f1/version?ver="+v+"&liberer=1", "rendu"); res.StatusCode != http.StatusOK || file().Lock != "" ||
		strconv.Itoa(file().Version-1) != v {
		t.Errorf("enregistrer : %d %s ; verrou %q, version %d", res.StatusCode, body, file().Lock, file().Version)
	}
	// A new version alone keeps it extracted.
	sendForm(t, h, "/ng/fichiers/d/16/f/f1/action", url.Values{"op": {"lock"}})
	if res, _ := uploadTest(t, h, "/ng/fichiers/d/16/f/f1/version", "encore"); res.StatusCode != http.StatusOK || file().Lock == "" {
		t.Errorf("nouvelle version seule : %d, verrou %q", res.StatusCode, file().Lock)
	}
	// Released as it is.
	if res, page := sendForm(t, h, "/ng/fichiers/d/16/f/f1/action", url.Values{"op": {"unlock"}}); res.StatusCode != http.StatusOK || file().Lock != "" ||
		strings.Contains(page, "Extrait par") || !strings.Contains(page, `aria-label="Extraire"`) {
		t.Errorf("annuler l'extraction : %d, verrou %q", res.StatusCode, file().Lock)
	}
}

// Saving a file that is not extracted asks nothing more; one that stays held says so, its version
// kept.
func TestFileCheckinRelease(t *testing.T) {
	store := stuckLock{serverStore(t)}
	h := serverWith(t, store)
	if res, body := uploadTest(t, h, "/ng/fichiers/d/16/f/f1/version?liberer=1", "libre"); res.StatusCode != http.StatusOK {
		t.Errorf("non extrait : %d %s", res.StatusCode, body)
	}
	if err := store.LockFile(t.Context(), "f1", true); err != nil {
		t.Fatal(err)
	}
	before, _ := store.File(t.Context(), "f1")
	res, body := uploadTest(t, h, "/ng/fichiers/d/16/f/f1/version?liberer=1", "tenu")
	after, _ := store.File(t.Context(), "f1")
	if res.StatusCode != http.StatusUnprocessableEntity || body != "La nouvelle version est enregistrée, mais le fichier n’a pas pu être libéré.\n" ||
		after.Version != before.Version+1 || after.Lock == "" {
		t.Errorf("toujours tenu : %d %q, version %d → %d", res.StatusCode, body, before.Version, after.Version)
	}
}

// heldElsewhere is an account whose file f1 is extracted by someone else.
type heldElsewhere struct{ *demo.Store }

func (s heldElsewhere) File(ctx context.Context, id string) (*mail.File, error) {
	f, err := s.Store.File(ctx, id)
	if err == nil && id == "f1" {
		f.Lock = "autre@exemple.fr"
	}
	return f, err
}

// Extracted by someone else: neither extracted again, saved, nor released here; its new version
// waits, as before.
func TestFileHeldElsewhere(t *testing.T) {
	store := heldElsewhere{serverStore(t)}
	h := serverWith(t, store)
	_, page := get(t, h, "/ng/fichiers/d/16/f/f1", nil)
	if !strings.Contains(page, "Extrait par autre@exemple.fr") || !strings.Contains(page, `data-url="/ng/fichiers/d/16/f/f1/version?ver=`) ||
		!strings.Contains(page, ` disabled aria-label="Nouvelle version"`) || strings.Contains(page, "Enregistrer le fichier") ||
		strings.Contains(page, `aria-label="Extraire"`) || strings.Contains(page, `aria-label="Annuler l’extraction"`) {
		t.Errorf("extrait par un autre : %.4000s", page)
	}
	// A new version or « Enregistrer le fichier » asked all the same: refused by its name, no
	// version added.
	for _, address := range []string{"/ng/fichiers/d/16/f/f1/version", "/ng/fichiers/d/16/f/f1/version?liberer=1"} {
		before, _ := store.File(t.Context(), "f1")
		res, body := uploadTest(t, h, address, "forcé")
		after, _ := store.File(t.Context(), "f1")
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.HasSuffix(body, " est extrait par autre@exemple.fr : rien n’a changé.\n") ||
			after.Version != before.Version {
			t.Errorf("%s : %d %q, version %d → %d", address, res.StatusCode, body, before.Version, after.Version)
		}
	}
}

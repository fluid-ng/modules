// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
)

func (o *officeHarness) versions() []int {
	o.t.Helper()
	l, err := o.store.VersionsFile(o.t.Context(), "f3")
	if err != nil {
		o.t.Fatal(err)
	}
	var out []int
	for _, v := range l {
		out = append(out, v.Version)
	}
	slices.Sort(out)
	return out
}

func (o *officeHarness) contentOf(version int) string {
	o.t.Helper()
	p, err := o.store.ReadFile(o.t.Context(), "f3", version)
	if err != nil {
		o.t.Fatal(err)
	}
	defer p.Body.Close()
	b, _ := io.ReadAll(p.Body)
	return string(b)
}

func (o *officeHarness) note() mail.OfficeNote {
	o.t.Helper()
	n, err := o.store.OfficeNote(o.t.Context(), "f3")
	if err != nil {
		o.t.Fatal(err)
	}
	return n
}

// noteIs says the file holds the front's note of that session, sealed.
func (o *officeHarness) noteIs(base, forced int) bool {
	o.t.Helper()
	n := o.note()
	return n.Base == base && n.Forced == forced && n.Seal == o.front.office.SealNote(o.uuid(), base, forced)
}

func (o *officeHarness) uuid() string {
	o.t.Helper()
	f, err := o.store.File(o.t.Context(), "f3")
	if err != nil {
		o.t.Fatal(err)
	}
	return cmp.Or(f.UUID, f.ID)
}

func (o *officeHarness) save(status int, name string) {
	o.t.Helper()
	if w := o.call(status, o.server.URL+"/cache/files/save-"+name); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"error":0`) {
		o.t.Fatalf("statut %d : %d %s", status, w.Code, w.Body.String())
	}
}

// Two tabs on one file: a save made while open (status 6) keeps the session's key, so the second
// tab joins the first; the next one replaces the previous forced version; the last save (status
// 2) ends the session and replaces it too. The session leaves only its last version, beside the
// one it started from, and nothing is lost: each save holds the whole document.
func TestOfficeSessionKeepsItsKey(t *testing.T) {
	a := openInEditor(t)
	if a.versions()[0] != 1 || len(a.versions()) != 1 {
		t.Fatalf("versions au départ : %v", a.versions())
	}
	a.save(office.StatusForceSave, "forcee-1")
	if got := a.versions(); !slices.Equal(got, []int{1, 2}) || !a.noteIs(1, 2) {
		t.Fatalf("après le statut 6 : %v, note %+v", got, a.note())
	}
	b := a.tab()
	if b.key != a.key {
		t.Fatal("le second onglet rejoint la session : même clé")
	}
	// Document Server, if it has to read the file again, reads the latest version.
	good := signLikeDocumentServer(t, testOfficeSecret, map[string]any{"payload": map[string]string{"url": b.address}})
	if w := b.fetch("Bearer " + good); w.Code != http.StatusOK || w.Body.String() != "forcee-1" {
		t.Errorf("contenu du second onglet : %d %q", w.Code, w.Body.String())
	}
	// Document Server calls back the last tab that joined.
	b.save(office.StatusForceSave, "forcee-2")
	if got := b.versions(); !slices.Equal(got, []int{1, 3}) || !b.noteIs(1, 3) {
		t.Fatalf("second statut 6 : la forcée d'avant retirée : %v, note %+v", got, b.note())
	}
	if c := a.tab(); c.key != a.key {
		t.Error("un troisième onglet rejoint encore la session")
	}
	// A last save that fails keeps everything as it was: the forced version goes only once the
	// last one is kept.
	if w := b.call(office.StatusReady, b.server.URL+"/cache/files/absent"); w.Code != http.StatusInternalServerError ||
		!slices.Equal(b.versions(), []int{1, 3}) || !b.noteIs(1, 3) {
		t.Fatalf("statut 2 en échec : %d, %v, note %+v", w.Code, b.versions(), b.note())
	}
	b.save(office.StatusReady, "finale")
	if got := b.versions(); !slices.Equal(got, []int{1, 4}) || b.note() != (mail.OfficeNote{}) {
		t.Fatalf("statut 2 : la forcée retirée, la finale seule : %v, note %+v", got, b.note())
	}
	if !strings.HasPrefix(b.contentOf(1), "note ") || b.contentOf(4) != "finale" {
		t.Errorf("l'origine et la finale : %q, %q", b.contentOf(1), b.contentOf(4))
	}
	if d := a.tab(); d.key == a.key {
		t.Error("après le statut 2, une nouvelle session, sous sa propre clé")
	}
}

// A version put on the file otherwise than by the session gets its own key, and the session's
// previous forced version is not taken for the latest one.
func TestOfficeSessionAndAnotherVersion(t *testing.T) {
	a := openInEditor(t)
	a.save(office.StatusForceSave, "forcee-1")
	upload, err := a.store.Upload(t.Context(), "Note de service.docx", "application/octet-stream", strings.NewReader("déposée à la main"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.NewVersion(t.Context(), "f3", 2, upload, "Note de service.docx", ""); err != nil {
		t.Fatal(err)
	}
	if b := a.tab(); b.key == a.key {
		t.Error("une version déposée à part ouvre sa propre session")
	}
	a.save(office.StatusForceSave, "forcee-2")
	if got := a.versions(); !slices.Equal(got, []int{1, 2, 3, 4}) || !a.noteIs(1, 4) {
		t.Errorf("la forcée d'avant n'est plus la dernière : gardée ; %v, note %+v", got, a.note())
	}
}

// A note the front did not seal, written by anyone who may write on the file, names no session: it
// changes no key, and makes the front purge no version.
func TestOfficeSessionForgedNote(t *testing.T) {
	a := openInEditor(t)
	a.save(office.StatusForceSave, "forcee-1")
	for _, forged := range []mail.OfficeNote{{Base: 1, Forced: 2}, {Base: 1, Forced: 2, Seal: a.front.office.SealNote(a.uuid(), 1, 3)}} {
		if err := a.store.WriteOfficeNote(t.Context(), "f3", forged); err != nil {
			t.Fatal(err)
		}
		if b := a.tab(); b.key == a.key {
			t.Errorf("%+v : une note non scellée ne fait pas rejoindre la session", forged)
		}
	}
	a.save(office.StatusForceSave, "forcee-2")
	if got := a.versions(); !slices.Equal(got, []int{1, 2, 3}) || !a.noteIs(1, 3) {
		t.Errorf("une note non scellée ne fait rien retirer : %v, note %+v", got, a.note())
	}
}

// A note that names no session (a base after its forced version) is not followed.
func TestOfficeSessionIncoherentNote(t *testing.T) {
	a := openInEditor(t)
	if err := a.store.WriteOfficeNote(t.Context(), "f3", mail.OfficeNote{Base: 5, Forced: 1}); err != nil {
		t.Fatal(err)
	}
	if b := a.tab(); b.key != a.key {
		t.Error("une note incohérente ne change pas la clé")
	}
}

// Closed without changes (status 4), the session is over: the next opening gets the latest
// version's own key. Another session's note stays.
func TestOfficeSessionClosed(t *testing.T) {
	a := openInEditor(t)
	a.save(office.StatusForceSave, "forcee-1")
	if w := a.call(office.StatusClosed, ""); w.Code != http.StatusOK || a.note() != (mail.OfficeNote{}) {
		t.Fatalf("statut 4 : %d, note %+v", w.Code, a.note())
	}
	if b := a.tab(); b.key == a.key {
		t.Error("après le statut 4, une nouvelle session")
	}
	other := mail.OfficeNote{Base: 7, Forced: 9}
	if err := a.store.WriteOfficeNote(t.Context(), "f3", other); err != nil {
		t.Fatal(err)
	}
	a.call(office.StatusClosed, "")
	a.save(office.StatusReady, "finale")
	if a.note() != other {
		t.Errorf("la note d'une autre session reste : %+v", a.note())
	}
}

// noteFails keeps versions, but its note, its purge or the save itself fail.
type noteFails struct {
	*demo.Store
	read, write, purge, save bool
}

func (s *noteFails) NewVersion(ctx context.Context, id string, version int, upload, name, note string) (int, error) {
	if s.save {
		return 0, mail.ErrConflict
	}
	return s.Store.NewVersion(ctx, id, version, upload, name, note)
}

func (s *noteFails) OfficeNote(ctx context.Context, id string) (mail.OfficeNote, error) {
	if s.read {
		return mail.OfficeNote{}, errors.New("métadonnées illisibles")
	}
	return s.Store.OfficeNote(ctx, id)
}

func (s *noteFails) WriteOfficeNote(ctx context.Context, id string, n mail.OfficeNote) error {
	if s.write {
		return errors.New("métadonnées refusées")
	}
	return s.Store.WriteOfficeNote(ctx, id, n)
}

func (s *noteFails) PurgeVersion(ctx context.Context, id string, version int) error {
	if s.purge {
		return errors.New("retrait refusé")
	}
	return s.Store.PurgeVersion(ctx, id, version)
}

// Past the new version, nothing fails the callback: a note or a purge refused loses nothing, and
// Document Server must not send the version again. An unreadable note opens the editor all the same.
func TestOfficeSessionFailures(t *testing.T) {
	var st *noteFails
	a := openInEditor(t, func(d *demo.Store) mail.Store { st = &noteFails{Store: d}; return st })
	a.save(office.StatusForceSave, "forcee-1")
	// The last save refused by the server: the forced version stays, and so does the note.
	st.save = true
	if w := a.call(office.StatusReady, a.server.URL+"/cache/files/save-finale"); w.Code != http.StatusInternalServerError ||
		!slices.Equal(a.versions(), []int{1, 2}) || !a.noteIs(1, 2) {
		t.Fatalf("finale refusée : %d, %v, note %+v", w.Code, a.versions(), a.note())
	}
	st.save = false
	st.purge = true
	a.save(office.StatusForceSave, "forcee-2")
	if got := a.versions(); !slices.Equal(got, []int{1, 2, 3}) || !a.noteIs(1, 3) {
		t.Errorf("retrait refusé : %v, note %+v", got, a.note())
	}
	st.write = true
	a.save(office.StatusForceSave, "forcee-3")
	a.save(office.StatusReady, "finale")
	if got := a.versions(); len(got) != 5 || a.contentOf(5) != "finale" {
		t.Errorf("note refusée : %v", got)
	}
	st.read = true
	if b := a.tab(); b.key == "" {
		t.Error("une note illisible n'empêche pas d'ouvrir")
	}
	a.save(office.StatusForceSave, "forcee-4")
	if got := a.versions(); len(got) != 6 {
		t.Errorf("note illisible : la version est gardée : %v", got)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// coreShares is a source that gives shares as the core does: two rights, no right to manage (it says so in its own words), and the
// grantee told by the source itself, never by a message of the front.
type coreShares struct {
	*demo.Store
	notices int
}

var errNoManageTest = mail.Say(i18n.New("The core does not give the right to manage a share: only the owner shares."))

func (c *coreShares) ShareRights(context.Context) []string {
	return []string{mail.ReadRight, mail.WriteRight}
}
func (c *coreShares) ShareNotifies() bool { return true }

func (c *coreShares) Share(ctx context.Context, folder, address, rights string) error {
	if strings.Contains(rights, "a") {
		return errNoManageTest
	}
	return c.Store.Share(ctx, folder, address, rights)
}

func (c *coreShares) NotifyShare(context.Context, string, string, string, string) error {
	c.notices++
	return mail.ErrNotOffered
}

func coreSharesServer(t *testing.T) (*coreShares, http.Handler) {
	t.Helper()
	c := &coreShares{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}
	s, err := New(c, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return c, s.Handler()
}

// A source that gives two rights offers two, and says the grantee is told by the source: no word, no « no mail » box, a sentence that does
// not speak of mail; the right to manage, asked all the same, is refused in the source's words, not as an address problem; the
// settings page has no « Notify », no « Send again », and no right to manage in the list.
func TestSharesOfASourceThatTellsItself(t *testing.T) {
	c, h := coreSharesServer(t)
	_, dialog := get(t, h, "/ng/partage/257", nil)
	if !strings.Contains(dialog, `<option value="r">Lecture</option>`) || !strings.Contains(dialog, `<option value="rwidx">Lecture et écriture</option>`) ||
		strings.Contains(dialog, `value="rwidxa"`) || strings.Contains(dialog, `name="mot"`) || strings.Contains(dialog, "data-silence") {
		t.Errorf("dialog: %.600q", dialog)
	}
	_, body := sendScript(t, h, "/ng/partage/257", "/ng/d/2", url.Values{"adresse": {"julien.roux@exemple.fr"}, "droits": {"rwidxa"}})
	if !strings.Contains(body, "Le cœur ne donne pas le droit de gérer un partage") || strings.Contains(body, "n’autorise pas") {
		t.Errorf("manage: %.600q", body)
	}
	_, body = sendScript(t, h, "/ng/partage/257", "/ng/d/2", url.Values{"adresse": {"julien.roux@exemple.fr"}, "droits": {"r"}, "mot": {"hello"}})
	if !strings.Contains(body, "Accès donné à julien.roux@exemple.fr. L’intéressé en est averti dans son compte.") || strings.Contains(body, "mail") && strings.Contains(body, "n’a pas pu partir") {
		t.Errorf("shared: %.600q", body)
	}
	_, page := get(t, h, "/ng/reglages/partages", nil)
	_, card, _ := strings.Cut(page, `id="partages-donnes"`)
	if strings.Contains(card, `name="prevenir"`) || strings.Contains(card, `value="renvoyer"`) || strings.Contains(card, `value="rwidxa"`) || !strings.Contains(card, `<option value="rwidx"`) {
		t.Errorf("settings: %.900q", card)
	}
	res, _ := settingsPost(t, h, "partages", url.Values{"op": {"renvoyer"}, "dossier": {"257"}, "zid": {"zid-julien.roux@exemple.fr"}})
	if res.StatusCode == http.StatusSeeOther || c.notices != 0 {
		t.Errorf("send again: %d, %d notices", res.StatusCode, c.notices)
	}
}

// coreIDs is a source whose own folders and address books have identifiers that are not numbers, as the core's are: it says which it can share.
type coreIDs struct{ *demo.Store }

func (c coreIDs) Folders(ctx context.Context) ([]mail.Folder, error) {
	l, err := c.Store.Folders(ctx)
	return append(l, mail.Folder{ID: "c0ffee-3f2a", Name: "Projets", Icon: "folder", CanShare: true}), err
}

func (c coreIDs) AddressBooks(ctx context.Context) ([]mail.Folder, error) {
	l, err := c.Store.AddressBooks(ctx)
	return append(l, mail.Folder{ID: "bk-9d1e", Name: "Équipe", Icon: "user", View: "contact", CanShare: true}), err
}

func (c coreIDs) Access(ctx context.Context, folder string) ([]mail.Access, error) {
	if folder == "c0ffee-3f2a" || folder == "bk-9d1e" {
		return nil, nil
	}
	return c.Store.Access(ctx, folder)
}

// A folder of the account's own and an address book have the core's identifiers, which are not numbers: the web shares them all the same,
// when the source says it can; what it does not say stays refused.
func TestShareFoldersWithTheCoresIdentifiers(t *testing.T) {
	c := coreIDs{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}
	s, err := New(c, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	for _, id := range []string{"c0ffee-3f2a", "bk-9d1e"} {
		if res, body := get(t, h, "/ng/partage/"+id, nil); res.StatusCode != http.StatusOK || !strings.Contains(body, "Personne d’autre n’y a accès") {
			t.Errorf("%s: %d %.300q", id, res.StatusCode, body)
		}
	}
	if !shareable(mail.Folder{ID: "c0ffee-3f2a", Icon: "folder", CanShare: true}) || shareable(mail.Folder{ID: "c0ffee-3f2a", Icon: "folder"}) ||
		shareable(mail.Folder{ID: "c0ffee-3f2a", Icon: "trash", CanShare: true}) || shareable(mail.Folder{ID: "x", Icon: "folder", CanShare: true, Share: true}) {
		t.Error("what is shareable")
	}
}

// sparse is a source that shares and serves neither tasks, nor files, nor calendars.
type sparse struct{ *demo.Store }

func (sparse) ListsTasks(context.Context) ([]mail.Folder, error)   { return nil, mail.ErrNotOffered }
func (sparse) FoldersFiles(context.Context) ([]mail.Folder, error) { return nil, mail.ErrNotOffered }
func (sparse) Calendars(context.Context) ([]mail.Folder, error)    { return nil, mail.ErrNotOffered }
func (sparse) SharesGiven(context.Context) (map[string][]mail.Access, error) {
	return map[string][]mail.Access{"2": {{Name: "julien.roux@exemple.fr", ID: "P-1", Rights: "r", Type: mail.GranteeUser}}}, nil
}

// « Shared by me » lists what the source gives, when it serves neither tasks, nor files, nor calendars: a source that does not offer them
// has nothing of them to list, and the card does not say that nothing is shared.
func TestSharedByMeWithoutTasksFilesCalendars(t *testing.T) {
	s, err := New(sparse{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	_, page := get(t, s.Handler(), "/ng/reglages/partages", nil)
	_, card, _ := strings.Cut(page, `id="partages-donnes"`)
	if strings.Contains(card, "Vous ne partagez aucun dossier") || !strings.Contains(card, "julien.roux@exemple.fr") || !strings.Contains(card, `value="retirer"`) {
		t.Errorf("card: %.500q", card)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// notice is a message asked of the server about a share.
type notice struct{ folder, address, action, note string }

// givenStore adds the grants the demo cannot make (the public, all, a removed account) and keeps
// the messages asked; failing makes them fail.
type givenStore struct {
	*demo.Store
	sent    *[]notice
	failing bool
	extra   map[string][]mail.Access // grants on folders that are not the account's own
}

func (g givenStore) SharesGiven(ctx context.Context) (map[string][]mail.Access, error) {
	m, err := g.Store.SharesGiven(ctx)
	for f, l := range g.extra {
		m[f] = append(m[f], l...)
	}
	m["10"] = append(m["10"], mail.Access{Name: "99999999-9999-9999-9999-999999999999", ID: "99999999-9999-9999-9999-999999999999", Rights: "r", Type: mail.GranteePublic},
		mail.Access{Name: "0b0c-parti", ID: "0b0c-parti", Rights: "r", Type: mail.GranteeUser, Gone: true})
	return m, err
}

func (g givenStore) NotifyShare(_ context.Context, folder, address, action, note string) error {
	if g.failing {
		return errors.New("le message ne part pas")
	}
	*g.sent = append(*g.sent, notice{folder, address, action, note})
	return nil
}

// Réglages › Partages lists what the account shares, as Classic's « Dossiers partagés par moi »:
// by grantee, then folder; Modifier for an account, Renvoyer for whom a message reaches, Retirer
// for all, which offers to say it.
func TestSharesGivenPage(t *testing.T) {
	var sent []notice
	extra := map[string][]mail.Access{}
	account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return givenStore{Store: s, sent: &sent, extra: extra} })
	ctx := t.Context()
	_ = account.Share(ctx, "2", "julien.roux@exemple.fr", mail.WriteRight)
	_ = account.Share(ctx, "259", "julien.roux@exemple.fr", mail.ReadRight)
	_ = account.ShareExternal(ctx, "7", "ami@ailleurs.invalid", "")
	// A folder another account shares with this one, its own grants: not the account's to list.
	received, _ := account.SharesReceived(ctx)
	for _, p := range received {
		if p.View == "message" {
			_ = account.Mount(ctx, p)
		}
	}
	folders, _ := account.Folders(ctx)
	for _, f := range folders {
		if f.Share {
			extra[f.ID] = []mail.Access{{Name: "autre@exemple.fr", ID: "zid-autre", Rights: "r", Type: mail.GranteeUser}}
		}
	}
	if len(extra) == 0 {
		t.Fatal("aucun partage reçu dans la démo")
	}
	_, page := get(t, h, "/ng/reglages/partages", nil)
	_, card, _ := strings.Cut(page, `<section class="carte" id="partages-donnes"><h2>Partagés par moi</h2>`)
	card, _, _ = strings.Cut(card, "</section>")
	order := []string{"<strong>Contacts</strong><span class=\"secondaire\">Contacts · ami@ailleurs.invalid (extérieur) · Lecture</span>",
		"<strong>Agenda</strong><span class=\"secondaire\">Agenda · Compte ou liste absent de l’annuaire · Lecture</span>",
		"<strong>Boîte de réception</strong><span class=\"secondaire\">Courrier · julien.roux@exemple.fr · Lecture et écriture</span>",
		"<strong>Maison</strong><span class=\"secondaire\">Tâches · julien.roux@exemple.fr · Lecture</span>",
		"<strong>Agenda</strong><span class=\"secondaire\">Agenda · Public · Lecture</span>"}
	at := 0
	for _, o := range order {
		i := strings.Index(card[at:], o)
		if i < 0 {
			t.Fatalf("%q manque ou n'est pas à sa place : %s", o, card)
		}
		at += i + len(o)
	}
	rows := strings.Split(card, `<div class="recu donne">`)[1:]
	if len(rows) != 5 || strings.Contains(card, "autre@exemple.fr") {
		t.Fatalf("%d lignes", len(rows))
	}
	has := func(row, what string) bool { return strings.Contains(row, what) }
	if !has(rows[2], `value="droits"`) || !has(rows[2], `<option value="rwidx" selected>Lecture et écriture</option>`) || has(rows[0], "Modifier") || has(rows[1], "Modifier") || has(rows[4], "Modifier") {
		t.Error("Modifier : pour un compte seulement")
	}
	if !has(rows[0], `value="renvoyer"`) || !has(rows[2], `value="renvoyer"`) || has(rows[1], `value="renvoyer"`) || has(rows[4], `value="renvoyer"`) {
		t.Error("Renvoyer : pour qui un message atteint")
	}
	if strings.Contains(card, "retrait-mot") || !strings.Contains(card, `id="droits-mot-2"`) {
		t.Error("un mot pour Modifier, aucun pour Retirer : le serveur le laisse de côté")
	}
	if !has(rows[2], `name="prevenir" value="1" checked`) || has(rows[4], `name="prevenir"`) || has(rows[1], `name="prevenir"`) || strings.Count(card, `value="retirer"`) != 5 {
		t.Error("Retirer : partout, la case Prévenir pour qui un message atteint")
	}
	// Renvoyer: the grant's grantee, whatever the form says.
	res, _ := settingsPost(t, h, "partages", url.Values{"op": {"renvoyer"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}, "adresse": {"autre@ailleurs.invalid"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/partages?ok=partage-renvoye#partages-donnes" ||
		len(sent) != 1 || sent[0] != (notice{"2", "julien.roux@exemple.fr", mail.ShareNew, ""}) {
		t.Fatalf("renvoyer : %d %q %+v", res.StatusCode, res.Header.Get("Location"), sent)
	}
	if _, page = get(t, h, "/ng/reglages/partages?ok=partage-renvoye", nil); !strings.Contains(page, "Notification envoyée.") {
		t.Error("la confirmation manque")
	}
	// Modifier: other rights, the message saying so when asked.
	res, _ = settingsPost(t, h, "partages", url.Values{"op": {"droits"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}, "droits": {mail.ManageRight}, "prevenir": {"1"}})
	if !strings.Contains(res.Header.Get("Location"), "ok=partage-modifie-prevenu") || len(sent) != 2 || sent[1] != (notice{"2", "julien.roux@exemple.fr", mail.ShareEdit, ""}) {
		t.Fatalf("modifier : %q %+v", res.Header.Get("Location"), sent)
	}
	if l, _ := account.Access(ctx, "2"); len(l) != 1 || l[0].Rights != mail.ManageRight {
		t.Errorf("droits : %+v", l)
	}
	if res, _ = settingsPost(t, h, "partages", url.Values{"op": {"droits"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}, "droits": {mail.ReadRight}}); !strings.Contains(res.Header.Get("Location"), "ok=partage-modifie#") || len(sent) != 2 {
		t.Errorf("modifier sans message : %q", res.Header.Get("Location"))
	}
	for _, refused := range []url.Values{
		{"op": {"droits"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}, "droits": {"rwidxat"}},
		{"op": {"droits"}, "dossier": {"7"}, "zid": {"ami@ailleurs.invalid"}, "droits": {mail.WriteRight}},
		{"op": {"droits"}, "dossier": {"10"}, "zid": {"99999999-9999-9999-9999-999999999999"}, "droits": {mail.WriteRight}},
	} {
		if res, body := settingsPost(t, h, "partages", refused); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Ces droits ne se donnent pas ici.") {
			t.Errorf("%v : %d", refused, res.StatusCode)
		}
	}
	if l, _ := account.Access(ctx, "7"); len(l) != 1 || l[0].Rights != mail.ReadRight {
		t.Errorf("un invité reste en lecture : %+v", l)
	}
	// Retirer, with the message and a word.
	res, _ = settingsPost(t, h, "partages", url.Values{"op": {"retirer"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}, "prevenir": {"1"}, "mot": {"  Le projet est fini.  "}})
	if res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "ok=partage-retire-prevenu") || len(sent) != 3 || sent[2] != (notice{"2", "julien.roux@exemple.fr", mail.ShareRevoke, ""}) {
		t.Fatalf("retirer : %d %q %+v", res.StatusCode, res.Header.Get("Location"), sent)
	}
	if l, _ := account.Access(ctx, "2"); len(l) != 0 {
		t.Errorf("accès restant : %+v", l)
	}
	// Without the box ticked, no message; a guest is reached too when it is.
	if res, _ = settingsPost(t, h, "partages", url.Values{"op": {"retirer"}, "dossier": {"7"}, "zid": {"ami@ailleurs.invalid"}}); !strings.Contains(res.Header.Get("Location"), "ok=partage-retire#") || len(sent) != 3 {
		t.Errorf("sans message : %q %+v", res.Header.Get("Location"), sent)
	}
	// The public: no message, even asked.
	if res, _ = settingsPost(t, h, "partages", url.Values{"op": {"renvoyer"}, "dossier": {"10"}, "zid": {"99999999-9999-9999-9999-999999999999"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("renvoyer au public : %d", res.StatusCode)
	}
	if res, _ = settingsPost(t, h, "partages", url.Values{"op": {"retirer"}, "dossier": {"10"}, "zid": {"0b0c-parti"}, "prevenir": {"1"}}); !strings.Contains(res.Header.Get("Location"), "ok=partage-retire#") || len(sent) != 3 {
		t.Errorf("compte supprimé : %q %+v", res.Header.Get("Location"), sent)
	}
	// A share gone meanwhile, an unknown action, a word too long.
	for _, c := range []struct {
		form url.Values
		code int
		says string
	}{
		{url.Values{"op": {"retirer"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}}, http.StatusUnprocessableEntity, "Ce partage n’existe plus"},
		{url.Values{"op": {"retirer"}, "zid": {"zid-julien.roux@exemple.fr"}}, http.StatusUnprocessableEntity, "Ce partage n’existe plus"},
		{url.Values{"op": {"effacer"}, "dossier": {"10"}, "zid": {"0b0c-parti"}}, http.StatusBadRequest, "Action inconnue"},
		{url.Values{"op": {"retirer"}, "dossier": {"10"}, "zid": {"0b0c-parti"}, "mot": {strings.Repeat("é", maxNoteShare+1)}}, http.StatusUnprocessableEntity, "trop long"},
	} {
		if res, body := settingsPost(t, h, "partages", c.form); res.StatusCode != c.code || !strings.Contains(body, c.says) {
			t.Errorf("%v : %d %.200s", c.form, res.StatusCode, body)
		}
	}
}

// The message that cannot leave does not keep the access: it is taken back all the same, and said.
func TestSharesGivenNoticeFails(t *testing.T) {
	var sent []notice
	account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return givenStore{Store: s, sent: &sent, failing: true} })
	_ = account.Share(t.Context(), "2", "julien.roux@exemple.fr", mail.ReadRight)
	res, _ := settingsPost(t, h, "partages", url.Values{"op": {"retirer"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}, "prevenir": {"1"}})
	if !strings.Contains(res.Header.Get("Location"), "ok=partage-retire-sans-avis") {
		t.Errorf("%q", res.Header.Get("Location"))
	}
	if l, _ := account.Access(t.Context(), "2"); len(l) != 0 {
		t.Error("l'accès reste")
	}
	_ = account.Share(t.Context(), "2", "julien.roux@exemple.fr", mail.ReadRight)
	if res, _ = settingsPost(t, h, "partages", url.Values{"op": {"renvoyer"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}}); res.StatusCode < 500 {
		t.Errorf("renvoyer en échec : %d", res.StatusCode)
	}
}

// Nothing shared: the card says where a folder is shared from.
func TestSharesGivenEmpty(t *testing.T) {
	_, h := serverAccount(t)
	if _, page := get(t, h, "/ng/reglages/partages", nil); !strings.Contains(page, "Vous ne partagez aucun dossier.") {
		t.Error("carte vide")
	}
}

func TestAccessLabel(t *testing.T) {
	for _, c := range []struct {
		a      mail.Access
		label  string
		notify bool
	}{
		{mail.Access{Name: "a@exemple.fr", Type: mail.GranteeUser}, "a@exemple.fr", true},
		{mail.Access{Name: "liste@exemple.fr", Type: mail.GranteeGroup}, "liste@exemple.fr", true},
		{mail.Access{Name: "b@ailleurs.invalid", Type: mail.GranteeGuest}, "b@ailleurs.invalid", true},
		{mail.Access{Type: mail.GranteePublic}, "Public", false},
		{mail.Access{Type: mail.GranteeAll}, "Tous les utilisateurs authentifiés", false},
		{mail.Access{Name: "exemple.fr", Type: mail.GranteeDomain}, "Le domaine exemple.fr", false},
		{mail.Access{Name: "zid", Type: mail.GranteeUser, Gone: true}, "Compte ou liste absent de l’annuaire", false},
	} {
		if c.a.Label(french) != c.label || c.a.Notifiable() != c.notify {
			t.Errorf("%+v : %q %v", c.a, c.a.Label(french), c.a.Notifiable())
		}
	}
}

// A grant made in Classic that reaches the private items says so, keeps its rights chosen under
// their name, and keeps the private items when they change here.
func TestPrivateRightStays(t *testing.T) {
	var sent []notice
	account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store {
		return givenStore{Store: s, sent: &sent, extra: map[string][]mail.Access{}}
	})
	ctx := t.Context()
	if err := account.Share(ctx, "2", "julien.roux@exemple.fr", "rp"); err != nil {
		t.Fatal(err)
	}
	_, page := get(t, h, "/ng/reglages/partages", nil)
	if !strings.Contains(page, "julien.roux@exemple.fr · Lecture, éléments privés compris") || !strings.Contains(page, `<option value="r" selected>Lecture</option>`) {
		t.Errorf("%s", page)
	}
	res, _ := settingsPost(t, h, "partages", url.Values{"op": {"droits"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}, "droits": {mail.WriteRight}})
	if l, _ := account.Access(ctx, "2"); res.StatusCode != http.StatusSeeOther || len(l) != 1 || l[0].Rights != mail.WriteRight+mail.PrivateRight {
		t.Errorf("%d %+v", res.StatusCode, l)
	}
	_ = account.Share(ctx, "2", "julien.roux@exemple.fr", mail.ReadRight)
	settingsPost(t, h, "partages", url.Values{"op": {"droits"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}, "droits": {mail.WriteRight}})
	if l, _ := account.Access(ctx, "2"); len(l) != 1 || l[0].Rights != mail.WriteRight {
		t.Errorf("none added: %+v", l)
	}
	// The free and busy times, set elsewhere, stay too, whatever the role chosen, and are said.
	_ = account.Share(ctx, "2", "julien.roux@exemple.fr", "rfp")
	if _, page = get(t, h, "/ng/reglages/partages", nil); !strings.Contains(page, "julien.roux@exemple.fr · Lecture, éléments privés compris, libre/occupé compris") {
		t.Errorf("%s", page)
	}
	for _, role := range []string{mail.ManageRight, mail.ReadRight} {
		settingsPost(t, h, "partages", url.Values{"op": {"droits"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}, "droits": {role}})
		if l, _ := account.Access(ctx, "2"); len(l) != 1 || l[0].Rights != role+mail.PrivateRight+mail.FreeBusyRight {
			t.Errorf("%s : %+v", role, l)
		}
	}
}

// The free and busy times alone are said as such, not as reading.
func TestRightsText(t *testing.T) {
	for d, want := range map[string]string{"f": "Libre/occupé seulement", "fp": "Libre/occupé seulement, éléments privés compris", "rf": "Lecture, libre/occupé compris",
		"rwidxf": "Lecture et écriture, libre/occupé compris", "r": "Lecture", "rwidxa": "Gestion"} {
		if got := mail.RightsTextIn(french.T, d); got != want {
			t.Errorf("%s : %q", d, got)
		}
	}
}

// A share received that reaches the private items says so too.
func TestReceivedPrivateRight(t *testing.T) {
	if got := (ReceivedView{mail.ShareReceived{Rights: "rp"}, french}).Right(); got != "Lecture, éléments privés compris" {
		t.Error(got)
	}
	if got := (ReceivedView{mail.ShareReceived{Rights: "rwidx"}, french}).Right(); got != "Lecture et écriture" {
		t.Error(got)
	}
}

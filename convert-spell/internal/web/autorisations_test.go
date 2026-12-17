// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func rightsOf(t *testing.T, account *demo.Store) string {
	t.Helper()
	l, err := account.CalendarRights(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range l {
		s := a.Right + ":" + a.Type
		if a.Grantee != "" {
			s += ":" + a.Grantee
		}
		if a.Deny {
			s = "-" + s
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// Classic's « Autorisations »: who may see the free/busy times, who may invite. Nothing set is the
// server's default, everyone; each choice writes its ACEs, the anonymous denied explicitly but for
// everyone.
func TestCalendarRights(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/reglages/agenda", nil)
	for _, want := range []string{`id="autorisations"`, `name="dispo" value="pub" checked`, `name="invitation" value="pub" checked`,
		"Qui peut voir mes heures occupées et libres", "Qui peut m’inviter à des réunions", "les rend lisibles depuis Internet, absences comprises", "Un agenda partagé avec l’accès au libre/occupé montre aussi vos heures occupées.",
		`name="dispo" value="dom"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("carte sans %q :\n%s", want, page)
		}
	}
	if strings.Contains(page, `name="invitation" value="dom"`) || strings.Contains(page, "posées par l’administrateur") {
		t.Error("pas de domaine pour les invitations, rien d'autre de posé")
	}
	res, _ := settingsPost(t, h, "autorisations", url.Values{"dispo": {"dom"}, "invitation": {"none"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/agenda?ok=autorisations" {
		t.Fatalf("enregistrement : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if got := rightsOf(t, account); got != "-invite:all -invite:pub -viewFreeBusy:pub viewFreeBusy:dom:exemple.fr" {
		t.Errorf("droits : %s", got)
	}
	if _, page = get(t, h, "/ng/reglages/agenda?ok=autorisations", nil); !strings.Contains(page, `name="dispo" value="dom" checked`) ||
		!strings.Contains(page, `name="invitation" value="none" checked`) || !strings.Contains(page, "Autorisations enregistrées.") {
		t.Errorf("relu :\n%s", page)
	}
	// People named: the domain goes, the anonymous stays denied; the account and repeats left out.
	res, _ = settingsPost(t, h, "autorisations", url.Values{"dispo": {"usr"}, "dispo-noms": {"sarah.benali@exemple.fr\nCamille.Bernard@exemple.fr, sarah.benali@exemple.fr\nliste@exemple.fr"}, "invitation": {"none"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("personnes : %d", res.StatusCode)
	}
	if got := rightsOf(t, account); got != "-invite:all -invite:pub -viewFreeBusy:pub viewFreeBusy:usr:liste@exemple.fr viewFreeBusy:usr:sarah.benali@exemple.fr" {
		t.Errorf("personnes : %s", got)
	}
	if _, page = get(t, h, "/ng/reglages/agenda", nil); !strings.Contains(page, ">liste@exemple.fr\nsarah.benali@exemple.fr</textarea>") {
		t.Errorf("noms relus :\n%s", page)
	}
	// Back to everyone: nothing else left.
	if res, _ = settingsPost(t, h, "autorisations", url.Values{"dispo": {"pub"}, "invitation": {"pub"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if got := rightsOf(t, account); got != "invite:pub viewFreeBusy:pub" {
		t.Errorf("tout le monde : %s", got)
	}
}

// A list named is granted as one, read back among the people named, and kept as it is.
func TestCalendarRightsList(t *testing.T) {
	account, h := serverAccount(t)
	form := url.Values{"dispo": {"usr"}, "dispo-noms": {"afterwork@exemple.fr\nsarah.benali@exemple.fr"}, "invitation": {"pub"}}
	if res, _ := settingsPost(t, h, "autorisations", form); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	want := "-viewFreeBusy:pub viewFreeBusy:grp:afterwork@exemple.fr viewFreeBusy:usr:sarah.benali@exemple.fr"
	if got := rightsOf(t, account); got != want {
		t.Errorf("droits : %s", got)
	}
	if _, page := get(t, h, "/ng/reglages/agenda", nil); !strings.Contains(page, ">afterwork@exemple.fr\nsarah.benali@exemple.fr</textarea>") {
		t.Errorf("relu :\n%s", page)
	}
	if res, _ := settingsPost(t, h, "autorisations", form); res.StatusCode != http.StatusSeeOther || rightsOf(t, account) != want {
		t.Errorf("renvoyé : %d %s", res.StatusCode, rightsOf(t, account))
	}
}

// What is refused writes nothing and says why, the names typed kept.
func TestCalendarRightsRefused(t *testing.T) {
	account, h := serverAccount(t)
	for _, c := range []struct {
		form  url.Values
		code  int
		words string
	}{
		{url.Values{"dispo": {"usr"}, "dispo-noms": {"  "}, "invitation": {"pub"}}, http.StatusUnprocessableEntity, "Nommez au moins une personne ou une liste"},
		{url.Values{"dispo": {"pub"}, "invitation": {"usr"}, "invitation-noms": {"pas une adresse"}}, http.StatusUnprocessableEntity, "Cette adresse n’est pas valide : pas une adresse"},
		{url.Values{"dispo": {"usr"}, "dispo-noms": {"quelqu.un@ailleurs.invalid"}, "invitation": {"pub"}}, http.StatusUnprocessableEntity, "n’est ni un compte ni une liste de ce serveur"},
		{url.Values{"dispo": {"pub"}, "invitation": {"dom"}}, http.StatusBadRequest, ""},
		{url.Values{"dispo": {"tous"}, "invitation": {"pub"}}, http.StatusBadRequest, ""},
		{url.Values{"invitation": {"pub"}}, http.StatusBadRequest, ""},
	} {
		res, body := settingsPost(t, h, "autorisations", c.form)
		if res.StatusCode != c.code || !strings.Contains(body, c.words) {
			t.Errorf("%v : %d", c.form, res.StatusCode)
		}
		if c.code == http.StatusUnprocessableEntity && !strings.Contains(body, ">"+strings.TrimSpace(c.form.Get("dispo-noms")+c.form.Get("invitation-noms"))+"</textarea>") {
			t.Errorf("%v : saisie perdue", c.form)
		}
		if got := rightsOf(t, account); got != "" {
			t.Errorf("%v : écrit %s", c.form, got)
		}
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/reglages/autorisations", nil, url.Values{"dispo": {"none"}, "invitation": {"none"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
}

// What an administrator set is kept: a grantee not managed here stays, and is said; a domain for
// the invitations stays offered while it is in force; a permission unchanged writes nothing.
func TestCalendarRightsKept(t *testing.T) {
	account, h := serverAccount(t)
	account.SetRights([]mail.ACE{{Right: mail.RightFreeBusy, Type: "gst", Grantee: "invite@ailleurs.invalid"},
		{Right: mail.RightInvite, Type: mail.GranteeDomain, Grantee: "exemple.fr"}, {Right: mail.RightInvite, Type: mail.GranteeUser, Grantee: "admin@exemple.fr"}})
	_, page := get(t, h, "/ng/reglages/agenda", nil)
	if !strings.Contains(page, "D’autres autorisations, posées par l’administrateur, s’appliquent aussi") || !strings.Contains(page, `name="invitation" value="usr" checked`) {
		t.Fatalf("relu :\n%s", page)
	}
	account.SetRights([]mail.ACE{{Right: mail.RightFreeBusy, Type: "gst", Grantee: "invite@ailleurs.invalid"}, {Right: mail.RightInvite, Type: mail.GranteeDomain, Grantee: "exemple.fr"}})
	if _, page = get(t, h, "/ng/reglages/agenda", nil); !strings.Contains(page, `name="invitation" value="dom" checked`) {
		t.Fatalf("domaine en vigueur :\n%s", page)
	}
	if res, _ := settingsPost(t, h, "autorisations", url.Values{"dispo": {"none"}, "invitation": {"dom"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if got := rightsOf(t, account); got != "-viewFreeBusy:all -viewFreeBusy:pub invite:dom:exemple.fr viewFreeBusy:gst:invite@ailleurs.invalid" {
		t.Errorf("droits : %s", got)
	}
}

// A write that stops midway: the card shows what the server keeps, read anew, and says it did not
// go through.
func TestCalendarRightsHalfway(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	account.SetRights([]mail.ACE{{Right: mail.RightFreeBusy, Type: mail.GranteeDomain, Grantee: "exemple.fr"}, {Right: mail.RightFreeBusy, Type: mail.GranteePublic, Deny: true}})
	s, err := New(halfway{account}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	res, body := settingsPost(t, h, "autorisations", url.Values{"dispo": {"usr"}, "dispo-noms": {"sarah.benali@exemple.fr"}, "invitation": {"pub"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "L’enregistrement n’est pas allé au bout : voici ce que le serveur garde maintenant.") ||
		strings.Contains(body, "Autorisations enregistrées") || !strings.Contains(body, `name="dispo" value="usr" checked`) {
		t.Fatalf("à mi-chemin : %d\n%s", res.StatusCode, body)
	}
	// Granted, not revoked: the people named and the domain both, never more than before.
	if got := rightsOf(t, account); got != "-viewFreeBusy:pub viewFreeBusy:dom:exemple.fr viewFreeBusy:usr:sarah.benali@exemple.fr" {
		t.Errorf("droits : %s", got)
	}
}

// halfway is the demo whose server grants, then fails to revoke.
type halfway struct{ *demo.Store }

func (h halfway) WriteRights(ctx context.Context, grant, revoke []mail.ACE) error {
	if err := h.Store.WriteRights(ctx, grant, nil); err != nil {
		return err
	}
	if len(revoke) > 0 {
		return errors.New("coupé")
	}
	return nil
}

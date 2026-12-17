// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

const declineLink = "/ng/d/2/m/12/msg/12/partage/refuser"

// The card offers to decline beside adding, as long as the share is not in the list.
func TestShareNoticeOffersToDecline(t *testing.T) {
	s, h := serverAccount(t)
	_, body := get(t, h, "/ng/d/2/m/12", nil)
	for _, expected := range []string{"Refuser…", `hx-post="` + declineLink + `"`, "Refuser le partage de « Agenda » proposé par Direction",
		`name="silence" value="1" data-silence`, `name="mot"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent de la carte", expected)
		}
	}
	if err := s.Mount(t.Context(), shareReceived(t, s, "/Calendar")); err != nil {
		t.Fatal(err)
	}
	if _, body = get(t, h, "/ng/d/2/m/12", nil); strings.Contains(body, "Refuser…") {
		t.Error("un partage déjà dans la liste ne se refuse plus")
	}
	if res, _ := sendForm(t, h, declineLink, nil); res.StatusCode != http.StatusUnprocessableEntity || len(s.Declined()) != 0 {
		t.Errorf("refus d'un partage ajouté : %d, %d mail", res.StatusCode, len(s.Declined()))
	}
}

// Declined: a message tells the owner, in Classic's words with the account's note; the notice goes
// to the trash, and the share stays as it was, neither added nor taken back.
func TestDeclineShare(t *testing.T) {
	s, h := serverAccount(t)
	r := httptest.NewRequest(http.MethodPost, declineLink, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || len(s.Declined()) != 0 {
		t.Fatalf("sans jeton CSRF : code %d", w.Code)
	}
	note := "  Merci, mais <b>non</b>\r\nÀ bientôt \n"
	res, body := sendForm(t, h, declineLink, url.Values{"mot": {note}, "zid": {"zid-claire"}, "rid": {"2"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	var said struct {
		Announce string `json:"annoncer"`
	}
	if err := json.Unmarshal([]byte(res.Header.Get("HX-Trigger")), &said); err != nil || said.Announce != "Partage refusé ; un mail le dit à Direction." ||
		res.Header.Get("HX-Retarget") != "#lecture" {
		t.Errorf("en-têtes : %v", res.Header)
	}
	l := s.Declined()
	if len(l) != 1 {
		t.Fatalf("%d mails", len(l))
	}
	d := l[0]
	if d.Share.IDOwner != "zid-direction" || d.Share.IDFolder != "10" || !slices.Equal(d.To, []mail.Address{{Name: "Direction", Email: "direction@exemple.fr"}}) ||
		d.Subject != "Partage refusé: Agenda partagé par Direction" || d.Note != "Merci, mais <b>non</b>\nÀ bientôt" {
		t.Errorf("%+v", d)
	}
	for _, expected := range []string{"Refusé : Camille Bernard a refusé le partage de \"Agenda\"\n", "Propriétaire : Direction\n",
		"Bénéficiaire : Camille Bernard\n", "Rôle : Gestionnaire\n", "Actions autorisées : Afficher, Modifier, Ajouter, Supprimer\n",
		"\n*~*~*~*~*~*~*~*~*~*\nMerci, mais <b>non</b>\nÀ bientôt"} {
		if !strings.Contains(d.Text, expected) {
			t.Errorf("texte : %q absent\n%s", expected, d.Text)
		}
	}
	for _, expected := range []string{"<h1 style=\"font-size:1.3em;\">Refusé&nbsp;: Camille Bernard a refusé le partage de \"Agenda\"</h1>",
		"<td>Gestionnaire</td>", "<th align=\"right\">Notes&nbsp;:</th><td>Merci, mais &lt;b&gt;non&lt;/b&gt;<br>À bientôt</td>"} {
		if !strings.Contains(d.HTML, expected) {
			t.Errorf("HTML : %q absent\n%s", expected, d.HTML)
		}
	}
	if strings.Contains(d.HTML, "<b>non") {
		t.Error("la note s'écrit en texte dans le HTML")
	}
	if shareReceived(t, s, "/Calendar").Mounted {
		t.Error("refuser n'ajoute rien")
	}
	if strings.Contains(body, `data-conv="12"`) {
		t.Error("l'avis quitte la liste")
	}
	if _, body = get(t, h, "/ng/d/3", nil); !strings.Contains(body, `data-conv="12"`) {
		t.Error("l'avis est à la corbeille")
	}
	if res, _ = sendForm(t, h, declineLink, nil); res.StatusCode != http.StatusUnprocessableEntity || len(s.Declined()) != 1 {
		t.Errorf("un avis à la corbeille ne propose plus rien : code %d", res.StatusCode)
	}
	if res, _ = sendForm(t, h, "/ng/d/2/m/1/msg/1/partage/refuser", nil); res.StatusCode != http.StatusUnprocessableEntity || len(s.Declined()) != 1 {
		t.Errorf("un mail ordinaire : code %d", res.StatusCode)
	}
}

// Without a message, as Classic offers: the notice goes all the same, nobody is told.
func TestDeclineShareSilently(t *testing.T) {
	s, h := serverAccount(t)
	res, _ := sendForm(t, h, declineLink, url.Values{"silence": {"1"}, "mot": {"jamais envoyé"}})
	if res.StatusCode != http.StatusOK || len(s.Declined()) != 0 || !strings.Contains(res.Header.Get("HX-Trigger"), "sans mail") {
		t.Fatalf("%d, %d mail, %v", res.StatusCode, len(s.Declined()), res.Header)
	}
	if _, body := get(t, h, "/ng/d/3", nil); !strings.Contains(body, `data-conv="12"`) {
		t.Error("l'avis est à la corbeille")
	}
}

// A note past 2000 characters is refused before anything is sent or moved.
func TestDeclineShareLongNote(t *testing.T) {
	s, h := serverAccount(t)
	res, body := sendForm(t, h, declineLink, url.Values{"mot": {strings.Repeat("é", 2001)}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "2000 caractères") || len(s.Declined()) != 0 {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
	if res, _ = sendForm(t, h, declineLink, url.Values{"mot": {strings.Repeat("é", 2000)}}); res.StatusCode != http.StatusOK || len(s.Declined()) != 1 {
		t.Errorf("2000 caractères passent : %d", res.StatusCode)
	}
}

// The message goes to the owner, and to whoever sent the notice for them.
func TestDeclineMessageAddresses(t *testing.T) {
	v := ReceivedView{mail.ShareReceived{Owner: "anne@exemple.fr", Path: "/Contacts", Rights: mail.ReadRight}, french}
	me := mail.Identity{Account: "moi@exemple.fr"}
	d := declineMessage(french, v, me, "secretariat@exemple.fr", "")
	if !slices.Equal(d.To, []mail.Address{{Email: "anne@exemple.fr"}, {Email: "secretariat@exemple.fr"}}) ||
		d.Subject != "Partage refusé: Contacts partagé par anne@exemple.fr" || !strings.Contains(d.Text, "Bénéficiaire : moi@exemple.fr\n") ||
		!strings.HasSuffix(d.Text, "Rôle : Visionneur\nActions autorisées : Afficher") || strings.Contains(d.HTML, "Notes") {
		t.Errorf("%+v", d)
	}
	for _, sender := range []string{"Anne@Exemple.fr", ""} {
		if d = declineMessage(french, v, me, sender, ""); len(d.To) != 1 {
			t.Errorf("%q : le propriétaire une fois : %+v", sender, d.To)
		}
	}
}

// The role and its actions, as Classic names them from the rights.
func TestClassicRole(t *testing.T) {
	for rights, want := range map[string][2]string{
		"":       {"Aucune", "Aucune"},
		"r":      {"Visionneur", "Afficher"},
		"rwid":   {"Visionneur", "Afficher"},
		"rwidx":  {"Gestionnaire", "Afficher, Modifier, Ajouter, Supprimer"},
		"rwidxa": {"Admin", "Afficher, Modifier, Ajouter, Supprimer, Administrateur"},
		"w":      {"Aucune", "Aucune"},
	} {
		if role, actions := classicRole(french, rights); role != want[0] || actions != want[1] {
			t.Errorf("%q : %q, %q", rights, role, actions)
		}
	}
}

// The mail that declines a share is written in the language of the one who declines.
func TestDeclineMessageInEnglish(t *testing.T) {
	v := ReceivedView{mail.ShareReceived{Owner: "anne@example.test", Path: "/Contacts", Rights: mail.WriteRight}, english}
	d := declineMessage(english, v, mail.Identity{Account: "bob@example.test", Name: "Bob"}, "", "")
	if d.Subject != "Share declined: Contacts shared by anne@example.test" {
		t.Errorf("%q", d.Subject)
	}
	for _, want := range []string{"Declined: Bob declined the share of \"Contacts\"\n", "Owner: anne@example.test\n", "Role: Manager\n", "Allowed actions: View, Edit, Add, Delete"} {
		if !strings.Contains(d.Text, want) {
			t.Errorf("%q absent\n%s", want, d.Text)
		}
	}
	if !strings.Contains(d.HTML, "<th align=\"right\">Owner:</th>") {
		t.Errorf("%s", d.HTML)
	}
}

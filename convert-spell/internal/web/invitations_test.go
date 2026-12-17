// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Classic's three invitation preferences: added by themselves, the refusal to who may not invite,
// whom it goes to as the server says, and a copy elsewhere, with what leaves said.
func TestInvitations(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/reglages/agenda", nil)
	for _, want := range []string{`id="invitations"`, `name="ajout" value="1" checked`, `name="refus" value="1">`, "Le refus ne part qu’aux adresses de ce serveur.",
		"Les invitations des personnes autorisées (voir « Qui peut m’inviter ») s’ajoutent d’elles-mêmes à votre agenda, comme provisoires.",
		"Chaque invitation reçue, avec ses participants, son lieu, ses notes et ses pièces jointes, partira aussi à ces adresses."} {
		if !strings.Contains(page, want) {
			t.Fatalf("carte sans %q", want)
		}
	}
	if strings.Contains(page, "est coupé pour ce compte") {
		t.Error("le transfert est offert")
	}
	res, _ := settingsPost(t, h, "invitations", url.Values{"refus": {"1"}, "transfert": {"sarah.benali@exemple.fr\nquelqu.un@ailleurs.invalid"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/agenda?ok=invitations#invitations" {
		t.Fatalf("enregistrement : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	i, _ := account.Invitations(t.Context())
	if i.AutoAdd || !i.DeniedReply || !slices.Equal(i.ForwardTo, []string{"sarah.benali@exemple.fr", "quelqu.un@ailleurs.invalid"}) {
		t.Errorf("écrit : %+v", i)
	}
	if _, page = get(t, h, "/ng/reglages/agenda?ok=invitations", nil); !strings.Contains(page, ">sarah.benali@exemple.fr\nquelqu.un@ailleurs.invalid</textarea>") ||
		!strings.Contains(page, "Invitations enregistrées.") || !strings.Contains(page, `name="ajout" value="1">`) || !strings.Contains(page, `name="refus" value="1" checked`) {
		t.Errorf("relu :\n%s", page)
	}
	for targets, sentence := range map[string]string{mail.DeniedSameDomain: "Le refus ne part qu’aux adresses de votre domaine.", mail.DeniedAll: "Le refus part à tout expéditeur, même extérieur."} {
		account.SetDeniedTargets(targets)
		if _, page = get(t, h, "/ng/reglages/agenda", nil); !strings.Contains(page, sentence) {
			t.Errorf("%s : phrase absente", targets)
		}
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/reglages/invitations", nil, url.Values{"ajout": {"1"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
}

// What is refused writes nothing and says why, the typed kept.
func TestInvitationsRefused(t *testing.T) {
	account, h := serverAccount(t)
	for typed, words := range map[string]string{"camille.bernard@exemple.fr": "ne peuvent pas être transférées à ce compte lui-même",
		"pas une adresse": "Ce n’est pas une adresse : pas."} {
		res, body := settingsPost(t, h, "invitations", url.Values{"ajout": {"1"}, "transfert": {typed}})
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, words) || !strings.Contains(body, ">"+typed+"</textarea>") {
			t.Errorf("%q : %d", typed, res.StatusCode)
		}
	}
	if i, _ := account.Invitations(t.Context()); len(i.ForwardTo) != 0 || !i.AutoAdd {
		t.Errorf("écrit : %+v", i)
	}
}

// The mail's forwarding off, the outside addresses already there are said and stay until taken
// out; a new one is refused, one of the domain goes.
func TestInvitationsForwardingOff(t *testing.T) {
	account, h := serverAccount(t)
	account.SetForwardInvites([]string{"quelqu.un@ailleurs.invalid"})
	account.OfferForwarding(false)
	_, page := get(t, h, "/ng/reglages/agenda", nil)
	if !strings.Contains(page, "Le transfert du courrier est coupé pour ce compte : seules les adresses de votre domaine sont acceptées.") ||
		!strings.Contains(page, "posées avant que le transfert ne soit coupé : quelqu.un@ailleurs.invalid.") {
		t.Fatalf("carte :\n%s", page)
	}
	res, body := settingsPost(t, h, "invitations", url.Values{"transfert": {"quelqu.un@ailleurs.invalid\nautre@ailleurs.invalid"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Refusée : autre@ailleurs.invalid.") {
		t.Errorf("nouvelle adresse extérieure : %d", res.StatusCode)
	}
	if res, _ = settingsPost(t, h, "invitations", url.Values{"transfert": {"quelqu.un@ailleurs.invalid\nsarah.benali@exemple.fr"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("gardée : %d", res.StatusCode)
	}
	if res, _ = settingsPost(t, h, "invitations", url.Values{"transfert": {"sarah.benali@exemple.fr"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("retirée : %d", res.StatusCode)
	}
	if i, _ := account.Invitations(t.Context()); !slices.Equal(i.ForwardTo, []string{"sarah.benali@exemple.fr"}) {
		t.Errorf("reste : %v", i.ForwardTo)
	}
	if _, page = get(t, h, "/ng/reglages/agenda", nil); strings.Contains(page, "posées avant que le transfert") {
		t.Error("plus rien de gardé")
	}
}

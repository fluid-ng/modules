// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestFilterFromMail(t *testing.T) {
	from := mail.Message{From: "Qonto", Email: "banque@exemple.fr", FolderID: "2"}
	if c, name, sent := filterFromMail(french, &from); c.Field != mail.FieldFrom || c.Value != "banque@exemple.fr" || name != "Messages de Qonto" || sent {
		t.Errorf("%+v %q %v", c, name, sent)
	}
	list := from
	list.ListID = "lettre.exemple.fr"
	if c, name, sent := filterFromMail(french, &list); c.Field != mail.FieldHeader || c.Header != "List-Id" || c.Value != "lettre.exemple.fr" || name != "Liste lettre.exemple.fr" || sent {
		t.Errorf("%+v %q %v", c, name, sent)
	}
	out := mail.Message{From: "Moi", Email: "moi@exemple.fr", FolderID: mail.FolderSent, ListTo: []mail.Address{{Name: "Compta", Email: "compta@exemple.fr"}}}
	if c, name, sent := filterFromMail(french, &out); c.Field != mail.FieldTo || c.Value != "compta@exemple.fr" || name != "Messages à Compta" || !sent {
		t.Errorf("%+v %q %v", c, name, sent)
	}
	long := mail.Message{From: strings.Repeat("é", 200), Email: "a@exemple.fr"}
	if _, name, _ := filterFromMail(french, &long); len([]rune(name)) != 128 {
		t.Errorf("%d", len([]rune(name)))
	}
}

func TestRuleFromMailForm(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/palette?mode=plus&dossier=2&conv=2", nil)
	if !strings.Contains(body, `href="/ng/reglages/regles/modifier?fil=2&amp;conv=2"`) {
		t.Fatalf("action absente :\n%s", body)
	}
	if _, body = get(t, h, "/ng/palette?mode=plus&dossier=2&conv=2,3", nil); strings.Contains(body, "Créer un filtre") {
		t.Error("une sélection n'a pas de mail d'où partir")
	}
	_, body = get(t, h, "/ng/reglages/regles/modifier?fil=2&conv=2", nil)
	for _, x := range []string{`value="Messages de Comptabilité"`, `value="compta@exemple.fr"`, `href="/ng/d/2/m/2"`, "Retour au mail"} {
		if !strings.Contains(body, x) {
			t.Errorf("%q absent", x)
		}
	}
	if !strings.Contains(body, `<input type="hidden" name="sens" value="">`) {
		t.Error("un mail reçu donne un filtre sur le courrier reçu")
	}
}

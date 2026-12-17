// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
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

func forwardForm(addresses string, noCopy, confirmed bool) url.Values {
	f := url.Values{"adresses": {addresses}}
	if noCopy {
		f.Set("sans-copie", "1")
	}
	if confirmed {
		f.Set("confirme", "1")
	}
	return f
}

// A new address waits for its confirmation, which names it; confirmed, it is written. The same
// address again saves at once; dropping the local copy asks again; no address stops it all.
func TestForwarding(t *testing.T) {
	account, h := serverAccount(t)
	if _, body := get(t, h, "/ng/reglages/transfert", nil); !strings.Contains(body, "Faire suivre une copie à") || !strings.Contains(body, "100 au plus") {
		t.Error("section")
	}
	res, body := sendForm(t, h, "/ng/reglages/transfert", forwardForm("relais@exemple.org", false, false))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer le transfert") || !strings.Contains(body, "<li><strong>relais@exemple.org</strong></li>") ||
		!strings.Contains(body, `name="confirme" value="1"`) || strings.Contains(body, "Aucune copie ne restera") {
		t.Fatalf("confirmation : %d", res.StatusCode)
	}
	if f, _ := account.Forwarding(t.Context()); len(f.Addresses) != 0 {
		t.Fatalf("écrit avant la confirmation : %+v", f)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/transfert", forwardForm("relais@exemple.org", false, true)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirmé : %d", res.StatusCode)
	}
	if f, _ := account.Forwarding(t.Context()); !slices.Equal(f.Addresses, []string{"relais@exemple.org"}) || f.NoLocalCopy {
		t.Errorf("écrit : %+v", f)
	}
	if _, body = get(t, h, "/ng/reglages/transfert", nil); !strings.Contains(body, `value="relais@exemple.org"`) {
		t.Error("relu")
	}
	if res, _ := sendForm(t, h, "/ng/reglages/transfert", forwardForm("RELAIS@exemple.org", false, false)); res.StatusCode != http.StatusSeeOther {
		t.Errorf("même adresse : %d", res.StatusCode)
	}
	res, body = sendForm(t, h, "/ng/reglages/transfert", forwardForm("relais@exemple.org", true, false))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Aucune copie ne restera dans cette boîte") || !strings.Contains(body, `name="sans-copie" value="1"`) {
		t.Errorf("sans copie : %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/transfert", forwardForm("relais@exemple.org", true, true)); res.StatusCode != http.StatusSeeOther {
		t.Fatal("sans copie confirmé")
	}
	if f, _ := account.Forwarding(t.Context()); !f.NoLocalCopy {
		t.Error("la copie est gardée")
	}
	if res, _ := sendForm(t, h, "/ng/reglages/transfert", forwardForm("", true, false)); res.StatusCode != http.StatusSeeOther {
		t.Fatal("arrêt")
	}
	if f, _ := account.Forwarding(t.Context()); len(f.Addresses) != 0 || f.NoLocalCopy {
		t.Errorf("arrêt : %+v", f)
	}
}

// What is refused, even confirmed, and says why; what was typed stays.
func TestForwardingRefusals(t *testing.T) {
	account, h := serverAccount(t)
	for want, form := range map[string]url.Values{
		"ce compte lui-même : camille.bernard@exemple.fr": forwardForm("camille.bernard@exemple.fr", false, true),
		"Ce n’est pas une adresse : pas-une-adresse.":     forwardForm("relais@exemple.org pas-une-adresse", true, true),
	} {
		res, body := sendForm(t, h, "/ng/reglages/transfert", form)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, want) || !strings.Contains(body, `value="`+form.Get("adresses")+`"`) {
			t.Errorf("%s : %d", want, res.StatusCode)
		}
	}
	if f, _ := account.Forwarding(t.Context()); len(f.Addresses) != 0 {
		t.Errorf("rien d'écrit : %+v", f)
	}
}

// noForwarding is the demo under a class of service without forwarding.
type noForwarding struct{ *demo.Store }

func (n noForwarding) Forwarding(ctx context.Context) (mail.Forwarding, error) {
	f, err := n.Store.Forwarding(ctx)
	f.Enabled = false
	return f, err
}

func TestForwardingNotOffered(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	s, err := New(noForwarding{account}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	if _, body := get(t, h, "/ng/reglages/transfert", nil); !strings.Contains(body, "n’est pas offert à ce compte") || strings.Contains(body, `name="adresses"`) {
		t.Error("offert")
	}
	if res, _ := sendForm(t, h, "/ng/reglages/transfert", forwardForm("relais@exemple.org", false, true)); res.StatusCode != http.StatusForbidden {
		t.Errorf("écriture : %d", res.StatusCode)
	}
	if f, _ := account.Forwarding(t.Context()); len(f.Addresses) != 0 {
		t.Errorf("écrit : %+v", f)
	}
}

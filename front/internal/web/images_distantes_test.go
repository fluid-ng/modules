// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Réglages › Général › Images distantes: blocked but for the trusted senders, the server's default;
// written for Classic too, refused unknown. The card says where shown images come from.
func TestRemoteImagesSetting(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(page, `name="images" value="confiance" checked`) || !strings.Contains(page, "viennent directement de leur serveur") {
		t.Fatal("carte absente, sans le défaut du serveur, ou sans dire d'où viennent les images")
	}
	res, _ := settingsPost(t, h, "images", url.Values{"images": {"toujours"}})
	p, _ := account.ImagePolicy(t.Context())
	if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/reglages/general?ok=images") || !p.Always {
		t.Fatalf("enregistrement : %d %q %+v", res.StatusCode, res.Header.Get("Location"), p)
	}
	if _, page = get(t, h, "/ng/reglages/general?ok=images", nil); !strings.Contains(page, `name="images" value="toujours" checked`) ||
		!strings.Contains(page, "Images distantes enregistrées.") {
		t.Error("relu sans le choix enregistré")
	}
	if res, _ = settingsPost(t, h, "images", url.Values{"images": {"TRUE"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("choix inconnu : %d", res.StatusCode)
	}
	if p, _ = account.ImagePolicy(t.Context()); !p.Always {
		t.Error("un refus a écrit")
	}
	if res, _ = settingsPost(t, h, "images", url.Values{"images": {"confiance"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("retour : %d", res.StatusCode)
	}
	if p, _ = account.ImagePolicy(t.Context()); p.Always {
		t.Error("retour non écrit")
	}

	// With the image proxy, the card says the images go through it.
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.images = loopbackProxy(t, nil)
	if _, page = get(t, s.Handler(), "/ng/reglages/general", nil); !strings.Contains(page, "passent par le serveur du webmail") ||
		strings.Contains(page, "viennent directement de leur serveur") {
		t.Error("avec le proxy, la carte doit le dire")
	}
}

// unreadableImages cannot read the account's image preferences.
type unreadableImages struct{ *demo.Store }

func (unreadableImages) ImagePolicy(context.Context) (mail.ImagePolicy, error) {
	return mail.ImagePolicy{}, errors.New("GetPrefs refusé")
}

// « Toujours » shows every sender's images at once, without the banner. Never in the junk folder,
// where even a trusted sender's wait for a click, as in Classic; nor when the preferences cannot
// be read, and the card is then left out.
func TestRemoteImagesAlways(t *testing.T) {
	account, h := serverAccount(t)
	conv, msg, email := messageHTMLDemo(t, account)
	shown := func(h http.Handler, folder string) (banner, images bool) {
		base := "/ng/d/" + folder + "/m/" + conv
		_, page := get(t, h, base, nil)
		res, body := get(t, h, base+"/msg/"+msg+"/corps", nil)
		return strings.Contains(page, "Toujours pour "+email), strings.Contains(res.Header.Get("Content-Security-Policy"), "https:") && strings.Contains(body, "pixel.png")
	}
	if banner, images := shown(h, "2"); !banner || images {
		t.Fatalf("par défaut : bandeau %v, images %v", banner, images)
	}
	if err := account.WriteDisplayImages(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if banner, images := shown(h, "2"); banner || !images {
		t.Errorf("toujours : bandeau %v, images %v", banner, images)
	}

	if err := account.Act(t.Context(), conv, mail.Spam, ""); err != nil {
		t.Fatal(err)
	}
	if banner, images := shown(h, mail.FolderSpam); !banner || images {
		t.Errorf("indésirable, toujours : bandeau %v, images %v", banner, images)
	}
	if err := account.WriteDisplayImages(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if err := account.AddTrustedSender(t.Context(), email); err != nil {
		t.Fatal(err)
	}
	if banner, images := shown(h, mail.FolderSpam); !banner || images {
		t.Errorf("indésirable, de confiance : bandeau %v, images %v", banner, images)
	}

	if err := account.Act(t.Context(), conv, mail.NotSpam, ""); err != nil {
		t.Fatal(err)
	}
	if banner, images := shown(h, "2"); banner || !images {
		t.Fatalf("de confiance : bandeau %v, images %v", banner, images)
	}
	s, err := New(unreadableImages{account}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if banner, images := shown(s.Handler(), "2"); !banner || images {
		t.Errorf("illisibles : bandeau %v, images %v", banner, images)
	}
	if _, page := get(t, s.Handler(), "/ng/reglages/general", nil); strings.Contains(page, `id="images"`) {
		t.Error("carte proposée sans le réglage lu")
	}
}

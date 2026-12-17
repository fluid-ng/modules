// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func sendToSelf(t *testing.T, h http.Handler, subject, priority string) {
	t.Helper()
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"camille.bernard@exemple.fr|Camille Bernard"}, "objet": {subject},
		"format": {"html"}, "corps": {"<p>Vite</p>"}, "priorite": {priority}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
}

func importanceOf(t *testing.T, account mail.Store, subject string) mail.Importance {
	t.Helper()
	l, err := account.Search(t.Context(), subject, 10)
	if err != nil || len(l) == 0 {
		t.Fatalf("%s : %v", subject, err)
	}
	return l[0].Importance
}

// Where the class of service offers it: the composer chooses it, the message goes out with it, a
// draft keeps it, the list and the reading pane show it.
func TestPriority(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true", "Accept-Language": "fr"})
	if !strings.Contains(body, `<select name="priorite"><option value="">normale</option>`) {
		t.Error("rédaction : pas de priorité")
	}
	sendToSelf(t, h, "Urgent rapport", "haute")
	if p := importanceOf(t, account, "Urgent rapport"); p != mail.ImportanceHigh {
		t.Errorf("envoyé : %q", p)
	}
	sendToSelf(t, h, "Pas pressé", "n'importe")
	if p := importanceOf(t, account, "Pas pressé"); p != mail.ImportanceNormal {
		t.Errorf("valeur inconnue : %q", p)
	}
	res, _ := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"objet": {"Plus tard"}, "format": {"html"}, "corps": {"<p>x</p>"}, "priorite": {"basse"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("brouillon : %d", res.StatusCode)
	}
	draft := importanceOf(t, account, "Plus tard")
	if draft != mail.ImportanceLow {
		t.Errorf("brouillon : %q", draft)
	}
	_, page := get(t, h, "/ng/d/2", nil)
	if !strings.Contains(page, `data-csrf="`) || !strings.Contains(page, " data-priorite ") ||
		strings.Count(page, `<span class="i-priorite" title="Priorité haute" aria-hidden="true">!</span>`) < 2 {
		t.Error("liste : la priorité n'y est pas")
	}
	if _, page = get(t, h, "/ng/d/2/m/2", nil); !strings.Contains(page, `<span class="chip chip-priorite">Priorité haute</span>`) {
		t.Error("lecture : la priorité n'y est pas")
	}
	sendToSelf(t, h, "Quand tu peux", "basse")
	l, _ := account.Search(t.Context(), "Quand tu peux", 1)
	if _, page = get(t, h, "/ng/d/2", nil); !strings.Contains(page, `<span class="i-priorite i-basse" title="Priorité basse" aria-hidden="true">↓</span>`) {
		t.Error("liste : la priorité basse n'y est pas")
	}
	if _, page = get(t, h, "/ng/d/2/m/"+l[0].ID, nil); !strings.Contains(page, `<span class="chip">Priorité basse</span>`) {
		t.Error("lecture : la priorité basse n'y est pas")
	}
	_, page = submit(t, h, http.MethodGet, "/ng/d/2", map[string]string{cookieView: "message"}, nil, nil)
	if !strings.Contains(page, `<span class="i-priorite" title="Priorité haute" aria-hidden="true">!</span>`) {
		t.Error("liste par message : la priorité n'y est pas")
	}
}

// The draft reopened shows its own priority.
func TestPriorityDraftReopened(t *testing.T) {
	account, h := serverAccount(t)
	if res, _ := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"objet": {"À finir"}, "format": {"html"}, "corps": {"<p>x</p>"}, "priorite": {"haute"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("brouillon : %d", res.StatusCode)
	}
	l, _ := account.Search(t.Context(), "À finir", 1)
	_, body := get(t, h, "/ng/nouveau?type=brouillon&m="+l[0].ID, map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, `<option value="haute" selected>haute</option>`) {
		t.Error("le brouillon perd sa priorité")
	}
	if res, _ := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"objet": {"Sans hâte"}, "format": {"html"}, "corps": {"<p>x</p>"}, "priorite": {"basse"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("brouillon : %d", res.StatusCode)
	}
	l, _ = account.Search(t.Context(), "Sans hâte", 1)
	if _, body = get(t, h, "/ng/nouveau?type=brouillon&m="+l[0].ID, map[string]string{"HX-Request": "true"}); !strings.Contains(body, `<option value="basse" selected>basse</option>`) {
		t.Error("le brouillon perd sa priorité basse")
	}
}

// noPriority is the demo under a class of service without priority.
type noPriority struct{ *demo.Store }

func (n noPriority) Info(ctx context.Context) (mail.Info, error) {
	i, err := n.Store.Info(ctx)
	i.Priority = false
	return i, err
}

// Without it, as in Classic: nothing to choose, nothing sent with one, nothing in the list; the
// reading pane still says what a message received carries.
func TestPriorityNotOffered(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	s, err := New(noPriority{account}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	if _, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"}); strings.Contains(body, `name="priorite"`) {
		t.Error("rédaction : priorité offerte")
	}
	sendToSelf(t, h, "Forcé", "haute")
	if p := importanceOf(t, account, "Forcé"); p != mail.ImportanceNormal {
		t.Errorf("envoyé avec : %q", p)
	}
	if _, page := get(t, h, "/ng/d/2", nil); strings.Contains(page, " data-priorite ") {
		t.Error("liste : priorité montrée")
	}
	if _, page := get(t, h, "/ng/d/2/m/2", nil); !strings.Contains(page, "Priorité haute</span>") {
		t.Error("lecture : la priorité reçue doit rester dite")
	}
}

// The words of the choice are translated: in English the composer says normal, high and low, none of the French words they
// are written with in the form (the values sent are the same in both).
func TestThePriorityChoiceSpeaksTheLanguageOfThePage(t *testing.T) {
	_, h := serverAccount(t)
	option := regexp.MustCompile(`<option value="([^"]*)"[^>]*>([^<]*)</option>`)
	for lang, want := range map[string][]string{"en": {"normal", "high", "low"}, "fr": {"normale", "haute", "basse"}} {
		_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true", "Accept-Language": lang})
		i := strings.Index(body, `<select name="priorite">`)
		if i < 0 {
			t.Fatalf("%s : no priority", lang)
		}
		j := strings.Index(body[i:], "</select>")
		var got, values []string
		for _, m := range option.FindAllStringSubmatch(body[i:i+j], -1) {
			values, got = append(values, m[1]), append(got, m[2])
		}
		if strings.Join(got, ",") != strings.Join(want, ",") || strings.Join(values, ",") != ",haute,basse" {
			t.Errorf("%s : the options say %v for the values %v, want %v", lang, got, values, want)
		}
	}
}

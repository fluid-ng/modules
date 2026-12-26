// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// listed is a source whose list of points is what the test says, as a core's is: the pages draw their places from it (and from nothing else).
type listed struct {
	*demo.Store
	hooks func(typ, id string) ([]mail.Hook, error)
}

func (l *listed) Hooks(_ context.Context, typ, id string) ([]mail.Hook, error) {
	return l.hooks(typ, id)
}

const noPlace = `plugin-panneau|data-plugin-ouvre|data-plugin-menu|plugins/panneaux|plugins/menu`

func places(t *testing.T, page string) (button, panel, menu bool) {
	t.Helper()
	return strings.Contains(page, "data-plugin-ouvre"), strings.Contains(page, `id="plugin-panneau"`), strings.Contains(page, "data-plugin-menu")
}

// The places of the plugins follow what the core lists for the account now (n256): a core that serves none (« not offered ») or lists none
// draws no button, no panel and no place in the menu of a message; a panel point alone gives the button, the panel and the place; a message action
// alone gives the place but not the button.
func TestPluginPlacesFollowTheCoreList(t *testing.T) {
	panel := mail.Hook{Plugin: "kanban", Hook: "board", Point: mail.HookPanel, Title: "Kanban"}
	action := mail.Hook{Plugin: "kanban", Hook: "create-task", Point: mail.HookMessageAction, Title: "Create a task"}
	for name, c := range map[string]struct {
		list               func(typ, id string) ([]mail.Hook, error)
		button, pane, menu bool
	}{
		"the core serves no route": {func(string, string) ([]mail.Hook, error) { return nil, mail.ErrNotOffered }, false, false, false},
		"an empty list":            {func(string, string) ([]mail.Hook, error) { return nil, nil }, false, false, false},
		"a failure":                {func(string, string) ([]mail.Hook, error) { return nil, context.DeadlineExceeded }, false, false, false},
		"a point the page does not know": {func(string, string) ([]mail.Hook, error) {
			return []mail.Hook{{Plugin: "x", Hook: "y", Point: "list.badge", Title: "Badge"}}, nil
		}, false, false, false},
		"a panel": {func(typ, _ string) ([]mail.Hook, error) { return []mail.Hook{panel}, nil }, true, true, true},
		"a message action only": {func(typ, _ string) ([]mail.Hook, error) {
			if typ == "" {
				return nil, nil // nothing that needs no message
			}
			return []mail.Hook{action}, nil
		}, false, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			h := hooksServer(t, &listed{Store: demoStore(), hooks: c.list})
			for _, target := range []string{"/ng/d/2/m/3", "/ng/", "/ng/d/2"} {
				res, page := get(t, h, target, nil)
				if res.StatusCode != 200 {
					t.Fatalf("%s : %d", target, res.StatusCode)
				}
				button, pane, menu := places(t, page)
				if target != "/ng/d/2/m/3" {
					menu = c.menu // the list of a folder draws no message
				}
				if button != c.button || pane != c.pane || menu != c.menu {
					t.Errorf("%s : bouton %v panneau %v menu %v, attendu %v %v %v", target, button, pane, menu, c.button, c.pane, c.menu)
				}
			}
			// A message opened from the folded ones of a conversation (htmx) has the place of the plugins as the others do (N197).
			_, conv := get(t, h, "/ng/d/2/m/3", nil)
			msg := regexp.MustCompile(`/ng/d/2/m/3/msg/([A-Za-z0-9_-]+)`).FindStringSubmatch(conv)
			if msg == nil {
				t.Fatal("la conversation n'a pas de message à déplier")
			}
			res, page := get(t, h, "/ng/d/2/m/3/msg/"+msg[1], map[string]string{"HX-Request": "true"})
			if res.StatusCode != 200 || strings.Contains(page, "data-plugin-menu") != c.menu {
				t.Errorf("message déplié : %d, place du menu %v, attendu %v", res.StatusCode, strings.Contains(page, "data-plugin-menu"), c.menu)
			}
		})
	}
}

// openingHolds is a source whose relay holds the call until the plugin has opened its answer: InvokeHook returns late, and with a stream once the
// caller has gone (which the page must close).
type openingHolds struct {
	*demo.Store
	late   atomic.Int32
	closed atomic.Int32
}

type lateStream struct{ o *openingHolds }

func (s lateStream) Next(ctx context.Context) (mail.HookEvent, error) {
	return mail.HookEvent{}, context.Canceled
}
func (s lateStream) Close() error { s.o.closed.Add(1); return nil }

func (o *openingHolds) InvokeHook(ctx context.Context, _ mail.HookCall) (mail.HookStream, error) {
	<-ctx.Done()
	o.late.Add(1)
	return lateStream{o}, nil
}

// The wait for the first octet runs from the call, not from its return (n117): a relay that holds the call is cut at the first-octet delay, not at
// the end of the whole answer, and a stream that comes back after is closed.
func TestPluginFirstOctetIsWaitedForFromTheCall(t *testing.T) {
	src := &openingHolds{Store: demoStore()}
	s, h := hooksServerOf(t, src)
	s.hookTimes = hookTimes{first: 150 * time.Millisecond, total: time.Minute, throttle: 0, ping: time.Hour}
	start := time.Now()
	res, raw := postScript(t, h, "/ng/plugins/kanban/board", email31)
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode, raw)
	}
	fs := frames(t, raw)
	body := assemble(t, fs)
	if last := fs[len(fs)-1]; last.Event != "probleme" || !strings.Contains(body, "Le plugin n’a pas répondu à temps.") {
		t.Errorf("%s", body)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("coupé à %v, pas à la borne du premier octet", d)
	}
	deadline := time.Now().Add(2 * time.Second)
	for src.closed.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if src.closed.Load() != 1 {
		t.Errorf("le flux qui revient après l'abandon est fermé : %d", src.closed.Load())
	}
}

// A call after the session has ended gets what the page's script reads (n116): a 401 with the challenge and HX-Redirect to sign-in, under the
// prefix; a plain POST gets the redirection, which fetch follows (res.redirected). Both lead to sign-in, never to the panel.
func TestPluginCallAfterTheSessionEnded(t *testing.T) {
	h, _ := serverSession(t)
	form := url.Values{"type": {"Email"}, "id": {"3"}}
	res, _ := submit(t, h, http.MethodPost, "/ng/plugins/kanban/board", map[string]string{cookieCSRF: tokenCSRFTest}, form,
		map[string]string{"X-CSRF-Token": tokenCSRFTest, "X-Front": "1", "Accept": "text/event-stream"})
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("HX-Redirect") != "/ng/connexion" || res.Header.Get("WWW-Authenticate") != `Session realm="webmail"` {
		t.Errorf("401 nu : %d, HX-Redirect %q, défi %q", res.StatusCode, res.Header.Get("HX-Redirect"), res.Header.Get("WWW-Authenticate"))
	}
	res, _ = submit(t, h, http.MethodPost, "/ng/plugins/kanban/board", map[string]string{cookieCSRF: tokenCSRFTest}, form,
		map[string]string{"X-CSRF-Token": tokenCSRFTest})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/connexion" {
		t.Errorf("redirection : %d vers %q", res.StatusCode, res.Header.Get("Location"))
	}
}

// The script of the panel leads to sign-in on both: it is in static/plugins.js (res.redirected, and a 401 with a path under the prefix in HX-Redirect).
func TestPluginScriptLeadsToSignIn(t *testing.T) {
	_, js := get(t, hooksServer(t, demoStore()), "/ng/static/plugins.js", nil)
	for _, want := range []string{"res.redirected", "res.status === 401", "HX-Redirect"} {
		if !strings.Contains(js, want) {
			t.Errorf("plugins.js ne lit pas %q", want)
		}
	}
}

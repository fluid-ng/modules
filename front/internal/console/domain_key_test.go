// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"bytes"
	"context"
	"html"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

// The private DKIM key of a domain never leaves the console. The client drops it as it reads it
// (internal/zimbra); here a fake directory puts it all the same in every answer about a domain, and no page,
// header, audit line nor log may carry it, for a global administrator and for a delegated one.

const keyMark = "CLEPRIVEEDKIM603"

type leaky struct{ admin.Directory }

func marked(d *admin.Domain) *admin.Domain {
	if d == nil {
		return nil
	}
	out := *d
	out.Attrs = d.Attrs.Clone()
	if out.Attrs == nil {
		out.Attrs = admin.Attrs{}
	}
	out.Attrs["DKIMKey"] = []string{"-----BEGIN RSA PRIVATE KEY-----\n" + keyMark}
	return &out
}

func (l leaky) Domain(ctx context.Context, name string) (*admin.Domain, error) {
	d, err := l.Directory.Domain(ctx, name)
	return marked(d), err
}

func (l leaky) Domains(ctx context.Context) ([]admin.Domain, error) {
	ds, err := l.Directory.Domains(ctx)
	out := make([]admin.Domain, len(ds))
	for i := range ds {
		out[i] = *marked(&ds[i])
	}
	return out, err
}

func (l leaky) CreateDomain(ctx context.Context, name string, a admin.Attrs) (*admin.Domain, error) {
	d, err := l.Directory.CreateDomain(ctx, name, a)
	return marked(d), err
}

func (l leaky) ModifyDomain(ctx context.Context, id string, a admin.Attrs) (*admin.Domain, error) {
	d, err := l.Directory.ModifyDomain(ctx, id, a)
	return marked(d), err
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

var ownLink = regexp.MustCompile(`(?:href|hx-get|action)="(/ngadmin/[^"#]*)"`)

func TestDomainKeyNeverLeaves(t *testing.T) {
	for _, c := range []struct{ who, domain string }{
		{"admin@exemple.test", "exemple.test"},
		{"domaine@filiale.test", "filiale.test"},
	} {
		t.Run(c.who, func(t *testing.T) {
			logs := &lockedBuffer{}
			log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			path := filepath.Join(t.TempDir(), "audit.jsonl")
			a, err := OpenAudit(path, log)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { a.Close() })
			sp := &spy{Directory: leaky{demo.New(time.Now())}}
			s, err := New(sp, "/ngadmin", a, log, true)
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(s.Handler())
			t.Cleanup(srv.Close)
			jar, _ := cookiejar.New(nil)
			h := &harness{t: t, srv: srv, spy: sp, audit: path, server: s, client: &http.Client{Jar: jar,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
			h.client.Transport = acceptLanguage{h}
			h.withACME() // the card on how the mail is received, and the key made
			h.signIn(c.who)
			if d, err := sp.Domain(admin.WithToken(context.Background(), h.sessionToken()), c.domain); err != nil || !strings.Contains(d.Attrs.Get("DKIMKey"), keyMark) {
				t.Fatalf("le faux annuaire ne donne pas la clé : %v", err)
			}
			clean := func(what string, res *http.Response, body string) {
				t.Helper()
				if strings.Contains(body, keyMark) || strings.Contains(body, "PRIVATE KEY") {
					t.Errorf("la clé sort par %s", what)
				}
				for n, v := range res.Header {
					if strings.Contains(strings.Join(v, " "), keyMark) {
						t.Errorf("la clé sort par l'en-tête %s de %s", n, what)
					}
				}
			}
			// Every page a link, a form or a fragment leads to, from the list and the domain's page.
			dom := "/ngadmin/domaines/" + c.domain
			todo := []string{"/ngadmin/domaines", dom, dom + "/nouveau", dom + "/listes", dom + "/droits", dom + "/appareils",
				"/ngadmin/domaines/absent.test", "/ngadmin/recherche?q=" + c.domain}
			seen := map[string]bool{}
			pages := 0
			for len(todo) > 0 && pages < 600 {
				p := todo[0]
				todo = todo[1:]
				if seen[p] || strings.Contains(p, "deconnexion") {
					continue
				}
				seen[p] = true
				res, body := h.get(p)
				pages++
				clean("GET "+p, res, body)
				for _, m := range ownLink.FindAllStringSubmatch(body, -1) {
					todo = append(todo, html.UnescapeString(m[1]))
				}
			}
			if !seen[dom+"/mail-check"] {
				t.Error("le bloc du courrier n'a pas été lu")
			}
			if pages < 20 {
				t.Fatalf("%d pages seulement", pages)
			}
			t.Logf("%d pages lues", pages)
			// The forms about a domain: accepted, refused, and one that asks for the key by its name.
			tok := h.csrf(dom)
			for _, f := range []struct {
				path string
				form url.Values
			}{
				{dom, url.Values{"champs": {"description"}, "description": {"une autre"}}},
				{dom, url.Values{"champs": {"description etat DKIMKey"}, "description": {"x"}, "etat": {"inconnu"}, "DKIMKey": {"y"}}},
				{dom, url.Values{"champs": {"maxcomptes"}, "maxcomptes": {"-4"}}},
				{"/ngadmin/domaines", url.Values{"nom": {"neuf.test"}, "description": {"neuf"}}},
				{"/ngadmin/domaines", url.Values{"nom": {c.domain}}},
				{dom + "/comptes", url.Values{"nom": {""}}},
				{dom + "/dkim", url.Values{}},
				{dom + "/supprimer", url.Values{}},
			} {
				f.form.Set("csrf", tok)
				res, body := h.post(f.path, f.form)
				clean("POST "+f.path+" "+f.form.Get("champs"), res, body)
				if to := res.Header.Get("Location"); strings.HasPrefix(to, "/ngadmin/") {
					res, body := h.get(to)
					clean("GET "+to, res, body)
				}
			}
			audit := h.auditLines()
			if !strings.Contains(audit, "domain.modify") {
				t.Error("aucune modification de domaine au journal : l'essai ne prouve rien")
			}
			if strings.Contains(audit, keyMark) || strings.Contains(audit, "DKIMKey") {
				t.Error("la clé est au journal d'audit")
			}
			if l := logs.String(); strings.Contains(l, keyMark) || strings.Contains(l, "DKIMKey") {
				t.Error("la clé est au journal du processus")
			}
		})
	}
}

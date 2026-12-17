// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/frontapi"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// provisional makes the webmail's first step of a login: the password, which the gateway never
// sees, for a provisional token.
func provisional(t *testing.T, d *mailboxd) string {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	a, _ := d.auth(map[string]any{"account": map[string]any{"_content": d.name},
		"password": map[string]any{"_content": mboxPassword}}).(map[string]any)
	toks, _ := a["authToken"].([]any)
	if len(toks) != 1 || a["twoFactorAuthRequired"] == nil {
		t.Fatalf("no provisional token: %v", a)
	}
	tok, _ := toks[0].(map[string]any)["_content"].(string)
	return tok
}

// userSession is the session the webmail holds for the user.
func userSession(d *mailboxd) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.token("session")
}

// liveSessions lists the sessions of the ordinary port not ended.
func liveSessions(d *mailboxd) []string {
	return slices.DeleteFunc(d.live(), func(tok string) bool { return !strings.HasPrefix(tok, "session-") })
}

// acts are the audit log's lines of that action.
func acts(t *testing.T, path, action string) []audit.Event {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []audit.Event
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		var e audit.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

// checkActs checks an act's lines go by pairs, intention then result under one identifier, the
// webmail's, the account's, from the browser's address, with these results.
func checkActs(t *testing.T, lines []audit.Event, results ...string) {
	t.Helper()
	if len(lines) != 2*len(results) {
		t.Fatalf("%+v", lines)
	}
	for i, want := range results {
		in, res := lines[2*i], lines[2*i+1]
		for _, e := range []audit.Event{in, res} {
			if e.ID != in.ID || e.Channel != audit.ChannelWebmail || e.IP != "192.0.2.10" || e.Account == nil ||
				*e.Account != (audit.Account{ID: "acct-1", Address: "boite@example.org"}) {
				t.Fatalf("%+v", e)
			}
		}
		if in.Phase != audit.PhaseIntention || res.Phase != audit.PhaseResult || res.Result+" "+res.Code != want {
			t.Fatalf("%d: %+v %+v", i, in, res)
		}
	}
}

// A grant made with an MCP secret (the default of the configuration) opens its account by McpAuthRequest:
// no application password is made, the secret is in the account under « MCP — <name> », and the token
// of the grant never reaches AuthRequest on 7073.
func TestServeFrontCreateWithSecret(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, state := setup(t, d)
	cfg := readConfig(t, cfgPath)
	cfg.Credential = "mcp"
	frontPeer(t, 1001)(frontapi.Peer{UID: 1001, PID: 41})
	s := startServeWith(t, &cfg, true)
	session := userSession(d)
	early := provisional(t, d)
	code, given := s.frontPost(frontapi.PathCreate, map[string]any{"session": session, "client": "192.0.2.10",
		"early": early, "code": mboxCode, "name": "Claude", "scopes": []string{"mail.search", "mail.read"},
		"folders": []string{"Inbox"}, "days": 7})
	var out struct {
		ID, Name, Token string
		AppPassword     string `json:"app_password"`
	}
	if err := json.Unmarshal([]byte(given), &out); code != http.StatusOK || err != nil || out.Name != "Claude" ||
		!strings.HasPrefix(out.Token, "zcsng_mcp_") {
		t.Fatalf("%d %s", code, given)
	}
	g := named(t, state, "boite@example.org", "Claude")
	if g.Credential != grant.CredentialSecret || !g.UsesSecret() {
		t.Fatalf("the grant holds %q", g.Credential)
	}
	d.mu.Lock()
	_, there := d.secrets["MCP — Claude"]
	apps := len(d.asps)
	d.mu.Unlock()
	if !there || apps != 0 {
		t.Fatalf("the secret is in the account: %v, the application passwords: %d", there, apps)
	}
	if a := s.folders(out.Token, "192.0.2.9"); a.code != http.StatusOK {
		t.Fatalf("the new token over MCP: %d %s", a.code, a.body)
	}
	d.mu.Lock()
	calls := slices.Clone(d.calls)
	d.mu.Unlock()
	if !slices.Contains(calls, "McpAuth@7073") || slices.Contains(calls, "Auth@7073") {
		t.Fatalf("calls %q: McpAuth, and no AuthRequest on 7073", calls)
	}
	// The same name again: the secret is held, and no second grant is made.
	early = provisional(t, d)
	if code, _ := s.frontPost(frontapi.PathCreate, map[string]any{"session": session, "client": "192.0.2.10", "early": early,
		"code": mboxCode, "name": "Claude", "scopes": []string{"mail.read"}, "folders": []string{"Inbox"}, "days": 7}); code == http.StatusOK {
		t.Fatal("a second grant of the same name was made")
	}
}

// TestServeFrontCreate: on front.sock, the webmail creates a grant for its user with the user's
// session, the provisional token of its first step and the code. The gateway sends the code to
// mailboxd with the browser's address, never asking to trust a device (the fake fails the test if it
// did), writes the grant on the session that opens, then ends it; the token it answers opens the
// mailbox over MCP. A second grant of that name is refused before the code is sent. A fresh
// « MCP — <name> » that no grant holds, as another request may be writing, survives a creation of
// that name, which is busy; an old one is revoked. What the issuer says goes to the process log.
func TestServeFrontCreate(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, state := setup(t, d)
	cfg := readConfig(t, cfgPath)
	frontPeer(t, 1001)(frontapi.Peer{UID: 1001, PID: 41})
	s := startServeWith(t, &cfg, true)
	session := userSession(d)
	var early []string
	create := func(name string) (int, string) {
		early = append(early, provisional(t, d))
		return s.frontPost(frontapi.PathCreate, map[string]any{"session": session, "client": "192.0.2.10",
			"early": early[len(early)-1], "code": mboxCode, "name": name, "scopes": []string{"mail.search", "mail.read"},
			"folders": []string{"Inbox"}, "days": 7})
	}
	code, given := create("Claude")
	var out struct {
		ID, Name, Token string
		AppPassword     string `json:"app_password"`
		Expires         time.Time
	}
	if err := json.Unmarshal([]byte(given), &out); code != http.StatusOK || err != nil || out.Name != "Claude" ||
		out.AppPassword != "MCP — Claude" || !strings.HasPrefix(out.Token, "zcsng_mcp_") {
		t.Fatalf("%d %s", code, given)
	}
	g := named(t, state, "boite@example.org", "Claude")
	if g.ID != out.ID || !g.Expires.Equal(out.Expires) || g.Account != "acct-1" || !slices.Equal(g.Perimeter.Folders, []string{"2"}) ||
		!slices.Equal(g.Scopes, []tools.Scope{tools.ScopeRead, tools.ScopeSearch}) || g.Expires.Sub(g.Created) != 7*24*time.Hour {
		t.Fatalf("%+v", g)
	}
	if a := s.folders(out.Token, "192.0.2.9"); a.code != http.StatusOK {
		t.Fatalf("the new token over MCP: %d %s", a.code, a.body)
	}
	d.mu.Lock()
	forwarded := slices.Clone(d.forwarded)
	d.mu.Unlock()
	if n := countOf(forwarded, "/service/soap/AuthRequest=192.0.2.10"); n != 1 {
		t.Fatalf("the code did not carry the browser's address: %q", forwarded)
	}
	if live := liveSessions(d); !slices.Equal(live, []string{session}) {
		t.Fatalf("the session the code opened is not ended, or the user's is: %q", live)
	}
	// The same name again: refused before the code is sent.
	code, taken := create("Claude")
	if code != http.StatusConflict || taken != `{"error":"name_taken"}`+"\n" || countOf(d.callList(), "Auth") != 1 {
		t.Fatalf("%d %s %q", code, taken, d.callList())
	}
	// A fresh « MCP — Autre » no grant holds: busy, and it survives.
	d.mu.Lock()
	d.asps["MCP — Autre"] = "celui-d-une-autre-demande"
	d.created["MCP — Autre"] = time.Now().Add(-time.Minute).UnixMilli()
	d.mu.Unlock()
	code, busy := create("Autre")
	if code != http.StatusConflict || busy != `{"error":"busy"}`+"\n" {
		t.Fatalf("%d %s", code, busy)
	}
	if asps := d.appPasswords(); asps["MCP — Autre"] != "celui-d-une-autre-demande" || len(asps) != 2 || len(grants(t, state)) != 1 {
		t.Fatalf("%v %v", asps, grants(t, state))
	}
	if live := liveSessions(d); !slices.Equal(live, []string{session}) {
		t.Fatalf("%q", live)
	}
	// An old « MCP — Vieux » no grant holds is revoked, said at the info level, and the grant made.
	d.mu.Lock()
	d.asps["MCP — Vieux"] = "laisse-par-une-autorisation-retiree"
	d.mu.Unlock()
	code, old := create("Vieux")
	var second struct{ Token string }
	if err := json.Unmarshal([]byte(old), &second); code != http.StatusOK || err != nil || second.Token == "" {
		t.Fatalf("%d %s", code, old)
	}
	// A creation whose answer is lost, created long ago by mailboxd's clock: revoked, said at the
	// warning level.
	d.mu.Lock()
	d.createThenFail, d.stamp = true, time.Now().Add(-time.Hour).UnixMilli()
	d.mu.Unlock()
	code, lost := create("Perdu")
	if code != http.StatusServiceUnavailable || lost != `{"error":"unavailable"}`+"\n" {
		t.Fatalf("%d %s", code, lost)
	}
	if asps := d.appPasswords(); asps["MCP — Perdu"] != "" || asps["MCP — Vieux"] == "laisse-par-une-autorisation-retiree" {
		t.Fatalf("%v", asps)
	}
	for _, said := range []string{
		`"level":"INFO","msg":"front: issuer","said":"\"MCP — Vieux\", left by a removed grant, is revoked"`,
		`"level":"WARN","msg":"front: issuer","said":"\"MCP — Perdu\" is removed from the account"`,
	} {
		if !strings.Contains(s.logs.String(), said) {
			t.Errorf("not logged: %s\n%s", said, s.logs)
		}
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	checkActs(t, acts(t, cfg.Audit, audit.ActionGrant), audit.ResultOK+" ", audit.ResultRefused+" "+frontapi.CodeNameTaken,
		audit.ResultRefused+" "+frontapi.CodeBusy, audit.ResultOK+" ", audit.ResultError+" "+frontapi.CodeUnavailable)
	raw, err := os.ReadFile(cfg.Audit)
	if err != nil {
		t.Fatal(err)
	}
	written := []string{s.logs.String(), string(raw)}
	checkServeSecrets(t, d, append(written, taken, busy, lost), out.Token, second.Token)
	checkServeSecrets(t, d, []string{given, old})
	for _, text := range append(written, given, taken, busy, old, lost) {
		for _, secret := range append(early, session) {
			if strings.Contains(text, secret) {
				t.Errorf("a session or a provisional token in %.200q", text)
			}
		}
	}
}

// TestServeFrontRenew: on front.sock, the webmail moves the end of its user's grant with the code;
// the token goes on serving, the session the code opened is ended, and the audit log has the act. A
// wrong code moves nothing.
func TestServeFrontRenew(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, state := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	g := named(t, state, "boite@example.org", "Essai")
	cfg := readConfig(t, cfgPath)
	frontPeer(t, 1001)(frontapi.Peer{UID: 1001, PID: 41})
	s := startServeWith(t, &cfg, true)
	session := userSession(d)
	var early []string
	renew := func(code string) (int, string) {
		early = append(early, provisional(t, d))
		return s.frontPost(frontapi.PathRenew, map[string]any{"session": session, "client": "192.0.2.10",
			"early": early[len(early)-1], "code": code, "id": g.ID, "days": 60})
	}
	start := time.Now().UTC().Truncate(time.Second)
	code, body := renew(mboxCode)
	var out struct {
		ID      string
		Expires time.Time
	}
	if err := json.Unmarshal([]byte(body), &out); code != http.StatusOK || err != nil || out.ID != g.ID ||
		out.Expires.Before(start.Add(60*24*time.Hour)) || out.Expires.After(time.Now().Add(60*24*time.Hour)) {
		t.Fatalf("%d %s", code, body)
	}
	if after := named(t, state, "boite@example.org", "Essai"); !after.Expires.Equal(out.Expires) || !after.Created.Equal(g.Created) {
		t.Fatalf("%+v", after)
	}
	if a := s.folders(token, "192.0.2.9"); a.code != http.StatusOK {
		t.Fatalf("the token after its renewal: %d %s", a.code, a.body)
	}
	code, refused := renew("000000")
	if code != http.StatusForbidden || refused != `{"error":"code_refused"}`+"\n" {
		t.Fatalf("%d %s", code, refused)
	}
	if after := named(t, state, "boite@example.org", "Essai"); !after.Expires.Equal(out.Expires) {
		t.Fatal("a wrong code moved the end")
	}
	if live := liveSessions(d); !slices.Equal(live, []string{session}) {
		t.Fatalf("%q", live)
	}
	d.mu.Lock()
	forwarded := slices.Clone(d.forwarded)
	d.mu.Unlock()
	if n := countOf(forwarded, "/service/soap/AuthRequest=192.0.2.10"); n != 2 {
		t.Fatalf("%q", forwarded)
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	checkActs(t, acts(t, cfg.Audit, audit.ActionRenew), audit.ResultOK+" ", audit.ResultRefused+" "+frontapi.CodeCodeRefused)
	raw, err := os.ReadFile(cfg.Audit)
	if err != nil {
		t.Fatal(err)
	}
	written := []string{s.logs.String(), string(raw), body, refused}
	checkServeSecrets(t, d, written, token)
	for _, text := range written {
		for _, secret := range append(early, session, "000000") {
			if strings.Contains(text, secret) {
				t.Errorf("a session, a provisional token or a code in %.200q", text)
			}
		}
	}
}

// TestServeFrontNotProvisional: a session presented as the provisional token, the user's own or
// another session of the account, with a wrong code. The fake mailboxd answers such a token back
// without looking at the code, as mailboxd does: the gateway refuses it before the second step, for a
// creation and a renewal, with an alert. No grant is written, no end moves, no AuthRequest is sent, no
// session is ended.
func TestServeFrontNotProvisional(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, state := setup(t, d)
	newGrant(t, cfgPath, "Essai")
	g := named(t, state, "boite@example.org", "Essai")
	cfg := readConfig(t, cfgPath)
	frontPeer(t, 1001)(frontapi.Peer{UID: 1001, PID: 41})
	s := startServeWith(t, &cfg, true)
	session, other := userSession(d), userSession(d)
	authBefore := countOf(d.callList(), "Auth")
	var answers []string
	for _, early := range []string{session, other} {
		for _, q := range []struct {
			path string
			body map[string]any
		}{
			{frontapi.PathCreate, map[string]any{"name": "Claude", "scopes": []string{"mail.search"}, "days": 7}},
			{frontapi.PathRenew, map[string]any{"id": g.ID, "days": 60}},
		} {
			q.body["session"], q.body["client"], q.body["early"], q.body["code"] = session, "192.0.2.10", early, "000000"
			code, body := s.frontPost(q.path, q.body)
			if code != http.StatusForbidden || body != `{"error":"provisional_expired"}`+"\n" {
				t.Fatalf("%s: %d %s", q.path, code, body)
			}
			answers = append(answers, body)
		}
	}
	if n := countOf(d.callList(), "Auth"); n != authBefore {
		t.Fatalf("a second step was sent: %q", d.callList())
	}
	if all := grants(t, state); len(all) != 1 || !all[0].Expires.Equal(g.Expires) {
		t.Fatalf("%+v", all)
	}
	// Both sessions still live, in whatever order the fake lists them.
	if live, want := liveSessions(d), []string{session, other}; len(live) != 2 || !slices.Contains(live, session) || !slices.Contains(live, other) {
		t.Fatalf("%q, want %q", live, want)
	}
	if asps := d.appPasswords(); len(asps) != 1 {
		t.Fatalf("%v", asps)
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	alerts := acts(t, cfg.Audit, audit.ActionAlert)
	if len(alerts) != 4 {
		t.Fatalf("%+v", alerts)
	}
	for _, al := range alerts {
		if al.Code != frontapi.AlertNotProvisional || al.IP != "192.0.2.10" || al.Account == nil || al.Account.ID != "acct-1" {
			t.Fatalf("%+v", al)
		}
	}
	// The first grant act is the administrator's that wrote Essai.
	granted := acts(t, cfg.Audit, audit.ActionGrant)
	if len(granted) < 2 || granted[0].Channel == audit.ChannelWebmail {
		t.Fatalf("%+v", granted)
	}
	checkActs(t, granted[2:], audit.ResultRefused+" "+frontapi.CodeProvisionalExpired,
		audit.ResultRefused+" "+frontapi.CodeProvisionalExpired)
	checkActs(t, acts(t, cfg.Audit, audit.ActionRenew), audit.ResultRefused+" "+frontapi.CodeProvisionalExpired,
		audit.ResultRefused+" "+frontapi.CodeProvisionalExpired)
	raw, err := os.ReadFile(cfg.Audit)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range append([]string{s.logs.String(), string(raw)}, answers...) {
		for _, secret := range []string{session, other, "000000"} {
			if strings.Contains(text, secret) {
				t.Errorf("a session or a code in %.200q", text)
			}
		}
	}
}

// TestServeFrontCreateRefused: what refuses a grant reaches the webmail as its code, through the
// issuer the command uses. Nothing is written, nothing is left in the account, and the session the
// code opened is ended; the door and the name are checked before the code is sent.
func TestServeFrontCreateRefused(t *testing.T) {
	for _, c := range []struct {
		name   string
		more   map[string]any
		set    func(d *mailboxd, state string)
		status int
		code   string
	}{
		{"folder absent", map[string]any{"folders": []string{"Inbox/Rien"}}, nil, 422, frontapi.CodeFolderNotFound},
		{"folder twice in the tree", map[string]any{"folders": []string{"Sent"}}, func(d *mailboxd, _ string) {
			d.root["folder"] = append(d.root["folder"].([]any), map[string]any{"id": "600", "name": "Sent", "view": "message"})
		}, 422, frontapi.CodeFolderNotFound},
		{"trash", map[string]any{"folders": []string{"Trash"}}, nil, 422, frontapi.CodeFolderOutside},
		{"nothing left", map[string]any{"folders": nil, "exclude": []string{"Inbox", "Sent"}}, nil, 422, frontapi.CodePerimeterEmpty},
		{"label absent", map[string]any{"label": "projet"}, nil, 422, frontapi.CodeLabelNotFound},
		{"label not searchable", map[string]any{"label": `cité "x"`}, nil, 422, frontapi.CodeLabelUnsearchable},
		{"too many", nil, func(d *mailboxd, _ string) { d.limit = 0 }, 422, frontapi.CodeTooManyAppPasswords},
		{"door closed", nil, func(_ *mailboxd, state string) {
			s, _ := grant.Open(state)
			s.CloseAccount("acct-1", "boite@example.org")
		}, 403, frontapi.CodeDoorClosed},
		{"a file unreadable", nil, func(_ *mailboxd, state string) {
			os.WriteFile(filepath.Join(state, "grants", strings.Repeat("a", 32)+".json"), []byte("{"), 0o600)
		}, 503, frontapi.CodeUnavailable},
		{"door closed meanwhile", nil, func(d *mailboxd, state string) {
			d.hooks["CreateAppSpecificPassword"] = func(map[string]any) string {
				s, _ := grant.Open(state)
				s.CloseAccount("acct-1", "boite@example.org")
				return ""
			}
		}, 403, frontapi.CodeDoorClosed},
		{"name taken meanwhile", nil, func(d *mailboxd, state string) {
			d.hooks["CreateAppSpecificPassword"] = func(map[string]any) string {
				s, _ := grant.Open(state)
				terms := grant.Terms{Account: "acct-1", Address: "ailleurs@example.org", Name: "Claude",
					Scopes: []tools.Scope{tools.ScopeRead}, Caps: grant.DefaultCaps}
				if _, _, err := s.Create(terms, []byte("x"), grant.Span(time.Hour)); err != nil {
					d.t.Error(err)
				}
				return ""
			}
		}, 409, frontapi.CodeNameTaken},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newMailboxd(t)
			cfgPath, state := setup(t, d)
			cfg := readConfig(t, cfgPath)
			frontPeer(t, 1001)(frontapi.Peer{UID: 1001, PID: 41})
			s := startServeWith(t, &cfg, true)
			session := userSession(d)
			if c.set != nil {
				d.mu.Lock()
				c.set(d, state)
				d.mu.Unlock()
			}
			req := map[string]any{"session": session, "client": "192.0.2.10", "early": provisional(t, d), "code": mboxCode,
				"name": "Claude", "scopes": []string{"mail.search"}, "folders": []string{"Inbox"}, "days": 7}
			for k, v := range c.more {
				if v == nil {
					delete(req, k)
				} else {
					req[k] = v
				}
			}
			code, body := s.frontPost(frontapi.PathCreate, req)
			if code != c.status || body != `{"error":"`+c.code+`"}`+"\n" {
				t.Fatalf("%d %s", code, body)
			}
			store, err := grant.Open(state)
			if err != nil {
				t.Fatal(err)
			}
			all, _, err := store.List() // the unreadable file aside
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range all {
				if g.Address == "boite@example.org" {
					t.Fatalf("written: %+v", g)
				}
			}
			if asps := d.appPasswords(); len(asps) != 0 {
				t.Fatalf("left: %v", asps)
			}
			if live := liveSessions(d); !slices.Equal(live, []string{session}) {
				t.Fatalf("%q", live)
			}
			sent := countOf(d.callList(), "Auth")
			if before := c.code == frontapi.CodeDoorClosed && c.name == "door closed" || c.code == frontapi.CodeUnavailable; before != (sent == 0) {
				t.Fatalf("code sent %d time(s)", sent)
			}
			if err := s.stop(); err != nil {
				t.Fatal(err)
			}
			lines := acts(t, cfg.Audit, audit.ActionGrant)
			if len(lines) != 2 || lines[1].Code != c.code {
				t.Fatalf("%+v", lines)
			}
		})
	}
}

// TestServeFrontLink: on front.sock, a link of the tools opens with the key the tools seal with, the
// installation's, for the account of the session alone. Nothing of it is written: not the audit
// log, not the identifier in the process log.
func TestServeFrontLink(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, state := setup(t, d)
	cfg := readConfig(t, cfgPath)
	frontPeer(t, 1001)(frontapi.Peer{UID: 1001, PID: 41})
	s := startServeWith(t, &cfg, true)
	session := userSession(d)
	link := func(id string) (int, string) {
		return s.frontPost(frontapi.PathLink, map[string]any{"session": session, "client": "192.0.2.10", "id": id})
	}
	notFound := `{"error":"link_not_found"}` + "\n"
	forged := "msg_" + strings.Repeat("A", 40)
	if code, body := link(forged); code != http.StatusNotFound || body != notFound {
		t.Fatalf("%d %s", code, body)
	}
	key, err := os.ReadFile(filepath.Join(state, "opaque.key"))
	if err != nil {
		t.Fatal(err)
	}
	ids, err := opaque.New(key)
	if err != nil {
		t.Fatal(err)
	}
	mine, other := ids.Seal(opaque.Message, "acct-1", "257"), ids.Seal(opaque.Message, "acct-2", "257")
	if code, body := link(mine); code != http.StatusOK || body != `{"message":"257"}`+"\n" {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := link(other); code != http.StatusNotFound || body != notFound {
		t.Fatalf("another account's: %d %s", code, body)
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(cfg.Audit); err == nil && strings.Contains(string(raw), "msg_") {
		t.Errorf("a link in the audit log: %s", raw)
	}
	logs := s.logs.String()
	if !strings.Contains(logs, "front: a link that opens no message of the account") {
		t.Errorf("%s", logs)
	}
	for _, said := range []string{forged, mine, other, session} {
		if strings.Contains(logs, said) {
			t.Errorf("%.40q in the process log", said)
		}
	}
}

// A creation by the password, through the real wiring (zimbra.Store.Login, the browser's address
// passed on, CreateMcpSecret, and the proof by McpAuth): with a second factor, with the password and
// the code; without, with the password alone; and the refusals each with its own code.
func TestServeFrontCreateByPassword(t *testing.T) {
	create := func(s *server, session, name string, more map[string]any) (int, string) {
		body := map[string]any{"session": session, "client": "192.0.2.10", "name": name, "scopes": []string{"mail.search", "mail.read"},
			"folders": []string{"Inbox"}, "days": 7}
		for k, v := range more {
			body[k] = v
		}
		return s.frontPost(frontapi.PathCreate, body)
	}
	start := func(t *testing.T, credential string, twoFactor bool) (*mailboxd, *server, string, string) {
		d := newMailboxd(t)
		d.twoFactor = twoFactor
		cfgPath, state := setup(t, d)
		cfg := readConfig(t, cfgPath)
		cfg.Credential = credential
		frontPeer(t, 1001)(frontapi.Peer{UID: 1001, PID: 41})
		return d, startServeWith(t, &cfg, true), userSession(d), state
	}
	// checked: the browser's address went to mailboxd with each AuthRequest of the act (n of them), and no session of
	// the act is left open (open: the user's own).
	authCount := func(d *mailboxd) int {
		d.mu.Lock()
		defer d.mu.Unlock()
		return countOf(d.forwarded, "/service/soap/AuthRequest=192.0.2.10")
	}
	checked := func(t *testing.T, d *mailboxd, before, authRequests, open int) {
		t.Helper()
		d.mu.Lock()
		forwarded := slices.Clone(d.forwarded)
		d.mu.Unlock()
		if n := countOf(forwarded, "/service/soap/AuthRequest=192.0.2.10") - before; n != authRequests {
			t.Errorf("the browser's address on %d AuthRequest, %d expected: %q", n, authRequests, forwarded)
		}
		if n := len(d.live()); n != open {
			t.Errorf("%d sessions open, %d expected", n, open)
		}
	}
	t.Run("no second factor", func(t *testing.T) {
		d, s, session, state := start(t, "mcp", false)
		open := len(d.live())
		code, given := create(s, session, "Sans", map[string]any{"password": mboxPassword})
		var out struct{ Token, Credential string }
		if err := json.Unmarshal([]byte(given), &out); code != http.StatusOK || err != nil || !strings.HasPrefix(out.Token, "zcsng_mcp_") || out.Credential != "mcp" {
			t.Fatalf("%d %s", code, given)
		}
		checked(t, d, 0, 1, open)
		if g := named(t, state, "boite@example.org", "Sans"); !g.UsesSecret() {
			t.Fatalf("the grant holds %q", g.Credential)
		}
		if a := s.folders(out.Token, "192.0.2.9"); a.code != http.StatusOK {
			t.Fatalf("the new token over MCP: %d %s", a.code, a.body)
		}
		d.mu.Lock()
		_, there := d.secrets["MCP — Sans"]
		d.mu.Unlock()
		if !there {
			t.Fatal("no secret in the account")
		}
	})
	t.Run("second factor", func(t *testing.T) {
		d, s, session, _ := start(t, "mcp", true)
		open := len(d.live())
		if code, given := create(s, session, "Avec", map[string]any{"password": mboxPassword}); code != http.StatusForbidden || !strings.Contains(given, frontapi.CodeCodeNeeded) {
			t.Fatalf("no code: %d %s", code, given)
		}
		if code, given := create(s, session, "Avec", map[string]any{"password": mboxPassword, "code": "000000"}); code != http.StatusForbidden || !strings.Contains(given, frontapi.CodeCodeRefused) {
			t.Fatalf("wrong code: %d %s", code, given)
		}
		before := authCount(d)
		code, given := create(s, session, "Avec", map[string]any{"password": mboxPassword, "code": mboxCode})
		if code != http.StatusOK || !strings.Contains(given, "zcsng_mcp_") {
			t.Fatalf("%d %s", code, given)
		}
		checked(t, d, before, 2, open) // the password's AuthRequest, then the code's
		d.mu.Lock()
		_, there := d.secrets["MCP — Avec"]
		d.mu.Unlock()
		if !there {
			t.Fatal("no secret in the account")
		}
	})
	t.Run("password refused", func(t *testing.T) {
		_, s, session, state := start(t, "mcp", false)
		if code, given := create(s, session, "Faux", map[string]any{"password": "faux-mot-de-passe"}); code != http.StatusForbidden || !strings.Contains(given, frontapi.CodePasswordRefused) {
			t.Fatalf("%d %s", code, given)
		}
		if len(grants(t, state)) != 0 {
			t.Fatal("a grant was written")
		}
	})
	t.Run("application password gateway", func(t *testing.T) {
		d, s, session, state := start(t, "app", false)
		open := len(d.live()) // the user's own session
		if code, given := create(s, session, "App", map[string]any{"password": mboxPassword}); code != http.StatusForbidden || !strings.Contains(given, frontapi.CodeNoSecondFactor) {
			t.Fatalf("%d %s", code, given)
		}
		if len(grants(t, state)) != 0 || len(d.live()) != open {
			t.Fatal("a grant was written, or a session left open")
		}
	})
}

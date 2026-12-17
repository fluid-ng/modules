// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // as in the gateway's binary: Europe/Paris loads where the system has no zone database
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/soapcore/wire"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// fault is a Zimbra fault code a fake handler answers with.
type fault string

type blob struct {
	status int
	ctype  string
	body   string
}

type request struct {
	Name, Token string
	Body        map[string]any
}

// mailboxd plays the two doors the gateway uses: AuthRequest on the authentication port, and the
// SOAP, download and content servlets of the mail port. Both are one TLS server on the loopback
// here.
type mailboxd struct {
	t      *testing.T
	srv    *httptest.Server
	token  string
	login  func(body map[string]any) (int, string)
	soap   map[string]func(body map[string]any) any
	blobs  map[string]blob // by "id/part"
	mu     sync.Mutex
	calls  []request
	paths  []string
	header map[string]any // the SOAP header context of the last login
	// The content servlet: a message's source by its id, 404 without. reads are the queries it
	// was asked, in their order; inFlight and peak count its reads at once, by cookie.
	sources  map[string]http.HandlerFunc
	reads    []string
	inFlight map[string]int
	peak     map[string]int
	client   *zimbra.Client // the client of mailboxd the core was made over, for the fake's own tests
}

func newMailboxd(t *testing.T) (*mailboxd, *Core) {
	t.Helper()
	return newMailboxdOver(t, false)
}

// newMailboxdOver is newMailboxd, over HTTP/2 when h2.
func newMailboxdOver(t *testing.T, h2 bool) (*mailboxd, *Core) {
	t.Helper()
	d := &mailboxd{t: t, token: "tok-1", soap: map[string]func(map[string]any) any{}, blobs: map[string]blob{},
		sources: map[string]http.HandlerFunc{}, inFlight: map[string]int{}, peak: map[string]int{}}
	d.login = func(map[string]any) (int, string) {
		return http.StatusOK, `{"Body":{"AuthResponse":{"authToken":[{"_content":"tok-1"}],"lifetime":172800000}}}`
	}
	d.srv = httptest.NewUnstartedServer(d)
	d.srv.EnableHTTP2 = h2
	d.srv.StartTLS()
	t.Cleanup(d.srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(d.srv.Certificate())
	d.client = zimbra.NewClientTLS(d.srv.URL, pool)
	c, err := New(Config{Mail: wire.New(d.client), AuthURL: d.srv.URL,
		AuthTLS: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}})
	if err != nil {
		t.Fatal(err)
	}
	return d, c
}

func (d *mailboxd) names() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for _, c := range d.calls {
		out = append(out, c.Name)
	}
	return out
}

func (d *mailboxd) last(name string) request {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := len(d.calls) - 1; i >= 0; i-- {
		if d.calls[i].Name == name {
			return d.calls[i]
		}
	}
	d.t.Fatalf("no %s in %v", name, d.calls)
	return request{}
}

func (d *mailboxd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.paths = append(d.paths, r.URL.Path)
	d.mu.Unlock()
	switch {
	case r.URL.Path == "/service/admin/soap/AuthRequest" || r.URL.Path == "/service/admin/soap/McpAuthRequest":
		env := d.read(r)
		name, element := "Auth", "AuthRequest"
		if strings.HasSuffix(r.URL.Path, "McpAuthRequest") {
			name, element = "McpAuth", "McpAuthRequest"
		}
		body, _ := env.Body[element].(map[string]any)
		d.mu.Lock()
		d.calls = append(d.calls, request{Name: name, Body: body})
		d.header, _ = env.Header["context"].(map[string]any)
		d.mu.Unlock()
		status, answer := d.login(body)
		w.WriteHeader(status)
		io.WriteString(w, answer)
	case strings.HasPrefix(r.URL.Path, "/service/soap/"):
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/service/soap/"), "Request")
		env := d.read(r)
		ctx, _ := env.Header["context"].(map[string]any)
		token, _ := ctx["authToken"].(map[string]any)
		tok, _ := token["_content"].(string)
		body, _ := env.Body[name+"Request"].(map[string]any)
		d.mu.Lock()
		d.calls = append(d.calls, request{Name: name, Token: tok, Body: body})
		h := d.soap[name]
		d.mu.Unlock()
		var out any = fault("service.UNKNOWN_DOCUMENT")
		switch {
		case tok != d.token:
			out = fault("service.AUTH_REQUIRED")
		case h != nil:
			out = h(body)
		}
		w.Header().Set("Content-Type", "application/json")
		if f, ok := out.(fault); ok {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]any{"Body": map[string]any{"Fault": map[string]any{
				"Reason": map[string]any{"Text": "fault"}, "Detail": map[string]any{"Error": map[string]any{"Code": string(f)}}}}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"Body": map[string]any{name + "Response": out}})
	case r.URL.Path == "/service/home/~/":
		q := r.URL.Query()
		d.mu.Lock()
		d.calls = append(d.calls, request{Name: "Download", Body: map[string]any{"id": q.Get("id"), "part": q.Get("part"), "disp": q.Get("disp")}})
		b, ok := d.blobs[q.Get("id")+"/"+q.Get("part")]
		d.mu.Unlock()
		if c, err := r.Cookie("ZM_AUTH_TOKEN"); err != nil || c.Value != d.token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if b.status != 0 {
			w.WriteHeader(b.status)
			return
		}
		w.Header().Set("Content-Type", b.ctype)
		io.WriteString(w, b.body)
	case r.URL.Path == "/service/content/get":
		cookie := ""
		if c, err := r.Cookie("ZM_AUTH_TOKEN"); err == nil {
			cookie = c.Value
		}
		d.mu.Lock()
		d.reads = append(d.reads, r.URL.RawQuery)
		d.inFlight[cookie]++
		d.peak[cookie] = max(d.peak[cookie], d.inFlight[cookie])
		h := d.sources[r.URL.Query().Get("id")]
		d.mu.Unlock()
		defer func() {
			d.mu.Lock()
			d.inFlight[cookie]--
			d.mu.Unlock()
		}()
		switch {
		case cookie != d.token:
			w.WriteHeader(http.StatusUnauthorized)
		case h == nil:
			w.WriteHeader(http.StatusNotFound)
		default:
			h(w, r)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// contentReads are the queries the content servlet was asked, sorted.
func (d *mailboxd) contentReads() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Sorted(slices.Values(d.reads))
}

// source serves a message's source as the content servlet does: its header block, then a body.
func source(ctype, block string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", ctype)
		io.WriteString(w, block+"\r\nbody, never read\r\n")
	}
}

func (d *mailboxd) read(r *http.Request) struct {
	Header map[string]any
	Body   map[string]any
} {
	var env struct {
		Header map[string]any
		Body   map[string]any
	}
	raw, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(raw, &env); err != nil {
		d.t.Errorf("a request that is not JSON: %q", raw)
	}
	return env
}

// open opens the test account's mailbox.
func (d *mailboxd) open(t *testing.T, c *Core) *Mailbox {
	t.Helper()
	d.soap["GetInfo"] = func(map[string]any) any {
		return map[string]any{"id": "acct-1", "name": "me@example.test",
			"prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": "Europe/Paris"}},
			"attrs": map[string]any{"_attrs": map[string]any{"zimbraPasswordModifiedTime": "20261114095501.042Z"}}}
	}
	mb, err := c.Open(context.Background(), d.token, "acct-1")
	if err != nil {
		t.Fatal(err)
	}
	return mb
}

func TestNewAuthURL(t *testing.T) {
	mail := wire.New(zimbra.NewClient("https://127.0.0.1:8443"))
	for _, u := range []string{"", "https://127.0.0.1:7073", "https://127.0.0.1:7073/", "https://[::1]:7073", "https://localhost:7073",
		"https://127.0.0.2:7073"} {
		c, err := New(Config{Mail: mail, AuthURL: u})
		if err != nil {
			t.Errorf("%q: %v", u, err)
			continue
		}
		if c.authHTTP.Transport.(*http.Transport).Proxy != nil {
			t.Errorf("%q: a proxy from the environment would see the application password", u)
		}
	}
	for _, u := range []string{"http://127.0.0.1:7073", "https://mail.example.test:7073", "https://10.0.0.5:7073",
		"https://127.0.0.1:7073/service", "https://u:p@127.0.0.1:7073", "https://127.0.0.1:7073?x=1",
		"https://127.0.0.1:7073#x", "https://localhost.example.test:7073", "127.0.0.1:7073", "https://[::ffff:10.0.0.5]:7073"} {
		if _, err := New(Config{Mail: mail, AuthURL: u}); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	if _, err := New(Config{AuthURL: "https://127.0.0.1:7073"}); err == nil {
		t.Error("a core without a client for mailboxd")
	}
	if _, err := New(Config{Mail: wire.New(nil), AuthURL: "https://127.0.0.1:7073"}); err == nil {
		t.Error("a core over a client of the lists over nothing")
	}
}

// LoginSecret sends McpAuthRequest with the account, the name and the secret, reads the token as
// Login reads it, clears the secret, and refuses what Login refuses.
func TestLoginSecret(t *testing.T) {
	ctx := context.Background()
	answer := func(token string) func(map[string]any) (int, string) {
		return func(map[string]any) (int, string) {
			return 200, `{"Body":{"McpAuthResponse":{"authToken":[{"_content":"` + token + `"}],"lifetime":300000}}}`
		}
	}
	t.Run("the token", func(t *testing.T) {
		d, c := newMailboxd(t)
		d.login = answer("tok-1")
		secret := []byte("0123456789abcdef" + `"\é`)
		token, err := c.LoginSecret(ctx, `me"@example.test`, "MCP — Claude", secret)
		if err != nil || token != "tok-1" {
			t.Fatalf("%q %v", token, err)
		}
		if !bytes.Equal(secret, make([]byte, len(secret))) {
			t.Error("the secret is not cleared")
		}
		body := d.last("McpAuth").Body
		if body["_jsns"] != "urn:zimbraAccount" || body["account"] != `me"@example.test` || body["name"] != "MCP — Claude" ||
			body["secret"] != "0123456789abcdef"+`"\é` {
			t.Errorf("%v", body)
		}
		for _, c := range d.calls {
			if c.Name == "Auth" {
				t.Error("an AuthRequest was sent")
			}
		}
	})
	for name, c := range map[string]struct {
		status int
		answer string
		want   error
	}{
		"wrong secret":        {500, `{"Body":{"Fault":{"Detail":{"Error":{"Code":"account.AUTH_FAILED"}}}}}`, ErrLoginRefused},
		"another fault":       {500, `{"Body":{"Fault":{"Detail":{"Error":{"Code":"service.UNKNOWN_DOCUMENT"}}}}}`, core.ErrUnavailable},
		"no token":            {200, `{"Body":{"McpAuthResponse":{}}}`, core.ErrUnavailable},
		"an AuthResponse":     {200, `{"Body":{"AuthResponse":{"authToken":[{"_content":"tok-1"}]}}}`, core.ErrUnavailable},
		"a token with space":  {200, `{"Body":{"McpAuthResponse":{"authToken":[{"_content":"tok 1"}]}}}`, core.ErrUnavailable},
		"a servlet error":     {500, `<html><body>HTTP ERROR 500</body></html>`, core.ErrUnavailable},
		"second factor asked": {200, `{"Body":{"McpAuthResponse":{"authToken":[{"_content":"tok-1"}],"twoFactorAuthRequired":{"_content":true}}}}`, ErrLoginRefused},
	} {
		t.Run(name, func(t *testing.T) {
			d, core := newMailboxd(t)
			d.login = func(map[string]any) (int, string) { return c.status, c.answer }
			token, err := core.LoginSecret(ctx, "me@example.test", "MCP — Claude", []byte("secret-value-1"))
			if token != "" || !errors.Is(err, c.want) || strings.Contains(err.Error(), "secret-value-1") {
				t.Fatalf("%q %v", token, err)
			}
		})
	}
	for name, args := range map[string][3]string{"no address": {"", "n", "s"}, "no name": {"a@b.test", "", "s"}, "no secret": {"a@b.test", "n", ""}} {
		t.Run(name, func(t *testing.T) {
			_, c := newMailboxd(t)
			if _, err := c.LoginSecret(ctx, args[0], args[1], []byte(args[2])); !errors.Is(err, ErrLoginRefused) {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestLogin(t *testing.T) {
	ctx := context.Background()
	t.Run("the token", func(t *testing.T) {
		d, c := newMailboxd(t)
		password := []byte(`ab"c\d` + "\x01é")
		token, err := c.Login(ctx, `me"@example.test`, password)
		if err != nil || token != "tok-1" {
			t.Fatalf("%q %v", token, err)
		}
		if !bytes.Equal(password, make([]byte, len(password))) {
			t.Error("the application password is not cleared")
		}
		body := d.last("Auth").Body
		account, _ := body["account"].(map[string]any)
		pw, _ := body["password"].(map[string]any)
		if body["_jsns"] != "urn:zimbraAccount" || account["by"] != "name" || account["_content"] != `me"@example.test` ||
			pw["_content"] != `ab"c\d`+"\x01é" {
			t.Errorf("%v", body)
		}
		if _, ok := d.header["authToken"]; ok || d.header == nil {
			t.Errorf("header %v", d.header)
		}
	})
	for name, c := range map[string]struct {
		status int
		answer string
		want   error
	}{
		"wrong password":       {500, `{"Body":{"Fault":{"Detail":{"Error":{"Code":"account.AUTH_FAILED"}}}}}`, ErrLoginRefused},
		"closed account":       {500, `{"Body":{"Fault":{"Detail":{"Error":{"Code":"account.ACCOUNT_INACTIVE"}}}}}`, ErrLoginRefused},
		"another fault":        {500, `{"Body":{"Fault":{"Detail":{"Error":{"Code":"service.FAILURE"}}}}}`, core.ErrUnavailable},
		"maintenance":          {500, `{"Body":{"Fault":{"Detail":{"Error":{"Code":"account.MAINTENANCE_MODE"}}}}}`, ErrLoginRefused},
		"any account fault":    {500, `{"Body":{"Fault":{"Detail":{"Error":{"Code":"account.NOT_A_KNOWN_CODE"}}}}}`, ErrLoginRefused},
		"second factor asked":  {200, `{"Body":{"AuthResponse":{"authToken":[{"_content":"tok-1"}],"twoFactorAuthRequired":{"_content":true}}}}`, ErrLoginRefused},
		"second factor, text":  {200, `{"Body":{"AuthResponse":{"authToken":[{"_content":"tok-1"}],"twoFactorAuthRequired":[{"_content":"true"}]}}}`, ErrLoginRefused},
		"second factor, empty": {200, `{"Body":{"AuthResponse":{"authToken":[{"_content":"tok-1"}],"twoFactorAuthRequired":{}}}}`, ErrLoginRefused},
		"a token with a space": {200, `{"Body":{"AuthResponse":{"authToken":[{"_content":"tok 1"}]}}}`, core.ErrUnavailable},
		"a token with a quote": {200, `{"Body":{"AuthResponse":{"authToken":"tok\"1"}}}`, core.ErrUnavailable},
		"two tokens":           {200, `{"Body":{"AuthResponse":{"authToken":[{"_content":"a"},{"_content":"b"}]}}}`, core.ErrUnavailable},
		"no token":             {200, `{"Body":{"AuthResponse":{}}}`, core.ErrUnavailable},
		"no answer":            {200, `{"Body":{}}`, core.ErrUnavailable},
		"a servlet error":      {500, `<html><body>HTTP ERROR 500</body></html>`, core.ErrUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			d, core := newMailboxd(t)
			d.login = func(map[string]any) (int, string) { return c.status, c.answer }
			token, err := core.Login(ctx, "me@example.test", []byte("secret-password1"))
			if token != "" || !errors.Is(err, c.want) || strings.Contains(err.Error(), "secret-password1") {
				t.Fatalf("%q %v", token, err)
			}
		})
	}
	t.Run("second factor done", func(t *testing.T) {
		d, c := newMailboxd(t)
		d.login = func(map[string]any) (int, string) {
			return 200, `{"Body":{"AuthResponse":{"authToken":[{"_content":"tok-1"}],"twoFactorAuthRequired":{"_content":false}}}}`
		}
		if token, err := c.Login(ctx, "me@example.test", []byte("p")); err != nil || token != "tok-1" {
			t.Fatalf("%q %v", token, err)
		}
	})
	t.Run("a redirect is not followed", func(t *testing.T) {
		d, c := newMailboxd(t)
		d.login = func(map[string]any) (int, string) { return http.StatusFound, "" }
		d.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/service/admin/soap/AuthRequest" {
				http.Redirect(w, r, "/elsewhere", http.StatusFound)
				return
			}
			d.ServeHTTP(w, r)
		})
		if _, err := c.Login(ctx, "me@example.test", []byte("p")); !errors.Is(err, core.ErrUnavailable) {
			t.Fatal(err)
		}
		if slices.Contains(d.paths, "/elsewhere") {
			t.Fatal("the redirect was followed with the password")
		}
	})
	t.Run("refused before sending", func(t *testing.T) {
		d, c := newMailboxd(t)
		for _, x := range []struct {
			address  string
			password []byte
		}{{"me@example.test", nil}, {"", []byte("p")}, {"me@example.test", make([]byte, 257)},
			{strings.Repeat("a", 255), []byte("p")}, {"\xff@example.test", []byte("p")}} {
			if _, err := c.Login(ctx, x.address, x.password); !errors.Is(err, ErrLoginRefused) {
				t.Errorf("%q: %v", x.address, err)
			}
		}
		if len(d.names()) != 0 {
			t.Fatalf("sent: %v", d.names())
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		d, c := newMailboxd(t)
		d.srv.Close()
		if _, err := c.Login(ctx, "me@example.test", []byte("p")); !errors.Is(err, core.ErrUnavailable) {
			t.Fatal(err)
		}
	})
}

func TestOpen(t *testing.T) {
	ctx := context.Background()
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	if mb.Account() != (core.Account{ID: "acct-1", Address: "me@example.test"}) || mb.Location().String() != "Europe/Paris" ||
		mb.PasswordChanged() != "20261114095501.042Z" {
		t.Fatalf("%+v %v %q", mb.Account(), mb.Location(), mb.PasswordChanged())
	}
	if body := d.last("GetInfo").Body; body["sections"] != "prefs,attrs" {
		t.Errorf("%v", body)
	}
	if _, err := c.Open(ctx, d.token, "acct-2"); !errors.Is(err, ErrWrongAccount) {
		t.Errorf("another account: %v", err)
	}
	d.soap["GetInfo"] = func(map[string]any) any {
		return map[string]any{"id": "acct-1", "prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": "Nowhere/Else"}}}
	}
	if mb, err := c.Open(ctx, d.token, "acct-1"); err != nil || mb.Location() != time.UTC {
		t.Errorf("an unknown time zone: %v %v", mb, err)
	}
	// Local names the machine's zone, whatever TZ says: the account's is not known.
	d.soap["GetInfo"] = func(map[string]any) any {
		return map[string]any{"id": "acct-1", "prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": "Local"}}}
	}
	if mb, err := c.Open(ctx, d.token, "acct-1"); err != nil || mb.Location() != time.UTC {
		t.Errorf("the machine's time zone: %v %v", mb, err)
	}
	d.soap["GetInfo"] = func(map[string]any) any { return map[string]any{"name": "me@example.test"} }
	if _, err := c.Open(ctx, d.token, ""); !errors.Is(err, ErrWrongAccount) {
		t.Errorf("no identifier: %v", err)
	}
	if _, err := c.Open(ctx, "tok-old", "acct-1"); !errors.Is(err, ErrSession) {
		t.Errorf("a refused token: %v", err)
	}
}

// The date of the last password change is kept as GetInfo writes it, whatever its form: the
// grant's check compares it, it never reads it as a date. The prefs section does not give it.
func TestOpenReadsThePasswordDateAsWritten(t *testing.T) {
	for name, c := range map[string]struct {
		attrs map[string]any
		want  string
	}{
		"milliseconds":      {map[string]any{"zimbraPasswordModifiedTime": "20261114095501.042Z"}, "20261114095501.042Z"},
		"seconds":           {map[string]any{"zimbraPasswordModifiedTime": "20261114095501Z"}, "20261114095501Z"},
		"another form":      {map[string]any{"zimbraPasswordModifiedTime": "2026-11-14T09:55:01Z"}, "2026-11-14T09:55:01Z"},
		"as a list":         {map[string]any{"zimbraPasswordModifiedTime": []any{"20261114095501.042Z"}}, "20261114095501.042Z"},
		"absent":            {map[string]any{"zimbraPrefTimeZoneId": "Europe/Paris"}, ""},
		"in the prefs only": {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			d, cr := newMailboxd(t)
			d.soap["GetInfo"] = func(map[string]any) any {
				rep := map[string]any{"id": "acct-1", "name": "me@example.test",
					"prefs": map[string]any{"_attrs": map[string]any{"zimbraPasswordModifiedTime": "20261114095501.042Z"}}}
				if c.attrs != nil {
					rep["attrs"] = map[string]any{"_attrs": c.attrs}
				}
				return rep
			}
			mb, err := cr.Open(context.Background(), d.token, "acct-1")
			if err != nil {
				t.Fatal(err)
			}
			if got := mb.PasswordChanged(); got != c.want {
				t.Fatalf("%q", got)
			}
		})
	}
}

// An account's time zone that the gateway does not know is told to the process log, once per zone,
// for maxZones zones, then once that the next are no longer told; its name is bounded, and stays
// valid UTF-8 when the bound cuts a character. A zone it knows is not told, nor anything without a
// log.
func TestOpenUnknownZone(t *testing.T) {
	d, c := newMailboxd(t)
	var out bytes.Buffer
	c, err := New(Config{Mail: wire.New(d.client), AuthURL: c.authURL, Log: slog.New(slog.NewTextHandler(&out, nil))})
	if err != nil {
		t.Fatal(err)
	}
	open := func(zone string) {
		t.Helper()
		d.soap["GetInfo"] = func(map[string]any) any {
			return map[string]any{"id": "acct-1", "prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": zone}}}
		}
		if _, err := c.Open(context.Background(), d.token, "acct-1"); err != nil {
			t.Fatal(err)
		}
	}
	told := func() []string {
		var zones []string
		for l := range strings.Lines(out.String()) {
			if !strings.Contains(l, "level=WARN") || !strings.Contains(l, "unknown time zone") {
				t.Errorf("%q", l)
			}
			if _, z, ok := strings.Cut(strings.TrimSuffix(l, "\n"), " zone="); ok {
				if u, err := strconv.Unquote(z); err == nil { // quoted only when it must be
					z = u
				}
				zones = append(zones, z)
			}
		}
		return zones
	}
	open("Europe/Paris")
	open("Nowhere/Else")
	open("Nowhere/Else")
	open("Elsewhere/Too")
	open("Local")
	if got := told(); !slices.Equal(got, []string{"Nowhere/Else", "Elsewhere/Too", "Local"}) {
		t.Fatalf("%q", got)
	}
	out.Reset()
	open("a" + strings.Repeat("é", maxZoneName)) // the bound falls inside an é
	if got := told(); len(got) != 1 || !utf8.ValidString(got[0]) || len(got[0]) > maxZoneName+len("…") ||
		!strings.HasPrefix(got[0], "aéé") || !strings.HasSuffix(got[0], "é…") {
		t.Fatalf("a long name: %q", got)
	}
	out.Reset()
	for i := 5; i < maxZones+8; i++ {
		open("Nowhere/" + strconv.Itoa(i))
	}
	if n, more := strings.Count(out.String(), "zone=Nowhere/"), strings.Count(out.String(), "no longer told"); n != maxZones-4 || more != 1 {
		t.Fatalf("%d told, then %d: %s", n, more, out.String())
	}
	if len(c.zones) != maxZones+1 {
		t.Errorf("%d zones kept", len(c.zones))
	}
}

func TestLogout(t *testing.T) {
	d, c := newMailboxd(t)
	d.soap["EndSession"] = func(map[string]any) any { return map[string]any{} }
	if err := c.Logout(context.Background(), d.token); err != nil {
		t.Fatal(err)
	}
	if body := d.last("EndSession").Body; body["logoff"] != true {
		t.Errorf("%v", body)
	}
	if err := c.Logout(context.Background(), "tok-old"); err != nil {
		t.Errorf("a token already refused: %v", err)
	}
}

func TestFolders(t *testing.T) {
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	var tree any
	if err := json.Unmarshal([]byte(`{"folder":[{"id":"1","name":"USER_ROOT","folder":[
		{"id":"2","name":"Inbox","view":"message","n":3,"folder":[{"id":"300","name":"Clients","view":"message","n":"2",
			"link":[{"id":"402","name":"Projet","view":"message"}]}]},
		{"id":"3","name":"Trash","view":"message","folder":[{"id":"301","name":"Old"}]},
		{"id":"4","name":"Junk","view":"message"},
		{"id":"5","name":"Sent","view":"message"},
		{"id":"6","name":"Drafts","view":"message"},
		{"id":"7","name":"Contacts","view":"contact"},
		{"id":"257","name":"Archives","view":"message","folder":[{"id":"258","name":"Archive"}]},
		{"id":"16","name":"Briefcase","view":"document"}],
		"link":[{"id":"400","name":"Partagé par Paul","view":"message","folder":[{"id":"401","name":"Factures"},
			{"id":"`+remoteFolder+`","name":"Devis","folder":[{"id":"403","name":"under it"}]}]}]}]}`), &tree); err != nil {
		t.Fatal(err)
	}
	d.soap["GetFolder"] = func(map[string]any) any { return tree }
	got, err := mb.Folders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Folder{
		{ID: "2", Name: "Inbox", Path: "Inbox", Role: core.RoleInbox, Count: 3, Mail: true},
		{ID: "300", Parent: "2", Name: "Clients", Path: "Inbox/Clients", Count: 2, Mail: true},
		// A share mounted inside one of the account's folders is a share too.
		{ID: "402", Parent: "300", Name: "Projet", Path: "Inbox/Clients/Projet", Mail: true, Mounted: true},
		{ID: "3", Name: "Trash", Path: "Trash", Role: core.RoleTrash, Mail: true},
		{ID: "301", Parent: "3", Name: "Old", Path: "Trash/Old", Mail: true},
		{ID: "4", Name: "Junk", Path: "Junk", Role: core.RoleJunk, Mail: true},
		{ID: "5", Name: "Sent", Path: "Sent", Role: core.RoleSent, Mail: true},
		{ID: "6", Name: "Drafts", Path: "Drafts", Role: core.RoleDrafts, Mail: true},
		{ID: "7", Name: "Contacts", Path: "Contacts"},
		{ID: "257", Name: "Archives", Path: "Archives", Role: core.RoleArchive, Mail: true},
		{ID: "258", Parent: "257", Name: "Archive", Path: "Archives/Archive", Mail: true},
		{ID: "16", Name: "Briefcase", Path: "Briefcase"},
		{ID: "400", Name: "Partagé par Paul", Path: "Partagé par Paul", Mail: true, Mounted: true},
		{ID: "401", Parent: "400", Name: "Factures", Path: "Partagé par Paul/Factures", Mail: true, Mounted: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	// A tree that is not whole could hide a mountpoint under one of the account's folders: refused.
	for _, broken := range []string{`{"folder":[]}`, `{"folder":[{"id":"2","name":"Inbox"}]}`, `{}`,
		`{"folder":[{"id":"1","folder":[{"id":"2","name":"Inbox"},{"id":"x9","name":"not an identifier"}]}]}`,
		`{"folder":[{"id":"1","folder":[{"id":"2","name":"Inbox","folder":[{"id":"` + remoteFolder + `","name":"remote"}]}]}]}`,
		`{"folder":[{"id":"1","folder":[{"id":"2","name":"Inbox","folder":[{"id":"1","name":"the root again"}]}]}]}`,
		`{"folder":[{"id":"1","link":[{"id":"1","name":"the root again"}]}]}`} {
		var v any
		json.Unmarshal([]byte(broken), &v)
		d.soap["GetFolder"] = func(map[string]any) any { return v }
		if _, err := mb.Folders(context.Background()); !errors.Is(err, core.ErrUnavailable) {
			t.Errorf("%s: %v", broken, err)
		}
	}
}

// The caps: maxFolders folders, 65 levels (depth 0 to 64), are read; one more is a refusal, never
// a tree cut short.
func TestFoldersWhole(t *testing.T) {
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	flat := func(n int) any {
		kids := make([]any, n)
		for i := range kids {
			kids[i] = map[string]any{"id": strconv.Itoa(1000 + i), "name": "f" + strconv.Itoa(i)}
		}
		return map[string]any{"folder": []any{map[string]any{"id": "1", "folder": kids}}}
	}
	deep := func(levels int, link bool) any {
		var f map[string]any
		for i := levels - 1; i >= 0; i-- {
			n := map[string]any{"id": strconv.Itoa(1000 + i), "name": "f"}
			if f != nil {
				n["folder"] = []any{f}
			}
			f = n
		}
		top := map[string]any{"id": "1", "folder": []any{f}}
		if link {
			top = map[string]any{"id": "1", "link": []any{f}}
		}
		return map[string]any{"folder": []any{top}}
	}
	for _, c := range []struct {
		name string
		tree any
		n    int
	}{
		{"maxFolders", flat(maxFolders), maxFolders},
		{"one more", flat(maxFolders + 1), -1},
		{"65 levels", deep(65, false), 65},
		{"66 levels", deep(66, false), -1},
		{"66 levels in a share", deep(66, true), -1},
	} {
		d.soap["GetFolder"] = func(map[string]any) any { return c.tree }
		got, err := mb.Folders(context.Background())
		switch {
		case c.n < 0 && !errors.Is(err, core.ErrUnavailable):
			t.Errorf("%s: %d folders, %v", c.name, len(got), err)
		case c.n >= 0 && (err != nil || len(got) != c.n):
			t.Errorf("%s: %d folders, %v; want %d", c.name, len(got), err, c.n)
		}
	}
}

func TestTagIDs(t *testing.T) {
	for t0, want := range map[string][]string{
		"":             nil,
		"64":           {"64"},
		"64,65":        {"64", "65"},
		"64,,x,70":     {"64", "70"},
		"064,-1,0, 64": nil,
		"64 ,+65":      nil,
		"99999999999":  nil,
		"9999999999":   {"9999999999"},
	} {
		if got := tagIDs(t0); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", t0, got, want)
		}
	}
}

// TagID finds a label by its exact name, for the command that writes a grant.
func TestTagID(t *testing.T) {
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	ctx := context.Background()
	tags := []map[string]any{{"id": "64", "name": "Projet"}, {"id": 65, "name": "a,b"}, {"id": "66", "name": `cité "x"`},
		{"id": "67", "name": " bord"}, {"id": "68", "name": "étoile*"}}
	d.soap["GetTag"] = func(map[string]any) any { return map[string]any{"tag": tags} }
	for name, want := range map[string]string{"Projet": "64", "a,b": "65"} {
		if id, found, err := mb.TagID(ctx, name); err != nil || !found || id != want {
			t.Errorf("%q: %q %v %v", name, id, found, err)
		}
	}
	for _, name := range []string{"projet", "Projet ", "a", ""} {
		if id, found, err := mb.TagID(ctx, name); err != nil || found || id != "" {
			t.Errorf("%q: %q %v %v", name, id, found, err)
		}
	}
	for _, name := range []string{`cité "x"`, " bord", "étoile*"} {
		if _, found, err := mb.TagID(ctx, name); !errors.Is(err, core.ErrLabelNotSearchable) || found {
			t.Errorf("%q: %v %v", name, found, err)
		}
	}
	// Two labels of one name, or an identifier out of shape: never expected from Zimbra.
	for _, bad := range []map[string]any{{"id": "70", "name": "Projet"}, {"id": "0", "name": "Zéro"}, {"id": "-3", "name": "Moins"},
		{"name": "Sans"}} {
		tags = append(tags[:5:5], bad)
		name, _ := bad["name"].(string)
		if _, found, err := mb.TagID(ctx, name); !errors.Is(err, core.ErrUnavailable) || found {
			t.Errorf("%v: %v %v", bad, found, err)
		}
	}
	d.soap["GetTag"] = func(map[string]any) any { return fault("service.FAILURE") }
	if _, found, err := mb.TagID(ctx, "Projet"); err == nil || found {
		t.Fatalf("%v %v", found, err)
	}
	if last := d.last("GetTag"); last.Token != d.token || last.Body["_jsns"] != "urn:zimbraMail" {
		t.Fatalf("%+v", last)
	}
}

// A mounted share's item and folder, as Zimbra names them in the account that mounts it.
const (
	remoteHit    = "8a1f2c3d-0000-4000-8000-0123456789ab:9"
	remoteFolder = "8a1f2c3d-0000-4000-8000-0123456789ab:257"
)

func searchHits() any {
	var v any
	json.Unmarshal([]byte(`{"m":[
		{"id":"501","cid":"-501","l":"2","d":1793491200000,"f":"ufa","su":"S1","t":"64,65","tn":"a\\,b,x",
		 "e":[{"t":"f","a":"julie@example.test","p":"Julie"},{"t":"t","a":"me@example.test"},{"t":"c","a":"cc@example.test"}]},
		{"id":"502","cid":"700","l":"300","d":"1793400000000","f":"","su":"S2"},
		{"id":"`+remoteHit+`","l":"400","d":1793300000000,"t":"64","tn":"a\\,b"},
		{"id":"503","l":"`+remoteFolder+`","d":1793200000000},
		{"id":"not an id","l":"2","d":1}],"more":true}`), &v)
	return v
}

func TestSearch(t *testing.T) {
	ctx := context.Background()
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	d.soap["GetTag"] = func(map[string]any) any {
		return map[string]any{"tag": []any{map[string]any{"id": "64", "name": "a,b"}, map[string]any{"id": "65", "name": "x"}}}
	}
	d.soap["Search"] = func(map[string]any) any { return searchHits() }
	// 502's source is gone since the search: 404, and its hit only is unavailable.
	d.sources["501"] = source("text/plain", "Message-ID: <1@example.org>\r\nList-Id: <a.example.org>\r\n")
	page, err := mb.Search(ctx, core.Query{In: []string{"2"}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	// The search as before: neither fetch nor header.
	body := d.last("Search").Body
	if body["types"] != "message" || body["sortBy"] != "dateDesc" || body["limit"] != 10.0 || body["offset"] != 0.0 ||
		body["recip"] != "2" || body["query"] != `underid:2` || len(body) != 7 || body["_jsns"] != nsMail {
		t.Errorf("%v", body)
	}
	// One read per hit returned, its identifier its only parameter: none for the hits dropped.
	if got := d.contentReads(); !slices.Equal(got, []string{"id=501", "id=502"}) {
		t.Errorf("reads %v", got)
	}
	// The share's message, the message in a share's folder, and the identifier that is none are
	// dropped, and counted.
	if len(page.Items) != 2 || page.Dropped != 3 {
		t.Fatalf("%d dropped, %+v", page.Dropped, page.Items)
	}
	first := core.Header{ID: "501", Folder: "2", Subject: "S1", Date: time.UnixMilli(1793491200000), Unread: true,
		Flagged: true, HasAttachment: true, Tags: []string{"a,b", "x"}, TagIDs: []string{"64", "65"},
		From: core.Address{Name: "Julie", Address: "julie@example.test"}, To: []core.Address{{Address: "me@example.test"}},
		Cc:   []core.Address{{Address: "cc@example.test"}},
		Sort: core.SortHeaders{MessageID: []string{" <1@example.org>"}, ListID: []string{" <a.example.org>"}}}
	if !reflect.DeepEqual(page.Items[0], first) {
		t.Errorf("got  %+v\nwant %+v", page.Items[0], first)
	}
	if h := page.Items[1]; h.Thread != "700" || !h.Date.Equal(time.UnixMilli(1793400000000)) || h.Unread || h.TagIDs != nil ||
		!reflect.DeepEqual(h.Sort, core.SortHeaders{Unavailable: true}) {
		t.Errorf("%+v", h)
	}
	if page.Next != "5/1793491201000" {
		t.Fatalf("next %q", page.Next)
	}
	// By label: only the hit that carries its identifier. Zimbra matched the other one by the name,
	// without the label; the share's hits are dropped before. The next page still counts every
	// hit Zimbra gave.
	d.mu.Lock()
	d.reads = nil
	d.mu.Unlock()
	labelled, err := mb.Search(ctx, core.Query{In: []string{"2"}, TagID: "64", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got := d.contentReads(); !slices.Equal(got, []string{"id=501"}) {
		t.Errorf("reads %v", got)
	}
	if body := d.last("Search").Body; body["query"] != `underid:2 tag:"a,b"` {
		t.Errorf("%v", body)
	}
	if len(labelled.Items) != 1 || !reflect.DeepEqual(labelled.Items[0], first) || labelled.Next != "5/1793491201000" {
		t.Fatalf("%+v", labelled)
	}
	// The next page keeps the bound the first one saw.
	if _, err := mb.Search(ctx, core.Query{In: []string{"2"}, Limit: 10, Cursor: page.Next}); err != nil {
		t.Fatal(err)
	}
	if body := d.last("Search").Body; body["offset"] != 5.0 || body["query"] != `(before:1793491201000) underid:2` {
		t.Errorf("%v", body)
	}
}

func TestSearchLabel(t *testing.T) {
	ctx := context.Background()
	q := core.Query{In: []string{"2"}, TagID: "64", Limit: 10}
	for name, c := range map[string]struct {
		tags string
		want error
	}{
		"a label the account no longer has": {`[{"id":"65","name":"partagé"}]`, nil},
		"no label at all":                   {`[]`, nil},
		"a name with a double quote":        {`[{"id":"64","name":"à \"lire\""}]`, core.ErrLabelNotSearchable},
		"a name with a star":                {`[{"id":"64","name":"a*"}]`, core.ErrLabelNotSearchable},
		"a name with a leading space":       {`[{"id":"64","name":" a"}]`, core.ErrLabelNotSearchable},
		"an identifier named twice":         {`[{"id":"64","name":"a"},{"id":64,"name":"b"}]`, core.ErrUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			d, core := newMailboxd(t)
			mb := d.open(t, core)
			var tags any
			json.Unmarshal([]byte(c.tags), &tags)
			d.soap["GetTag"] = func(map[string]any) any { return map[string]any{"tag": tags} }
			d.soap["Search"] = func(map[string]any) any { return searchHits() }
			page, err := mb.Search(ctx, q)
			if !errors.Is(err, c.want) || len(page.Items) != 0 || page.Next != "" {
				t.Fatalf("%+v %v", page, err)
			}
			if slices.Contains(d.names(), "Search") {
				t.Fatal("searched")
			}
		})
	}
	t.Run("an identifier GetTag writes as a number", func(t *testing.T) {
		d, c := newMailboxd(t)
		mb := d.open(t, c)
		d.soap["GetTag"] = func(map[string]any) any { return map[string]any{"tag": []any{map[string]any{"id": 64, "name": "a"}}} }
		d.soap["Search"] = func(map[string]any) any { return map[string]any{} }
		if _, err := mb.Search(ctx, q); err != nil {
			t.Fatal(err)
		}
		if body := d.last("Search").Body; body["query"] != `underid:2 tag:"a"` {
			t.Errorf("%v", body)
		}
	})
	// What Zimbra matches by the name, and that does not carry the label: another label given the
	// name since GetTag, a share's own label of that name.
	t.Run("hits matched by the name only", func(t *testing.T) {
		d, c := newMailboxd(t)
		mb := d.open(t, c)
		d.soap["GetTag"] = func(map[string]any) any { return map[string]any{"tag": []any{map[string]any{"id": "64", "name": "a"}}} }
		var hits any
		json.Unmarshal([]byte(`{"m":[
			{"id":"501","l":"2","d":3,"t":"65","tn":"a"},
			{"id":"502","l":"2","d":2,"t":"64,65","tn":"a,b"},
			{"id":"`+remoteHit+`","l":"400","d":1,"t":"64","tn":"a"}]}`), &hits)
		d.soap["Search"] = func(map[string]any) any { return hits }
		page, err := mb.Search(ctx, q)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != "502" {
			t.Fatalf("%+v %v", page, err)
		}
	})
	t.Run("a label identifier not in decimal form", func(t *testing.T) {
		d, c := newMailboxd(t)
		mb := d.open(t, c)
		d.soap["GetTag"] = func(map[string]any) any { return map[string]any{"tag": []any{map[string]any{"id": "64", "name": "a"}}} }
		page, err := mb.Search(ctx, core.Query{In: []string{"2"}, TagID: "064", Limit: 10})
		if err != nil || len(page.Items) != 0 || slices.Contains(d.names(), "Search") {
			t.Fatalf("%+v %v %v", page, err, d.names())
		}
	})
}

func TestSearchRefused(t *testing.T) {
	ctx := context.Background()
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	d.soap["Search"] = func(map[string]any) any { return searchHits() }
	for name, q := range map[string]core.Query{
		"no limit":              {In: []string{"2"}},
		"too many":              {In: []string{"2"}, Limit: 101},
		"a cursor not ours":     {In: []string{"2"}, Limit: 10, Cursor: "abc"},
		"a cursor at zero":      {In: []string{"2"}, Limit: 10, Cursor: "0/1793491201000"},
		"a cursor past the end": {In: []string{"2"}, Limit: 10, Cursor: "5000/1793491201000"},
		"a cursor padded":       {In: []string{"2"}, Limit: 10, Cursor: "04/1793491201000"},
		"a cursor without pin":  {In: []string{"2"}, Limit: 10, Cursor: "4/0"},
		"the user root":         {In: []string{"1"}, Limit: 10},
	} {
		if _, err := mb.Search(ctx, q); !errors.Is(err, errQuery) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if page, err := mb.Search(ctx, core.Query{Text: `"*\`, In: []string{"2"}, Limit: 10}); err != nil || len(page.Items) != 0 {
		t.Errorf("a search that matches nothing: %+v %v", page, err)
	}
	if slices.Contains(d.names(), "Search") {
		t.Fatal("searched")
	}
	d.token = "tok-new"
	if _, err := mb.Search(ctx, core.Query{In: []string{"2"}, Limit: 10}); !errors.Is(err, ErrSession) || !mb.SessionLost() {
		t.Fatalf("a refused token: %v", err)
	}
}

func message(t *testing.T) any {
	var v any
	if err := json.Unmarshal([]byte(`{"m":[{"id":"501","l":"2","d":1793491200000,"f":"a","su":"S","t":"64","tn":"a\\,b",
		"e":[{"t":"f","a":"julie@example.test"},{"t":"c","a":"cc@example.test","p":"Copie"}],
		"mp":[{"part":"TEXT","ct":"multipart/mixed","mp":[
			{"part":"1","ct":"multipart/alternative","mp":[
				{"part":"1.1","ct":"text/plain"},
				{"part":"1.2","ct":"multipart/related","mp":[
					{"part":"1.2.1","ct":"text/html","body":true,"content":"<p>Zimbra's own</p>"},
					{"part":"1.2.2","ct":"image/png"}]}]},
			{"part":"2","ct":"message/rfc822","mp":[{"part":"2.1","ct":"text/html","body":"1","content":"<p>attached</p>"}]}]}]}]}`), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestMessage(t *testing.T) {
	ctx := context.Background()
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	d.soap["GetMsg"] = func(map[string]any) any { return message(t) }
	d.blobs["501/1.2.1"] = blob{ctype: "text/html; charset=iso-8859-1", body: "<p>caf\xe9</p>"}
	d.blobs["501/1.1"] = blob{ctype: "text/plain; charset=utf-8", body: "plain café"}
	d.sources["501"] = source("text/plain", "Auto-Submitted: auto-replied (zimbra; vacation)\r\nIn-Reply-To: <0@example.org>\r\n")
	m, err := mb.Message(ctx, "501")
	if err != nil {
		t.Fatal(err)
	}
	if m.HTML != "<p>café</p>" || m.Filtered || m.Text != "plain café" || !slices.Equal(m.TagIDs, []string{"64"}) ||
		!slices.Equal(m.Tags, []string{"a,b"}) || !m.HasAttachment || len(m.Cc) != 1 || m.Cc[0].Name != "Copie" {
		t.Fatalf("%+v", m)
	}
	if want := (core.SortHeaders{AutoSubmitted: []string{" auto-replied (zimbra; vacation)"}, InReplyTo: []string{" <0@example.org>"}}); !reflect.DeepEqual(m.Sort, want) {
		t.Errorf("%#v", m.Sort)
	}
	if got := d.contentReads(); !slices.Equal(got, []string{"id=501"}) {
		t.Errorf("reads %v", got)
	}
	// GetMsg as before.
	if body := d.last("GetMsg").Body; len(body) != 2 || body["_jsns"] != nsMail {
		t.Errorf("%v", body)
	}
	spec, _ := d.last("GetMsg").Body["m"].(map[string]any)
	if spec["id"] != "501" || spec["html"] != 1.0 || spec["neuter"] != 0.0 || spec["needExp"] != 1.0 || spec["max"] != float64(maxBody) ||
		len(spec) != 5 {
		t.Errorf("%v", spec)
	}
	t.Run("a header block that cannot be read", func(t *testing.T) {
		d.sources["501"] = status(http.StatusTooManyRequests)
		m, err := mb.Message(ctx, "501")
		if err != nil || m.HTML != "<p>café</p>" || !reflect.DeepEqual(m.Sort, core.SortHeaders{Unavailable: true}) || mb.SessionLost() {
			t.Fatalf("%#v %v", m.Sort, err)
		}
	})
	for _, r := range d.calls {
		if r.Name == "Download" && (r.Body["disp"] != "a" || r.Body["part"] == "2.1") {
			t.Errorf("download %v", r.Body)
		}
	}

	t.Run("Zimbra's version when the original cannot be read", func(t *testing.T) {
		for name, b := range map[string]blob{
			"missing":   {status: http.StatusNotFound},
			"not text":  {ctype: "application/octet-stream", body: "<p>x</p>"},
			"too large": {ctype: "text/html", body: strings.Repeat("a", maxBody+1)},
		} {
			d.blobs["501/1.2.1"] = b
			m, err := mb.Message(ctx, "501")
			// Not the mail as sent: the extractor is told so.
			if err != nil || m.HTML != "<p>Zimbra's own</p>" || !m.Filtered || m.Text != "plain café" {
				t.Errorf("%s: %q %v %q %v", name, m.HTML, m.Filtered, m.Text, err)
			}
		}
		if mb.SessionLost() {
			t.Error("session lost")
		}
	})
	t.Run("a plain message", func(t *testing.T) {
		d.soap["GetMsg"] = func(map[string]any) any {
			return map[string]any{"m": []any{map[string]any{"id": "502", "l": "2", "mp": []any{
				map[string]any{"part": "1", "ct": "text/plain", "body": true, "content": "hello"}}}}}
		}
		if m, err := mb.Message(ctx, "502"); err != nil || m.Text != "hello" || m.HTML != "" {
			t.Fatalf("%+v %v", m, err)
		}
	})
	t.Run("not found", func(t *testing.T) {
		n := len(d.names())
		// A share's message is not found either: it is never read.
		for _, id := range []string{"", "abc", "1 OR 2", "12345678901", remoteHit} {
			if _, err := mb.Message(ctx, id); !errors.Is(err, core.ErrNotFound) {
				t.Errorf("%q: %v", id, err)
			}
		}
		if len(d.names()) != n {
			t.Error("asked mailboxd for an identifier that is not one")
		}
		// A message mailboxd places in a share's folder, or in no folder: not this account's.
		for _, l := range []string{remoteFolder, ""} {
			d.soap["GetMsg"] = func(map[string]any) any {
				return map[string]any{"m": []any{map[string]any{"id": "503", "l": l, "d": 1.0, "su": "x"}}}
			}
			if _, err := mb.Message(ctx, "503"); !errors.Is(err, core.ErrNotFound) {
				t.Errorf("folder %q: %v", l, err)
			}
		}
		d.soap["GetMsg"] = func(map[string]any) any { return fault("mail.NO_SUCH_MSG") }
		if _, err := mb.Message(ctx, "503"); !errors.Is(err, core.ErrNotFound) {
			t.Errorf("no such message: %v", err)
		}
		d.soap["GetMsg"] = func(map[string]any) any { return fault("service.PERM_DENIED") }
		if _, err := mb.Message(ctx, "503"); !errors.Is(err, core.ErrNotFound) {
			t.Errorf("permission denied: %v", err)
		}
		d.soap["GetMsg"] = func(map[string]any) any { return map[string]any{"m": []any{}} }
		if _, err := mb.Message(ctx, "503"); !errors.Is(err, core.ErrNotFound) {
			t.Errorf("no message: %v", err)
		}
	})
	t.Run("a token refused on download", func(t *testing.T) {
		d.soap["GetMsg"] = func(map[string]any) any { return message(t) }
		d.blobs["501/1.2.1"] = blob{status: http.StatusUnauthorized}
		if m, err := mb.Message(ctx, "501"); err != nil || m.HTML != "<p>Zimbra's own</p>" || !mb.SessionLost() {
			t.Fatalf("%q %v %v", m.HTML, err, mb.SessionLost())
		}
	})
	t.Run("a canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := mb.Message(ctx, "501"); !errors.Is(err, core.ErrUnavailable) {
			t.Fatal(err)
		}
	})
}

// The bounds of a body: an alternative shared by two HTML parts is read once, a structure nested
// too deep is not followed, and the originals are read only within maxParts and maxMessage, all or
// nothing.
func TestMessageBounds(t *testing.T) {
	ctx := context.Background()
	part := func(id, ct string, body bool, content string, children ...any) map[string]any {
		p := map[string]any{"part": id, "ct": ct}
		if body {
			p["body"], p["content"] = true, content
		}
		if len(children) > 0 {
			p["mp"] = children
		}
		return p
	}
	msg := func(parts ...any) func(map[string]any) any {
		return func(map[string]any) any {
			return map[string]any{"m": []any{map[string]any{"id": "501", "l": "2", "mp": parts}}}
		}
	}
	downloads := func(d *mailboxd) int {
		n := 0
		for _, r := range d.calls {
			if r.Name == "Download" {
				n++
			}
		}
		return n
	}

	t.Run("one alternative for two HTML parts", func(t *testing.T) {
		d, c := newMailboxd(t)
		mb := d.open(t, c)
		d.soap["GetMsg"] = msg(part("1", "multipart/alternative", false, "",
			part("1.1", "text/plain", false, ""),
			part("1.2", "multipart/related", false, "", part("1.2.1", "text/html", true, "a")),
			part("1.3", "text/html", true, "b")))
		d.blobs["501/1.1"] = blob{ctype: "text/plain", body: "plain"}
		d.blobs["501/1.2.1"] = blob{ctype: "text/html", body: "<p>a</p>"}
		d.blobs["501/1.3"] = blob{ctype: "text/html", body: "<p>b</p>"}
		m, err := mb.Message(ctx, "501")
		if err != nil || m.Text != "plain" || m.HTML != "<p>a</p>\n<hr>\n<p>b</p>" {
			t.Fatalf("%q %q %v", m.Text, m.HTML, err)
		}
	})
	t.Run("a structure nested too deep", func(t *testing.T) {
		for depth, want := range map[int]string{32: "deep", 40: ""} {
			d, c := newMailboxd(t)
			mb := d.open(t, c)
			p := part("x", "text/plain", true, "deep")
			for i := 0; i < depth; i++ {
				p = part("x", "multipart/mixed", false, "", p)
			}
			d.soap["GetMsg"] = msg(p)
			if m, err := mb.Message(ctx, "501"); err != nil || m.Text != want {
				t.Errorf("%d levels: %q %v", depth, m.Text, err)
			}
		}
	})
	t.Run("more parts than maxParts", func(t *testing.T) {
		d, c := newMailboxd(t)
		mb := d.open(t, c)
		var parts, own []string
		var children []any
		for i := 1; i <= maxParts+1; i++ {
			id := strconv.Itoa(i)
			children = append(children, part(id, "text/html", true, "z"+id))
			d.blobs["501/"+id] = blob{ctype: "text/html", body: "original"}
			parts, own = append(parts, id), append(own, "z"+id)
		}
		d.soap["GetMsg"] = msg(part("TEXT", "multipart/mixed", false, "", children...))
		m, err := mb.Message(ctx, "501")
		if err != nil || m.HTML != strings.Join(own, "\n<hr>\n") || downloads(d) != 0 {
			t.Fatalf("%q %v, %d downloads", m.HTML, err, downloads(d))
		}
	})
	t.Run("originals past maxMessage", func(t *testing.T) {
		d, c := newMailboxd(t)
		mb := d.open(t, c)
		big := strings.Repeat("a", maxMessage/3+1)
		var children []any
		var own []string
		for _, id := range []string{"1", "2", "3"} {
			children = append(children, part(id, "text/html", true, "z"+id))
			d.blobs["501/"+id] = blob{ctype: "text/html", body: big}
			own = append(own, "z"+id)
		}
		d.soap["GetMsg"] = msg(part("TEXT", "multipart/mixed", false, "", children...))
		m, err := mb.Message(ctx, "501")
		if err != nil || m.HTML != strings.Join(own, "\n<hr>\n") {
			t.Fatalf("%d bytes, %v", len(m.HTML), err)
		}
	})
}

// Past maxOffset results, no next page.
func TestSearchLastPage(t *testing.T) {
	ctx := context.Background()
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	hits := make([]any, 20)
	for i := range hits {
		hits[i] = map[string]any{"id": strconv.Itoa(600 + i), "l": "2", "d": 1793400000000}
	}
	d.soap["Search"] = func(map[string]any) any { return map[string]any{"m": hits, "more": true} }
	for cursor, want := range map[string]string{"4979/1793491201000": "4999/1793491201000", "4980/1793491201000": ""} {
		page, err := mb.Search(ctx, core.Query{In: []string{"2"}, Limit: 20, Cursor: cursor})
		if err != nil || len(page.Items) != 20 || page.Next != want {
			t.Errorf("%s: %d items, next %q, %v", cursor, len(page.Items), page.Next, err)
		}
	}
}

func TestTranslate(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for _, c := range []struct {
		ctx  context.Context
		err  error
		want error
	}{
		{ctx, nil, nil},
		{ctx, mail.ErrNotFound, core.ErrNotFound},
		{ctx, mail.ErrRefused, core.ErrNotFound},
		{ctx, mail.ErrSession, ErrSession},
		{ctx, mail.ErrUnreached, core.ErrUnavailable},
		{ctx, zimbra.ErrFirewall, core.ErrUnavailable},
		{ctx, &net.OpError{Op: "dial", Err: errors.New("refused")}, core.ErrUnavailable},
		{canceled, mail.ErrNotFound, core.ErrUnavailable},
	} {
		if got := translate(c.ctx, c.err); !errors.Is(got, c.want) || (c.want == nil) != (got == nil) {
			t.Errorf("%v: %v, want %v", c.err, got, c.want)
		}
	}
}

func TestTokenShape(t *testing.T) {
	for tok, want := range map[string]bool{"0_abc.def-1": true, "": false, "a b": false, "a;b": false, "a,b": false,
		`a"b`: false, `a\b`: false, "a\x7f": false, "é": false, strings.Repeat("a", maxToken): true,
		strings.Repeat("a", maxToken+1): false} {
		if tokenShape(tok) != want {
			t.Errorf("%q", tok)
		}
	}
}

// The password goes out as a JSON string written by hand: whatever its bytes, it stays one string.
func FuzzAppendJSONString(f *testing.F) {
	for _, s := range []string{"", "a", `"`, `\`, "\x00\x1f\x7f", "é", "\xff", `","password":{"_content":"x"}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, s []byte) {
		out := appendJSONString(nil, s)
		var got string
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("%q: %q is not a JSON string: %v", s, out, err)
		}
		if utf8.Valid(s) && got != string(s) {
			t.Fatalf("%q read back as %q", s, got)
		}
	})
}

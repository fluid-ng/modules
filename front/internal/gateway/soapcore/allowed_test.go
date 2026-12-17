// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/soapcore/wire"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// appPasswords makes the fake take the three requests on application passwords with its token, as
// a session of the account may: what the client refuses of them, it refuses itself.
func (d *mailboxd) appPasswords() {
	d.soap["CreateAppSpecificPassword"] = func(map[string]any) any {
		return map[string]any{"pw": "abcdefghijklmnop"}
	}
	d.soap["GetAppSpecificPasswords"] = func(map[string]any) any {
		return map[string]any{"appSpecificPasswords": map[string]any{"passwordData": []any{
			map[string]any{"appName": "MCP — outil", "created": 1763600000000}}}}
	}
	d.soap["RevokeAppSpecificPassword"] = func(map[string]any) any { return map[string]any{} }
}

// The namespaces the fake reads requests in.
const (
	nsMail    = "urn:zimbraMail"
	nsAccount = "urn:zimbraAccount"
)

// The core and its mailboxes reach mailboxd through wire alone: the core is given a client of the
// lists and keeps it, and neither its configuration, nor it, nor a mailbox holds a client of
// mailboxd, which would send any request. A field added to one of them with that client fails here,
// as the requests off the lists fail to compile.
func TestMailboxdIsReachedThroughWire(t *testing.T) {
	raw := []reflect.Type{reflect.TypeFor[zimbra.Client](), reflect.TypeFor[*zimbra.Client]()}
	for _, typ := range []reflect.Type{reflect.TypeFor[Config](), reflect.TypeFor[Core](), reflect.TypeFor[Mailbox]()} {
		for f := range typ.Fields() {
			if slices.Contains(raw, f.Type) {
				t.Errorf("%s.%s is a %s", typ.Name(), f.Name, f.Type)
			}
		}
	}
	if f, ok := reflect.TypeFor[Core]().FieldByName("mail"); !ok || f.Type != reflect.TypeFor[*wire.Client]() {
		t.Errorf("Core.mail: %v", f.Type)
	}
	if f, ok := reflect.TypeFor[Config]().FieldByName("Mail"); !ok || f.Type != reflect.TypeFor[*wire.Client]() {
		t.Errorf("Config.Mail: %v", f.Type)
	}
}

// A mailbox's call sends the reading of a mailbox alone: the retiring requests and the zero value,
// the only other requests this package can name, are refused before anything reaches the network,
// though the fake would answer, and the refusal neither makes the mailbox unavailable nor loses its
// session.
func TestOffTheReadingListIsNotSent(t *testing.T) {
	for _, r := range []wire.Request{wire.GetAppPasswords, wire.RevokeAppPassword, {}} {
		t.Run(r.String(), func(t *testing.T) {
			d, c := newMailboxd(t)
			d.appPasswords()
			mb := d.open(t, c)
			before := len(d.names())
			d.mu.Lock()
			sent := len(d.paths)
			d.mu.Unlock()
			err := mb.call(context.Background(), r, map[string]any{"appName": "MCP — outil"}, nil)
			if !errors.Is(err, ErrNotAllowed) || errors.Is(err, core.ErrUnavailable) || mb.SessionLost() {
				t.Fatalf("mailbox: %v, session lost %v", err, mb.SessionLost())
			}
			if names := d.names(); len(names) != before {
				t.Fatalf("sent: %v", names[before:])
			}
			d.mu.Lock()
			paths := d.paths[sent:]
			d.mu.Unlock()
			if len(paths) != 0 {
				t.Fatalf("on the wire: %v", paths)
			}
		})
	}
}

// The fake does take the requests on application passwords with the client's token: the refusal
// above is the client's own.
func TestTheFakeTakesAppPasswordRequests(t *testing.T) {
	d, _ := newMailboxd(t)
	d.appPasswords()
	for _, name := range []string{"CreateAppSpecificPassword", "GetAppSpecificPasswords", "RevokeAppSpecificPassword"} {
		var out map[string]any
		if err := d.client.Call(context.Background(), d.token, name, map[string]any{"_jsns": nsAccount}, &out); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// What the client writes is the list's request in its own namespace, whatever the body carries.
func TestRequestNamespaceIsTheLists(t *testing.T) {
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	d.soap["GetFolder"] = func(map[string]any) any { return map[string]any{"folder": []any{map[string]any{"id": "1"}}} }
	if err := mb.call(context.Background(), wire.GetFolder, map[string]any{"_jsns": "urn:zimbraAdmin"}, nil); err != nil {
		t.Fatal(err)
	}
	if ns := d.last("GetFolder").Body["_jsns"]; ns != nsMail {
		t.Fatalf("namespace %v", ns)
	}
}

// Every request the client sent while it logged in, opened a mailbox, read its folders, its
// labels, a search and a message, then logged out, is AuthRequest or on the reading list.
func TestEverySentRequestIsListed(t *testing.T) {
	d, c := newMailboxd(t)
	if _, err := c.Login(context.Background(), "me@example.test", []byte("abcdefghijklmnop")); err != nil {
		t.Fatal(err)
	}
	mb := d.open(t, c)
	d.soap["GetFolder"] = func(map[string]any) any {
		return map[string]any{"folder": []any{map[string]any{"id": "1", "folder": []any{map[string]any{"id": "2", "name": "Inbox", "view": "message"}}}}}
	}
	d.soap["GetTag"] = func(map[string]any) any {
		return map[string]any{"tag": []any{map[string]any{"id": "64", "name": "suivi"}}}
	}
	d.soap["Search"] = func(map[string]any) any { return searchHits() }
	d.soap["GetMsg"] = func(map[string]any) any { return message(t) }
	d.soap["EndSession"] = func(map[string]any) any { return map[string]any{} }
	ctx := context.Background()
	if _, err := mb.Folders(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mb.TagID(ctx, "suivi"); err != nil {
		t.Fatal(err)
	}
	if _, err := mb.Search(ctx, core.Query{In: []string{"2"}, Limit: 10}); err != nil {
		t.Fatal(err)
	}
	d.blobs["501/1.2.1"] = blob{ctype: "text/html; charset=utf-8", body: "<p>x</p>"}
	if _, err := mb.Message(ctx, "501"); err != nil {
		t.Fatal(err)
	}
	if err := c.Logout(ctx, d.token); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	listed := map[string]bool{"{" + nsAccount + "}AuthRequest": true}
	for _, r := range []wire.Request{wire.GetInfo, wire.EndSession, wire.GetFolder, wire.GetTag, wire.Search, wire.GetMsg} {
		listed[r.String()] = true
	}
	seen := map[string]bool{}
	for _, r := range d.calls {
		if r.Name == "Download" {
			continue
		}
		ns, _ := r.Body["_jsns"].(string)
		if q := "{" + ns + "}" + r.Name + "Request"; !listed[q] {
			t.Errorf("sent %s, not on the list", q)
		}
		seen[r.Name] = true
	}
	for _, name := range []string{"Auth", "GetInfo", "GetFolder", "GetTag", "Search", "GetMsg", "EndSession"} {
		if !seen[name] {
			t.Errorf("%s not seen: %v", name, seen)
		}
	}
}

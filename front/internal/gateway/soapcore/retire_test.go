// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// held is an account's list of application passwords, by name, with their creation date as Zimbra
// writes it, a number or its text. The fake's list gives it, and its revocation edits it.
type held struct {
	mu      sync.Mutex
	created map[string]any
	asList  bool // the list as a list of one element
	keep    bool // the revocation answers, and removes nothing
}

func (h *held) serve(d *mailboxd) {
	d.soap["GetAppSpecificPasswords"] = func(map[string]any) any {
		h.mu.Lock()
		defer h.mu.Unlock()
		var data []any
		for name, c := range h.created {
			data = append(data, map[string]any{"appName": name, "created": c})
		}
		list := map[string]any{"passwordData": data}
		if h.asList {
			return map[string]any{"appSpecificPasswords": []any{list}}
		}
		return map[string]any{"appSpecificPasswords": list}
	}
	d.soap["RevokeAppSpecificPassword"] = func(body map[string]any) any {
		h.mu.Lock()
		defer h.mu.Unlock()
		if !h.keep {
			name, _ := body["appName"].(string)
			delete(h.created, name)
		}
		return map[string]any{}
	}
}

func (h *held) names() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for name := range h.created {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// Retire reads the list, revokes the password by its name in the account's namespace, and reads
// the list again: three requests, and nothing else. The other passwords stay. The creation date is
// the list's, a number or its text, in one form of the list or the other.
func TestRetire(t *testing.T) {
	for name, asList := range map[string]bool{"one element": false, "a list of one": true} {
		t.Run(name, func(t *testing.T) {
			d, c := newMailboxd(t)
			h := &held{created: map[string]any{"MCP — outil": 1763600000007, "MCP — autre": "1763600000000", "Thunderbird": 1700000000000},
				asList: asList}
			h.serve(d)
			r, err := c.Retire(context.Background(), d.token, "MCP — outil")
			if err != nil || !r.Listed || !r.Created.Equal(time.UnixMilli(1763600000007)) || r.Created.Location() != time.UTC {
				t.Fatalf("%+v %v", r, err)
			}
			if names := d.names(); !slices.Equal(names, []string{"GetAppSpecificPasswords", "RevokeAppSpecificPassword", "GetAppSpecificPasswords"}) {
				t.Fatalf("sent %v", names)
			}
			if body := d.last("RevokeAppSpecificPassword").Body; body["appName"] != "MCP — outil" || body["_jsns"] != nsAccount || len(body) != 2 {
				t.Fatalf("%v", body)
			}
			if body := d.last("GetAppSpecificPasswords").Body; body["_jsns"] != nsAccount || len(body) != 1 {
				t.Fatalf("%v", body)
			}
			if left := h.names(); !slices.Equal(left, []string{"MCP — autre", "Thunderbird"}) {
				t.Fatalf("left %v", left)
			}
			r, err = c.Retire(context.Background(), d.token, "MCP — autre")
			if err != nil || !r.Created.Equal(time.UnixMilli(1763600000000)) {
				t.Fatalf("a date as text: %+v %v", r, err)
			}
		})
	}
}

// What Retire cannot do, it says: the list refused, the revocation refused, the name still listed
// after its revocation, the session refused. A name the list does not have is not revoked. A date the
// list does not give, or gives unreadable, is zero.
func TestRetireFailures(t *testing.T) {
	ctx := context.Background()
	made := time.UnixMilli(1763600000007).UTC()
	t.Run("not listed", func(t *testing.T) {
		d, c := newMailboxd(t)
		(&held{created: map[string]any{"Thunderbird": 1700000000000}}).serve(d)
		r, err := c.Retire(ctx, d.token, "MCP — outil")
		if err != nil || r.Listed || !r.Created.IsZero() || !slices.Equal(d.names(), []string{"GetAppSpecificPasswords"}) {
			t.Fatalf("%+v %v %v", r, err, d.names())
		}
	})
	t.Run("an empty list", func(t *testing.T) {
		d, c := newMailboxd(t)
		d.soap["GetAppSpecificPasswords"] = func(map[string]any) any { return map[string]any{} }
		if r, err := c.Retire(ctx, d.token, "MCP — outil"); err != nil || r.Listed {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("still listed", func(t *testing.T) {
		d, c := newMailboxd(t)
		(&held{created: map[string]any{"MCP — outil": 1763600000007}, keep: true}).serve(d)
		r, err := c.Retire(ctx, d.token, "MCP — outil")
		if !errors.Is(err, ErrStillListed) || !r.Listed || !r.Created.Equal(made) {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("list refused", func(t *testing.T) {
		d, c := newMailboxd(t)
		d.soap["GetAppSpecificPasswords"] = func(map[string]any) any { return fault("service.PERM_DENIED") }
		r, err := c.Retire(ctx, d.token, "MCP — outil")
		if err == nil || r.Listed || slices.Contains(d.names(), "RevokeAppSpecificPassword") {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("revocation refused", func(t *testing.T) {
		d, c := newMailboxd(t)
		(&held{created: map[string]any{"MCP — outil": 1763600000007}}).serve(d)
		d.soap["RevokeAppSpecificPassword"] = func(map[string]any) any { return fault("service.FAILURE") }
		r, err := c.Retire(ctx, d.token, "MCP — outil")
		if err == nil || errors.Is(err, ErrStillListed) || !r.Listed || !r.Created.Equal(made) {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("list refused after the revocation", func(t *testing.T) {
		d, c := newMailboxd(t)
		h := &held{created: map[string]any{"MCP — outil": 1763600000007}}
		h.serve(d)
		list := d.soap["GetAppSpecificPasswords"]
		n := 0
		d.soap["GetAppSpecificPasswords"] = func(b map[string]any) any {
			if n++; n == 2 {
				return fault("service.FAILURE")
			}
			return list(b)
		}
		if r, err := c.Retire(ctx, d.token, "MCP — outil"); err == nil || !r.Listed || !r.Created.Equal(made) {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("the list read again is refused to the session", func(t *testing.T) {
		// The fake refuses the list read again with the same token, after an accepted revocation: not an
		// error, Unverified.
		d, c := newMailboxd(t)
		h := &held{created: map[string]any{"MCP — outil": 1763600000007}}
		h.serve(d)
		revoke := d.soap["RevokeAppSpecificPassword"]
		d.soap["RevokeAppSpecificPassword"] = func(b map[string]any) any {
			out := revoke(b)
			d.mu.Lock()
			d.token = "cut"
			d.mu.Unlock()
			return out
		}
		token := d.token
		r, err := c.Retire(ctx, token, "MCP — outil")
		if err != nil || !r.Listed || !r.Unverified || !r.Created.Equal(made) || len(h.names()) != 0 {
			t.Fatalf("%+v %v %v", r, err, h.names())
		}
	})
	t.Run("session refused", func(t *testing.T) {
		d, c := newMailboxd(t)
		(&held{created: map[string]any{"MCP — outil": 1763600000007}}).serve(d)
		if _, err := c.Retire(ctx, "tok-old", "MCP — outil"); !errors.Is(err, ErrSession) {
			t.Fatal(err)
		}
	})
	for name, created := range map[string]any{"no date": nil, "a date unreadable": "hier", "a date at zero": 0} {
		t.Run(name, func(t *testing.T) {
			d, c := newMailboxd(t)
			(&held{created: map[string]any{"MCP — outil": created}}).serve(d)
			if r, err := c.Retire(ctx, d.token, "MCP — outil"); err != nil || !r.Listed || !r.Created.IsZero() {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}

// The requests of retiring are reached from one path alone: in the whole module, SendRetiring is
// called by Core.Retire alone, a client of the lists is made only where a core is (the gateway's
// serve and grant, and the bench's), and a method Retire is called by the door's adapter of a core
// (Of) and the door's retire alone, which the door calls for a grant it kills. No tool reaches
// them, and no command but one: the issuer on the Go core (issue.OnCore.end, through its adapter
// ofGo) retires the secret it has just made, when the grant fails, with the token that secret
// opened, and the Go core retires the secret a token comes from, no other. The test files are left
// out: they call them to test them.
func TestRetiringIsReachedFromOnePath(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	callers := map[string][]string{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			switch e.Name() {
			case "vendor", "testdata", "node_modules", ".git":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			where := f.Name.Name + "." + fn.Name.Name
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				recv := fn.Recv.List[0].Type
				if s, ok := recv.(*ast.StarExpr); ok {
					recv = s.X
				}
				switch g := recv.(type) { // a generic type's receiver, of[M] or of[K, V]
				case *ast.IndexExpr:
					recv = g.X
				case *ast.IndexListExpr:
					recv = g.X
				}
				if id, ok := recv.(*ast.Ident); ok {
					where = f.Name.Name + "." + id.Name + "." + fn.Name.Name
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				var name string
				switch f := call.Fun.(type) {
				case *ast.Ident:
					name = f.Name
				case *ast.SelectorExpr:
					name = f.Sel.Name
					if pkg, ok := f.X.(*ast.Ident); ok && pkg.Name == "wire" {
						name = "wire." + name
					}
				}
				switch name {
				case "SendRetiring", "Retire", "wire.New":
					callers[name] = append(callers[name], where)
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{
		"SendRetiring": {"soapcore.Core.Retire", "soapcore.Core.Retire"}, // the list, and the revocation
		"wire.New":     {"main.granter.start", "main.run.openGateway", "main.serveSockets"},
		"Retire":       {"door.Door.retire", "door.of.Retire", "issue.OnCore.end", "issue.ofGo.Retire"},
	} {
		got := slices.Sorted(slices.Values(callers[name]))
		if !slices.Equal(got, want) {
			t.Errorf("%s called from %v, want %v", name, got, want)
		}
	}
}

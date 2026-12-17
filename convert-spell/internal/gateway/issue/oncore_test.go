// SPDX-License-Identifier: AGPL-3.0-or-later

package issue

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

const (
	goAccount = "1b4e28ba-2fa1-11d2-883f-0016d3cca427"
	goAddress = "anna@example.test"
	goSecret  = "gateway-secret-value"
)

// goMailbox is an account of the Go core: an inbox, a trash, and the label "Projets".
type goMailbox struct{}

func (goMailbox) Folders(context.Context) ([]core.Folder, error) {
	return []core.Folder{
		{ID: "f-inbox", Name: "Inbox", Path: "Inbox", Role: core.RoleInbox, Mail: true, Count: 3},
		{ID: "f-trash", Name: "Trash", Path: "Trash", Role: core.RoleTrash, Mail: true},
	}, nil
}

func (goMailbox) TagID(_ context.Context, name string) (string, bool, error) {
	if name == "Projets" {
		return "k-projets", true, nil
	}
	return "", false, nil
}

func (goMailbox) PasswordChanged() string { return "" }

// goCore is the Go core as the issuer sees it: one account, whose address is goAddress whatever
// address the secret was opened with. It writes what it is asked, in order.
type goCore struct {
	calls    []string
	secret   []byte // what LoginSecret was given, before it cleared it
	loginErr error
}

func (c *goCore) LoginSecret(_ context.Context, address, name string, secret []byte) (string, error) {
	c.calls = append(c.calls, "login "+address+" "+name)
	c.secret = bytes.Clone(secret)
	clear(secret)
	if c.loginErr != nil {
		return "", c.loginErr
	}
	return "tok", nil
}

func (c *goCore) Logout(_ context.Context, token string) error {
	c.calls = append(c.calls, "logout "+token)
	return nil
}

func (c *goCore) Account(context.Context, string) (string, string, error) {
	c.calls = append(c.calls, "account")
	return goAccount, goAddress, nil
}

func (c *goCore) Open(_ context.Context, _, id string) (*goMailbox, error) {
	c.calls = append(c.calls, "open "+id)
	return &goMailbox{}, nil
}

func (c *goCore) Retire(_ context.Context, token, name string) (core.Retirement, error) {
	c.calls = append(c.calls, "retire "+token+" "+name)
	return core.Retirement{Listed: true}, nil
}

type onCoreFixture struct {
	store    *grant.Store
	core     *goCore
	on       *OnCore
	out, err *bytes.Buffer
	asked    int // the secrets newSecret made
}

// newOnCore opens a store whose domain example.test is open, the account not activated.
func newOnCore(t *testing.T) *onCoreFixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := grant.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.OpenDomain("example.test", grant.DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	f := &onCoreFixture{store: store, core: &goCore{}, out: &bytes.Buffer{}, err: &bytes.Buffer{}}
	now := time.Now().UTC().Truncate(time.Second)
	f.on = &OnCore{Store: store, Core: OfGo[*goMailbox](f.core), Out: f.out, ErrOut: f.err, Now: func() time.Time { return now }}
	return f
}

func (f *onCoreFixture) newSecret(_ context.Context, name string) ([]byte, error) {
	f.asked++
	if name != "MCP — Essai" {
		return nil, errors.New("unexpected name " + name)
	}
	return []byte(goSecret), nil
}

func onCoreRequest(address, label string) *Request {
	return &Request{Terms: grant.Terms{Address: address, Name: "Essai", Scopes: []tools.Scope{tools.ScopeSearch, tools.ScopeRead},
		Caps: grant.DefaultCaps}, Label: label, Lifetime: 24 * time.Hour}
}

// TestOnCoreIssues: an account already active gets its grant with the secret the core made, for
// the account's own address and identifier; the token the secret opened is ended, the secret kept.
func TestOnCoreIssues(t *testing.T) {
	f := newOnCore(t)
	if err := f.store.Activate(goAccount, goAddress); err != nil {
		t.Fatal(err)
	}
	var bearer string
	g, activated, err := f.on.Issue(context.Background(), onCoreRequest("Anna.Alias@Example.test", "Projets"), false, f.newSecret,
		func(tok grant.Token, _ *grant.Grant) error { bearer = tok.Reveal(); return nil })
	if err != nil || activated {
		t.Fatalf("issue: activated %t, %v", activated, err)
	}
	if g.Account != goAccount || g.Address != goAddress || g.Credential != grant.CredentialCore || !g.OnCore() ||
		g.Perimeter.TagID != "k-projets" {
		t.Errorf("grant: %+v", g.Terms)
	}
	if want := []string{"login anna.alias@example.test MCP — Essai", "account", "open " + goAccount, "logout tok"}; !slices.Equal(f.core.calls, want) {
		t.Errorf("calls %q, want %q", f.core.calls, want)
	}
	if string(f.core.secret) != goSecret {
		t.Errorf("LoginSecret was given %q", f.core.secret)
	}
	if !strings.Contains(f.out.String(), "anna.alias@example.test is another address of "+goAddress) {
		t.Errorf("out: %q", f.out.String())
	}
	got, tok, err := f.store.Check(bearer, netip.MustParseAddr("192.0.2.1"))
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	sealed, err := f.store.Password(got, tok)
	if err != nil || string(sealed) != goSecret {
		t.Errorf("sealed %q, %v", sealed, err)
	}
}

// TestOnCoreActivates: an account that has not activated MCP is refused, its secret retired, unless
// activate is asked, which activates it with the grant.
func TestOnCoreActivates(t *testing.T) {
	f := newOnCore(t)
	ctx := context.Background()
	deliver := func(grant.Token, *grant.Grant) error { return nil }
	_, activated, err := f.on.Issue(ctx, onCoreRequest(goAddress, ""), false, f.newSecret, deliver)
	if !errors.Is(err, grant.ErrDoorClosed) || activated || !strings.Contains(err.Error(), "mcp grant --activate") {
		t.Fatalf("without activate: activated %t, %v", activated, err)
	}
	if want := []string{"login " + goAddress + " MCP — Essai", "account", "retire tok MCP — Essai", "logout tok"}; !slices.Equal(f.core.calls, want) {
		t.Errorf("calls %q, want %q", f.core.calls, want)
	}
	if d, err := f.store.DoorFor(goAccount); err != nil || d.OpensFor(goAccount, goAddress) {
		t.Fatalf("activated without activate: %v", err)
	}
	f.core.calls = nil
	var told []string
	f.on.Activated = func(id, address string) { told = append(told, id+" "+address) }
	g, activated, err := f.on.Issue(ctx, onCoreRequest(goAddress, ""), true, f.newSecret, deliver)
	if err != nil || !activated || !slices.Equal(told, []string{goAccount + " " + goAddress}) {
		t.Fatalf("with activate: activated %t, told %q, %v", activated, told, err)
	}
	d, err := f.store.DoorFor(goAccount)
	if err != nil || !d.OpensFor(goAccount, goAddress) || !d.MadeDuring(goAccount, g.ID) {
		t.Errorf("door after activate: %v", err)
	}
	if !strings.Contains(f.out.String(), "MCP is activated for "+goAddress) {
		t.Errorf("out: %q", f.out.String())
	}
	// Active already: activate keeps the activation, and says nothing.
	if _, err := f.store.Revoke(g.ID); err != nil {
		t.Fatal(err)
	}
	if _, activated, err = f.on.Issue(ctx, onCoreRequest(goAddress, ""), true, f.newSecret, deliver); err != nil || activated || len(told) != 1 {
		t.Errorf("active already: activated %t, told %q, %v", activated, told, err)
	}
}

// TestOnCoreAsksNothingWhileRefused: a domain closed, an address closed one by one, or a grant of
// the name at that address are refused before the secret is made: the user gives no password.
func TestOnCoreAsksNothingWhileRefused(t *testing.T) {
	ctx := context.Background()
	deliver := func(grant.Token, *grant.Grant) error { return nil }

	f := newOnCore(t)
	if _, _, err := f.on.Issue(ctx, onCoreRequest("bob@elsewhere.test", ""), true, f.newSecret, deliver); !errors.Is(err, grant.ErrDoorClosed) {
		t.Errorf("domain closed: %v", err)
	}
	// Closed by its identifier, the account is known by the address it had then.
	if _, err := f.store.CloseAccount(goAccount, goAddress); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.on.Issue(ctx, onCoreRequest("Anna@example.test", ""), true, f.newSecret, deliver); !errors.Is(err, grant.ErrDoorClosed) {
		t.Errorf("account closed: %v", err)
	}
	if f.asked != 0 || len(f.core.calls) != 0 {
		t.Errorf("asked %d secrets, calls %q", f.asked, f.core.calls)
	}

	f = newOnCore(t)
	if err := f.store.Activate(goAccount, goAddress); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.Create(grant.Terms{Account: goAccount, Address: goAddress, Name: "Essai", Scopes: []tools.Scope{tools.ScopeSearch},
		Caps: grant.DefaultCaps, Credential: grant.CredentialCore}, []byte("x"), grant.Span(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.on.Issue(ctx, onCoreRequest(goAddress, ""), true, f.newSecret, deliver); !errors.Is(err, grant.ErrNameTaken) {
		t.Errorf("name taken: %v", err)
	}
	if f.asked != 0 || len(f.core.calls) != 0 {
		t.Errorf("asked %d secrets, calls %q", f.asked, f.core.calls)
	}
}

// TestOnCoreRetiresWhatFails: once the secret is made, a refusal of the perimeter, or a deliver
// that fails, retires it and ends the token; a secret that does not open is said, and left.
func TestOnCoreRetiresWhatFails(t *testing.T) {
	ctx := context.Background()
	f := newOnCore(t)
	if err := f.store.Activate(goAccount, goAddress); err != nil {
		t.Fatal(err)
	}
	_, _, err := f.on.Issue(ctx, onCoreRequest(goAddress, "Absent"), false, f.newSecret, func(grant.Token, *grant.Grant) error { return nil })
	if !errors.Is(err, ErrLabelNotFound) {
		t.Errorf("label: %v", err)
	}
	want := []string{"login " + goAddress + " MCP — Essai", "account", "open " + goAccount, "retire tok MCP — Essai", "logout tok"}
	if !slices.Equal(f.core.calls, want) {
		t.Errorf("calls %q, want %q", f.core.calls, want)
	}

	f.core.calls = nil
	_, _, err = f.on.Issue(ctx, onCoreRequest(goAddress, ""), false, f.newSecret, func(grant.Token, *grant.Grant) error { return errors.New("no terminal") })
	if err == nil || !strings.Contains(err.Error(), "the grant is removed") {
		t.Errorf("deliver: %v", err)
	}
	if !slices.Equal(f.core.calls, want) {
		t.Errorf("calls %q, want %q", f.core.calls, want)
	}
	if all, _, err := f.store.List(); err != nil || len(all) != 0 {
		t.Errorf("grants left: %d, %v", len(all), err)
	}

	f.core.calls, f.core.loginErr = nil, core.ErrLoginRefused
	if _, _, err = f.on.Issue(ctx, onCoreRequest(goAddress, ""), false, f.newSecret, nil); !errors.Is(err, core.ErrLoginRefused) {
		t.Errorf("login: %v", err)
	}
	if want := []string{"login " + goAddress + " MCP — Essai"}; !slices.Equal(f.core.calls, want) {
		t.Errorf("calls %q, want %q", f.core.calls, want)
	}
	if !strings.Contains(f.err.String(), "\"MCP — Essai\" is made in the account, and does not open") {
		t.Errorf("errout: %q", f.err.String())
	}
}

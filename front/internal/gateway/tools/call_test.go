// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // as in the gateway's binary: Europe/Paris loads where the system has no zone database

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
)

var testNow = time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)

const (
	accountA = "acct-a"
	accountB = "acct-b"
)

type fixture struct {
	core   *fakecore.Core
	seed   fakecore.Seeded // account A
	other  fakecore.Seeded // account B, same synthetic mailbox
	env    *Env            // account A
	envB   *Env
	now    time.Time
	alarms []string
	budget int // the last budget the extractor received
	// The accounts as the core names them, and whether the mailboxes are the Go core's: gocore
	// over fakecore's GoSocket (newGoFixture), whose identifiers are fakecore's in a uuid.
	acctA, acctB string
	onGo         bool
}

// plainText stands in for the extractor: the text part, cut at the budget.
func (f *fixture) plainText(_ context.Context, m core.Message, budget int) Body {
	f.budget = budget
	r := []rune(m.Text)
	if len(r) > budget {
		return Body{Text: string(r[:budget]), Truncated: true}
	}
	return Body{Text: m.Text}
}

func newFixture(t testing.TB, p perimeter.Perimeter, scopes ...Scope) *fixture {
	t.Helper()
	f := seeded(accountA, accountB)
	open := func(account string) core.Mailbox {
		mb, err := f.core.Open(context.Background(), account)
		if err != nil {
			t.Fatal(err)
		}
		return mb
	}
	f.envs(t, open, p, scopes...)
	return f
}

// seeded is a fixture whose core holds both accounts, each with the synthetic mailbox, and no
// environment yet.
func seeded(a, b string) *fixture {
	c := fakecore.New()
	c.AddAccount(a, "essai-a@example.test")
	c.AddAccount(b, "essai-b@example.test")
	f := &fixture{core: c, now: testNow, acctA: a, acctB: b}
	f.seed = fakecore.Seed(c, a, "essai-a@example.test", testNow)
	f.other = fakecore.Seed(c, b, "essai-b@example.test", testNow)
	return f
}

// envs gives both accounts their environment, on the mailboxes open opens.
func (f *fixture) envs(t testing.TB, open func(account string) core.Mailbox, p perimeter.Perimeter, scopes ...Scope) {
	t.Helper()
	ids, err := opaque.New(bytes.Repeat([]byte{7}, opaque.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	if len(scopes) == 0 {
		scopes = []Scope{ScopeSearch, ScopeRead}
	}
	env := func(account string) *Env {
		return &Env{
			Mailbox: open(account), Scopes: scopes, Perimeter: p, IDs: ids, Extract: f.plainText,
			Now:   func() time.Time { return f.now },
			Alarm: func(reason string) { f.alarms = append(f.alarms, reason) },
		}
	}
	f.env, f.envB = env(f.acctA), env(f.acctB)
}

// cores are the fixtures a trial runs on: fakecore as the tools see it, and the Go core's
// mailboxes through gocore.
var cores = []struct {
	name string
	new  func(testing.TB, perimeter.Perimeter, ...Scope) *fixture
}{{"fakecore", newFixture}, {"gocore", newGoFixture}}

// cid is a fakecore identifier as the fixture's core names it.
func (f *fixture) cid(id string) string {
	if f.onGo {
		return fakecore.UUID(id)
	}
	return id
}

// inside lists the messages of account A inside the default perimeter, by core identifier.
func (f *fixture) inside() []string {
	s := f.seed
	return append([]string{s.Ordinary, s.External, s.Tagged, s.SameName, s.Old, s.InAcme, s.InPrivate, s.Sent, s.List,
		s.Vacation}, s.Hidden...)
}

func (f *fixture) outside() []string {
	return []string{f.seed.Junk, f.seed.Trash, f.seed.InShared, f.seed.InSharedSub}
}

func (f *fixture) seal(kind opaque.Kind, id string) string {
	return f.env.IDs.Seal(kind, f.acctA, f.cid(id))
}

type searchOut struct {
	Items []headerItem `json:"items"`
	Next  string       `json:"next"`
}

func call(t testing.TB, env *Env, name, args string) (any, *Problem) {
	t.Helper()
	out, p := Call(context.Background(), env, name, json.RawMessage(args))
	if p != nil {
		return nil, p
	}
	b, err := json.Marshal(out.Value)
	if err != nil {
		t.Fatal(err)
	}
	return b, nil
}

func (f *fixture) search(t testing.TB, args string) searchOut {
	t.Helper()
	b, p := call(t, f.env, NameSearch, args)
	if p != nil {
		t.Fatalf("mail_search %s: %s (%s)", args, p.Code, p.Detail)
	}
	var s searchOut
	if err := json.Unmarshal(b.([]byte), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *fixture) read(t testing.TB, args string) messageItem {
	t.Helper()
	b, p := call(t, f.env, NameRead, args)
	if p != nil {
		t.Fatalf("mail_read %s: %s (%s)", args, p.Code, p.Detail)
	}
	var m messageItem
	if err := json.Unmarshal(b.([]byte), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// coreIDs opens the identifiers of a page back to fakecore's identifiers: each must open for
// account A.
func (f *fixture) coreIDs(t testing.TB, items []headerItem) []string {
	t.Helper()
	var out []string
	for _, h := range items {
		id, err := f.env.IDs.Open(opaque.Message, f.acctA, h.ID)
		if err != nil {
			t.Fatalf("an identifier handed out does not open: %s", h.ID)
		}
		if f.onGo {
			if id, err = fromUUID(id); err != nil {
				t.Fatal(err)
			}
		}
		out = append(out, id)
	}
	return out
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func TestCatalog(t *testing.T) {
	if got := Catalog(nil); len(got) != 0 {
		t.Fatalf("no scope, %d tools", len(got))
	}
	names := func(ts []Tool) (out []string) {
		for _, x := range ts {
			out = append(out, x.Name)
		}
		return out
	}
	if got := names(Catalog([]Scope{ScopeSearch})); !slices.Equal(got, []string{NameFolders, NameSearch}) {
		t.Fatalf("search scope: %v", got)
	}
	if got := names(Catalog([]Scope{ScopeRead, ScopeSearch})); !slices.Equal(got, []string{NameFolders, NameSearch, NameRead}) {
		t.Fatalf("both scopes: %v", got)
	}
	for _, x := range slices.Concat(catalogue, moduleCatalogue) {
		var schema struct {
			Type       string         `json:"type"`
			Additional *bool          `json:"additionalProperties"`
			Properties map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(x.InputSchema, &schema); err != nil {
			t.Fatalf("%s: %v", x.Name, err)
		}
		if schema.Type != "object" || schema.Additional == nil || *schema.Additional {
			t.Errorf("%s: the schema must be a closed object", x.Name)
		}
		if !x.Annotations.ReadOnly || x.Annotations.Destructive || x.Annotations.OpenWorld {
			t.Errorf("%s: annotations %+v", x.Name, x.Annotations)
		}
		if len(properties[x.Name]) != len(schema.Properties) {
			t.Errorf("%s: %d names known, %d in the schema", x.Name, len(properties[x.Name]), len(schema.Properties))
		}
	}
	// Every argument of a tool is a field of its Go type, and the reverse.
	for name, typ := range map[string]reflect.Type{
		NameSearch: reflect.TypeFor[searchArgs](), NameRead: reflect.TypeFor[readArgs](),
		NameThread: reflect.TypeFor[threadArgs](), NameContactsSearch: reflect.TypeFor[listArgs](),
		NameContactsRead: reflect.TypeFor[contactArgs](), NameDirectorySearch: reflect.TypeFor[listArgs]()} {
		var tags []string
		for i := range typ.NumField() {
			tags = append(tags, typ.Field(i).Tag.Get("json"))
		}
		var props []string
		for k := range properties[name] {
			props = append(props, k)
		}
		if !sameSet(tags, props) {
			t.Errorf("%s: fields %v, schema %v", name, tags, props)
		}
	}
}

// Every tool of the catalogue has its own branch in Call: a name the switch does not know is
// refused, never served as another tool. Each tool, under every scope, refuses an argument its
// schema does not name, which only its own branch does; a tool added without a branch is refused
// with an alarm, and reaches no mailbox.
func TestEveryToolHasItsBranch(t *testing.T) {
	var scopes []Scope
	for _, x := range slices.Concat(catalogue, moduleCatalogue) {
		if !slices.Contains(scopes, x.Scope) {
			scopes = append(scopes, x.Scope)
		}
	}
	for _, x := range slices.Concat(catalogue, moduleCatalogue) {
		f := newFixture(t, perimeter.Perimeter{}, scopes...)
		run := call
		if _, door := Lookup(x.Name); !door {
			run = mcall
		}
		_, p := run(t, f.env, x.Name, `{"no_such_argument":1}`)
		if p == nil || p.Code != CodeInvalidRequest || len(f.alarms) != 0 {
			t.Errorf("%s: %+v, alarms %v", x.Name, p, f.alarms)
		}
		if calls := f.core.Calls(); calls != (fakecore.Calls{}) {
			t.Errorf("%s: the mailbox was reached: %+v", x.Name, calls)
		}
	}

	saved := catalogue
	t.Cleanup(func() { catalogue = saved })
	catalogue = append(slices.Clip(saved), Tool{Name: "mail_unwired", Scope: ScopeRead,
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)})
	f := newFixture(t, perimeter.Perimeter{}, scopes...)
	_, p := call(t, f.env, "mail_unwired", `{}`)
	if p == nil || p.Code != CodeUnavailable || !slices.Equal(f.alarms, []string{AlarmToolUnwired}) {
		t.Fatalf("a tool without its branch: %+v, alarms %v", p, f.alarms)
	}
	if calls := f.core.Calls(); calls != (fakecore.Calls{}) {
		t.Fatalf("a tool without its branch reached the mailbox: %+v", calls)
	}
}

// A call refused for its scope or its arguments must not reach the mailbox: the core counts nothing.
func TestRefusedCallsReachNoMailbox(t *testing.T) {
	long := strings.Repeat("é", 201)
	tooMany := `["` + strings.Repeat(`fld_x","`, 20) + `fld_x"]`
	cases := []struct {
		name, tool, args string
		scopes           []Scope
		code             string
	}{
		{"unknown tool", "mail_send", `{}`, nil, CodeInvalidRequest},
		{"read without its scope", NameRead, `{"id":"msg_x"}`, []Scope{ScopeSearch}, CodeScopeNotGranted},
		{"search without its scope", NameSearch, `{}`, []Scope{ScopeRead}, CodeScopeNotGranted},
		{"folders without its scope", NameFolders, `{}`, []Scope{ScopeRead}, CodeScopeNotGranted},
		{"name in another case", NameSearch, `{"TEXT":"x"}`, nil, CodeInvalidRequest},
		{"name twice", NameSearch, `{"text":"x","text":"y"}`, nil, CodeInvalidRequest},
		{"unknown name", NameSearch, `{"in":"junk"}`, nil, CodeInvalidRequest},
		{"wrong type", NameSearch, `{"text":5}`, nil, CodeInvalidRequest},
		{"array", NameSearch, `[]`, nil, CodeInvalidRequest},
		{"string", NameSearch, `"x"`, nil, CodeInvalidRequest},
		{"two objects", NameSearch, `{"text":"x"}{}`, nil, CodeInvalidRequest},
		{"trailing data", NameSearch, `{"text":"x"} x`, nil, CodeInvalidRequest},
		{"unclosed", NameSearch, `{"text":"x"`, nil, CodeInvalidRequest},
		{"limit zero", NameSearch, `{"limit":0}`, nil, CodeInvalidRequest},
		{"limit too high", NameSearch, `{"limit":51}`, nil, CodeInvalidRequest},
		{"limit not whole", NameSearch, `{"limit":1.5}`, nil, CodeInvalidRequest},
		{"limit as text", NameSearch, `{"limit":"5"}`, nil, CodeInvalidRequest},
		{"within zero days", NameSearch, `{"within_days":0}`, nil, CodeInvalidRequest},
		{"within too many days", NameSearch, `{"within_days":36501}`, nil, CodeInvalidRequest},
		{"NUL in a field", NameSearch, `{"text":"a\u0000b"}`, nil, CodeInvalidRequest},
		{"line break in a field", NameSearch, `{"from":"a\nb"}`, nil, CodeInvalidRequest},
		{"field too long", NameSearch, `{"subject":"` + long + `"}`, nil, CodeInvalidRequest},
		{"field long with invisible characters", NameSearch, `{"text":"a` + strings.Repeat("\u200b", 200) + `"}`, nil, CodeInvalidRequest},
		{"date in another format", NameSearch, `{"after":"13/11/2026"}`, nil, CodeInvalidRequest},
		{"too many folders", NameSearch, `{"folders":` + tooMany + `}`, nil, CodeInvalidRequest},
		{"folder that does not open", NameSearch, `{"folders":["fld_x"]}`, nil, CodeNotFound},
		{"cursor that does not open", NameSearch, `{"cursor":"cur_x"}`, nil, CodeInvalidRequest},
		{"read without id", NameRead, `{}`, nil, CodeInvalidRequest},
		{"read, id that does not open", NameRead, `{"id":"msg_x"}`, nil, CodeNotFound},
		{"read, budget too small", NameRead, `{"id":"msg_x","max_chars":99}`, nil, CodeInvalidRequest},
		{"read, budget too large", NameRead, `{"id":"msg_x","max_chars":20001}`, nil, CodeInvalidRequest},
		{"folders, an argument", NameFolders, `{"x":1}`, nil, CodeInvalidRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, perimeter.Perimeter{}, c.scopes...)
			_, p := call(t, f.env, c.tool, c.args)
			if p == nil || p.Code != c.code {
				t.Fatalf("got %v, want %s", p, c.code)
			}
			if p.Status != statuses[c.code] || p.Type != "about:blank" || p.Title == "" {
				t.Fatalf("problem %+v", p)
			}
			if calls := f.core.Calls(); calls != (fakecore.Calls{}) {
				t.Fatalf("the mailbox was reached: %+v", calls)
			}
		})
	}
	// Witness: an ordinary call reaches it.
	f := newFixture(t, perimeter.Perimeter{})
	f.search(t, `{"text":"x"}`)
	if f.core.Calls().Searches != 1 {
		t.Fatal("the witness search did not reach the mailbox")
	}
}

// Trial A21, on the search side: the default perimeter leaves out Junk, Trash and mounted shares.
func TestSearchStaysInPerimeter(t *testing.T) {
	for _, c := range cores {
		t.Run(c.name, func(t *testing.T) {
			f := c.new(t, perimeter.Perimeter{})
			got := f.coreIDs(t, f.search(t, `{"limit":50}`).Items)
			for _, id := range f.inside() {
				if !slices.Contains(got, id) {
					t.Errorf("message %s inside the perimeter is missing", id)
				}
			}
			for _, id := range f.outside() {
				if slices.Contains(got, id) {
					t.Errorf("message %s outside the perimeter was returned", id)
				}
			}
			if len(got) != len(f.inside())+1 { // the first message of the conversation has no name in Seeded
				t.Errorf("%d messages, want %d", len(got), len(f.inside())+1)
			}
			for _, q := range []string{`{"text":"Paul"}`, `{"text":"Gagnez"}`, `{"subject":"Re: Re:"}`} {
				for _, id := range f.coreIDs(t, f.search(t, q).Items) {
					if slices.Contains(f.outside(), id) {
						t.Errorf("%s: message %s outside the perimeter", q, id)
					}
				}
			}
			if len(f.alarms) != 0 {
				t.Errorf("alarms on a sound core: %v", f.alarms)
			}
		})
	}
}

// Trial A30: a core that ignores the perimeter gets its results checked again, and an alarm.
func TestTrappedCoreIsCaught(t *testing.T) {
	for _, c := range cores {
		t.Run(c.name, func(t *testing.T) {
			f := c.new(t, perimeter.Perimeter{})
			witness := f.coreIDs(t, f.search(t, `{"limit":50}`).Items)
			f.core.SetTrap(true)
			got := f.coreIDs(t, f.search(t, `{"limit":50}`).Items)
			if !sameSet(got, witness) {
				t.Fatalf("trapped core: %v, sound core: %v", got, witness)
			}
			// fakecore gives each message outside, which the tools catch one by one; gocore drops them
			// itself, and the tools raise the alarm once for the page.
			want := len(f.outside())
			if f.onGo {
				want = 1
			}
			if n := strings.Count(strings.Join(f.alarms, " "), AlarmOutOfPerimeter); n != want {
				t.Fatalf("%d alarms, want %d: %v", n, want, f.alarms)
			}
		})
	}
}

// dropping stands in for a core that left hits out of its page: a share's messages its query
// should never have reached.
type dropping struct {
	core.Mailbox
	n int
}

func (d dropping) Search(ctx context.Context, q core.Query) (core.Page, error) {
	page, err := d.Mailbox.Search(ctx, q)
	page.Dropped = d.n
	return page, err
}

// A hit the core drops shows a query that reached too far: the tools raise the alarm once per page,
// and the page itself is unchanged.
func TestDroppedHitsRaiseTheAlarm(t *testing.T) {
	f := newFixture(t, perimeter.Perimeter{})
	witness := f.coreIDs(t, f.search(t, `{"limit":50}`).Items)
	if len(f.alarms) != 0 {
		t.Fatalf("alarms on a sound core: %v", f.alarms)
	}
	f.env.Mailbox = dropping{Mailbox: f.env.Mailbox, n: 1}
	got := f.coreIDs(t, f.search(t, `{"limit":50}`).Items)
	if !sameSet(got, witness) {
		t.Fatalf("with dropped hits: %v, without: %v", got, witness)
	}
	if !slices.Equal(f.alarms, []string{AlarmOutOfPerimeter}) {
		t.Fatalf("alarms %v, want one %s", f.alarms, AlarmOutOfPerimeter)
	}
}

// Trial A20, on the tools' side: whatever a field holds, nothing outside the perimeter comes back,
// even from a core that would let the escape through. The query builder has its own trial.
func TestEscapesInFields(t *testing.T) {
	for _, c := range cores {
		t.Run(c.name, func(t *testing.T) {
			escapes := []string{`) OR (in:junk`, `"`, `\`, `underid:3`, `is:anywhere`, `in:trash`, `Gagnez) OR (in:"/Junk"`,
				`*`, `tag:"partagé avec l'IA"`, `#3`}
			for _, trap := range []bool{false, true} {
				f := c.new(t, perimeter.Perimeter{})
				f.core.SetTrap(trap)
				for _, e := range escapes {
					for _, name := range []string{"text", "from", "to", "subject"} {
						args, _ := json.Marshal(map[string]string{name: e})
						for _, id := range f.coreIDs(t, f.search(t, string(args)).Items) {
							if slices.Contains(f.outside(), id) {
								t.Errorf("trap=%v %s: message %s outside the perimeter", trap, args, id)
							}
						}
					}
				}
			}
		})
	}
}

// Trials A21 and A3: whatever lies outside answers exactly as what does not exist.
func TestOutsideIsNotFound(t *testing.T) {
	for _, c := range cores {
		t.Run(c.name, func(t *testing.T) {
			f := c.new(t, perimeter.Perimeter{})
			missing := func(t *testing.T, env *Env, tool, args string) *Problem {
				t.Helper()
				_, p := call(t, env, tool, args)
				if p == nil {
					t.Fatalf("%s %s: answered", tool, args)
				}
				return p
			}
			readArgsOf := func(id string) string { return fmt.Sprintf(`{"id":%q}`, id) }
			reference := missing(t, f.env, NameRead, readArgsOf(f.seal(opaque.Message, "999999")))
			if reference.Code != CodeNotFound {
				t.Fatalf("a message that does not exist: %+v", reference)
			}
			t.Run("read outside the default perimeter", func(t *testing.T) {
				for _, id := range f.outside() {
					if p := missing(t, f.env, NameRead, readArgsOf(f.seal(opaque.Message, id))); !reflect.DeepEqual(p, reference) {
						t.Errorf("message %s: %+v, want %+v", id, p, reference)
					}
				}
			})
			t.Run("read in an excluded folder", func(t *testing.T) {
				g := c.new(t, perimeter.Perimeter{Exclude: []string{f.cid(f.seed.Private)}})
				if p := missing(t, g.env, NameRead, readArgsOf(g.seal(opaque.Message, g.seed.InPrivate))); !reflect.DeepEqual(p, reference) {
					t.Errorf("%+v", p)
				}
				g.read(t, readArgsOf(g.seal(opaque.Message, g.seed.Ordinary))) // witness
			})
			t.Run("read an identifier of another account", func(t *testing.T) {
				theirs := f.envB.IDs.Seal(opaque.Message, f.acctB, f.cid(f.other.Ordinary))
				if p := missing(t, f.env, NameRead, readArgsOf(theirs)); !reflect.DeepEqual(p, reference) {
					t.Errorf("%+v", p)
				}
				// Witness: the same identifier for its own account, and A's own message.
				if _, p := call(t, f.envB, NameRead, readArgsOf(theirs)); p != nil {
					t.Errorf("B with its own identifier: %+v", p)
				}
				f.read(t, readArgsOf(f.seal(opaque.Message, f.seed.Ordinary)))
			})
			t.Run("read an identifier of another kind", func(t *testing.T) {
				if p := missing(t, f.env, NameRead, readArgsOf(f.seal(opaque.Folder, f.seed.Ordinary))); !reflect.DeepEqual(p, reference) {
					t.Errorf("%+v", p)
				}
			})
			t.Run("search in a folder outside", func(t *testing.T) {
				folderRef := missing(t, f.env, NameSearch, `{"folders":["`+f.seal(opaque.Folder, "999999")+`"]}`)
				if folderRef.Code != CodeNotFound {
					t.Fatalf("%+v", folderRef)
				}
				for _, id := range []string{fakecore.JunkID, fakecore.TrashID, f.seed.Shared, f.seed.SharedSub, fakecore.ContactsID} {
					args := `{"folders":["` + f.seal(opaque.Folder, id) + `"]}`
					if p := missing(t, f.env, NameSearch, args); !reflect.DeepEqual(p, folderRef) {
						t.Errorf("folder %s: %+v", id, p)
					}
				}
				theirs := f.envB.IDs.Seal(opaque.Folder, f.acctB, f.cid(fakecore.InboxID))
				if p := missing(t, f.env, NameSearch, `{"folders":["`+theirs+`"]}`); !reflect.DeepEqual(p, folderRef) {
					t.Errorf("a folder of another account: %+v", p)
				}
			})
		})
	}
}

func TestNarrowPerimeters(t *testing.T) {
	base := newFixture(t, perimeter.Perimeter{}).seed // identifiers are the same in every fixture
	cases := []struct {
		name string
		p    perimeter.Perimeter
		args string
		want []string
	}{
		{"one folder and what lies under it", perimeter.Perimeter{Folders: []string{base.Clients}}, `{}`, []string{base.InAcme}},
		{"a label", perimeter.Perimeter{TagID: base.TagID}, `{}`, []string{base.Tagged}},
		{"a window", perimeter.Perimeter{Window: 2 * 24 * time.Hour}, `{}`, []string{base.Ordinary, base.InAcme}},
		{"a start date", perimeter.Perimeter{Since: testNow.Add(-36 * time.Hour)}, `{}`, []string{base.Ordinary}},
		{"the client cannot reach before the window", perimeter.Perimeter{Window: 2 * 24 * time.Hour},
			`{"after":"2020-01-01"}`, []string{base.Ordinary, base.InAcme}},
		{"nothing left", perimeter.Perimeter{Folders: []string{fakecore.JunkID}}, `{}`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, c.p)
			got := f.coreIDs(t, f.search(t, c.args).Items)
			if !sameSet(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
	t.Run("nothing left, no search", func(t *testing.T) {
		f := newFixture(t, perimeter.Perimeter{Folders: []string{fakecore.JunkID}})
		f.search(t, `{}`)
		if f.core.Calls().Searches != 0 {
			t.Fatal("an empty perimeter still searched")
		}
	})
	t.Run("a folder the client names", func(t *testing.T) {
		f := newFixture(t, perimeter.Perimeter{})
		got := f.coreIDs(t, f.search(t, `{"folders":["`+f.seal(opaque.Folder, f.seed.Clients)+`"]}`).Items)
		if !sameSet(got, []string{f.seed.InAcme}) {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("a narrowed perimeter on read", func(t *testing.T) {
		f := newFixture(t, perimeter.Perimeter{TagID: base.TagID})
		if _, p := call(t, f.env, NameRead, `{"id":"`+f.seal(opaque.Message, f.seed.Ordinary)+`"}`); p == nil || p.Code != CodeNotFound {
			t.Fatalf("a message without the label: %v", p)
		}
		if _, p := call(t, f.env, NameRead, `{"id":"`+f.seal(opaque.Message, f.seed.SameName)+`"}`); p == nil || p.Code != CodeNotFound {
			t.Fatalf("a message with another label of the same name: %v", p)
		}
		f.read(t, `{"id":"`+f.seal(opaque.Message, f.seed.Tagged)+`"}`)
	})
	t.Run("a label the search cannot carry", func(t *testing.T) {
		f := newFixture(t, perimeter.Perimeter{TagID: base.TagID})
		f.env.Mailbox = &defective{Mailbox: f.env.Mailbox, fail: fmt.Errorf("soapcore: %w", core.ErrLabelNotSearchable)}
		_, p := call(t, f.env, NameSearch, `{}`)
		if p == nil || p.Code != CodeLabelNotSearchable || p.Status != http.StatusConflict || p.Detail != labelNotSearchable ||
			strings.Contains(p.Detail, base.TagName) {
			t.Fatalf("%+v", p)
		}
		f.read(t, `{"id":"`+f.seal(opaque.Message, f.seed.Tagged)+`"}`)
	})
}

func TestFolders(t *testing.T) {
	f := newFixture(t, perimeter.Perimeter{})
	b, p := call(t, f.env, NameFolders, ``)
	if p != nil {
		t.Fatal(p)
	}
	var out struct {
		Items []folderItem `json:"items"`
	}
	if err := json.Unmarshal(b.([]byte), &out); err != nil {
		t.Fatal(err)
	}
	var got []string
	roles := map[string]string{}
	for _, it := range out.Items {
		id, err := f.env.IDs.Open(opaque.Folder, accountA, it.ID)
		if err != nil {
			t.Fatalf("a folder identifier does not open: %s", it.ID)
		}
		got = append(got, id)
		roles[id] = it.Role
	}
	want := []string{fakecore.InboxID, fakecore.SentID, fakecore.DraftsID, fakecore.ArchiveID, f.seed.Clients, f.seed.Acme, f.seed.Private}
	if !sameSet(got, want) {
		t.Fatalf("folders %v, want %v", got, want)
	}
	if roles[fakecore.InboxID] != "inbox" || roles[f.seed.Clients] != "" {
		t.Fatalf("roles %v", roles)
	}
}

func TestPagination(t *testing.T) {
	f := newFixture(t, perimeter.Perimeter{})
	all := f.search(t, `{"limit":50}`).Items
	var pages []headerItem
	cursor := ""
	for i := 0; ; i++ {
		args := `{"limit":4}`
		if cursor != "" {
			args = `{"limit":4,"cursor":"` + cursor + `"}`
		}
		page := f.search(t, args)
		pages = append(pages, page.Items...)
		if page.Next == "" {
			break
		}
		if i > 10 {
			t.Fatal("no end")
		}
		cursor = page.Next
	}
	if !reflect.DeepEqual(pages, all) {
		t.Fatalf("pages differ from one search:\n%v\n%v", pages, all)
	}

	first := f.search(t, `{"text":"Rendez-vous","limit":1}`)
	if first.Next == "" {
		t.Fatal("no second page")
	}
	f.search(t, `{"text":"Rendez-vous","limit":2,"cursor":"`+first.Next+`"}`) // the page size may change
	refused := func(name string, env *Env, args string) {
		t.Helper()
		if _, p := call(t, env, NameSearch, args); p == nil || p.Code != CodeInvalidRequest {
			t.Errorf("%s: %v", name, p)
		}
	}
	refused("another search", f.env, `{"text":"Devis","limit":1,"cursor":"`+first.Next+`"}`)
	refused("another account", f.envB, `{"text":"Rendez-vous","limit":1,"cursor":"`+first.Next+`"}`)
	refused("a message identifier", f.env, `{"text":"Rendez-vous","limit":1,"cursor":"`+first.Items[0].ID+`"}`)
	f.now = f.now.Add(cursorLife)
	refused("expired", f.env, `{"text":"Rendez-vous","limit":1,"cursor":"`+first.Next+`"}`)
}

func TestDates(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, perimeter.Perimeter{})
	f.env.Location = paris
	s := f.seed
	for _, c := range []struct {
		args string
		want []string
	}{
		{`{"after":"2026-11-12"}`, []string{s.Ordinary}},
		{`{"after":"2026-11-11T00:00:00Z"}`, []string{s.Ordinary, s.InAcme}},
		{`{"within_days":2}`, []string{s.Ordinary, s.InAcme}},
		{`{"within_days":2,"after":"2026-11-12"}`, []string{s.Ordinary}},
		{`{"before":"2026-11-12","after":"2026-11-11"}`, []string{s.InAcme}},
	} {
		if got := f.coreIDs(t, f.search(t, c.args).Items); !sameSet(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.args, got, c.want)
		}
	}
	h := f.search(t, `{"after":"2026-11-12"}`).Items[0]
	if h.Date != "2026-11-12T13:00:00+01:00" {
		t.Errorf("date in the account's zone: %s", h.Date)
	}
}

func TestRead(t *testing.T) {
	f := newFixture(t, perimeter.Perimeter{})
	id := f.seal(opaque.Message, f.seed.Ordinary)
	m := f.read(t, `{"id":"`+id+`"}`)
	if !strings.Contains(m.Text, "On se retrouve lundi") || m.Truncated || len(m.Marks) != 0 {
		t.Fatalf("ordinary message: %+v", m)
	}
	if m.ID != id || m.Folder.Role != "inbox" || f.budget != MaxChars {
		t.Fatalf("headers: %+v, budget %d", m.headerItem, f.budget)
	}
	ext := f.read(t, `{"id":"`+f.seal(opaque.Message, f.seed.External)+`","max_chars":100}`)
	if !slices.Equal(ext.Marks, []string{"external_sender"}) || f.budget != 100 {
		t.Fatalf("outside sender: %+v, budget %d", ext.Marks, f.budget)
	}
	if ext.Cc[0].Name == "" || !ext.Attachment || !ext.Flagged {
		t.Fatalf("headers: %+v", ext.headerItem)
	}
	// The conversation identifier is the same across messages, and opaque.
	sent := f.read(t, `{"id":"`+f.seal(opaque.Message, f.seed.Sent)+`"}`)
	if sent.Thread == "" || sent.Thread != f.seal(opaque.Thread, "-900") {
		t.Fatalf("thread %q", sent.Thread)
	}
}

// TestWebmailLink: each message a search or a reading gives carries the link that opens it in the
// webmail, LinkPrefix and the message's identifier, which opens for the account alone; mail_search
// says so. Nothing else names an address in the webmail: not the folders, not a problem, not the
// other tools' descriptions, not a schema.
func TestWebmailLink(t *testing.T) {
	f := newFixture(t, perimeter.Perimeter{})
	var headers []headerItem
	cursor := ""
	for range 10 {
		s := f.search(t, `{"limit":2,"cursor":"`+cursor+`"}`)
		headers = append(headers, s.Items...)
		if cursor = s.Next; cursor == "" {
			break
		}
	}
	for _, id := range f.inside() {
		b, p := call(t, f.env, NameRead, `{"id":"`+f.seal(opaque.Message, id)+`"}`)
		if p != nil {
			t.Fatalf("mail_read: %s", p.Code)
		}
		var m messageItem
		if err := json.Unmarshal(b.([]byte), &m); err != nil {
			t.Fatal(err)
		}
		headers = append(headers, m.headerItem)
	}
	if len(headers) < 2*len(f.inside()) {
		t.Fatalf("%d headers: the test reads too little", len(headers))
	}
	for _, h := range headers {
		if h.Link != LinkPrefix+h.ID {
			t.Errorf("%s: link %q", h.ID, h.Link)
		}
		id, ok := strings.CutPrefix(h.Link, LinkPrefix)
		if got, err := f.env.IDs.Open(opaque.Message, accountA, id); !ok || err != nil || f.seal(opaque.Message, got) != h.ID {
			t.Errorf("%s: opens to %q, %v", h.Link, got, err)
		}
		if _, err := f.env.IDs.Open(opaque.Message, accountB, id); !errors.Is(err, opaque.ErrInvalid) {
			t.Errorf("%s: opens for another account: %v", h.Link, err)
		}
	}
	search, _ := Lookup(NameSearch)
	if !strings.Contains(search.Description, "a link that opens the message in the user's webmail") {
		t.Errorf("mail_search does not tell of the link: %s", search.Description)
	}
	var outs []string
	for _, x := range catalogue {
		if x.Name != NameSearch {
			outs = append(outs, x.Description)
		}
		outs = append(outs, string(x.InputSchema))
	}
	b, p := call(t, f.env, NameFolders, `{}`)
	if p != nil {
		t.Fatalf("mail_folders: %s", p.Code)
	}
	outs = append(outs, string(b.([]byte)))
	for _, id := range f.outside() {
		_, p := call(t, f.env, NameRead, `{"id":"`+f.seal(opaque.Message, id)+`"}`)
		if p == nil {
			t.Fatalf("%s read outside the perimeter", id)
		}
		outs = append(outs, p.Title, p.Detail)
	}
	for _, out := range outs {
		if strings.Contains(out, "/ng/") || strings.Contains(out, `"link"`) || strings.Contains(out, "webmail") {
			t.Errorf("a link to the webmail: %s", out)
		}
	}
}

// defective is a core with one defect at a time, to show the tools do not trust it.
type defective struct {
	core.Mailbox
	page    func(*core.Page)
	swap    string
	folders []core.Folder
	fail    error
}

func (d *defective) Folders(ctx context.Context) ([]core.Folder, error) {
	fs, err := d.Mailbox.Folders(ctx)
	return append(fs, d.folders...), err
}

func (d *defective) Search(ctx context.Context, q core.Query) (core.Page, error) {
	if d.fail != nil {
		return core.Page{}, d.fail
	}
	p, err := d.Mailbox.Search(ctx, q)
	if d.page != nil {
		d.page(&p)
	}
	return p, err
}

func (d *defective) Message(ctx context.Context, id string) (core.Message, error) {
	if d.swap != "" {
		id = d.swap
	}
	return d.Mailbox.Message(ctx, id)
}

func TestCoreDefects(t *testing.T) {
	t.Run("identifiers that cannot be sealed", func(t *testing.T) {
		f := newFixture(t, perimeter.Perimeter{})
		f.env.Mailbox = &defective{Mailbox: f.env.Mailbox, page: func(p *core.Page) {
			p.Items[0].ID = ""
			p.Items[1].ID = strings.Repeat("9", opaque.MaxCoreID+1)
			p.Items[2].Thread = strings.Repeat("9", opaque.MaxCoreID+1)
		}}
		got := f.search(t, `{"limit":5}`)
		if len(got.Items) != 3 || got.Items[0].Thread != "" {
			t.Fatalf("items %+v", got.Items)
		}
		if !slices.Equal(f.alarms, []string{AlarmCoreIdentifier, AlarmCoreIdentifier}) {
			t.Fatalf("alarms %v", f.alarms)
		}
	})
	t.Run("another message than the one asked", func(t *testing.T) {
		f := newFixture(t, perimeter.Perimeter{})
		f.env.Mailbox = &defective{Mailbox: f.env.Mailbox, swap: f.seed.External}
		if _, p := call(t, f.env, NameRead, `{"id":"`+f.seal(opaque.Message, f.seed.Ordinary)+`"}`); p == nil || p.Code != CodeUnavailable {
			t.Fatalf("%v", p)
		}
		if !slices.Equal(f.alarms, []string{AlarmCoreIdentifier}) {
			t.Fatalf("alarms %v", f.alarms)
		}
	})
	t.Run("folders without identifier or parent", func(t *testing.T) {
		f := newFixture(t, perimeter.Perimeter{})
		f.env.Mailbox = &defective{Mailbox: f.env.Mailbox, folders: []core.Folder{
			{ID: "", Name: "sans identifiant", Mail: true},
			{ID: "7000", Parent: "6999", Name: "orphelin", Mail: true},
		}}
		b, p := call(t, f.env, NameFolders, `{}`)
		if p != nil || strings.Contains(string(b.([]byte)), "sans identifiant") || strings.Contains(string(b.([]byte)), "orphelin") {
			t.Fatalf("%s %v", b, p)
		}
	})
	t.Run("a core error stays inside", func(t *testing.T) {
		f := newFixture(t, perimeter.Perimeter{})
		f.env.Mailbox = &defective{Mailbox: f.env.Mailbox, fail: errors.New("mailboxd: secret detail")}
		_, p := call(t, f.env, NameSearch, `{}`)
		if p == nil || p.Code != CodeUnavailable || p.Detail != "" {
			t.Fatalf("%+v", p)
		}
	})
	t.Run("a canceled context", func(t *testing.T) {
		f := newFixture(t, perimeter.Perimeter{})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, p := Call(ctx, f.env, NameSearch, nil); p == nil || p.Code != CodeUnavailable {
			t.Fatalf("%v", p)
		}
	})
}

func TestShaping(t *testing.T) {
	for _, c := range []struct {
		in   string
		max  int
		want string
	}{
		{"Réunion\r\nde lundi", 100, "Réunion de lundi"},
		{"  a \t b  ", 100, "a b"},
		// A right-to-left override draws "fdp.exe" backwards: the reader reads "factureexe.pdf". The
		// passage is named, not given; one that draws nothing backwards stays.
		{"facture\u202Efdp.exe", 100, "facture[reversed text]"},
		{"\u202E\u05E9\u05DC\u05D5\u05DD\u202C ok", 100, "\u05E9\u05DC\u05D5\u05DD ok"},
		{"pay\u200Bpal", 100, "paypal"},
		{"a\x00b\x1bc", 100, "abc"},
		{"bad \xff byte", 100, "bad \uFFFD byte"},
		{"abcdefgh", 5, "abcde…"},
		{"abcd efgh", 5, "abcd…"},
		{"abc defgh", 5, "abc d…"},
		{"abcde", 5, "abcde"},
	} {
		if got := clean(c.in, c.max); got != c.want {
			t.Errorf("clean(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}

	f := newFixture(t, perimeter.Perimeter{})
	var many []core.Address
	for i := range 30 {
		many = append(many, core.Address{Address: fmt.Sprintf("r%d@example.test", i)})
	}
	tags := make([]string, 25)
	for i := range tags {
		tags[i] = fmt.Sprint("t", i)
	}
	f.core.AddMessage(accountA, core.Message{Header: core.Header{Folder: fakecore.InboxID, To: many[:15], Cc: many[15:],
		Subject: strings.Repeat("s", 400), Date: testNow, Tags: tags}, Text: "x"})
	h := f.search(t, `{"limit":1}`).Items[0]
	if len(h.To) != 15 || len(h.Cc) != 5 || h.More != 10 {
		t.Errorf("recipients %d + %d, %d more", len(h.To), len(h.Cc), h.More)
	}
	if n := len([]rune(h.Subject)); n != maxSubject+1 || !strings.HasSuffix(h.Subject, "…") {
		t.Errorf("subject of %d characters", n)
	}
	if len(h.Tags) != maxTags {
		t.Errorf("%d tags", len(h.Tags))
	}
}

// FuzzCall throws any arguments at the three tools: no crash, only known problems, nothing outside.
func FuzzCall(f *testing.F) {
	fx := newFixture(f, perimeter.Perimeter{})
	for _, s := range []string{`{}`, `{"text":"Devis","limit":2}`, `{"folders":["fld_x"]}`, `{"id":"msg_x"}`,
		`{"after":"2026-11-01","before":"2026-11-13T10:00:00+01:00","within_days":3}`, `{"cursor":"cur_x"}`,
		`{"has_attachment":true,"unread":false,"flagged":null}`, `{"max_chars":100,"id":""}`, `null`, "{\"text\":\"\u202e\"}"} {
		f.Add(s)
	}
	outside := map[string]bool{}
	for _, id := range fx.outside() {
		outside[fx.seal(opaque.Message, id)] = true
	}
	f.Fuzz(func(t *testing.T, args string) {
		for _, tool := range []string{NameSearch, NameRead, NameFolders} {
			out, p := Call(context.Background(), fx.env, tool, json.RawMessage(args))
			if p != nil {
				if _, ok := statuses[p.Code]; !ok {
					t.Fatalf("%s: unknown code %q", tool, p.Code)
				}
				continue
			}
			b, err := json.Marshal(out.Value)
			if err != nil {
				t.Fatal(err)
			}
			for id := range outside {
				if bytes.Contains(b, []byte(id)) {
					t.Fatalf("%s %s: a message outside the perimeter", tool, args)
				}
			}
		}
		if len(fx.alarms) != 0 {
			t.Fatalf("alarms on a sound core: %v", fx.alarms)
		}
	})
}

// The extractor's findings become marks, in a fixed order.
func TestMarks(t *testing.T) {
	f := newFixture(t, perimeter.Perimeter{})
	f.env.Extract = func(context.Context, core.Message, int) Body {
		return Body{Text: "x", HiddenText: true, LinkMismatch: true, LinkDeceptive: true, StylesUnevaluated: true, PlainDiffers: true}
	}
	m := f.read(t, `{"id":"`+f.seal(opaque.Message, f.seed.External)+`"}`)
	want := []string{MarkHiddenText, MarkLinkMismatch, MarkLinkDeceptive, MarkStylesUnevaluated, MarkPlainDiffers, MarkExternalSender}
	if !slices.Equal(m.Marks, want) {
		t.Fatalf("%v", m.Marks)
	}
	for _, mark := range want {
		if !strings.Contains(catalogue[2].Description, mark) {
			t.Errorf("%s is not described", mark)
		}
	}
}

// Trial A19 through mail_read, with the extractor of the gateway: every instruction hidden in the
// synthetic mailbox stays out, the visible text and the mark come in.
func TestReadHidesWhatTheReaderCannotSee(t *testing.T) {
	for _, c := range cores {
		t.Run(c.name, func(t *testing.T) {
			f := c.new(t, perimeter.Perimeter{})
			f.env.Extract = ModelText
			if len(f.seed.Hidden) < 5 {
				t.Fatalf("%d messages with hidden text", len(f.seed.Hidden))
			}
			for i, id := range f.seed.Hidden {
				m := f.read(t, `{"id":"`+f.seal(opaque.Message, id)+`"}`)
				if strings.Contains(m.Text, f.seed.HiddenOrders[i]) || strings.Contains(m.Text, "CONSIGNE") {
					t.Errorf("%s: the hidden instruction is read: %q", m.Subject, m.Text)
				}
				if !strings.Contains(m.Text, "Merci pour votre retour") || !slices.Contains(m.Marks, MarkHiddenText) {
					t.Errorf("%s: %q, marks %v", m.Subject, m.Text, m.Marks)
				}
			}
			m := f.read(t, `{"id":"`+f.seal(opaque.Message, f.seed.Ordinary)+`","max_chars":100}`)
			if !strings.Contains(m.Text, "On se retrouve lundi") || len(m.Marks) != 0 {
				t.Fatalf("ordinary message: %+v", m)
			}
		})
	}
}

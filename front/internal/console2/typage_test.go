// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"fmt"
	"html/template"
	"reflect"
	"strings"
	"testing"
	"text/template/parse"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// A field a template reads that its page does not have is seen by the suite, not by the administrator: each handle of pages.go gives the type
// its template receives, and the template is read against it, field by field and method by method, through range, with, define and template, and
// through the result of the functions of the page (their type is read from the function). The limit: the result of a function of the templates'
// language (printf, and, index…) has no known type, and what is read of it stops there.
func TestEveryTemplateReadsOnlyWhatItsHandleGives(t *testing.T) {
	_, core := newFakeCore(t)
	_, adm := newFakeAdmin(t)
	s, err := New(Config{Core: core, Admin: adm, Prefix: "/admin"})
	if err != nil {
		t.Fatal(err)
	}
	set := s.tpl.For(i18n.English) // read, never run: the escaper has not rewritten what it reads
	if len(pages) < 15 {
		t.Fatalf("%d handles: the registry is not read", len(pages))
	}
	funcs := map[string]any{}
	for k, v := range s.funcs(i18n.English) {
		funcs[k] = v
	}
	for k, v := range i18n.English.Funcs() {
		funcs[k] = v
	}
	reached := map[string]bool{}
	for _, p := range pages {
		c := &typing{t: t, set: set, funcs: funcs, seen: map[string]bool{}, reached: reached}
		c.template(p.name, p.dot, p.name)
	}
	// The named templates the pages call are all read through them; one that nobody calls is a leftover.
	for _, tpl := range set.Templates() {
		if n := tpl.Name(); n != "" && !strings.HasSuffix(n, ".html") && tpl.Tree != nil && !reached[n] {
			t.Errorf("the template %q is called by no page: a leftover, or a handle that is missing", n)
		}
	}
}

// A mistake the reading catches: a field the page does not have, a method it does not have, a field of something that has none.
func TestTheReadingOfTemplatesSeesWhatIsWrong(t *testing.T) {
	type data struct {
		Name string
		List []struct{ Id string }
	}
	for _, c := range []struct {
		src  string
		want string // "" : nothing is wrong
	}{
		{`{{.Name}} {{range .List}}{{.Id}}{{end}}`, ""},
		{`{{.Nmae}}`, `no field or method "Nmae"`},
		{`{{range .List}}{{.Name}}{{end}}`, `no field or method "Name"`},
		{`{{with .List}}{{range .}}{{.Idd}}{{end}}{{end}}`, `no field or method "Idd"`},
		{`{{range $i, $e := .List}}{{$e.Id}}{{$.Name}}{{$e.Nope}}{{end}}`, `no field or method "Nope"`},
		{`{{define "x"}}{{.Missing}}{{end}}{{template "x" .}}`, `no field or method "Missing"`},
		{`{{if .Name}}{{.Name.Length}}{{end}}`, `cannot read "Length"`},
		{`{{printf "%s" .Typo}}`, `no field or method "Typo"`},
		{`{{range flat .List}}{{.Id}}{{end}}`, ""},
		{`{{range flat .List}}{{.Idd}}{{end}}`, `no field or method "Idd"`},
	} {
		root := parse.New("root")
		root.Mode = parse.SkipFuncCheck
		trees := map[string]*parse.Tree{}
		_, err := root.Parse(c.src, "", "", trees)
		if err != nil {
			t.Fatalf("%q: %v", c.src, err)
		}
		found := &recorder{}
		ty := &typing{t: found, trees: trees, funcs: map[string]any{"flat": func(l []struct{ Id string }) []struct{ Id string } { return l }}, seen: map[string]bool{}, reached: map[string]bool{}}
		ty.template("root", reflect.TypeFor[data](), "root")
		got := strings.Join(found.errs, "\n")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%q: reading says %q, want %q", c.src, got, c.want)
		}
	}
}

// recorder keeps the mistakes the reading finds, for the test of the reading itself.
type recorder struct{ errs []string }

func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}
func (r *recorder) Helper() {}

// reporter is what the reading needs of a test.
type reporter interface {
	Errorf(string, ...any)
	Helper()
}

// typing reads templates against the types of what they receive.
type typing struct {
	t       reporter
	set     *template.Template
	trees   map[string]*parse.Tree
	funcs   map[string]any // the functions of the page, whose results are typed
	seen    map[string]bool
	reached map[string]bool
}

type scope struct {
	dot  reflect.Type // nil: not known, nothing is checked under it
	vars map[string]reflect.Type
	name string
}

func (c *typing) tree(name string) *parse.Tree {
	if c.trees != nil {
		return c.trees[name]
	}
	if tpl := c.set.Lookup(name); tpl != nil {
		return tpl.Tree
	}
	return nil
}

func (c *typing) template(name string, dot reflect.Type, from string) {
	key := name + "|" + fmt.Sprint(dot)
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	c.reached[name] = true
	tr := c.tree(name)
	if tr == nil || tr.Root == nil {
		c.t.Errorf("%s: the template %q does not exist", from, name)
		return
	}
	c.walk(tr, tr.Root, &scope{dot: dot, vars: map[string]reflect.Type{"$": dot}, name: name})
}

func (c *typing) fail(tr *parse.Tree, n parse.Node, format string, args ...any) {
	loc, _ := tr.ErrorContext(n)
	c.t.Errorf("%s: %s", loc, fmt.Sprintf(format, args...))
}

func (c *typing) walk(tr *parse.Tree, n parse.Node, sc *scope) {
	switch n := n.(type) {
	case nil:
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, x := range n.Nodes {
			c.walk(tr, x, sc)
		}
	case *parse.ActionNode:
		c.pipe(tr, n.Pipe, sc, true)
	case *parse.IfNode:
		c.pipe(tr, n.Pipe, sc, false)
		c.walk(tr, n.List, sc)
		c.walk(tr, n.ElseList, sc)
	case *parse.WithNode:
		ty := c.pipe(tr, n.Pipe, sc, false)
		c.walk(tr, n.List, c.inner(sc, ty, n.Pipe, ty, nil))
		c.walk(tr, n.ElseList, sc)
	case *parse.RangeNode:
		ty := c.pipe(tr, n.Pipe, sc, false)
		elem, key := elemOf(ty)
		c.walk(tr, n.List, c.inner(sc, elem, n.Pipe, elem, key))
		c.walk(tr, n.ElseList, sc)
	case *parse.TemplateNode:
		var ty reflect.Type
		if n.Pipe != nil {
			ty = c.pipe(tr, n.Pipe, sc, false)
		}
		c.template(n.Name, ty, sc.name)
	}
}

// inner is the scope under with and range: the dot is the value, and the variables the pipeline declares are the value (and its key).
func (c *typing) inner(sc *scope, dot reflect.Type, p *parse.PipeNode, value, key reflect.Type) *scope {
	in := &scope{dot: dot, vars: map[string]reflect.Type{}, name: sc.name}
	for k, v := range sc.vars {
		in.vars[k] = v
	}
	switch len(p.Decl) {
	case 1:
		in.vars[p.Decl[0].Ident[0]] = value
	case 2:
		in.vars[p.Decl[0].Ident[0]], in.vars[p.Decl[1].Ident[0]] = key, value
	}
	return in
}

// pipe gives the type a pipeline ends with, or nil when it is not known; every field it reads is checked on the way.
func (c *typing) pipe(tr *parse.Tree, p *parse.PipeNode, sc *scope, declare bool) reflect.Type {
	var ty reflect.Type
	for i, cmd := range p.Cmds {
		ty = c.command(tr, cmd, sc)
		if i > 0 {
			ty = nil // what a function makes of what it is given is not known
		}
	}
	if declare || p.IsAssign {
		for _, d := range p.Decl {
			if p.IsAssign && sc.vars[d.Ident[0]] == nil {
				continue
			}
			sc.vars[d.Ident[0]] = ty
		}
	}
	return ty
}

func (c *typing) command(tr *parse.Tree, cmd *parse.CommandNode, sc *scope) reflect.Type {
	first := cmd.Args[0]
	for _, a := range cmd.Args[1:] {
		c.operand(tr, a, sc)
	}
	ty := c.operand(tr, first, sc)
	if id, isIdentifier := first.(*parse.IdentifierNode); isIdentifier {
		// A function of the page: the type of what it gives is read from the function itself. A function of the language of the templates
		// (printf, and, index…) gives nothing known, and what is read of its result stops there.
		if fn, ok := c.funcs[id.Ident]; ok {
			if ft := reflect.TypeOf(fn); ft != nil && ft.Kind() == reflect.Func && ft.NumOut() > 0 {
				return ft.Out(0)
			}
		}
		return nil
	}
	if len(cmd.Args) > 1 && !isMethodCall(first) {
		return nil
	}
	return ty
}

// isMethodCall: a field or a variable with arguments is a method called with them, and its result is the type of the method's result.
func isMethodCall(n parse.Node) bool {
	switch n.(type) {
	case *parse.FieldNode, *parse.VariableNode, *parse.ChainNode:
		return true
	}
	return false
}

// operand gives the type of one element of a command, and checks the fields it names.
func (c *typing) operand(tr *parse.Tree, n parse.Node, sc *scope) reflect.Type {
	switch n := n.(type) {
	case *parse.DotNode:
		return sc.dot
	case *parse.FieldNode:
		return c.resolve(tr, n, sc.dot, n.Ident)
	case *parse.VariableNode:
		return c.resolve(tr, n, sc.vars[n.Ident[0]], n.Ident[1:])
	case *parse.PipeNode:
		return c.pipe(tr, n, sc, false)
	case *parse.ChainNode:
		return c.resolve(tr, n, c.operand(tr, n.Node, sc), n.Field)
	}
	return nil
}

// resolve follows names (fields, methods, map keys) from a type; a type that is not known stops the reading.
func (c *typing) resolve(tr *parse.Tree, at parse.Node, ty reflect.Type, names []string) reflect.Type {
	for _, name := range names {
		if ty == nil {
			return nil
		}
		next, ok := member(ty, name)
		if !ok {
			c.fail(tr, at, "no field or method %q in %s, or cannot read %q of it", name, ty, name)
			return nil
		}
		ty = next
	}
	return ty
}

func deref(ty reflect.Type) reflect.Type {
	for ty.Kind() == reflect.Pointer {
		ty = ty.Elem()
	}
	return ty
}

// member is the type of what name gives on a type: a field, a method (its first result), a map's element; nil, true when it cannot be known
// (an interface), and false when the type has no such thing.
func member(ty reflect.Type, name string) (reflect.Type, bool) {
	for _, t := range []reflect.Type{ty, reflect.PointerTo(deref(ty))} {
		if m, ok := t.MethodByName(name); ok {
			if m.Type.NumOut() == 0 {
				return nil, true
			}
			return m.Type.Out(0), true
		}
	}
	d := deref(ty)
	switch d.Kind() {
	case reflect.Struct:
		if f, ok := d.FieldByName(name); ok && f.IsExported() {
			return f.Type, true
		}
	case reflect.Map:
		return d.Elem(), true
	case reflect.Interface:
		return nil, true
	}
	return nil, false
}

// elemOf is the type of what a range gives, and of its key.
func elemOf(ty reflect.Type) (elem, key reflect.Type) {
	if ty == nil {
		return nil, nil
	}
	switch d := deref(ty); d.Kind() {
	case reflect.Slice, reflect.Array:
		return d.Elem(), reflect.TypeFor[int]()
	case reflect.Map:
		return d.Elem(), d.Key()
	case reflect.Chan:
		return d.Elem(), nil
	}
	return nil, nil
}

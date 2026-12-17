// SPDX-License-Identifier: AGPL-3.0-or-later

package garde

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// flagFns are the flag constructors, with the position of the description: the description of a flag is a
// key, which cli.Usage translates. Read only in a file that gives its flags to cli (Usage or Alias).
var flagFns = map[string]int{"String": 2, "Int": 2, "Int64": 2, "Bool": 2, "Duration": 2, "Uint": 2, "Float64": 2,
	"StringVar": 3, "IntVar": 3, "Int64Var": 3, "BoolVar": 3, "DurationVar": 3, "UintVar": 3, "Float64Var": 3, "Var": 2}

// foldKey is the text of a literal, or of literals joined with "+".
func foldKey(e ast.Expr) (string, bool) {
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(v.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if v.Op != token.ADD {
			return "", false
		}
		a, ok1 := foldKey(v.X)
		b, ok2 := foldKey(v.Y)
		return a + b, ok1 && ok2
	case *ast.ParenExpr:
		return foldKey(v.X)
	}
	return "", false
}

// usedKeys is the keys that the Go sources hand to i18n as a literal: T, Tf, N, Nf, i18n.Errorf, i18n.New, i18n.Mark,
// and the descriptions of the flags of the directories that use cli. A key that is not a literal is not seen.
// consoleKeys are the literals of the console that its render and its done translate: a key once French has
// it. Before, the literal is French still, and the waiting list holds it.
var consoleKeys = map[string][]string{}

func usedKeys(t *testing.T, root string) map[string][]string {
	t.Helper()
	used := map[string][]string{}
	fset := token.NewFileSet()
	// A command gives its flags to cli in one file and defines them in another: it is the directory that counts.
	usesCLI := map[string]bool{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == "vendor" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			if src, err := os.ReadFile(p); err == nil && (strings.Contains(string(src), "cli.Usage(") || strings.Contains(string(src), "cli.Alias(")) {
				usesCLI[filepath.Dir(p)] = true
			}
		}
		return nil
	})
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "vendor" || d.Name() == ".git" || d.Name() == "garde" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".html") {
			// A template hands a key to i18n as a literal too: {{$l.T "key"}}, {{$l.Tf "key" …}}, {{$l.Nf n "one" "other"}}.
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			for _, k := range templateKeys(string(src)) {
				used[k.key] = append(used[k.key], rel+":"+strconv.Itoa(k.line))
			}
			return nil
		}
		if strings.HasSuffix(p, ".js") && !strings.HasSuffix(p, ".min.js") && d.Name() != "i18n.js" && strings.Contains(filepath.ToSlash(p), "/static/") {
			// A script hands a key to the interface as a literal too: T("key"), Tf("key %s", a), N(n, "one", "other").
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			keys, bad := i18n.JSKeys(string(src))
			for _, k := range keys {
				used[k] = append(used[k], rel)
			}
			for _, line := range bad {
				t.Errorf("%s:%d: the key given to T, Tf, N or Nf is not a string literal: the server could not find it, and the page would show it in English", rel, line)
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(fset, p, src, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		ast.Inspect(f, func(n ast.Node) bool {
			// The console shows a page's Title and a problem's message through its render, and a
			// done's message through done: the literals there are keys.
			if lit, ok := n.(*ast.CompositeLit); ok && strings.HasPrefix(rel, "internal/console/") {
				if id, ok := lit.Type.(*ast.Ident); ok && (id.Name == "page" || id.Name == "problem") {
					for i, e := range lit.Elts {
						var v ast.Expr
						switch x := e.(type) {
						case *ast.KeyValueExpr:
							if k, ok := x.Key.(*ast.Ident); ok && id.Name == "page" && k.Name == "Title" {
								v = x.Value
							}
						default:
							if id.Name == "problem" && i == 0 {
								v = e
							}
						}
						if v != nil {
							if s, ok := foldKey(v); ok {
								consoleKeys[s] = append(consoleKeys[s], rel+":"+strconv.Itoa(fset.Position(lit.Pos()).Line))
							}
						}
					}
				}
				return true
			}
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			name, recv := sel.Sel.Name, ""
			if id, ok := sel.X.(*ast.Ident); ok {
				recv = id.Name
			}
			var at []int
			switch {
			case name == "T" || name == "Tf":
				at = []int{0}
			case name == "N" || name == "Nf":
				at = []int{1, 2}
			case recv == "i18n" && (name == "Errorf" || name == "New" || name == "Mark"):
				at = []int{0}
			case name == "done" && strings.HasPrefix(rel, "internal/console/"):
				for _, i := range []int{3} {
					if i < len(c.Args) {
						if s, ok := foldKey(c.Args[i]); ok {
							consoleKeys[s] = append(consoleKeys[s], rel+":"+strconv.Itoa(fset.Position(c.Pos()).Line))
						}
					}
				}
				return true
			case usesCLI[filepath.Dir(p)] && flagFns[name] > 0 && (recv == "fs" || recv == "fl" || recv == "flag"):
				at = []int{flagFns[name]}
			default:
				return true
			}
			for _, i := range at {
				if i >= len(c.Args) {
					continue
				}
				if s, ok := foldKey(c.Args[i]); ok {
					used[s] = append(used[s], rel+":"+strconv.Itoa(fset.Position(c.Pos()).Line))
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return used
}

var (
	templateT = regexp.MustCompile(`\.(?:T|Tf)\s+("(?:[^"\\]|\\.)*")`)
	templateN = regexp.MustCompile(`\.(?:N|Nf)\s+[^"{}]*?("(?:[^"\\]|\\.)*")\s+("(?:[^"\\]|\\.)*")`)
	// The page templates of the webmail give the keys to functions bound to the language: {{t "x"}}, {{tf "x %s" a}},
	// {{n .N "one" "other"}}, {{nf .N "%d one" "%d other"}}.
	templateFuncT = regexp.MustCompile(`(?:^|[\s({])(?:t|tf)\s+("(?:[^"\\]|\\.)*"|` + "`[^`]*`" + `)`)
	templateFuncN = regexp.MustCompile(`(?:^|[\s({])(?:n|nf)\s+(?:\([^()]*\)|\S+)\s+("(?:[^"\\]|\\.)*"|` + "`[^`]*`" + `)\s+("(?:[^"\\]|\\.)*"|` + "`[^`]*`" + `)`)
)

type templateKey struct {
	key  string
	line int
}

// templateKeys is the keys a template hands to i18n as a literal, with their line: the receiver may be any variable or field
// ({{$l.T "key"}}, {{.L.T "key"}}), or a function bound to the language ({{t "key"}}). A key built at run time is not seen,
// as in the Go sources.
func templateKeys(src string) []templateKey {
	var out []templateKey
	add := func(lit string, line int) {
		if k, err := strconv.Unquote(lit); err == nil {
			out = append(out, templateKey{k, line})
		}
	}
	for _, loc := range regexp.MustCompile(`(?s)\{\{.*?\}\}`).FindAllStringIndex(src, -1) {
		action := src[loc[0]:loc[1]]
		line := 1 + strings.Count(src[:loc[0]], "\n")
		for _, m := range templateT.FindAllStringSubmatch(action, -1) {
			add(m[1], line)
		}
		for _, m := range templateFuncT.FindAllStringSubmatch(action, -1) {
			add(m[1], line)
		}
		for _, m := range templateN.FindAllStringSubmatch(action, -1) {
			add(m[1], line)
			add(m[2], line)
		}
		for _, m := range templateFuncN.FindAllStringSubmatch(action, -1) {
			add(m[1], line)
			add(m[2], line)
		}
	}
	return out
}

// verbs is a formatting verb: "%w", "%-5.2f", "%[1]d", "%%".
var verbs = regexp.MustCompile(`%[-+# 0-9.*\[\]]*[a-zA-Z%]`)

// hasWord says whether a key has a word, once its formatting verbs are taken out: "%w\n%w" has none.
func hasWord(s string) bool {
	return strings.ContainsFunc(verbs.ReplaceAllString(s, ""), unicode.IsLetter)
}

// A language file has no key that nothing uses (an orphan: a translation that is never shown), and French
// has a translation for each key the sources use (no hole), except the keys made of no word at all, such
// as "%w\n%w", which no one translates. Only the literal keys are seen: a key built at run time is not.
func TestFrenchFileMatchesTheKeys(t *testing.T) {
	raw, err := os.ReadFile("../locales/fr.json")
	if err != nil {
		t.Fatal(err)
	}
	var fr map[string]string
	if err := json.Unmarshal(raw, &fr); err != nil {
		t.Fatal(err)
	}
	consoleKeys = map[string][]string{}
	used := usedKeys(t, "../../..")
	for k, where := range consoleKeys {
		if _, ok := fr[k]; ok {
			used[k] = append(used[k], where...)
		}
	}
	var holes, orphans []string
	for k, where := range used {
		if _, ok := fr[k]; !ok && hasWord(k) {
			holes = append(holes, strconv.Quote(k)+"  "+strings.Join(where, " "))
		}
	}
	for k := range fr {
		if _, ok := used[k]; !ok {
			orphans = append(orphans, strconv.Quote(k))
		}
	}
	sort.Strings(holes)
	sort.Strings(orphans)
	for _, h := range holes {
		t.Errorf("no French for the key: %s", h)
	}
	for _, o := range orphans {
		t.Errorf("a French entry no source uses: %s", o)
	}
}

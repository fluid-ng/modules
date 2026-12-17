// SPDX-License-Identifier: AGPL-3.0-or-later

package httpsec

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// logMethods are the calls of log/slog and log that write a line.
var logMethods = []string{"Debug", "Info", "Warn", "Error", "DebugContext", "InfoContext", "WarnContext", "ErrorContext",
	"Log", "LogAttrs", "Print", "Printf", "Println", "Fatal", "Fatalf", "Fatalln", "Panic", "Panicf", "Panicln"}

// urlParts are what a log may take of a *url.URL: nothing of its query.
var urlParts = []string{"Path", "EscapedPath", "Host", "Hostname", "Scheme"}

// withQuery are the fields and methods that give an address with its query.
var withQuery = []string{"RequestURI", "RawQuery", "Referer", "Redacted"}

// breaches reads a Go source and says where it breaks the rule: an outgoing call goes through Do
// (unless outgoing, for this package's own), and a log takes neither an address with its query
// (a request's URL, its RequestURI, RawQuery or Referer, a Redacted address, the URL of a *url.Error
// or of a callback)
// nor more of a *url.URL than its path and host. It also counts the log calls it read.
func breaches(name string, src []byte, outgoing bool) ([]string, int, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, 0, err
	}
	var found []string
	logs := 0
	say := func(n ast.Node, what string) {
		found = append(found, fmt.Sprintf("%s : %s", fset.Position(n.Pos()), what))
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch {
		case sel.Sel.Name == "Do" && len(call.Args) == 1 && !outgoing:
			if _, once := call.Args[0].(*ast.FuncLit); !once {
				say(call, "appel sortant sans httpsec.Do")
			}
		case isIdent(sel.X, "http") && slices.Contains([]string{"Get", "Post", "Head", "PostForm"}, sel.Sel.Name):
			say(call, "http."+sel.Sel.Name+" sans httpsec.Do")
		case slices.Contains(logMethods, sel.Sel.Name) && strings.Contains(strings.ToLower(lastName(sel.X)), "log"):
			logs++
			for _, arg := range call.Args {
				inspectLogArg(arg, func(n ast.Node, what string) { say(n, what) })
			}
		}
		return true
	})
	return found, logs, nil
}

// inspectLogArg finds, in what a log call is given, what may carry a query.
func inspectLogArg(arg ast.Expr, say func(ast.Node, string)) {
	var stack []ast.Node
	ast.Inspect(arg, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		var parent ast.Node
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		stack = append(stack, n)
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		p, ok := parent.(*ast.SelectorExpr)
		switch {
		case slices.Contains(withQuery, sel.Sel.Name):
			say(sel, sel.Sel.Name+" dans un journal")
		case sel.Sel.Name != "URL":
		case ok && p.X == n && (slices.Contains(urlParts, p.Sel.Name) || slices.Contains(withQuery, p.Sel.Name)):
			// Its path or its host; or what the case above says already.
		default:
			say(sel, "une URL entière dans un journal")
		}
		return true
	})
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

// lastName is the name an expression ends with: log, s.log, p.logger.
func lastName(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return v.Sel.Name
	}
	return ""
}

// The rule holds over the front's sources, tests aside.
func TestRuleOverSources(t *testing.T) {
	files, logs := 0, 0
	for _, dir := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			found, n, err := breaches(p, src, filepath.Base(filepath.Dir(p)) == "httpsec")
			if err != nil {
				return err
			}
			files++
			logs += n
			for _, f := range found {
				t.Error(f)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// The walk did read the sources: a wrong path would find nothing to refuse.
	if files < 100 || logs < 100 {
		t.Fatalf("%d fichiers, %d journaux lus", files, logs)
	}
}

// The rule finds what it is meant to, and lets the rest pass.
func TestRuleFinds(t *testing.T) {
	src := `package p

func f() {
	s.log.Info("a", "u", r.URL)
	s.log.Warn("a", "u", r.URL.String())
	log.Printf("%s", r.RequestURI)
	slog.Error("a", "q", r.URL.RawQuery)
	s.log.Info("a", "r", r.Referer())
	s.log.Error("a", "err", ue.URL, "lien", report.URL)
	p.logger.InfoContext(ctx, "a", "u", u.Redacted())
	res, err := client.Do(req)
	_, _ = http.Get(address)
	s.log.Info("a", "p", r.URL.Path, "h", r.URL.Hostname(), "m", r.Method)
	once.Do(func() {})
	h.Get("X-File-Name")
	fmt.Println(r.URL)
}
`
	found, logs, err := breaches("regle.go", []byte(src), false)
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, f := range found {
		var line, col int
		if _, err := fmt.Sscanf(strings.TrimPrefix(f, "regle.go:"), "%d:%d", &line, &col); err != nil {
			t.Fatal(f)
		}
		lines = append(lines, line)
	}
	if want := []int{4, 5, 6, 7, 8, 9, 9, 10, 11, 12}; !slices.Equal(lines, want) || logs != 8 {
		t.Errorf("lignes %v, attendu %v ; %d journaux\n%s", lines, want, logs, strings.Join(found, "\n"))
	}
	if found, _, _ := breaches("regle.go", []byte(src), true); len(found) != 9 {
		t.Errorf("dans httpsec, Do est permis :\n%s", strings.Join(found, "\n"))
	}
}

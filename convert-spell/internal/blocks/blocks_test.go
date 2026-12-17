// SPDX-License-Identifier: AGPL-3.0-or-later

package blocks

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// every is an answer with a block of each type.
const every = `[
	{"type":"heading","text":"Résumé du fil"},
	{"type":"text","text":"Le **devis** de [Fibre SA](msg_AAAA) arrive *lundi*.\n\n- un\n- deux\n\n> cité\n\n` +
	"```go\\nx := 1\\n```" + `"},
	{"type":"list","items":[{"type":"text","text":"un"},{"type":"link","target":"thr_B-_9","label":"le fil"},
		{"type":"badge","text":"urgent"},{"type":"list","items":[{"type":"text","text":"dedans"}]}]},
	{"type":"link","target":"msg_AAAA","label":"Le message"},
	{"type":"badge","text":"à traiter","tone":"warning"},
	{"type":"button","label":"Classer","path":"/classer"},
	{"type":"form","path":"/envoyer","submit":"Envoyer","fields":[
		{"name":"motif","label":"Motif","kind":"select","options":[
			{"value":"a","label":"A"},{"value":"b","label":"B"}]},
		{"name":"note","label":"Note","kind":"textarea","value":"ligne 1\nligne 2","required":true},
		{"name":"copie","label":"Copie","kind":"checkbox"}]},
	{"type":"table","columns":["Date","Montant"],"rows":[["12-12","40 €"],["13-12",""]]},
	{"type":"proposal","id":"AAAAAAAAAAAAAAAAAAAAAA","text":"Répondre au fournisseur"},
	{"type":"chat","role":"assistant","text":"Voici le **résumé**."}
]`

func TestEveryType(t *testing.T) {
	got, err := Parse([]byte(every))
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, b := range got {
		types = append(types, b.Type)
	}
	if strings.Join(types, " ") != "heading text list link badge button form table proposal chat" {
		t.Fatalf("types: %v", types)
	}
	if l := got[2]; len(l.Items) != 4 || l.Items[1].Target != "thr_B-_9" || len(l.Items[3].Items) != 1 {
		t.Fatalf("the list: %+v", l)
	}
	if f := got[6]; len(f.Fields) != 3 || len(f.Fields[0].Options) != 2 || !f.Fields[1].Required ||
		f.Fields[1].Value != "ligne 1\nligne 2" {
		t.Fatalf("the form: %+v", f)
	}
	if tb := got[7]; len(tb.Rows) != 2 || tb.Rows[1][1] != "" {
		t.Fatalf("the table: %+v", tb)
	}
	again, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := Parse(again); err != nil || !reflect.DeepEqual(back, got) {
		t.Fatalf("read again: %v", err)
	}
	if got, err := Parse([]byte(`[]`)); err != nil || len(got) != 0 {
		t.Fatalf("an empty answer: %v %v", got, err)
	}
}

// answer is an answer of one block, its fields those given, encoded as JSON does.
func answer(fields ...any) string {
	o := map[string]any{}
	for i := 0; i+1 < len(fields); i += 2 {
		o[fields[i].(string)] = fields[i+1]
	}
	b, err := json.Marshal([]any{o})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func mdOf(md string) string { return answer("type", "text", "text", md) }

// nested is a list holding a list, depth times.
func nested(depth int) string {
	in := `{"type":"text","text":"a"}`
	for range depth {
		in = `{"type":"list","items":[` + in + `]}`
	}
	return "[" + in + "]"
}

func many(n int, block string) string {
	return "[" + strings.TrimSuffix(strings.Repeat(block+",", n), ",") + "]"
}

func formOf(f string) string {
	return `[{"type":"form","path":"/f","submit":"OK","fields":[` + f + `]}]`
}

// selectOf is a form whose one field is a select of those values.
func selectOf(values ...string) string {
	var o []string
	for _, v := range values {
		o = append(o, `{"value":"`+v+`","label":"X"}`)
	}
	return formOf(`{"name":"a","label":"A","kind":"select","options":[` + strings.Join(o, ",") + `]}`)
}

func rowsOf(c string) string { return `[{"type":"table","columns":["A","B"],"rows":[` + c + `]}]` }

// A15: hostile blocks are refused, each after its witness, the same answer made ordinary, is taken.
// A refusal says where, never what: none repeats the answer.
func TestHostile(t *testing.T) {
	bell, rlo := string(rune(7)), string(rune(0x202e))
	for _, c := range []struct{ name, good, bad string }{
		// The answer.
		{"not an array", `[{"type":"heading","text":"a"}]`, `{"type":"heading","text":"a"}`},
		{"null", `[]`, `null`},
		{"data after", `[]`, `[] []`},
		{"trailing text", `[]`, `[] evil`},
		{"not UTF-8", mdOf("a"), `[{"type":"text","text":"a` + string([]byte{0xff}) + `"}]`},
		{"10 MB", mdOf("a"), mdOf(strings.Repeat("a", 10<<20))},
		{"201 blocks", many(200, `{"type":"badge","text":"a"}`), many(201, `{"type":"badge","text":"a"}`)},
		// A block.
		{"unknown type", `[{"type":"heading","text":"a"}]`, `[{"type":"html","text":"<b>evil</b>"}]`},
		{"no type", `[{"type":"heading","text":"a"}]`, `[{"text":"a"}]`},
		{"unknown name", `[{"type":"heading","text":"a"}]`, `[{"type":"heading","text":"a","html":"<b>evil</b>"}]`},
		{"a name twice", `[{"type":"heading","text":"a"}]`, `[{"type":"heading","text":"a","text":"evil"}]`},
		{"the type twice", `[{"type":"heading","text":"a"}]`, `[{"type":"heading","type":"text","text":"a"}]`},
		{"a name missing", `[{"type":"link","target":"msg_A","label":"a"}]`, `[{"type":"link","target":"msg_A"}]`},
		{"null text", `[{"type":"heading","text":"a"}]`, `[{"type":"heading","text":null}]`},
		{"a number", `[{"type":"heading","text":"1"}]`, `[{"type":"heading","text":1}]`},
		{"a heading on two lines", answer("type", "heading", "text", "a b"), answer("type", "heading", "text", "a\nb")},
		{"a blank heading", answer("type", "heading", "text", "a"), answer("type", "heading", "text", " \t")},
		{"a long label", answer("type", "badge", "text", strings.Repeat("é", 200)),
			answer("type", "badge", "text", strings.Repeat("é", 201))},
		{"a bell", mdOf("a\nb"), mdOf("a" + bell + "b")},
		{"a bidi override", mdOf("a b"), mdOf("a" + rlo + "b")},
		{"lists 5 deep", nested(4), nested(5)},
		{"a heading in a list", `[{"type":"list","items":[{"type":"text","text":"a"}]}]`,
			`[{"type":"list","items":[{"type":"heading","text":"a"}]}]`},
		{"a button in a list", `[{"type":"list","items":[{"type":"badge","text":"a"}]}]`,
			`[{"type":"list","items":[{"type":"button","label":"a","path":"/a"}]}]`},
		{"an empty list", `[{"type":"list","items":[{"type":"text","text":"a"}]}]`, `[{"type":"list","items":[]}]`},
		{"51 items", `[{"type":"list","items":` + many(50, `{"type":"text","text":"a"}`) + `}]`,
			`[{"type":"list","items":` + many(51, `{"type":"text","text":"a"}`) + `}]`},
		{"a tone", answer("type", "badge", "text", "a", "tone", "danger"),
			answer("type", "badge", "text", "a", "tone", "red")},
		{"a chat's role", answer("type", "chat", "role", "user", "text", "a"),
			answer("type", "chat", "role", "system", "text", "a")},
		{"a short proposal", answer("type", "proposal", "id", strings.Repeat("A", 16), "text", "a"),
			answer("type", "proposal", "id", strings.Repeat("A", 15), "text", "a")},
		{"a long proposal", answer("type", "proposal", "id", strings.Repeat("A", 64), "text", "a"),
			answer("type", "proposal", "id", strings.Repeat("A", 65), "text", "a")},
		{"a proposal with a space", answer("type", "proposal", "id", strings.Repeat("A", 20), "text", "a"),
			answer("type", "proposal", "id", strings.Repeat("A", 10)+" "+strings.Repeat("A", 9), "text", "a")},
		// A link's target.
		{"a folder", answer("type", "link", "target", "thr_A", "label", "a"),
			answer("type", "link", "target", "fld_A", "label", "a")},
		{"a contact", answer("type", "link", "target", "msg_A", "label", "a"),
			answer("type", "link", "target", "ctc_A", "label", "a")},
		{"a prefix alone", answer("type", "link", "target", "msg_A", "label", "a"),
			answer("type", "link", "target", "msg_", "label", "a")},
		{"padding", answer("type", "link", "target", "msg_AA", "label", "a"),
			answer("type", "link", "target", "msg_AA=", "label", "a")},
		{"an address", answer("type", "link", "target", "msg_A", "label", "a"),
			answer("type", "link", "target", "https://evil.example/", "label", "a")},
		{"a script", answer("type", "link", "target", "msg_A", "label", "a"),
			answer("type", "link", "target", "javascript:alert(1)", "label", "a")},
		{"upper case", answer("type", "link", "target", "msg_A", "label", "a"),
			answer("type", "link", "target", "MSG_A", "label", "a")},
		{"too long", answer("type", "link", "target", "msg_"+strings.Repeat("A", 300), "label", "a"),
			answer("type", "link", "target", "msg_"+strings.Repeat("A", 1000), "label", "a")},
		// A path.
		{"relative", answer("type", "button", "label", "a", "path", "/valider"),
			answer("type", "button", "label", "a", "path", "valider")},
		{"the root", answer("type", "button", "label", "a", "path", "/a/b"),
			answer("type", "button", "label", "a", "path", "/")},
		{"dot dot", answer("type", "button", "label", "a", "path", "/b"),
			answer("type", "button", "label", "a", "path", "/a/../b")},
		{"another host", answer("type", "button", "label", "a", "path", "/evil.example/x"),
			answer("type", "button", "label", "a", "path", "//evil.example/x")},
		{"a scheme", answer("type", "button", "label", "a", "path", "/x"),
			answer("type", "button", "label", "a", "path", "https://evil.example/x")},
		{"a query", answer("type", "button", "label", "a", "path", "/a"),
			answer("type", "button", "label", "a", "path", "/a?b=c")},
		{"a fragment", answer("type", "button", "label", "a", "path", "/a"),
			answer("type", "button", "label", "a", "path", "/a#b")},
		{"an escape", answer("type", "button", "label", "a", "path", "/a."),
			answer("type", "button", "label", "a", "path", "/a%2e")},
		{"a backslash", answer("type", "button", "label", "a", "path", "/a/b"),
			answer("type", "button", "label", "a", "path", `/a\b`)},
		{"a space", answer("type", "button", "label", "a", "path", "/a_b"),
			answer("type", "button", "label", "a", "path", "/a b")},
		{"a trailing slash", answer("type", "button", "label", "a", "path", "/a"),
			answer("type", "button", "label", "a", "path", "/a/")},
		// A form.
		{"a field's kind", formOf(`{"name":"a","label":"A","kind":"text"}`),
			formOf(`{"name":"a","label":"A","kind":"file"}`)},
		{"a select without options",
			formOf(`{"name":"a","label":"A","kind":"select","options":[{"value":"x","label":"X"}]}`),
			formOf(`{"name":"a","label":"A","kind":"select"}`)},
		{"options on a text", formOf(`{"name":"a","label":"A","kind":"text"}`),
			formOf(`{"name":"a","label":"A","kind":"text","options":[{"value":"x","label":"X"}]}`)},
		{"a field twice", formOf(`{"name":"a","label":"A","kind":"text"},{"name":"b","label":"A","kind":"text"}`),
			formOf(`{"name":"a","label":"A","kind":"text"},{"name":"a","label":"A","kind":"text"}`)},
		{"an option twice", selectOf("x", "y"), selectOf("x", "x")},
		{"a name in capitals", formOf(`{"name":"motif","label":"A","kind":"text"}`),
			formOf(`{"name":"Motif","label":"A","kind":"text"}`)},
		{"a name from a digit", formOf(`{"name":"a1","label":"A","kind":"text"}`),
			formOf(`{"name":"1a","label":"A","kind":"text"}`)},
		{"required, a string", formOf(`{"name":"a","label":"A","kind":"text","required":false}`),
			formOf(`{"name":"a","label":"A","kind":"text","required":"yes"}`)},
		{"a value on two lines", formOf(`{"name":"a","label":"A","kind":"textarea","value":"x\ny"}`),
			formOf(`{"name":"a","label":"A","kind":"text","value":"x\ny"}`)},
		{"a field's unknown name", formOf(`{"name":"a","label":"A","kind":"text"}`),
			formOf(`{"name":"a","label":"A","kind":"text","onclick":"evil()"}`)},
		{"21 fields", formOf(strings.TrimSuffix(fields(20), ",")), formOf(strings.TrimSuffix(fields(21), ","))},
		// A table.
		{"a short row", rowsOf(`["1","2"]`), rowsOf(`["1"]`)},
		{"no row", rowsOf(`["1","2"]`), rowsOf(``)},
		{"9 columns",
			`[{"type":"table","columns":["1","2","3","4","5","6","7","8"],"rows":[["","","","","","","",""]]}]`,
			`[{"type":"table","columns":["1","2","3","4","5","6","7","8","9"],"rows":[["","","","","","","","",""]]}]`},
		{"a number in a cell", rowsOf(`["1","2"]`), rowsOf(`[1,"2"]`)},
		{"a bell in a cell", rowsOf(`["1","2"]`), `[{"type":"table","columns":["A","B"],"rows":[["1",` +
			strings.TrimSuffix(strings.TrimPrefix(answer("x", "2"+bell), `[{"x":`), `}]`) + `]]}]`},
		// The Markdown.
		{"raw HTML", mdOf("**gras**"), mdOf("<b>evil</b>")},
		{"a script", mdOf("alerte"), mdOf("<script>alert(1)</script>")},
		{"an HTML block", mdOf("a"), mdOf("<div onclick=\"alert(1)\">\nevil\n</div>")},
		{"a comment", mdOf("a"), mdOf("<!-- evil -->")},
		{"an image", mdOf("[x](msg_AAAA)"), mdOf("![x](msg_AAAA)")},
		{"an outside image", mdOf("[x](msg_AAAA)"), mdOf("![x](https://evil.example/p.png)")},
		{"a link to a script", mdOf("[x](msg_AAAA)"), mdOf("[x](javascript:alert(1))")},
		{"a link outside", mdOf("[x](thr_AAAA)"), mdOf("[x](https://evil.example/)")},
		{"a link without scheme", mdOf("[x](thr_AAAA)"), mdOf("[x](//evil.example)")},
		{"a link by reference", mdOf("[x][r]\n\n[r]: msg_AAAA"), mdOf("[x][r]\n\n[r]: javascript:alert(1)")},
		{"an entity", mdOf("[x](msg_AAAA)"), mdOf("[x](&#106;avascript:alert(1))")},
		{"a link's title", mdOf("[x](msg_AAAA)"), mdOf(`[x](msg_AAAA "evil")`)},
		{"a link to a folder", mdOf("[x](msg_AAAA)"), mdOf("[x](fld_AAAA)")},
		{"an address in brackets", mdOf("voir https://evil.example"), mdOf("<https://evil.example>")},
		{"a mail address in brackets", mdOf("écrire à a@evil.example"), mdOf("<a@evil.example>")},
		{"a heading", mdOf("titre"), mdOf("# titre")},
		{"an underlined heading", mdOf("titre\n\nsuite"), mdOf("titre\n=====")},
		{"a code block's language", mdOf("```go\nx\n```"), mdOf("```go onload=evil\nx\n```")},
		{"a code block's quote", mdOf("```c++\nx\n```"), mdOf("```\"><script>evil</script>\nx\n```")},
		{"4001 characters", mdOf(strings.Repeat("é", 4000)), mdOf(strings.Repeat("é", 4001))},
		{"too deep", mdOf(strings.Repeat("> ", 3) + "a"), mdOf(strings.Repeat("> ", 40) + "a")},
		{"too many parts", mdOf(strings.Repeat("*a* ", 100)), mdOf(strings.Repeat("*a* ", 600))},
		{"a chat with HTML", answer("type", "chat", "role", "user", "text", "a"),
			answer("type", "chat", "role", "user", "text", "<img src=x onerror=alert(1)>")},
	} {
		if _, err := Parse([]byte(c.good)); err != nil {
			t.Errorf("%s, witness: %v", c.name, err)
			continue
		}
		_, err := Parse([]byte(c.bad))
		if !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		for _, word := range []string{"evil", "alert", "script", "onclick", "0xff"} {
			if strings.Contains(err.Error(), word) {
				t.Errorf("%s: the refusal repeats the answer: %v", c.name, err)
			}
		}
	}
}

func fields(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `{"name":"f%d","label":"F","kind":"text"},`, i)
	}
	return b.String()
}

// What stays text, and is taken: an address written out, an escaped bracket, an entity.
func TestText(t *testing.T) {
	for _, md := range []string{"voir https://example.org/a?b=c", `\<b>gras\</b>`, "&lt;b&gt;", "a\tb", "`<b>`"} {
		if _, err := Parse([]byte(mdOf(md))); err != nil {
			t.Errorf("%q: %v", md, err)
		}
	}
}

// An answer taken is taken again as written back, the same: the blocks hold nothing the reading
// dropped.
func FuzzParse(f *testing.F) {
	for _, s := range []string{every, mdOf("[x](msg_AAAA)"), mdOf("<b>x</b>"), nested(4),
		formOf(fields(2)[:len(fields(2))-1]),
		rowsOf(`["1",""]`), `[]`, `null`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		got, err := Parse(b)
		if err != nil {
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("an error that is not a refusal: %v", err)
			}
			return
		}
		again, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		back, err := Parse(again)
		if err != nil || !reflect.DeepEqual(back, got) {
			t.Fatalf("written back, %s: %v", again, err)
		}
	})
}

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
	{"type":"list","items":[{"type":"text","text":"un"},{"type":"link","target":"B-_9","label":"le fil"},
		{"type":"badge","text":"urgent"},{"type":"list","items":[{"type":"text","text":"dedans"}]}]},
	{"type":"link","target":"msg_AAAA","label":"Le message"},
	{"type":"badge","text":"à traiter","tone":"warning"},
	{"type":"button","label":"Classer","action":"/classer"},
	{"type":"form","action":"/envoyer","submit":"Envoyer","fields":[
		{"name":"motif","label":"Motif","kind":"select","options":[
			{"value":"a","label":"A"},{"value":"b","label":"B"}]},
		{"name":"note","label":"Note","kind":"textarea","value":"ligne 1\nligne 2","required":true},
		{"name":"copie","label":"Copie","kind":"checkbox"}]},
	{"type":"table","columns":["Date","Montant"],"rows":[["12-12","40 €"],["13-12",""]]},
	{"type":"proposal","text":"Bonjour,\nMerci, c'est noté.\n"},
	{"type":"url","url":"https://kanban.example.com/carte/12","label":"Voir la carte"},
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
	if strings.Join(types, " ") != "heading text list link badge button form table proposal url chat" {
		t.Fatalf("types: %v", types)
	}
	if l := got[2]; len(l.Items) != 4 || l.Items[1].Target != "B-_9" || len(l.Items[3].Items) != 1 {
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
	return `[{"type":"form","action":"/f","submit":"OK","fields":[` + f + `]}]`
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
			`[{"type":"list","items":[{"type":"button","label":"a","action":"/a"}]}]`},
		{"an empty list", `[{"type":"list","items":[{"type":"text","text":"a"}]}]`, `[{"type":"list","items":[]}]`},
		{"51 items", `[{"type":"list","items":` + many(50, `{"type":"text","text":"a"}`) + `}]`,
			`[{"type":"list","items":` + many(51, `{"type":"text","text":"a"}`) + `}]`},
		{"a tone", answer("type", "badge", "text", "a", "tone", "danger"),
			answer("type", "badge", "text", "a", "tone", "red")},
		{"a chat's role", answer("type", "chat", "role", "user", "text", "a"),
			answer("type", "chat", "role", "system", "text", "a")},
		{"a proposal's text", answer("type", "proposal", "text", "a\nb"), answer("type", "proposal", "text", "a"+bell+"b")},
		{"a long proposal", answer("type", "proposal", "text", strings.Repeat("a", MaxMarkdown)),
			answer("type", "proposal", "text", strings.Repeat("a", MaxMarkdown+1))},
		{"a proposal with an identifier", answer("type", "proposal", "text", "a"),
			answer("type", "proposal", "id", strings.Repeat("A", 20), "text", "a")},
		{"a blank proposal", answer("type", "proposal", "text", "a"), answer("type", "proposal", "text", " \n")},
		// A link's target.
		{"an identifier", answer("type", "link", "target", "Ma1_-z", "label", "a"),
			answer("type", "link", "target", "Ma1.z", "label", "a")},
		{"an empty target", answer("type", "link", "target", "A", "label", "a"), answer("type", "link", "target", "", "label", "a")},
		{"padding", answer("type", "link", "target", "AA", "label", "a"), answer("type", "link", "target", "AA=", "label", "a")},
		{"a colon", answer("type", "link", "target", "A", "label", "a"), answer("type", "link", "target", "a:b", "label", "a")},
		{"an address", answer("type", "link", "target", "A", "label", "a"),
			answer("type", "link", "target", "https://evil.example/", "label", "a")},
		{"a script", answer("type", "link", "target", "A", "label", "a"),
			answer("type", "link", "target", "javascript:alert(1)", "label", "a")},
		{"a space", answer("type", "link", "target", "A", "label", "a"), answer("type", "link", "target", "A B", "label", "a")},
		{"255 characters", answer("type", "link", "target", strings.Repeat("A", 255), "label", "a"),
			answer("type", "link", "target", strings.Repeat("A", 256), "label", "a")},
		// An outside link: HTTPS, a host, nobody's name nor password.
		{"an https address", answer("type", "url", "url", "https://kanban.example.com/a?b=c#d", "label", "a"),
			answer("type", "url", "url", "http://kanban.example.com/", "label", "a")},
		{"javascript", answer("type", "url", "url", "https://a.example/", "label", "a"),
			answer("type", "url", "url", "javascript:alert(1)", "label", "a")},
		{"data", answer("type", "url", "url", "https://a.example/", "label", "a"),
			answer("type", "url", "url", "data:text/html,<b>evil</b>", "label", "a")},
		{"no scheme", answer("type", "url", "url", "https://a.example/", "label", "a"), answer("type", "url", "url", "//a.example/", "label", "a")},
		{"capital scheme", answer("type", "url", "url", "https://a.example/", "label", "a"),
			answer("type", "url", "url", "HTTPS://a.example/", "label", "a")},
		{"a user name", answer("type", "url", "url", "https://a.example/@x", "label", "a"),
			answer("type", "url", "url", "https://banque.example@pirate.example/", "label", "a")},
		{"a password", answer("type", "url", "url", "https://a.example/", "label", "a"),
			answer("type", "url", "url", "https://u:p@a.example/", "label", "a")},
		{"no host", answer("type", "url", "url", "https://a.example/", "label", "a"), answer("type", "url", "url", "https:///x", "label", "a")},
		{"a space", answer("type", "url", "url", "https://a.example/a%20b", "label", "a"),
			answer("type", "url", "url", "https://a.example/a b", "label", "a")},
		{"a backslash", answer("type", "url", "url", "https://a.example/a", "label", "a"),
			answer("type", "url", "url", "https://a.example\\@pirate.example/", "label", "a")},
		{"a bidi control", answer("type", "url", "url", "https://a.example/a", "label", "a"),
			answer("type", "url", "url", "https://a.example/"+rlo, "label", "a")},
		{"a long address", answer("type", "url", "url", "https://a.example/"+strings.Repeat("a", MaxURL-19), "label", "a"),
			answer("type", "url", "url", "https://a.example/"+strings.Repeat("a", MaxURL), "label", "a")},
		{"a port out of range", answer("type", "url", "url", "https://a.example:8443/", "label", "a"),
			answer("type", "url", "url", "https://a.example:99999/", "label", "a")},
		{"a label", answer("type", "url", "url", "https://a.example/", "label", "a"), answer("type", "url", "url", "https://a.example/")},
		// An action: 1 to 256 printable ASCII characters.
		{"a path", answer("type", "button", "label", "a", "action", "/valider"), answer("type", "button", "label", "a", "action", "")},
		{"a name", answer("type", "button", "label", "a", "action", "create_task.v2-x"), answer("type", "button", "label", "a", "action", "a b")},
		{"a tab", answer("type", "button", "label", "a", "action", "a"), answer("type", "button", "label", "a", "action", "a\tb")},
		{"not ASCII", answer("type", "button", "label", "a", "action", "a"), answer("type", "button", "label", "a", "action", "é")},
		{"a control", answer("type", "button", "label", "a", "action", "a"), answer("type", "button", "label", "a", "action", "a"+bell)},
		{"256 characters", answer("type", "button", "label", "a", "action", strings.Repeat("a", 256)),
			answer("type", "button", "label", "a", "action", strings.Repeat("a", 257))},
		{"an action for a form", formOf(`{"name":"a","label":"A","kind":"text"}`),
			`[{"type":"form","action":"a b","submit":"OK","fields":[{"name":"a","label":"A","kind":"text"}]}]`},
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
		{"a link with a colon", mdOf("[x](msg_AAAA)"), mdOf("[x](a:b)")},
		{"an outside address in a text", mdOf("[x](msg_AAAA)"), mdOf("[x](https://kanban.example.com/)")},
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

// The host a url block is drawn with: ASCII (an international name in its A-label form, which a reader cannot take for another), with the port
// when it is not 443, nothing of a user name.
func TestHost(t *testing.T) {
	for in, want := range map[string]string{
		"https://kanban.example.com/carte/12": "kanban.example.com",
		"https://Kanban.Example.COM/":         "kanban.example.com",
		"https://kanban.example.com:443/":     "kanban.example.com",
		"https://kanban.example.com:8443/a?b": "kanban.example.com:8443",
		"https://bücher.example/":             "xn--bcher-kva.example",
		"https://аррӏе.example/":              "xn--80ak6aa92e.example",
	} {
		if got, ok := Host(in); !ok || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, ok, want)
		}
	}
	// A host a browser reads as an IPv4 address (WHATWG): its last label is a number.
	for _, in := range []string{"https://2130706433/", "https://0x7f.1/", "https://127.1/", "https://a.0x1/", "https://a.123/", "https://a.0X/", "https://a.123./"} {
		if got, ok := Host(in); ok {
			t.Errorf("%q is a number: %q", in, got)
		}
	}
	for _, in := range []string{"https://a.1b/", "https://a.example123/", "https://a.0xg/", "https://1a.example/", "https://a.xn--bcher-kva/"} {
		if _, ok := Host(in); !ok {
			t.Errorf("%q is a name", in)
		}
	}
	for _, in := range []string{"https://a.example:/", "https://[2001:db8::1]/", "https://192.0.2.1/", "https://a.example:x/", "http://a.example/", "https://", "https://@a.example/", "ftp://a.example/",
		"https://a.example/\x00", "https://a.example\\x@b.example/"} {
		if got, ok := Host(in); ok {
			t.Errorf("%q is taken: %q", in, got)
		}
	}
}

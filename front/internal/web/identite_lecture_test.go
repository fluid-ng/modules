// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The identity of the reading pane. What the pane makes of a mail's HTML (the document of its iframe in
// both themes, the stylesheet it keeps, whether the mail draws in the theme, the links it marks, the folds
// of its quotes) is fingerprinted, one fingerprint per message of the corpus of internal/modeltext and of
// the hostile lines of this package, and kept in testdata/identite-lecture.json. The test was written
// before the pane's reading code moved to a package of its own: it is green before and after, and the
// reference is not touched by the move. A change of the pane that changes one of these outputs fails here,
// whoever reads it; the reference is then rewritten on purpose (IDENTITE_ECRIRE=1 go test -run TestReadingPaneIdentity
// ./internal/web), with the reason.

const identiteReference = "testdata/identite-lecture.json"

// identiteCorpus: the messages read, by name.
func identiteCorpus(t *testing.T) (names []string, htmls map[string]string) {
	t.Helper()
	htmls = map[string]string{}
	f, err := os.Open("../modeltext/testdata/hostile-model.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m struct {
			ID   string `json:"id"`
			HTML string `json:"html"`
		}
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		if m.HTML != "" {
			htmls["hostile/"+m.ID] = m.HTML
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob("../modeltext/testdata/ordinary/*.html")
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		htmls["ordinary/"+filepath.Base(p)] = string(b)
	}
	b, err := os.ReadFile("testdata/hostile-mail.txt")
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) != "" {
			htmls[fmt.Sprintf("web/%03d", i+1)] = line
		}
	}
	for n := range htmls {
		names = append(names, n)
	}
	sort.Strings(names)
	return names, htmls
}

// served is the document the server gives the iframe for a message (serveBody, without the proxy of the
// images and the headers): the pane's filter with the remote images blocked or shown, the cid images
// linked, the pane's aids (quotes folded, misleading links named, the words of a search marked, numbers
// and dates made links), and the template of the server's own set, in a theme.
func served(s *Server, raw string, images bool, theme string) string {
	propre, sheet := lecture.PaneParts(raw, images)
	link := "/ng/d/2/m/3/msg/4"
	shown := lecture.ForReading(context.Background(), linkImages(propre, link, map[string]string{"logo": "2", "photo": "3"}),
		mail.HighlightOf("visible"), detectionAt(time.Date(2026, 3, 14, 9, 30, 0, 0, paris)))
	rec := httptest.NewRecorder()
	s.render(rec, httptest.NewRequest("GET", "/ng/d/2/m/3/msg/4/corps", nil), "corps",
		lecture.BodyView{CSS: template.CSS(sheet), HTML: template.HTML(shown), Simple: lecture.Simple(propre, sheet), Theme: theme})
	return rec.Body.String()
}

// identiteOf is the fingerprint of what the pane makes of one mail: what the extractor reads of it, then
// what the server serves.
func identiteOf(s *Server, raw string) string {
	h := sha256.New()
	put := func(label, s string) { fmt.Fprintf(h, "%s %d\n%s\n", label, len(s), s) }
	v := lecture.Pane(raw)
	put("light", v.Document("light"))
	put("dark", v.Document("dark"))
	put("sheet", v.Sheet)
	put("simple", fmt.Sprint(v.Simple))
	put("marked", fmt.Sprint(lecture.MarkedLinks(raw)))
	body, flat := lecture.BodyOf(raw)
	put("flat", fmt.Sprint(flat))
	var folds []string
	if body != nil {
		for first, end := range lecture.QuoteFolds(context.Background(), body) {
			var b bytes.Buffer
			_ = html.Render(&b, first)
			e := "-"
			if end != nil {
				var eb bytes.Buffer
				_ = html.Render(&eb, end)
				e = eb.String()
			}
			folds = append(folds, b.String()+"\x00"+e)
		}
		sort.Strings(folds)
	}
	put("folds", fmt.Sprint(len(folds))+"\n"+strings.Join(folds, "\x01"))
	for _, images := range []bool{false, true} {
		for _, theme := range []string{"", "light", "dark"} {
			put(fmt.Sprintf("served images=%v theme=%q", images, theme), served(s, raw, images, theme))
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func TestReadingPaneIdentity(t *testing.T) {
	names, htmls := identiteCorpus(t)
	s := testServer(t, demo.New(time.Now()), "")
	got := map[string]string{}
	for _, n := range names {
		got[n] = identiteOf(s, htmls[n])
	}
	if os.Getenv("IDENTITE_ECRIRE") == "1" {
		b, _ := json.MarshalIndent(got, "", " ")
		out := identiteReference
		if o := os.Getenv("IDENTITE_SORTIE"); o != "" { // a tree that cannot be written (a build container): the reference is read from there
			out = o
		}
		if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(identiteReference)
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if len(want) != len(got) {
		t.Errorf("le corpus a %d messages, la référence %d", len(got), len(want))
	}
	bad := 0
	for _, n := range names {
		if want[n] != got[n] {
			if bad++; bad <= 20 {
				t.Errorf("%s : le volet de lecture ne rend plus la même chose (%s, attendu %s)", n, got[n], want[n])
			}
		}
	}
	if bad > 20 {
		t.Errorf("… et %d autres messages", bad-20)
	}
}

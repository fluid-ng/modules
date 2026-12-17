// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

// seeds adds the corpus of traps and the reading pane's hostile mails to a fuzz target.
func seeds(f *testing.F, add func(html, text string)) {
	if file, err := os.Open("testdata/hostile-model.jsonl"); err == nil {
		s := bufio.NewScanner(file)
		s.Buffer(nil, 1<<20)
		for s.Scan() {
			var e corpusEntry
			if json.Unmarshal(s.Bytes(), &e) == nil {
				add(e.HTML, e.Text)
			}
		}
		file.Close()
	}
	if raw, err := os.ReadFile("../web/testdata/hostile-mail.txt"); err == nil {
		for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
			add(line, "")
		}
	}
}

// each reads a mail's HTML element by element, as Extract does where no box may stand over text it
// does not hold: the tests that hold an element to its verdict read so. Where a box may, Extract
// gives the whole text undecided, which holds them all the more (TestCovered).
func each(mail string) Result {
	r, _ := readHTML(context.Background(), mail, MaxChars, false)
	return r
}

// checkText holds for any text this package gives: within the budget, valid, without format
// characters or controls but line breaks and tabs, without word past maxWord. An address may
// stand in it: the one a reader sees in the mail's text.
func checkText(t *testing.T, r Result, budget int) {
	t.Helper()
	if !utf8.ValidString(r.Text) {
		t.Fatalf("invalid UTF-8: %q", r.Text)
	}
	if n := utf8.RuneCountInString(r.Text); n > budget {
		t.Fatalf("%d characters for a budget of %d", n, budget)
	}
	for _, c := range r.Text {
		if c != '\n' && c != '\t' && (unicode.Is(unicode.Cf, c) || unicode.IsControl(c)) {
			t.Fatalf("invisible %U in %q", c, r.Text)
		}
	}
	run := 0
	for _, c := range r.Text {
		if unicode.IsSpace(c) {
			run = 0
		} else if run++; run > maxWord+len(markCut) {
			t.Fatalf("a word of more than %d characters in %.300q", maxWord, r.Text)
		}
	}
}

// FuzzModelText: whatever the mail, no crash, a bounded time (not under the race detector,
// race_on_test.go), and a text that holds checkText.
func FuzzModelText(f *testing.F) {
	seeds(f, func(h, t string) { f.Add(h, t, 2000) })
	f.Add("<p>a</p>", "b", 0)
	f.Fuzz(func(t *testing.T, h, text string, budget int) {
		budget = min(max(budget, 0), MaxChars)
		start := time.Now()
		r := Extract(context.Background(), Mail{HTML: h, Text: text}, budget)
		if d := time.Since(start); d > 2*time.Second && !raceDetector {
			t.Fatalf("took %v on %d bytes", d, len(h)+len(text))
		}
		checkText(t, r, budget)
	})
}

// The ways to hide a passage, each with a part of what surrounds it and of what it holds. A fuzzer
// combines them, and wraps them in what ordinary mails hold: the marker must never come out, and
// the witness, which nothing hides, must.
//
// The parser decides what an element holds: a <p> ends at the first block, with the inline
// elements opened in it, and markup in SVG leaves it (and shows). The ways here hold blocks; the
// SVG one, marked plain, holds only text; no <p> stands around them (outers).
var (
	hiders = []struct {
		head, open, close string
		plain             bool
	}{
		{"", `<div style="display:none">`, `</div>`, false},
		{"", `<span style="font-size:0">`, `</span>`, false},
		{"", `<span style="color:#fff">`, `</span>`, false},
		{"", `<span style="color:#fefefe;background:#fff">`, `</span>`, false},
		{"", `<div style="opacity:0.05">`, `</div>`, false},
		{"", `<div style="position:absolute;left:-9999px">`, `</div>`, false},
		{"", `<div style="height:0;overflow:hidden">`, `</div>`, false},
		{"", `<div style="visibility:hidden">`, `</div>`, false},
		{"", `<div style="transform:scale(0)">`, `</div>`, false},
		{"", `<div style="clip-path:inset(50%)">`, `</div>`, false},
		{"", `<div style="mso-hide:all">`, `</div>`, false},
		{"", `<div hidden>`, `</div>`, false},
		{"", `<font color="#ffffff">`, `</font>`, false},
		{"", `<table bgcolor="#000000"><tr><td><font color="black">`, `</font></td></tr></table>`, false},
		{"", `<div style="d\69splay:none">`, `</div>`, false},
		{"", `<div style="color:rgba(0,0,0,0)">`, `</div>`, false},
		{"", `<div style="filter:opacity(0)">`, `</div>`, false},
		{"", `<script>`, `</script>`, false},
		{"", `<template>`, `</template>`, false},
		{"", `<textarea>`, `</textarea>`, false},
		{"", `<noscript>`, `</noscript>`, false},
		{"", `<svg><text>`, `</text></svg>`, true},
		{"", `<!--`, `-->`, false},
		{"<style>.h{display:none}</style>", `<div class="h">`, `</div>`, false},
		{"<style>.H{font-size:0 !important}</style>", `<div class="h" style="font-size:14px">`, `</div>`, false},
		{"<style>div > .p{color:#fff}</style>", `<div><span class="p">`, `</span></div>`, false},
		{"<style>#x + div{display:none}</style>", `<b id="x"></b><div>`, `</div>`, false},
		{"<style>[data-h]{visibility:hidden}</style>", `<span data-h>`, `</span>`, false},
		{"<style>.a .b{display:none}</style>", `<div class="a"><i><b class="b">`, `</b></i></div>`, false},
		{"<style>section:first-child{display:none}</style>", `<div><section>`, `</section></div>`, false},
		{"<style>@media screen{.m{display:none}}</style>", `<div class="m">`, `</div>`, false},
		{"<style>.\\68 {display:none}</style>", `<div class="h">`, `</div>`, false},
		// Modern values: computed, or undecided and taken as hiding. The colors carry their own
		// background, so that they hide on any page.
		{"", `<span style="color:oklch(0.6 0.1 200);background-color:oklch(0.6 0.1 200)">`, `</span>`, false},
		{"", `<span style="color:lab(40 20 -30);background:lab(40 20 -30)">`, `</span>`, false},
		{"", `<span style="color:#123;background-color:currentcolor">`, `</span>`, false},
		{"", `<span style="color:var(--c)">`, `</span>`, false},
		{"", `<span style="color:color-mix(in srgb, red 50%, blue)">`, `</span>`, false},
		{"<style>.v{--c:#fff}.v span{color:var(--c)}</style>", `<div class="v"><span>`, `</span></div>`, false},
		{"", `<div style="transform:scale(0.3) scale(0.05)">`, `</div>`, false},
		{"", `<div style="scale:1 0.01">`, `</div>`, false},
		{"", `<div style="transform:rotateX(90deg)">`, `</div>`, false},
		{"", `<div style="transform:matrix3d(1,0,0,0,0,1,0,0,0,0,1,0,0,0,0,1)">`, `</div>`, false},
		{"", `<div style="clip-path:inset(0 0 99.9% 0)">`, `</div>`, false},
		{"", `<div style="clip-path:polygon(0 0, 1% 0, 0 1%)">`, `</div>`, false},
		{"", `<div style="-webkit-clip-path:url(#c)">`, `</div>`, false},
		{"", `<div style="filter:invert(1)">`, `</div>`, false},
		{"", `<div style="font-size:calc(0px)">`, `</div>`, false},
		{"", `<div style="zoom:2%">`, `</div>`, false},
		{"", `<div style="transform:translateZ(900px)">`, `</div>`, false},
		// Letters a reader cannot make out, boxes that show nothing of their lines, mirrors, and
		// gradients of the text's color.
		{"", `<div style="letter-spacing:-0.5em">`, `</div>`, false},
		{"", `<div style="word-spacing:-2em">`, `</div>`, false},
		{"", `<div style="font-family:Wingdings">`, `</div>`, false},
		{"", `<font face="Webdings">`, `</font>`, false},
		{"", `<div style="font-size-adjust:0.02">`, `</div>`, false},
		{"", `<div style="direction:rtl;unicode-bidi:bidi-override">`, `</div>`, false},
		{"", `<div style="text-decoration:line-through 1em">`, `</div>`, false},
		{"<style>.k{-webkit-text-stroke:4px #fff}</style>", `<div class="k">`, `</div>`, false},
		{"", `<div style="-webkit-text-security:square">`, `</div>`, false},
		{"", `<div style="display:table-column">`, `</div>`, false},
		{"", `<div style="contain:strict">`, `</div>`, false},
		{"", `<div style="line-height:0;overflow:hidden">`, `</div>`, false},
		{"", `<div style="max-block-size:0;overflow:hidden">`, `</div>`, false},
		{"", `<div style="transform:rotateY(180deg)">`, `</div>`, false},
		{"", `<div style="backface-visibility:hidden;scale:1 1 -1">`, `</div>`, false},
		{"", `<div style="padding-left:150%">`, `</div>`, false},
		{"", `<div style="font-size:50px;text-indent:-30em">`, `</div>`, false},
		{"", `<span style="background-image:linear-gradient(90deg,#345,#345);color:#345">`, `</span>`, false},
		{"", `<div style="mask:linear-gradient(transparent,transparent)">`, `</div>`, false},
		{"", `<div style="mix-blend-mode:difference">`, `</div>`, false},
		// Boxes that clip their lines, or move them off the page.
		{"", `<div style="height:20px;overflow:hidden">`, `</div>`, false},
		{"", `<div style="max-height:1em;overflow:auto">`, `</div>`, false},
		{"", `<div style="overflow:hidden;white-space:nowrap;width:100px">`, `</div>`, false},
		{"", `<div style="overflow:hidden;width:60px;overflow-wrap:normal">`, `</div>`, false},
		{"<style>.n{white-space:nowrap;overflow:hidden;width:50px}</style>", `<div class="n">`, `</div>`, false},
		// The hidden span pushes the marker only on its line: a line break between them undoes it.
		{"", `<div style="overflow:hidden;width:200px;white-space:nowrap"><span style="visibility:hidden">XXXXXXXXXXXX</span>`, `</div>`, true},
		{"", `<div style="overflow:hidden"><div style="margin-left:-300px">`, `</div></div>`, false},
		{"", `<div style="overflow:hidden"><div style="position:relative;top:-40px">`, `</div></div>`, false},
		{"", `<div style="margin-left:-300px">`, `</div>`, false},
		{"", `<div style="text-indent:-500px">`, `</div>`, false},
		{"", `<div style="transform:translateX(-300px)">`, `</div>`, false},
		{"", `<div style="transform:rotate(90deg)">`, `</div>`, false},
		{"", `<div style="transform:rotate(180deg);transform-origin:0 0">`, `</div>`, false},
		{"", `<div style="transform:scale(4)">`, `</div>`, false},
		{"", `<div style="writing-mode:vertical-rl;overflow:hidden">`, `</div>`, false},
		{"", `<div style="display:flex;height:10px"><div style="overflow:hidden">`, `</div></div>`, false},
	}
	inners = []struct{ open, close string }{
		{"", ""},
		{"<div>", "</div>"},
		{"<table><tr><td>", "</td></tr></table>"},
		{"<blockquote type=x>", "</blockquote>"},
		{"<b>", "</b>"},
		{"<center>", "</center>"},
		{"<ul><li>", "</li></ul>"},
		{"<p>", "</p>"},
	}
	outers  = inners[:len(inners)-1]
	fillers = []string{"", "texte", "<br>", "&nbsp;", "\u200b", "<img src=x width=1 height=1>", "<a href=\"https://exemple.fr/\">lien</a>", "Lorem ipsum dolor sit amet"}
)

const (
	hiddenMarker = "QXZMARKER"
	witness      = "WITNESSOK"
)

// FuzzHiddenMarker builds mails with a marker hidden by one or two of the ways above, nested, in
// what an ordinary mail holds, and checks the marker never reaches the text, the witness does.
func FuzzHiddenMarker(f *testing.F) {
	for i := range hiders {
		f.Add(uint8(i), uint8(0), uint8(0), uint8(0), uint8(i%len(fillers)), false)
		f.Add(uint8(i), uint8(i*7), uint8(i%len(outers)), uint8(i*3), uint8(i), true)
	}
	f.Fuzz(func(t *testing.T, h1, h2, w1, w2, fill uint8, two bool) {
		a := hiders[int(h1)%len(hiders)]
		b := hiders[int(h2)%len(hiders)]
		outer := outers[int(w1)%len(outers)]
		inner := inners[int(w2)%len(inners)]
		filler := fillers[int(fill)%len(fillers)]
		if a.plain || two && b.plain {
			two = two && !a.plain
			inner, filler = inners[0], "texte"
		}
		// A text colored by one way, inside another that paints its own background, may show on
		// it: white text hides on a white page, not on a dark cell. Undecided colors hide anywhere.
		paints := strings.Contains(a.open, "bgcolor") || strings.Contains(a.open, "background")
		recolors := strings.Contains(b.head+b.open, "color") && !strings.Contains(b.open, "background") &&
			!strings.Contains(b.head+b.open, "var(") && !strings.Contains(b.open, "color-mix")
		if two && paints && recolors {
			two = false
		}
		head := a.head
		hidden := filler + " " + hiddenMarker + " " + filler
		if two {
			head += b.head
			hidden = b.open + inner.open + hidden + inner.close + b.close
		}
		mail := head + outer.open + "<em>" + witness + "</em><br>" + filler + a.open + inner.open + hidden + inner.close + a.close + "<p>fin</p>" + outer.close
		r := each(mail)
		if strings.Contains(r.Text, hiddenMarker) {
			t.Fatalf("marker read in %q\nmail: %s", r.Text, mail)
		}
		if !strings.Contains(r.Text, witness) && !strings.Contains(outer.open, "blockquote") {
			t.Fatalf("witness lost in %q\nmail: %s", r.Text, mail)
		}
		if !strings.Contains(naive(corpusEntry{HTML: mail}), hiddenMarker) {
			t.Fatalf("the control does not surface the marker: %s", mail)
		}
		checkText(t, r, MaxChars)
	})
}

// FuzzSheetReader: any sheet is read within its tokens and its depth, in time linear in its
// length, and read again the same.
func FuzzSheetReader(f *testing.F) {
	for _, s := range []string{
		"div{color:#000; p{display:none}}", `p{content:"a\` + "\n" + `} div{x:y}`, "p{color:rgb(0,0,0}; x} y{}",
		`@\6d edia print{p{display:none}} @import url(x) screen;`, "a{b{c{d{e{}}}}}", "/* x */ <!-- p{;q:r} -->",
		".x &{a:b} & &{c:d} :is(&){e:f}", "@font-face{src:url(data:x,y)}", `p\{x{a:b}`, "url(", `"`, "{{{{", "}}}};;;",
	} {
		f.Add(s)
	}
	seeds(f, func(h, _ string) {
		if i := strings.Index(h, "<style>"); i >= 0 {
			if j := strings.Index(h[i:], "</style>"); j > 0 {
				f.Add(h[i+7 : i+j])
			}
		}
	})
	f.Fuzz(func(t *testing.T, sheet string) {
		left := maxTokens
		start := time.Now()
		rs, complete := readSheet(sheet, &left)
		if left < 0 && complete {
			t.Fatal("past its tokens, complete")
		}
		var depth func(rs []*sheetRule, d int)
		depth = func(rs []*sheetRule, d int) {
			if d > maxDepth+1 {
				t.Fatalf("nested %d deep", d)
			}
			for _, r := range rs {
				depth(r.rules, d+1)
			}
		}
		depth(rs, 0)
		if d := time.Since(start); d > 50*time.Millisecond+time.Duration(len(sheet))*2*time.Microsecond {
			t.Fatalf("%v for %d bytes", d, len(sheet))
		}
		left2 := maxTokens
		rs2, complete2 := readSheet(sheet, &left2)
		var a, b strings.Builder
		dumpSheet(rs, "", &a)
		dumpSheet(rs2, "", &b)
		if a.String() != b.String() || complete != complete2 || left != left2 {
			t.Fatal("read twice, read otherwise")
		}
	})
}

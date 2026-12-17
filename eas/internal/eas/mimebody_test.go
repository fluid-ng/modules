// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// A body of Type 4 carries the message as it was received. iOS reads the Data of a Body as a stream
// and accepts only a text leaf there (STR_I): given an opaque block, its mail daemon stops on every
// body, asks again, and the message stays empty. SOGo and Exchange send it as a string.

// mimePreference asks for MIME, as iOS does.
func mimePreference() wbxml.Node {
	b, p := wbxml.PageAirSyncBase, wbxml.PageAirSync
	return wbxml.E(p, "Options", wbxml.E(b, "BodyPreference", e(b, "Type", "4")), e(p, "MIMESupport", "2"), e(p, "MIMETruncation", "1"))
}

// mimeData is the Data of a Body of Type 4. It fails the test unless that Data is a string.
func mimeData(t *testing.T, body *wbxml.Element) string {
	t.Helper()
	if body == nil {
		t.Fatal("no Body")
	}
	equal(t, "type", text(body, "Type"), "4")
	d := body.Find("Data")
	if d == nil || len(d.Children) != 1 {
		t.Fatalf("Data: %v", d)
	}
	s, ok := d.Children[0].(wbxml.Text)
	if !ok {
		t.Fatalf("Data is %T, want a string (STR_I)", d.Children[0])
	}
	return string(s)
}

// original is the message as the source gives it.
func original(t *testing.T, src Source, id string) string {
	t.Helper()
	p, err := src.Original(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Body.Close()
	b, err := io.ReadAll(p.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMIMEDataIsAString(t *testing.T) {
	p := wbxml.PageAirSync
	t.Run("sync", func(t *testing.T) {
		a, src, _ := bench(t)
		id := src.Add("2", "Claire", "claire@example.org", "Objet", "Un texte, avec des accents : éàç.")
		a.folderSync()
		a.sync("2", mimePreference())
		r := a.sync("2", mimePreference())
		equal(t, "MIME", mimeData(t, r.Find("Body")), original(t, src, id))
	})
	t.Run("fetch in a sync", func(t *testing.T) {
		a, src, _ := bench(t)
		id := src.Add("2", "Claire", "claire@example.org", "Objet", "Un texte, avec des accents : éàç.")
		a.folderSync()
		a.sync("2", mimePreference())
		a.sync("2", mimePreference())
		r := a.sync("2", mimePreference(), wbxml.E(p, "Commands", wbxml.E(p, "Fetch", e(p, "ServerId", id))))
		f := r.Find("Fetch")
		if f == nil {
			t.Fatal("no Fetch in the response")
		}
		equal(t, "status", text(f, "Status"), "1")
		equal(t, "MIME", mimeData(t, f.Find("Body")), original(t, src, id))
	})
	t.Run("item operations", func(t *testing.T) {
		a, src, _ := bench(t)
		id := src.Add("2", "Claire", "claire@example.org", "Objet", "Un texte, avec des accents : éàç.")
		a.folderSync()
		op, b := wbxml.PageItemOperations, wbxml.PageAirSyncBase
		r := a.command("ItemOperations", wbxml.E(op, "ItemOperations", wbxml.E(op, "Fetch", e(op, "Store", "Mailbox"),
			e(p, "CollectionId", "2"), e(p, "ServerId", id), wbxml.E(op, "Options", wbxml.E(b, "BodyPreference", e(b, "Type", "4"))))))
		equal(t, "MIME", mimeData(t, r.Find("Body")), original(t, src, id))
	})
}

// rawMIME gives some messages a source of their own, which Memory could not write.
type rawMIME struct {
	*Memory
	raw map[string]string
}

func (s rawMIME) Original(ctx context.Context, id string) (*mail.AttachmentBlob, error) {
	if r, ok := s.raw[id]; ok {
		return &mail.AttachmentBlob{Name: "message.eml", Type: "message/rfc822", Body: io.NopCloser(strings.NewReader(r))}, nil
	}
	return s.Memory.Original(ctx, id)
}

// rawBench is bench over a source whose messages have the given sources.
func rawBench(t *testing.T) (*phone, rawMIME) {
	t.Helper()
	src := rawMIME{NewMemory(), map[string]string{}}
	store, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(NewServer(src, store, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(ts.Close)
	return &phone{t: t, url: ts.URL + Path, reg: wbxml.DefaultRegistry(), keys: map[string]string{}}, src
}

// fetchBody asks for a message by a Fetch inside a Sync, as iOS does when a message is opened.
func fetchBody(t *testing.T, a *phone, id string) *wbxml.Element {
	t.Helper()
	p := wbxml.PageAirSync
	a.folderSync()
	a.sync("2", mimePreference())
	a.sync("2", mimePreference())
	r := a.sync("2", mimePreference(), wbxml.E(p, "Commands", wbxml.E(p, "Fetch", e(p, "ServerId", id))))
	f := r.Find("Fetch")
	if f == nil {
		t.Fatal("no Fetch in the response")
	}
	equal(t, "status", text(f, "Status"), "1")
	return f.Find("Body")
}

// A string holds UTF-8 without NUL. A message that does not fit goes as HTML, or as text, the way a
// client without MIME gets it: the device shows it, where an error would leave it empty.
func TestMIMEThatAStringCannotCarry(t *testing.T) {
	for name, c := range map[string]struct {
		raw, html, want, data string
	}{
		"NUL, HTML message":     {raw: "Subject: x\r\n\r\na\x00b\r\n", html: "<p>Du HTML</p>", want: "2", data: "<p>Du HTML</p>"},
		"NUL, text message":     {raw: "Subject: x\r\n\r\na\x00b\r\n", want: "1", data: "Le texte"},
		"not UTF-8, ISO-8859-1": {raw: "Subject: x\r\nContent-Type: text/plain; charset=iso-8859-1\r\n\r\n\xe9t\xe9\r\n", want: "1", data: "Le texte"},
	} {
		t.Run(name, func(t *testing.T) {
			a, src := rawBench(t)
			id := src.Add("2", "Claire", "claire@example.org", "Objet", "Le texte")
			if c.html != "" {
				src.SetHTML(id, c.html)
			}
			src.raw[id] = c.raw
			body := fetchBody(t, a, id)
			equal(t, "type", text(body, "Type"), c.want)
			equal(t, "data", text(body, "Data"), c.data)
		})
	}
}

// A truncated MIME ends on a whole character: half of one would make the string invalid.
func TestMIMECutBetweenCharacters(t *testing.T) {
	a, src := rawBench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	raw := strings.Repeat("a", 4095) + "é" + "fin" // MIMETruncation 1: 4096 bytes, inside the é
	src.raw[id] = raw
	a.folderSync()
	a.sync("2", mimePreference())
	r := a.sync("2", mimePreference())
	body := r.Find("Body")
	d := mimeData(t, body)
	equal(t, "data", d, strings.Repeat("a", 4095))
	equal(t, "truncated", text(body, "Truncated"), "1")
	equal(t, "size", text(body, "EstimatedDataSize"), len(raw))
}

func TestWholeRunes(t *testing.T) {
	for in, want := range map[string]string{
		"abc":            "abc",
		"ab\xc3":         "ab",
		"ab\xe2\x82":     "ab",
		"ab\xe2\x82\xac": "ab\xe2\x82\xac",
		"\xe9":           "",
		"ab\x80":         "ab\x80",
		"":               "",
	} {
		if got := wholeRunes(in); got != want {
			t.Errorf("wholeRunes(%q) = %q, want %q", in, got, want)
		}
	}
	if !utf8.ValidString(wholeRunes("ab\xe2\x82")) {
		t.Error("an incomplete character is left")
	}
}

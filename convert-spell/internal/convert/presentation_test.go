package convert

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

type zentry struct {
	name  string
	data  []byte
	store bool // store (no compression) instead of deflate
}

func makeZip(t *testing.T, entries []zentry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.store {
			hdr.Method = zip.Store
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip create %q: %v", e.name, err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatalf("zip write %q: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

const odpHeader = `<?xml version="1.0" encoding="UTF-8"?>` +
	`<office:document-content ` +
	`xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" ` +
	`xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" ` +
	`xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0">`

func odpContent(body string) []byte {
	return []byte(odpHeader + `<office:body><office:presentation><draw:page><draw:frame><draw:text-box>` +
		body + `</draw:text-box></draw:frame></draw:page></office:presentation></office:body></office:document-content>`)
}

func pptxSlide(text string) []byte {
	return []byte(`<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a"><p:cSld><p:spTree>` +
		`<p:sp><p:txBody><a:p><a:r><a:t>` + text + `</a:t></a:r></a:p></p:txBody></p:sp>` +
		`</p:spTree></p:cSld></p:sld>`)
}

// A real ODP's text comes out contiguous, with runs in a paragraph joined and the paragraph closed.
func TestPresentationText_ODP_contiguous(t *testing.T) {
	body := `<text:p><text:span>Hello </text:span><text:span>ZEBRACONV42</text:span><text:span> world</text:span></text:p>`
	z := makeZip(t, []zentry{{name: "content.xml", data: odpContent(body)}})
	out, err := presentationText(context.Background(), z, "odp")
	if err != nil {
		t.Fatalf("odp: %v", err)
	}
	if !bytes.Contains(out, []byte("ZEBRACONV42")) {
		t.Fatalf("marker not contiguous in %q", out)
	}
	if !bytes.Contains(out, []byte("Hello ZEBRACONV42 world")) {
		t.Fatalf("runs did not join: %q", out)
	}
	// otp uses the same container.
	z = makeZip(t, []zentry{{name: "content.xml", data: odpContent(`<text:p>ZEBRACONV42</text:p>`)}})
	if out, err = presentationText(context.Background(), z, "otp"); err != nil || !bytes.Contains(out, []byte("ZEBRACONV42")) {
		t.Fatalf("otp: %v %q", err, out)
	}
}

// A pptx is read slide by slide in NUMERIC order: slide10 after slide2, not after slide1.
func TestPresentationText_PPTX_slideOrder(t *testing.T) {
	z := makeZip(t, []zentry{
		{name: "ppt/slides/slide10.xml", data: pptxSlide("OMEGA")},
		{name: "ppt/slides/slide1.xml", data: pptxSlide("ALPHA")},
		{name: "ppt/slides/slide2.xml", data: pptxSlide("BETA")},
		{name: "ppt/slides/_rels/slide1.xml.rels", data: []byte("<rels/>")}, // must be ignored
		{name: "ppt/presentation.xml", data: []byte("<p/>")},                // must be ignored
	})
	out, err := presentationText(context.Background(), z, "pptx")
	if err != nil {
		t.Fatalf("pptx: %v", err)
	}
	s := string(out)
	a, b, o := strings.Index(s, "ALPHA"), strings.Index(s, "BETA"), strings.Index(s, "OMEGA")
	if a < 0 || b < 0 || o < 0 || !(a < b && b < o) {
		t.Fatalf("slides not in numeric order: ALPHA=%d BETA=%d OMEGA=%d in %q", a, b, o, s)
	}
	if strings.Contains(s, "rels") {
		t.Fatalf("slide rels leaked into text: %q", s)
	}
}

// A zip that is not a presentation we can read (no content.xml, no slides) is refused cleanly.
func TestPresentationText_notPresentation(t *testing.T) {
	z := makeZip(t, []zentry{{name: "random.txt", data: []byte("nothing here")}})
	if _, err := presentationText(context.Background(), z, "odp"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("odp without content.xml: want ErrUnsupported, got %v", err)
	}
	if _, err := presentationText(context.Background(), z, "pptx"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("pptx without slides: want ErrUnsupported, got %v", err)
	}
	if _, err := presentationText(context.Background(), []byte("not a zip at all"), "odp"); err == nil {
		t.Fatalf("non-zip: want an error")
	}
}

// More zip entries than we will scan: refused on the count alone, before reading any.
func TestPresentationText_tooManyEntries(t *testing.T) {
	entries := make([]zentry, maxZipEntries+1)
	for i := range entries {
		entries[i] = zentry{name: "e" + itoa(i) + ".xml", data: []byte("x")}
	}
	if _, err := presentationText(context.Background(), makeZip(t, entries), "pptx"); err == nil || !strings.Contains(err.Error(), "zip entries") {
		t.Fatalf("too many entries: want a zip-entries error, got %v", err)
	}
}

// A zip bomb: an entry that decompresses to far more than its stored size is refused on the ratio,
// before its content is parsed.
func TestPresentationText_bombRatio(t *testing.T) {
	big := bytes.Repeat([]byte("A"), 2<<20) // 2 MiB of one byte -> deflates to a few hundred bytes
	z := makeZip(t, []zentry{{name: "content.xml", data: big}})
	if _, err := presentationText(context.Background(), z, "odp"); err == nil || !strings.Contains(err.Error(), "stored size") {
		t.Fatalf("bomb ratio: want a ratio error, got %v", err)
	}
}

// An entry larger than the per-entry byte cap is refused, even stored (so its real decompressed size,
// not any header claim, is what we bound).
func TestPresentationText_oversizeEntry(t *testing.T) {
	big := bytes.Repeat([]byte("ab"), (maxEntryBytes/2)+1024) // just over maxEntryBytes, incompressible enough, stored
	z := makeZip(t, []zentry{{name: "content.xml", data: big, store: true}})
	if _, err := presentationText(context.Background(), z, "odp"); err == nil || !strings.Contains(err.Error(), "byte limit") {
		t.Fatalf("oversize entry: want a byte-limit error, got %v", err)
	}
}

// An entry whose central-directory size is a lie (claims a huge uncompressed size) must not drive a
// huge allocation and must not pass: we never trust the header, and the zip reader's own size check
// rejects the mismatch.
func TestPresentationText_lyingSize(t *testing.T) {
	z := makeZip(t, []zentry{{name: "content.xml", data: odpContent(`<text:p>ZEBRACONV42</text:p>`)}})
	i := bytes.Index(z, []byte("PK\x01\x02")) // central directory file header
	if i < 0 {
		t.Fatal("no central directory found")
	}
	binary.LittleEndian.PutUint32(z[i+24:i+28], 0x7fffffff) // uncompressed size field -> ~2 GiB
	if _, err := presentationText(context.Background(), z, "odp"); err == nil {
		t.Fatalf("lying size: want an error, got nil")
	}
}

// XML nested deeper than the cap is refused.
func TestPresentationText_deepXML(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?>`)
	n := maxXMLDepth + 50
	for i := 0; i < n; i++ {
		b.WriteString("<a>")
	}
	b.WriteString("x")
	for i := 0; i < n; i++ {
		b.WriteString("</a>")
	}
	// Stored, so the repetitive markup's compression ratio does not trip the ratio guard before the parser.
	z := makeZip(t, []zentry{{name: "content.xml", data: []byte(b.String()), store: true}})
	if _, err := presentationText(context.Background(), z, "odp"); err == nil || !strings.Contains(err.Error(), "deep") {
		t.Fatalf("deep xml: want a depth error, got %v", err)
	}
}

// More XML elements than the cap is refused (distinct from the byte cap: the document stays well under it).
func TestPresentationText_manyElements(t *testing.T) {
	var b strings.Builder
	b.WriteString("<r>")
	for i := 0; i < maxXMLElements+2; i++ {
		b.WriteString("<a/>")
	}
	b.WriteString("</r>")
	// Stored, so the ratio guard does not fire before the element-count guard it is meant to test.
	z := makeZip(t, []zentry{{name: "content.xml", data: []byte(b.String()), store: true}})
	if _, err := presentationText(context.Background(), z, "odp"); err == nil || !strings.Contains(err.Error(), "elements") {
		t.Fatalf("many elements: want an element-count error, got %v", err)
	}
}

// A declared external entity is never resolved or fetched: the decoder rejects the undefined entity,
// and no file content reaches the output. Proves no XXE.
func TestPresentationText_noExternalEntity(t *testing.T) {
	doc := `<?xml version="1.0"?>` +
		`<!DOCTYPE r [ <!ENTITY xxe SYSTEM "file:///etc/hostname"> ]>` +
		`<r xmlns:text="urn:t"><text:p>&xxe;</text:p></r>`
	z := makeZip(t, []zentry{{name: "content.xml", data: []byte(doc)}})
	out, err := presentationText(context.Background(), z, "odp")
	if err == nil {
		t.Fatalf("external entity: want an error on the undefined entity, got text %q", out)
	}
	if bytes.Contains(out, []byte("/etc")) || len(out) > 0 {
		t.Fatalf("external entity produced output: %q", out)
	}
}

// itoa avoids strconv in the hot test loop import list; small and allocation-light enough here.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// Many slides, each within its own per-entry and text bounds, whose decompressed sizes sum past the
// total cap, are refused on the total — not on any per-entry limit. Each slide is a single element with a
// large attribute, so it carries bytes toward the total without rendering text (which would hit the text
// cap first) or tripping the element-count or ratio guards.
func TestPresentationText_totalDecompressed(t *testing.T) {
	const per = 7 << 20 // under maxEntryBytes (8 MiB); five of them sum past maxTotalBytes (32 MiB)
	fill := bytes.Repeat([]byte("x"), per)
	var entries []zentry
	for i := 1; i <= 5; i++ {
		body := append([]byte(`<r a="`), fill...)
		body = append(body, `"/>`...)
		entries = append(entries, zentry{name: "ppt/slides/slide" + itoa(i) + ".xml", data: body, store: true})
	}
	if _, err := presentationText(context.Background(), makeZip(t, entries), "pptx"); err == nil || !strings.Contains(err.Error(), "total") {
		t.Fatalf("total decompressed: want a total-limit error, got %v", err)
	}
}

// DrawingML break and tab elements insert whitespace so runs do not glue into one index token. The
// separator fires in the real DrawingML namespace, not on the bare local name.
func TestPresentationText_PPTX_separators(t *testing.T) {
	const aNS = "http://schemas.openxmlformats.org/drawingml/2006/main"
	slide := `<p:sld xmlns:p="urn:p" xmlns:a="` + aNS + `"><p:cSld><p:spTree><p:sp><p:txBody>` +
		`<a:p><a:r><a:t>ALPHA</a:t></a:r><a:br/><a:r><a:t>BETA</a:t></a:r><a:tab/><a:r><a:t>GAMMA</a:t></a:r></a:p>` +
		`</p:txBody></p:sp></p:spTree></p:cSld></p:sld>`
	z := makeZip(t, []zentry{{name: "ppt/slides/slide1.xml", data: []byte(slide)}})
	out, err := presentationText(context.Background(), z, "pptx")
	if err != nil {
		t.Fatalf("pptx separators: %v", err)
	}
	if s := string(out); strings.Contains(s, "ALPHABETA") || strings.Contains(s, "BETAGAMMA") {
		t.Fatalf("runs glued without a separator: %q", s)
	}
}

// A "Strict Open XML" (ISO 29500) presentation carries DrawingML under the purl.oclc.org namespace; its
// paragraph breaks and separators must still fire, so its words do not glue in the index.
func TestPresentationText_PPTX_strictNamespace(t *testing.T) {
	const aNS = "http://purl.oclc.org/ooxml/drawingml/main"
	slide := `<p:sld xmlns:p="urn:p" xmlns:a="` + aNS + `"><p:cSld><p:spTree><p:sp><p:txBody>` +
		`<a:p><a:r><a:t>ALPHA</a:t></a:r></a:p><a:p><a:r><a:t>BETA</a:t></a:r><a:br/><a:r><a:t>GAMMA</a:t></a:r></a:p>` +
		`</p:txBody></p:sp></p:spTree></p:cSld></p:sld>`
	z := makeZip(t, []zentry{{name: "ppt/slides/slide1.xml", data: []byte(slide)}})
	out, err := presentationText(context.Background(), z, "pptx")
	if err != nil {
		t.Fatalf("strict pptx: %v", err)
	}
	if s := string(out); strings.Contains(s, "ALPHABETA") || strings.Contains(s, "BETAGAMMA") {
		t.Fatalf("strict-namespace runs glued: %q", s)
	}
}

// ODF line-break, tab and the explicit-space element each insert whitespace, matched by namespace.
func TestPresentationText_ODP_separators(t *testing.T) {
	body := `<text:p><text:span>ALPHA</text:span><text:line-break/><text:span>BETA</text:span>` +
		`<text:tab/><text:span>GAMMA</text:span><text:s/><text:span>DELTA</text:span></text:p>`
	z := makeZip(t, []zentry{{name: "content.xml", data: odpContent(body)}})
	out, err := presentationText(context.Background(), z, "odp")
	if err != nil {
		t.Fatalf("odp separators: %v", err)
	}
	s := string(out)
	for _, glued := range []string{"ALPHABETA", "BETAGAMMA", "GAMMADELTA"} {
		if strings.Contains(s, glued) {
			t.Fatalf("runs glued without a separator: %q", s)
		}
	}
}

// An element named like a separator but in another namespace inserts nothing: the namespace is what
// counts, so an unrelated "s"/"br"/"tab" tag never splits a word. Proves front-62's point about "s".
func TestPresentationText_foreignSeparatorIgnored(t *testing.T) {
	body := `<text:p><text:span>ALPHA</text:span><x:s xmlns:x="urn:other"/><text:span>BETA</text:span></text:p>`
	z := makeZip(t, []zentry{{name: "content.xml", data: odpContent(body)}})
	out, err := presentationText(context.Background(), z, "odp")
	if err != nil {
		t.Fatalf("foreign separator: %v", err)
	}
	if !strings.Contains(string(out), "ALPHABETA") {
		t.Fatalf("foreign-namespace separator split a word, want glued: %q", out)
	}
}

// A cancelled context stops the work and surfaces the cancellation, proving ctx is threaded through the
// read loop rather than ignored.
func TestPresentationText_contextCancelled(t *testing.T) {
	z := makeZip(t, []zentry{{name: "content.xml", data: odpContent(`<text:p>ZEBRACONV42</text:p>`)}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := presentationText(ctx, z, "odp"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: want context.Canceled, got %v", err)
	}
}

// The reader's bounds/format refusals are tagged ErrRejected (a client fault), while a non-presentation
// (ErrUnsupported) and a cancelled context keep their own classification. This is what lets the service
// keep a forged input out of its health report and answer 4xx instead of 502.
func TestPresentationText_rejectedSentinel(t *testing.T) {
	entries := make([]zentry, maxZipEntries+1)
	for i := range entries {
		entries[i] = zentry{name: "e" + itoa(i) + ".xml", data: []byte("x")}
	}
	if _, err := presentationText(context.Background(), makeZip(t, entries), "pptx"); !errors.Is(err, ErrRejected) {
		t.Fatalf("bounds refusal: want ErrRejected, got %v", err)
	}

	noContent := makeZip(t, []zentry{{name: "autre.xml", data: []byte("<a/>")}})
	if _, err := presentationText(context.Background(), noContent, "odp"); !errors.Is(err, ErrUnsupported) || errors.Is(err, ErrRejected) {
		t.Fatalf("no content.xml: want ErrUnsupported and not ErrRejected, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	good := makeZip(t, []zentry{{name: "content.xml", data: odpContent(`<text:p>ZEBRACONV42</text:p>`)}})
	if _, err := presentationText(ctx, good, "odp"); !errors.Is(err, context.Canceled) || errors.Is(err, ErrRejected) {
		t.Fatalf("cancelled: want context.Canceled and not ErrRejected, got %v", err)
	}
}

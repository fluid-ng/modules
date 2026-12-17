package convert

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
)

// Presentations keep their text in their own XML, and we read it there rather than through the PDF:
// LibreOffice Impress lays presentation text out glyph by glyph, which pdftotext then returns one
// character per line (ZEBRACONV42 -> "Z\nE\nB\n..."), useless for the index. odp/otp carry their text in
// content.xml; pptx/pptm in ppt/slides/slideN.xml, in file-name order (good enough for an index; the
// order of presentation.xml is not followed). Speaker notes: an odp's are in content.xml so they are
// indexed; a pptx's are in ppt/notesSlides/ which we do not read, so they are not -- a known asymmetry.
// The preview still goes through LibreOffice to PDF, which renders presentations correctly; only the text
// path changes.
//
// The reader is deliberately defensive: the input is an untrusted zip of untrusted XML. Everything is
// read in memory under explicit bounds, under the caller's deadline, nothing is trusted from a header,
// and no path is resolved on disk. These bounds are of the same order as the .vcf/.ics import (8 MiB).
const (
	maxZipEntries    = 10000     // zip entries we will even look at
	maxSlides        = 2000      // slide parts we will read for a pptx
	maxEntryBytes    = 8 << 20   // decompressed bytes read from one entry (via io.LimitReader, not its header)
	maxTotalBytes    = 32 << 20  // decompressed bytes read across all entries (the real parse-work bound)
	maxCompressRatio = 200       // refuse an entry that decompressed to more than this many times its stored size
	maxXMLDepth      = 256       // element nesting in one entry
	maxXMLElements   = 1_000_000 // start-elements decoded in one entry
	maxTextBytes     = 8 << 20   // rendered text, total
	ctxEvery         = 8192      // check the deadline every this many XML tokens
)

// The namespaces whose inline whitespace elements separate words. Matching the namespace, not just the
// local name, keeps an unrelated "s"/"tab"/"br" in another vocabulary from inserting spaces. DrawingML has
// two: the common transitional namespace, and the ISO 29500 "strict" one PowerPoint writes for "Strict Open
// XML Presentation" (rare, but its a:p/a:br/a:tab would otherwise glue words).
const (
	nsODFText      = "urn:oasis:names:tc:opendocument:xmlns:text:1.0"
	nsDrawML       = "http://schemas.openxmlformats.org/drawingml/2006/main"
	nsDrawMLStrict = "http://purl.oclc.org/ooxml/drawingml/main"
)

// isDrawML is true for either DrawingML namespace (transitional or ISO 29500 strict).
func isDrawML(space string) bool { return space == nsDrawML || space == nsDrawMLStrict }

// isPresentationExt is true for the presentation formats whose text we read from XML. The legacy OLE
// "ppt" has no such XML and stays on the PDF path; "odg" (drawing) is not a presentation.
func isPresentationExt(ext string) bool {
	switch ext {
	case "odp", "otp", "pptx", "pptm":
		return true
	}
	return false
}

// presentationText returns the plain text of a presentation, read from its XML. Every refusal the reader
// raises on its own bounds or on a malformed container is a client fault, so it is tagged ErrRejected here
// (the single place all of readPresentationText's returns pass through): the caller then keeps it out of
// the health report and answers a 4xx. ErrUnsupported (not a presentation we read) keeps its own meaning,
// and a cancelled or expired context is the caller's/deadline's, not a rejection -- all three pass through
// untagged. readPresentationText makes no engine call, so it has no other error to misclassify.
func presentationText(ctx context.Context, data []byte, ext string) ([]byte, error) {
	out, err := readPresentationText(ctx, data, ext)
	if err != nil && !errors.Is(err, ErrUnsupported) &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("%w: %v", ErrRejected, err)
	}
	return out, err
}

// readPresentationText returns the plain text of a presentation, read from its XML in memory under bounds
// and the context deadline. It returns ErrUnsupported when the archive is not a presentation we can read
// (no content.xml, no slides), so the caller refuses it cleanly rather than guessing.
func readPresentationText(ctx context.Context, data []byte, ext string) ([]byte, error) {
	// Refuse an archive whose End Of Central Directory already announces too many entries, before
	// zip.NewReader allocates a record per entry for the whole central directory.
	if n, ok := eocdEntryCount(data); ok && n > maxZipEntries {
		return nil, fmt.Errorf("convert: presentation announces %d zip entries, over the %d limit", n, maxZipEntries)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("convert: presentation archive: %w", err)
	}
	if len(zr.File) > maxZipEntries {
		return nil, fmt.Errorf("convert: presentation has %d zip entries, over the %d limit", len(zr.File), maxZipEntries)
	}

	var parts []*zip.File
	switch ext {
	case "odp", "otp":
		for _, f := range zr.File {
			if f.Name == "content.xml" {
				parts = append(parts, f)
				break
			}
		}
	case "pptx", "pptm":
		type slide struct {
			n int
			f *zip.File
		}
		var slides []slide
		for _, f := range zr.File {
			if n, ok := slideNumber(f.Name); ok {
				slides = append(slides, slide{n, f})
			}
		}
		// Numeric order, so slide10 follows slide9 (a string sort would put it after slide1).
		sort.Slice(slides, func(i, j int) bool { return slides[i].n < slides[j].n })
		if len(slides) > maxSlides {
			return nil, fmt.Errorf("convert: presentation has %d slides, over the %d limit", len(slides), maxSlides)
		}
		for _, s := range slides {
			parts = append(parts, s.f)
		}
	}
	if len(parts) == 0 {
		return nil, ErrUnsupported
	}

	var out bytes.Buffer
	var totalRaw int64 // decompressed bytes read so far, across entries
	for _, f := range parts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := extractXMLText(ctx, f, &out, &totalRaw); err != nil {
			return nil, err
		}
	}
	return out.Bytes(), nil
}

// eocdEntryCount reads the total-entry count from a zip's End Of Central Directory record, which sits in
// the last 22 bytes plus an optional comment of up to 65535. It returns false when the record is not
// found or announces a ZIP64 count (0xFFFF), leaving that case to zip.NewReader (still bounded afterwards).
func eocdEntryCount(data []byte) (int, bool) {
	const minEOCD = 22
	if len(data) < minEOCD {
		return 0, false
	}
	back := 65535 + minEOCD
	if back > len(data) {
		back = len(data)
	}
	tail := data[len(data)-back:]
	i := bytes.LastIndex(tail, []byte{'P', 'K', 0x05, 0x06})
	if i < 0 || i+minEOCD > len(tail) {
		return 0, false
	}
	total := int(tail[i+10]) | int(tail[i+11])<<8
	if total == 0xFFFF {
		return 0, false
	}
	return total, true
}

// slideNumber returns N for exactly "ppt/slides/slideN.xml", N >= 1, and false otherwise — so the slide
// _rels, notesSlides and the like are skipped.
func slideNumber(name string) (int, bool) {
	dir, file := path.Split(name)
	if dir != "ppt/slides/" {
		return 0, false
	}
	if !strings.HasPrefix(file, "slide") || !strings.HasSuffix(file, ".xml") {
		return 0, false
	}
	n, err := strconv.Atoi(file[len("slide") : len(file)-len(".xml")])
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

// extractXMLText appends the text of one zip entry's XML to out, inserting a separator for paragraph ends
// and for the inline break/tab/space elements so words do not glue together in the index. It counts the
// entry's decompressed bytes against maxTotalBytes before parsing, reads through a hard per-entry cap
// (never trusting the stored size), refuses an aberrant compression ratio, bounds the XML nesting, element
// count and rendered text, and honours the context deadline.
func extractXMLText(ctx context.Context, f *zip.File, out *bytes.Buffer, totalRaw *int64) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("convert: presentation entry %q: %w", f.Name, err)
	}
	defer rc.Close()

	// Read at most maxEntryBytes+1 so an entry that lies about its size, or is a bomb, cannot exhaust
	// memory; +1 lets us tell "exactly at the cap" from "over it".
	raw, err := io.ReadAll(io.LimitReader(rc, maxEntryBytes+1))
	if err != nil {
		return fmt.Errorf("convert: presentation entry %q: %w", f.Name, err)
	}
	if int64(len(raw)) > maxEntryBytes {
		return fmt.Errorf("convert: presentation entry %q over the %d-byte limit", f.Name, maxEntryBytes)
	}
	if cs := f.CompressedSize64; cs > 0 && int64(len(raw)) > int64(cs)*maxCompressRatio {
		return fmt.Errorf("convert: presentation entry %q decompressed %dx its stored size, over %dx",
			f.Name, int64(len(raw))/int64(cs), maxCompressRatio)
	}
	// Bound the total decompressed input we will parse, across all entries, so many small-but-legal
	// slides cannot add up to gigabytes of parsing. This is the real work bound; maxTextBytes bounds only
	// the rendered output, which attribute-only slides never fill.
	*totalRaw += int64(len(raw))
	if *totalRaw > maxTotalBytes {
		return fmt.Errorf("convert: presentation over the %d-byte total limit", maxTotalBytes)
	}

	dec := xml.NewDecoder(bytes.NewReader(raw))
	// We rely on the zero-value decoder: Strict stays true, Entity stays nil (so neither custom nor
	// external entities are resolved — Go never fetches a DOCTYPE), and CharsetReader stays nil. A test
	// proves a declared external entity is not resolved. Do not set Strict=false or Entity here.
	depth, elems, tokens := 0, 0, 0
	for {
		if tokens++; tokens%ctxEvery == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("convert: presentation xml %q: %w", f.Name, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			elems++
			if depth > maxXMLDepth {
				return fmt.Errorf("convert: presentation xml %q nested over %d deep", f.Name, maxXMLDepth)
			}
			if elems > maxXMLElements {
				return fmt.Errorf("convert: presentation xml %q has over %d elements", f.Name, maxXMLElements)
			}
			if sep := inlineSeparator(t.Name); sep != "" {
				if err := appendText(out, []byte(sep)); err != nil {
					return err
				}
			}
		case xml.EndElement:
			depth--
			// A paragraph in both families is an element named "p" (text:p in ODF, a:p in DrawingML): end
			// it with a newline so words from different paragraphs do not merge into one token.
			if (t.Name.Space == nsODFText || isDrawML(t.Name.Space)) && t.Name.Local == "p" {
				if err := appendText(out, []byte("\n")); err != nil {
					return err
				}
			}
		case xml.CharData:
			if err := appendText(out, t); err != nil {
				return err
			}
		}
	}
	return nil
}

// inlineSeparator returns the whitespace an inline empty element stands for: a newline for a line break,
// a space for a tab or an explicit space. Elsewhere it returns "". The namespace is checked so that an
// element merely named "s", "tab" or "br" in another vocabulary inserts nothing.
func inlineSeparator(n xml.Name) string {
	if n.Space == nsODFText {
		switch n.Local {
		case "line-break":
			return "\n"
		case "tab", "s":
			return " "
		}
		return ""
	}
	if isDrawML(n.Space) {
		switch n.Local {
		case "br":
			return "\n"
		case "tab":
			return " "
		}
	}
	return ""
}

// appendText adds b to out under the rendered-text cap, refusing (never silently truncating) when it is
// passed.
func appendText(out *bytes.Buffer, b []byte) error {
	if int64(out.Len()+len(b)) > maxTextBytes {
		return fmt.Errorf("convert: presentation text over the %d-byte limit", maxTextBytes)
	}
	out.Write(b)
	return nil
}

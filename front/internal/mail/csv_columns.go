// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	_ "embed"
	"encoding/csv"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// The columns of the CSV formats, from the table in csv_colonnes.txt: for each format, the server's headers in English and in French, and the columns
// Thunderbird 162 writes. The webmail reads every one of them (the first line of a file says which), and writes the server's, in the language of the
// account.

//go:embed csv_colonnes.txt
var csvColumnsText string

// csvEntry is a column of a table: its header as written and as compared, the field of the record it is, and the line of the street when it is a line.
type csvEntry struct {
	raw, head, field string
	line             int
	extra            bool
}

// csvSet is the columns of a format, in one variant and one language, in the order they are written. A table row with several headers gives one entry
// each; extra marks the entries that are read and never written (the second header of a row: the server writes one column for a street, one for a date).
type csvSet struct {
	format, variant, lang string
	entries               []csvEntry
	sep                   rune
}

// csvSets are the tables by "format|variant|lang"; zimbra-csv is the field names, and is built from the model.
var csvSets = loadCSVSets()

// csvOrder is the order the formats are tried in at a tie: the server's tables before Thunderbird 162's, Zimbra's own first.
var csvOrder = []string{
	CSVZimbra + "||",
	CSVThunderbird + "|server|en", CSVThunderbird + "|server|fr", CSVThunderbird + "|thunderbird-162|fr", CSVThunderbird + "|thunderbird-162|en",
	CSVOutlook2003 + "|server|en", CSVOutlook2003 + "|server|fr",
}

// normHead is a header as it is compared: in NFC (a composed letter and a letter with its mark are one), the typographic apostrophes straight, the blanks
// (a no-break space too) one space, without case.
// headReplacer is written with code points: a typographic apostrophe is no French word, and the guard of the sources reads the characters.
var headReplacer = strings.NewReplacer(string(rune(0x2019)), "'", string(rune(0x2018)), "'", string(rune(0x2bc)), "'", string(rune(0xa0)), " ", string(rune(0x202f)), " ")

func normHead(s string) string {
	s = norm.NFC.String(s)
	s = headReplacer.Replace(s)
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func loadCSVSets() map[string]*csvSet {
	sets := map[string]*csvSet{}
	z := &csvSet{format: CSVZimbra, sep: ','}
	for _, c := range zimbraColumns() {
		z.entries = append(z.entries, csvEntry{raw: c.head, head: normHead(c.head), field: c.head})
	}
	sets[CSVZimbra+"||"] = z
	for _, l := range strings.Split(csvColumnsText, "\n") {
		if l == "" || l[0] == '#' {
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) != 6 {
			panic("csv table: wrong number of fields: " + strconv.Itoa(len(f)) + " fields: " + l)
		}
		var fields []string
		if f[3] != "-" {
			fields = strings.Split(f[3], ",")
		}
		for lang, heads := range map[string]string{"en": f[4], "fr": f[5]} {
			key := f[0] + "|" + f[1] + "|" + lang
			set := sets[key]
			if set == nil {
				set = &csvSet{format: f[0], variant: f[1], lang: lang, sep: ','}
				if f[0] == CSVOutlook2003 && lang == "fr" {
					set.sep = ';' // what the server writes for French: the semicolon of a French spreadsheet
				}
				sets[key] = set
			}
			hs := strings.Split(heads, "||")
			for i, h := range hs {
				e := csvEntry{raw: h, head: normHead(h), extra: i > 0}
				switch {
				case len(fields) == len(hs):
					e.field = fields[i]
				case len(fields) == 1 && len(hs) > 1:
					e.field = fields[0]
					if i > 0 {
						e.line = i + 1 // the first column holds the whole street, the next ones are read as its lines
					}
				} // else: a header the model does not keep (a combined name, a field the front has not)
				set.entries = append(set.entries, e)
			}
		}
	}
	return sets
}

// fieldCol is what the record says of a field of the table, and a cell says of it; ok is false for a field the model has not.
func fieldCol(field string, line int) (csvCol, bool) {
	scalar := map[string]func(*Contact) *string{
		"firstName": csvFirst, "lastName": csvLast, "fullName": csvFull, "nickname": csvNick, "namePrefix": csvPrefix, "middleName": csvMiddle,
		"nameSuffix": csvSuffix, "maidenName": csvMaiden, "company": csvCompany, "department": csvDept, "jobTitle": csvJob, "notes": csvNotes,
	}
	if p, ok := scalar[field]; ok {
		return csvField(field, p), true
	}
	switch field {
	case "email", "email2", "email3", "email4", "email5":
		n := 0
		if field != "email" {
			n, _ = strconv.Atoi(field[5:])
			n--
		}
		return csvEmail(field, n), true
	case "assistant":
		return csvPhone(field, "assistantPhone"), true
	case "birthYear":
		return csvBirth(field, 0), true
	case "birthMonth":
		return csvBirth(field, 1), true
	case "birthDay":
		return csvBirth(field, 2), true
	case "birthday", "anniversary":
		return csvDate(field, field), true
	}
	if slices.Contains(PhoneKinds, field) {
		return csvPhone(field, field), true
	}
	if slices.Contains(SiteKinds, field) {
		return csvSite(field, field), true
	}
	for _, kind := range AddressKinds {
		rest, ok := strings.CutPrefix(field, kind)
		if !ok {
			continue
		}
		switch rest {
		case "Street":
			return csvAddress(field, kind, csvStreet, line), true
		case "City":
			return csvAddress(field, kind, csvCity, 0), true
		case "State":
			return csvAddress(field, kind, csvState, 0), true
		case "PostalCode":
			return csvAddress(field, kind, csvPostal, 0), true
		case "Country":
			return csvAddress(field, kind, csvCountry, 0), true
		}
	}
	return csvCol{}, false
}

// FormatsCSVConverted are the formats the front converts itself.
func FormatsCSVConverted() []string { return []string{CSVOutlook2003, CSVThunderbird, CSVZimbra} }

// ExportCSV writes the records (groups left out) in a format and in a language (« fr », else English: a format that has no table in the language is
// written in English): the heads, then a line a record. It writes the server's table of a format, never Thunderbird 162's: the file is made for the
// server's own import, which reads that table (the headers an application writes itself are read here, not written). ErrNotOffered: the front does
// not convert this format.
func ExportCSV(format, language string, contacts []Contact) (string, error) {
	lang := "en"
	if strings.HasPrefix(strings.ToLower(language), "fr") {
		lang = "fr"
	}
	key := format + "|server|" + lang
	if format == CSVZimbra {
		key = CSVZimbra + "||"
	}
	set, ok := csvSets[key]
	if !ok {
		return "", ErrNotOffered
	}
	// UTF-8 with a byte order mark, which a spreadsheet needs to read the accents, and CRLF as RFC 4180 has it; the front reads both back.
	var b strings.Builder
	b.WriteString("\ufeff")
	w := csv.NewWriter(&b)
	w.Comma, w.UseCRLF = set.sep, true
	var cols []csvCol
	var head []string
	for _, e := range set.entries {
		if e.extra {
			continue
		}
		head = append(head, e.raw)
		col, _ := fieldCol(e.field, e.line)
		if e.field == "birthMonth" {
			col, _ = fieldCol("birthday", 0) // the server writes the whole date in the first column
		}
		cols = append(cols, col)
	}
	_ = w.Write(head)
	row := make([]string, len(cols))
	for _, c := range contacts {
		if c.Group {
			continue
		}
		for i, col := range cols {
			row[i] = ""
			if col.get != nil {
				row[i] = csvSafe(col.get(&c))
			}
		}
		_ = w.Write(row)
	}
	w.Flush()
	return b.String(), nil
}

// CSVRead is what a CSV file says: its records, how many lines said nothing the format knows, the format it was read as, and the columns that were not
// taken: those the table knows and the model has not (Ignored), and those no table knows (Unknown), as the file wrote them.
type CSVRead struct {
	Contacts []Contact
	Skipped  int
	Format   string
	Variant  string
	Language string
	Ignored  []string
	Unknown  []string
}

// csvSeparator is the comma or the semicolon, whichever the first line holds the more of outside quotes (a French spreadsheet writes the second).
func csvSeparator(text string) rune {
	commas, semis, quoted := 0, 0, false
loop:
	for _, r := range text {
		switch {
		case r == '"':
			quoted = !quoted
		case quoted:
		case r == '\n':
			break loop
		case r == ',':
			commas++
		case r == ';':
			semis++
		}
	}
	if semis > commas {
		return ';'
	}
	return ','
}

// csvMatch says which entry of a set each header of a file is: its occurrence among the same headers is its rank among those of the table (Ville the
// first time is the home's, the second the work's), nil for a header the table does not have.
func csvMatch(set *csvSet, heads []string) []*csvEntry {
	out := make([]*csvEntry, len(heads))
	seen := map[string]int{}
	for i, h := range heads {
		k := seen[h]
		seen[h]++
		n := 0
		for j := range set.entries {
			if set.entries[j].head == h {
				if n == k {
					out[i] = &set.entries[j]
					break
				}
				n++
			}
		}
	}
	return out
}

// csvTooManyUnknown is the ratio past which a file with so few known columns is no file of contacts: one known column and eleven unknown are refused,
// ten are read.
const csvTooManyUnknown = 10

// ParseCSV reads a CSV text. Its first line names the columns, and the format is the table (of a format, a variant and a language) whose headers it has
// the most of; a comma or a semicolon separates. ErrUnreadable: no first line, a column without a name, no head of any table, none of a name or an address,
// or a file of one known column and more than ten times as many unknown; ErrCSVTooLong: more than csvLimitRows lines.
func ParseCSV(text string) (CSVRead, error) {
	text = strings.TrimPrefix(text, "\ufeff")
	if !utf8.ValidString(text) {
		return CSVRead{}, ErrUnreadable
	}
	r := csv.NewReader(strings.NewReader(text))
	r.Comma, r.FieldsPerRecord, r.LazyQuotes = csvSeparator(text), -1, true
	rows, err := r.ReadAll() // blank lines skipped
	// As the server: no first line, or a column without a name.
	if err != nil || len(rows) == 0 || slices.ContainsFunc(rows[0], func(h string) bool { return strings.TrimSpace(h) == "" }) {
		return CSVRead{}, ErrUnreadable
	}
	if len(rows) > csvLimitRows+1 {
		return CSVRead{}, ErrCSVTooLong
	}
	heads := make([]string, len(rows[0]))
	for i, h := range rows[0] {
		heads[i] = normHead(h)
	}
	// The table that names the most of the heads; at a tie, the first in csvOrder. A table is kept only if what it knows names someone: a first or last
	// name, a full name or an address (« Notes » is written the same everywhere: alone, it is no sign of a format).
	var best *csvSet
	var bestAt []*csvEntry
	bestN := 0
	for _, key := range csvOrder {
		set := csvSets[key]
		at := csvMatch(set, heads)
		n, names := 0, false
		for _, e := range at {
			if e == nil {
				continue
			}
			n++
			if col, ok := fieldCol(e.field, e.line); ok && col.names() {
				names = true
			}
		}
		if names && n > bestN {
			best, bestAt, bestN = set, at, n
		}
	}
	if best == nil {
		return CSVRead{}, ErrUnreadable
	}
	out := CSVRead{Format: best.format, Variant: best.variant, Language: best.lang}
	cols := make([]*csvCol, len(heads))
	for i, e := range bestAt {
		switch {
		case e == nil:
			out.Unknown = append(out.Unknown, strings.TrimSpace(rows[0][i]))
		default:
			if col, ok := fieldCol(e.field, e.line); ok {
				cols[i] = &col
			} else {
				out.Ignored = append(out.Ignored, strings.TrimSpace(rows[0][i]))
			}
		}
	}
	if known := bestN; known < 2 && len(out.Unknown) > csvTooManyUnknown*known {
		return CSVRead{}, ErrUnreadable
	}
	for _, row := range rows[1:] {
		var c Contact
		// The columns are set in the file's order: a second address line follows the first.
		for i, v := range row {
			if i >= len(cols) || cols[i] == nil {
				continue
			}
			if v = csvUnsafe(strings.TrimSpace(v)); v != "" {
				cols[i].set(&c, v)
			}
		}
		fixBirth(&c)
		c.Emails = slices.DeleteFunc(c.Emails, func(e string) bool { return e == "" })
		if csvBlank(c) {
			out.Skipped++
			continue
		}
		out.Contacts = append(out.Contacts, c)
	}
	return out, nil
}

// maxIgnoredNames and maxIgnoredName bound what a page is told of the columns that were not taken: ten names, of sixty characters.
const (
	maxIgnoredNames = 10
	maxIgnoredName  = 60
)

// IgnoredColumns says how many columns of a file were not taken, and gives the first names, as the file wrote them, bounded and without a control: they are
// drawn as text, never as more.
func IgnoredColumns(r CSVRead) (int, [maxIgnoredNames]string) {
	all := append(slices.Clone(r.Ignored), r.Unknown...)
	var names [maxIgnoredNames]string
	for i, n := range all {
		if i == maxIgnoredNames {
			break
		}
		n = strings.Map(func(c rune) rune {
			if c < ' ' || c == 0x7f || unicode.Is(unicode.Cf, c) || unicode.IsSpace(c) && c != ' ' {
				return ' '
			}
			return c
		}, n)
		if rs := []rune(n); len(rs) > maxIgnoredName {
			n = string(rs[:maxIgnoredName-1]) + "…"
		}
		names[i] = n
	}
	return len(all), names
}

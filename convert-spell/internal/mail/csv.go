// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"bytes"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// CSVZimbra is the server's own CSV format, the one Classic offers first.
const CSVZimbra = "zimbra-csv"

// ErrUnreadable says the server could not read a file it was given to import.
var ErrUnreadable = i18n.New("unreadable file")

// labelsCSV are Classic's names for the server's CSV formats (ZmMsg_fr, « import export types »).
var labelsCSV = map[string]string{
	"outlook-2000-csv":      i18n.Mark("Contacts Outlook 2000"),
	"outlook-2003-csv":      i18n.Mark("Contacts Outlook 2003"),
	"outlook-unknown-csv":   i18n.Mark("Contacts Outlook"),
	"thunderbird-csv":       i18n.Mark("Contacts Thunderbird"),
	"yahoo-csv":             i18n.Mark("Contacts Yahoo!"),
	"windows-live-mail-csv": i18n.Mark("Contacts Windows Live"),
	CSVZimbra:               i18n.Mark("Account contacts"),
}

// LabelCSV names a CSV format as Classic does, or by its own name when Classic has none for it.
func LabelCSV(l *i18n.Lang, format string) string {
	if name, ok := labelsCSV[format]; ok {
		return l.T(name)
	}
	return format
}

// SortCSV puts the formats in Classic's order (ZmPref.__BY_CSVFORMAT): the server's own first,
// then Yahoo!'s, then the others by name.
func SortCSV(formats []string) {
	rank := func(f string) int {
		switch {
		case strings.HasPrefix(f, "zimbra"):
			return 0
		case strings.HasPrefix(f, "yahoo"):
			return 1
		}
		return 2
	}
	slices.SortStableFunc(formats, func(a, b string) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
}

// TextOfFile reads an imported file as text. The server guesses the encoding of a CSV file it
// receives itself (CsvFormatter, ICU's CharsetDetector), but reads the one of an import request
// as UTF-8 (ImportContacts): the front sends it so. A byte order mark says UTF-8 or UTF-16; a
// file that is not UTF-8 is taken as Windows-1252, Outlook's in Western Europe, of which
// Latin-1 is a part.
func TextOfFile(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		return string(b[3:])
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}), bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		if t, err := unicode.UTF16(unicode.BigEndian, unicode.ExpectBOM).NewDecoder().Bytes(b); err == nil {
			return string(t)
		}
	case utf8.Valid(b):
		return string(b)
	}
	t, _ := charmap.Windows1252.NewDecoder().Bytes(b)
	return string(t)
}

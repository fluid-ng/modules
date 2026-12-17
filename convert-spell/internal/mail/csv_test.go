// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

func TestLabelAndSortCSV(t *testing.T) {
	l := []string{"windows-live-mail-csv", "outlook-2003-csv", "zimbra-csv", "yahoo-csv", "gmail-csv", "outlook-2000-csv"}
	SortCSV(l)
	if !slices.Equal(l, []string{"zimbra-csv", "yahoo-csv", "gmail-csv", "outlook-2000-csv", "outlook-2003-csv", "windows-live-mail-csv"}) {
		t.Errorf("ordre : %v", l)
	}
	if LabelCSV(i18n.Choose("fr"), "zimbra-csv") != "Contacts du compte" || LabelCSV(i18n.Choose("fr"), "outlook-2003-csv") != "Contacts Outlook 2003" || LabelCSV(i18n.Choose("fr"), "gmail-csv") != "gmail-csv" {
		t.Error("libellés")
	}
}

// The encodings a contacts file comes in: UTF-8 with or without its mark, UTF-16 with its mark
// in both orders, and Windows-1252, Outlook's, with its « € » and « œ » that Latin-1 lacks.
func TestTextOfFile(t *testing.T) {
	for _, c := range []struct {
		in   []byte
		want string
	}{
		{[]byte("Prénom\n"), "Prénom\n"},
		{append([]byte{0xEF, 0xBB, 0xBF}, "Prénom"...), "Prénom"},
		{[]byte{0xFF, 0xFE, 'P', 0, 0xE9, 0}, "Pé"},
		{[]byte{0xFE, 0xFF, 0, 'P', 0, 0xE9}, "Pé"},
		{[]byte{'C', 0x9C, 'u', 'r', ' ', 0x80, ' ', 0xE9}, "Cœur € é"},
		{nil, ""},
	} {
		if got := TextOfFile(c.in); got != c.want {
			t.Errorf("%x : %q, attendu %q", c.in, got, c.want)
		}
	}
}

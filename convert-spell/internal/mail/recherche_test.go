// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "testing"

// A size of taille:, in bytes as Zimbra's server counts them; without a sign, a minimum.
func TestReadSize(t *testing.T) {
	for v, want := range map[string]struct {
		n           int64
		smaller, ok bool
	}{
		">2Mo": {2 << 20, false, true}, "<500ko": {500 << 10, true, true}, "1,5Mo": {1572864, false, true},
		"1.5mb": {1572864, false, true}, ">10KB": {10 << 10, false, true}, "3000": {3000, false, true},
		"<20o": {20, true, true}, ">1g": {1 << 30, false, true}, "2 Mo": {2 << 20, false, true},
		"": {}, "grand": {}, ">": {}, ">2To": {}, "2Mo>": {}, "-2Mo": {}, "1,2,3Mo": {},
	} {
		n, smaller, ok := ReadSize(v)
		if n != want.n || smaller != want.smaller || ok != want.ok {
			t.Errorf("ReadSize(%q) = %d %v %v", v, n, smaller, ok)
		}
	}
}

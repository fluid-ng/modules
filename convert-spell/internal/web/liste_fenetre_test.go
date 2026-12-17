package web

import (
	"fmt"
	"strings"
	"testing"
)

// Each row of the list says the rank of the page it came with (data-debut): the script that keeps a long
// list as a window takes a page away, and reads it again, by that rank.
func TestListRowsSayTheirPage(t *testing.T) {
	account, h := serverAccount(t)
	for i := range 130 {
		account.AddMessageFrom(fmt.Sprintf("Essai %d", i), "Expéditeur", "exp@exemple.fr")
	}
	_, first := get(t, h, "/ng/d/2", nil)
	if !strings.Contains(first, `<li data-debut="0">`) || strings.Contains(first, `data-debut="100"`) {
		t.Errorf("la première page : ses lignes disent le rang 0, pas un autre :\n%.300s", first)
	}
	_, next := get(t, h, "/ng/d/2/plus?debut=100", nil)
	if !strings.Contains(next, `<li data-debut="100">`) || strings.Contains(next, `data-debut="0"`) {
		t.Errorf("la suite : ses lignes disent le rang 100 :\n%.300s", next)
	}
}

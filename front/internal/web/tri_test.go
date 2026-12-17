// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

var (
	sortOption   = regexp.MustCompile(`<option value="([a-zA-Z]+)"( selected)?>`)
	subjectOfRow = regexp.MustCompile(`<span class="objet">([^<]*)</span>`)
	rowClass     = regexp.MustCompile(`<a class="ligne(?: sel)?( nonlu)?"`)
)

// menuOf gives the orders the menu offers, and the one it shows.
func menuOf(body string) (offered []string, selected string) {
	form := body[strings.Index(body, `<form class="tri"`):]
	form = form[:strings.Index(form, "</form>")]
	for _, m := range sortOption.FindAllStringSubmatch(form, -1) {
		offered = append(offered, m[1])
		if m[2] != "" {
			selected = m[1]
		}
	}
	return offered, selected
}

// A folder's list offers its orders; the choice is kept for the folder and the page comes back
// where it was, in that order, the menu showing it.
func TestSortFolder(t *testing.T) {
	account, h := serverAccount(t)
	conv := map[string]string{cookieCSRF: tokenTest}
	_, body := submit(t, h, http.MethodGet, "/ng/d/2", conv, nil, nil)
	if !strings.Contains(body, `<form class="tri" method="post" action="/ng/d/2/tri" data-tri>`) || !strings.Contains(body, `aria-label="Trier la liste"`) {
		t.Fatal("pas de menu de tri")
	}
	offered, selected := menuOf(body)
	if selected != "dateDesc" || len(offered) != 8 || slices.Contains(offered, "nameAsc") || strings.Contains(body, `class="tri-bouton on"`) {
		t.Errorf("menu des conversations : %v, %s", offered, selected)
	}
	usual := rows(body)

	sort := func(folder, order, back string, cookies map[string]string) *http.Response {
		res, _ := submit(t, h, http.MethodPost, "/ng/d/"+folder+"/tri", cookies,
			url.Values{"csrf": {tokenTest}, "tri": {order}, "retour": {back}}, nil)
		return res
	}
	res := sort("2", "subjAsc", "/ng/d/2/m/1?f=nonlu&debut=50", conv)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/d/2/m/1?f=nonlu" {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if o, _ := account.FolderOrder(t.Context(), "2"); o != "subjAsc" {
		t.Errorf("ordre gardé : %s", o)
	}
	_, body = submit(t, h, http.MethodGet, "/ng/d/2", conv, nil, nil)
	if _, selected = menuOf(body); selected != "subjAsc" || !strings.Contains(body, `class="tri-bouton on" title="Trier : Objet, de A à Z"`) {
		t.Errorf("menu après le tri : %s", selected)
	}
	sorted := rows(body)
	var subjects []string
	for _, m := range subjectOfRow.FindAllStringSubmatch(body, -1) {
		subjects = append(subjects, mail.Fold(html.UnescapeString(m[1])))
	}
	if slices.Equal(sorted, usual) || !slices.IsSorted(subjects) || len(sorted) != len(usual) {
		t.Errorf("liste par objet : %v\n%v", sorted, subjects)
	}
	// The unread first, as Zimbra's server puts them, the rest by date.
	if res := sort("2", "readAsc", "", conv); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	_, body = submit(t, h, http.MethodGet, "/ng/d/2", conv, nil, nil)
	var unread []bool
	for _, m := range rowClass.FindAllStringSubmatch(body, -1) {
		unread = append(unread, m[1] != "")
	}
	if i := slices.Index(unread, false); i <= 0 || slices.Contains(unread[i:], true) {
		t.Errorf("non lus d'abord : %v", unread)
	}
	// Another folder keeps its own order.
	if o, _ := account.FolderOrder(t.Context(), "5"); !o.Usual() {
		t.Errorf("envoyés : %s", o)
	}

	// Refused: an order a conversation cannot take, a list that keeps none, an unknown one.
	for _, c := range [][2]string{{"2", "nameAsc"}, {"flag", "dateAsc"}, {"t-1", "dateAsc"}, {"2", "readDesc"}, {"2", "dateDesc;"}} {
		if res := sort(c[0], c[1], "", conv); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%v : %d", c, res.StatusCode)
		}
	}
	// Nothing is kept without the form's token.
	if res, _ := submit(t, h, http.MethodPost, "/ng/d/5/tri", conv, url.Values{"tri": {"subjAsc"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
	if o, _ := account.FolderOrder(t.Context(), "5"); !o.Usual() {
		t.Errorf("écrit sans jeton : %s", o)
	}
	// The way back stays in the folder.
	for _, back := range []string{"https://ailleurs.exemple/ng/d/2", "//ailleurs.exemple/ng/d/2", "/ng/d/5/m/3", "/ng/d/2/m/../../5", "/ng/d/2/m/%2e%2e/%2e%2e/5", "/ng/d/23"} {
		if res := sort("2", "dateAsc", back, conv); res.Header.Get("Location") != "/ng/d/2" {
			t.Errorf("%s : %s", back, res.Header.Get("Location"))
		}
	}
}

// By message, the menu adds the sender and the size; the sent are sorted by recipient. An order
// kept by message that a conversation cannot take leaves the conversations in the usual order.
func TestSortByMessage(t *testing.T) {
	account, h := serverAccount(t)
	byMessage := map[string]string{cookieView: "message", cookieCSRF: tokenTest}
	_, body := submit(t, h, http.MethodGet, "/ng/d/2", byMessage, nil, nil)
	if offered, _ := menuOf(body); !slices.Contains(offered, "nameAsc") || !slices.Contains(offered, "sizeDesc") || slices.Contains(offered, "rcptAsc") {
		t.Errorf("réception par message : %v", offered)
	}
	_, body = submit(t, h, http.MethodGet, "/ng/d/5", byMessage, nil, nil)
	if offered, _ := menuOf(body); !slices.Contains(offered, "rcptAsc") || slices.Contains(offered, "nameAsc") {
		t.Errorf("envoyés par message : %v", offered)
	}
	res, _ := submit(t, h, http.MethodPost, "/ng/d/2/tri", byMessage, url.Values{"csrf": {tokenTest}, "tri": {"nameAsc"}}, nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	_, body = submit(t, h, http.MethodGet, "/ng/d/2", byMessage, nil, nil)
	if _, selected := menuOf(body); selected != "nameAsc" {
		t.Errorf("par expéditeur : %s", selected)
	}
	_, body = submit(t, h, http.MethodGet, "/ng/d/2", map[string]string{cookieView: "conversation"}, nil, nil)
	if _, selected := menuOf(body); selected != "dateDesc" || strings.Contains(body, `class="tri-bouton on"`) {
		t.Errorf("conversations après un tri par expéditeur : %s", selected)
	}
	if o, _ := account.FolderOrder(t.Context(), "2"); o != "nameAsc" {
		t.Errorf("l'ordre gardé est touché : %s", o)
	}
}

// A search, a label and the followed have no menu.
func TestSortNotOffered(t *testing.T) {
	_, h := serverAccount(t)
	for _, target := range []string{"/ng/d/flag", "/ng/d/t-rh", "/ng/recherche?q=rapport"} {
		res, body := get(t, h, target, nil)
		if res.StatusCode != http.StatusOK || strings.Contains(body, `class="tri"`) {
			t.Errorf("%s : %d, menu %v", target, res.StatusCode, strings.Contains(body, `class="tri"`))
		}
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// A list among the recipients gives its members, for the composer to put them in its place; a list
// hidden from the directory gives them to its owners only, and a longer or empty list stays a list.
func TestExpandList(t *testing.T) {
	account, h := serverAccount(t)
	expand := func(address string) (int, string) {
		res, body := get(t, h, "/ng/redaction/liste?adresse="+url.QueryEscape(address), map[string]string{"HX-Request": "true"})
		return res.StatusCode, strings.TrimSpace(body)
	}
	members := func(address string) []string {
		t.Helper()
		st, body := expand(address)
		var out []string
		if st != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil {
			t.Fatalf("%s : %d %q", address, st, body)
		}
		return out
	}
	if m := members("remplacements@exemple.fr"); len(m) != 4 || m[1] != "claire.martin@exemple.fr" {
		t.Errorf("remplacements : %v", m)
	}
	if m := members("afterwork@exemple.fr"); len(m) != 3 { // not its owner, seen in the directory
		t.Errorf("afterwork : %v", m)
	}
	for address, want := range map[string]struct {
		code int
		body string
	}{
		"direction@exemple.fr":         {http.StatusNotFound, "direction@exemple.fr n’est pas une liste de distribution."}, // hidden, not its owner
		"inconnue@exemple.fr":          {http.StatusNotFound, "inconnue@exemple.fr n’est pas une liste de distribution."},
		"pas une adresse":              {http.StatusBadRequest, "Adresse illisible."},
		"Liste <afterwork@exemple.fr>": {http.StatusBadRequest, "Adresse illisible."},
	} {
		if st, body := expand(address); st != want.code || body != want.body {
			t.Errorf("%s : %d %q", address, st, body)
		}
	}

	// A hundred members at most; none, it stays too.
	var more []string
	for i := range maxExpanded - 4 {
		more = append(more, fmt.Sprintf("membre%d@exemple.fr", i))
	}
	if err := account.ChangeMembers(t.Context(), "remplacements@exemple.fr", more, nil); err != nil {
		t.Fatal(err)
	}
	if m := members("remplacements@exemple.fr"); len(m) != maxExpanded {
		t.Errorf("cent membres : %d", len(m))
	}
	if err := account.ChangeMembers(t.Context(), "remplacements@exemple.fr", []string{"dernier@exemple.fr"}, nil); err != nil {
		t.Fatal(err)
	}
	if st, body := expand("remplacements@exemple.fr"); st != http.StatusConflict || body != "Cette liste compte plus de 100 membres : elle reste telle quelle." {
		t.Errorf("cent un membres : %d %q", st, body)
	}
	all := append(members("afterwork@exemple.fr"), more...)
	if err := account.ChangeMembers(t.Context(), "remplacements@exemple.fr", nil, append(all, "dernier@exemple.fr", "camille.bernard@exemple.fr", "claire.martin@exemple.fr", "nadia.ferreira@exemple.fr")); err != nil {
		t.Fatal(err)
	}
	if st, body := expand("remplacements@exemple.fr"); st != http.StatusConflict || body != "Cette liste n’a aucun membre : elle reste telle quelle." {
		t.Errorf("liste vide : %d %q", st, body)
	}

	// The completion says which suggestion is a list.
	_, body := get(t, h, "/ng/suggestions?q=afterwork", nil)
	if !strings.Contains(body, `data-email="afterwork@exemple.fr" data-nom="Afterwork" data-liste="1"`) {
		t.Error("suggestion sans data-liste")
	}
	if _, body = get(t, h, "/ng/suggestions?q=julien", nil); strings.Contains(body, "data-liste") {
		t.Error("une personne marquée liste")
	}
}

// membersAnswer says a list is visible, then answers its members with err, as a server whose rights
// or lists changed in between.
type membersAnswer struct {
	*demo.Store
	err error
}

func (s membersAnswer) ListMembers(context.Context, string, int, int) ([]string, bool, error) {
	return nil, false, s.err
}

// listAnswers gives DistributionList's answer, whatever the list.
type listAnswers struct {
	*demo.Store
	err error
}

func (s listAnswers) DistributionList(context.Context, string) (*mail.DistributionList, error) {
	return nil, s.err
}

// hiddenList describes afterwork as hidden from the directory, its members still given by the store:
// the front keeps them for the owners.
type hiddenList struct {
	*demo.Store
	owner bool
}

func (s hiddenList) DistributionList(ctx context.Context, address string) (*mail.DistributionList, error) {
	l, err := s.Store.DistributionList(ctx, address)
	if err == nil {
		l.HiddenInGal, l.Owner = true, s.owner
	}
	return l, err
}

// A list hidden from the directory, to one who does not own it, or one the server refuses, answers
// byte for byte as an address that is no list: neither its members nor its existence are told.
func TestExpandListIndistinguishable(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	answer := func(store mail.Store) (int, string, string) {
		t.Helper()
		s, err := New(store, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		res, body := get(t, s.Handler(), "/ng/redaction/liste?adresse=afterwork%40exemple.fr", map[string]string{"HX-Request": "true"})
		return res.StatusCode, res.Header.Get("Content-Type"), body
	}
	st, ct, absent := answer(listAnswers{demo.New(now), mail.ErrNotFound})
	if st != http.StatusNotFound || absent != "afterwork@exemple.fr n’est pas une liste de distribution.\n" {
		t.Fatalf("absente : %d %q", st, absent)
	}
	for name, store := range map[string]mail.Store{
		"cachée":           hiddenList{demo.New(now), false},
		"liste refusée":    listAnswers{demo.New(now), mail.ErrRefused},
		"compte inconnu":   listAnswers{demo.New(now), mail.ErrUnknown},
		"membres refusés":  membersAnswer{demo.New(now), mail.ErrRefused},
		"membres absents":  membersAnswer{demo.New(now), mail.ErrNotFound},
		"membres inconnus": membersAnswer{demo.New(now), mail.ErrUnknown},
	} {
		if st2, ct2, body := answer(store); st2 != st || ct2 != ct || body != absent {
			t.Errorf("%s : %d %q %q", name, st2, ct2, body)
		}
	}
	// Its owner gets the members.
	if st, _, body := answer(hiddenList{demo.New(now), true}); st != http.StatusOK || !strings.Contains(body, "sarah.benali@exemple.fr") {
		t.Errorf("propriétaire : %d %q", st, body)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// refusingSearch is a source that has no filter for what the search asks.
type refusingSearch struct{ *demo.Store }

func (refusingSearch) Search(context.Context, string, int) ([]mail.Conversation, error) {
	return nil, mail.ErrNotOffered
}

// A search the source cannot make is the page of the search, with its query and a sentence, never a page of its own.
func TestASearchTheSourceCannotMakeSaysSoOnTheSearchPage(t *testing.T) {
	account, _ := serverAccount(t)
	h := serverWith(t, refusingSearch{account})
	res, body := get(t, h, "/ng/recherche?q=is%3Aunread", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Cette recherche ne peut pas se faire ici") || !strings.Contains(body, `value="is:unread"`) || strings.Contains(body, "Nothing here for now") {
		t.Errorf("%d : %.300s", res.StatusCode, body)
	}
	if strings.Contains(body, "Ceci n’est pas offert") || strings.Contains(body, "not offered to this account") {
		t.Error("la page nue des recherches refusées")
	}
}

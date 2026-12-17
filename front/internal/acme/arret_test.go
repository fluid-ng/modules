// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// cut speaks for the agent's stop only once Base has ended, and only of a call cut by it: a cancel
// while the agent lives, or another error once it ends, keeps its own words.
func TestCut(t *testing.T) {
	ended, end := context.WithCancel(context.Background())
	end()
	canceled := fmt.Errorf("the authority does not answer: %w", context.Canceled)
	notSent := fmt.Errorf("geste : %w", &NotSent{Gesture: "deployer", Err: context.Canceled})
	for _, c := range []struct {
		name string
		base context.Context
		err  error
		want string // "" : not the stop's words
	}{
		{"sans Base", nil, canceled, ""},
		{"Base vivante", context.Background(), canceled, ""},
		{"Base vivante, geste", context.Background(), notSent, ""},
		{"autre erreur", ended, errors.New("refus de l'autorité"), ""},
		{"délai", ended, fmt.Errorf("x : %w", context.DeadlineExceeded), ""},
		{"geste en retard", ended, &NotSent{Gesture: "deployer", Err: context.DeadlineExceeded}, ""},
		{"étape coupée", ended, canceled, "the agent is stopping: the step under way is cut, and nothing follows"},
		{"geste coupé", ended, notSent, "the agent is stopping: the \"deployer\" gesture did not leave, and nothing follows"},
	} {
		a := &Agent{Base: c.base}
		ie, ok := a.cut(c.err)
		if c.want == "" {
			if ok || ie != nil {
				t.Errorf("%s : %v, %v", c.name, ie, ok)
			}
			continue
		}
		if !ok || ie == nil || ie.status != http.StatusServiceUnavailable || ie.reason != ReasonStop || ie.Error() != c.want {
			t.Errorf("%s : %+v, %v", c.name, ie, ok)
		}
		if ie != nil && strings.Contains(ie.Error(), "context canceled") {
			t.Errorf("%s : les mots de l'appel coupé : %q", c.name, ie.Error())
		}
	}
}

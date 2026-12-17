// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// loginRules: the front's limits on login attempts (httpsec.LoginLimiter).
var loginRules = httpsec.Rules{
	Pair:    httpsec.Rule{Limit: 5, Window: 15 * time.Minute},
	Address: httpsec.Rule{Limit: 20, Window: 15 * time.Minute},
	Account: httpsec.Rule{Limit: 50, Window: time.Hour},
}

// maxLoginEntries keeps spraying from filling the memory.
const maxLoginEntries = 100_000

func newLoginLimiter(now func() time.Time) *httpsec.LoginLimiter {
	return httpsec.NewLoginLimiter(loginRules, maxLoginEntries, now)
}

// signedNames remembers, for each form of a name that opened a session here, the account the server
// opened (the id in its token, see accountKey): an alias, an old address or the name without its
// domain then count with the account itself, once that form has signed in here. A form never seen
// counts on its own.
type signedNames struct {
	mu  sync.Mutex
	ids map[string]string
}

// maxNames bounds the forms kept: past it, a new one pushes out one already there.
const maxNames = 100_000

func nameForm(account string) string { return strings.ToLower(strings.TrimSpace(account)) }

func (n *signedNames) learn(account, id string) {
	form := nameForm(account)
	if form == "" || id == "" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ids == nil {
		n.ids = map[string]string{}
	}
	if _, known := n.ids[form]; !known && len(n.ids) >= maxNames {
		for k := range n.ids {
			delete(n.ids, k)
			break
		}
	}
	n.ids[form] = id
}

func (n *signedNames) of(account string) (string, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	id, ok := n.ids[nameForm(account)]
	return id, ok
}

// limitName is the name an attempt counts under: the account a form opened before, or the form.
func (s *Server) limitName(account string) string {
	if id, ok := s.names.of(account); ok {
		return "#" + id
	}
	return account
}

// learnName ties a form of a name to the account its session's token opened.
func (s *Server) learnName(account, token string) {
	if id, ok := s.tokenAccount(token); ok {
		s.names.learn(account, id)
	}
}

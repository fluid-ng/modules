// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import "sync"

// What one account may hold at once, and the whole front. Beyond, the request gets a 429 at once.
const (
	// maxStreams: event streams (events.go). Each holds a goroutine and a wait on the server. The
	// interface keeps one per browser, or two: room for a few browsers. Tabs beyond it only lose
	// their live updates.
	maxStreams    = 12
	maxAllStreams = 4096

	// maxUploads: raw bodies sent to the server (an attachment, a file, a new version). The composer
	// sends the files of a drop side by side.
	maxUploads    = 16
	maxAllUploads = 512

	// maxImports: archive imports (tgz.go), up to 2 GB each, which the server reads as they come.
	maxImports    = 1
	maxAllImports = 4
)

// holds counts what each account holds at once, under a bound per account and one for the whole
// front.
type holds struct {
	perAccount, total int

	mu   sync.Mutex
	open map[string]int
	sum  int
}

func newHolds(perAccount, total int) *holds {
	return &holds{perAccount: perAccount, total: total, open: map[string]int{}}
}

// take holds one more for key, if both bounds allow it.
func (h *holds) take(key string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.open[key] >= h.perAccount || h.sum >= h.total {
		return false
	}
	h.open[key]++
	h.sum++
	return true
}

// give gives back what take held.
func (h *holds) give(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.open[key] <= 0 {
		return
	}
	h.sum--
	if h.open[key]--; h.open[key] == 0 {
		delete(h.open, key)
	}
}

// accountKey names the account behind a session's token, for what counts per account: the
// account Zimbra wrote in the token, when the source can read it, or else the token itself. A
// token is the front's own: it opened its seal (require).
func (s *Server) accountKey(token string) string {
	if id, ok := s.tokenAccount(token); ok {
		return "compte " + id
	}
	return "jeton " + token
}

// tokenAccount is the account the server wrote in a token, when the source can read it.
func (s *Server) tokenAccount(token string) (string, bool) {
	if t, ok := s.auth.(interface {
		TokenAccount(string) (string, bool)
	}); ok {
		return t.TokenAccount(token)
	}
	return "", false
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// serverSessionID is the form of what a source gives to take its wait up again, and the browser gives back: a Zimbra session
// id (letters and digits), or the state of the core's account, « Email:s12,Mailbox:s12,… », which has colons and commas.
// Bounded, and with no character that could end a line of an event.
var serverSessionID = regexp.MustCompile(`^[0-9A-Za-z_:,.-]{1,512}$`)

// retryAfterFailure spaces out attempts while the server cannot be reached.
const retryAfterFailure = 10 * time.Second

// eventPace is the shortest time between two waits. Zimbra keeps five sessions per account: beyond
// that they push each other out, each wait answers at once, and this loop would hammer the server.
const eventPace = 2 * time.Second

// events tells the browser when the mailbox changes (server-sent events). It carries no data, only
// the news: the browser then asks for what it shows, by the usual routes. Each pause writes a
// comment, so that a closed connection is noticed.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	key := s.accountKey(mail.Token(ctx))
	if !s.streams.take(key) {
		http.Error(w, lang(r).T("Too many streams open."), http.StatusTooManyRequests)
		return
	}
	defer s.streams.give(key)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // a buffering proxy would hold the news back
	send := func(text string) bool {
		if _, err := io.WriteString(w, text); err != nil {
			return false
		}
		return http.NewResponseController(w).Flush() == nil
	}
	if !send(": ready\n\n") {
		return
	}
	news := newsOf{s: s}
	if n, err := s.store.InboxUnread(ctx); err == nil {
		news.unread = n
		if !send(news.event(nil)) {
			return
		}
	}
	// Each page opens this stream. Picking up the server session the last page used avoids a new
	// session each time, whose first answer carries the whole folder tree.
	var state mail.WaitState
	if id := r.URL.Query().Get("session"); serverSessionID.MatchString(id) {
		state.Session = id
	}
	known := state.Session
	for {
		started := s.now()
		changed, err := s.store.WaitForChange(ctx, &state)
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, mail.ErrSession):
			send("event: end\ndata: session\n\n")
			return
		case errors.Is(err, mail.ErrTooManyStreams):
			// This tab goes without live news; the others have them. Said once, and not tried again.
			send("event: end\ndata: streams\n\n")
			return
		case err != nil:
			s.log.Info("waiting for changes failed", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(retryAfterFailure):
			}
			continue
		}
		text := ": still here\n\n"
		if changed {
			text = "event: change\ndata: 1\n\n"
		}
		if state.Session != known {
			known = state.Session
			text += "event: session\ndata: " + known + "\n\n"
		}
		text += news.of(ctx, &state)
		if !send(text) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.eventPace - s.now().Sub(started)):
		}
	}
}

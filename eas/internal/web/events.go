package web

import (
	"errors"
	"io"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// serverSessionID is the form of a Zimbra session id: it comes back from the browser.
var serverSessionID = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}$`)

// retryAfterFailure spaces out attempts while the server cannot be reached.
const retryAfterFailure = 10 * time.Second

// eventPace is the shortest time between two waits. Zimbra keeps five sessions per account: beyond
// that they push each other out, each wait answers at once, and this loop would hammer the server.
const eventPace = 2 * time.Second

// maxStreams bounds the streams of a session: each holds a goroutine and a wait on the server, and
// Zimbra keeps five sessions per account. It leaves room for a few tabs; those beyond it only lose
// their live updates.
const maxStreams = 8

// streamCount counts the open streams of each session.
type streamCount struct {
	mu   sync.Mutex
	open map[string]int
}

func (c *streamCount) hold(session string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open == nil {
		c.open = map[string]int{}
	}
	if c.open[session] >= maxStreams {
		return false
	}
	c.open[session]++
	return true
}

func (c *streamCount) release(session string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open[session]--; c.open[session] <= 0 {
		delete(c.open, session)
	}
}

// events tells the browser when the mailbox changes (server-sent events). It carries no data, only
// the news: the browser then asks for what it shows, by the usual routes. Each pause writes a
// comment, so that a closed connection is noticed.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.streams.hold(mail.Token(ctx)) {
		http.Error(w, "trop de flux ouverts", http.StatusTooManyRequests)
		return
	}
	defer s.streams.release(mail.Token(ctx))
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

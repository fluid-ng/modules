// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// pause is how often the core says it is still there, in seconds (it keeps it between 10 and 600): a wait returns at each,
// as Zimbra's returns when its own wait runs out.
const pause = 30

// WaitForChange waits for the mailbox to change, on the event source of the core (RFC 8620, 7.3), and says whether it did or
// whether a pause is due. The core numbers its events by the whole state of the account, and says at once what changed
// since the state a client gives back (Last-Event-ID); a connection without one is told nothing. So the first wait takes
// the state: it asks with an id that is none, which the core answers by the state at once, and keeps it in state.Session,
// where the page keeps it for its next waits. A wait then never leaves a change between two of them.
//
// The core keeps eight sources open at most for an account, and the front's own limit of streams (twelve) is not under it:
// beyond, the core says no, and that is ErrTooManyStreams, the end of the live news of that tab, not a failure.
//
// What Zimbra's wait brings besides the change itself (the unread messages that arrived, the count of the inbox) is
// not given: the page asks for it.
func (s *Store) WaitForChange(ctx context.Context, state *mail.WaitState) (bool, error) {
	j, t, err := s.jmapSession(ctx)
	if err != nil {
		return false, err
	}
	if j.EventSourceURL == "" {
		return false, mail.ErrNotOffered
	}
	if state == nil {
		state = &mail.WaitState{}
	}
	types := "Email,Mailbox,Thread"
	if state.Agenda && j.calendarsOffered() {
		types += ",CalendarEvent,Calendar" // the events of the calendar, for the page that shows them
	}
	if state.Session == "" {
		// An id the core does not know: it answers with the state as it is, and closes (closeafter=state).
		ev, id, err := s.stream(ctx, j, t, "none", types)
		if err != nil {
			return false, err
		}
		if ev != "state" || id == "" {
			return false, mail.ErrUnreached
		}
		state.Session = id
	}
	ev, id, err := s.stream(ctx, j, t, state.Session, types)
	if err != nil {
		return false, err
	}
	if ev == "state" {
		if id != "" {
			state.Session = id
		}
		return true, nil
	}
	return false, nil
}

// stream opens the event source with the last id the client saw, and gives the first event that comes: its name and its
// id. A ping has none.
func (s *Store) stream(ctx context.Context, j *jmapSession, t, last, types string) (event, id string, err error) {
	r := strings.NewReplacer("{types}", url.QueryEscape(types), "{closeafter}", "state", "{ping}", "30")
	resp, err := s.c.open(ctx, pathOf(r.Replace(j.EventSourceURL)), t, map[string]string{"Last-Event-ID": last})
	if err != nil {
		var ref *Refusal
		if errors.As(err, &ref) && ref.Status == http.StatusTooManyRequests {
			return "", "", mail.ErrTooManyStreams
		}
		return "", "", jmapError(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "": // the end of an event
			if event == "state" || event == "ping" {
				return event, id, nil
			}
			event, id = "", ""
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "id:"):
			id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		}
	}
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	// A stream that ends with no event is a core that closed it: an error, which the page waits out, not a pause that
	// would come again at once.
	return "", "", mail.ErrUnreached
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	defaultWindow = 100
	maxWindow     = 512
)

// sync answers Sync. A client that waits (Wait, HeartbeatInterval) gets an empty response straight
// away: it then goes on to Ping.
func (s *Server) sync(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageAirSync
	if rq.doc == nil || rq.doc.Find("Partial") != nil {
		return wbxml.E(p, "Sync", e(p, "Status", "13")), nil // as in SOGo: no light request
	}
	a, write, release, err := s.store.Open(rq.owner, rq.device)
	if err != nil {
		return nil, err
	}
	defer release()

	cols := rq.doc.FindAll("Collection")
	if len(cols) == 0 {
		return nil, nil
	}
	if len(cols) > maxCollections {
		return nil, errTooMany
	}
	var outputs []wbxml.Node
	change := false
	budget := s.MaxResponseSize
	for _, col := range cols {
		n, changed, err := s.collection(rq.ctx, a, rq.who, col, &budget)
		if err != nil {
			// The collections already served keep their state: their old key can still be replayed.
			_ = write()
			return nil, err
		}
		change = change || changed
		if n != nil {
			outputs = append(outputs, n)
		}
	}
	if err := write(); err != nil {
		return nil, err
	}
	if !change {
		return nil, nil
	}
	return wbxml.E(p, "Sync", wbxml.E(p, "Collections", outputs...)), nil
}

func readOptions(col *wbxml.Element, o Options) Options {
	prefs := col.FindAll("BodyPreference")
	if t := text(col, "MIMESupport"); t != "" {
		o.MIMESupport = t
	}
	if t := text(col, "MIMETruncation"); t != "" {
		o.MIMETruncation = t
	}
	if t := text(col, "FilterType"); t != "" {
		o.Filter = t
	}
	if len(prefs) > 0 {
		// SOGo keeps the last preference: a client ends with its richest type.
		last := prefs[len(prefs)-1]
		o.Body = text(last, "Type")
		o.Truncation, _ = strconv.Atoi(text(last, "TruncationSize"))
	}
	if o.Body == "" {
		o.Body = "1"
	}
	return o
}

// withoutMIME applies the rule of SOGo for Sync: MIME only goes out if the client asks for it with
// MIMESupport. ItemOperations serves the type asked for.
func withoutMIME(o Options) Options {
	if o.Body == "4" && o.MIMESupport != "2" {
		o.Body = "2"
	}
	return o
}

func collectionResponse(class, id, key, status string, extra ...wbxml.Node) *wbxml.Element {
	p := wbxml.PageAirSync
	n := []wbxml.Node{e(p, "Class", class), e(p, "SyncKey", key), e(p, "CollectionId", id), e(p, "Status", status)}
	return wbxml.E(p, "Collection", append(n, extra...)...)
}

// collection handles a folder. The returned element may be nil, and the boolean says if the device
// must get a response.
func (s *Server) collection(ctx context.Context, a *Device, who identity, col *wbxml.Element, budget *int) (*wbxml.Element, bool, error) {
	p := wbxml.PageAirSync
	id, key := text(col, "CollectionId"), text(col, "SyncKey")
	class := classOf(a.Folders[id].Type)
	if a.Folders[id] == (Folder{}) {
		return collectionResponse(class, id, key, "12"), true, nil // stale hierarchy: FolderSync first
	}

	c := a.Collections[id]
	if key == "0" {
		c = &Collection{Snapshot: Snapshot{Key: "1", Known: map[string]string{}}}
		c.Options = withoutMIME(readOptions(col, Options{}))
		a.Collections[id] = c
		return collectionResponse(class, id, c.Key, "1"), true, nil
	}
	switch {
	case c == nil:
		return collectionResponse(class, id, "0", "3"), true, nil
	case key == c.Key:
		c.Prev = nil // the device received the previous response
	case c.Prev != nil && key == c.Prev.Key:
		c.Snapshot, c.Prev = *c.Prev, nil // it lost it: start again from before
	default:
		delete(a.Collections, id)
		return collectionResponse(class, id, "0", "3"), true, nil
	}

	c.class, c.who = class, who

	options := withoutMIME(readOptions(col, c.Options))
	// A client often announces its options only after the first Sync: as long as nothing has gone
	// out, they change nothing.
	if options.Filter != c.Options.Filter && c.Token != "" {
		// The POC cannot remove messages that left the period (SoftDelete): everything starts over.
		delete(a.Collections, id)
		return collectionResponse(class, id, "0", "3"), true, nil
	}
	c.Options = options
	before := c.Snapshot.clone()

	// A failure puts back the state from before: the device replays its key, and nothing it did not
	// receive passes for known. Its commands replay without harm.
	responses, err := s.clientCommands(ctx, c, col, budget)
	if err != nil {
		c.Snapshot = before
		return nil, false, err
	}

	var commands []wbxml.Node
	if len(responses) == 0 && (col.Find("GetChanges") == nil || text(col, "GetChanges") != "0") {
		commands, err = s.changes(ctx, c, id, windowSize(col), budget)
		switch {
		case errors.Is(err, ErrResync):
			delete(a.Collections, id)
			return collectionResponse(class, id, "0", "3"), true, nil
		case errors.Is(err, mail.ErrNotFound):
			c.Snapshot = before
			return collectionResponse(class, id, key, "12"), true, nil
		case err != nil:
			c.Snapshot = before
			return nil, false, err
		}
	}
	if len(responses) == 0 && len(commands) == 0 && len(c.Pending) == 0 {
		return collectionResponse(class, id, c.Key, "1"), false, nil
	}

	c.Prev = &before
	c.Key = nextKey(c.Key)
	var extra []wbxml.Node
	if len(c.Pending) > 0 {
		extra = append(extra, wbxml.E(p, "MoreAvailable"))
	}
	if len(responses) > 0 {
		extra = append(extra, wbxml.E(p, "Responses", responses...))
	}
	if len(commands) > 0 {
		extra = append(extra, wbxml.E(p, "Commands", commands...))
	}
	s.logger.Info("eas: collection", "id", id, "class", class, "key", c.Key, "filter", c.Options.Filter, "commands", len(commands), "responses", len(responses), "pending", len(c.Pending))
	return collectionResponse(class, id, c.Key, "1", extra...), true, nil
}

func windowSize(col *wbxml.Element) int {
	n, _ := strconv.Atoi(text(col, "WindowSize"))
	if n <= 0 || n > maxWindow {
		return defaultWindow
	}
	return n
}

// clientCommands applies what the device changed, and notes the result in Known: the next delta
// will report these changes, and they must not be sent back to it.
func (s *Server) clientCommands(ctx context.Context, c *Collection, col *wbxml.Element, budget *int) ([]wbxml.Node, error) {
	cmds := col.Find("Commands")
	if cmds == nil {
		return nil, nil
	}
	p := wbxml.PageAirSync
	var out []wbxml.Node
	for _, n := range cmds.Children {
		el, ok := n.(*wbxml.Element)
		if !ok {
			continue
		}
		id := text(el, "ServerId")
		s.logger.Info("eas: client command", "collection", text(col, "CollectionId"), "class", c.class, "command", el.Name, "id", id)
		if c.class == classCalendar {
			if n, err := s.calendarClientCommand(ctx, c, text(col, "CollectionId"), el, id); err != nil {
				return nil, err
			} else if n != nil {
				out = append(out, n)
			}
			continue
		}
		switch el.Name {
		case "Change":
			status, err := s.applyChange(ctx, c, id, el)
			if err != nil {
				return nil, err
			}
			out = append(out, wbxml.E(p, "Change", e(p, "ServerId", id), e(p, "Status", status)))
		case "Delete":
			// Always to the trash, even with DeletesAsMoves at 0: the POC destroys nothing.
			if err := s.src.Trash(ctx, id); err != nil && !errors.Is(err, mail.ErrNotFound) {
				return nil, err
			}
			delete(c.Known, id)
			c.Pending = slices.DeleteFunc(c.Pending, func(ch Change) bool { return ch.ID == id })
			out = append(out, wbxml.E(p, "Delete", e(p, "ServerId", id), e(p, "Status", "1")))
		case "Add":
			// No email is added by Sync before EAS 16.
			out = append(out, wbxml.E(p, "Add", e(p, "ClientId", text(el, "ClientId")), e(p, "Status", "6")))
		case "Fetch":
			if *budget <= 0 {
				out = append(out, wbxml.E(p, "Fetch", e(p, "ServerId", id), e(p, "Status", "5")))
				continue
			}
			m, err := s.src.Message(ctx, id)
			if errors.Is(err, mail.ErrNotFound) || errors.Is(err, ErrMessage) {
				out = append(out, wbxml.E(p, "Fetch", e(p, "ServerId", id), e(p, "Status", "8")))
				continue
			}
			if err != nil {
				return nil, err
			}
			o := c.Options
			o.Truncation, o.MIMETruncation = 0, "" // Fetch asks for exactly what a response truncated
			d, err := messageData(ctx, s.src, m, o)
			if err != nil {
				return nil, err
			}
			*budget -= weight(d)
			out = append(out, wbxml.E(p, "Fetch", e(p, "ServerId", id), e(p, "Status", "1"), wbxml.E(p, "ApplicationData", d...)))
		}
	}
	return out, nil
}

func (s *Server) applyChange(ctx context.Context, c *Collection, id string, el *wbxml.Element) (string, error) {
	var read, flagged *bool
	if r := el.Find("Read"); r != nil {
		v := string(contentOf(r)) == "1"
		read = &v
	}
	if f := el.Find("Flag"); f != nil {
		// An empty Flag removes the flag (SOGo: HTC Desire).
		v := text(f, "FlagStatus") == "2"
		flagged = &v
	}
	err := s.src.Mark(ctx, id, read, flagged)
	if errors.Is(err, mail.ErrNotFound) {
		return "8", nil
	}
	if err != nil {
		return "", err
	}
	m, err := s.src.Message(ctx, id)
	if errors.Is(err, mail.ErrNotFound) || errors.Is(err, ErrMessage) {
		return "8", nil
	}
	if err != nil {
		return "", err
	}
	if _, known := c.Known[id]; known {
		c.Known[id] = stateOf(m)
	}
	return "1", nil
}

// changes collects the delta when the queue is empty, then empties it up to the window size, or up
// to the budget of the response: a long message counts for more than a window line.
func (s *Server) changes(ctx context.Context, c *Collection, id string, size int, budget *int) ([]wbxml.Node, error) {
	p := wbxml.PageAirSync
	if len(c.Pending) == 0 {
		delta, err := s.src.Changes(ctx, id, c.Token, filterStart(c.Options.Filter))
		if err != nil {
			return nil, err
		}
		c.Token = delta.Token
		c.Pending = toSend(delta, c.Known)
	}
	var out []wbxml.Node
	for len(c.Pending) > 0 && len(out) < size && *budget > 0 {
		ch := c.Pending[0]
		c.Pending = c.Pending[1:]
		if ch.Removed {
			out = append(out, wbxml.E(p, "Delete", e(p, "ServerId", ch.ID)))
			delete(c.Known, ch.ID)
			continue
		}
		n, err := s.serverCommand(ctx, c, ch.ID)
		switch {
		case errors.Is(err, mail.ErrNotFound):
			continue // gone since the collection: the next delta will say so
		case errors.Is(err, ErrMessage):
			// Retrying it would block the folder for a single message: it stays aside.
			s.logger.Warn("eas: message skipped", "message", ch.ID, "error", err)
			continue
		case err != nil:
			return nil, err
		}
		if n != nil {
			*budget -= weight([]wbxml.Node{n})
			out = append(out, n)
		}
	}
	return out, nil
}

// serverCommand says what to send for this message, or nil if it has not changed.
func (s *Server) serverCommand(ctx context.Context, c *Collection, id string) (*wbxml.Element, error) {
	p := wbxml.PageAirSync
	if c.class == classCalendar {
		return s.appointmentCommand(ctx, c, id)
	}
	m, err := s.src.Message(ctx, id)
	if err != nil {
		return nil, err
	}
	state := stateOf(m)
	old, known := c.Known[id]
	var n *wbxml.Element
	switch {
	case known && old == state:
	case known:
		n = wbxml.E(p, "Change", e(p, "ServerId", id), wbxml.E(p, "ApplicationData",
			e(wbxml.PageEmail, "Read", boolean(!m.Unread)), flag(m.Flagged)))
	default:
		d, err := messageData(ctx, s.src, m, c.Options)
		if err != nil {
			return nil, err
		}
		n = wbxml.E(p, "Add", e(p, "ServerId", id), wbxml.E(p, "ApplicationData", d...))
	}
	c.Known[id] = state
	return n, nil
}

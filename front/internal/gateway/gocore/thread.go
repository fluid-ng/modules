// SPDX-License-Identifier: AGPL-3.0-or-later

package gocore

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// Thread reads one thread (Thread/get), then the headers of its newest core.MaxThread messages
// (Email/get), oldest first, as the core lists them (RFC 8621, 3). Two requests: the core gives no
// more than maxObjectsInGet messages at once, and a thread may have more.
//
// The core does not judge the perimeter here: each message names all its folders (Folders), and
// the tools keep those it admits, one by one, saying nothing of the others. A message left out by
// gocore is one gone between the two requests, one whose identifiers are not the core's, one that
// sits in no folder, and one the core gives as another thread's. A thread the core does not give,
// or whose messages are all left out, is ErrNotFound.
func (m *Mailbox) Thread(ctx context.Context, id string) (core.Thread, error) {
	if !validID(id) {
		return core.Thread{}, core.ErrNotFound
	}
	call, err := method("Thread/get", "t", map[string]any{"accountId": m.account.ID, "ids": []string{id}})
	if err != nil {
		return core.Thread{}, err
	}
	ans, err := m.call(ctx, call)
	if err != nil {
		return core.Thread{}, err
	}
	var threads struct {
		List []struct {
			ID       string   `json:"id"`
			EmailIDs []string `json:"emailIds"`
		} `json:"list"`
	}
	if err := json.Unmarshal(ans["t"], &threads); err != nil {
		return core.Thread{}, fmt.Errorf("%w: Thread/get: unreadable answer", core.ErrUnavailable)
	}
	if len(threads.List) != 1 || threads.List[0].ID != id {
		return core.Thread{}, core.ErrNotFound
	}
	var ids []string
	seen := map[string]bool{}
	for _, e := range threads.List[0].EmailIDs {
		if validID(e) && !seen[e] {
			seen[e] = true
			ids = append(ids, e)
		}
	}
	if len(ids) > core.MaxThread {
		ids = ids[len(ids)-core.MaxThread:]
	}
	if len(ids) == 0 {
		return core.Thread{}, core.ErrNotFound
	}
	call, err = method("Email/get", "g", map[string]any{"accountId": m.account.ID, "ids": ids,
		"properties": headerProperties})
	if err != nil {
		return core.Thread{}, err
	}
	if ans, err = m.call(ctx, call); err != nil {
		return core.Thread{}, err
	}
	var got emails
	if err := json.Unmarshal(ans["g"], &got); err != nil {
		return core.Thread{}, fmt.Errorf("%w: Email/get: unreadable answer", core.ErrUnavailable)
	}
	byID := make(map[string]*emailJ, len(got.List))
	for i := range got.List {
		byID[got.List[i].ID] = &got.List[i]
	}
	out := core.Thread{ID: id}
	for _, e := range ids {
		x := byID[e]
		if x == nil || x.ThreadID != id {
			continue
		}
		if h, ok := x.header(nil, nil); ok {
			out.Messages = append(out.Messages, h)
		}
	}
	if err := ctx.Err(); err != nil {
		return core.Thread{}, fmt.Errorf("%w: %w", core.ErrUnavailable, err)
	}
	if len(out.Messages) == 0 {
		return core.Thread{}, core.ErrNotFound
	}
	return out, nil
}

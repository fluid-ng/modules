// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"sync"
	"time"
)

// keptTTL is how long a session's value is kept: what the front changes itself is forgotten at
// once; what changes in Classic counts after this delay.
const keptTTL = time.Minute

// perSession keeps a value for each session token, keptTTL long.
type perSession[T any] struct {
	mu   sync.Mutex
	kept map[string]keptValue[T] // by session token
}

type keptValue[T any] struct {
	v     T
	until time.Time
}

func (c *perSession[T]) get(token string, now time.Time) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k, ok := c.kept[token]
	return k.v, ok && now.Before(k.until)
}

func (c *perSession[T]) put(token string, v T, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kept == nil {
		c.kept = map[string]keptValue[T]{}
	}
	for t, k := range c.kept { // the sessions gone go with their delay
		if !now.Before(k.until) {
			delete(c.kept, t)
		}
	}
	c.kept[token] = keptValue[T]{v, now.Add(keptTTL)}
}

func (c *perSession[T]) forget(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.kept, token)
}

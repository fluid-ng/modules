// SPDX-License-Identifier: AGPL-3.0-or-later

package door

import (
	"context"
	"errors"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// ownMailbox is a core's own type of mailbox, as *soapcore.Mailbox is.
type ownMailbox struct{ Mailbox }

// ownCore is a core whose Open gives its own type of mailbox: a nil one with its error.
type ownCore struct{ err error }

func (ownCore) Login(context.Context, string, []byte) (string, error)               { return "t", nil }
func (ownCore) LoginSecret(context.Context, string, string, []byte) (string, error) { return "t", nil }
func (ownCore) Logout(context.Context, string) error                                { return nil }

func (c ownCore) Open(context.Context, string, string) (*ownMailbox, error) {
	if c.err != nil {
		return nil, c.err
	}
	return &ownMailbox{}, nil
}

func (ownCore) Retire(context.Context, string, string) (core.Retirement, error) {
	return core.Retirement{Listed: true}, nil
}

// TestOf: a core whose Open gives its own type of mailbox is the door's Core. Refused, it gives no
// mailbox: a nil pointer in a Mailbox is not nil, and the door would take it for an open one.
func TestOf(t *testing.T) {
	ctx := context.Background()
	if mb, err := Of[*ownMailbox](ownCore{err: core.ErrSession}).Open(ctx, "t", "a"); mb != nil ||
		!errors.Is(err, core.ErrSession) {
		t.Errorf("refused: a mailbox %t, %v", mb != nil, err)
	}
	c := Of[*ownMailbox](ownCore{})
	if mb, err := c.Open(ctx, "t", "a"); mb == nil || err != nil {
		t.Errorf("opened: a mailbox %t, %v", mb != nil, err)
	}
	if r, err := c.Retire(ctx, "t", "n"); !r.Listed || err != nil {
		t.Errorf("retired: %+v, %v", r, err)
	}
}

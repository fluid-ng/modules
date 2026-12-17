// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"log/slog"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// quiet leaves out of the log what a source says it does not offer: that is no failure, and the page already says it. A
// line below Error whose error is mail.ErrNotOffered is not written; every other goes through. The lines that say an
// access stays alive in the account (an application that could not be removed) are written at Error, and stay.
type quiet struct{ slog.Handler }

func (q quiet) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelError {
		return q.Handler.Handle(ctx, r)
	}
	notOffered := false
	r.Attrs(func(a slog.Attr) bool {
		if err, ok := a.Value.Any().(error); ok && errors.Is(err, mail.ErrNotOffered) {
			notOffered = true
			return false
		}
		return true
	})
	if notOffered {
		return nil
	}
	return q.Handler.Handle(ctx, r)
}

func (q quiet) WithAttrs(a []slog.Attr) slog.Handler { return quiet{q.Handler.WithAttrs(a)} }
func (q quiet) WithGroup(n string) slog.Handler      { return quiet{q.Handler.WithGroup(n)} }

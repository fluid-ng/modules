// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// localeCache keeps each session's language for a little while, as the time zone is kept: a page
// asks for it at each request, and it changes when the account changes it.
type localeCache = perSession[string]

// Locale is the language of the account, zimbraPrefLocale, as GetPrefs gives the value the account
// gets: its own, or its class of service's (the front reads the effective value, never the domain's).
// "" when the account has none. A token Zimbra refuses is the session's end, mail.ErrSession; any
// other failure is "" and not kept, so that the next request asks again.
func (s *Store) Locale(ctx context.Context) (string, error) {
	token, now := mail.Token(ctx), time.Now()
	if v, ok := s.locales.get(token, now); ok {
		return v, nil
	}
	var rep struct {
		Attrs struct {
			Locale un[string] `json:"zimbraPrefLocale"`
		} `json:"_attrs"`
	}
	err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "pref": []any{map[string]any{"name": "zimbraPrefLocale"}}}, &rep)
	if errors.Is(err, mail.ErrSession) {
		return "", err
	}
	if err != nil {
		slog.Warn("account language", "err", err)
		return "", nil
	}
	s.locales.put(token, rep.Attrs.Locale.V, now)
	return rep.Attrs.Locale.V, nil
}

// WriteLocale sets the account's language, as Classic's Préférences › Général do (ModifyPrefs). The
// language read for the session is forgotten, so that the next page is written in the new one.
func (s *Store) WriteLocale(ctx context.Context, code string) error {
	defer s.locales.forget(mail.Token(ctx))
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{"zimbraPrefLocale": code}}, nil)
}

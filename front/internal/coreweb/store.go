// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// ErrNotReady: the core answered that it is not ready (unavailable). ErrBadAnswer: an answer of the core
// without what it must give.
var (
	ErrNotReady  = i18n.New("the core is not ready")
	ErrBadAnswer = i18n.New("the core's answer has no token or no end")
)

// Store is the core as a source of mail. What it does not offer yet comes from unoffered.
type Store struct {
	unoffered
	c     *Client
	sess  sessions
	hooks hookCache // the points of the plugins, by session, account and type (hooks.go)
	send  sendLocks // the sendings of one composition in flight, one at a time (see Send)

	marksRefused refusedMarks // the connections for which the log said that the core refuses the header fields of a list (importance.go)
}

// NewStore is the source that reads the core by c.
func NewStore(c *Client) *Store { return &Store{c: c} }

var (
	_ mail.Store = (*Store)(nil)
	_ mail.Auth  = (*Store)(nil)
)

// The token the front keeps is the core's, behind its end: "<end, in seconds>.<token>". The cookie of the
// session ends then (TokenExpiry), and a call uses the token alone (raw).
func wrap(token string, end time.Time) string { return strconv.FormatInt(end.Unix(), 10) + "." + token }

func raw(token string) string {
	_, t, ok := strings.Cut(token, ".")
	if !ok {
		return ""
	}
	return t
}

// TokenExpiry is the end the core gave the token, for the cookie that holds it.
func (s *Store) TokenExpiry(token string) (time.Time, bool) {
	sec, _, ok := strings.Cut(token, ".")
	if !ok {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(sec, 10, 64)
	return time.Unix(n, 0), err == nil && n > 0
}

// tokenAnswer is what the core gives for a login done: the token, and its end in RFC 3339.
type tokenAnswer struct {
	Token   string   `json:"token"`
	Expires string   `json:"expires"`
	Codes   []string `json:"codes"`
	Step    string   `json:"step"`
}

func (a tokenAnswer) session() (string, error) {
	end, err := time.Parse(time.RFC3339, a.Expires)
	if err != nil || a.Token == "" {
		return "", i18n.Errorf("%w: %w", mail.ErrUnreached, ErrBadAnswer)
	}
	return wrap(a.Token, end), nil
}

// loginError is what the front says for a refusal of the login or of its code. Anything that is not a
// refusal of the core (the core unreached) goes through.
func loginError(err error) error {
	var r *Refusal
	if !errors.As(err, &r) {
		return err
	}
	switch r.Kind {
	case "invalid", "disabled", "code":
		return mail.ErrCredentials
	case "blocked":
		return mail.ErrTooManyCodes
	case "enrol":
		return mail.ErrTwoFactorSetup
	case "step", "token", "not-enrolling":
		return mail.ErrSession
	case "unavailable":
		return i18n.Errorf("%w: %w", mail.ErrUnreached, ErrNotReady)
	}
	// The core answered: the call reached it, and the attempt stays counted.
	return err
}

// Login opens a session by the exchange: a token, or *mail.SecondFactor when the account asks for a code.
func (s *Store) Login(ctx context.Context, account, password string, _ mail.Device) (string, error) {
	var a tokenAnswer
	err := s.c.call(ctx, "POST", "/auth/login", "", map[string]string{"address": account, "password": password}, &a)
	if err != nil {
		return "", loginError(err)
	}
	if a.Step != "" && a.Token == "" {
		// A trusted device skips no code: W1c is not there, so none is offered.
		return "", &mail.SecondFactor{Token: a.Step}
	}
	return a.session()
}

// LoginCode ends a login that asked for a code. A wrong code leaves the step standing, which the core says.
func (s *Store) LoginCode(ctx context.Context, _, provisional, code string, _ bool) (string, mail.Device, error) {
	var a tokenAnswer
	err := s.c.call(ctx, "POST", "/auth/code", "", map[string]string{"step": provisional, "code": code}, &a)
	if err != nil {
		return "", mail.Device{}, loginError(err)
	}
	t, err := a.session()
	return t, mail.Device{}, err
}

// Ping asks whether the core answers: a request the exchange answers once the core is ready (503 before), and
// that has no token, so no effect.
func (s *Store) Ping(ctx context.Context) error {
	err := s.c.call(mail.WithClientIP(ctx, "127.0.0.1"), "POST", "/auth/logout", "", nil, nil)
	var r *Refusal
	if errors.As(err, &r) && r.Kind == "token" {
		return nil
	}
	return err
}

// Logout ends the token at the core. A token already ended is not an error: the core answers 204 for it.
func (s *Store) Logout(ctx context.Context, token string) error {
	if raw(token) == "" {
		return nil
	}
	err := s.c.call(ctx, "POST", "/auth/logout", raw(token), nil, nil)
	var r *Refusal
	if errors.As(err, &r) && r.Kind == "token" {
		return nil
	}
	return err
}

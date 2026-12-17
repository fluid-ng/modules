// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// token is the core's token of the open session (the front keeps it behind its end, see wrap), or ErrSession.
func token(ctx context.Context) (string, error) {
	t := raw(mail.Token(ctx))
	if t == "" {
		return "", mail.ErrSession
	}
	return t, nil
}

// accountError is what the front says for a refusal of the account's API that no gesture reads in its own way.
func accountError(err error) error {
	var r *Refusal
	if !errors.As(err, &r) {
		return err
	}
	switch r.Kind {
	case "token", "step", "not-enrolling":
		return mail.ErrSession
	case "invalid":
		return mail.ErrCredentials
	case "reauth":
		return mail.ErrReauth
	case "taken":
		return mail.ErrExistsAlready
	case "name":
		return mail.ErrNameRefused
	case "factor":
		return mail.ErrHasSecondFactor
	case "no-factor":
		return mail.ErrNoSecondFactor
	case "disabled":
		return mail.ErrSession // the account is closed: the session ends, and the sign-in says so
	case "blocked":
		return mail.ErrTooManyCodes
	case "unavailable":
		return loginError(err)
	}
	// The core answered, but not with a refusal the front knows: not an unreached call.
	return err
}

// accountInfo is GET /account: what the settings show of the password and the second factor.
type accountInfo struct {
	Password struct {
		MinLength int  `json:"minLength"`
		MaxBytes  int  `json:"maxBytes"`
		Denylist  bool `json:"denylist"`
	} `json:"password"`
	SecondFactor struct {
		Required      bool `json:"required"`
		Enabled       bool `json:"enabled"`
		RecoveryCodes int  `json:"recoveryCodes"`
	} `json:"secondFactor"`
	AppPasswords   bool `json:"appPasswords"`
	TrustedDevices bool `json:"trustedDevices"`
}

func (s *Store) account(ctx context.Context) (accountInfo, error) {
	var a accountInfo
	t, err := token(ctx)
	if err != nil {
		return a, err
	}
	if err := s.c.call(ctx, http.MethodGet, "/account", t, nil, &a); err != nil {
		return a, accountError(err)
	}
	return a, nil
}

// PasswordPolicy is the core's rule for a new password: a length, a longest in bytes, and the list of what is
// refused. The core keeps no other rule.
func (s *Store) PasswordPolicy(ctx context.Context) (mail.PasswordPolicy, error) {
	a, err := s.account(ctx)
	if err != nil {
		return mail.PasswordPolicy{}, err
	}
	return mail.PasswordPolicy{CanChange: true, MinLength: a.Password.MinLength, MaxLength: a.Password.MaxBytes,
		BlockCommon: a.Password.Denylist}, nil
}

// TwoFactor says what the account may do with the second factor. The core offers no trusted devices, nor does
// it say about ActiveSync here.
func (s *Store) TwoFactor(ctx context.Context) (mail.TwoFactor, error) {
	a, err := s.account(ctx)
	if err != nil {
		return mail.TwoFactor{}, err
	}
	return mail.TwoFactor{Available: true, Required: a.SecondFactor.Required, Enabled: a.SecondFactor.Enabled,
		AppPasswords: a.AppPasswords, PasswordNeedsCode: a.SecondFactor.Enabled, CodesMasked: true}, nil
}

// maskedCode stands for a recovery code the core keeps only as a fingerprint: it gives their number, never the
// codes.
const maskedCode = "••••••••"

// ScratchCodes gives as many masked codes as the account has left: the core cannot read them back.
func (s *Store) ScratchCodes(ctx context.Context) ([]string, error) {
	a, err := s.account(ctx)
	if err != nil {
		return nil, err
	}
	codes := make([]string, a.SecondFactor.RecoveryCodes)
	for i := range codes {
		codes[i] = maskedCode
	}
	return codes, nil
}

// NewScratchCodes replaces the recovery codes, under a recent proof (mail.ErrReauth without it).
func (s *Store) NewScratchCodes(ctx context.Context) ([]string, error) {
	t, err := token(ctx)
	if err != nil {
		return nil, err
	}
	var a struct {
		Codes []string `json:"codes"`
	}
	if err := s.c.call(ctx, http.MethodPost, "/account/recovery-codes", t, struct{}{}, &a); err != nil {
		return nil, accountError(err)
	}
	return a.Codes, nil
}

// DisableTwoFactor removes the second factor, under a recent proof (mail.ErrReauth without it).
func (s *Store) DisableTwoFactor(ctx context.Context) error {
	t, err := token(ctx)
	if err != nil {
		return err
	}
	return accountError(s.c.call(ctx, http.MethodPost, "/account/totp/remove", t, struct{}{}, nil))
}

// AppPasswords lists the application passwords of the account: their name, creation and last use.
func (s *Store) AppPasswords(ctx context.Context) ([]mail.AppPassword, error) {
	t, err := token(ctx)
	if err != nil {
		return nil, err
	}
	var a struct {
		AppPasswords []struct {
			Name     string `json:"name"`
			Created  string `json:"created"`
			LastUsed string `json:"lastUsed"`
		} `json:"appPasswords"`
	}
	if err := s.c.call(ctx, http.MethodGet, "/account/app-passwords", t, nil, &a); err != nil {
		return nil, accountError(err)
	}
	out := make([]mail.AppPassword, 0, len(a.AppPasswords))
	for _, p := range a.AppPasswords {
		c, _ := time.Parse(time.RFC3339, p.Created)
		u, _ := time.Parse(time.RFC3339, p.LastUsed)
		out = append(out, mail.AppPassword{Name: p.Name, Created: c, LastUsed: u})
	}
	return out, nil
}

// CreateAppPassword gives a password for a mail client, once, under a recent proof (mail.ErrReauth without it).
func (s *Store) CreateAppPassword(ctx context.Context, name string) (string, error) {
	t, err := token(ctx)
	if err != nil {
		return "", err
	}
	var a struct {
		Password string `json:"password"`
	}
	if err := s.c.call(ctx, http.MethodPost, "/account/app-passwords", t, map[string]string{"name": name}, &a); err != nil {
		return "", accountError(err)
	}
	return a.Password, nil
}

// RevokeAppPassword removes the application password of that name, with no proof asked.
func (s *Store) RevokeAppPassword(ctx context.Context, name string) error {
	t, err := token(ctx)
	if err != nil {
		return err
	}
	return accountError(s.c.call(ctx, http.MethodDelete, "/account/app-passwords", t, map[string]string{"name": name}, nil))
}

// TrustedDevices: the core has none (W1c), so none is counted.
func (s *Store) TrustedDevices(context.Context, string) (mail.TrustedDevices, error) {
	return mail.TrustedDevices{}, nil
}

// secretOf reads the secret of an otpauth address: the web shows it, and draws the QR code from it.
func secretOf(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	return u.Query().Get("secret")
}

// BeginTwoFactor starts the setting up of the second factor: the secret to load in the application, and the step
// that FinishTwoFactor takes. In an open session it asks the password again; for an account that must set it up
// before its first session, there is no token, and the password and the address do.
func (s *Store) BeginTwoFactor(ctx context.Context, account, password string) (string, string, error) {
	t := raw(mail.Token(ctx))
	in := map[string]string{"password": password}
	if t == "" {
		in["address"] = account
	}
	var a struct {
		URI  string `json:"uri"`
		Step string `json:"step"`
	}
	if err := s.c.call(ctx, http.MethodPost, "/account/totp/begin", t, in, &a); err != nil {
		var r *Refusal
		if errors.As(err, &r) && r.Kind == "not-enrolling" {
			return "", "", mail.ErrEnrolRefused // this account has no set-up to do before a session
		}
		return "", "", accountError(err)
	}
	secret := secretOf(a.URI)
	if secret == "" || a.Step == "" {
		return "", "", ErrBadAnswer
	}
	return secret, a.Step, nil
}

// FinishTwoFactor gives the first code. The right one gives a token that replaces the session's, and the recovery
// codes, which appear only here.
func (s *Store) FinishTwoFactor(ctx context.Context, _, provisional, code string) (string, []string, error) {
	var a tokenAnswer
	if err := s.c.call(ctx, http.MethodPost, "/account/totp/finish", raw(mail.Token(ctx)),
		map[string]string{"step": provisional, "code": code}, &a); err != nil {
		var r *Refusal
		if errors.As(err, &r) && r.Kind == "code" {
			return "", nil, mail.ErrCredentials // a wrong code leaves the step standing
		}
		return "", nil, accountError(err)
	}
	t, err := a.session()
	return t, a.Codes, err
}

// ChangePassword replaces the password of the open session's account. The core asks the code of a second factor
// with it (mail.WithCode), and ends every token of the account: the one it gives back replaces this one.
func (s *Store) ChangePassword(ctx context.Context, _, current, password string) (string, error) {
	t, err := token(ctx)
	if err != nil {
		return "", err
	}
	var a tokenAnswer
	in := map[string]string{"current": current, "new": password, "code": mail.Code(ctx)}
	if err := s.c.call(ctx, http.MethodPost, "/account/password", t, in, &a); err != nil {
		var r *Refusal
		switch {
		case errors.As(err, &r) && r.Kind == "weak":
			rule, known := weakRules[r.Rule]
			if !known {
				rule = mail.PasswordOtherRefusal
			}
			return "", &mail.PasswordRefused{Rule: rule, N: r.N}
		case errors.As(err, &r) && r.Kind == "code":
			return "", mail.ErrCode
		}
		return "", accountError(err)
	}
	return a.session()
}

// weakRules are the rules of the core, in the words of the front.
var weakRules = map[string]string{
	"short":  mail.PasswordTooShort,
	"long":   mail.PasswordTooLong,
	"name":   mail.PasswordHasUsername,
	"leaked": mail.PasswordCommon,
}

var _ mail.Reauther = (*Store)(nil)

// Reauth proves the password and the code again (the code is read only for an account with a second factor).
// The token it gives replaces the session's, and the former ends: the front keeps the new one before it plays
// the gesture again.
func (s *Store) Reauth(ctx context.Context, password, code string) (string, error) {
	t, err := token(ctx)
	if err != nil {
		return "", err
	}
	var a tokenAnswer
	if err := s.c.call(ctx, http.MethodPost, "/auth/reauth", t, map[string]string{"password": password, "code": code}, &a); err != nil {
		var r *Refusal
		if errors.As(err, &r) && r.Kind == "code" {
			return "", mail.ErrCode
		}
		return "", loginError(err)
	}
	return a.session()
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Changing the password, as Zimbra 10 does it (service/account/ChangePassword.java):
//
//   - in a session, the token goes in the header, and the server asks for the current password.
//     The change raises zimbraAuthTokenValidityValue: every token of the account dies, and the
//     answer brings the one that replaces this session's;
//   - at login, a password to change gives a token of its own (Usage.RESET_PASSWORD), which goes in
//     the body of the request, not in the header. The answer then brings no token: one logs in
//     with the new password, then the code of the second factor if the account has one.

// passwordRequest is the body both cases share.
func passwordRequest(account, current, password string) map[string]any {
	return map[string]any{"_jsns": nsAccount, "account": map[string]any{"by": "name", "_content": account},
		"oldPassword": content{current}, "password": content{password}}
}

// ChangePassword changes the password of the open session's account: see mail.Auth.
func (s *Store) ChangePassword(ctx context.Context, account, current, password string) (string, error) {
	var rep struct {
		AuthToken json.RawMessage `json:"authToken"`
	}
	if err := passwordFault(s.call(ctx, "ChangePassword", passwordRequest(account, current, password), &rep)); err != nil {
		return "", err
	}
	return valueOf(rep.AuthToken), nil
}

// ResetPassword changes a password the server holds expired: see mail.Auth. The token must be the
// one Login gave for this change: any other ends the request (ErrSession).
func (s *Store) ResetPassword(ctx context.Context, account, provisional, current, password string) error {
	if err := stepToken(provisional, usagePasswordReset); err != nil {
		return err
	}
	request := passwordRequest(account, current, password)
	request["authToken"] = content{provisional}
	return passwordFault(s.c.Call(ctx, "", "ChangePassword", request, nil))
}

// passwordFault names a refusal without the words of the server: « x is not an allowed character »
// quotes the new password, and errors end in the logs.
func passwordFault(err error) error {
	var fault *Fault
	if err == nil || !errors.As(err, &fault) {
		return err
	}
	switch fault.Code {
	case "account.AUTH_FAILED":
		return mail.ErrCredentials // the current password, or the account locked out after too many
	case "service.AUTH_REQUIRED", "service.AUTH_EXPIRED":
		return i18n.Errorf("%w (%s)", mail.ErrSession, fault.Code)
	case "smime.OPERATION_DENIED": // sic: ServiceException.OPERATION_DENIED, zimbraFeatureChangePasswordEnabled
		return i18n.Errorf("%w (%s)", mail.ErrRefused, fault.Code)
	case "account.INVALID_PASSWORD":
		return invalidPassword(fault.Args)
	case "account.PASSWORD_RECENTLY_USED":
		return &mail.PasswordRefused{Rule: mail.PasswordRecentlyUsed}
	case "account.PASSWORD_CHANGE_TOO_SOON":
		return &mail.PasswordRefused{Rule: mail.PasswordTooSoon}
	case "account.PASSWORD_LOCKED":
		return &mail.PasswordRefused{Rule: mail.PasswordLocked}
	}
	return fmt.Errorf("zimbra: ChangePasswordRequest refused: %s", fault.Code)
}

// passwordRules are the arguments of account.INVALID_PASSWORD (LdapProvisioning.checkPasswordStrength).
var passwordRules = map[string]string{
	"zimbraPasswordMinLength":               mail.PasswordTooShort,
	"zimbraPasswordMaxLength":               mail.PasswordTooLong,
	"zimbraPasswordBlockCommonEnabled":      mail.PasswordCommon,
	"zimbraPasswordMinUpperCaseChars":       mail.PasswordUpper,
	"zimbraPasswordMinLowerCaseChars":       mail.PasswordLower,
	"zimbraPasswordMinNumericChars":         mail.PasswordDigits,
	"zimbraPasswordMinPunctuationChars":     mail.PasswordPunctuation,
	"zimbraPasswordMinAlphaChars":           mail.PasswordLetters,
	"zimbraPasswordMinDigitsOrPuncs":        mail.PasswordDigitsOrPunct,
	"zimbraPasswordAllowedChars":            mail.PasswordCharacter,
	"zimbraPasswordAllowedPunctuationChars": mail.PasswordCharacter,
	"zimbraPasswordAllowUsername":           mail.PasswordHasUsername,
}

func invalidPassword(args map[string]string) error {
	for name, value := range args {
		if rule, ok := passwordRules[name]; ok {
			n, _ := strconv.Atoi(value)
			if rule == mail.PasswordCharacter || rule == mail.PasswordHasUsername || rule == mail.PasswordCommon {
				n = 0 // the value is a list of characters, or nothing
			}
			return &mail.PasswordRefused{Rule: rule, N: n}
		}
	}
	return &mail.PasswordRefused{Rule: mail.PasswordOtherRefusal}
}

// PasswordPolicy reads the rules from the account's attributes, those GetInfo gives it (accountInfo).
func (s *Store) PasswordPolicy(ctx context.Context) (mail.PasswordPolicy, error) {
	var rep struct {
		Attrs struct {
			Attrs struct {
				Enabled     string `json:"zimbraFeatureChangePasswordEnabled"`
				MinLength   whole  `json:"zimbraPasswordMinLength"`
				MaxLength   whole  `json:"zimbraPasswordMaxLength"`
				Upper       whole  `json:"zimbraPasswordMinUpperCaseChars"`
				Lower       whole  `json:"zimbraPasswordMinLowerCaseChars"`
				Letters     whole  `json:"zimbraPasswordMinAlphaChars"`
				Digits      whole  `json:"zimbraPasswordMinNumericChars"`
				Punctuation whole  `json:"zimbraPasswordMinPunctuationChars"`
				Either      whole  `json:"zimbraPasswordMinDigitsOrPuncs"`
				History     whole  `json:"zimbraPasswordEnforceHistory"`
				MinAge      whole  `json:"zimbraPasswordMinAge"`
				Common      string `json:"zimbraPasswordBlockCommonEnabled"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs"}, &rep); err != nil {
		return mail.PasswordPolicy{}, err
	}
	a := rep.Attrs.Attrs
	return mail.PasswordPolicy{CanChange: strings.EqualFold(a.Enabled, "TRUE"),
		MinLength: int(a.MinLength), MaxLength: int(a.MaxLength),
		MinUpper: int(a.Upper), MinLower: int(a.Lower), MinLetters: int(a.Letters),
		MinDigits: int(a.Digits), MinPunctuation: int(a.Punctuation), MinDigitsOrPunctuation: int(a.Either),
		History: int(a.History), MinAgeDays: int(a.MinAge), BlockCommon: strings.EqualFold(a.Common, "TRUE")}, nil
}

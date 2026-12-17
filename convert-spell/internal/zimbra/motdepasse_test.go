// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Zimbra 10 answers an expired password with a token of its own (resetPassword), which must not
// open a session.
func TestLoginGivesTheResetToken(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"Auth": fixed(map[string]any{
		"authToken": element("jeton-de-changement"), "lifetime": 300000, "resetPassword": map[string]any{"_content": "true"}})})
	token, err := s.Login(context.Background(), "c@exemple.fr", "ancien", mail.Device{})
	var reset *mail.PasswordReset
	if !errors.As(err, &reset) || token != "" {
		t.Fatalf("%q %v", token, err)
	}
	if reset.Token != "jeton-de-changement" || reset.Lifetime != 5*time.Minute {
		t.Errorf("%+v", reset)
	}
}

// In a session, the token goes in the header and the new one comes back from the answer.
func TestChangePasswordInTheSession(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ChangePassword": fixed(map[string]any{
		"authToken": element("jeton-neuf"), "lifetime": element("172800000"), "csrfToken": element("csrf")})})
	token, err := s.ChangePassword(ctxSession, "c@exemple.fr", "ancien", "nouveau")
	if err != nil || token != "jeton-neuf" {
		t.Fatalf("%q %v", token, err)
	}
	q := f.last("ChangePassword")
	if q.Token != mail.Token(ctxSession) {
		t.Errorf("jeton d'en-tête : %q", q.Token)
	}
	account, _ := q.Body["account"].(map[string]any)
	if account["by"] != "name" || account["_content"] != "c@exemple.fr" || q.Body["_jsns"] != "urn:zimbraAccount" {
		t.Errorf("compte : %v", q.Body)
	}
	if valueOfAny(q.Body["oldPassword"]) != "ancien" || valueOfAny(q.Body["password"]) != "nouveau" || q.Body["authToken"] != nil {
		t.Errorf("corps : %v", q.Body)
	}
}

// At login, the reset token goes in the body (Usage.RESET_PASSWORD), and no header token at all.
func TestResetPasswordCarriesItsToken(t *testing.T) {
	given := tokenOfStep(usagePasswordReset)
	s, f := mount(t, map[string]func(map[string]any) any{"ChangePassword": fixed(map[string]any{})})
	if err := s.ResetPassword(context.Background(), "c@exemple.fr", given, "ancien", "nouveau"); err != nil {
		t.Fatal(err)
	}
	q := f.last("ChangePassword")
	if q.Token != "" || valueOfAny(q.Body["authToken"]) != given || valueOfAny(q.Body["oldPassword"]) != "ancien" {
		t.Errorf("%q %v", q.Token, q.Body)
	}
}

// Each refusal is named; the words of the server are not kept, since one of them quotes a
// character of the new password.
func TestPasswordRefusals(t *testing.T) {
	for _, c := range []struct {
		fault argsFault
		want  error
	}{
		{argsFault{"account.INVALID_PASSWORD", "invalid password: too short", map[string]string{"zimbraPasswordMinLength": "12"}},
			&mail.PasswordRefused{Rule: mail.PasswordTooShort, N: 12}},
		{argsFault{"account.INVALID_PASSWORD", "invalid password: not enough upper case characters", map[string]string{"zimbraPasswordMinUpperCaseChars": "2"}},
			&mail.PasswordRefused{Rule: mail.PasswordUpper, N: 2}},
		{argsFault{"account.INVALID_PASSWORD", "invalid password: § is not an allowed character", map[string]string{"zimbraPasswordAllowedChars": "[a-z]"}},
			&mail.PasswordRefused{Rule: mail.PasswordCharacter}},
		{argsFault{"account.INVALID_PASSWORD", "invalid password: password contains username", map[string]string{"zimbraPasswordAllowUsername": ""}},
			&mail.PasswordRefused{Rule: mail.PasswordHasUsername}},
		{argsFault{"account.INVALID_PASSWORD", "invalid password: too common", map[string]string{"zimbraPasswordBlockCommonEnabled": ""}},
			&mail.PasswordRefused{Rule: mail.PasswordCommon}},
		{argsFault{"account.INVALID_PASSWORD", "invalid password: something new", nil}, &mail.PasswordRefused{Rule: mail.PasswordOtherRefusal}},
		{argsFault{"account.PASSWORD_RECENTLY_USED", "password recently used", nil}, &mail.PasswordRefused{Rule: mail.PasswordRecentlyUsed}},
		{argsFault{"account.PASSWORD_CHANGE_TOO_SOON", "too soon", nil}, &mail.PasswordRefused{Rule: mail.PasswordTooSoon}},
		{argsFault{"account.PASSWORD_LOCKED", "locked", nil}, &mail.PasswordRefused{Rule: mail.PasswordLocked}},
	} {
		s, _ := mount(t, map[string]func(map[string]any) any{"ChangePassword": fixed(c.fault)})
		_, err := s.ChangePassword(ctxSession, "c@exemple.fr", "ancien", "nouveau§")
		var got *mail.PasswordRefused
		if !errors.As(err, &got) || *got != *c.want.(*mail.PasswordRefused) {
			t.Errorf("%s : %v", c.fault.reason, err)
		}
		if strings.Contains(err.Error(), "§") || strings.Contains(err.Error(), c.fault.reason) {
			t.Errorf("les mots du serveur restent : %v", err)
		}
	}
	for code, want := range map[string]error{"account.AUTH_FAILED": mail.ErrCredentials, "service.AUTH_EXPIRED": mail.ErrSession,
		"smime.OPERATION_DENIED": mail.ErrRefused} {
		s, _ := mount(t, map[string]func(map[string]any) any{"ChangePassword": fixed(namedFault{code, "nouveau§ refusé"})})
		_, err := s.ChangePassword(ctxSession, "c@exemple.fr", "ancien", "nouveau§")
		if !errors.Is(err, want) || strings.Contains(err.Error(), "§") {
			t.Errorf("%s : %v", code, err)
		}
		if err := s.ResetPassword(context.Background(), "c@exemple.fr", tokenOfStep(usagePasswordReset), "ancien", "nouveau§"); !errors.Is(err, want) {
			t.Errorf("%s à la connexion : %v", code, err)
		}
	}
	s, _ := mount(t, map[string]func(map[string]any) any{"ChangePassword": fixed(namedFault{"service.FAILURE", "nouveau§ cassé"})})
	if _, err := s.ChangePassword(ctxSession, "c@exemple.fr", "ancien", "nouveau§"); err == nil || strings.Contains(err.Error(), "§") || !strings.Contains(err.Error(), "service.FAILURE") {
		t.Errorf("faute inconnue : %v", err)
	}
}

// GetInfo gives the rules as strings, booleans in capitals.
func TestPasswordPolicy(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": map[string]any{
		"zimbraFeatureChangePasswordEnabled": "TRUE", "zimbraPasswordMinLength": "12", "zimbraPasswordMaxLength": "64",
		"zimbraPasswordMinUpperCaseChars": "1", "zimbraPasswordMinNumericChars": "2", "zimbraPasswordMinDigitsOrPuncs": "0",
		"zimbraPasswordEnforceHistory": "5", "zimbraPasswordMinAge": "1", "zimbraPasswordBlockCommonEnabled": "TRUE"}}})})
	p, err := s.PasswordPolicy(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	want := mail.PasswordPolicy{CanChange: true, MinLength: 12, MaxLength: 64, MinUpper: 1, MinDigits: 2, History: 5, MinAgeDays: 1, BlockCommon: true}
	if p != want {
		t.Errorf("%+v", p)
	}
	if f.last("GetInfo").Body["sections"] != "attrs" {
		t.Error("GetInfo sans sections : il lirait toute la boîte")
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": map[string]any{
		"zimbraFeatureChangePasswordEnabled": "FALSE"}}})})
	if p, _ = s.PasswordPolicy(ctxSession); p.CanChange {
		t.Error("FALSE lu comme TRUE")
	}
}

// valueOfAny reads an element as the test server decoded it.
func valueOfAny(v any) string {
	if m, ok := v.(map[string]any); ok {
		s, _ := m["_content"].(string)
		return s
	}
	s, _ := v.(string)
	return s
}

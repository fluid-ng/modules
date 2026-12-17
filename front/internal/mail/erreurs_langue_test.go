// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"errors"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The errors of the package say themselves in the language of whoever they are shown to, also when
// another error wraps them: a log keeps the English text, the person has theirs.
func TestErrorsSayTheirLanguage(t *testing.T) {
	french := i18n.Choose("fr")
	for err, want := range map[error]string{
		ErrNotFound:                              "introuvable",
		ErrSession:                               "session absente ou expirée",
		ErrUnreached:                             "serveur de messagerie injoignable",
		ErrAddressSuspended:                      "connexions suspendues par le serveur de messagerie pour cette adresse",
		ErrCredentials:                           "compte ou mot de passe refusé",
		ErrPasswordExpired:                       "mot de passe à changer",
		ErrTwoFactorSetup:                        "double authentification à activer",
		ErrRefused:                               "droit refusé",
		ErrUnknown:                               "adresse inconnue",
		ErrNoSuchAccount:                         "aucun compte de ce serveur à cette adresse",
		ErrExternalUnreachable:                   "compte externe : serveur injoignable",
		&PasswordReset{}:                         "mot de passe à changer",
		&SecondFactor{}:                          "code de double authentification demandé",
		&PasswordRefused{Rule: PasswordTooShort}: "nouveau mot de passe refusé : " + PasswordTooShort,
	} {
		if got := i18n.In(french, err); got != want {
			t.Errorf("%v : %q, attendu %q", err, got, want)
		}
		if got := i18n.In(i18n.English, err); got != err.Error() || strings.ContainsAny(got, "éèà") {
			t.Errorf("%v : l'anglais est %q", err, got)
		}
		wrapped := i18n.Errorf("login of %s: %w", "a@exemple.fr", err)
		if got := i18n.In(french, wrapped); !strings.HasPrefix(got, "connexion de a@exemple.fr : ") || !strings.HasSuffix(got, want) {
			t.Errorf("enveloppée : %q", got)
		}
		if !errors.Is(wrapped, err) {
			t.Errorf("%v : errors.Is perd l'erreur enveloppée", err)
		}
	}
}

// A size is rounded to the nearest, and only its unit and its decimal separator are the language's.
func TestSizeIn(t *testing.T) {
	for n, want := range map[int64][2]string{0: {"0 B", "0 o"}, 1023: {"1023 B", "1023 o"}, 1024: {"1 KB", "1 Ko"}, 86016: {"84 KB", "84 Ko"},
		1<<20 - 1: {"1024 KB", "1024 Ko"}, 1 << 20: {"1.0 MB", "1,0 Mo"}, 1234567: {"1.2 MB", "1,2 Mo"}} {
		if got := SizeIn(i18n.English, n); got != want[0] {
			t.Errorf("%d en anglais : %q, %q attendu", n, got, want[0])
		}
		if got := SizeIn(i18n.Choose("fr"), n); got != want[1] {
			t.Errorf("%d en français : %q, %q attendu", n, got, want[1])
		}
	}
}

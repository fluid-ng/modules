// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// tokenOf writes a token in Zimbra's shape (ZimbraAuthToken: key_hmac_hex(name=length:value;…)).
func tokenOf(data string) string {
	return "0_" + strings.Repeat("ab", 20) + "_" + hex.EncodeToString([]byte(data))
}

// tokenOfStep is a token of the given usage; "" leaves the field out.
func tokenOfStep(usage string) string {
	data := "id=36:8b3c1d2e-0000-4000-8000-123456789abc;exp=13:1762905600000;type=6:zimbra;"
	if usage != "" {
		data += "u=" + strconv.Itoa(len(usage)) + ":" + usage + ";"
	}
	return tokenOf(data + "tid=10:1234567890;")
}

// The three steps that hand back a token kept by the browser, and what each sends.
var steps = []struct {
	name, usage, request string
	answer               any
	call                 func(s *Store, token string) error
}{
	{"code", usageSecondFactor, "Auth", map[string]any{"authToken": element("session")}, func(s *Store, token string) error {
		_, _, err := s.LoginCode(context.Background(), "c@exemple.fr", token, "123456", true)
		return err
	}},
	{"activation", usageEnrolment, "EnableTwoFactorAuth", map[string]any{"authToken": element("session")}, func(s *Store, token string) error {
		_, _, err := s.FinishTwoFactor(context.Background(), "c@exemple.fr", token, "123456")
		return err
	}},
	{"mot de passe à changer", usagePasswordReset, "ChangePassword", map[string]any{}, func(s *Store, token string) error {
		return s.ResetPassword(context.Background(), "c@exemple.fr", token, "ancien", "nouveau")
	}},
}

// Each step takes the token given for it, and sends it as it came.
func TestStepTokenOfItsStep(t *testing.T) {
	for _, step := range steps {
		s, f := mount(t, map[string]func(map[string]any) any{step.request: fixed(step.answer)})
		token := tokenOfStep(step.usage)
		if err := step.call(s, token); err != nil {
			t.Errorf("%s : %v", step.name, err)
			continue
		}
		if got := valueOfAny(f.last(step.request).Body["authToken"]); got != token {
			t.Errorf("%s : jeton envoyé %q", step.name, got)
		}
	}
}

// Any other token ends the request before the server is called: a session, the token of another
// step, and a token that is not one, cut short, or altered.
func TestStepTokenOfAnotherUsage(t *testing.T) {
	others := map[string]string{
		"session":                     tokenOfStep("a"),
		"session sans usage écrit":    tokenOfStep(""),
		"vide":                        "",
		"pas un jeton":                "jeton-demo",
		"quatre parties":              tokenOfStep(usageSecondFactor) + "_ab",
		"hexadécimal cassé":           "0_ab_zz",
		"usage coupé":                 tokenOf("id=2:ab;u=9:tfa;"),
		"usage allongé":               tokenOf("id=2:ab;u=4:tfa;"),
		"usage en capitales":          tokenOfStep("TFA"),
		"usage suivi d'un caractère":  tokenOfStep("tfa2"),
		"usage d'une session d'abord": tokenOf("id=2:ab;u=1:a;u=3:tfa;u=4:etfa;u=2:rp;"),
		"trop long":                   tokenOf(strings.Repeat("x=1:y;", 400) + "u=3:tfa;u=4:etfa;u=2:rp;"),
	}
	for _, step := range steps {
		cases := maps.Clone(others)
		for _, other := range steps {
			if other.usage != step.usage {
				cases["jeton de l'étape "+other.name] = tokenOfStep(other.usage)
			}
		}
		for name, token := range cases {
			s, f := mount(t, map[string]func(map[string]any) any{step.request: fixed(step.answer)})
			if err := step.call(s, token); !errors.Is(err, mail.ErrSession) {
				t.Errorf("%s, %s : %v", step.name, name, err)
			}
			if sent := f.names(); len(sent) != 0 {
				t.Errorf("%s, %s : envoyé %v", step.name, name, sent)
			}
		}
	}
}

// The usages are those Zimbra writes (AuthToken.Usage): a different one would refuse every
// genuine token.
func TestStepTokenUsages(t *testing.T) {
	got := []string{usageSecondFactor, usageEnrolment, usagePasswordReset}
	if !slices.Equal(got, []string{"tfa", "etfa", "rp"}) {
		t.Errorf("%v", got)
	}
}

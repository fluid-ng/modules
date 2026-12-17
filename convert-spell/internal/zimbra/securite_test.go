// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func element(text string) []any { return []any{map[string]any{"_content": text}} }

func TestValueOf(t *testing.T) {
	for raw, want := range map[string]string{
		`"plain"`:              "plain",
		`{"_content":"one"}`:   "one",
		`[{"_content":"two"}]`: "two",
		`true`:                 "true",
		`172800000`:            "172800000",
		`[]`:                   "",
		`null`:                 "",
	} {
		if got := valueOf([]byte(raw)); got != want {
			t.Errorf("%s: %q", raw, got)
		}
	}
	if got := valueOf(nil); got != "" {
		t.Errorf("nil: %q", got)
	}
}

// The server refuses an activation without the session, unless the account must activate it and
// so cannot have one.
func TestEnableRunsInTheSession(t *testing.T) {
	answer := map[string]any{"secret": element("SECRET"), "authToken": element("session")}
	s, f := mount(t, map[string]func(map[string]any) any{"EnableTwoFactorAuth": fixed(answer)})
	if _, _, err := s.BeginTwoFactor(ctxSession, "c@exemple.fr", "mdp"); err != nil {
		t.Fatal(err)
	}
	if f.last("EnableTwoFactorAuth").Token != mail.Token(ctxSession) {
		t.Error("first step without the session")
	}
	if _, _, err := s.FinishTwoFactor(ctxSession, "c@exemple.fr", tokenOfStep(usageEnrolment), "123456"); err != nil {
		t.Fatal(err)
	}
	if f.last("EnableTwoFactorAuth").Token != mail.Token(ctxSession) {
		t.Error("second step without the session")
	}
	if _, _, err := s.BeginTwoFactor(context.Background(), "c@exemple.fr", "mdp"); err != nil {
		t.Fatal(err)
	}
	if f.last("EnableTwoFactorAuth").Token != "" {
		t.Error("a login has no session to send")
	}
}

// The method is always named: the free extension fails on a request without it.
func TestEnableInTwoSteps(t *testing.T) {
	given := tokenOfStep(usageEnrolment)
	s, f := mount(t, map[string]func(map[string]any) any{"EnableTwoFactorAuth": fixed(map[string]any{
		"secret": element("SECRET"), "authToken": element(given)})})
	secret, provisional, err := s.BeginTwoFactor(context.Background(), "c@exemple.fr", "mdp")
	if err != nil || secret != "SECRET" || provisional != given {
		t.Fatalf("%q %q %v", secret, provisional, err)
	}
	r := f.last("EnableTwoFactorAuth")
	if r.Body["method"].(map[string]any)["_content"] != "app" || r.Body["password"].(map[string]any)["_content"] != "mdp" {
		t.Errorf("%v", r.Body)
	}
	s, f = mount(t, map[string]func(map[string]any) any{"EnableTwoFactorAuth": fixed(map[string]any{
		"authToken": element("session"), "scratchCodes": []any{map[string]any{"scratchCode": []any{
			map[string]any{"_content": "AAA"}, map[string]any{"_content": "BBB"}}}}})})
	token, codes, err := s.FinishTwoFactor(context.Background(), "c@exemple.fr", given, "123456")
	if err != nil || token != "session" || len(codes) != 2 || codes[1] != "BBB" {
		t.Fatalf("%q %v %v", token, codes, err)
	}
	r = f.last("EnableTwoFactorAuth")
	if r.Body["authToken"].(map[string]any)["_content"] != given || r.Body["twoFactorCode"].(map[string]any)["_content"] != "123456" ||
		r.Body["method"].(map[string]any)["_content"] != "app" || r.Body["password"] != nil {
		t.Errorf("%v", r.Body)
	}
	for code, want := range map[string]error{"account.AUTH_FAILED": mail.ErrCredentials,
		"account.TWO_FACTOR_AUTH_FAILED": mail.ErrCredentials, "service.AUTH_EXPIRED": mail.ErrSession} {
		s, _ = mount(t, map[string]func(map[string]any) any{"EnableTwoFactorAuth": fixed(newFault(code))})
		if _, _, err = s.FinishTwoFactor(context.Background(), "c@exemple.fr", given, "0"); !errors.Is(err, want) {
			t.Errorf("%s: %v", code, err)
		}
	}
	// Only the password was at stake if the server says so: anything else must not call it wrong.
	s, _ = mount(t, map[string]func(map[string]any) any{"EnableTwoFactorAuth": fixed(newFault("account.AUTH_FAILED"))})
	if _, _, err = s.BeginTwoFactor(context.Background(), "c@exemple.fr", "x"); !errors.Is(err, mail.ErrCredentials) {
		t.Errorf("wrong password: %v", err)
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"EnableTwoFactorAuth": fixed(namedFault{"service.FAILURE", "system failure: no valid authtoken present"})})
	if _, _, err = s.BeginTwoFactor(context.Background(), "c@exemple.fr", "x"); err == nil || errors.Is(err, mail.ErrCredentials) {
		t.Errorf("failure: %v", err)
	}
}

func TestTrustedLogin(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"Auth": fixed(map[string]any{"authToken": element("session")})})
	if _, err := s.Login(context.Background(), "c@exemple.fr", "x", mail.Device{ID: "d", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	r := f.last("Auth").Body
	if r["deviceId"].(map[string]any)["_content"] != "d" || r["trustedToken"].(map[string]any)["_content"] != "t" {
		t.Errorf("%v", r)
	}
	if _, err := s.Login(context.Background(), "c@exemple.fr", "x", mail.Device{}); err != nil {
		t.Fatal(err)
	}
	if r = f.last("Auth").Body; r["trustedToken"] != nil || r["deviceId"] != nil {
		t.Errorf("no device: %v", r)
	}
	s, f = mount(t, map[string]func(map[string]any) any{"Auth": fixed(map[string]any{"authToken": element("session"),
		"deviceId": map[string]any{"_content": "d"}, "trustedToken": map[string]any{"_content": "t"}, "trustLifetime": 3600000})})
	token, device, err := s.LoginCode(context.Background(), "c@exemple.fr", tokenOfStep(usageSecondFactor), "123456", true)
	if err != nil || token != "session" || device != (mail.Device{ID: "d", Token: "t", Lifetime: time.Hour}) {
		t.Fatalf("%q %+v %v", token, device, err)
	}
	if r = f.last("Auth").Body; r["deviceTrusted"] != true || r["generateDeviceId"] != true {
		t.Errorf("%v", r)
	}
	if _, _, err := s.LoginCode(context.Background(), "c@exemple.fr", tokenOfStep(usageSecondFactor), "123456", false); err != nil {
		t.Fatal(err)
	}
	if r = f.last("Auth").Body; r["deviceTrusted"] != nil {
		t.Errorf("no trust: %v", r)
	}
	first := map[string]any{"twoFactorAuthRequired": map[string]any{"_content": "true"}, "authToken": element("partial"),
		"trustedDevicesEnabled": map[string]any{"_content": "true"}}
	s, _ = mount(t, map[string]func(map[string]any) any{"Auth": fixed(first)})
	_, err = s.Login(context.Background(), "c@exemple.fr", "x", mail.Device{})
	var second *mail.SecondFactor
	if !errors.As(err, &second) || !second.CanTrust {
		t.Errorf("%v", err)
	}
}

func TestTwoFactorState(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": map[string]any{
		"zimbraFeatureTwoFactorAuthAvailable": "TRUE", "zimbraFeatureTwoFactorAuthRequired": "FALSE", "zimbraTwoFactorAuthEnabled": "TRUE",
		"zimbraFeatureAppSpecificPasswordsEnabled": "TRUE", "zimbraFeatureMobileSyncEnabled": "TRUE"}}})})
	got, err := s.TwoFactor(ctxSession)
	if err != nil || got != (mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true, MobileSync: true}) {
		t.Fatalf("%+v %v", got, err)
	}
}

// The codes come bare here, and in a list from EnableTwoFactorAuth.
func TestScratchCodes(t *testing.T) {
	answer := map[string]any{"scratchCodes": map[string]any{"scratchCode": []any{map[string]any{"_content": "AAA"}}}}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetScratchCodes": fixed(answer), "GenerateScratchCodes": fixed(answer)})
	for _, read := range []func(context.Context) ([]string, error){s.ScratchCodes, s.NewScratchCodes} {
		if codes, err := read(ctxSession); err != nil || len(codes) != 1 || codes[0] != "AAA" {
			t.Errorf("%v %v", codes, err)
		}
	}
}

func TestAppPasswords(t *testing.T) {
	data := map[string]any{"passwordData": []any{map[string]any{"appName": "phone", "created": 2000, "lastUsed": -1},
		map[string]any{"appName": "desk", "created": 1000, "lastUsed": 3000}}}
	// The Network extension answers with the element alone, seen on a real server.
	for _, shape := range []any{data, []any{data}} {
		s, _ := mount(t, map[string]func(map[string]any) any{"GetAppSpecificPasswords": fixed(map[string]any{"appSpecificPasswords": shape})})
		apps, err := s.AppPasswords(ctxSession)
		if err != nil || len(apps) != 2 || apps[0].Name != "desk" || apps[0].LastUsed.IsZero() || !apps[1].LastUsed.IsZero() {
			t.Fatalf("%+v %v", apps, err)
		}
	}
	// An account with no password yet.
	s, _ := mount(t, map[string]func(map[string]any) any{"GetAppSpecificPasswords": fixed(map[string]any{"appSpecificPasswords": map[string]any{}})})
	if apps, err := s.AppPasswords(ctxSession); err != nil || len(apps) != 0 {
		t.Fatalf("%+v %v", apps, err)
	}
	s, f := mount(t, map[string]func(map[string]any) any{"CreateAppSpecificPassword": fixed(map[string]any{"pw": "secret"})})
	if pw, err := s.CreateAppPassword(ctxSession, "phone"); err != nil || pw != "secret" {
		t.Fatalf("%q %v", pw, err)
	}
	if f.last("CreateAppSpecificPassword").Body["appName"] != "phone" {
		t.Error("name")
	}
}

func TestAppPasswordLimit(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"CreateAppSpecificPassword": fixed(
		namedFault{"service.FAILURE", "system failure: app-specific password limit reached"})})
	if _, err := s.CreateAppPassword(ctxSession, "phone"); !errors.Is(err, mail.ErrTooManyAppPasswords) {
		t.Errorf("%v", err)
	}
}

func TestAppPasswordNameTaken(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"CreateAppSpecificPassword": fixed(
		namedFault{"service.FAILURE", "system failure: app-specific password already exists for the name phone"})})
	if _, err := s.CreateAppPassword(ctxSession, "phone"); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("%v", err)
	}
}

// The secrets of the MCP gateway: the list (one element or several), the creation and the revocation,
// with the refusals Zimbra tells by their message (fluid-ng-2fa).
func TestMcpSecrets(t *testing.T) {
	list := map[string]any{"secret": []any{map[string]any{"name": "MCP — b", "created": 2000, "lastUsed": 0},
		map[string]any{"name": "MCP — a", "created": 1000, "lastUsed": 3000}}}
	s, _ := mount(t, map[string]func(map[string]any) any{"ListMcpSecrets": fixed(list)})
	secrets, err := s.McpSecrets(ctxSession)
	if err != nil || len(secrets) != 2 || secrets[0].Name != "MCP — a" || secrets[0].LastUsed.IsZero() || !secrets[1].LastUsed.IsZero() {
		t.Fatalf("%+v %v", secrets, err)
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"ListMcpSecrets": fixed(map[string]any{})})
	if secrets, err := s.McpSecrets(ctxSession); err != nil || len(secrets) != 0 {
		t.Fatalf("%+v %v", secrets, err)
	}
	s, f := mount(t, map[string]func(map[string]any) any{"CreateMcpSecret": fixed(map[string]any{"secret": []any{map[string]any{"_content": "0123abcd"}}, "name": "MCP — a"})})
	if secret, err := s.CreateMcpSecret(ctxSession, "MCP — a"); err != nil || secret != "0123abcd" {
		t.Fatalf("%q %v", secret, err)
	}
	if f.last("CreateMcpSecret").Body["name"] != "MCP — a" {
		t.Error("name")
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"CreateMcpSecret": fixed(map[string]any{})})
	if _, err := s.CreateMcpSecret(ctxSession, "MCP — a"); err == nil {
		t.Error("an answer without a secret was taken")
	}
	for message, want := range map[string]error{"invalid request: mcp: a secret is already held under that name": mail.ErrExistsAlready,
		"invalid request: mcp: too many secrets": mail.ErrTooManyAppPasswords} {
		s, _ = mount(t, map[string]func(map[string]any) any{"CreateMcpSecret": fixed(namedFault{"service.INVALID_REQUEST", message})})
		if _, err := s.CreateMcpSecret(ctxSession, "MCP — a"); !errors.Is(err, want) {
			t.Errorf("%q: %v", message, err)
		}
	}
	s, f = mount(t, map[string]func(map[string]any) any{"RevokeMcpSecret": fixed(map[string]any{"removed": true})})
	if removed, err := s.RevokeMcpSecret(ctxSession, "MCP — a"); err != nil || !removed || f.last("RevokeMcpSecret").Body["name"] != "MCP — a" {
		t.Fatalf("%v %v", removed, err)
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"RevokeMcpSecret": fixed(map[string]any{"removed": false})})
	if removed, err := s.RevokeMcpSecret(ctxSession, "MCP — a"); err != nil || removed {
		t.Fatalf("%v %v", removed, err)
	}
}

// The server looks for this browser in a cookie it never receives: the front must name it.
func TestDevicesNameThisBrowser(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetTrustedDevices":         fixed(map[string]any{"thisDeviceTrusted": true, "nOtherDevices": 2}),
		"RevokeTrustedDevice":       fixed(map[string]any{}),
		"RevokeOtherTrustedDevices": fixed(map[string]any{}),
	})
	d, err := s.TrustedDevices(ctxSession, "t")
	if err != nil || d != (mail.TrustedDevices{ThisOne: true, Others: 2}) {
		t.Fatalf("%+v %v", d, err)
	}
	if err := s.RevokeTrustedDevice(ctxSession, "t"); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeOtherTrustedDevices(ctxSession, "t"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"GetTrustedDevices", "RevokeTrustedDevice", "RevokeOtherTrustedDevices"} {
		if token := f.last(name).Body["trustedToken"]; token == nil || token.(map[string]any)["_content"] != "t" {
			t.Errorf("%s: %v", name, token)
		}
	}
}

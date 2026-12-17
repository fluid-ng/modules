// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The application method: the server refuses, or fails on, a request that names none.
const methodApp = "app"

// valueOf reads a value the server sends bare, as an element, or as a list of one element, which
// changes from one call to the next and from one extension to the other.
func valueOf(raw json.RawMessage) string {
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return ""
	}
	for {
		switch x := v.(type) {
		case string:
			return x
		case json.Number:
			return x.String()
		case bool:
			if x {
				return "true"
			}
			return "false"
		case map[string]any:
			v = x["_content"]
		case []any:
			if len(x) == 0 {
				return ""
			}
			v = x[0]
		default:
			return ""
		}
	}
}

// BeginTwoFactor asks for the secret. The session goes with it when there is one: see mail.Auth.
func (s *Store) BeginTwoFactor(ctx context.Context, account, password string) (string, string, error) {
	var rep struct {
		Secret    json.RawMessage `json:"secret"`
		AuthToken json.RawMessage `json:"authToken"`
	}
	err := s.call(ctx, "EnableTwoFactorAuth", map[string]any{"_jsns": nsAccount,
		"name": content{account}, "password": content{password}, "method": content{methodApp}}, &rep)
	if err = authFault(err); err != nil {
		return "", "", err
	}
	secret, provisional := valueOf(rep.Secret), valueOf(rep.AuthToken)
	if secret == "" || provisional == "" {
		return "", "", errors.New("zimbra: incomplete EnableTwoFactorAuthResponse")
	}
	return secret, provisional, nil
}

type scratchCodes struct {
	Code []content `json:"scratchCode"`
}

// FinishTwoFactor checks the first code against the secret the server keeps waiting. The token
// must be the one BeginTwoFactor gave: any other ends the activation (ErrSession).
func (s *Store) FinishTwoFactor(ctx context.Context, account, provisional, code string) (string, []string, error) {
	if err := stepToken(provisional, usageEnrolment); err != nil {
		return "", nil, err
	}
	var rep struct {
		AuthToken json.RawMessage  `json:"authToken"`
		Scratch   un[scratchCodes] `json:"scratchCodes"`
	}
	err := s.call(ctx, "EnableTwoFactorAuth", map[string]any{"_jsns": nsAccount, "name": content{account},
		"authToken": content{provisional}, "twoFactorCode": content{code}, "method": content{methodApp}}, &rep)
	if err = authFault(err); err != nil {
		return "", nil, err
	}
	token := valueOf(rep.AuthToken)
	if token == "" {
		return "", nil, errors.New("zimbra: EnableTwoFactorAuthResponse without a token")
	}
	return token, scratchList(rep.Scratch), nil
}

// scratchList reads the codes, wrapped in a list by EnableTwoFactorAuth and not by the others.
func scratchList(list un[scratchCodes]) []string {
	out := make([]string, 0, len(list.V.Code))
	for _, c := range list.V.Code {
		if c.Content != "" {
			out = append(out, c.Content)
		}
	}
	return out
}

// TwoFactor reads the state of the account from its attributes.
func (s *Store) TwoFactor(ctx context.Context) (mail.TwoFactor, error) {
	var rep struct {
		Attrs struct {
			Attrs struct {
				Available string `json:"zimbraFeatureTwoFactorAuthAvailable"`
				Required  string `json:"zimbraFeatureTwoFactorAuthRequired"`
				Enabled   string `json:"zimbraTwoFactorAuthEnabled"`
				Apps      string `json:"zimbraFeatureAppSpecificPasswordsEnabled"`
				Devices   string `json:"zimbraFeatureTrustedDevicesEnabled"`
				Mobile    string `json:"zimbraFeatureMobileSyncEnabled"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs", "rights": ""}, &rep)
	if err != nil {
		return mail.TwoFactor{}, err
	}
	a := rep.Attrs.Attrs
	yes := func(v string) bool { return strings.EqualFold(v, "TRUE") }
	return mail.TwoFactor{Available: yes(a.Available), Required: yes(a.Required), Enabled: yes(a.Enabled),
		AppPasswords: yes(a.Apps), TrustedDevices: yes(a.Devices), MobileSync: yes(a.Mobile)}, nil
}

func (s *Store) scratchCodes(ctx context.Context, request string) ([]string, error) {
	var rep struct {
		Scratch un[scratchCodes] `json:"scratchCodes"`
	}
	if err := s.call(ctx, request, map[string]any{"_jsns": nsAccount}, &rep); err != nil {
		return nil, err
	}
	return scratchList(rep.Scratch), nil
}

func (s *Store) ScratchCodes(ctx context.Context) ([]string, error) {
	return s.scratchCodes(ctx, "GetScratchCodes")
}

func (s *Store) NewScratchCodes(ctx context.Context) ([]string, error) {
	return s.scratchCodes(ctx, "GenerateScratchCodes")
}

func (s *Store) DisableTwoFactor(ctx context.Context) error {
	return s.call(ctx, "DisableTwoFactorAuth", map[string]any{"_jsns": nsAccount, "method": content{methodApp}}, nil)
}

// AppPasswords lists the passwords of the mail clients, oldest first.
func (s *Store) AppPasswords(ctx context.Context) ([]mail.AppPassword, error) {
	var rep struct {
		List un[struct {
			Data []struct {
				Name     string `json:"appName"`
				Created  whole  `json:"created"`
				LastUsed whole  `json:"lastUsed"`
			} `json:"passwordData"`
		}] `json:"appSpecificPasswords"`
	}
	if err := s.call(ctx, "GetAppSpecificPasswords", map[string]any{"_jsns": nsAccount}, &rep); err != nil {
		return nil, err
	}
	var out []mail.AppPassword
	for _, d := range rep.List.V.Data {
		p := mail.AppPassword{Name: d.Name, Created: time.UnixMilli(int64(d.Created))}
		if d.LastUsed > 0 {
			p.LastUsed = time.UnixMilli(int64(d.LastUsed))
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b mail.AppPassword) int { return a.Created.Compare(b.Created) })
	return out, nil
}

// CreateAppPassword asks for a new password. The server tells these two refusals only in its
// message, which is also how Classic recognizes the first.
func (s *Store) CreateAppPassword(ctx context.Context, name string) (string, error) {
	var rep struct {
		Password string `json:"pw"`
	}
	err := s.call(ctx, "CreateAppSpecificPassword", map[string]any{"_jsns": nsAccount, "appName": name}, &rep)
	var fault *Fault
	if errors.As(err, &fault) {
		switch {
		case strings.Contains(fault.Reason, "already exists"):
			return "", mail.ErrExistsAlready
		case strings.Contains(fault.Reason, "limit reached"):
			return "", mail.ErrTooManyAppPasswords
		}
	}
	if err != nil {
		return "", err
	}
	if rep.Password == "" {
		return "", errors.New("zimbra: empty CreateAppSpecificPasswordResponse")
	}
	return rep.Password, nil
}

func (s *Store) RevokeAppPassword(ctx context.Context, name string) error {
	return s.call(ctx, "RevokeAppSpecificPassword", map[string]any{"_jsns": nsAccount, "appName": name}, nil)
}

// McpSecrets lists the secrets of the MCP gateway's accesses, oldest first (ListMcpSecretsRequest of
// fluid-ng-2fa).
func (s *Store) McpSecrets(ctx context.Context) ([]mail.McpSecret, error) {
	var rep struct {
		List []struct {
			Name     string `json:"name"`
			Created  whole  `json:"created"`
			LastUsed whole  `json:"lastUsed"`
		} `json:"secret"`
	}
	if err := s.call(ctx, "ListMcpSecrets", map[string]any{"_jsns": nsAccount}, &rep); err != nil {
		return nil, err
	}
	var out []mail.McpSecret
	for _, d := range rep.List {
		p := mail.McpSecret{Name: d.Name, Created: time.UnixMilli(int64(d.Created))}
		if d.LastUsed > 0 {
			p.LastUsed = time.UnixMilli(int64(d.LastUsed))
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b mail.McpSecret) int { return a.Created.Compare(b.Created) })
	return out, nil
}

// CreateMcpSecret asks for a new secret for the name. The refusals are told by their message only,
// as the application passwords' are.
func (s *Store) CreateMcpSecret(ctx context.Context, name string) (string, error) {
	var rep struct {
		Secret json.RawMessage `json:"secret"`
	}
	err := s.call(ctx, "CreateMcpSecret", map[string]any{"_jsns": nsAccount, "name": name}, &rep)
	var fault *Fault
	if errors.As(err, &fault) {
		switch {
		case strings.Contains(fault.Reason, "already held"):
			return "", mail.ErrExistsAlready
		case strings.Contains(fault.Reason, "too many secrets"):
			return "", mail.ErrTooManyAppPasswords
		}
	}
	if err != nil {
		return "", err
	}
	secret := valueOf(rep.Secret)
	if secret == "" {
		return "", errors.New("zimbra: empty CreateMcpSecretResponse")
	}
	return secret, nil
}

// RevokeMcpSecret removes the secret of that name, and tells whether it was held.
func (s *Store) RevokeMcpSecret(ctx context.Context, name string) (bool, error) {
	var rep struct {
		Removed bool `json:"removed"`
	}
	if err := s.call(ctx, "RevokeMcpSecret", map[string]any{"_jsns": nsAccount, "name": name}, &rep); err != nil {
		return false, err
	}
	return rep.Removed, nil
}

// deviceRequest names this browser, which the server otherwise looks for in a cookie it never
// sees: the front stands between the two.
func deviceRequest(token string) map[string]any {
	request := map[string]any{"_jsns": nsAccount}
	if token != "" {
		request["trustedToken"] = content{token}
	}
	return request
}

func (s *Store) TrustedDevices(ctx context.Context, token string) (mail.TrustedDevices, error) {
	var rep struct {
		ThisOne json.RawMessage `json:"thisDeviceTrusted"`
		Others  whole           `json:"nOtherDevices"`
	}
	if err := s.call(ctx, "GetTrustedDevices", deviceRequest(token), &rep); err != nil {
		return mail.TrustedDevices{}, err
	}
	this := valueOf(rep.ThisOne)
	return mail.TrustedDevices{ThisOne: this == "true" || this == "1", Others: int(rep.Others)}, nil
}

func (s *Store) RevokeTrustedDevice(ctx context.Context, token string) error {
	return s.call(ctx, "RevokeTrustedDevice", deviceRequest(token), nil)
}

func (s *Store) RevokeOtherTrustedDevices(ctx context.Context, token string) error {
	return s.call(ctx, "RevokeOtherTrustedDevices", deviceRequest(token), nil)
}

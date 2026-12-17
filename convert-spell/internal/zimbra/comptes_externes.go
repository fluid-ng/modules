// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// External accounts through the server's data sources (CreateDataSource, ModifyDataSource,
// TestDataSource, DeleteDataSource, GetDataSources, ImportData, GetImportStatus). Only POP3 and
// IMAP, and only the fields the front knows: no SMTP, OAuth, import class nor attribute is ever
// written.

// ExternalSettings reads the two features (GetInfo, attrs); unset, each is on, as on the server.
func (s *Store) ExternalSettings(ctx context.Context) (mail.ExternalSettings, error) {
	var rep struct {
		Attrs struct {
			Attrs struct {
				POP  string `json:"zimbraFeaturePop3DataSourceEnabled"`
				IMAP string `json:"zimbraFeatureImapDataSourceEnabled"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "attrs"}, &rep); err != nil {
		return mail.ExternalSettings{}, err
	}
	a := rep.Attrs.Attrs
	return mail.ExternalSettings{POP: !strings.EqualFold(a.POP, "FALSE"), IMAP: !strings.EqualFold(a.IMAP, "FALSE")}, nil
}

func boolField(m map[string]any, k string) bool { return truthy(m[k]) }

// intField reads a number the server writes as one or as text: fmt would write a large one in
// exponent form.
func intField(m map[string]any, k string) int64 {
	if v, ok := m[k].(float64); ok {
		return int64(v)
	}
	n, _ := strconv.ParseInt(fieldText(m, k), 10, 64)
	return n
}

// ExternalAccounts lists the POP3 and IMAP ones. The server gives the collection in force, in
// milliseconds, and never the password.
func (s *Store) ExternalAccounts(ctx context.Context) ([]mail.ExternalAccount, error) {
	var rep map[string]any
	if err := s.call(ctx, "GetDataSources", map[string]any{"_jsns": nsMail}, &rep); err != nil {
		return nil, err
	}
	var out []mail.ExternalAccount
	for _, kind := range []string{mail.ExternalPOP, mail.ExternalIMAP} {
		for _, d := range elements(rep[kind]) {
			a := mail.ExternalAccount{ID: fieldText(d, "id"), Name: fieldText(d, "name"), Kind: kind, Host: fieldText(d, "host"),
				Port: int(intField(d, "port")), Security: fieldText(d, "connectionType"), Username: fieldText(d, "username"),
				Folder: fieldText(d, "l"), Enabled: boolField(d, "isEnabled"), Interval: time.Duration(intField(d, "pollingInterval")) * time.Millisecond}
			if kind == mail.ExternalPOP {
				a.LeaveOnServer = boolField(d, "leaveOnServer")
			} else {
				a.TwoWay = !boolField(d, "importOnly")
			}
			if n := intField(d, "failingSince"); n > 0 {
				a.FailingSince = time.Unix(n, 0)
			}
			for _, e := range elements(d["lastError"]) {
				a.LastError = fieldText(e, "_content")
			}
			out = append(out, a)
		}
	}
	return out, nil
}

// sourceElement writes what the front sends of an account: never an identifier to a test, so
// that the server cannot fall back on the stored password.
func sourceElement(a mail.ExternalAccount, password string, create bool) map[string]any {
	d := map[string]any{"name": a.Name, "host": a.Host, "port": strconv.Itoa(a.Port), "connectionType": a.Security,
		"username": a.Username, "isEnabled": a.Enabled}
	if password != "" {
		d["password"] = password
	}
	if a.Kind == mail.ExternalPOP {
		d["leaveOnServer"] = a.LeaveOnServer
	} else if create {
		d["importOnly"] = !a.TwoWay // the server reads it only at creation
	}
	return d
}

// testError says, in a few cases, why a test failed: the server's text names the remote server's
// own answer, which the front does not pass on.
func testError(text string) error {
	low := strings.ToLower(text)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(low, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("ssl", "tls", "certificate", "handshake", "encrypted connection"):
		return mail.ErrExternalTLS
	case has("auth", "login", "password", "credential", "-err"):
		return mail.ErrExternalLogin
	case has("refused", "timed out", "timeout", "unknownhost", "unknown host", "no route", "unreachable", "connect"):
		return mail.ErrExternalUnreachable
	}
	return mail.ErrExternalFailed
}

// TestExternal asks the server to connect with what was typed (TestDataSource, without id).
func (s *Store) TestExternal(ctx context.Context, a mail.ExternalAccount, password string) error {
	var rep map[string]any
	d := sourceElement(a, password, true)
	delete(d, "name")
	delete(d, "isEnabled")
	if err := s.call(ctx, "TestDataSource", map[string]any{"_jsns": nsMail, a.Kind: d}, &rep); err != nil {
		return err
	}
	for _, r := range elements(rep[a.Kind]) {
		if boolField(r, "success") {
			return nil
		}
		return testError(fieldText(r, "error"))
	}
	return fmt.Errorf("zimbra: TestDataSourceResponse without %s", a.Kind)
}

func externalError(err error) error {
	var f *Fault
	if errors.As(err, &f) {
		switch f.Code {
		case "account.TOO_MANY_DATA_SOURCES":
			return mail.ErrTooManyExternal
		case "account.DATA_SOURCE_EXISTS":
			return mail.ErrExistsAlready
		}
	}
	return err
}

// SaveExternal creates the account in a new folder the server makes at the root with a name of its
// own (l=-1), or changes it. Neither its folder nor its direction change afterwards.
func (s *Store) SaveExternal(ctx context.Context, a mail.ExternalAccount, password string) (string, error) {
	if a.ID == "" {
		d := sourceElement(a, password, true)
		d["l"] = "-1"
		var rep map[string]any
		if err := s.call(ctx, "CreateDataSource", map[string]any{"_jsns": nsMail, a.Kind: d}, &rep); err != nil {
			return "", externalError(err)
		}
		for _, r := range elements(rep[a.Kind]) {
			return fieldText(r, "id"), nil
		}
		return "", fmt.Errorf("zimbra: CreateDataSourceResponse without %s", a.Kind)
	}
	d := sourceElement(a, password, false)
	d["id"] = a.ID
	return a.ID, externalError(s.call(ctx, "ModifyDataSource", map[string]any{"_jsns": nsMail, a.Kind: d}, nil))
}

// DeleteExternal removes the account; its folder and messages stay.
func (s *Store) DeleteExternal(ctx context.Context, id string) error {
	kind, err := s.externalKind(ctx, id)
	if err != nil {
		return err
	}
	return s.call(ctx, "DeleteDataSource", map[string]any{"_jsns": nsMail, kind: map[string]any{"id": id}}, nil)
}

func (s *Store) externalKind(ctx context.Context, id string) (string, error) {
	l, err := s.ExternalAccounts(ctx)
	if err != nil {
		return "", err
	}
	for _, a := range l {
		if a.ID == id {
			return a.Kind, nil
		}
	}
	return "", mail.ErrNotFound
}

// ImportExternal starts a collection now; the server answers at once.
func (s *Store) ImportExternal(ctx context.Context, id string) error {
	kind, err := s.externalKind(ctx, id)
	if err != nil {
		return err
	}
	return s.call(ctx, "ImportData", map[string]any{"_jsns": nsMail, kind: map[string]any{"id": id}}, nil)
}

// ImportStatus reads where it stands (GetImportStatus), the error said as a test's is.
func (s *Store) ImportStatus(ctx context.Context, id string) (mail.ImportStatus, error) {
	var rep map[string]any
	if err := s.call(ctx, "GetImportStatus", map[string]any{"_jsns": nsMail}, &rep); err != nil {
		return mail.ImportStatus{}, err
	}
	for _, kind := range []string{mail.ExternalPOP, mail.ExternalIMAP} {
		for _, r := range elements(rep[kind]) {
			if fieldText(r, "id") != id {
				continue
			}
			st := mail.ImportStatus{Running: boolField(r, "isRunning"), Success: boolField(r, "success")}
			if e := fieldText(r, "error"); e != "" && !st.Success {
				st.Failure = testError(e)
			}
			return st, nil
		}
	}
	return mail.ImportStatus{}, nil
}

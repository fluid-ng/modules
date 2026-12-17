// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

// The certificates deployed on a server (zm-certificate-manager-store, GetCert): for each service,
// a cert element carrying its type and server, and one child per line « key=value » of
// zmcertmgr viewdeployedcrt: notBefore and notAfter as openssl writes them, subject, issuer, and
// SubjectAltName, the names separated by commas.

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// opensslTime is how openssl x509 -dates writes a date: « May  3 09:59:59 2026 GMT ».
const opensslTime = "Jan _2 15:04:05 2006 MST"

// elementText reads a child element in either JSON form Zimbra writes: {"_content": v}, or a list
// of them, or a bare value.
func elementText(b json.RawMessage) string {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '[' {
		var l []json.RawMessage
		if json.Unmarshal(b, &l) != nil || len(l) == 0 {
			return ""
		}
		return elementText(l[0])
	}
	if len(b) > 0 && b[0] == '{' {
		var o struct {
			Content json.RawMessage `json:"_content"`
		}
		if json.Unmarshal(b, &o) != nil {
			return ""
		}
		return text(o.Content)
	}
	return text(b)
}

func (s *AdminStore) Certificates(ctx context.Context, serverID string) ([]admin.Certificate, error) {
	var rep struct {
		Cert []map[string]json.RawMessage `json:"cert"`
	}
	if err := s.call(ctx, "GetCert", map[string]any{"server": serverID, "type": "all"}, &rep); err != nil {
		return nil, err
	}
	var out []admin.Certificate
	for _, c := range rep.Cert {
		get := func(key string) string {
			for k, v := range c {
				if strings.EqualFold(k, key) {
					return strings.TrimSpace(elementText(v))
				}
			}
			return ""
		}
		expiry, err := time.Parse(opensslTime, strings.Join(strings.Fields(get("notAfter")), " "))
		if err != nil {
			continue // no certificate for that service on that server
		}
		cert := admin.Certificate{Server: get("server"), Service: get("type"), Subject: get("subject"), Issuer: get("issuer"), Expiry: expiry}
		if t, err := time.Parse(opensslTime, strings.Join(strings.Fields(get("notBefore")), " ")); err == nil {
			cert.NotBefore = t
		}
		for _, n := range strings.Split(get("SubjectAltName"), ",") {
			if n = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(n), "DNS:")); n != "" {
				cert.Names = append(cert.Names, n)
			}
		}
		out = append(out, cert)
	}
	return out, nil
}

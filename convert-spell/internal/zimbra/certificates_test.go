// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// GetCertResponse as GetCert.addCertInfo writes it: one cert per service, its lines of zmcertmgr as
// children, in either JSON form; a service without a certificate on that server has none.
func TestAdminCertificates(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetCert": `{"cert":[
			{"type":"ldap","server":"mail.f.test"},
			{"type":"mailboxd","server":"mail.f.test","notBefore":{"_content":"Aug 20 10:00:00 2026 GMT"},
			 "notAfter":{"_content":"Nov 18 09:59:59 2026 GMT"},"subject":{"_content":"CN = mail.f.test"},
			 "issuer":{"_content":"C = US, O = Let's Encrypt, CN = R13"},"SubjectAltName":{"_content":"mail.f.test, webmail.f.test"}},
			{"type":"proxy","server":"mail.f.test","notAfter":[{"_content":"Feb  3 09:59:59 2027 GMT"}],
			 "SubjectAltName":[{"_content":"DNS:mail.f.test"}]}]}`,
	})
	got, err := s.Certificates(admin.WithToken(context.Background(), "j"), "s1")
	if err != nil || len(got) != 2 {
		t.Fatalf("certificats = %+v, %v", got, err)
	}
	if req := f.got["GetCert"]; req["server"] != "s1" || req["type"] != "all" {
		t.Errorf("GetCert = %v", req)
	}
	m := got[0]
	if m.Service != "mailboxd" || m.Server != "mail.f.test" || m.Subject != "CN = mail.f.test" || m.Issuer != "C = US, O = Let's Encrypt, CN = R13" ||
		!m.Expiry.Equal(time.Date(2026, 11, 18, 9, 59, 59, 0, time.UTC)) || !m.NotBefore.Equal(time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)) ||
		!slices.Equal(m.Names, []string{"mail.f.test", "webmail.f.test"}) {
		t.Errorf("mailboxd = %+v", m)
	}
	if p := got[1]; p.Service != "proxy" || !p.Expiry.Equal(time.Date(2027, 2, 3, 9, 59, 59, 0, time.UTC)) || !slices.Equal(p.Names, []string{"mail.f.test"}) {
		t.Errorf("proxy = %+v", p)
	}
}

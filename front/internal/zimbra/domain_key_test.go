// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// Every answer about a domain is read without its private DKIM key, whatever the case of the attribute's name,
// and with the public side.
func TestAdminDomainKeyDropped(t *testing.T) {
	const domain = `{"id":"d1","name":"example.org","a":[{"n":"DKIMSelector","_content":"s1"},{"n":"%s","_content":"SECRET603"},
		{"n":"DKIMPublicKey","_content":"( \"v=DKIM1; p=QUJD\" )"}]}`
	for _, attr := range []string{"DKIMKey", "dkimkey"} {
		d := fmt.Sprintf(domain, attr)
		_, s := newFakeAdmin(t, map[string]string{
			"GetDomain": `{"domain":[` + d + `]}`, "GetAllDomains": `{"domain":[` + d + `]}`,
			"CreateDomain": `{"domain":[` + d + `]}`, "ModifyDomain": `{"domain":[` + d + `]}`,
		})
		ctx := admin.WithToken(context.Background(), "jeton")
		one, err1 := s.Domain(ctx, "example.org")
		all, err2 := s.Domains(ctx)
		made, err3 := s.CreateDomain(ctx, "example.org", nil)
		changed, err4 := s.ModifyDomain(ctx, "d1", admin.Attrs{"description": {"x"}})
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || len(all) != 1 {
			t.Fatal(err1, err2, err3, err4, len(all))
		}
		for what, a := range map[string]admin.Attrs{"GetDomain": one.Attrs, "GetAllDomains": all[0].Attrs, "CreateDomain": made.Attrs, "ModifyDomain": changed.Attrs} {
			if strings.Contains(fmt.Sprint(a), "SECRET603") || a.Get("DKIMSelector") != "s1" || a.Get("DKIMPublicKey") == "" {
				t.Errorf("%s, %s : %v", what, attr, a)
			}
		}
	}
}

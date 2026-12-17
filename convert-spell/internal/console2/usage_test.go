// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

func TestSizesAreWrittenInDecimalUnits(t *testing.T) {
	l := i18n.English
	for n, want := range map[int64]string{0: "0 B", 999: "999 B", 1000: "1 kB", 1500: "1.5 kB", 2_000_000: "2 MB", 1_234_567_890: "1.2 GB", 5_000_000_000_000: "5 TB"} {
		if got := sizeText(l, n); got != want {
			t.Errorf("%d = %q, want %q", n, got, want)
		}
	}
}

func TestTheFormOfTheLimitIsReadAsTheContractTakesIt(t *testing.T) {
	for _, c := range []struct {
		mode, value, unit string
		want              int64
		null, ok          bool
	}{
		{"set", "5", "GB", 5_000_000_000, false, true},
		{"set", "1,5", "GB", 1_500_000_000, false, true},
		{"set", " 250 ", "MB", 250_000_000, false, true},
		{"none", "", "", 0, false, true},
		{"server", "", "", 0, true, true},
		{"set", "0", "GB", 0, false, false}, // "no limit" is its own choice
		{"set", "-1", "GB", 0, false, false},
		{"set", "abc", "GB", 0, false, false},
		{"set", "1", "TB", 0, false, false},             // a unit the form does not offer
		{"set", "9999999999999", "GB", 0, false, false}, // above 2^53 - 1
		{"set", "NaN", "GB", 0, false, false},
		{"set", "0.0000000001", "GB", 0, false, false}, // under a byte: rounded to 0, which is "no limit"
		{"set", "0.000001", "MB", 1, false, true},      // one byte is a limit
		{"", "5", "GB", 0, false, false},
	} {
		got, ok := quotaOf(c.mode, c.value, c.unit)
		switch {
		case ok != c.ok:
			t.Errorf("%+v: ok = %v", c, ok)
		case ok && c.null && got != nil:
			t.Errorf("%+v: %d, want null", c, *got)
		case ok && !c.null && (got == nil || *got != c.want):
			t.Errorf("%+v: %v", c, got)
		}
	}
}

const domainWith2 = `{"accounts":[{"id":"a1","address":"alice@example.test","display_name":"Alice","status":"active"},
 {"id":"a2","address":"bob@example.test","display_name":"Bob","status":"active"}],"next":null}`

// The usage is joined to the accounts by their identifiers: an account the core does not list, or a core that does not
// answer, leaves "—" and the page stands.
func TestTheUsageIsShownBesideTheAccountsAndMissingOnesAreDashes(t *testing.T) {
	rg, _ := signed(t)
	rg.admin.Answers["domain"] = domainDoc
	rg.admin.Answers["accounts"] = domainWith2
	// The core lists them in another order, one more of its own and none for a2.
	rg.core.Usage = map[string][]map[string]any{"d1": {
		{"account": "zz", "used": 1, "limit": 0, "source": "server"},
		{"account": "a1", "used": 2_500_000_000, "limit": 5_000_000_000, "source": "account"},
	}}
	resp, page := rg.get("/admin/domaines/d1")
	if resp.StatusCode != 200 || !strings.Contains(page, "2.5 GB") || !strings.Contains(page, "5 GB (its own)") {
		t.Fatalf("domain = %d %.1500s", resp.StatusCode, page)
	}
	row := page[strings.Index(page, "bob@example.test"):]
	row = row[:strings.Index(row, "</tr>")]
	if strings.Count(row, "—") != 2 || strings.Contains(row, " GB") {
		t.Errorf("the row of an account the core did not list: %s", row)
	}
	// The core refuses, or does not answer: the accounts are shown, with dashes only where the usage would be.
	for _, rf := range []Refusal{{Status: 503, Code: "unavailable"}, {Status: 400, Code: "request"}, {Status: 404, Code: "not-found"}} {
		rg.core.UsageRefuse = &rf
		resp, page = rg.get("/admin/domaines/d1")
		if resp.StatusCode != 200 || !strings.Contains(page, "alice@example.test") || strings.Count(page, "<td>—</td>") != 4 || strings.Contains(page, " GB") {
			t.Errorf("core refusing %s: %d, %d dashes: %.300s", rf.Code, resp.StatusCode, strings.Count(page, "<td>—</td>"), page)
		}
	}
	rg.core.UsageRefuse = nil
}

func TestTheUsageIsAskedForTheSamePageAsTheAccounts(t *testing.T) {
	rg, _ := signed(t)
	rg.admin.Answers["domain"] = domainDoc
	rg.admin.Answers["accounts"] = domainWith2
	rg.core.Usage = map[string][]map[string]any{"d1": {}}
	rg.get("/admin/domaines/d1?after=a0")
	var asked string
	for _, s := range rg.core.Seen {
		if strings.HasPrefix(s, "GET /usage") {
			asked = s
		}
	}
	if asked == "" {
		t.Fatalf("/usage was not asked: %v", rg.core.Seen)
	}
	if q := rg.core.Queries[len(rg.core.Queries)-1]; q != "after=a0&domain=d1" {
		t.Errorf("/usage query = %q", q)
	}
}

func TestTheLimitOfAnAccountIsShownAndSet(t *testing.T) {
	rg, tok := signed(t)
	acc := func(quota string) string {
		return `{"id":"a1","domain":"d1","address":"alice@example.test","aliases":[],"display_name":"Alice","status":"active","created_at":"2026-12-16T10:00:00Z","closed_at":null,"closed_from":null,"factor_since":null,"app_passwords":0,"password_set":null,"locked_until":null,"quota":` + quota + `,"admin":false,"changed":true}`
	}
	rg.admin.Answers["account"] = acc(`{"octets":5000000000}`)
	rg.core.Usage = map[string][]map[string]any{"d1": {{"account": "a1", "used": 1_200_000_000, "limit": 5_000_000_000, "source": "account"}}}
	_, page := rg.get("/admin/comptes/a1")
	if !strings.Contains(page, "1.2 GB") || !strings.Contains(page, "5 GB (its own)") || !strings.Contains(page, `value="set" checked`) {
		i := strings.Index(page, "Limit of the mail")
		t.Errorf("account: %.1200s", page[max(i, 0):])
	}
	rg.admin.Answers["account-quota"] = acc(`{"octets":2500000000}`)
	for _, c := range []struct {
		form url.Values
		body string
	}{
		{url.Values{"mode": {"set"}, "valeur": {"2,5"}, "unite": {"GB"}}, `{"octets":2500000000}`},
		{url.Values{"mode": {"none"}}, `{"octets":0}`},
		{url.Values{"mode": {"server"}}, `{"octets":null}`},
	} {
		resp, _ := rg.post("/admin/comptes/a1/limite", tok, c.form)
		if resp.Header.Get("Location") != "/admin/comptes/a1" {
			t.Fatalf("limit = %s", resp.Header.Get("Location"))
		}
		if id, body := rg.last(); id != "account-quota" || body != c.body {
			t.Errorf("sent %s %s, want %s", id, body, c.body)
		}
	}
	// A limit that is not one is said before any call.
	before := len(rg.admin.Hit)
	rg.post("/admin/comptes/a1/limite", tok, url.Values{"mode": {"set"}, "valeur": {"lots"}, "unite": {"GB"}})
	if len(rg.admin.Hit) != before {
		t.Errorf("a bad limit reached the service")
	}
	if _, p := rg.get("/admin/comptes/a1"); !strings.Contains(p, "This limit is not valid") {
		t.Errorf("not said: %.300s", p)
	}
	// The core's refusal is a sentence.
	rg.admin.Refuse["account-quota"] = Refusal{Status: 422, Code: "bad_quota"}
	rg.post("/admin/comptes/a1/limite", tok, url.Values{"mode": {"none"}})
	if _, p := rg.get("/admin/comptes/a1"); !strings.Contains(p, "This limit is not valid") {
		t.Errorf("refusal: %.300s", p)
	}
}

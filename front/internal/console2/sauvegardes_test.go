// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// settingsOf is the answer of the settings: a store of the shape the test gives, and a backup with a target, one left and
// one ready.
func settingsOf(store string) string {
	const access = `{"endpoint":"https://s3.example.test","region":"eu","bucket":"b-%s","prefix":"p/","ca":false,"access_key":"AK%s","secret":true,"changed_at":"2026-12-01T00:00:00Z"}`
	acc := func(n string) string { return strings.NewReplacer("%s", n).Replace(access) }
	return `{"store":` + store + `,"backup":{"state":"on","target":{"target":"t-main","key_id":"k1","bound_at":"2026-11-01T00:00:00Z","access":` + acc("main") + `},` +
		`"targets":[{"target":"t-old","key_id":"k0","bound_at":"2026-01-01T00:00:00Z","left_at":"2026-10-01T00:00:00Z","keep_until":"2027-01-15T00:00:00Z"}],` +
		`"ready":[{"target":"t-next","key_id":"k2","access":` + acc("next") + `}],"key_file_id":"kf","retention_days":30,"effective_days":60,"until":"2027-02-01T00:00:00Z",` +
		`"beat":{"at":null,"first_left":0,"down_since":null,"down_kind":""},"move_request":null},"db_backup":{"at":"2026-12-16T00:00:00Z"}}`
}

const (
	storeOneTier = `{"kind":"disk","dir":"/srv/mail","spool":"/srv/spool","s3":null,"cold_days":null,"id":null,"cold_id":null}`
	storeTwoTier = `{"kind":"tiered","dir":"","spool":"/srv/spool","s3":{"bucket":"hot"},"cold_days":45,"id":"s1","cold_id":"s2"}`
)

// The page of the backups says what the core says: the retention set and the one that holds, the target without its secret,
// the target left and kept, the targets ready.
func TestThePageOfTheBackupsSaysWhatTheCoreSays(t *testing.T) {
	rg, _ := signed(t)
	rg.admin.Answers["settings"] = settingsOf(storeOneTier)
	_, page := rg.get("/admin/reglages/sauvegardes")
	for _, want := range []string{"30 days", "60 days", "2027-02-01", "t-main", "b-main", "AKmain", "held, never shown", "t-old", "2027-01-15", "t-next", "AKnext",
		`action="/admin/reglages/sauvegardes/retention"`, "« La sauvegarde de la base »"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q: %.600s", want, page)
		}
	}
	if _, raw := rg.get("/admin/reglages"); !strings.Contains(raw, "/admin/reglages/sauvegardes") || !strings.Contains(raw, "/admin/reglages/magasin") {
		t.Error("the settings do not lead to the two pages")
	}
	// No target, nothing ready: the page says so and keeps its form.
	rg.admin.Answers["settings"] = `{"store":` + storeOneTier + `,"backup":{"state":"off","target":null,"targets":[],"ready":[],"key_file_id":"","retention_days":30,"effective_days":30,"until":null,"beat":{"at":null,"first_left":0,"down_since":null,"down_kind":""},"move_request":null},"db_backup":{}}`
	_, page = rg.get("/admin/reglages/sauvegardes")
	if !strings.Contains(page, "writes to no target") || strings.Contains(page, "takes its place on") {
		t.Errorf("without target: %.600s", page)
	}
}

// The retention goes as days, with a fresh proof; the page says what the core says holds.
func TestTheRetentionIsSetWithTheProof(t *testing.T) {
	rg, tok := signed(t)
	rg.core.Factor["root@example.test"] = "123456"
	rg.admin.Answers["settings"] = settingsOf(storeOneTier)
	rg.admin.Refuse["backup-retention"] = Refusal{Status: 403, Code: "reauth"}
	resp, _ := rg.post("/admin/reglages/sauvegardes/retention", tok, url.Values{"jours": {" 45 "}})
	if resp.Header.Get("Location") != "/admin/preuve" {
		t.Fatalf("retention = %s", resp.Header.Get("Location"))
	}
	_, proof := rg.get("/admin/preuve")
	if !strings.Contains(proof, "To set the retention, give your password and a code again.") {
		t.Errorf("the proof page does not say what for: %.400s", proof)
	}
	delete(rg.admin.Refuse, "backup-retention")
	rg.admin.Answers["backup-retention"] = `{"retention_days":45,"effective_days":60,"until":"2027-02-01T00:00:00Z"}`
	resp, _ = rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"right"}, "code": {"123456"}})
	if resp.Header.Get("Location") != "/admin/reglages/sauvegardes" {
		t.Errorf("after the proof = %s", resp.Header.Get("Location"))
	}
	if id, body := rg.last(); id != "backup-retention" || body != `{"days":45}` {
		t.Errorf("replay = %s %s", id, body)
	}
	_, page := rg.get("/admin/reglages/sauvegardes")
	if !strings.Contains(page, "set to 45 days: 60 days hold until 2027-02-01") {
		t.Errorf("the page says: %.800s", page)
	}
	// The core says they are the same: no date.
	rg.admin.Answers["backup-retention"] = `{"retention_days":50,"effective_days":50,"until":null}`
	rg.post("/admin/reglages/sauvegardes/retention", tok, url.Values{"jours": {"50"}})
	_, page = rg.get("/admin/reglages/sauvegardes")
	if !strings.Contains(page, "is set to 50 days.") || strings.Contains(page, "hold until") {
		t.Errorf("same retention: %.800s", page)
	}
}

// What is not a number of days from 1 to 3650 is not sent; what the core refuses is said as the console says it.
func TestTheDaysAreBoundedBeforeAnythingIsSent(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Answers["settings"] = settingsOf(storeTwoTier)
	for _, v := range []string{"", "0", "-3", "3651", "abc", "1.5", "99999999999999999999"} {
		for _, route := range []string{"/admin/reglages/sauvegardes/retention", "/admin/reglages/magasin/age"} {
			resp, _ := rg.post(route, tok, url.Values{"jours": {v}})
			if resp.StatusCode != http.StatusSeeOther {
				t.Errorf("%s %q = %d", route, v, resp.StatusCode)
			}
		}
	}
	if hits(rg, "backup-retention")+hits(rg, "store-cold-days") != 0 {
		t.Error("a value out of bounds was sent")
	}
	_, page := rg.get("/admin/reglages/sauvegardes")
	if !strings.Contains(page, "This is not a number of days") {
		t.Errorf("the refusal is not said: %.500s", page)
	}
	for _, v := range []string{"1", "3650"} {
		rg.admin.Answers["backup-retention"] = `{"retention_days":1,"effective_days":1,"until":null}`
		rg.post("/admin/reglages/sauvegardes/retention", tok, url.Values{"jours": {v}})
		if id, body := rg.last(); id != "backup-retention" || body != `{"days":`+v+`}` {
			t.Errorf("the bound %s: %s %s", v, id, body)
		}
	}
	// A refusal of the core, as the console says it.
	rg.admin.Refuse["backup-retention"] = Refusal{Status: 400, Code: "bad_request"}
	rg.post("/admin/reglages/sauvegardes/retention", tok, url.Values{"jours": {"30"}})
	if _, page = rg.get("/admin/reglages/sauvegardes"); !strings.Contains(page, "The request was not understood.") {
		t.Errorf("bad_request: %.500s", page)
	}
}

// The age of the cold tier: shown and set when the store has two tiers; said and not offered when it has one.
func TestTheAgeOfTheColdTier(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Answers["settings"] = settingsOf(storeTwoTier)
	_, page := rg.get("/admin/reglages/magasin")
	for _, want := range []string{"two (hot and cold)", "45 days", `action="/admin/reglages/magasin/age"`, "s3.bucket"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q: %.600s", want, page)
		}
	}
	rg.admin.Answers["store-cold-days"] = `{"cold_days":90}`
	rg.post("/admin/reglages/magasin/age", tok, url.Values{"jours": {"90"}})
	if id, body := rg.last(); id != "store-cold-days" || body != `{"days":90}` {
		t.Errorf("age = %s %s", id, body)
	}
	if _, page = rg.get("/admin/reglages/magasin"); !strings.Contains(page, "older than 90 days") {
		t.Errorf("the page says: %.600s", page)
	}
	// One tier: no form; and when the core says so anyway, its refusal is said.
	rg.admin.Answers["settings"] = settingsOf(storeOneTier)
	_, page = rg.get("/admin/reglages/magasin")
	if strings.Contains(page, `name="jours"`) || !strings.Contains(page, "one tier only") {
		t.Errorf("one tier: %.600s", page)
	}
	rg.admin.Refuse["store-cold-days"] = Refusal{Status: 409, Code: "not_tiered"}
	rg.post("/admin/reglages/magasin/age", tok, url.Values{"jours": {"90"}})
	if _, page = rg.get("/admin/reglages/magasin"); !strings.Contains(page, "no age for a cold tier to set") {
		t.Errorf("not_tiered: %.600s", page)
	}
}

// A store has two tiers when the core says "tiered" or holds a cold age; its cold id alone, a witness the core keeps, is not one.
func TestStoreTiers(t *testing.T) {
	for _, c := range []struct {
		s    StoreShown
		want bool
	}{{StoreShown{}, false}, {StoreShown{Kind: "s3"}, false}, {StoreShown{Kind: "disk", ColdID: ptr("s2")}, false}, {StoreShown{Kind: "tiered"}, true}, {StoreShown{ColdDays: ptr(30)}, true}} {
		if got := c.s.Tiered(); got != c.want {
			t.Errorf("%+v = %v", c.s, got)
		}
	}
}

func ptr[T any](v T) *T { return &v }

// The pages read afresh what the core holds: after a gesture, the page says what the core now says, whatever the console
// believed it sent.
func TestThePagesReadAfreshWhatTheGestureChanged(t *testing.T) {
	rg, tok := signed(t)
	cold := 45
	rg.admin.Settings = &fakeSettings{Retention: 30, Cold: &cold}
	rg.post("/admin/reglages/sauvegardes/retention", tok, url.Values{"jours": {"120"}})
	if _, page := rg.get("/admin/reglages/sauvegardes"); !strings.Contains(page, "120 days") || strings.Contains(page, "30 days") {
		t.Errorf("retention read afresh: %.700s", page)
	}
	rg.post("/admin/reglages/magasin/age", tok, url.Values{"jours": {"200"}})
	if _, page := rg.get("/admin/reglages/magasin"); !strings.Contains(page, "<strong>200 days</strong>") {
		t.Errorf("age read afresh: %.900s", page)
	}
	// The same store with one tier: the core refuses, the page offers nothing.
	rg.admin.Settings.Cold = nil
	rg.post("/admin/reglages/magasin/age", tok, url.Values{"jours": {"200"}})
	if _, page := rg.get("/admin/reglages/magasin"); !strings.Contains(page, "one tier only") || strings.Contains(page, `name="jours"`) {
		t.Errorf("one tier: %.900s", page)
	}
}

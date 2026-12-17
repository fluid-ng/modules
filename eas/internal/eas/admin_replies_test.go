// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The answers carry the English names and the former ones, with the same values, until the console
// has left the former ones.
func TestAdminListUnderBothNames(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: true})
	_ = s.store.Record("u@x.test", "devA", "iPhone")
	_ = s.store.SetDomainSetting("x.test", DomainSetting{AllowWipe: true})
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminAt("POST", AdminPath+"?account=u@x.test", `{"device":"devA","type":"full"}`))
	if w.Code != http.StatusNoContent {
		t.Fatalf("wipe: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	s.ServeAdmin(w, adminAt("GET", AdminPath+"?account=u@x.test", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d", w.Code)
	}
	var rep struct {
		Devices          []map[string]any `json:"devices"`
		Appareils        []map[string]any `json:"appareils"`
		AllowWipe        *bool            `json:"allow_wipe"`
		EffacementPermis *bool            `json:"effacement_permis"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.AllowWipe == nil || rep.EffacementPermis == nil || !*rep.AllowWipe || !*rep.EffacementPermis {
		t.Errorf("allow_wipe and effacement_permis: %s", w.Body)
	}
	for name, list := range map[string][]map[string]any{"devices": rep.Devices, "appareils": rep.Appareils} {
		if len(list) != 1 {
			t.Fatalf("%s: %v", name, list)
		}
		d := list[0]
		if d["device"] != "devA" || d["appareil"] != "devA" || d["type"] != "iPhone" {
			t.Errorf("%s: device %v", name, d)
		}
		if d["first_seen"] == nil || d["first_seen"] != d["vu"] || d["last_seen"] == nil || d["last_seen"] != d["dernier"] {
			t.Errorf("%s: dates %v", name, d)
		}
		// The kind is stored as before; wipe says it in English.
		if d["wipe"] != "full" || d["effacement"] != WipeFull {
			t.Errorf("%s: wipe %v / effacement %v", name, d["wipe"], d["effacement"])
		}
	}
}

// Each refusal says its reason under both names; a right refused names the right under both.
func TestAdminReasonsUnderBothNames(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: true})
	_ = s.store.Record("u@x.test", "devA", "iPhone")
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.ServeAdmin(w, adminAt("POST", AdminPath+"?account=u@x.test", body))
		return w
	}
	check := func(what string, w *httptest.ResponseRecorder, code int, reason, former string) {
		t.Helper()
		var r map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &r)
		if w.Code != code || r["reason"] != reason || r["raison"] != former {
			t.Errorf("%s: want %d %s/%s, got %d %s", what, code, reason, former, w.Code, strings.TrimSpace(w.Body.String()))
		}
	}
	check("domain not opted in", post(`{"device":"devA","type":"full"}`), http.StatusForbidden, "domain", "domaine")
	_ = s.store.SetDomainSetting("x.test", DomainSetting{AllowWipe: true})
	check("account-only", post(`{"device":"devA","type":"account"}`), http.StatusConflict, "protocol", "protocole")
	check("unknown device", post(`{"device":"devZ","type":"full"}`), http.StatusNotFound, "device", "appareil")
	check("unknown kind", post(`{"device":"devA","type":"partial"}`), http.StatusBadRequest, "type", "type")
	check("no device", post(`{"type":"full"}`), http.StatusBadRequest, "body", "corps")

	w := httptest.NewRecorder()
	s.ServeDomain(w, adminAt("POST", AdminDomainPath+"?domain=x.test", `{}`))
	check("domain body", w, http.StatusBadRequest, "body", "corps")

	m := adminServer(t, &fakeRights{allow: true, admin: "alice@x.test"})
	req := adminAt("GET", AdminPath+"?account=u@x.test", "")
	req.Header.Set("X-Admin-Account", "bob@x.test")
	w = httptest.NewRecorder()
	m.ServeAdmin(w, req)
	check("token and header disagree", w, http.StatusForbidden, "mismatch", "incoherent")

	d := adminServer(t, &fakeRights{only: "none"})
	w = httptest.NewRecorder()
	d.ServeAdmin(w, adminAt("GET", AdminPath+"?account=u@x.test", ""))
	check("right refused", w, http.StatusForbidden, "right", "droit")
	var r map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &r)
	if r["right"] == "" || r["right"] != r["droit"] {
		t.Errorf("the right is named under both names: %v", r)
	}
}

// Every reason has its former name: a missing one would write "raison":"".
func TestFormerReasonsComplete(t *testing.T) {
	for _, reason := range []string{"right", "domain", "protocol", "device", "body", "type", "mismatch"} {
		if formerReasons[reason] == "" {
			t.Errorf("no former name for %q", reason)
		}
	}
	if len(formerReasons) != 7 {
		t.Errorf("formerReasons has %d names, the reasons are 7", len(formerReasons))
	}
}

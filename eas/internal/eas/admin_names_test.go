package eas

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAdminReadsBothNames: the console's easadmin moves to the English names after eas, so eas
// reads both, the query, the body and the wipe kinds, and the registry keeps the stored kind.
func TestAdminReadsBothNames(t *testing.T) {
	cases := map[string]struct{ query, body string }{
		"english":     {"?account=u@x.test", `{"device":"devA","type":"full"}`},
		"former":      {"?compte=u@x.test", `{"appareil":"devA","type":"complet"}`},
		"mixed":       {"?account=u@x.test", `{"appareil":"devA","type":"complet"}`},
		"both, alike": {"?account=U@x.test&compte=u@x.test", `{"device":"devA","appareil":"devA","type":"full"}`},
	}
	for label, c := range cases {
		t.Run(label, func(t *testing.T) {
			fr := &fakeRights{allow: true}
			s := adminServer(t, fr)
			_ = s.store.Record("u@x.test", "devA", "iPhone")
			_ = s.store.SetDomainSetting("x.test", DomainSetting{AllowWipe: true})
			w := httptest.NewRecorder()
			s.ServeAdmin(w, adminAt("POST", AdminPath+c.query, c.body))
			if w.Code != http.StatusNoContent || fr.gotTarget != "u@x.test" {
				t.Fatalf("want 204 on u@x.test, got %d %q, checked %q", w.Code, reasonOf(w), fr.gotTarget)
			}
			if k, _ := s.store.WipePending("u@x.test", "devA"); k != "complet" {
				t.Errorf("stored kind %q, want %q as before", k, "complet")
			}
		})
	}
}

// TestAdminRefusesTwoDifferentNames: an account or a device named twice, differently, is refused,
// not guessed.
func TestAdminRefusesTwoDifferentNames(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: true})
	_ = s.store.Record("u@x.test", "devA", "iPhone")
	_ = s.store.Record("u@x.test", "devB", "iPhone")
	_ = s.store.SetDomainSetting("x.test", DomainSetting{AllowWipe: true})
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminAt("GET", AdminPath+"?account=u@x.test&compte=v@x.test", ""))
	if w.Code != http.StatusBadRequest {
		t.Errorf("two accounts: want 400, got %d", w.Code)
	}
	w = httptest.NewRecorder()
	s.ServeAdmin(w, adminAt("POST", AdminPath+"?account=u@x.test", `{"device":"devA","appareil":"devB","type":"full"}`))
	if w.Code != http.StatusBadRequest || reasonOf(w) != "corps" {
		t.Errorf("two devices: want 400 corps, got %d %q", w.Code, reasonOf(w))
	}
	for _, d := range []string{"devA", "devB"} {
		if k, _ := s.store.WipePending("u@x.test", d); k != "" {
			t.Errorf("%s: nothing must be queued, got %q", d, k)
		}
	}
	w = httptest.NewRecorder()
	s.ServeDomain(w, adminAt("GET", AdminDomainPath+"?domain=x.test&domaine=y.test", ""))
	if w.Code != http.StatusBadRequest {
		t.Errorf("two domains: want 400, got %d", w.Code)
	}
}

// TestAdminAccountOnlyByItsEnglishName: "account" is the account-only wipe, refused as "compte" is.
func TestAdminAccountOnlyByItsEnglishName(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: true})
	_ = s.store.Record("u@x.test", "devA", "iPhone")
	_ = s.store.SetDomainSetting("x.test", DomainSetting{AllowWipe: true})
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminAt("POST", AdminPath+"?account=u@x.test", `{"device":"devA","type":"account"}`))
	if w.Code != http.StatusConflict || reasonOf(w) != "protocole" {
		t.Fatalf("account-only must be 409 protocole, got %d %q", w.Code, reasonOf(w))
	}
}

// TestServeDomainReadsBothNames: the domain query under its English and its former name.
func TestServeDomainReadsBothNames(t *testing.T) {
	for _, q := range []string{"?domain=x.test", "?domaine=x.test"} {
		fr := &fakeRights{allow: true}
		s := adminServer(t, fr)
		w := httptest.NewRecorder()
		s.ServeDomain(w, adminAt("GET", AdminDomainPath+q, ""))
		if w.Code != http.StatusOK || fr.gotTarget != "x.test" {
			t.Errorf("%s: want 200 on x.test, got %d, checked %q", q, w.Code, fr.gotTarget)
		}
	}
}

// adminAt is a console request to this path and query.
func adminAt(method, target, body string) *http.Request {
	var b io.Reader
	if body != "" {
		b = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, b)
	req.Header.Set("X-Admin-Token", "admintok")
	req.Header.Set("X-Admin-Account", "admin@x.test")
	return req
}

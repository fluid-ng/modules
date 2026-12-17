// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// zimbraPrefTimeZoneId may hold several values: the first counts, as for the server.
func TestTimezoneID(t *testing.T) {
	for _, c := range []struct {
		raw  any
		want string
	}{{"Europe/Brussels", "Europe/Brussels"}, {[]any{"Asia/Tokyo", "Europe/Paris"}, "Asia/Tokyo"}} {
		s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": fixed(map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": c.raw}})})
		if id, err := s.TimezoneID(ctxSession); err != nil || id != c.want {
			t.Errorf("%v : %q %v", c.raw, id, err)
		}
		if p := mustJSON(t, f.last("GetPrefs").Body["pref"]); p != `[{"name":"zimbraPrefTimeZoneId"}]` {
			t.Errorf("demande : %s", p)
		}
		if loc := s.Timezone(ctxSession); loc.String() != c.want {
			t.Errorf("%v : fuseau %v", c.raw, loc)
		}
	}
}

func TestWriteTimezone(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{})})
	if err := s.WriteTimezone(ctxSession, "Europe/Paris"); err != nil {
		t.Fatal(err)
	}
	if b := f.last("ModifyPrefs").Body; b["_jsns"] != "urn:zimbraAccount" || mustJSON(t, b["_attrs"]) != `{"zimbraPrefTimeZoneId":"Europe/Paris"}` {
		t.Errorf("%v", b)
	}
}

// The zone is asked once a minute per session: the agenda asks it at each date. Changed by the
// front, it is read again at once; a failure is not kept.
func TestTimezoneKept(t *testing.T) {
	zone := "Europe/Paris"
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{}),
		"GetPrefs": func(map[string]any) any {
			return map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": zone}}
		}})
	asked := func() int {
		n := 0
		for _, name := range f.names() {
			if name == "GetPrefs" {
				n++
			}
		}
		return n
	}
	for range 3 {
		if loc := s.Timezone(ctxSession); loc.String() != "Europe/Paris" {
			t.Fatal(loc)
		}
	}
	other := mail.WithToken(context.Background(), "autre-jeton")
	s.Timezone(other)
	if n := asked(); n != 2 {
		t.Errorf("%d lectures pour deux sessions", n)
	}
	zone = "Asia/Tokyo"
	if err := s.WriteTimezone(ctxSession, zone); err != nil {
		t.Fatal(err)
	}
	if loc := s.Timezone(ctxSession); loc.String() != "Asia/Tokyo" {
		t.Errorf("après le changement : %v", loc)
	}
	if loc := s.Timezone(other); loc.String() != "Europe/Paris" {
		t.Errorf("l'autre session : %v", loc)
	}
}

func TestTimezoneFailureNotKept(t *testing.T) {
	failing := true
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": func(map[string]any) any {
		if failing {
			return newFault("service.FAILURE")
		}
		return map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": "Asia/Tokyo"}}
	}})
	if loc := s.Timezone(ctxSession); loc != time.Local {
		t.Errorf("panne : %v", loc)
	}
	failing = false
	if loc := s.Timezone(ctxSession); loc.String() != "Asia/Tokyo" || len(f.names()) != 2 {
		t.Errorf("après la panne : %v, %v", loc, f.names())
	}
}

func TestZoneCacheDelay(t *testing.T) {
	var z zoneCache
	t0 := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	z.put("a", time.UTC, t0)
	if _, ok := z.get("a", t0.Add(zoneTTL-time.Second)); !ok {
		t.Error("oublié trop tôt")
	}
	if _, ok := z.get("a", t0.Add(zoneTTL)); ok {
		t.Error("gardé trop longtemps")
	}
	z.put("b", time.UTC, t0.Add(zoneTTL))
	if _, kept := z.kept["a"]; kept {
		t.Error("une session échue reste en mémoire")
	}
}

func TestWriteLocale(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{})})
	if err := s.WriteLocale(ctxSession, "fr"); err != nil {
		t.Fatal(err)
	}
	if b := f.last("ModifyPrefs").Body; b["_jsns"] != "urn:zimbraAccount" || mustJSON(t, b["_attrs"]) != `{"zimbraPrefLocale":"fr"}` {
		t.Errorf("%v", b)
	}
}

// The language is read once for a while per session; written by the front, it is read again at once.
func TestLocaleReadAgainAfterAWrite(t *testing.T) {
	locale := "en_US"
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{}),
		"GetPrefs": func(map[string]any) any {
			return map[string]any{"_attrs": map[string]any{"zimbraPrefLocale": locale}}
		}})
	if got, _ := s.Locale(ctxSession); got != "en_US" {
		t.Fatalf("%q", got)
	}
	locale = "fr"
	if got, _ := s.Locale(ctxSession); got != "en_US" {
		t.Errorf("not kept : %q", got)
	}
	if err := s.WriteLocale(ctxSession, "fr"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Locale(ctxSession); got != "fr" {
		t.Errorf("not read again after the write : %q", got)
	}
	_ = f
}

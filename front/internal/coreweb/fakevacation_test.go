// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"strings"
	"time"
	"unicode/utf8"
)

// What the fake plays of the core's VacationResponse (zcs-ng-core, internal/jmapmail/vacation.go): one object, "singleton", updated and
// never made nor destroyed; the dates are UTCDates with a Z; a subject is one line of 998 octets at most, a text 64 Kio, valid UTF-8,
// without NUL; invalidProperties carries no description; a patch that gives the id as it is is the same as none (sameAsServer).
// f.Vacation is the object (nil: the capability is not offered), f.VacationErr an error of the method (RFC 8620, 3.6.2).

// vacationError is an error of the method itself (RFC 8620, 3.6.2), not of an object.
type vacationError string

func vacationText(v any, max int, line bool) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	if !ok || len(s) > max || !utf8.ValidString(s) || strings.Contains(s, "\x00") {
		return false
	}
	return !line || strings.IndexFunc(s, func(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }) < 0
}

func (f *fakeCore) vacationMethod(name string, args map[string]any) (any, bool) {
	if f.Vacation == nil {
		return nil, false
	}
	switch name {
	case "VacationResponse/get":
		if f.VacationErr != "" {
			return vacationError(f.VacationErr), true
		}
		o := map[string]any{"id": "singleton", "isEnabled": false, "fromDate": nil, "toDate": nil, "subject": nil, "textBody": nil, "htmlBody": nil}
		for k, v := range f.Vacation {
			o[k] = v
		}
		return map[string]any{"accountId": args["accountId"], "state": "v1", "list": []any{o}, "notFound": []string{}}, true
	case "VacationResponse/set":
		f.VacationSets = append(f.VacationSets, args)
		res := map[string]any{"accountId": args["accountId"], "oldState": "v1", "newState": "v1", "updated": map[string]any{}, "notUpdated": map[string]any{}}
		bad := func(id string, props ...string) {
			res["notUpdated"].(map[string]any)[id] = map[string]any{"type": "invalidProperties", "properties": props}
		}
		for _, k := range []string{"create", "destroy"} {
			if args[k] != nil {
				res["not"+strings.ToUpper(k[:1])+k[1:]+"d"] = map[string]any{"x": map[string]any{"type": "singleton"}}
			}
		}
		u, _ := args["update"].(map[string]any)
		for id, raw := range u {
			patch, _ := raw.(map[string]any)
			if id != "singleton" {
				res["notUpdated"].(map[string]any)[id] = map[string]any{"type": "notFound"}
				continue
			}
			var refused []string
			next := map[string]any{}
			for k, v := range patch {
				ok := true
				switch k {
				case "id":
					ok = v == "singleton"
					if ok {
						continue
					}
					res["notUpdated"].(map[string]any)[id] = map[string]any{"type": "invalidProperties", "properties": []string{"id"}, "description": "not settable"}
					refused = append(refused, "id")
					continue
				case "isEnabled":
					_, ok = v.(bool)
				case "fromDate", "toDate":
					if v != nil {
						s, isStr := v.(string)
						_, err := time.Parse(time.RFC3339Nano, s)
						ok = isStr && strings.HasSuffix(s, "Z") && err == nil
					}
				case "subject":
					ok = vacationText(v, 998, true)
				case "textBody", "htmlBody":
					ok = vacationText(v, 64<<10, false)
				default:
					res["notUpdated"].(map[string]any)[id] = map[string]any{"type": "invalidProperties", "properties": []string{k}, "description": "not settable"}
					refused = append(refused, k)
					continue
				}
				if !ok {
					refused = append(refused, k)
				}
				next[k] = v
			}
			if len(refused) > 0 {
				if _, done := res["notUpdated"].(map[string]any)[id]; !done {
					bad(id, refused...)
				}
				continue
			}
			for k, v := range next {
				f.Vacation[k] = v
			}
			res["updated"].(map[string]any)[id] = nil
		}
		return res, true
	}
	return nil, false
}

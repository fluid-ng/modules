// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"fmt"
	"slices"
	"strings"
)

// What the fake plays of the core's sharing (zcs-ng-core, jmapmail/sharewith.go, sharing/jmapnames.go): the shareWith of an address book and
// of a folder (the folder's under the core's capability), and the shareWithDomain of both. A row is by the identifier of a principal the
// directory has; a patch goes through the rows that are there (a path into a null shareWith is refused, so is the rights of an entry
// that is not there); mayShare and mayAdmin are never given; mayRename and mayDelete of a folder are given together; a row that
// holds no right is no row; a hundred rows at most; the owner is not in it. The state of the type moves at each change of sharing, and a
// set that asks for another state is refused whole.

var (
	bookRightNames     = []string{"mayRead", "mayWrite", "mayShare", "mayDelete"}
	calendarRightNames = []string{"mayReadFreeBusy", "mayReadItems", "mayWriteAll", "mayWriteOwn", "mayUpdatePrivate", "mayRSVP", "mayShare"}
	folderRightNames   = []string{"mayReadItems", "mayAddItems", "mayRemoveItems", "maySetSeen", "maySetKeywords", "mayCreateChild", "mayRename", "mayDelete",
		"maySubmit", "mayAdmin"}
)

// stateOf is the state of a type: « s » until a sharing changed, then « s » and the count.
func (f *fakeCore) stateOf(typ string) string {
	if n := f.ShareStates[typ]; n > 0 {
		return fmt.Sprintf("s%d", n)
	}
	return "s"
}

// fullRow is a row with each name of the kind: the ones not given are false.
func fullRow(names []string, given map[string]bool) map[string]any {
	out := map[string]any{}
	for _, n := range names {
		out[n] = given[n]
	}
	for n, b := range given {
		if !slices.Contains(names, n) {
			out[n] = b // a name of no right of the kind stays, for the core to refuse it
		}
	}
	return out
}

func rowHolds(row map[string]any) bool {
	for _, v := range row {
		if v == true {
			return true
		}
	}
	return false
}

func asRights(v any) (map[string]bool, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	out := map[string]bool{}
	for k, x := range m {
		b, ok := x.(bool)
		if !ok {
			return nil, false
		}
		out[k] = b
	}
	return out, true
}

// isShareSet says whether a set is only about sharing.
func isShareSet(args map[string]any) bool {
	if args["create"] != nil || args["destroy"] != nil || args["update"] == nil {
		return false
	}
	for _, v := range jobj(args["update"]) {
		for k := range jobj(v) {
			if !strings.HasPrefix(k, "shareWith") {
				return false
			}
		}
	}
	return true
}

// staleShare plays another client that shares just before a write that asks for a state, and says whether the state the write asks for is no
// longer the type's.
func (f *fakeCore) staleShare(name string, args map[string]any) bool {
	st, ok := args["ifInState"].(string)
	if !ok {
		return false
	}
	typ, list := "AddressBook", f.Books
	switch name {
	case "Mailbox/set":
		typ, list = "Mailbox", f.Mailboxes
	case "Calendar/set":
		typ, list = "Calendar", f.Calendars
	}
	if f.StaleShares > 0 {
		f.StaleShares--
		for id := range jobj(args["update"]) {
			if i := slices.IndexFunc(list, func(o map[string]any) bool { return o["id"] == id }); i >= 0 {
				with := jobj(list[i]["shareWith"])
				if with == nil {
					with = map[string]any{}
				}
				names, read := folderRightNames, "mayReadItems"
				switch typ {
				case "AddressBook":
					names, read = bookRightNames, "mayRead"
				case "Calendar":
					names = calendarRightNames
				}
				with["P-team"] = fullRow(names, map[string]bool{read: true})
				list[i]["shareWith"] = with
			}
		}
		if f.ShareStates == nil {
			f.ShareStates = map[string]int{}
		}
		f.ShareStates[typ]++
	}
	return st != f.stateOf(typ)
}

// shareSet plays AddressBook/set and Mailbox/set for a patch of sharing.
func (f *fakeCore) shareSet(typ string, list []map[string]any, args map[string]any) map[string]any {
	names := bookRightNames
	switch typ {
	case "Mailbox":
		names = folderRightNames
	case "Calendar":
		names = calendarRightNames
	}
	updated, notUpdated := map[string]any{}, map[string]any{}
	known := map[string]bool{}
	for _, p := range f.principalList() {
		known[jstr(p["id"])] = true
	}
	for id, v := range jobj(args["update"]) {
		i := slices.IndexFunc(list, func(o map[string]any) bool { return o["id"] == id })
		if i < 0 {
			notUpdated[id] = setRefused("notFound", "")
			continue
		}
		patch := jobj(v)
		f.Patches = append(f.Patches, patch)
		keys := mapKeys(patch)
		if se := checkPointers(keys, patch); se != nil {
			notUpdated[id] = se
			continue
		}
		with := map[string]map[string]any{}
		for k, r := range jobj(list[i]["shareWith"]) {
			with[k] = jobj(r)
		}
		domain := jobj(list[i]["shareWithDomain"])
		var refusal map[string]any
		for _, k := range keys {
			val := patch[k]
			prop, rest, deep := strings.Cut(k, "/")
			parts := strings.Split(rest, "/")
			switch {
			case prop == "shareWith" && !deep:
				with = map[string]map[string]any{}
				for p, r := range jobj(val) {
					rights, ok := asRights(r)
					if !ok {
						refusal = setRefused("invalidProperties", "", "shareWith")
						break
					}
					with[p] = fullRow(names, rights)
				}
			case prop == "shareWith" && len(parts) == 1:
				if len(with) == 0 {
					refusal = setRefused("invalidPatch", "shareWith is null: it is given whole")
				} else if val == nil {
					delete(with, pointerUnescape.Replace(parts[0]))
				} else if rights, ok := asRights(val); ok {
					with[pointerUnescape.Replace(parts[0])] = fullRow(names, rights)
				} else {
					refusal = setRefused("invalidProperties", "", "shareWith")
				}
			case prop == "shareWith" && len(parts) == 2:
				p := pointerUnescape.Replace(parts[0])
				if len(with) == 0 {
					refusal = setRefused("invalidPatch", "shareWith is null: it is given whole")
				} else if with[p] == nil {
					refusal = setRefused("invalidPatch", "shareWith has no entry "+p)
				} else if b, ok := val.(bool); ok {
					with[p][pointerUnescape.Replace(parts[1])] = b
				} else {
					refusal = setRefused("invalidProperties", "", "shareWith")
				}
			case prop == "shareWithDomain" && !deep:
				if val == nil {
					domain = nil
				} else if rights, ok := asRights(val); ok {
					domain = fullRow(names, rights)
				} else {
					refusal = setRefused("invalidProperties", "", "shareWithDomain")
				}
			case prop == "shareWithDomain" && len(parts) == 1:
				if len(domain) == 0 {
					refusal = setRefused("invalidPatch", "shareWithDomain is null: it is given whole")
				} else if b, ok := val.(bool); ok {
					domain[pointerUnescape.Replace(parts[0])] = b
				} else {
					refusal = setRefused("invalidProperties", "", "shareWithDomain")
				}
			default:
				refusal = setRefused("invalidPatch", "shareWith is patched by an entry or by a right: "+k)
			}
			if refusal != nil {
				break
			}
		}
		// What the core refuses of the rows once the patch is read.
		check := func(row map[string]any, prop string) map[string]any {
			for n, b := range row {
				if !slices.Contains(names, n) {
					return setRefused("invalidProperties", "sharing: not a right of this kind: "+n, prop)
				}
				if b == true && (n == "mayShare" || n == "mayAdmin") {
					return setRefused("invalidProperties", "sharing: the right to share further is not given", prop)
				}
			}
			if typ == "Calendar" && row["mayWriteAll"] == true && !(row["mayWriteOwn"] == true && row["mayUpdatePrivate"] == true && row["mayRSVP"] == true) {
				return setRefused("invalidProperties", "sharing: mayWriteAll holds mayWriteOwn, mayUpdatePrivate and mayRSVP", prop)
			}
			if typ == "Mailbox" && row["mayRename"] != row["mayDelete"] {
				return setRefused("invalidProperties", "sharing: mayRename and mayDelete are the one letter x, and are given together", prop)
			}
			return nil
		}
		if refusal == nil {
			for p, row := range with {
				switch {
				case !known[p]:
					refusal = setRefused("invalidProperties", "not a principal of the domain that the account sees", "shareWith")
				case check(row, "shareWith") != nil:
					refusal = check(row, "shareWith")
				}
				if refusal != nil {
					break
				}
			}
			if refusal == nil && domain != nil {
				refusal = check(domain, "shareWithDomain")
			}
			if refusal == nil && len(with)+map[bool]int{true: 1}[domain != nil && rowHolds(domain)] > 100 {
				refusal = setRefused("invalidProperties", "sharing: more than 100 rows on an object", "shareWith")
			}
		}
		if refusal != nil {
			notUpdated[id] = refusal
			continue
		}
		// A row with no right is no row; no row, null.
		var out map[string]any
		for p, row := range with {
			if rowHolds(row) {
				if out == nil {
					out = map[string]any{}
				}
				out[p] = row
			}
		}
		o := list[i]
		was := fmt.Sprint(o["shareWith"], o["shareWithDomain"])
		if out == nil {
			delete(o, "shareWith")
		} else {
			o["shareWith"] = out
		}
		if domain != nil && rowHolds(domain) {
			o["shareWithDomain"] = domain
		} else {
			delete(o, "shareWithDomain")
		}
		if was != fmt.Sprint(o["shareWith"], o["shareWithDomain"]) {
			if f.ShareStates == nil {
				f.ShareStates = map[string]int{}
			}
			f.ShareStates[typ]++
		}
		updated[id] = nil
	}
	return map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": f.stateOf(typ), "updated": updated, "notUpdated": notUpdated}
}

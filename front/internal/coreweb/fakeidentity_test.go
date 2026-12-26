// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"fmt"
	"strings"
)

// identitySet is the fake core's Identity/set (RFC 8621, 6.3), with the refusals of the real one: the address is given at the creation and
// does not change; an address the account may not send from is forbiddenFrom; the main identity (the account's own address) is not
// destroyed; a name has 256 octets at most and no line break; a signature 65 536 octets, with no NUL. invalidProperties carries no description.
func (f *fakeCore) identitySet(args map[string]any) map[string]any {
	res := map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": "s"}
	bad := func(props ...string) map[string]any {
		return map[string]any{"type": "invalidProperties", "properties": props}
	}
	check := func(v map[string]any) map[string]any {
		if n, ok := v["name"].(string); ok && (len(n) > 256 || strings.ContainsAny(n, "\r\n")) {
			return bad("name")
		}
		for _, k := range []string{"htmlSignature", "textSignature"} {
			if s, ok := v[k].(string); ok && (len(s) > 65536 || strings.Contains(s, "\x00")) {
				return bad(k)
			}
		}
		return nil
	}
	index := func(id string) int {
		for i, x := range f.Identities {
			if x["id"] == id {
				return i
			}
		}
		return -1
	}
	if c, _ := args["create"].(map[string]any); c != nil {
		created, notCreated := map[string]any{}, map[string]any{}
		for k, raw := range c {
			v, _ := raw.(map[string]any)
			email, _ := v["email"].(string)
			switch {
			case email == "":
				notCreated[k] = bad("email")
			case containsFold(f.ForbidFrom, email):
				notCreated[k] = map[string]any{"type": "forbiddenFrom"}
			case check(v) != nil:
				notCreated[k] = check(v)
			default:
				f.madeIdentities++
				id := fmt.Sprintf("n%d", f.madeIdentities)
				row := map[string]any{"id": id, "name": "", "email": email, "replyTo": nil, "bcc": nil, "textSignature": "", "htmlSignature": "", "mayDelete": true}
				for _, p := range []string{"name", "replyTo", "bcc", "textSignature", "htmlSignature"} {
					if x, ok := v[p]; ok {
						row[p] = x
					}
				}
				f.Identities = append(f.Identities, row)
				created[k] = map[string]any{"id": id}
			}
		}
		res["created"], res["notCreated"] = created, notCreated
	}
	if u, _ := args["update"].(map[string]any); u != nil {
		updated, notUpdated := map[string]any{}, map[string]any{}
		for id, raw := range u {
			v, _ := raw.(map[string]any)
			i := index(id)
			switch {
			case i < 0:
				notUpdated[id] = map[string]any{"type": "notFound"}
			case v["email"] != nil:
				notUpdated[id] = bad("email")
			case check(v) != nil:
				notUpdated[id] = check(v)
			default:
				for p, x := range v {
					f.Identities[i][p] = x
				}
				updated[id] = nil
			}
		}
		res["updated"], res["notUpdated"] = updated, notUpdated
	}
	if d, _ := args["destroy"].([]any); d != nil {
		destroyed, notDestroyed := []string{}, map[string]any{}
		for _, raw := range d {
			id, _ := raw.(string)
			i := index(id)
			switch {
			case i < 0:
				notDestroyed[id] = map[string]any{"type": "notFound"}
			case f.Identities[i]["mayDelete"] == false:
				notDestroyed[id] = map[string]any{"type": "forbidden"}
			default:
				f.Identities = append(f.Identities[:i], f.Identities[i+1:]...)
				destroyed = append(destroyed, id)
			}
		}
		res["destroyed"], res["notDestroyed"] = destroyed, notDestroyed
	}
	f.IdentitySets = append(f.IdentitySets, args)
	return res
}

func containsFold(l []string, s string) bool {
	for _, x := range l {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

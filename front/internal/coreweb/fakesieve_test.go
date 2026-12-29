// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/fluid-ng/modules/front/internal/sieverules"
)

// What the fake plays of the core's Sieve scripts (zcs-ng-core, jmapmail/sieve.go, RFC 9661): the account's scripts, one active at most; the
// content of a script is a blob, "S" and the SHA-256 of its content, put there by an upload; /set creates, updates (a new blobId) and destroys, and
// activates by onSuccessActivateScript ("#" and a creation id); a name is taken once (alreadyExists), a script is 64 KiB at most (tooLarge), the
// account keeps 16 (overQuota), and a script that does not read, or that uses what the core refuses (redirect, date, variables, regex, vacation...),
// is invalidSieve. f.Sieve is the list of scripts (nil: the core does not offer them).

type fakeScript struct {
	ID, Name, Blob string
	Active         bool
	LastError      string
}

var sieveRefused = []string{"redirect", "date", "variables", "regex", "vacation", "reject", "ereject", "relational", "include", "enotify", "editheader"}

func sieveBlobOf(content string) string {
	d := sha256.Sum256([]byte(content))
	return "S" + hex.EncodeToString(d[:])
}

// sieveText is the content of a blob an upload or a script made.
func (f *fakeCore) sieveText(blob string) (string, bool) {
	if u, ok := f.Uploads[blob]; ok {
		return u.Data, true
	}
	s, ok := f.Blobs[blob]
	return s, ok
}

// sieveCheck is the core's check of a script: its reading, and what it does not run.
func sieveCheck(content string) string {
	cmds, err := sieverules.Commands(content)
	if err != nil {
		return err.Error()
	}
	for _, c := range cmds {
		if c.Name == "require" {
			for _, a := range c.Args {
				for _, r := range a.Strs {
					for _, bad := range sieveRefused {
						if strings.EqualFold(r, bad) {
							return "line 1, column 1: the extension " + r + " is not run by this server"
						}
					}
				}
			}
		}
	}
	if strings.Contains(strings.ToLower(content), "redirect ") {
		return "line 1, column 1: redirect is not run by this server"
	}
	return ""
}

func (f *fakeCore) sieveObject(s fakeScript) map[string]any {
	o := map[string]any{"id": s.ID, "name": s.Name, "blobId": s.Blob, "isActive": s.Active}
	if f.SieveErrors {
		o["lastError"] = nil
		if s.LastError != "" {
			o["lastError"] = map[string]any{"text": s.LastError, "at": "2026-12-22T05:00:00Z"}
		}
	}
	return o
}

func (f *fakeCore) sieveMethod(name string, args map[string]any) (any, bool) {
	if f.Sieve == nil && !f.SieveOn {
		return nil, false
	}
	switch name {
	case "SieveScript/get":
		list := []any{}
		for _, s := range f.Sieve {
			list = append(list, f.sieveObject(s))
		}
		res := map[string]any{"accountId": args["accountId"], "state": f.sieveState(), "list": list, "notFound": []string{}}
		if f.AfterSieveGet != nil {
			f.AfterSieveGet() // what happens in the account right after the reading
		}
		return res, true
	case "SieveScript/set":
		if want, _ := args["ifInState"].(string); want != "" && want != f.sieveState() {
			return sieveError("stateMismatch"), true
		}
		f.SieveSets = append(f.SieveSets, args)
		res := map[string]any{"accountId": args["accountId"], "oldState": f.sieveState(), "newState": f.sieveState(), "created": map[string]any{}, "notCreated": map[string]any{},
			"updated": map[string]any{}, "notUpdated": map[string]any{}}
		refuse := func(list, id, typ, desc string) {
			res[list].(map[string]any)[id] = map[string]any{"type": typ, "description": desc}
		}
		created := map[string]string{}
		taken := func(name, except string) bool {
			for _, s := range f.Sieve {
				if s.Name == name && s.ID != except {
					return true
				}
			}
			return false
		}
		content := func(o map[string]any) (string, string, string) { // content, refusal type, description
			blob, _ := o["blobId"].(string)
			c, ok := f.sieveText(blob)
			switch {
			case !ok:
				return "", "blobNotFound", ""
			case len(c) > 64<<10:
				return "", "tooLarge", "a script is of 65536 octets at most"
			}
			if bad := sieveCheck(c); bad != "" {
				return "", "invalidSieve", bad
			}
			return c, "", ""
		}
		if cr, _ := args["create"].(map[string]any); cr != nil {
			for id, raw := range cr {
				o, _ := raw.(map[string]any)
				nm, _ := o["name"].(string)
				c, typ, desc := content(o)
				switch {
				case len(f.Sieve) >= 16:
					refuse("notCreated", id, "overQuota", "the account keeps 16 scripts at most")
				case typ != "":
					refuse("notCreated", id, typ, desc)
				case taken(nm, ""):
					refuse("notCreated", id, "alreadyExists", "another script of the account has this name")
				default:
					f.madeScripts++
					sid := fmt.Sprintf("sc%d", f.madeScripts)
					b := sieveBlobOf(c)
					if f.Blobs == nil {
						f.Blobs = map[string]string{}
					}
					f.Blobs[b] = c
					f.Sieve = append(f.Sieve, fakeScript{ID: sid, Name: nm, Blob: b})
					created[id] = sid
					res["created"].(map[string]any)[id] = map[string]any{"id": sid, "blobId": b, "isActive": false}
				}
			}
		}
		if up, _ := args["update"].(map[string]any); up != nil {
			for id, raw := range up {
				o, _ := raw.(map[string]any)
				i := -1
				for k, s := range f.Sieve {
					if s.ID == id {
						i = k
					}
				}
				if i < 0 {
					refuse("notUpdated", id, "notFound", "")
					continue
				}
				if _, has := o["blobId"]; has {
					c, typ, desc := content(o)
					if typ != "" {
						refuse("notUpdated", id, typ, desc)
						continue
					}
					b := sieveBlobOf(c)
					if f.Blobs == nil {
						f.Blobs = map[string]string{}
					}
					f.Blobs[b] = c
					f.Sieve[i].Blob, f.Sieve[i].LastError = b, ""
				}
				res["updated"].(map[string]any)[id] = nil
			}
		}
		if on, _ := args["onSuccessActivateScript"].(string); on != "" && len(res["notCreated"].(map[string]any))+len(res["notUpdated"].(map[string]any)) == 0 {
			if cid, ok := strings.CutPrefix(on, "#"); ok {
				on = created[cid]
			}
			for k := range f.Sieve {
				f.Sieve[k].Active = f.Sieve[k].ID == on
			}
		}
		if len(res["created"].(map[string]any))+len(res["updated"].(map[string]any)) > 0 {
			f.SieveState++
			res["newState"] = f.sieveState()
		}
		return res, true
	}
	return nil, false
}

// sieveError is an error of the method itself (RFC 8620, 3.6.2), such as stateMismatch.
type sieveError string

func (f *fakeCore) sieveState() string { return fmt.Sprintf("k%d", f.SieveState+1) }

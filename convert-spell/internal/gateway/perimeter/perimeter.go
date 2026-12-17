// SPDX-License-Identifier: AGPL-3.0-or-later

// Package perimeter decides which mail a grant reaches. The Zimbra token behind a grant opens the
// whole account: this code is the only barrier, so it stays small, and refuses when in doubt.
//
// A perimeter is set at consent and can only narrow the default: all mail but Junk, Trash and the
// shares mounted from other accounts, which are someone else's mail. Applied to the folder tree of
// the moment, it gives the core where to search (roots to search under, roots to leave out), and
// the test every result must pass again before it reaches a client.
package perimeter

import (
	"slices"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// Perimeter is what a grant may read. The zero value is the default perimeter.
type Perimeter struct {
	// Folders, when set, keeps only these folders and what lies under them. Core identifiers:
	// a folder renamed or moved stays itself, and a subfolder created later is in.
	Folders []string `json:"folders,omitempty"`
	// Exclude leaves these folders out, with what lies under them. It wins over Folders.
	Exclude []string `json:"exclude,omitempty"`
	// Since leaves out every message older than this date.
	Since time.Time `json:"since,omitzero"`
	// Window leaves out every message older than this, counted back from the call.
	Window time.Duration `json:"window,omitempty"`
	// TagID keeps only the messages that carry this label: the core's identifier, never its
	// name. A label renamed stays itself, and a label made later under its old name is another.
	TagID string `json:"tag_id,omitempty"`
}

// Resolved is a perimeter applied to one folder tree, at one moment.
type Resolved struct {
	allowed  map[string]bool
	order    []string // allowed folders, in tree order
	tree     map[string]core.Folder
	children map[string][]string // each folder's subfolders, in tree order
	// shareBelow marks the folders with a mounted share somewhere under them. Zimbra's underid:
	// goes into a share mounted under the folder, and a negated term on the share does not take
	// its messages out (trial 14j, on a real mailboxd): such a folder is searched alone.
	shareBelow map[string]bool
	// In are the roots of the allowed subtrees: allowed folders whose parent is not. Exclude are
	// the roots of the subtrees cut out of them: folders left out whose parent is allowed. A folder
	// is allowed exactly when it lies under an In and under no Exclude.
	In, Exclude []string
	After       time.Time // no message before this; zero: no bound
	TagID       string
}

// Resolve applies the perimeter to the account's folder tree, as the core returns it, at now.
// Junk, Trash, mounted shares and folders that do not hold mail are always out, with everything
// under them. A folder whose parent is missing from the tree is out: the tree is not to be trusted.
func (p Perimeter) Resolve(tree []core.Folder, now time.Time) Resolved {
	r := Resolved{allowed: map[string]bool{}, tree: map[string]core.Folder{}, children: map[string][]string{},
		shareBelow: map[string]bool{}, TagID: p.TagID}
	for _, f := range tree {
		r.tree[f.ID] = f
		if f.Parent != "" {
			r.children[f.Parent] = append(r.children[f.Parent], f.ID)
		}
	}
	for _, f := range tree {
		if !f.Mounted {
			continue
		}
		seen := map[string]bool{}
		for cur := f.Parent; cur != "" && !seen[cur]; cur = r.tree[cur].Parent {
			seen[cur] = true
			r.shareBelow[cur] = true
		}
	}
	for _, f := range tree {
		if p.admitsFolder(r.tree, f.ID) {
			r.allowed[f.ID] = true
			r.order = append(r.order, f.ID)
		}
	}
	for _, f := range tree {
		parentAllowed := f.Parent != "" && r.allowed[f.Parent]
		switch {
		case r.allowed[f.ID] && !parentAllowed:
			r.In = append(r.In, f.ID)
		case !r.allowed[f.ID] && parentAllowed:
			r.Exclude = append(r.Exclude, f.ID)
		}
	}
	r.After = p.Since
	if p.Window > 0 {
		if w := now.Add(-p.Window); w.After(r.After) {
			r.After = w
		}
	}
	return r
}

// admitsFolder walks from the folder up to the top. Every exclusion holds for what lies under it;
// with Folders set, one of them must be met on the way.
func (p Perimeter) admitsFolder(tree map[string]core.Folder, id string) bool {
	if id == "" {
		return false // a folder without identifier: the tree is not to be trusted
	}
	met := len(p.Folders) == 0
	seen := map[string]bool{}
	for cur := id; cur != ""; {
		f, ok := tree[cur]
		if !ok || seen[cur] {
			return false // a dangling parent or a cycle: refuse
		}
		seen[cur] = true
		if !f.Mail || f.Mounted || f.Role == core.RoleJunk || f.Role == core.RoleTrash || slices.Contains(p.Exclude, cur) {
			return false
		}
		met = met || slices.Contains(p.Folders, cur)
		cur = f.Parent
	}
	return met
}

// Empty says that nothing is left to search: no call to the core is needed.
func (r Resolved) Empty() bool { return len(r.In) == 0 }

// Folder says whether a folder is inside.
func (r Resolved) Folder(id string) bool { return r.allowed[id] }

// Get returns a folder inside, as the core described it; a folder outside is not found.
func (r Resolved) Get(id string) (core.Folder, bool) {
	if !r.allowed[id] {
		return core.Folder{}, false
	}
	return r.tree[id], true
}

// Folders returns the folders inside, in tree order, as the core described them.
func (r Resolved) Folders() []core.Folder {
	out := make([]core.Folder, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.tree[id])
	}
	return out
}

// Admits is the test every message passes before it reaches a client: its folder is inside, and
// so is every other folder it sits in (Folders), one outside keeping it out whatever the others;
// it is not older than the perimeter allows; and it carries the label when one is required, by
// the label's identifier: a message whose labels the core could not identify is not admitted, and
// the names of its labels are never looked at.
func (r Resolved) Admits(h core.Header) bool {
	for _, id := range h.Folders {
		if !r.allowed[id] {
			return false
		}
	}
	return r.allowed[h.Folder] &&
		(r.After.IsZero() || !h.Date.Before(r.After)) &&
		(r.TagID == "" || slices.Contains(h.TagIDs, r.TagID))
}

// Within narrows the search to some folders the client named, each with what lies under it. Every
// one must be inside, or the answer is false: the caller answers not_found, as for any identifier
// outside the perimeter.
func (r Resolved) Within(folders []string) ([]string, bool) {
	out := make([]string, 0, len(folders))
	for _, id := range folders {
		if !r.allowed[id] {
			return nil, false
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, true
}

// Query adds the perimeter to a client's search: where to search, what to leave out, the label,
// and the later of the two lower date bounds. A folder goes to In, with what lies under it, only
// when no share is mounted anywhere under it; otherwise it goes to Alone, and its allowed
// subfolders follow the same rule. So no term reaches a share: none names one, and none takes in
// a folder one lies under. A folder left out is cut only below a folder of In: below one searched
// alone, nothing of its subfolders comes in. Inside names every folder inside, for a core whose
// message may sit in several.
func (r Resolved) Query(q core.Query, in []string) core.Query {
	if in == nil {
		in = r.In
	}
	q.In, q.Alone, q.Exclude = nil, nil, nil
	seen := map[string]bool{}
	var place func(id string)
	place = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		if !r.shareBelow[id] {
			q.In = append(q.In, id)
			return
		}
		q.Alone = append(q.Alone, id)
		for _, c := range r.children[id] {
			if r.allowed[c] {
				place(c)
			}
		}
	}
	for _, id := range in {
		place(id)
	}
	whole := map[string]bool{}
	for _, id := range q.In {
		whole[id] = true
	}
	for _, id := range r.Exclude {
		// Its parent is allowed: the way up is whole and ends at the top (admitsFolder).
		for cur := r.tree[id].Parent; cur != ""; cur = r.tree[cur].Parent {
			if whole[cur] {
				q.Exclude = append(q.Exclude, id)
				break
			}
		}
	}
	q.Inside = slices.Clone(r.order)
	q.TagID = r.TagID
	if r.After.After(q.After) {
		q.After = r.After
	}
	return q
}

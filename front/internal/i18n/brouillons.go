// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import "sync/atomic"

// drafts is the languages whose texts no person who reads them as their own language has gone through
// yet. A draft language has its file, and is not a language of ours for anything that chooses one: the
// browser's Accept-Language does not select it, the language setting does not list it, and an account
// whose saved preference names it has English, as for a language we lack. ShowDrafts turns that off, for
// the people who review them on a test server.
//
// A draft stops being one in a commit of its own that removes its code from this list, and whose message
// says who went through the texts.
var drafts = map[string]bool{"de": true, "it": true, "es": true}

var showDrafts atomic.Bool

// ShowDrafts makes the draft languages ordinary languages (true), or hides them again (false, the
// default). It is a setting of the server, read once at start.
func ShowDrafts(on bool) { showDrafts.Store(on) }

// Draft says whether the language of this code is a draft, hidden while ShowDrafts is off.
func Draft(code string) bool { return drafts[code] }

// hidden says whether a language is out of reach at this time: a draft, with the drafts not shown.
func hidden(code string) bool { return drafts[code] && !showDrafts.Load() }

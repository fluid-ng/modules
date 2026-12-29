// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeCore plays the socket of the core as its contract says (W1: exchange, account's API, JMAP by Bearer): the
// browser's address is asked on every path, a refusal has its type, a token has its end.
type fakeCore struct {
	Socket string

	mu     sync.Mutex
	Seen   []seen
	Tokens map[string]bool // the tokens given and not ended

	// The account of tok-a.
	Factor   bool // its second factor is set
	Fresh    bool // its token is under a recent proof
	Apps     []string
	Codes    int
	Password string // "" is "right"

	// JMAP, for the token tok-a: the folders of the account, its quota, its identities, and how many times each
	// method was called.
	Mailboxes       []map[string]any
	Quota           []map[string]any
	Identities      []map[string]any
	ForbidFrom      []string         // the addresses Identity/set refuses (forbiddenFrom)
	IdentitySets    []map[string]any // the arguments of each Identity/set
	madeIdentities  int
	Sieve           []fakeScript     // the account's Sieve scripts
	SieveOn         bool             // the core offers them, with none yet
	SieveErrors     bool             // and says the last error of a script (the core's own capability)
	SieveSets       []map[string]any // the arguments of each SieveScript/set
	madeScripts     int
	SieveState      int              // the state of SieveScript: on the core the account's own counter, which moves with every message, a folder, a label, a contact, as with a script written
	KeptFails       string           // a core that cannot read a file for the importance of a list: the error type it answers (serverFail, serverUnavailable)
	GetProps        [][]string       // the properties of each Email/get the core was asked
	AfterSieveGet   func()           // what happens in the account right after a reading of the scripts (a message arrives: SieveState++)
	Vacation        map[string]any   // the VacationResponse of the account (nil: the core does not offer it)
	VacationErr     string           // an error of the method that VacationResponse/get answers
	VacationSets    []map[string]any // the arguments of each VacationResponse/set
	Called          map[string]int
	Emails          []map[string]any          // the Emails of the account, by the properties of RFC 8621
	NoSchedule      bool                      // the core sends no scheduling message (before it did): a CalendarEvent/set that sends is noSupportedScheduleMethods too
	Unreachable     bool                      // an event has someone with no calendar address: a CalendarEvent/set that sends is noSupportedScheduleMethods
	Parsed          map[string]map[string]any // what Email/parse gives of a blob, by blob identifier (a blob that is not here is notFound)
	NotParsable     map[string]bool           // the blobs Email/parse cannot read (notParsable)
	MaxGet          int                       // maxObjectsInGet of the session; 0 is the core's 500
	QueryCap        int                       // the most ids a ContactCard/query gives; 0 is no cap
	made            int                       // the Emails the fake made by a creation
	Uploads         map[string]fakeUpload     // the files uploaded and not yet in a message, by blob identifier
	MaxUpload       int64                     // maxSizeUpload, and the octets of blobs a message takes; 0 is 1 000 000
	UploadStatus    int                       // when set, the upload answers this status with the problem UploadType
	UploadType      string
	Submissions     []map[string]any  // the EmailSubmissions the fake made
	MaxRcpt         int               // the recipients of one message; 0 is the core's 100
	MaxDay          int               // the recipients of the account in a day; 0 is the core's 1000
	PrefsSetFails   bool              // Preferences/set refuses what it is given
	BooksMade       int               // the address books the front made
	cids            map[string]string // the creation identifiers of the request, and what they made (RFC 8620, 5.3)
	NoSubmission    bool              // the core does not know EmailSubmission/set
	LoseAnswer      bool              // the answer of the next request that submits is lost, after it was done
	NoFutureRelease bool              // the core does not list FUTURERELEASE among its submission extensions
	MaxDelayed      int64             // maxDelayedSend in seconds; 0 is the core's 600, -1 none
	NoMDN           bool              // the core does not offer MDN/send
	MaxTags         int               // the labels an account may have; 0 is the core's 200
	NoAccountTags   bool              // the labels are in the capabilities of the session and not of the account
	Tags            []map[string]any  // the labels of the account (Tag/get); nil: the core has none
	MDNPerDay       int               // the receipts of the account in a day; 0 is the core\'s 100
	Receipts        []map[string]any  // the read receipts the fake queued
	SkipThen        bool              // the core does not make the onSuccessUpdateEmail of a submission
	then            any               // the answer of the Email/set that follows an EmailSubmission/set
	MaxSet          int               // maxObjectsInSet of the session; 0 is the core's 500
	MaxCalls        int               // maxCallsInRequest of the session; 0 is the core's 64: a longer request is refused whole
	Blobs           map[string]string // the blobs of the account, by identifier
	Downloads       []string          // what was asked of the download address
	Events          string            // what the event source says when nothing changed, then closes
	StateID         string            // the state of the account as the event source numbers it; "" is the first
	SourcesFull     bool              // the event source answers 429
	Sources         []string          // the queries of the event sources opened, with their Last-Event-ID
	// Shared are the accounts that share with the account of tok-a, by identifier, as the session lists them (RFC 9670,
	// 1.4): the core answers for them the methods it declares for a shared account, and accountNotFound to the rest.
	Shared map[string]*fakeShare
	// The contacts of the account (RFC 9610): its address books and its cards; nil Books: the core has none (see fakecontacts_test.go).
	Books []map[string]any
	Cards []map[string]any
	// StaleSets is how many of the next ContactCard/set that ask for a state are refused as stateMismatch: the card changed since it was read.
	StaleSets int
	// Sharing: the core has JMAP sharing's own capability (a folder's shareWith, the domain's row); ShareStates is how many times the
	// sharing of each type changed.
	Sharing bool
	// VCard: the core has the vCard files (ContactCard/parse and /export). ExportFull: its uploads are over their quota. SetFailsAt: the nth
	// ContactCard/set is a failure of the server. DupWords: how the core says a uid is taken (the front reads the property, not the words).
	MaxRequest        int  // maxSizeRequest of the session, when not 0
	NoUploadURL       bool // the session gives no uploadUrl
	VCard, ExportFull bool
	DropAtParse       bool // the core has dropped the uploads (the oldest unused ones go when a new one does not fit) before a parse reads them
	// ICal: the core has the iCalendar files (CalendarEvent/parse and /export). ExportTooLarge: a calendar is over what one file holds.
	// HiddenUIDs: uids held by what the user does not see (a task, an object /get does not show): a creation of one is forbidden.
	ICal, ExportTooLarge bool
	// Sched: what the core says of its scheduling capability (capScheduling) for the account, by flag (forceSend, counter, answerOffered); nil: the
	// capability is not announced. Forced: the participants an update of CalendarEvent/set flagged scheduleForceSend, in order.
	Sched  map[string]bool
	Forced []ForcedSend
	// using: the capabilities the request in hand names. AnswerRefusal: the type of error CalendarEvent/answerOffered answers with, when a test asks
	// for one; Answered: the calls it took; AnswerEventID: the event it says it made ("": none, a refusal that leaves nothing).
	using         []string
	AnswerRefusal string
	Answered      []map[string]any
	AnswerEventID string
	AnswerMakes   map[string]any // the event the core makes of an answer, put in the calendar
	HiddenUIDs    map[string]bool
	SetFailsAt    int
	DupWords      string
	Exports       []map[string]any // what the front asked of ContactCard/export
	StaleShares   int              // how many of the next sets of sharing that ask for a state find another has just shared: its row is there, the state moved
	ShareStates   map[string]int
	// Patches are the patches the front sent to ContactCard/set, in order: what it wrote of a card, and only that.
	Patches []map[string]any
	// Principals are the entries of the directory beyond the token's own and the shares': the directory the front reads for its
	// « gal » address book.
	Principals []map[string]any
	// The calendars of the account (JMAP Calendars): its calendars and its events as JSCalendar objects; nil Calendars: the core has none
	// (see fakecalendar_test.go). Prefs is the account's Preferences, nil: the core has none. Sets are what the front wrote of the
	// calendars; Queries are the CalendarEvent/query it sent, in order.
	Calendars, CalEvents, CalIdentities []map[string]any
	StaleTimes                          int // the next so many CalendarEvent/set under an ifInState find the events changed since (stateMismatch)
	Prefs                               map[string]any
	Sets                                []map[string]any
	Queries                             []map[string]any
	OccurrenceCache                     []map[string]any
	Copies                              []map[string]any  // what the front asked of CalendarEvent/copy
	QueryClamp                          int               // the most ids a CalendarEvent/query gives; 0 is the core's 1000
	PrefsFail                           bool              // Preferences/get fails
	PrefsContract                       bool              // Preferences has the properties of the settings contract (fakeprefs_test.go)
	NoDestroy                           bool              // Email/set refuses every destruction (forbidden)
	PrefsSets                           []map[string]any  // the patches Preferences/set was given, with the contract
	FailMethod                          map[string]string // a method that fails whole, by name, with the type of its error
	// Methods answer the other calls: the arguments in, the answer out.
	Methods map[string]func(args map[string]any) any
	// Hooks plays the relay of the plugin points (hooks.go; see fakehooks_test.go); nil: the core does not serve the routes.
	Hooks *fakeHooks
}

// fakeShare is an account that shares folders with the account of tok-a.
type fakeShare struct {
	Name      string           // its address, as the GAL gives it
	Books     []map[string]any // its address books, shared with the token's account; nil: it shares none
	Cards     []map[string]any
	Calendars []map[string]any // its calendars, shared with the token's account; nil: it shares none
	CalEvents []map[string]any
	Mailboxes []map[string]any
	Emails    []map[string]any
	Blobs     map[string]string
}

// sharedMethods are the methods the core declares for a shared account (README « Les comptes partagés »).
var sharedMethods = map[string]bool{"Mailbox/get": true, "Mailbox/set": true, "Email/get": true, "Email/query": true, "Email/set": true, "Thread/get": true, "Identity/get": true,
	"Calendar/get": true, "Calendar/set": true, "CalendarEvent/get": true, "CalendarEvent/query": true, "CalendarEvent/parse": true, "CalendarEvent/set": true, "CalendarEvent/copy": true, "ParticipantIdentity/get": true,
	"AddressBook/get": true, "ContactCard/get": true, "ContactCard/query": true, "ContactCard/set": true, "ContactCard/parse": true, "ContactCard/export": true}

type seen struct {
	Method, Path, IP, Auth string
	Body                   map[string]any
}

const fakeEnd = "2030-01-02T03:04:05Z"

func newFakeCore(t *testing.T) *fakeCore {
	t.Helper()
	dir, err := os.MkdirTemp("", "cw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeCore{Socket: filepath.Join(dir, "web.sock"), Tokens: map[string]bool{}}
	l, err := net.Listen("unix", f.Socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return f
}

func refuse(w http.ResponseWriter, status int, kind string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": kind})
}

func (f *fakeCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/jmap/upload/") {
		f.upload(w, r)
		return
	}
	var body map[string]any
	if r.Body != nil {
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body) // the core takes a card of 128 KiB
	}
	ip := r.Header.Get("X-Real-IP")
	f.mu.Lock()
	f.Seen = append(f.Seen, seen{r.Method, r.URL.Path, ip, r.Header.Get("Authorization"), body})
	f.mu.Unlock()
	if ip == "" {
		http.Error(w, "the webmail gives the client's address in X-Real-IP", http.StatusBadRequest)
		return
	}
	str := func(k string) string { s, _ := body[k].(string); return s }
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	if r.URL.Path == "/jmap/eventsource" {
		f.eventSource(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/jmap/download/") {
		f.download(w, r)
		return
	}
	if f.Hooks != nil && (r.URL.Path == hooksPath || strings.HasPrefix(r.URL.Path, hooksPath+"/")) {
		f.hooksRoute(w, r, body)
		return
	}
	switch r.URL.Path {
	case "/auth/login":
		switch str("address") {
		case "a@example.org":
			if str("password") != "right" {
				refuse(w, http.StatusForbidden, "invalid")
				return
			}
			f.give(reply, "tok-a")
		case "coded@example.org":
			reply(map[string]string{"step": "step-1"})
		case "enrol@example.org":
			refuse(w, http.StatusForbidden, "enrol")
		case "locked@example.org", "closed@example.org":
			refuse(w, http.StatusForbidden, "invalid")
		case "down@example.org":
			w.Header().Set("Retry-After", "30")
			refuse(w, http.StatusServiceUnavailable, "unavailable")
		}
	case "/auth/code":
		switch {
		case str("step") != "step-1":
			refuse(w, http.StatusForbidden, "step")
		case str("code") == "000000":
			refuse(w, http.StatusForbidden, "code")
		case str("code") == "999999":
			refuse(w, http.StatusTooManyRequests, "blocked")
		default:
			f.give(reply, "tok-coded")
		}
	case "/auth/logout":
		tok := r.Header.Get("Authorization")
		if len(tok) < 8 {
			refuse(w, http.StatusUnauthorized, "token")
			return
		}
		f.mu.Lock()
		delete(f.Tokens, tok[7:])
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case "/account", "/account/password", "/account/totp/begin", "/account/totp/finish", "/account/totp/remove",
		"/account/recovery-codes", "/account/app-passwords":
		f.account(w, r, body, reply)
	case "/jmap/session":
		f.session(w, r, reply)
	case "/jmap/api":
		f.api(w, r, body, reply)
	default:
		http.NotFound(w, r)
	}
}

// session plays the session of tok-a: the core builds its URLs on its public address, which the front ignores.
func (f *fakeCore) session(w http.ResponseWriter, r *http.Request, reply func(any)) {
	if r.Header.Get("Authorization") != "Bearer tok-a" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	accounts := map[string]any{"A1": map[string]any{"name": "a@example.org", "isPersonal": true, "isReadOnly": false,
		"accountCapabilities": f.accountCaps()}}
	f.mu.Lock()
	for id, sh := range f.Shared {
		// The session lists the accounts that share a folder the token is subscribed to.
		if sh.Books == nil && !slices.ContainsFunc(sh.Calendars, func(c map[string]any) bool { return c["isSubscribed"] == true }) &&
			!slices.ContainsFunc(sh.Mailboxes, func(b map[string]any) bool { return b["isSubscribed"] == true }) {
			continue
		}
		caps := map[string]any{capMail: map[string]any{}}
		if sh.Books != nil {
			caps[capContacts] = map[string]any{}
		}
		if sh.Calendars != nil {
			caps[capCalendars] = map[string]any{}
			if f.ICal {
				caps[capParse] = map[string]any{}
			}
		}
		accounts[id] = map[string]any{"name": sh.Name, "isPersonal": false, "isReadOnly": false, "accountCapabilities": caps}
	}
	f.mu.Unlock()
	caps := map[string]any{capCore: map[string]any{"maxObjectsInGet": f.maxGet(), "maxObjectsInSet": f.maxSet(), "maxCallsInRequest": f.maxCalls(), "maxSizeUpload": f.maxUpload()}, capMail: map[string]any{}, capQuota: map[string]any{}, capPrincipals: map[string]any{}}
	f.mu.Lock()
	if f.MaxRequest > 0 {
		caps[capCore].(map[string]any)["maxSizeRequest"] = f.MaxRequest
	}
	if !f.NoMDN {
		caps[capMDN] = map[string]any{}
	}
	caps[capSubmission] = map[string]any{} // listed empty for the whole core: its limits are the account's (RFC 8621, 1.3.2), see accountCaps
	if f.Tags != nil {
		caps[capTags] = map[string]any{}
	}
	if f.Books != nil {
		caps[capContacts] = map[string]any{}
	}
	if f.Calendars != nil {
		caps[capCalendars] = map[string]any{}
	}
	if f.Sched != nil {
		caps[capScheduling] = map[string]any{}
	}
	if f.Prefs != nil {
		caps[capPreferences] = map[string]any{}
	}
	if f.Sharing {
		caps[capSharing] = map[string]any{}
	}
	if f.VCard {
		caps[capVCard] = map[string]any{}
	}
	if f.ICal {
		caps[capICalendar], caps[capParse] = map[string]any{}, map[string]any{}
	}
	if f.Vacation != nil {
		caps[capVacation] = map[string]any{}
	}
	if f.Sieve != nil || f.SieveOn {
		caps[capSieve] = map[string]any{}
		if f.SieveErrors {
			caps[capSieveErrors] = map[string]any{}
		}
	}
	f.mu.Unlock()
	reply(map[string]any{
		"username":        "a@example.org",
		"accounts":        accounts,
		"primaryAccounts": f.primaryAccounts(),
		"capabilities":    caps,
		"apiUrl":          "https://mail.public.example/jmap/api",
		"downloadUrl":     "https://mail.public.example/jmap/download/{accountId}/{blobId}/{name}?type={type}",
		"uploadUrl":       map[bool]string{true: "", false: "https://mail.public.example/jmap/upload/{accountId}"}[f.NoUploadURL],
		"eventSourceUrl":  "https://mail.public.example/jmap/eventsource?types={types}&closeafter={closeafter}&ping={ping}",
	})
}

// api plays the API for tok-a: each method call is answered by its own, in order.
func (f *fakeCore) api(w http.ResponseWriter, r *http.Request, body map[string]any, reply func(any)) {
	if r.Header.Get("Authorization") != "Bearer tok-a" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.using = strs(body["using"])
	if f.Called == nil {
		f.Called = map[string]int{}
	}
	var out []any
	if calls, _ := body["methodCalls"].([]any); len(calls) > f.maxCalls() {
		// The core refuses the whole request (urn:ietf:params:jmap:error:limit, RFC 8620, 3.6.1).
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{"type": "urn:ietf:params:jmap:error:limit", "limit": "maxCallsInRequest"})
		return
	}
	f.cids = map[string]string{}
	results := map[string]any{} // the answers so far by call identifier, for the back references (RFC 8620, 3.7)
	calls, _ := body["methodCalls"].([]any)
	failedCalls := map[string]bool{} // the calls of this request that answered with an error
	for _, c := range calls {
		call := c.([]any)
		name, args, id := call[0].(string), call[1].(map[string]any), call[2].(string)
		// A reference to a call that failed is an error of its own (RFC 8620, 3.7): the call does not run on what the failed one did not give.
		stale := false
		for k, v := range args {
			if r, ok := v.(map[string]any); ok && strings.HasPrefix(k, "#") && failedCalls[jstr(r["resultOf"])] {
				stale = true
			}
		}
		if stale {
			failedCalls[id] = true
			out = append(out, []any{"error", map[string]string{"type": "invalidResultReference"}, id})
			results[id] = map[string]any{}
			continue
		}
		args = resolveRefs(args, results)
		f.Called[name]++
		// An account that is not the token's own is a shared one, or is not found; a method a shared account does not
		// declare is not found there either.
		acct, _ := args["accountId"].(string)
		var share *fakeShare
		if acct != "" && acct != "A1" {
			share = f.Shared[acct]
			if share == nil || !sharedMethods[name] {
				out = append(out, []any{"error", map[string]string{"type": "accountNotFound"}, id})
				results[id] = map[string]any{}
				continue
			}
		}
		restore := func() {}
		if share != nil {
			// The account's mail is the shared one's for this call.
			ownBoxes, ownEmails, ownBlobs, ownBooks, ownCards := f.Mailboxes, f.Emails, f.Blobs, f.Books, f.Cards
			ownCals, ownEvents := f.Calendars, f.CalEvents
			f.Mailboxes, f.Emails, f.Blobs, f.Books, f.Cards = share.Mailboxes, share.Emails, share.Blobs, share.Books, share.Cards
			f.Calendars, f.CalEvents = share.Calendars, share.CalEvents
			restore = func() {
				share.Cards = f.Cards // what a write changed in the share stays there
				share.Calendars, share.CalEvents = f.Calendars, f.CalEvents
				f.Mailboxes, f.Emails, f.Blobs, f.Books, f.Cards = ownBoxes, ownEmails, ownBlobs, ownBooks, ownCards
				f.Calendars, f.CalEvents = ownCals, ownEvents
			}
		}
		if t := f.FailMethod[name]; t != "" { // a method the test makes fail, with the type of error given
			restore()
			out = append(out, []any{"error", map[string]string{"type": t}, id})
			failedCalls[id] = true
			results[id] = map[string]any{}
			continue
		}
		// What the core refuses, as the core refuses it: a property it does not know, more ids than maxObjectsInGet.
		if typ, text := f.refuses(name, args); typ != "" {
			restore()
			out = append(out, []any{"error", map[string]string{"type": typ, "description": text}, id})
			results[id] = map[string]any{}
			continue
		}
		var res any
		switch name {
		case "Mailbox/get":
			boxes := f.Mailboxes
			if args["ids"] != nil {
				boxes = byIDs(f.Mailboxes, strs(args["ids"]))
			}
			res = map[string]any{"accountId": args["accountId"], "state": f.stateOf("Mailbox"), "list": boxes, "notFound": []string{}}
		case "Principal/get":
			// The directory: the token's own principal with its account, the owners that share with it (subscribed to or
			// not), each with its account, and the entries the test adds; the ids asked, or all of them.
			list := f.principalList()
			if ids := strs(args["ids"]); args["ids"] != nil {
				list = byIDs(list, ids)
			}
			res = map[string]any{"accountId": args["accountId"], "state": "s", "list": pickProps(list, strs(args["properties"])), "notFound": []string{}}
		case "Mailbox/set":
			if isShareSet(args) {
				res = f.shareSet("Mailbox", f.Mailboxes, args)
			} else {
				res = f.mailboxSet(args)
			}
		case "EmailSubmission/set":
			if f.NoSubmission {
				restore()
				out = append(out, []any{"error", map[string]string{"type": "unknownMethod"}, id})
				continue
			}
			res, f.then = f.submissionSet(args)
		case "Tag/set":
			res = f.tagSet(args)
		case "Tag/get":
			res = map[string]any{"accountId": args["accountId"], "state": "s", "list": f.Tags, "notFound": []string{}}
		case "MDN/send":
			var then any
			if res, then = f.mdnSend(args); res == nil {
				restore()
				out = append(out, []any{"error", map[string]string{"type": "invalidArguments"}, id})
				continue
			}
			f.then = then
		case "EmailSubmission/query", "EmailSubmission/get":
			if f.NoSubmission {
				restore()
				out = append(out, []any{"error", map[string]string{"type": "unknownMethod"}, id})
				results[id] = map[string]any{}
				continue
			}
			if name == "EmailSubmission/get" {
				res = f.submissionGet(args)
			} else {
				res = f.submissionQuery(args)
			}
		case "Quota/get":
			res = map[string]any{"accountId": args["accountId"], "state": "s", "list": f.Quota, "notFound": []string{}}
		case "Identity/set":
			res = f.identitySet(args)
		case "Identity/get":
			res = map[string]any{"accountId": args["accountId"], "state": "s", "list": f.Identities, "notFound": []string{}}
		default:
			if m := f.Methods[name]; m != nil {
				f.mu.Unlock()
				res = m(args)
				f.mu.Lock()
			} else if r, ok := f.contactMethod(name, args); ok {
				res = r
			} else if r, ok := f.calendarMethod(name, args); ok {
				res = r
			} else if r, ok := f.sieveMethod(name, args); ok {
				if e, isErr := r.(sieveError); isErr {
					restore()
					out = append(out, []any{"error", map[string]string{"type": string(e)}, id})
					continue
				}
				res = r
			} else if r, ok := f.vacationMethod(name, args); ok {
				if e, isErr := r.(vacationError); isErr {
					restore()
					out = append(out, []any{"error", map[string]string{"type": string(e)}, id})
					continue
				}
				res = r
			} else if r, ok := f.mailMethod(name, args); ok {
				res = r
			} else {
				restore()
				out = append(out, []any{"error", map[string]string{"type": "unknownMethod"}, id})
				continue
			}
		}
		restore()
		b, _ := json.Marshal(res)
		var plain any
		_ = json.Unmarshal(b, &plain)
		results[id] = plain
		out = append(out, []any{name, res, id})
		if f.then != nil {
			out = append(out, []any{"Email/set", f.then, id})
			f.then = nil
		}
		if name == "EmailSubmission/set" && f.LoseAnswer {
			// The request was served and the answer never came back.
			f.LoseAnswer = false
			w.WriteHeader(http.StatusBadGateway)
			return
		}
	}
	reply(map[string]any{"methodResponses": out, "sessionState": "s"})
}

// account plays the account's API for the token tok-a (and the enrolment of enrol@example.org, without a token).
func (f *fakeCore) account(w http.ResponseWriter, r *http.Request, body map[string]any, reply func(any)) {
	str := func(k string) string { s, _ := body[k].(string); return s }
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := r.Header.Get("Authorization")
	if r.URL.Path == "/account/totp/begin" && auth == "" {
		// The core reads the password first (a wrong one is invalid, whoever the account is), then asks whether the
		// account has a set-up to do before its first session.
		switch {
		case str("password") != "right":
			refuse(w, http.StatusForbidden, "invalid")
			return
		case str("address") != "enrol@example.org":
			refuse(w, http.StatusForbidden, "not-enrolling")
			return
		}
		reply(map[string]string{"uri": "otpauth://totp/x:enrol?secret=ENROLSECRET&issuer=x", "step": "enrol-step"})
		return
	}
	if r.URL.Path == "/account/totp/begin" && f.Factor && auth != "" {
		refuse(w, http.StatusConflict, "factor")
		return
	}
	if r.URL.Path == "/account/totp/remove" && !f.Factor && auth != "" {
		refuse(w, http.StatusConflict, "no-factor")
		return
	}
	if r.URL.Path == "/account/totp/finish" && auth == "" && str("step") != "enrol-step" {
		refuse(w, http.StatusForbidden, "step")
		return
	}
	if auth != "Bearer tok-a" && !(r.URL.Path == "/account/totp/finish" && auth == "") {
		refuse(w, http.StatusUnauthorized, "token")
		return
	}
	proof := func() bool {
		if !f.Fresh {
			refuse(w, http.StatusForbidden, "reauth")
		}
		return f.Fresh
	}
	switch r.URL.Path {
	case "/account":
		reply(map[string]any{
			"password":       map[string]any{"minLength": 15, "maxBytes": 1024, "denylist": true},
			"secondFactor":   map[string]any{"required": false, "enabled": f.Factor, "recoveryCodes": f.Codes},
			"appPasswords":   true,
			"trustedDevices": false,
		})
	case "/account/password":
		// The core judges the new password first, against its rules, before it reads the current one and the code.
		switch {
		case len(str("new")) < 15:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]any{"error": "weak", "rule": "short", "n": 15})
		case str("current") != "right" && str("current") != f.Password:
			refuse(w, http.StatusForbidden, "invalid")
		case f.Factor && str("code") != "123456":
			refuse(w, http.StatusForbidden, "code")
		default:
			f.Password = str("new")
			f.Tokens["tok-a2"] = true
			reply(map[string]string{"token": "tok-a2", "expires": fakeEnd})
		}
	case "/account/totp/begin":
		if f.Factor {
			refuse(w, http.StatusConflict, "factor")
			return
		}
		reply(map[string]string{"uri": "otpauth://totp/x:a?secret=JBSWY3DP&issuer=x", "step": "step-enrol"})
	case "/account/totp/finish":
		if str("code") != "123456" {
			refuse(w, http.StatusForbidden, "code")
			return
		}
		f.Factor, f.Codes = true, 10
		reply(map[string]any{"token": "tok-a3", "expires": fakeEnd, "codes": []string{"aaaa1111", "bbbb2222"}})
	case "/account/totp/remove":
		if proof() {
			f.Factor, f.Codes = false, 0
			w.WriteHeader(http.StatusNoContent)
		}
	case "/account/recovery-codes":
		if proof() {
			f.Codes = 10
			reply(map[string]any{"codes": []string{"cccc3333", "dddd4444"}})
		}
	case "/account/app-passwords":
		switch r.Method {
		case http.MethodGet:
			out := []map[string]string{}
			for _, n := range f.Apps {
				out = append(out, map[string]string{"name": n, "created": fakeEnd})
			}
			reply(map[string]any{"appPasswords": out})
		case http.MethodPost:
			if !proof() {
				return
			}
			for _, n := range f.Apps {
				if n == str("name") {
					refuse(w, http.StatusConflict, "taken")
					return
				}
			}
			f.Apps = append(f.Apps, str("name"))
			reply(map[string]string{"password": "app-secret"})
		case http.MethodDelete:
			f.Apps = slices.DeleteFunc(f.Apps, func(n string) bool { return n == str("name") })
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

func (f *fakeCore) give(reply func(any), token string) {
	f.mu.Lock()
	f.Tokens[token] = true
	f.mu.Unlock()
	reply(map[string]string{"token": token, "expires": fakeEnd})
}

// ForcedSend is what an update of an event set on participants: the flag scheduleForceSend (never kept) and whether the call asked to send.
type ForcedSend struct {
	ID           string
	Participants []string
	Sent         bool
}

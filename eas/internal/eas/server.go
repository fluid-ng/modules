// SPDX-License-Identifier: AGPL-3.0-or-later

// Package eas is a proof of concept of an Exchange ActiveSync server for Zimbra, in Go.
//
// Its layout and its protocol choices follow ActiveSync/ in SOGo (BSD-3, see LICENSE.SOGo); change
// tracking goes through SyncRequest and NoOp instead of IMAP. See README.md.
package eas

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/clientaddr"
	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

const (
	// Path is the address devices call.
	Path = "/Microsoft-Server-ActiveSync"

	typeWBXML     = "application/vnd.ms-sync.wbxml"
	serverVersion = "14.1"
	versions      = "14.0,14.1"
	commands      = "Sync,SendMail,SmartForward,SmartReply,FolderSync,FolderCreate,FolderDelete,FolderUpdate,MoveItems,GetItemEstimate,Settings,Ping,ItemOperations,Provision,Search,ResolveRecipients,MeetingResponse"

	maxDeviceID = 128  // length of a DeviceId
	maxRefusals = 4096 // pairs kept: the brake must not turn into a memory leak
	// statusProvisionRequired is HTTP 449, "Retry after sending a PROVISION command" (MS-ASHTTP): it
	// forces a device to Provision, where a pending remote wipe is delivered.
	statusProvisionRequired = 449
	maxRequestSize          = 64 << 20 // SendMail and friends: a sent message arrives whole, attachments included
	maxWBXMLSize            = 8 << 20  // every other command is a small WBXML document

	// Zimbra calls bounded per request: a single request must not fan out without limit.
	maxCollections = 64  // Collections in one Sync or GetItemEstimate
	maxFetches     = 64  // Fetch in one ItemOperations
	maxMoves       = 128 // Move in one MoveItems
	maxPingFolders = 64  // Folders watched by one Ping
	// Ping holds a long wait on a Zimbra session; the webmail shares the account's session budget.
	maxPingsPerAccount = 8

	// The Ping bookkeeping maps are bounded: losing an entry only costs a re-scan or a repeated
	// notice, so an overflow may evict, and a flood cannot grow them without end.
	maxWaits   = 50_000
	maxNotices = 50_000
	// A closed account, or one that lost ActiveSync, keeps its access this long at most: the next
	// session checks the password and the attribute again. Project decision, 2026-11-07.
	sessionLifetime = 15 * time.Minute
	refusalLifetime = 5 * time.Minute
)

// Server answers devices.
type Server struct {
	src      Source
	store    *StateStore
	registry *wbxml.Registry
	logger   *slog.Logger
	clients  *clientaddr.Resolver
	rights   Rights // the console interface's right check; nil turns the interface off

	// Accounts, when set, lists the lower-case addresses allowed in. Anyone else is refused without
	// reaching the mail server.
	Accounts map[string]bool

	// MaxHeartbeat and MinHeartbeat bound the wait of a Ping, in seconds.
	MaxHeartbeat, MinHeartbeat int
	// MaxResponseSize bounds what a response holds in memory, in bytes.
	MaxResponseSize int

	logins *loginLimiter

	mu             sync.Mutex
	sessions       map[[32]byte]session
	refusals       map[[32]byte]time.Time // refused pairs, until when
	pings          map[string]*pinger
	pingsByAccount map[string]int            // concurrent Pings held per account
	waits          map[string]mail.WaitState // wait session of each device, kept from one Ping to the next
	notices        map[string]notice         // last change told to each device, by folder
}

// pinger owns a device's live Ping, so a later Ping can tell whether it still holds the slot.
type pinger struct{ cancel context.CancelFunc }

// session keeps the token of an account and password pair: a device presents itself on every
// request, and AuthRequest is costly. Without a token, the account is not enabled.
type session struct {
	token   string
	owner   string     // the account's own name, in lower case (request.owner)
	mine    []string   // the account's addresses: its name, then its aliases
	lang    *i18n.Lang // the account's language (zimbraPrefLocale, English by default), read once
	expires time.Time
}

// NewServer returns a server on this source.
func NewServer(src Source, store *StateStore, logger *slog.Logger) *Server {
	return &Server{src: src, store: store, registry: wbxml.DefaultRegistry(), logger: logger, clients: clientaddr.New(logger),
		logins:       newLoginLimiter(time.Now),
		MaxHeartbeat: 3540, MinHeartbeat: 60, MaxResponseSize: 64 << 20, sessions: map[[32]byte]session{}, refusals: map[[32]byte]time.Time{}, pings: map[string]*pinger{},
		pingsByAccount: map[string]int{}, waits: map[string]mail.WaitState{}, notices: map[string]notice{}}
}

// TrustProxies names the reverse proxies in front of this server (see clientaddr.Resolver.Trust).
func (s *Server) TrustProxies(list string) error { return s.clients.Trust(list) }

// request is a command under way.
type request struct {
	ctx context.Context
	// owner is the account's own name, as Zimbra gives it, in lower case. It keys everything kept for
	// the device (its registry line, a pending wipe, its sync state, its Ping), so the console, which
	// names the account the same way, finds them whatever name the device signed in with.
	owner string
	lang  *i18n.Lang // the account's language, from the session; nil is English
	// who is the account in the calendar: the name the device signed in with, without a Windows
	// domain, organises what the device creates; any of the account's addresses is the account.
	who         identity
	device      string
	deviceType  string
	command     string
	version     string
	contentType string
	element     string // ItemId of the URL, for SmartReply as message/rfc822
	noSentCopy  bool   // SaveInSent=F in the URL, for a raw message/rfc822 request
	body        []byte
	doc         *wbxml.Element
}

// statusRecorder remembers the status of a response, and the account, for the log.
type statusRecorder struct {
	http.ResponseWriter
	status  int
	account string
}

func (w *statusRecorder) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// shortHash names an account in a log without writing the address itself.
func shortHash(s string) string {
	if s == "" {
		return ""
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:4])
}

// logError keeps a Zimbra fault's code out of its free-text reason, which may name an address.
func logError(err error) string {
	var f *zimbra.Fault
	if errors.As(err, &f) {
		return f.Code
	}
	return err.Error()
}

// ServeHTTP logs one line per request: never a body, a password, a subject or an address. The
// account is a short hash, so a line can be tied to a complaint without naming the person.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	s.serve(rec, r)
	q := r.URL.Query()
	s.logger.Info("eas: request", "method", r.Method, "command", q.Get("Cmd"), "device", q.Get("DeviceId"),
		"type", q.Get("DeviceType"), "account", shortHash(rec.account), "http", rec.status, "ms", time.Since(start).Milliseconds())
}

// validDeviceID accepts the device ids that real ActiveSync clients use — letters, digits, and the
// marks `.`, `_`, `:` and `-` — up to maxDeviceID, and nothing else. The id is device-controlled and
// becomes a registry key, a part of a state-file name, a console line and a wipe target, so bounding
// it keeps all of those clean; a device id outside this gets a 400. The set matches the console's own
// filter, so the two never disagree on what an id may contain.
func validDeviceID(s string) bool {
	if s == "" || len(s) > maxDeviceID {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '_', r == ':', r == '-':
		default:
			return false
		}
	}
	return true
}

func (s *Server) serve(w *statusRecorder, r *http.Request) {
	w.Header().Set("MS-Server-ActiveSync", serverVersion)
	if r.Method != http.MethodOptions && r.Method != http.MethodPost {
		w.Header().Set("Allow", "OPTIONS, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	account, password, ok := r.BasicAuth()
	if !ok {
		s.refuse(w)
		return
	}
	if _, after, found := strings.Cut(account, `\`); found {
		account = after
	}
	w.account = account
	if s.Accounts != nil && !s.Accounts[strings.ToLower(account)] {
		s.refuse(w)
		return
	}
	addr := s.clients.Addr(r)
	ctx := r.Context()
	// A loopback address stays out: it would tell the mail server nothing about
	// the device.
	if addr.IsValid() && !addr.IsLoopback() {
		ctx = mail.WithClientIP(ctx, addr.String())
	}
	key := sha256.Sum256([]byte(account + "\x00" + password))
	o, err := s.open(ctx, addr, key, account, password)
	// A wrong password and an account without ActiveSync answer the same 401: the response must not
	// tell a guesser which passwords are right on accounts it may not use.
	if errors.Is(err, mail.ErrCredentials) || errors.Is(err, errNotEnabled) {
		s.refuse(w)
		return
	}
	if err != nil {
		s.logger.Error("eas: login", "error", logError(err))
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	token, owner := o.token, o.owner
	w.account = owner // from here, the log ties the line to the account, not to the name typed
	if r.Method == http.MethodOptions {
		hdr := w.Header()
		hdr.Set("Allow", "OPTIONS, POST")
		hdr.Set("Public", "OPTIONS, POST")
		hdr.Set("MS-ASProtocolVersions", versions)
		hdr.Set("MS-ASProtocolCommands", commands)
		return
	}

	q := r.URL.Query()
	rq := &request{ctx: mail.WithToken(ctx, token), owner: owner, lang: o.lang, who: newIdentity(account, o.mine...), device: q.Get("DeviceId"), deviceType: q.Get("DeviceType"),
		command: q.Get("Cmd"), version: r.Header.Get("MS-ASProtocolVersion"), contentType: r.Header.Get("Content-Type"), element: q.Get("ItemId"),
		noSentCopy: q.Get("SaveInSent") == "F"}
	if rq.command == "" || !validDeviceID(rq.device) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Before this version, a device's line and state were kept under the name it signed in with. If
	// that was not the account's own name, they move to it, the first time the device is seen under it.
	// A failure answers 503, so the device comes back: going on would note it afresh under the
	// account's name, and its old state would never be adopted, at the cost of a whole new sync.
	if account != owner {
		moved, err := s.store.Adopt(account, owner, rq.device)
		if err != nil {
			s.logger.Error("eas: adoption", "error", logError(err))
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if moved {
			s.logger.Info("eas: device adopted", "account", shortHash(owner), "device", rq.device)
		}
	}
	// Note the device for the console's listing. Best-effort: a registry failure must not fail sync.
	if err := s.store.Record(owner, rq.device, rq.deviceType); err != nil {
		s.logger.Warn("eas: registry", "error", logError(err))
	}
	// A pending remote wipe is delivered through Provision: force the device there with a 449 on any
	// other command, until it has provisioned and acknowledged the wipe.
	if rq.command != "Provision" {
		if kind, err := s.store.WipePending(owner, rq.device); err != nil {
			s.logger.Warn("eas: registry", "error", logError(err))
		} else if kind != "" {
			w.WriteHeader(statusProvisionRequired)
			return
		}
	}
	// Only the commands that carry a raw message may be large; every other body is a small WBXML
	// document, and reading more would waste memory before the parser's node bound even applies.
	limit := int64(maxWBXMLSize)
	switch rq.command {
	case "SendMail", "SmartReply", "SmartForward":
		limit = maxRequestSize
	}
	rq.body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	if len(rq.body) > 0 && !strings.HasPrefix(rq.contentType, "message/rfc822") {
		d, err := wbxml.Unmarshal(rq.body, s.registry)
		if err != nil {
			s.logger.Warn("eas: unreadable request", "command", rq.command, "error", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		rq.doc = d.Root
	}

	rep, err := s.dispatch(rq)
	switch {
	case errors.Is(err, errCommand):
		w.WriteHeader(http.StatusNotImplemented)
		return
	case errors.Is(err, errTooMany):
		w.WriteHeader(http.StatusBadRequest)
		return
	case errors.Is(err, mail.ErrSession):
		// The token has expired: the device replays the request and opens a new session.
		s.forget(key)
		s.refuse(w)
		return
	case err != nil:
		// A 500 must always say why, so a device's trouble can be chased from the log alone — never
		// with an address or a body. A canceled context means the device, or its proxy, hung up
		// before the command finished: the work was abandoned, not faulted, so it is noted plainly
		// rather than raised to an error.
		if ctx.Err() != nil {
			s.logger.Warn("eas: command abandoned", "command", rq.command, "cause", logError(ctx.Err()))
		} else {
			s.logger.Error("eas: command", "command", rq.command, "error", logError(err))
		}
		w.WriteHeader(http.StatusInternalServerError)
		return
	case rep == nil:
		return
	}
	b, err := wbxml.Marshal(&wbxml.Document{Root: rep}, s.registry)
	if err != nil {
		s.logger.Error("eas: response", "command", rq.command, "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", typeWBXML)
	_, _ = io.Copy(w, bytes.NewReader(b))
}

var errCommand = errors.New("unsupported command")

// errTooMany reports a request that asks for more items than one request may fan out to Zimbra.
var errTooMany = errors.New("too many items in one request")

// errNotEnabled reports an account that may not use a mobile device.
var errNotEnabled = errors.New("mobile sync not enabled")

// errNoAccountName reports a session whose account has no name: nothing kept for the device could be
// found again under it, nor a wipe reach it.
var errNoAccountName = errors.New("no account name")

func (s *Server) dispatch(rq *request) (*wbxml.Element, error) {
	switch rq.command {
	case "Provision":
		return s.provision(rq)
	case "FolderSync":
		return s.folderSync(rq)
	case "Sync":
		return s.sync(rq)
	case "GetItemEstimate":
		return s.estimate(rq)
	case "Ping":
		return s.ping(rq)
	case "ItemOperations":
		return s.operations(rq)
	case "MoveItems":
		return s.moveItems(rq)
	case "Settings":
		return s.settings(rq)
	case "SendMail", "SmartReply", "SmartForward":
		return s.send(rq)
	case "Search":
		return s.search(rq)
	case "ResolveRecipients":
		return s.resolveRecipients(rq)
	case "MeetingResponse":
		return s.meetingResponse(rq)
	case "FolderCreate":
		return s.createFolder(rq)
	case "FolderUpdate":
		return s.updateFolder(rq)
	case "FolderDelete":
		return s.deleteFolder(rq)
	}
	return nil, errCommand
}

func (s *Server) refuse(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="ActiveSync"`)
	w.WriteHeader(http.StatusUnauthorized)
}

// revoke invalidates an expired session's token on Zimbra, in the background so it never holds up the
// request that triggered it. A token left behind lingers for the whole auth-token lifetime (two days
// by default), so a revocation that does not take must be visible in the log — never silently lost.
func (s *Server) revoke(ctx context.Context, token string) {
	if token == "" {
		return
	}
	go func() {
		if err := s.src.Logout(context.WithoutCancel(ctx), token); err != nil {
			s.logger.Warn("eas: token not revoked", "error", logError(err))
		}
	}()
}

// open returns the session: its token, the account's own name in lower case, and its addresses.
func (s *Server) open(ctx context.Context, addr netip.Addr, key [32]byte, account, password string) (session, error) {
	// The brake comes before the session cache: a pair that has exhausted its budget is refused even
	// when the right password has a session that another address opened and cached, so a guesser who
	// lands the password on a saturated address cannot ride that cache past the brake.
	if s.logins.saturated(addr, account) {
		s.logger.Info("eas: login throttled")
		return session{}, mail.ErrCredentials
	}
	s.mu.Lock()
	o, ok := s.sessions[key]
	until, refused := s.refusals[key]
	s.mu.Unlock()
	if ok && time.Now().Before(o.expires) {
		if o.token == "" {
			return session{}, errNotEnabled
		}
		return o, nil
	}
	// This pair's session has expired and is about to be re-opened: its old token lingers on Zimbra
	// for the whole auth-token lifetime (two days by default) unless it is revoked.
	if ok && o.token != "" {
		s.revoke(ctx, o.token)
	}
	// A device with a stale password insists on the same pair: its own cached refusal answers,
	// without spending the limiter's budget, so one stuck device cannot lock a whole account out.
	if refused && time.Now().Before(until) {
		return session{}, mail.ErrCredentials
	}
	// A new pair (a guess) costs an attempt. Over the limit, it is answered like a wrong password.
	if wait := s.logins.reserve(addr, account); wait > 0 {
		s.logger.Info("eas: login throttled")
		return session{}, mail.ErrCredentials
	}
	token, err := s.src.Login(ctx, account, password)
	var acct Account
	owner := ""
	if err == nil {
		acct, err = s.src.Access(mail.WithToken(ctx, token))
		owner = strings.ToLower(strings.TrimSpace(acct.Name))
		if err == nil && acct.MobileSync && owner == "" {
			err = errNoAccountName
		}
		if err != nil || !acct.MobileSync {
			_ = s.src.Logout(ctx, token)
		}
	}
	enabled := acct.MobileSync
	switch {
	case errors.Is(err, mail.ErrCredentials):
		// A wrong password: the attempt stays counted.
	case err != nil:
		s.logins.release(addr, account) // a server fault is no verdict on the password
	default:
		s.logins.succeeded(addr, account) // the password is right: nothing held against it
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if errors.Is(err, mail.ErrCredentials) {
		s.noteRefusal(key)
	}
	if err != nil {
		return session{}, err
	}
	delete(s.refusals, key)
	if len(s.sessions) >= maxRefusals {
		now := time.Now()
		for c, o := range s.sessions {
			if now.After(o.expires) {
				if o.token != "" {
					s.revoke(ctx, o.token)
				}
				delete(s.sessions, c)
			}
		}
	}
	if !enabled {
		// A device insists, and its password is right: the answer holds for a while.
		s.sessions[key] = session{expires: time.Now().Add(refusalLifetime)}
		return session{}, errNotEnabled
	}
	o = session{token: token, owner: owner, mine: append([]string{owner}, acct.Aliases...), lang: i18n.Choose(acct.Locale),
		expires: time.Now().Add(sessionLifetime)}
	s.sessions[key] = o
	return o, nil
}

func (s *Server) forget(key [32]byte) {
	s.mu.Lock()
	delete(s.sessions, key)
	s.mu.Unlock()
}

// noteRefusal remembers a refused pair. Called under s.mu, except from a single-threaded test.
func (s *Server) noteRefusal(key [32]byte) {
	if len(s.refusals) >= maxRefusals {
		now := time.Now()
		for c, until := range s.refusals {
			if now.After(until) {
				delete(s.refusals, c)
			}
		}
		if len(s.refusals) >= maxRefusals {
			clear(s.refusals) // a flood: too bad for the brake, not for the memory
		}
	}
	s.refusals[key] = time.Now().Add(refusalLifetime)
}

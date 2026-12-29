// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The capabilities the front asks JMAP for (RFC 8620, 8621, 9425).
const (
	capCore    = "urn:ietf:params:jmap:core"
	capMail    = "urn:ietf:params:jmap:mail"
	capQuota   = "urn:ietf:params:jmap:quota"
	capSharing = "https://fluid-ng.com/ns/jmap/sharing"
)

// sessionTTL is how long a token's session (its account, its URLs) is kept: it changes with the account's shares,
// not with each page.
const sessionTTL = 2 * time.Minute

// folderTTL is how long the map of the folders is kept: a page reads them for its sidebar, and its other calls
// need the same map. The limit is these twenty seconds: a folder or a label another client has just made is not in it until then, and a list
// (the sidebar, the choice of a folder to move to) does not show it before. A call that names it reads the core once more before it refuses
// (mailboxesHaving), and the form of a rule asks for a fresh read of the folders (mail.WithFreshFolders), as it is a rare page opened often
// just after a folder was made elsewhere.
const folderTTL = 20 * time.Second

// maxSessions bounds what is kept.
const maxSessions = 4096

// jmapSession is what the core says of a token's session: whose it is, and what it reaches.
type jmapSession struct {
	Username        string                 `json:"username"`
	Accounts        map[string]jmapAccount `json:"accounts"`
	PrimaryAccounts map[string]string      `json:"primaryAccounts"`
	APIURL          string                 `json:"apiUrl"`
	DownloadURL     string                 `json:"downloadUrl"`
	UploadURL       string                 `json:"uploadUrl"`
	EventSourceURL  string                 `json:"eventSourceUrl"`
	Capabilities    map[string]any         `json:"capabilities"`

	at time.Time
	// folders is the map of the account's folders, read with the page: see folders.go.
	mu        sync.Mutex
	folders   *folderMap
	foldersAt time.Time
	// zone is the account's time zone, read once for the session (Timezone).
	zone *time.Location
	// trusted is the trusted list of the core, read at trustedAt (reglages.go).
	trusted   []string
	trustedAt time.Time
	// prefs are the account's Preferences, read at prefsAt (reglages.go): the settings the pages offer and show.
	prefs   *prefsRow
	prefsAt time.Time
}

type jmapAccount struct {
	Name       string `json:"name"`
	IsPersonal bool   `json:"isPersonal"`
	ReadOnly   bool   `json:"isReadOnly"`
	// Capabilities: what the account offers, when the core says it (a shared account has fewer than the token's own).
	Capabilities map[string]any `json:"accountCapabilities"`
}

// offers says whether the capability is given to the account of the mail: the session has it, and the account too (RFC 8620, 2: the
// session lists what the server supports, an account what it is offered).
func (j *jmapSession) offers(capability string) bool {
	if _, ok := j.Capabilities[capability]; !ok {
		return false
	}
	_, ok := j.Accounts[j.mailAccount()].Capabilities[capability]
	return ok
}

// mailAccount is the id of the account of the token, the one that holds its mail.
func (j *jmapSession) mailAccount() string { return j.PrimaryAccounts[capMail] }

// maxGet is how many objects the core gives in one get (RFC 8620, 2): a longer list of identifiers is asked in pieces.
func (j *jmapSession) maxGet() int {
	if c, ok := j.Capabilities[capCore].(map[string]any); ok {
		if n, ok := c["maxObjectsInGet"].(float64); ok && n >= 1 {
			return int(n)
		}
	}
	return 500
}

// maxCalls is how many method calls the core takes in one request (RFC 8620, 2: maxCallsInRequest): more calls are sent
// in several requests. The core says 64 unless its limits say another.
// maxSizeRequest is the most octets of a request the core takes (maxSizeRequest, RFC 8620, 2); a conservative one when it does not say.
func (j *jmapSession) maxSizeRequest() int {
	if c, ok := j.Capabilities[capCore].(map[string]any); ok {
		if n, ok := c["maxSizeRequest"].(float64); ok && n >= 1 {
			return int(n)
		}
	}
	return 1 << 20
}

func (j *jmapSession) maxCalls() int {
	if c, ok := j.Capabilities[capCore].(map[string]any); ok {
		if n, ok := c["maxCallsInRequest"].(float64); ok && n >= 1 {
			return int(n)
		}
	}
	return 64
}

// sharing says whether the core offers the sharing of folders.
func (j *jmapSession) sharing() bool { _, ok := j.Capabilities[capSharing]; return ok }

// pathOf keeps the path of an address of the session: on the socket, only the path counts, whatever host the
// core was told it has.
func pathOf(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Path == "" {
		return ""
	}
	p := u.EscapedPath()
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	return p
}

// sessions keeps the sessions read, by a hash of the token: the token itself is not kept in the clear.
type sessions struct {
	mu sync.Mutex
	m  map[[32]byte]*jmapSession
}

func (s *Store) jmapSession(ctx context.Context) (*jmapSession, string, error) {
	t, err := token(ctx)
	if err != nil {
		return nil, "", err
	}
	key := sha256.Sum256([]byte(t))
	s.sess.mu.Lock()
	if j := s.sess.m[key]; j != nil && time.Since(j.at) < sessionTTL {
		s.sess.mu.Unlock()
		return j, t, nil
	}
	s.sess.mu.Unlock()
	var j jmapSession
	if err := s.c.call(ctx, http.MethodGet, "/jmap/session", t, nil, &j); err != nil {
		return nil, "", jmapError(err)
	}
	if j.mailAccount() == "" || j.APIURL == "" {
		return nil, "", ErrBadAnswer
	}
	j.at = time.Now()
	s.sess.mu.Lock()
	defer s.sess.mu.Unlock()
	if s.sess.m == nil {
		s.sess.m = map[[32]byte]*jmapSession{}
	}
	if len(s.sess.m) >= maxSessions {
		for k, v := range s.sess.m {
			if time.Since(v.at) >= sessionTTL {
				delete(s.sess.m, k)
			}
		}
		if len(s.sess.m) >= maxSessions {
			clear(s.sess.m)
		}
	}
	s.sess.m[key] = &j
	return &j, t, nil
}

// forget drops the session kept for a token (it ended, or the account changed).
func (s *Store) forget(token string) {
	s.sess.mu.Lock()
	delete(s.sess.m, sha256.Sum256([]byte(token)))
	s.sess.mu.Unlock()
}

// jmapError is what the front says for an answer of the JMAP API that is not a method's: a token the core
// refuses is a session that ended.
func jmapError(err error) error {
	var r *Refusal
	if errors.As(err, &r) && r.Status == http.StatusUnauthorized {
		return mail.ErrSession
	}
	return accountError(err)
}

// invocation is a method call of a request, and response what answers it (RFC 8620, 3.2).
type invocation [3]any

func call(name string, args map[string]any, id string) invocation {
	return invocation{name, args, id}
}

type response struct {
	Name string
	Args json.RawMessage
	ID   string
}

func (r *response) UnmarshalJSON(b []byte) error {
	var parts []json.RawMessage
	if err := json.Unmarshal(b, &parts); err != nil || len(parts) != 3 {
		return fmt.Errorf("core: a method response that is not [name, arguments, id]")
	}
	if err := json.Unmarshal(parts[0], &r.Name); err != nil {
		return err
	}
	r.Args = parts[1]
	return json.Unmarshal(parts[2], &r.ID)
}

// MethodError is the answer "error" of one method call.
type MethodError struct {
	Type, Description string
}

func (e *MethodError) Error() string { return "core: " + e.Type + ": " + e.Description }

// ErrAnswerTooLarge is an answer of the core that does not fit what the front reads of one.
var ErrAnswerTooLarge = i18n.New("the core's answer is too large")

// Unwrap lets the front say a failed method in its own words (ErrMethod), the type and the text of the core staying in the error.
func (e *MethodError) Unwrap() error { return ErrMethod }

// ErrMethod is what the front says for a method that failed on a request it should have been able to make.
var ErrMethod = i18n.New("the core could not answer")

// api sends the calls in one request, for the account of the token, and gives the answers in the same order. A
// method that failed is a *MethodError in its place of the answer: see decode.
func (s *Store) api(ctx context.Context, using []string, calls ...invocation) (*jmapSession, []response, error) {
	j, t, err := s.jmapSession(ctx)
	if err != nil {
		return nil, nil, err
	}
	var out struct {
		MethodResponses []response `json:"methodResponses"`
	}
	in := map[string]any{"using": using, "methodCalls": calls}
	if err := s.c.call(ctx, http.MethodPost, pathOf(j.APIURL), t, in, &out); err != nil {
		if r := new(Refusal); errors.As(err, &r) && r.Status == http.StatusUnauthorized {
			s.forget(t)
		}
		return nil, nil, jmapError(err)
	}
	if len(out.MethodResponses) < len(calls) {
		return nil, nil, ErrBadAnswer
	}
	return j, out.MethodResponses, nil
}

// decode reads the answer of one call into v: its name must be the call's, otherwise it is an error of the
// method.
func decode(r response, name string, v any) error {
	if r.Name == "error" {
		var e MethodError
		_ = json.Unmarshal(r.Args, &e)
		return &e
	}
	if r.Name != name {
		return fmt.Errorf("core: %s answered by %s", name, r.Name)
	}
	return json.Unmarshal(r.Args, v)
}

// apiAll sends calls that do not depend on one another, in as many requests as the core's bound on calls asks for, and
// gives the answers in the order of the calls.
func (s *Store) apiAll(ctx context.Context, using []string, calls ...invocation) ([]response, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	var all []response
	for piece := range slices.Chunk(calls, j.maxCalls()) {
		_, rs, err := s.api(ctx, using, piece...)
		if err != nil {
			return nil, err
		}
		all = append(all, rs[:len(piece)]...)
	}
	return all, nil
}

// apiFor sends calls that name no account (accountId ""): the account of the token's mail is put in for them.
func (s *Store) apiFor(ctx context.Context, calls ...invocation) (*jmapSession, []response, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range calls {
		if args, ok := c[1].(map[string]any); ok && args["accountId"] == "" {
			args["accountId"] = j.mailAccount()
		}
	}
	return s.api(ctx, []string{capCore, capMail}, calls...)
}

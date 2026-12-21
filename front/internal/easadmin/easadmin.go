// SPDX-License-Identifier: AGPL-3.0-or-later

// Package easadmin is the console's client of fluid-ng-eas's local interface: the ActiveSync devices
// of an account and their remote wipe, and a domain's opt-in to it (internal/eas, ServeAdmin and
// ServeDomain, branch eas-zcsng9). EAS serves it on a Unix socket of its own, open to the console's
// group only, never published by nginx.
//
// EAS judges every request: the console passes the acting administrator's Zimbra token
// (X-Admin-Token), and EAS checks modifyAccount on the account, or modifyDomain on the domain, by
// CheckRight. The console holds no right of its own here, and EAS no token of its own.
package easadmin

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// Paths of EAS's interface.
const (
	DevicesPath = "/fluid-ng-eas/appareils"
	DomainPath  = "/fluid-ng-eas/domaine"
	// HealthPath is EAS's health route on the console socket: a light GET, no admin token, no
	// CheckRight, served by zcs-ng-eas since zcsng10.
	HealthPath = "/healthz"
)

// Kinds of wipe. Account-only needs ActiveSync 16.1, which the module does not speak yet: EAS
// refuses it (409, reason « protocole »).
const (
	KindFull        = "complet"
	KindAccountOnly = "compte"
)

// Device is one device of an account, as EAS's registry has it.
type Device struct {
	ID    string    // DeviceId, as the device gave it
	Type  string    // DeviceType: iPhone, Android, Outlook…
	First time.Time // first seen
	Last  time.Time // last seen
	Wipe  string    // the kind of a wipe asked and not yet acknowledged; "" when none
}

// Devices is what EAS says of an account.
type Devices struct {
	List        []Device
	WipeAllowed bool // the account's domain has opted in to remote wipe
}

// Caller is the acting administrator: their Zimbra token, which EAS checks, and their name, which
// EAS logs only as a hash.
type Caller struct {
	Token string
	Admin string
}

// Reasons EAS gives with a refusal, and two of the console's own.
const (
	ReasonRight       = "right"       // CheckRight said no
	ReasonDomain      = "domain"      // the domain has not opted in
	ReasonProtocol    = "protocol"    // account-only needs 16.1
	ReasonDevice      = "device"      // unknown device
	ReasonBody        = "body"        // malformed request
	ReasonKind        = "type"        // unknown kind of wipe
	ReasonMismatch    = "mismatch"    // the account named is not the token's administrator (403)
	ReasonCheck       = "check"       // EAS could not reach Zimbra to check the right (502)
	ReasonOff         = "off"         // EAS's console interface is off (404)
	ReasonUnreachable = "unreachable" // nothing answers on the socket
	ReasonAnswer      = "answer"      // an answer the console cannot read
)

// formerReasons are the names EAS used to say a refusal before they went English. They are read as
// the new ones for as long as an EAS that says them may be met, which is the length of an upgrade;
// nothing writes them.
var formerReasons = map[string]string{
	"droit": ReasonRight, "domaine": ReasonDomain, "protocole": ReasonProtocol,
	"appareil": ReasonDevice, "corps": ReasonBody, "incoherent": ReasonMismatch,
}

// The rights zcs-ng-eas checks by CheckRight, since 0.1.0-zcsng15: on an account, setting the
// attribute that opens ActiveSync to it, which « Admin de domaine » holds; on a domain, getDomain to
// read its opt-in, modifyDomain to change it. Before, modifyAccount and modifyDomain.
const (
	RightAccountDevices = "set.account.zimbraFeatureMobileSyncEnabled"
	RightReadDomain     = "getDomain"
	RightModifyDomain   = "modifyDomain"
)

// Error is a refusal or a failure of EAS. Status is its HTTP status, 0 when it did not answer.
// Right is the right EAS names with a refusal for want of it; "" from an EAS that names none.
type Error struct {
	Status int
	Reason string
	Right  string
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return "fluid-ng-eas: " + e.Reason
	}
	return fmt.Sprintf("fluid-ng-eas: HTTP %d, %s", e.Status, e.Reason)
}

// Refused tells a refusal (the request was judged, and said no) from a failure.
func (e *Error) Refused() bool {
	switch e.Status {
	case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict:
		return e.Reason != ReasonOff
	}
	return false
}

// ReasonOf returns the reason of an EAS error, or "".
func ReasonOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ""
}

// RightOf returns the right an EAS refusal names, or "".
func RightOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Right
	}
	return ""
}

// rightName keeps a right's name as EAS gives it, letters, digits and dots, or nothing: it is shown.
func rightName(s string) string {
	if len(s) == 0 || len(s) > 128 {
		return ""
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.') {
			return ""
		}
	}
	return s
}

// Service is EAS as the console sees it.
type Service interface {
	// Available tells whether EAS's interface is there to be asked: the console shows the devices
	// only then.
	Available() bool
	// Health asks EAS, on the console socket, whether it answers (GET /healthz, no token): nil means
	// it did (200). The modules page shows « répond » then, where Available only says the socket is there.
	Health(ctx context.Context) error
	Devices(ctx context.Context, c Caller, account string) (Devices, error)
	Wipe(ctx context.Context, c Caller, account, device, kind string) error
	DomainWipe(ctx context.Context, c Caller, domain string) (bool, error)
	SetDomainWipe(ctx context.Context, c Caller, domain string, allow bool) error
}

// --- The client of the socket ---

// Client speaks to EAS over its Unix socket.
type Client struct {
	socket string
	http   *http.Client
}

// requestTimeout: EAS answers from its registry, after one CheckRight to the local mailboxd.
const requestTimeout = 15 * time.Second

// maxAnswer bounds what is read of an answer: a list of devices is a few kilobytes.
const maxAnswer = 1 << 20

// New makes a client of the socket at path. Never through an HTTP proxy of the environment.
func New(path string) *Client {
	return &Client{socket: path, http: &http.Client{Timeout: requestTimeout, Transport: &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
		MaxIdleConns: 2, IdleConnTimeout: time.Minute, ResponseHeaderTimeout: requestTimeout,
	}}}
}

// Available: the socket exists. EAS may still not answer: the page says so.
func (c *Client) Available() bool {
	st, err := os.Stat(c.socket)
	return err == nil && st.Mode()&os.ModeSocket != 0
}

// Health does a light GET /healthz on the socket, no admin token: nil when EAS answered 200. The
// caller bounds how long to wait with ctx.
func (c *Client) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://fluid-ng-eas"+HealthPath, nil)
	if err != nil {
		return err
	}
	res, err := httpsec.Do(c.http, req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &Error{Reason: ReasonUnreachable}
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxAnswer))
	if res.StatusCode != http.StatusOK {
		return &Error{Status: res.StatusCode, Reason: ReasonAnswer}
	}
	return nil
}

// deviceID: what fluid-ng-eas lets a device call itself, the same set and the same length (some
// ActiveSync clients go past 64), so that a wipe always names the whole identifier. Anything else is
// not shown nor sent back.
var deviceID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

func (c *Client) Devices(ctx context.Context, caller Caller, account string) (Devices, error) {
	var out struct {
		Devices []deviceJSON `json:"devices"`
		Allowed bool         `json:"allow_wipe"`
		// The former names, from an EAS that has not moved yet.
		Appareils []deviceJSON `json:"appareils"`
		Permis    bool         `json:"effacement_permis"`
	}
	if err := c.do(ctx, http.MethodGet, DevicesPath, url.Values{"compte": {account}}, caller, nil, &out); err != nil {
		return Devices{}, err
	}
	d := Devices{WipeAllowed: out.Allowed || out.Permis}
	for _, a := range append(out.Devices, out.Appareils...) {
		id := cmp.Or(a.Device, a.Appareil)
		if !deviceID.MatchString(id) {
			continue
		}
		first, _ := time.Parse(time.RFC3339, cmp.Or(a.FirstSeen, a.Vu))
		last, _ := time.Parse(time.RFC3339, cmp.Or(a.LastSeen, a.Dernier))
		d.List = append(d.List, Device{ID: id, Type: clip(a.Type, 64), First: first, Last: last, Wipe: clip(cmp.Or(a.Wipe, a.Effacement), 16)})
	}
	return d, nil
}

// deviceJSON is a device as EAS says it, under the new names or the former ones (Appareil, Vu, Dernier,
// Effacement).
type deviceJSON struct {
	Device     string `json:"device"`
	Type       string `json:"type"`
	FirstSeen  string `json:"first_seen"`
	LastSeen   string `json:"last_seen"`
	Wipe       string `json:"wipe"`
	Appareil   string `json:"appareil"`
	Vu         string `json:"vu"`
	Dernier    string `json:"dernier"`
	Effacement string `json:"effacement"`
}

func (c *Client) Wipe(ctx context.Context, caller Caller, account, device, kind string) error {
	if !deviceID.MatchString(device) {
		return &Error{Status: http.StatusBadRequest, Reason: ReasonBody}
	}
	return c.do(ctx, http.MethodPost, DevicesPath, url.Values{"compte": {account}}, caller,
		map[string]string{"appareil": device, "type": kind}, nil)
}

func (c *Client) DomainWipe(ctx context.Context, caller Caller, domain string) (bool, error) {
	var out struct {
		Allow bool `json:"allow_wipe"`
	}
	err := c.do(ctx, http.MethodGet, DomainPath, url.Values{"domaine": {domain}}, caller, nil, &out)
	return out.Allow, err
}

func (c *Client) SetDomainWipe(ctx context.Context, caller Caller, domain string, allow bool) error {
	return c.do(ctx, http.MethodPost, DomainPath, url.Values{"domaine": {domain}}, caller, map[string]bool{"allow_wipe": allow}, nil)
}

// do sends one request. The token goes in a header, never in the address; neither it nor the
// answer's body is ever put in an error.
func (c *Client) do(ctx context.Context, method, path string, q url.Values, caller Caller, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://fluid-ng-eas"+path+"?"+q.Encode(), rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-Admin-Token", caller.Token)
	req.Header.Set("X-Admin-Account", caller.Admin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	res, err := httpsec.Do(c.http, req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &Error{Reason: ReasonUnreachable}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil || len(raw) > maxAnswer {
		return &Error{Status: res.StatusCode, Reason: ReasonAnswer}
	}
	switch res.StatusCode {
	case http.StatusOK:
		if out == nil {
			return nil
		}
		if json.Unmarshal(raw, out) != nil {
			return &Error{Status: res.StatusCode, Reason: ReasonAnswer}
		}
		return nil
	case http.StatusNoContent:
		return nil
	case http.StatusBadGateway:
		return &Error{Status: res.StatusCode, Reason: ReasonCheck}
	}
	var refusal struct {
		Reason string `json:"reason"`
		Right  string `json:"right"`
		Raison string `json:"raison"` // the former names
		Droit  string `json:"droit"`
	}
	if json.Unmarshal(raw, &refusal) == nil {
		reason, right := cmp.Or(refusal.Reason, formerReason(refusal.Raison)), cmp.Or(refusal.Right, refusal.Droit)
		if known(reason) {
			e := &Error{Status: res.StatusCode, Reason: reason}
			if reason == ReasonRight {
				e.Right = rightName(right)
			}
			return e
		}
	}
	if res.StatusCode == http.StatusNotFound {
		return &Error{Status: res.StatusCode, Reason: ReasonOff}
	}
	if res.StatusCode == http.StatusBadRequest {
		return &Error{Status: res.StatusCode, Reason: ReasonBody}
	}
	return &Error{Status: res.StatusCode, Reason: ReasonAnswer}
}

// formerReason is the new name of a reason EAS may still say under its former one; any other text is
// returned as it is, and known refuses it.
func formerReason(s string) string {
	if r, ok := formerReasons[s]; ok {
		return r
	}
	return s
}

func known(reason string) bool {
	switch reason {
	case ReasonRight, ReasonDomain, ReasonProtocol, ReasonDevice, ReasonBody, ReasonKind, ReasonMismatch:
		return true
	}
	return false
}

// clip keeps at most n bytes of printable text: what a device says of itself is shown as is.
func clip(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "")
	}
	return s
}

// Short is the start of a device's identifier, as the console's audit log keeps it.
func Short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

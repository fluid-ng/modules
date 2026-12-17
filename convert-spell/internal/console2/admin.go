// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// maxAnswer bounds what is read of an answer: the largest page the contract allows (500 lines) is far below it.
const maxAnswer = 8 << 20

// Caller is who a gesture is made for: the administrator's token of the console, and the address of the browser, which
// zcsng-admin asks of every gesture as the core does of its own socket.
type Caller struct {
	Token string
	IP    string
}

// Admin is the client of zcsng-admin's socket (/admin/v1).
type Admin struct {
	hc *http.Client
}

// NewAdmin dials the socket at path, whose server must run as uid (SO_PEERCRED; uid < 0: not checked, for a test). The
// client does not follow a redirect and bounds a request.
func NewAdmin(path string, uid int) *Admin {
	return &Admin{hc: unixClient(path, 30*time.Second, uid)}
}

// newAdminWith is NewAdmin for a test, over a given transport.
func newAdminWith(hc *http.Client) *Admin { return &Admin{hc: hc} }

// unixClient is an HTTP client whose every request goes to the socket at path, whatever its host.
func unixClient(path string, timeout time.Duration, uid int) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				c, err := d.DialContext(ctx, "unix", path)
				if err != nil || uid < 0 {
					return c, err
				}
				// The other end must be the server's: whoever else listens at that path gets nothing of the token.
				got, err := peerUID(c)
				if err != nil || got != uid {
					c.Close()
					if err == nil {
						err = fmt.Errorf("the socket %s answers as uid %d, not %d", path, got, uid)
					}
					return nil, err
				}
				return c, nil
			},
			DisableKeepAlives: false,
			MaxIdleConns:      4,
			IdleConnTimeout:   30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// requestID is the console's id of a request, in the contract's alphabet (^[A-Za-z0-9._-]{0,64}$).
func requestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "c2-" + hex.EncodeToString(b[:])
}

// do makes a gesture: the answer is decoded in out when there is one; a refusal is a *Refusal.
func (a *Admin) do(ctx context.Context, who Caller, method, path string, query url.Values, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	u := "http://zcsng-admin" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+who.Token)
	req.Header.Set("X-Real-IP", who.IP)
	req.Header.Set("X-Request-Id", requestID())
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpsec.Do(a.hc, req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil || len(data) > maxAnswer {
		return ErrBadAnswer
	}
	if err := checkVersion(resp.Header.Get("API-Version")); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return refusalOf(resp.StatusCode, data)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return ErrBadAnswer
	}
	return nil
}

// refusalOf reads a refusal: {error, message, rule, n}. An answer that is not one is a refusal with no code.
func refusalOf(status int, data []byte) error {
	var in struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Rule    string `json:"rule"`
		N       int    `json:"n"`
	}
	_ = json.Unmarshal(data, &in)
	return &Refusal{Status: status, Code: in.Error, Message: in.Message, Rule: in.Rule, N: in.N}
}

// ContractMajor is the major version of the contract the console is written for; a server of another major is not
// spoken to (ErrVersion). A minor above the console's is welcome: the contract changes by additions alone.
const ContractMajor = 1

// checkVersion reads an API-Version ("1.0"): the service sets it on every answer, refusals included, before any check.
// An answer without one is not the service's.
func checkVersion(v string) error {
	if v == "" {
		return ErrBadAnswer
	}
	major, _, _ := strings.Cut(v, ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return ErrBadAnswer
	}
	if n != ContractMajor {
		return fmt.Errorf("%w: %s", ErrVersion, v)
	}
	return nil
}

// Probe asks the socket for what the console needs to start: that it answers and speaks the contract's major.
// A refusal of the token (401) is an answer: the socket is there, and the version is read from it.
func (a *Admin) Probe(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://zcsng-admin/admin/v1/domains?limit=1", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Real-IP", "127.0.0.1")
	resp, err := httpsec.Do(a.hc, req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	v := resp.Header.Get("API-Version")
	if v == "" {
		return fmt.Errorf("%w: no API-Version", ErrBadAnswer)
	}
	return checkVersion(v)
}

func page(after string, limit int) url.Values {
	q := url.Values{}
	if after != "" {
		q.Set("after", after)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	return q
}

func seg(s string) string { return url.PathEscape(s) }

// Domains lists the domains, a page at a time.
func (a *Admin) Domains(ctx context.Context, who Caller, after string, limit int) (DomainList, error) {
	var out DomainList
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/domains", page(after, limit), nil, &out)
}

// CreateDomain makes a domain, active, with no account; contact is the contract's contact, or "".
func (a *Admin) CreateDomain(ctx context.Context, who Caller, name, contact string) (DomainDocument, error) {
	var out DomainDocument
	in := map[string]string{"name": name}
	if contact != "" {
		in["contact"] = contact
	}
	return out, a.do(ctx, who, http.MethodPost, "/admin/v1/domains", nil, in, &out)
}

// Domain reads a domain.
func (a *Admin) Domain(ctx context.Context, who Caller, id string) (DomainDocument, error) {
	var out DomainDocument
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/domains/"+seg(id), nil, nil, &out)
}

// SetDomainContact sets the contact of a domain's contract; "" clears it.
func (a *Admin) SetDomainContact(ctx context.Context, who Caller, id, address string) (DomainDocument, error) {
	var out DomainDocument
	var in struct {
		Address *string `json:"address"`
	}
	if address != "" {
		in.Address = &address
	}
	return out, a.do(ctx, who, http.MethodPut, "/admin/v1/domains/"+seg(id)+"/contact", nil, in, &out)
}

// CloseDomain closes a domain on request: deleted when its month is over, unless reopened. It wants a fresh proof.
func (a *Admin) CloseDomain(ctx context.Context, who Caller, id string) (DomainDocument, error) {
	var out DomainDocument
	return out, a.do(ctx, who, http.MethodPost, "/admin/v1/domains/"+seg(id)+"/close", nil, nil, &out)
}

// ReopenDomain cancels a domain's request of erasure. It wants a fresh proof.
func (a *Admin) ReopenDomain(ctx context.Context, who Caller, id string) (DomainDocument, error) {
	var out DomainDocument
	return out, a.do(ctx, who, http.MethodPost, "/admin/v1/domains/"+seg(id)+"/reopen", nil, nil, &out)
}

// Accounts lists the accounts of a domain, by primary address, a page at a time.
func (a *Admin) Accounts(ctx context.Context, who Caller, domain, after string, limit int) (AccountList, error) {
	var out AccountList
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/domains/"+seg(domain)+"/accounts", page(after, limit), nil, &out)
}

// CreateAccount makes an account, active, its address its primary one.
func (a *Admin) CreateAccount(ctx context.Context, who Caller, address, displayName, password string) (AccountDocument, error) {
	var out AccountDocument
	in := map[string]string{"address": address, "password": password}
	if displayName != "" {
		in["display_name"] = displayName
	}
	return out, a.do(ctx, who, http.MethodPost, "/admin/v1/accounts", nil, in, &out)
}

// Account reads an account.
func (a *Admin) Account(ctx context.Context, who Caller, id string) (AccountDocument, error) {
	var out AccountDocument
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/accounts/"+seg(id), nil, nil, &out)
}

// SetAccountName changes an account's display name.
func (a *Admin) SetAccountName(ctx context.Context, who Caller, id, name string) (AccountDocument, error) {
	var out AccountDocument
	return out, a.do(ctx, who, http.MethodPatch, "/admin/v1/accounts/"+seg(id), nil, map[string]string{"display_name": name}, &out)
}

// SetPassword sets an account's password against the rules; all its tokens end. It wants a fresh proof.
func (a *Admin) SetPassword(ctx context.Context, who Caller, id, password string) (AccountDocument, error) {
	var out AccountDocument
	return out, a.do(ctx, who, http.MethodPut, "/admin/v1/accounts/"+seg(id)+"/password", nil, map[string]string{"password": password}, &out)
}

func (a *Admin) accountGesture(ctx context.Context, who Caller, id, gesture string, in any) (AccountDocument, error) {
	var out AccountDocument
	return out, a.do(ctx, who, http.MethodPost, "/admin/v1/accounts/"+seg(id)+"/"+gesture, nil, in, &out)
}

// LockAccount locks an active account.
func (a *Admin) LockAccount(ctx context.Context, who Caller, id string) (AccountDocument, error) {
	return a.accountGesture(ctx, who, id, "lock", nil)
}

// UnlockAccount makes a locked account active again, its password's lock lifted.
func (a *Admin) UnlockAccount(ctx context.Context, who Caller, id string) (AccountDocument, error) {
	return a.accountGesture(ctx, who, id, "unlock", nil)
}

// ResetFactor removes an account's second factor and its recovery codes; all its tokens end. It wants a fresh proof.
func (a *Admin) ResetFactor(ctx context.Context, who Caller, id string) (AccountDocument, error) {
	return a.accountGesture(ctx, who, id, "factor-reset", nil)
}

// CloseAccount closes an account, its state kept to reopen it. It wants a fresh proof.
func (a *Admin) CloseAccount(ctx context.Context, who Caller, id string) (AccountDocument, error) {
	return a.accountGesture(ctx, who, id, "close", nil)
}

// ReopenAccount gives a closed account back its state; as ("active" or "locked") only for one closed with none kept.
func (a *Admin) ReopenAccount(ctx context.Context, who Caller, id, as string) (AccountDocument, error) {
	// The contract requires a body, {} when there is nothing to choose: the service reads an empty body as unreadable.
	in := map[string]string{}
	if as != "" {
		in["as"] = as
	}
	return a.accountGesture(ctx, who, id, "reopen", in)
}

// AddAlias gives an account an address more, in its domain.
func (a *Admin) AddAlias(ctx context.Context, who Caller, id, address string) (AccountDocument, error) {
	return a.accountGesture(ctx, who, id, "aliases", map[string]string{"address": address})
}

// RemoveAlias takes an address off an account, never its primary one.
func (a *Admin) RemoveAlias(ctx context.Context, who Caller, id, address string) (AccountDocument, error) {
	var out AccountDocument
	return out, a.do(ctx, who, http.MethodDelete, "/admin/v1/accounts/"+seg(id)+"/aliases/"+seg(address), nil, nil, &out)
}

// Search finds the addresses that begin with q, aliases included, 50 at most.
func (a *Admin) Search(ctx context.Context, who Caller, q string, limit int) (SearchList, error) {
	var out SearchList
	v := url.Values{"q": {q}}
	if limit > 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/search", v, nil, &out)
}

// Admins lists the administrators of the console.
func (a *Admin) Admins(ctx context.Context, who Caller) (AdminList, error) {
	var out AdminList
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/admins", nil, nil, &out)
}

// Settings reads the settings of the store and of its backups.
func (a *Admin) Settings(ctx context.Context, who Caller) (SettingsShown, error) {
	var out SettingsShown
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/settings", nil, nil, &out)
}

// Services reads the state of the server's units.
func (a *Admin) Services(ctx context.Context, who Caller) (ServiceList, error) {
	var out ServiceList
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/services", nil, nil, &out)
}

// Journal reads the console's journal, the most recent line first, a page at a time.
func (a *Admin) Journal(ctx context.Context, who Caller, after string, limit int) (JournalList, error) {
	var out JournalList
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/journal", page(after, limit), nil, &out)
}

// MaxQuota is the largest limit of mail the contract takes: 2^53 - 1 octets, the largest whole number a JSON reader
// keeps exactly.
const MaxQuota = 1<<53 - 1

// SetQuota sets an account's own limit of its mail, in octets (0: none), or takes it away (nil: the server's holds again).
// A value out of 0 to MaxQuota is not sent.
func (a *Admin) SetQuota(ctx context.Context, who Caller, id string, octets *int64) (AccountDocument, error) {
	var out AccountDocument
	if octets != nil && (*octets < 0 || *octets > MaxQuota) {
		return out, &Refusal{Status: http.StatusUnprocessableEntity, Code: "bad_quota", Message: "not sent: out of 0 to 2^53 - 1"}
	}
	in := struct {
		Octets *int64 `json:"octets"`
	}{octets}
	return out, a.do(ctx, who, http.MethodPut, "/admin/v1/accounts/"+seg(id)+"/quota", nil, in, &out)
}

// Lists lists the distribution lists of a domain, by primary address, a page at a time.
func (a *Admin) Lists(ctx context.Context, who Caller, domain, after string, limit int) (ListList, error) {
	var out ListList
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/domains/"+seg(domain)+"/lists", page(after, limit), nil, &out)
}

// CreateList makes a list with no member, its address its primary one, in an active domain.
func (a *Admin) CreateList(ctx context.Context, who Caller, address, displayName, description string, hidden bool) (ListDocument, error) {
	var out ListDocument
	in := map[string]any{"address": address}
	if displayName != "" {
		in["display_name"] = displayName
	}
	if description != "" {
		in["description"] = description
	}
	if hidden {
		in["hidden"] = true
	}
	return out, a.do(ctx, who, http.MethodPost, "/admin/v1/lists", nil, in, &out)
}

// List reads a list.
func (a *Admin) List(ctx context.Context, who Caller, id string) (ListDocument, error) {
	var out ListDocument
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/lists/"+seg(id), nil, nil, &out)
}

// ChangeList sets the name, the description or the hiding of a list; a nil field stays.
func (a *Admin) ChangeList(ctx context.Context, who Caller, id string, c ListChange) (ListDocument, error) {
	var out ListDocument
	return out, a.do(ctx, who, http.MethodPatch, "/admin/v1/lists/"+seg(id), nil, c, &out)
}

// DeleteList deletes a list, with its members and the shares given to it. It wants a fresh proof.
func (a *Admin) DeleteList(ctx context.Context, who Caller, id string) (ListGone, error) {
	var out ListGone
	return out, a.do(ctx, who, http.MethodDelete, "/admin/v1/lists/"+seg(id), nil, nil, &out)
}

// ListMembers lists the members of a list, by address, a page at a time.
func (a *Admin) ListMembers(ctx context.Context, who Caller, id, after string, limit int) (MemberList, error) {
	var out MemberList
	return out, a.do(ctx, who, http.MethodGet, "/admin/v1/lists/"+seg(id)+"/members", page(after, limit), nil, &out)
}

// AddMembers makes addresses members of a list, 1 to 100 at a time.
func (a *Admin) AddMembers(ctx context.Context, who Caller, id string, addresses []string) (MembersAdded, error) {
	var out MembersAdded
	return out, a.do(ctx, who, http.MethodPost, "/admin/v1/lists/"+seg(id)+"/members", nil, map[string][]string{"addresses": addresses}, &out)
}

// RemoveMember takes an address out of a list's members.
func (a *Admin) RemoveMember(ctx context.Context, who Caller, id, address string) (ListDocument, error) {
	var out ListDocument
	return out, a.do(ctx, who, http.MethodDelete, "/admin/v1/lists/"+seg(id)+"/members/"+seg(address), nil, nil, &out)
}

// AddListAlias gives a list an address more, in its domain.
func (a *Admin) AddListAlias(ctx context.Context, who Caller, id, address string) (ListDocument, error) {
	var out ListDocument
	return out, a.do(ctx, who, http.MethodPost, "/admin/v1/lists/"+seg(id)+"/aliases", nil, map[string]string{"address": address}, &out)
}

// RemoveListAlias takes an address off a list, never its primary one.
func (a *Admin) RemoveListAlias(ctx context.Context, who Caller, id, address string) (ListDocument, error) {
	var out ListDocument
	return out, a.do(ctx, who, http.MethodDelete, "/admin/v1/lists/"+seg(id)+"/aliases/"+seg(address), nil, nil, &out)
}

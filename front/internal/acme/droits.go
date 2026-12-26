// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// The rights of the administrator behind a request (docs/admin/certificats.md, § 7). The agent asks
// Zimbra, with the administrator's own token, on mailboxd's administration port, and holds no token
// beyond the call: it is neither kept nor written. A small client of its own, not internal/zimbra,
// whose dependencies the agent does not take.

const (
	// AdminPort is mailboxd's administration port, zimbraAdminPort by default.
	AdminPort = 7071
	// rightsTimeout bounds each call to mailboxd.
	rightsTimeout = 10 * time.Second
	// maxRightsAnswer bounds an answer of mailboxd.
	maxRightsAnswer = 1 << 20
	// rightsAgent names the agent in mailboxd's logs.
	rightsAgent = "fluid-ng-admin-acme"
)

// The rights Zimbra itself requires on the server for GetCert, GenCSR and InstallCert.
const (
	RightRead    = "getCertificateInfo"
	RightCSR     = "generateCSR"
	RightInstall = "installCertificate"
)

var (
	// ReadRights: to read the ACME panel.
	ReadRights = []string{RightRead}
	// ActRights: to act, from the account to the restart.
	ActRights = []string{RightCSR, RightInstall}
)

// ErrSession: the token is missing, expired or refused. The administrator signs in again.
var ErrSession = errors.New("the administrator's session is no longer valid: sign in again")

// Refused says which right the administrator lacks on the server. Fault is set when Zimbra refuses
// to weigh the right at all, with service.PERM_DENIED, as it does for a token that is not an
// administrator's: an administrator who lacks the right gets allow false, not a fault.
type Refused struct {
	Right  string
	Server string
	Fault  string
}

func (e *Refused) Error() string {
	if e.Fault != "" {
		return fmt.Sprintf("Zimbra refuses to check the right %s on the server %s for this token (%s): an administrator's is needed",
			e.Right, e.Server, e.Fault)
	}
	return fmt.Sprintf("the right %s is missing on the server %s", e.Right, e.Server)
}

// Admin is the administrator a token belongs to, as Zimbra says: its name for the journal, its id for
// CheckRight.
type Admin struct {
	Name string `json:"nom"`
	ID   string `json:"id"`
}

// Rights asks mailboxd, on 127.0.0.1, whether an administrator holds rights on the server.
type Rights struct {
	// Server is the server's name: the target of CheckRight, and the name mailboxd's certificate
	// must carry.
	Server string
	// Port is mailboxd's administration port; 0 is AdminPort.
	Port uint16
	// Roots are the authorities trusted on that port: the system's, and Zimbra's ca.pem.
	Roots *x509.CertPool
	// Dial, when set, replaces the network, for tests. It is only called for an allowed destination.
	Dial    func(ctx context.Context, address netip.AddrPort) (net.Conn, error)
	Timeout time.Duration
}

func (r *Rights) port() uint16 {
	if r.Port == 0 {
		return AdminPort
	}
	return r.Port
}

// allowed: 127.0.0.1, on mailboxd's administration port, and nothing else.
func (r *Rights) allowed(ap netip.AddrPort) bool {
	return ap.Addr().Unmap() == loopback && ap.Port() == r.port()
}

func (r *Rights) dial(ctx context.Context, ap netip.AddrPort) (net.Conn, error) {
	if !r.allowed(ap) {
		return nil, fmt.Errorf("%w: %s", ErrDestination, ap)
	}
	if r.Dial != nil {
		return r.Dial(ctx, ap)
	}
	d := net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		got, err := netip.ParseAddrPort(address)
		if err != nil || !r.allowed(got) {
			return fmt.Errorf("%w: %s", ErrDestination, address)
		}
		return nil
	}}
	return d.DialContext(ctx, "tcp", ap.String())
}

func (r *Rights) client() *http.Client {
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return nil, fmt.Errorf("%w: %s", ErrDestination, address)
			}
			return r.dial(ctx, ap)
		},
		// mailboxd's certificate is checked, for the server's name.
		TLSClientConfig:        &tls.Config{ServerName: r.Server, RootCAs: r.Roots, MinVersion: tls.VersionTLS12},
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 16 << 10,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// Check returns the administrator token belongs to when it holds every right on the server.
// Otherwise a *Refused names the first right missing, ErrSession says the token is not valid, and any
// other error says the rights could not be checked: in every case, nothing is allowed.
func (r *Rights) Check(ctx context.Context, token string, rights ...string) (Admin, error) {
	if token == "" {
		return Admin{}, ErrSession
	}
	if len(rights) == 0 || r.Server == "" || r.Roots == nil {
		return Admin{}, errors.New("rights: nothing to check, or neither server nor authorities")
	}
	timeout := r.Timeout
	if timeout == 0 {
		timeout = rightsTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client()
	defer c.CloseIdleConnections()

	var info struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	// The smallest section: the id and the name come with any.
	err := r.call(ctx, c, token, "urn:zimbraAccount", "GetInfo", map[string]any{"sections": "mbox"}, &info)
	if err != nil {
		return Admin{}, err
	}
	if info.ID == "" || info.Name == "" {
		return Admin{}, errors.New("rights: GetInfo gives neither the administrator's name nor id")
	}
	admin := Admin{Name: strings.ToLower(info.Name), ID: info.ID}
	for _, right := range rights {
		var ans struct {
			Allow json.RawMessage `json:"allow"`
		}
		// Zimbra weighs the right alone only when the grantee is the token's own account, by its id.
		err := r.call(ctx, c, token, "urn:zimbraAdmin", "CheckRight", map[string]any{
			"target":  map[string]any{"type": "server", "by": "name", "_content": r.Server},
			"grantee": map[string]any{"type": "usr", "by": "id", "_content": admin.ID},
			"right":   map[string]any{"_content": right},
		}, &ans)
		var f *rightsFault
		switch {
		case errors.As(err, &f) && f.Code == "service.PERM_DENIED":
			return admin, &Refused{Right: right, Server: r.Server, Fault: f.Code}
		case err != nil:
			return admin, err
		case !granted(ans.Allow):
			return admin, &Refused{Right: right, Server: r.Server}
		}
	}
	return admin, nil
}

// granted reads CheckRightResponse's allow: true, "1" or "true". Anything else is a no.
func granted(raw json.RawMessage) bool {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b
	}
	var s string
	return json.Unmarshal(raw, &s) == nil && (s == "1" || s == "true")
}

// rightsFault is a SOAP fault of mailboxd.
type rightsFault struct{ Code string }

func (f *rightsFault) Error() string { return "Zimbra refuses the request: " + f.Code }

// call sends one request to mailboxd's administration SOAP, in JSON, with the token in the context.
func (r *Rights) call(ctx context.Context, c *http.Client, token, ns, name string, body map[string]any, out any) error {
	body["_jsns"] = ns
	b, err := json.Marshal(map[string]any{
		"Header": map[string]any{"context": map[string]any{"_jsns": "urn:zimbra",
			"authToken": map[string]any{"_content": token},
			"userAgent": map[string]any{"name": rightsAgent}}},
		"Body": map[string]any{name + "Request": body},
	})
	if err != nil {
		return err
	}
	host := net.JoinHostPort(loopback.String(), strconv.Itoa(int(r.port())))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+host+"/service/admin/soap/"+name+"Request",
		bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	// The name sent in SNI is also the one Host carries: Jetty compares them when the certificate
	// has several names, and refuses a request that reaches it as 127.0.0.1.
	req.Host = net.JoinHostPort(r.Server, strconv.Itoa(int(r.port())))
	res, err := httpsec.Do(c, req)
	if err != nil {
		return fmt.Errorf("rights: mailboxd does not answer on %s: %w", host, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxRightsAnswer+1))
	if err != nil {
		return fmt.Errorf("rights: unreadable %sResponse: %w", name, err)
	}
	if len(raw) > maxRightsAnswer {
		return fmt.Errorf("rights: %sResponse exceeds %d bytes", name, maxRightsAnswer)
	}
	var rep struct {
		Body map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		return fmt.Errorf("rights: unreadable %sResponse (HTTP %d)", name, res.StatusCode)
	}
	if raw, ok := rep.Body["Fault"]; ok {
		var fault struct {
			Detail struct{ Error struct{ Code string } }
		}
		_ = json.Unmarshal(raw, &fault)
		switch code := fault.Detail.Error.Code; code {
		case "service.AUTH_REQUIRED", "service.AUTH_EXPIRED", "account.AUTH_FAILED":
			return fmt.Errorf("%w (%s)", ErrSession, code)
		case "":
			return &rightsFault{Code: "fault without a code"}
		default:
			return &rightsFault{Code: code}
		}
	}
	ans, ok := rep.Body[name+"Response"]
	if !ok {
		return fmt.Errorf("rights: %sResponse missing (HTTP %d)", name, res.StatusCode)
	}
	if err := json.Unmarshal(ans, out); err != nil {
		return fmt.Errorf("rights: unreadable %sResponse: %w", name, err)
	}
	return nil
}

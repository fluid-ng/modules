// SPDX-License-Identifier: AGPL-3.0-or-later

// Package zimbra talks to mailboxd through the SOAP API in JSON (POST /service/soap/<Name>Request).
package zimbra

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Client calls the SOAP API of a Zimbra server.
type Client struct {
	Base   string       // for example https://mail.exemple.fr (without /service/soap)
	HTTP   *http.Client // timeouts included
	Stream *http.Client // downloads: without a global timeout, the request's context is enough
}

// NewClient returns a client with reasonable timeouts, which trusts the system's authorities.
func NewClient(base string) *Client { return NewClientTLS(base, nil) }

// NewClientTLS returns a client that trusts roots for Zimbra's certificate, or the system's
// authorities when roots is nil. Only this client takes them: the front's other connections keep
// the system's.
func NewClientTLS(base string, roots *x509.CertPool) *Client {
	transport := originTransport{httpsec.Transport(roots)}
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 30 * time.Second, Transport: transport},
		Stream: &http.Client{Transport: transport}}
}

// NewClientVia returns a client toward base whose calls and reads of messages both go through rt:
// a call within 30 seconds, a read within its context alone. check, when not nil, is what both do
// with a redirection (http.Client.CheckRedirect). The gateway and its trial tool build theirs so: a
// client without Stream cannot read a message.
func NewClientVia(base string, rt http.RoundTripper, check func(*http.Request, []*http.Request) error) *Client {
	return &Client{Base: strings.TrimRight(base, "/"),
		HTTP:   &http.Client{Timeout: 30 * time.Second, Transport: rt, CheckRedirect: check},
		Stream: &http.Client{Transport: rt, CheckRedirect: check}}
}

// Ping says whether Zimbra answers over HTTPS, its certificate verified: any HTTP answer will do.
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.Base+"/", nil)
	if err != nil {
		return err
	}
	res, err := httpsec.Do(c.HTTP, req)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

// ErrFirewall is a connection to Zimbra that the service's own firewall refuses (systemd's
// IPAddressAllow). Zimbra's address has most likely changed since « fluid-ng-front-config install »
// wrote the addresses it allows. The kernel says it in two ways: EPERM at once, or, for TCP, a
// connection that never ends, its packets dropped. The second is told apart by firewallRefuses.
var ErrFirewall = errors.New("connection refused by the unit's firewall")

// firewallSaid is when the journal last said so: once a minute is enough.
var firewallSaid atomic.Int64

// originTransport tells Zimbra whose request it is. Without this it sees the front's address for
// every user, and its login filter, which counts failures per address, would cut them all off
// together: past zimbraInvalidLoginFilterMaxFailedLogin failures, every request gets a 503 for
// zimbraInvalidLoginFilterDelayInMinBetwnReqBeforeReinstating minutes.
//
// X-Forwarded-For is what zimbra_http_originating_ip_header names by default. Zimbra's nginx appends
// the front's address, and the filter and the audit log both read the first one. Going straight to
// the mailbox port, the front must be listed in zimbraMailTrustedIP for the header to count.
type originTransport struct{ next http.RoundTripper }

func (t originTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if ip := mail.ClientIP(req.Context()); ip != "" {
		req = req.Clone(req.Context())
		req.Header.Set("X-Forwarded-For", ip)
	}
	res, err := t.next.RoundTrip(req)
	if err == nil {
		return res, nil
	}
	unsent := neverSent(err)
	refused, where := errors.Is(err, syscall.EPERM), req.URL.Host
	if !refused && timedOut(err) {
		if at, ok := firewallRefuses(req.URL); ok {
			refused, where, unsent = true, at, true
		}
	}
	if refused {
		err = fmt.Errorf("%w (IPAddressAllow) to %s; if Zimbra's address changed, run \"fluid-ng-front-config install\" again: %v", ErrFirewall, where, err)
		if now := time.Now().Unix(); now-firewallSaid.Load() >= 60 {
			firewallSaid.Store(now)
			slog.Error("zimbra", "err", err)
		}
	}
	if unsent {
		err = i18n.Errorf("%w: %w", mail.ErrUnreached, err)
	}
	return res, err
}

// unreached is err without the url.Error the HTTP client puts around a call that never reached the
// server: what is left says itself in the language of whoever reads it (mail.ErrUnreached), and the
// address is in the log already.
func unreached(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && errors.Is(ue.Err, mail.ErrUnreached) {
		return ue.Err
	}
	return err
}

// timedOut is a timeout of the network or of the context: context.DeadlineExceeded is a net.Error.
func timedOut(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// firewallRefuses says whether the service's firewall drops what goes to the address of u, and
// names it. A TCP connection the firewall drops only times out, like a stopped server; a UDP
// datagram, though, gets EPERM at once from the same filter. One empty datagram per address of the
// name, to the same port, after a timeout only.
func firewallRefuses(u *url.URL) (string, bool) {
	port := u.Port()
	if port == "" {
		port = "443"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addrs, err := lookupHost(ctx, u.Hostname())
	if err != nil {
		return "", false
	}
	for _, a := range addrs {
		at := net.JoinHostPort(a, port)
		if errors.Is(sendUDP(at), syscall.EPERM) {
			return at, true
		}
	}
	return "", false
}

// lookupHost and sendUDP reach the network: the tests replace them.
var (
	lookupHost = net.DefaultResolver.LookupHost
	sendUDP    = func(at string) error {
		c, err := net.Dial("udp", at)
		if err != nil {
			return err
		}
		defer c.Close()
		_, err = c.Write([]byte{0})
		return err
	}
)

// neverSent is a transport failure that comes before any byte of the request leaves: the name
// does not resolve, the connection is refused, or Zimbra's certificate is not trusted.
func neverSent(err error) bool {
	var op *net.OpError
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	return errors.As(err, &op) && op.Op == "dial" || errors.As(err, &dns) || errors.As(err, &cert)
}

// answerStartMax bounds what an answer that is not SOAP leaves in an error, hence in the journal.
const answerStartMax = 160

// answerStart is the start of an answer that is not a SOAP envelope (most often the page nginx or
// Jetty puts in its place), for the journal: the markup dropped, the white space collapsed, cut
// on a character. It only comes from what the server sent, never from the request.
func answerStart(raw []byte) string {
	var b strings.Builder
	inTag, space := false, false
	for _, r := range string(raw) {
		switch {
		case r == '<':
			inTag = true
			space = true
		case r == '>' && inTag:
			inTag = false
		case inTag, r == utf8.RuneError:
		case unicode.IsSpace(r) || unicode.IsControl(r):
			space = true
		default:
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
		}
		if b.Len() >= answerStartMax {
			break
		}
	}
	out := b.String()
	for len(out) > answerStartMax {
		_, n := utf8.DecodeLastRuneInString(out)
		out = out[:len(out)-n]
	}
	return out
}

// gatewayStatus is an answer that Zimbra's nginx or Jetty gave in its place, before any SOAP
// handler ran: the body is then not a SOAP envelope.
func gatewayStatus(code int) bool {
	return code == http.StatusBadGateway || code == http.StatusServiceUnavailable
}

// jettyUnavailable says a 503 body is the error page of Jetty (the mailbox's server), not nginx's or a proxy's: the filter of
// failed sign-ins sends the status alone, and Jetty writes the page.
func jettyUnavailable(body []byte) bool {
	t := strings.ToLower(string(body))
	if strings.Contains(t, "nginx") {
		return false
	}
	return strings.Contains(t, "jetty") || (strings.Contains(t, "error 503") && strings.Contains(t, "service unavailable"))
}

// RawSource fetches a message as it was received.
func (c *Client) RawSource(ctx context.Context, token, msg string) (*mail.AttachmentBlob, error) {
	return c.read(ctx, token, "/service/content/get?id="+url.QueryEscape(msg), "message-"+msg+".eml")
}

// RawSourceHead is RawSource for a reader that stops after the start of the source, as the
// gateway's header blocks do: it asks for the source uncompressed. Compressed, the server would
// compress ahead of what is read, for a few kibibytes on the loopback. An answer compressed all
// the same is refused, never read as the source.
func (c *Client) RawSourceHead(ctx context.Context, token, msg string) (*mail.AttachmentBlob, error) {
	return c.fetch(ctx, token, "/service/content/get?id="+url.QueryEscape(msg), "message-"+msg+".eml", true)
}

// Download fetches an attachment. Here the token travels in the ZM_AUTH_TOKEN cookie:
// that is how /service/home authenticates, and a GET request is not subject to the CSRF check.
// disp=a asks for the part as it was sent: inline, Zimbra filters HTML and SVG first.
func (c *Client) Download(ctx context.Context, token, msg, part string) (*mail.AttachmentBlob, error) {
	return c.read(ctx, token, "/service/home/~/?auth=co&disp=a&id="+url.QueryEscape(msg)+"&part="+url.QueryEscape(part), "piece-jointe")
}

// ReadFile fetches the content of a file from the briefcase; version 0: the latest.
func (c *Client) ReadFile(ctx context.Context, token, id string, version int) (*mail.AttachmentBlob, error) {
	path := "/service/home/~/?auth=co&id=" + url.QueryEscape(id)
	if version > 0 {
		path += "&ver=" + strconv.Itoa(version)
	}
	return c.read(ctx, token, path, "fichier")
}

// waitTimeout is how long Zimbra holds a NoOp. It must stay above zimbra_noop_min_timeout (30 s),
// and short enough for a dead connection to be noticed.
const waitTimeout = 60 * time.Second

// userAgent is how the front names itself to Zimbra, in the header of each request: its name, without a version.
// A server with the correction that sets the X-Mailer of a message sent to « Fluid-NG » no longer writes it there, and the
// name is seen in Zimbra's own logs only (ua=); one without it writes « Zimbra … (fluid-ng front) » into each message sent, and
// a version there would be told to every recipient. A struct, not a map: each
// request copies it, and no field can be added to it on the way.
var userAgent = struct {
	Name string `json:"name"`
}{Name: "fluid-ng front"}

// WaitForChange long-polls Zimbra. A NoOp only waits within a server session, and the first one
// answers at once with the session it just created. The answer's changes sit in the SOAP header,
// which Call does not read.
func (c *Client) WaitForChange(ctx context.Context, token string, state *mail.WaitState) (bool, error) {
	session := map[string]any{}
	headers := map[string]any{"_jsns": "urn:zimbra", "userAgent": userAgent,
		"authToken": content{token}, "session": session}
	if state.Session != "" {
		session["id"] = state.Session
		headers["notify"] = map[string]any{"seq": state.Sequence}
	}
	b, err := json.Marshal(map[string]any{"Header": map[string]any{"context": headers},
		"Body": map[string]any{"NoOpRequest": map[string]any{"_jsns": nsMail, "wait": 1, "timeout": waitTimeout.Milliseconds()}}})
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+"/service/soap/NoOpRequest", bytes.NewReader(b))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	res, err := httpsec.Do(c.Stream, req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return false, err
	}
	var rep struct {
		Header struct {
			Context struct {
				Session struct {
					ID string `json:"id"`
				} `json:"session"`
				Notify []struct {
					Seq     whole `json:"seq"`
					Created struct {
						M []createdMessage `json:"m"`
					} `json:"created"`
					Modified struct {
						Folder []struct {
							ID string `json:"id"`
							U  *whole `json:"u"`
						} `json:"folder"`
					} `json:"modified"`
				} `json:"notify"`
			} `json:"context"`
		}
		Body struct {
			Fault *struct {
				Detail struct{ Error struct{ Code string } }
			}
		}
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		return false, fmt.Errorf("zimbra: unreadable response to NoOpRequest (HTTP %d): %w", res.StatusCode, err)
	}
	if rep.Body.Fault != nil {
		if code := rep.Body.Fault.Detail.Error.Code; codesSession[code] {
			return false, i18n.Errorf("%w (%s)", mail.ErrSession, code)
		}
		return false, fmt.Errorf("zimbra: NoOpRequest refused: %s", rep.Body.Fault.Detail.Error.Code)
	}
	id := rep.Header.Context.Session.ID
	// A replaced session lost whatever happened in between: better one refresh too many.
	lost := state.Session != "" && id != "" && id != state.Session
	if id != "" {
		state.Session = id
	}
	changed := lost
	state.Arrived, state.InboxKnown = nil, false
	for _, n := range rep.Header.Context.Notify {
		state.Sequence = max(state.Sequence, int(n.Seq))
		changed = true
		for _, m := range n.Created.M {
			if a, ok := m.arrival(); ok {
				state.Arrived = append(state.Arrived, a)
			}
		}
		for _, f := range n.Modified.Folder {
			if f.ID == mail.FolderInbox && f.U != nil {
				state.InboxUnread, state.InboxKnown = int(*f.U), true
			}
		}
	}
	return changed, nil
}

// createdMessage is a message a notification says was created: in a session's notifications,
// Zimbra gives its folder, flags, sender and subject.
type createdMessage struct {
	ID      string `json:"id"`
	Folder  string `json:"l"`
	Flags   string `json:"f"`
	Subject string `json:"su"`
	E       []struct {
		A string `json:"a"`
		P string `json:"p"`
		T string `json:"t"`
	} `json:"e"`
}

// noArrival: the folders a new unread message there is not news from (junk, trash, sent, drafts).
var noArrival = map[string]bool{mail.FolderTrashed: true, "4": true, mail.FolderSent: true, "6": true}

// arrival is the news of an unread message, outside those folders and the shared ones (an id with
// a colon is another mailbox's).
func (m createdMessage) arrival() (mail.Arrival, bool) {
	if !strings.Contains(m.Flags, "u") || noArrival[m.Folder] || strings.Contains(m.Folder, ":") {
		return mail.Arrival{}, false
	}
	a := mail.Arrival{ID: m.ID, Folder: m.Folder, Subject: m.Subject}
	for _, e := range m.E {
		if e.T == "f" {
			a.From = cmp.Or(e.P, e.A)
		}
	}
	return a, true
}

// maxEditorPage bounds the editor page: it only holds a script tag and a signed configuration.
const maxEditorPage = 1 << 20

// EditorPage fetches the page of Zimbra's editing extension with the session's token. The browser
// has no Zimbra session of its own: the front's cookie never reaches the Zimbra host. A refusal
// here is about this document, not about the session, unlike in lire.
func (c *Client) EditorPage(ctx context.Context, token, encodedID string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/service/extension/doc/"+url.PathEscape(encodedID), nil)
	if err != nil {
		return nil, err
	}
	req.AddCookie(&http.Cookie{Name: "ZM_AUTH_TOKEN", Value: token})
	res, err := httpsec.Do(c.Stream, req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return io.ReadAll(io.LimitReader(res.Body, maxEditorPage))
	case http.StatusForbidden, http.StatusUnauthorized:
		return nil, mail.ErrRefused
	case http.StatusNotFound:
		return nil, mail.ErrNotFound
	}
	return nil, fmt.Errorf("zimbra: editor: HTTP %d: %s", res.StatusCode, res.Header.Get("x-zimbra-fault-message"))
}

func (c *Client) read(ctx context.Context, token, path, nameByFallback string) (*mail.AttachmentBlob, error) {
	return c.fetch(ctx, token, path, nameByFallback, false)
}

// fetch is read; plain asks for the answer uncompressed. The header set here, the transport
// neither asks for gzip nor undoes it.
func (c *Client) fetch(ctx context.Context, token, path, nameByFallback string, plain bool) (*mail.AttachmentBlob, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path, nil)
	if err != nil {
		return nil, err
	}
	req.AddCookie(&http.Cookie{Name: "ZM_AUTH_TOKEN", Value: token})
	if plain {
		req.Header.Set("Accept-Encoding", "identity")
	}
	res, err := httpsec.Do(c.Stream, req)
	if err != nil {
		return nil, err
	}
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		res.Body.Close()
		return nil, mail.ErrSession
	case http.StatusNotFound:
		res.Body.Close()
		return nil, mail.ErrNotFound
	default:
		res.Body.Close()
		return nil, fmt.Errorf("zimbra: attachment: HTTP %d", res.StatusCode)
	}
	if ce := res.Header.Get("Content-Encoding"); plain && ce != "" && !strings.EqualFold(ce, "identity") {
		res.Body.Close()
		return nil, fmt.Errorf("zimbra: asked without compression, the response comes as %q", ce)
	}
	name := nameByFallback
	if _, p, err := mime.ParseMediaType(res.Header.Get("Content-Disposition")); err == nil && p["filename"] != "" {
		name = p["filename"]
	}
	return &mail.AttachmentBlob{Name: mail.NameFile(name), Type: res.Header.Get("Content-Type"), Body: res.Body}, nil
}

// Fault is an error returned by Zimbra (Body.Fault), with its code (mail.NO_SUCH_CONV…) and the
// arguments the server names (Detail.Error.a), such as the rule a new password breaks.
type Fault struct {
	Code   string
	Reason string
	Args   map[string]string
}

func (f *Fault) Error() string { return "zimbra: " + f.Code + ": " + f.Reason }

// Error codes that mean: no valid session, one must log in (again).
var codesSession = map[string]bool{
	"service.AUTH_REQUIRED": true,
	"service.AUTH_EXPIRED":  true,
	"account.AUTH_FAILED":   true,
}

// Error codes that mean: the object does not exist (or no longer).
var codesNotFound = map[string]bool{
	"mail.NO_SUCH_CONV":    true,
	"mail.NO_SUCH_CONTACT": true,
	"mail.NO_SUCH_CALITEM": true,
	"mail.NO_SUCH_APPT":    true,
	"mail.NO_SUCH_TAG":     true,
	"mail.NO_SUCH_MSG":     true,
	"mail.NO_SUCH_FOLDER":  true,
	"mail.NO_SUCH_ITEM":    true,
	// GetMsg asked for a part its message does not have: an attached message that is not there.
	"mail.NO_SUCH_PART": true,
	// GetItem by a name or a path that no file has: the server looks for a document there and
	// answers « no such document: -1 » (Mailbox.getItemByPath).
	"mail.NO_SUCH_DOC": true,
}

// Call sends a request and decodes the response body into out.
//
// The token travels in the SOAP header (context.authToken) and not in the ZM_AUTH_TOKEN cookie:
// the browser never sends it by itself, and the browser's CSRF protection is done by the
// front itself (its own token, on every form). Without a token, the
// request is anonymous (AuthRequest).
func (c *Client) Call(ctx context.Context, token, name string, body, out any) error {
	if m := mail.MeterOf(ctx); m != nil {
		start := time.Now()
		defer func() { m.Add(name, time.Since(start)) }()
	}
	scope := map[string]any{
		"_jsns":     "urn:zimbra",
		"userAgent": userAgent,
	}
	if token != "" {
		scope["authToken"] = content{token}
	}
	b, err := json.Marshal(map[string]any{
		"Header": map[string]any{"context": scope},
		"Body":   map[string]any{name + "Request": body},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+"/service/soap/"+name+"Request", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	res, err := httpsec.Do(c.HTTP, req)
	if err != nil {
		return unreached(err)
	}
	defer res.Body.Close()
	rawSource, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	var rep struct {
		Body map[string]json.RawMessage
	}
	if err := json.Unmarshal(rawSource, &rep); err != nil {
		if res.StatusCode == http.StatusServiceUnavailable && jettyUnavailable(rawSource) {
			// Jetty's page, with the 503 and nothing else: what the filter of failed sign-ins answers (sendError, no body of
			// its own). nginx, when the mailbox is down, has its own page.
			return i18n.Errorf("%w: %sRequest (HTTP %d)", mail.ErrAddressSuspended, name, res.StatusCode)
		}
		if gatewayStatus(res.StatusCode) {
			return i18n.Errorf("%w: %sRequest (HTTP %d)", mail.ErrUnreached, name, res.StatusCode)
		}
		start := ""
		// A body that starts like JSON is data (a SOAP envelope cut short, the message in it):
		// only what is not data, the page of a proxy, tells why.
		if t := bytes.TrimSpace(rawSource); len(t) > 0 && t[0] != '{' && t[0] != '[' {
			start = fmt.Sprintf(": start of the response: %q", answerStart(rawSource))
		}
		return fmt.Errorf("zimbra: unreadable response to %sRequest (HTTP %d): %w%s", name, res.StatusCode, err, start)
	}
	if f, ok := rep.Body["Fault"]; ok {
		var fault struct {
			Reason struct{ Text string }
			Detail struct {
				Error struct {
					Code string
					A    []struct {
						N       string `json:"n"`
						Content string `json:"_content"`
					} `json:"a"`
				}
			}
		}
		_ = json.Unmarshal(f, &fault)
		code := fault.Detail.Error.Code
		var args map[string]string
		for _, a := range fault.Detail.Error.A {
			if args == nil {
				args = map[string]string{}
			}
			args[a.N] = a.Content
		}
		switch {
		case codesSession[code]:
			// Wrapped twice: Auth has to tell a wrong code from an expired token.
			return i18n.Errorf("%w: %w", mail.ErrSession, &Fault{Code: code, Reason: fault.Reason.Text, Args: args})
		case codesNotFound[code]:
			return i18n.Errorf("%w (%s)", mail.ErrNotFound, code)
		case code == "service.PERM_DENIED":
			return i18n.Errorf("%w (%s)", mail.ErrRefused, code)
		}
		return &Fault{Code: code, Reason: fault.Reason.Text, Args: args}
	}
	r, ok := rep.Body[name+"Response"]
	if !ok {
		return fmt.Errorf("zimbra: %sResponse missing (HTTP %d)", name, res.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r, out)
}

// Upload sends a file to /service/upload and returns its identifier. As for downloads, the
// token travels in the cookie. The response has the form
// 200,'null',[{"aid":"…","ct":"…","filename":"…","s":123}].
func (c *Client) Upload(ctx context.Context, token, name, typeMIME string, body io.Reader) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+"/service/upload?fmt=raw,extended", body)
	if err != nil {
		return "", err
	}
	if typeMIME == "" {
		typeMIME = "application/octet-stream"
	}
	req.Header.Set("Content-Type", typeMIME)
	req.Header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": mail.NameFile(name)}))
	req.AddCookie(&http.Cookie{Name: "ZM_AUTH_TOKEN", Value: token})
	res, err := httpsec.Do(c.Stream, req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	rawSource, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", err
	}
	text := string(rawSource)
	switch {
	case res.StatusCode == http.StatusUnauthorized || strings.HasPrefix(text, "401"):
		return "", mail.ErrSession
	case strings.HasPrefix(text, "413"):
		return "", mail.ErrTooLarge
	}
	start, end := strings.IndexByte(text, '['), strings.LastIndexByte(text, ']')
	if !strings.HasPrefix(text, "200") || start < 0 || end < start {
		return "", fmt.Errorf("zimbra: upload refused (HTTP %d): %.80s", res.StatusCode, text)
	}
	var depots []struct {
		AID string `json:"aid"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &depots); err != nil {
		return "", fmt.Errorf("zimbra: unreadable upload response: %w", err)
	}
	if len(depots) == 0 || depots[0].AID == "" {
		return "", fmt.Errorf("zimbra: upload without an identifier")
	}
	return depots[0].AID, nil
}

// content is the JSON form of a Zimbra text element: {"_content": "…"}.
type content struct {
	Content string `json:"_content"`
}

// Package zimbra talks to mailboxd through the SOAP API in JSON (POST /service/soap/<Name>Request).
package zimbra

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Client calls the SOAP API of a Zimbra server.
type Client struct {
	Base   string       // for example https://mail.exemple.fr (without /service/soap)
	HTTP   *http.Client // timeouts included
	Stream *http.Client // downloads: without a global timeout, the request's context is enough
	Agent  string       // how Zimbra's logs name this program

	authBase string         // where the AuthRequest goes (MTA auth port); empty: same as Base
	authPath string         // the SOAP path there: /service/admin/soap, the one the port serves
	authHTTP *http.Client   // dials authBase but verifies the certificate under the server name
	caPool   *x509.CertPool // the authority TrustCA added, shared with the auth endpoint
}

// soapPath is where the user SOAP lives; adminSOAPPath is the admin servlet, which serves user
// commands too and is the only SOAP the MTA auth port exposes (see AuthEndpoint).
const (
	soapPath      = "/service/soap"
	adminSOAPPath = "/service/admin/soap"
)

// NewClient returns a client with reasonable timeouts.
func NewClient(base string) *Client {
	transport := originTransport{http.DefaultTransport}
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 30 * time.Second, Transport: transport},
		Stream: &http.Client{Transport: transport}, Agent: "fluid-ng front"}
}

// TrustCA adds the certificates of a PEM file to those the client accepts: a fresh Zimbra presents
// a certificate signed by its own authority. The system's authorities stay, for the day the server
// gets a public certificate.
func (c *Client) TrustCA(file string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		return err
	}
	if !pool.AppendCertsFromPEM(b) {
		return fmt.Errorf("%s : aucun certificat", file)
	}
	c.caPool = pool
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	transport := originTransport{t}
	c.HTTP.Transport, c.Stream.Transport = transport, transport
	return nil
}

// AuthEndpoint sends the AuthRequest to authURL instead of Base. A two-factor account must use an
// application-specific password for ActiveSync, and an AuthRequest on 443 (protocol "soap") refuses
// it; the Zimbra MTA auth port (zimbraMtaAuthPort) accepts it and returns a normal token. authURL is
// where to connect — in production the loopback, https://127.0.0.1:<zimbraMtaAuthPort>, so this
// password traffic never leaves the host — while serverName is the name on the certificate that port
// presents (the Zimbra server's own name), verified even though the connection goes to the loopback.
// There the request goes to /service/admin/soap, the admin servlet (which serves user commands too):
// it is the only SOAP the MTA auth port exposes. The request names the server in its Host header too,
// with the endpoint's port: Zimbra's Jetty refuses a Host that does not match the name sent in SNI
// ("400: Host does not match SNI"). The authority is the one TrustCA added, else the system's. Call
// it after TrustCA.
func (c *Client) AuthEndpoint(authURL, serverName string) error {
	u, err := url.Parse(authURL)
	if err != nil {
		return err
	}
	if u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("point d'authentification : https://hôte[:port] attendu, reçu %q", authURL)
	}
	if serverName == "" {
		return fmt.Errorf("point d'authentification : nom du serveur vide")
	}
	pool := c.caPool
	if pool == nil {
		if pool, err = x509.SystemCertPool(); err != nil {
			return err
		}
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	// ServerName overrides the URL host for SNI and verification: the connection is to authURL (the
	// loopback), the certificate is checked against the server's name.
	t.TLSClientConfig = &tls.Config{RootCAs: pool, ServerName: serverName, MinVersion: tls.VersionTLS12}
	host := serverName
	if port := u.Port(); port != "" {
		host = net.JoinHostPort(serverName, port)
	}
	c.authHTTP = &http.Client{Timeout: 30 * time.Second, Transport: originTransport{hostTransport{host, t}}}
	c.authBase = strings.TrimRight(authURL, "/")
	c.authPath = adminSOAPPath
	return nil
}

// hostTransport sends every request with the given Host header, whatever the URL's host: the
// connection goes to the loopback, the server expects its own name.
type hostTransport struct {
	host string
	next http.RoundTripper
}

func (t hostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Host = t.host
	return t.next.RoundTrip(req)
}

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
	ip := mail.ClientIP(req.Context())
	if ip == "" {
		return t.next.RoundTrip(req)
	}
	req = req.Clone(req.Context())
	req.Header.Set("X-Forwarded-For", ip)
	return t.next.RoundTrip(req)
}

// RawSource fetches a message as it was received.
func (c *Client) RawSource(ctx context.Context, token, msg string) (*mail.AttachmentBlob, error) {
	return c.read(ctx, token, "/service/content/get?id="+url.QueryEscape(msg), "message-"+msg+".eml")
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

// WaitForChange long-polls Zimbra. A NoOp only waits within a server session, and the first one
// answers at once with the session it just created. The answer's changes sit in the SOAP header,
// which Call does not read.
func (c *Client) WaitForChange(ctx context.Context, token string, state *mail.WaitState) (bool, error) {
	session := map[string]any{}
	headers := map[string]any{"_jsns": "urn:zimbra", "userAgent": map[string]any{"name": c.Agent, "version": "0.1"},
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
	res, err := c.Stream.Do(req)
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
					Seq whole `json:"seq"`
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
		return false, fmt.Errorf("zimbra : réponse illisible à NoOpRequest (HTTP %d) : %w", res.StatusCode, err)
	}
	if rep.Body.Fault != nil {
		if code := rep.Body.Fault.Detail.Error.Code; codesSession[code] {
			return false, fmt.Errorf("%w (%s)", mail.ErrSession, code)
		}
		return false, fmt.Errorf("zimbra : NoOpRequest refusée : %s", rep.Body.Fault.Detail.Error.Code)
	}
	id := rep.Header.Context.Session.ID
	// A replaced session lost whatever happened in between: better one refresh too many.
	lost := state.Session != "" && id != "" && id != state.Session
	if id != "" {
		state.Session = id
	}
	changed := lost
	for _, n := range rep.Header.Context.Notify {
		state.Sequence = max(state.Sequence, int(n.Seq))
		changed = true
	}
	return changed, nil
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
	res, err := c.Stream.Do(req)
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
	return nil, fmt.Errorf("zimbra : éditeur : HTTP %d : %s", res.StatusCode, res.Header.Get("x-zimbra-fault-message"))
}

func (c *Client) read(ctx context.Context, token, path, nameByFallback string) (*mail.AttachmentBlob, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path, nil)
	if err != nil {
		return nil, err
	}
	req.AddCookie(&http.Cookie{Name: "ZM_AUTH_TOKEN", Value: token})
	res, err := c.Stream.Do(req)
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
		return nil, fmt.Errorf("zimbra : pièce jointe : HTTP %d", res.StatusCode)
	}
	name := nameByFallback
	if _, p, err := mime.ParseMediaType(res.Header.Get("Content-Disposition")); err == nil && p["filename"] != "" {
		name = p["filename"]
	}
	return &mail.AttachmentBlob{Name: mail.NameFile(name), Type: res.Header.Get("Content-Type"), Body: res.Body}, nil
}

// Fault is an error returned by Zimbra (Body.Fault), with its code (mail.NO_SUCH_CONV…).
type Fault struct {
	Code   string
	Reason string
}

func (f *Fault) Error() string { return "zimbra : " + f.Code + " : " + f.Reason }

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
}

// Call sends a request to Base and decodes the response body into out.
func (c *Client) Call(ctx context.Context, token, name string, body, out any) error {
	return c.callOn(ctx, c.Base, soapPath, c.HTTP, token, name, body, out)
}

// CallAuth sends its request to the authentication endpoint (see AuthEndpoint) rather than Base: the
// Zimbra MTA auth port accepts a two-factor account's application-specific password and returns a
// usable token, which Base (443, protocol "soap") refuses. Without a configured endpoint it is Call.
func (c *Client) CallAuth(ctx context.Context, token, name string, body, out any) error {
	if c.authBase == "" {
		return c.callOn(ctx, c.Base, soapPath, c.HTTP, token, name, body, out)
	}
	return c.callOn(ctx, c.authBase, c.authPath, c.authHTTP, token, name, body, out)
}

// callOn sends a request to base+path through httpc and decodes the response body into out.
//
// The token travels in the SOAP header (context.authToken) and not in the ZM_AUTH_TOKEN cookie:
// the browser never sends it by itself, and the browser's CSRF protection is done by the
// front itself (its own token, on every form). Without a token, the
// request is anonymous (AuthRequest).
func (c *Client) callOn(ctx context.Context, base, path string, httpc *http.Client, token, name string, body, out any) error {
	scope := map[string]any{
		"_jsns":     "urn:zimbra",
		"userAgent": map[string]any{"name": c.Agent, "version": "0.1"},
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path+"/"+name+"Request", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	res, err := httpc.Do(req)
	if err != nil {
		return err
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
		return fmt.Errorf("zimbra : réponse illisible à %sRequest (HTTP %d) : %w", name, res.StatusCode, err)
	}
	if f, ok := rep.Body["Fault"]; ok {
		var fault struct {
			Reason struct{ Text string }
			Detail struct{ Error struct{ Code string } }
		}
		_ = json.Unmarshal(f, &fault)
		code := fault.Detail.Error.Code
		switch {
		case codesSession[code]:
			// Wrapped twice: Auth has to tell a wrong code from an expired token.
			return fmt.Errorf("%w: %w", mail.ErrSession, &Fault{Code: code, Reason: fault.Reason.Text})
		case codesNotFound[code]:
			return fmt.Errorf("%w (%s)", mail.ErrNotFound, code)
		case code == "service.PERM_DENIED":
			return fmt.Errorf("%w (%s)", mail.ErrRefused, code)
		}
		return &Fault{Code: code, Reason: fault.Reason.Text}
	}
	r, ok := rep.Body[name+"Response"]
	if !ok {
		return fmt.Errorf("zimbra : %sResponse absente (HTTP %d)", name, res.StatusCode)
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
	res, err := c.Stream.Do(req)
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
		return "", fmt.Errorf("zimbra : dépôt refusé (HTTP %d) : %.80s", res.StatusCode, text)
	}
	var depots []struct {
		AID string `json:"aid"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &depots); err != nil {
		return "", fmt.Errorf("zimbra : réponse de dépôt illisible : %w", err)
	}
	if len(depots) == 0 || depots[0].AID == "" {
		return "", fmt.Errorf("zimbra : dépôt sans identifiant")
	}
	return depots[0].AID, nil
}

// content is the JSON form of a Zimbra text element: {"_content": "…"}.
type content struct {
	Content string `json:"_content"`
}

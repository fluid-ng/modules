// SPDX-License-Identifier: AGPL-3.0-or-later

package web

// « Vos clients de messagerie » (Réglages › Sécurité) gives each mail client its own application
// password in one gesture, once the second factor is on. For an iPhone, an iPad or a Mac, the
// password travels in a configuration profile (.mobileconfig) that the device installs as it is;
// for any other client, it shows once, to copy.
//
// The profile's link holds no state in the front, which keeps none and may run several times over.
// « Créer » seals the term (ten minutes), the account, the session's Zimbra token, the name and the
// kind, under the seal's own name: a profile's seal opens nothing else, and no other seal opens it.
// GET on the link opens the seal, calls no server, and shows what will be installed; POST creates the
// password with the sealed token, then answers the profile. The server refuses a name that exists,
// so the link serves once; a sign-out ends the token, and the link with it. The password waits
// nowhere: it exists only once the profile has left. Nothing of these pages is written to the log:
// the account would be in it.

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"rsc.io/qr"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	kindIPhone = "iphone" // an iPhone or an iPad, set up by its profile
	kindMac    = "mac"    // a Mac, set up by its profile
	kindOther  = "autre"  // anything else, or a device already set up: the password, to copy

	// sealProfile names the profile's seal, apart from every cookie's.
	sealProfile = "profil"
	// profileTerm is how long a profile's link serves.
	profileTerm = 10 * time.Minute

	profileType = "application/x-apple-aspen-config"
)

// Endpoint is a public name and its port.
type Endpoint struct {
	Host string
	Port int
}

// address is host:port, or the name alone on the port its scheme implies.
func (e Endpoint) address(implied int) string {
	if e.Port == implied {
		return e.Host
	}
	return net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
}

// TLS says how a mail client opens TLS on this port: at once on the ports made for it, else STARTTLS.
func (e Endpoint) TLS() string {
	if e.Port == 993 || e.Port == 465 || e.Port == 995 {
		return "SSL/TLS"
	}
	return "STARTTLS"
}

// Clients are the server's public names, for the settings shown and for the profiles: the front's
// own (which the QR code carries), IMAP and SMTP always, ActiveSync and the calendar and contacts (CalDAV and CardDAV) when the server has them.
type Clients struct {
	Web, IMAP, SMTP, EAS, DAV Endpoint // EAS.Host empty: no ActiveSync; DAV.Host empty: no CalDAV and CardDAV
}

// clientPorts are the ports a name takes when it gives none.
var clientPorts = map[string]int{"web": 443, "imap": 993, "smtp": 587, "eas": 443, "dav": 443}

// ParseClients reads -clients: web=…,imap=…,smtp=…[,eas=…][,dav=…], each a name with or without its port.
// The empty string is no setting at all.
func ParseClients(spec string) (*Clients, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	seen := map[string]Endpoint{}
	for _, item := range strings.Split(spec, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(item), "=")
		implied, known := clientPorts[key]
		switch {
		case !ok:
			return nil, fmt.Errorf("%q: key=name[:port] expected", item)
		case !known:
			return nil, fmt.Errorf("%q: unknown key (web, imap, smtp, eas, dav)", key)
		}
		if _, twice := seen[key]; twice {
			return nil, fmt.Errorf("%q: given twice", key)
		}
		e, err := parseEndpoint(value, implied)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		seen[key] = e
	}
	for _, key := range []string{"web", "imap", "smtp"} {
		if _, ok := seen[key]; !ok {
			return nil, fmt.Errorf("%q is missing: web, imap and smtp are required", key)
		}
	}
	return &Clients{Web: seen["web"], IMAP: seen["imap"], SMTP: seen["smtp"], EAS: seen["eas"], DAV: seen["dav"]}, nil
}

func parseEndpoint(value string, implied int) (Endpoint, error) {
	host, port := value, implied
	if strings.Contains(value, ":") {
		h, p, err := net.SplitHostPort(value)
		if err != nil {
			return Endpoint{}, fmt.Errorf("%q: name[:port] expected", value)
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return Endpoint{}, fmt.Errorf("%q: a port from 1 to 65535 expected", value)
		}
		host, port = h, n
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return Endpoint{}, fmt.Errorf("%q: a name, the one in the server's certificate, not an address", host)
	}
	if len(host) > 253 || strings.HasSuffix(host, ".") || !hostName.MatchString(host) { // sources.go
		return Endpoint{}, fmt.Errorf("%q: a host name expected (letters, digits, hyphens, at least one dot)", host)
	}
	return Endpoint{Host: strings.ToLower(host), Port: port}, nil
}

// UseClients takes -clients. Without it, the page offers no profile: only the password, to copy.
func (s *Server) UseClients(spec string) error {
	c, err := ParseClients(spec)
	if err != nil {
		return err
	}
	s.clients = c
	return nil
}

// VerifyClients is -verifier-clients: it reads spec as -clients does, then dials addr, this
// machine's proxy, under each of its names. The certificate served there must cover the name and
// chain to roots, the system's when nil: a profile has the device give its password to that name.
func VerifyClients(ctx context.Context, spec, addr string, roots *x509.CertPool) error {
	c, err := ParseClients(spec)
	if err != nil {
		return err
	}
	if c == nil {
		return errors.New("no name to check")
	}
	seen := map[string]bool{}
	for _, e := range []Endpoint{c.Web, c.IMAP, c.SMTP, c.EAS, c.DAV} {
		if e.Host == "" || seen[e.Host] {
			continue
		}
		seen[e.Host] = true
		d := tls.Dialer{Config: &tls.Config{ServerName: e.Host, RootCAs: roots, MinVersion: tls.VersionTLS12}}
		conn, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("%s: %w", e.Host, err)
		}
		_ = conn.Close()
	}
	return nil
}

// profileTicket is what a profile's link seals.
type profileTicket struct {
	Term    int64  `json:"e"` // Unix seconds
	Account string `json:"a"`
	Token   string `json:"t"` // the session's Zimbra token
	Name    string `json:"n"` // the application password's
	Kind    string `json:"k"` // kindIPhone or kindMac
	EAS     bool   `json:"x"` // an iPhone's profile is ActiveSync
}

var (
	errTicket        = errors.New("invalid profile link")
	errTicketExpired = errors.New("expired profile link")
)

func (s *Server) sealTicket(t profileTicket) string {
	plain, _ := json.Marshal(t) // strings and numbers only
	return s.seal.Seal(sealProfile, plain)
}

func (s *Server) openTicket(sealed string) (profileTicket, error) {
	plain, err := s.seal.Open(sealProfile, sealed)
	if err != nil {
		return profileTicket{}, errTicket
	}
	var t profileTicket
	if json.Unmarshal(plain, &t) != nil || t.Account == "" || t.Token == "" || t.Name == "" ||
		(t.Kind != kindIPhone && t.Kind != kindMac) {
		return profileTicket{}, errTicket
	}
	if !s.now().Before(time.Unix(t.Term, 0)) {
		return profileTicket{}, errTicketExpired
	}
	return t, nil
}

// ClientsView is the page « Vos clients de messagerie ».
type ClientsView struct {
	SettingsHeader
	Open    bool   // the account may create application passwords now
	Why     string // otherwise, why not
	Apple   bool   // the server has its public names (-clients): profiles are offered
	EAS     bool   // an iPhone's profile is ActiveSync
	Account string
	Clients *Clients
	Name    string // the form, kept after a refusal
	Kind    string
	Result  *ClientResult
}

// ClientResult is what « Créer » gave.
type ClientResult struct {
	Name     string
	Kind     string
	EAS      bool
	QR       template.HTML // an iPhone's: the link, for the device's camera
	Link     string        // a profile's link, for the device the page is open on
	Password string        // another client's: shown once
}

func (s *Server) clientsView(w http.ResponseWriter, r *http.Request) (ClientsView, error) {
	l := lang(r)
	v := ClientsView{SettingsHeader: s.settingsHeader(w, r, "securite"), Kind: kindIPhone, Clients: s.clients}
	if s.auth == nil {
		v.Why = l.T("This server has no application password.")
		return v, nil
	}
	tf, err := s.store.TwoFactor(r.Context())
	if err != nil {
		return v, err
	}
	identity, err := s.store.Identity(r.Context())
	if err != nil {
		return v, err
	}
	v.Account = identity.Account
	switch {
	case !tf.Enabled:
		v.Why = l.T("Turn on two-factor authentication first: without it, your devices use your usual password.")
	case !tf.AppPasswords:
		v.Why = l.T("Your administrator has not opened application passwords on this account.")
	default:
		v.Open = true
	}
	v.Apple = s.clients != nil
	v.EAS = v.Apple && s.clients.EAS.Host != "" && tf.MobileSync
	if !v.Apple {
		v.Kind = kindOther
	}
	return v, nil
}

func (s *Server) clientsPage(w http.ResponseWriter, r *http.Request) {
	v, err := s.clientsView(w, r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, r, "securite-clients", v)
}

func (s *Server) clientsCreate(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	v, err := s.clientsView(w, r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v.Name, v.Kind = strings.TrimSpace(r.PostFormValue("nom")), r.PostFormValue("genre")
	refuse := func(code int, why string) {
		v.Error = why
		w.WriteHeader(code)
		s.render(w, r, "securite-clients", v)
	}
	switch {
	case !v.Open:
		refuse(http.StatusUnprocessableEntity, v.Why)
		return
	case v.Kind != kindIPhone && v.Kind != kindMac && v.Kind != kindOther:
		refuse(http.StatusUnprocessableEntity, lang(r).T("Choose the kind of device."))
		return
	case v.Kind != kindOther && !v.Apple:
		refuse(http.StatusUnprocessableEntity, lang(r).T("This server does not prepare a profile: choose “Device already set up, or other software”."))
		return
	case v.Name == "" || utf8.RuneCountInString(v.Name) > maxAppName:
		refuse(http.StatusUnprocessableEntity, lang(r).Tf("Give a name of %d characters at most.", maxAppName))
		return
	case reservedAppName(v.Name):
		refuse(http.StatusUnprocessableEntity, lang(r).T("Names that start with “MCP —” are reserved for connected applications. Choose another."))
		return
	}
	// The name refused here already, before a profile is sealed for it; the server refuses it
	// again when the password is created.
	apps, err := s.store.AppPasswords(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	for _, p := range apps {
		if strings.EqualFold(p.Name, v.Name) {
			refuse(http.StatusUnprocessableEntity, lang(r).T("This name is already taken. Revoke the old one or choose another."))
			return
		}
	}
	result := &ClientResult{Name: v.Name, Kind: v.Kind}
	if v.Kind == kindOther {
		password, err := s.store.CreateAppPassword(r.Context(), v.Name)
		switch {
		case errors.Is(err, mail.ErrExistsAlready):
			refuse(http.StatusUnprocessableEntity, lang(r).T("This name is already taken. Revoke the old one or choose another."))
			return
		case errors.Is(err, mail.ErrTooManyAppPasswords):
			refuse(http.StatusUnprocessableEntity, lang(r).T(connectTooMany))
			return
		case err != nil:
			s.failure(w, r, err)
			return
		}
		result.Password = password
	} else {
		result.EAS = v.Kind == kindIPhone && v.EAS
		sealed := s.sealTicket(profileTicket{Term: s.now().Add(profileTerm).Unix(), Account: v.Account,
			Token: mail.Token(r.Context()), Name: v.Name, Kind: v.Kind, EAS: result.EAS})
		result.Link = s.prefix + "/profil/" + sealed
		if v.Kind == kindIPhone {
			// A screen is not torn nor stained: the lowest correction keeps the long link's modules large.
			result.QR = qrCode(profileURL(s.clients, result.Link),
				lang(r).T("QR code to aim the camera of the iPhone or the iPad at"), qr.L)
		}
	}
	v.Result, v.Name = result, ""
	if v.Apple {
		v.Kind = kindIPhone
	}
	s.render(w, r, "securite-clients", v)
}

// ProfileView is the page a profile's link opens, on the device.
type ProfileView struct {
	Account, Name string
	Kind          string
	EAS           bool
	Action        string // the same link, for « Installer »
	Error         string // the link no longer serves, or the server refused
}

// profileURL is a profile's link, absolute, as the device's camera reads it.
func profileURL(c *Clients, link string) string { return "https://" + c.Web.address(443) + link }

// profileHeaders: the link stays out of any Referer, and nothing is kept.
func profileHeaders(w http.ResponseWriter) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
}

func (s *Server) profileRefused(w http.ResponseWriter, r *http.Request, code int, why string) {
	w.WriteHeader(code)
	s.render(w, r, "profil", ProfileView{Error: why})
}

// profileTicketOf opens the link's seal, or answers why it no longer serves. No server is called
// before a seal of this front opens.
func (s *Server) profileTicketOf(w http.ResponseWriter, r *http.Request) (profileTicket, bool) {
	profileHeaders(w)
	if s.auth == nil || s.clients == nil {
		http.NotFound(w, r)
		return profileTicket{}, false
	}
	t, err := s.openTicket(r.PathValue("scelle"))
	switch {
	case errors.Is(err, errTicketExpired):
		s.profileRefused(w, r, http.StatusGone, lang(r).T("This link passed its 10 minutes. Start again from Settings › Security › Your mail clients."))
		return profileTicket{}, false
	case err != nil:
		s.profileRefused(w, r, http.StatusNotFound, lang(r).T("This link is not valid. Start again from Settings › Security › Your mail clients."))
		return profileTicket{}, false
	}
	return t, true
}

func (s *Server) profilePage(w http.ResponseWriter, r *http.Request) {
	t, ok := s.profileTicketOf(w, r)
	if !ok {
		return
	}
	s.render(w, r, "profil", ProfileView{Account: t.Account, Name: t.Name, Kind: t.Kind, EAS: t.EAS,
		Action: s.prefix + "/profil/" + r.PathValue("scelle")})
}

func (s *Server) profileInstall(w http.ResponseWriter, r *http.Request) {
	t, ok := s.profileTicketOf(w, r)
	if !ok {
		return
	}
	password, err := s.store.CreateAppPassword(mail.WithToken(r.Context(), t.Token), t.Name)
	switch {
	case errors.Is(err, mail.ErrExistsAlready):
		s.profileRefused(w, r, http.StatusConflict, lang(r).Tf("This profile was already installed. To start again, revoke “%s” in Settings › Security, then create it again.", t.Name))
		return
	case errors.Is(err, mail.ErrReauth):
		s.profileRefused(w, r, http.StatusForbidden, lang(r).T("Confirm that it is you in Settings › Security, then start again."))
		return
	case errors.Is(err, mail.ErrSession):
		s.profileRefused(w, r, http.StatusGone, lang(r).T("This link no longer works: the session that created it is closed. Start again from Settings › Security › Your mail clients."))
		return
	case errors.Is(err, mail.ErrTooManyAppPasswords):
		s.profileRefused(w, r, http.StatusConflict, lang(r).T("This account has reached the maximum number of application passwords. Revoke one in Settings › Security, then start again."))
		return
	case err != nil:
		s.log.Warn("profile: password not created", "err", err) // neither the account nor the name
		s.profileRefused(w, r, http.StatusBadGateway, lang(r).T("The server did not create the password. Try again in a moment."))
		return
	}
	h := w.Header()
	h.Set("Content-Type", profileType)
	h.Set("Content-Disposition", `attachment; filename="`+profileFile(t.Name)+`"`)
	_, _ = w.Write(mobileconfig(lang(r), t, password, *s.clients))
}

// profileFile is the profile's file name, in ASCII.
func profileFile(name string) string {
	var b strings.Builder
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			b.WriteRune(c)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" {
		base = "appareil"
	}
	return "messagerie-" + base + ".mobileconfig"
}

// plist writes an Apple property list; every value is escaped for XML.
type plist struct{ b strings.Builder }

func (p *plist) raw(s string) { p.b.WriteString(s) }

func (p *plist) str(key, value string) {
	p.raw("<key>" + key + "</key><string>")
	_ = xml.EscapeText(&p.b, []byte(value)) // a strings.Builder does not fail
	p.raw("</string>\n")
}

func (p *plist) integer(key string, value int) {
	p.raw("<key>" + key + "</key><integer>" + strconv.Itoa(value) + "</integer>\n")
}

func (p *plist) boolean(key string, value bool) {
	if value {
		p.raw("<key>" + key + "</key><true/>\n")
	} else {
		p.raw("<key>" + key + "</key><false/>\n")
	}
}

// profileID is the same for the same account and name: installing again replaces.
// The prefix keeps the name the module had before the renaming to Fluid-NG, on purpose: it is the
// PayloadIdentifier of the profiles already installed on the phones and computers, and another
// identifier would install a second account beside the first, which nothing on the server can remove.
func profileID(account, name, part string) (identifier, uuid string) {
	sum := sha256.Sum256([]byte(strings.ToLower(account) + "\x00" + name + "\x00" + part))
	b := sum[:16]
	b[6] = b[6]&0x0f | 0x80 // version 8: drawn from our own hash
	b[8] = b[8]&0x3f | 0x80
	h := strings.ToUpper(hex.EncodeToString(b))
	return "zcs-ng.messagerie." + hex.EncodeToString(sum[16:24]), h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// mobileconfig is the profile: one account, ActiveSync or IMAP with SMTP, carrying the password.
func mobileconfig(l *i18n.Lang, t profileTicket, password string, c Clients) []byte {
	var p plist
	p.raw(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n" +
		`<plist version="1.0">` + "\n<dict>\n<key>PayloadContent</key>\n<array>\n<dict>\n")
	accountID, accountUUID := profileID(t.Account, t.Name, "compte")
	what := l.T("IMAP and SMTP")
	if !t.EAS && c.DAV.Host != "" {
		what = l.T("IMAP, SMTP, CalDAV and CardDAV")
	}
	if t.EAS {
		what = "ActiveSync"
		p.str("PayloadType", "com.apple.eas.account")
		p.integer("PayloadVersion", 1)
		p.str("PayloadIdentifier", accountID)
		p.str("PayloadUUID", accountUUID)
		p.str("PayloadDisplayName", "ActiveSync — "+t.Account)
		p.str("Host", c.EAS.address(443))
		p.boolean("SSL", true)
		p.str("UserName", t.Account)
		p.str("EmailAddress", t.Account)
		p.str("Password", password)
		// What the module carries: the mail, the calendar, the contacts and the tasks (the Reminders); not yet the notes. The device
		// does not offer a service the server does not hold. The keys are optional booleans, true by default, iOS 13 (Apple's
		// device-management reference, com.apple.eas.account); at least one must be true. No ...UserOverridable key: the user may
		// switch a service on again in the settings.
		p.boolean("EnableMail", true)
		p.boolean("EnableCalendars", true)
		p.boolean("EnableContacts", true)
		p.boolean("EnableReminders", true)
		p.boolean("EnableNotes", false)
	} else {
		p.str("PayloadType", "com.apple.mail.managed")
		p.integer("PayloadVersion", 1)
		p.str("PayloadIdentifier", accountID)
		p.str("PayloadUUID", accountUUID)
		p.str("PayloadDisplayName", l.Tf("Mail — %s", t.Account))
		p.str("EmailAccountDescription", t.Account)
		p.str("EmailAccountType", "EmailTypeIMAP")
		p.str("EmailAddress", t.Account)
		p.str("IncomingMailServerAuthentication", "EmailAuthPassword")
		p.str("IncomingMailServerHostName", c.IMAP.Host)
		p.integer("IncomingMailServerPortNumber", c.IMAP.Port)
		p.boolean("IncomingMailServerUseSSL", true)
		p.str("IncomingMailServerUsername", t.Account)
		p.str("IncomingPassword", password)
		p.str("OutgoingMailServerAuthentication", "EmailAuthPassword")
		p.str("OutgoingMailServerHostName", c.SMTP.Host)
		p.integer("OutgoingMailServerPortNumber", c.SMTP.Port)
		p.boolean("OutgoingMailServerUseSSL", true)
		p.str("OutgoingMailServerUsername", t.Account)
		p.str("OutgoingPassword", password)
		if c.DAV.Host != "" {
			// The calendar and the contacts come by CalDAV and CardDAV, with the same application password; an account of the profile each.
			for _, d := range []struct{ typ, key, id, name string }{
				{"com.apple.caldav.account", "CalDAV", "caldav", l.Tf("Calendar — %s", t.Account)},
				{"com.apple.carddav.account", "CardDAV", "carddav", l.Tf("Contacts — %s", t.Account)},
			} {
				davID, davUUID := profileID(t.Account, t.Name, d.id)
				p.raw("</dict>\n<dict>\n")
				p.str("PayloadType", d.typ)
				p.integer("PayloadVersion", 1)
				p.str("PayloadIdentifier", davID)
				p.str("PayloadUUID", davUUID)
				p.str("PayloadDisplayName", d.name)
				p.str(d.key+"AccountDescription", d.name)
				p.str(d.key+"HostName", c.DAV.Host)
				p.integer(d.key+"Port", c.DAV.Port)
				p.boolean(d.key+"UseSSL", true)
				p.str(d.key+"Username", t.Account)
				p.str(d.key+"Password", password)
			}
		}
	}
	p.raw("</dict>\n</array>\n")
	id, uuid := profileID(t.Account, t.Name, "profil")
	p.str("PayloadType", "Configuration")
	p.integer("PayloadVersion", 1)
	p.str("PayloadIdentifier", id)
	p.str("PayloadUUID", uuid)
	p.str("PayloadDisplayName", l.Tf("Fluid-NG — mail of %s", t.Account))
	p.str("PayloadDescription", l.Tf("The account %s (%s) for “%s”, with an application password of its own for this device.", t.Account, what, t.Name))
	if _, domain, ok := strings.Cut(t.Account, "@"); ok && domain != "" {
		p.str("PayloadOrganization", domain)
	}
	p.boolean("PayloadRemovalDisallowed", false)
	p.raw("</dict>\n</plist>\n")
	return []byte(p.b.String())
}

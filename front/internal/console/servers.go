// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The servers (docs/admin/conception.md, § 4, slice 3): the servers of the directory, and the page
// of one, grouped as Classic groups it (general, services, MTA, IMAP, POP, volumes). The page tells
// the server's own values from those it inherits from the global configuration (serverInherited).
// Only the attributes of serverGroups and the enabled services can be written; ports, bind
// addresses and volumes are shown, not changed. What touches security or delivery (services,
// relays, trusted networks, SASL, TLS, clear-text logins) goes through a summary, then the second
// confirmation. The console restarts nothing.
//
// Two guards hold whatever the confirmation. The console does not disable a service it depends on
// (mailbox, ldap, proxy) on the server it runs against, nor LDAP on the last server that runs it:
// one click would cut the administration itself. And zimbraMtaMyNetworks takes only networks, none
// wider than /8 in IPv4 or /32 in IPv6: these addresses relay mail without authenticating.

import (
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

type serverKind int

const (
	sText      serverKind = iota // one value on one line
	sLines                       // several values, one per line
	sNetworks                    // zimbraMtaMyNetworks: checked entry by entry
	sBool                        // TRUE or FALSE
	sEnum                        // one of Choices
	sInt                         // a whole number, 0 or more
	sPort                        // 1 to 65535
	sDuration                    // a Zimbra duration: 30d, 12h, 90m, 60s, 500ms, or seconds
	sTrusted                     // addresses or networks, IPv6 bare: zimbraMailTrustedIP and its kind
	sProtocols                   // TLS versions, one per line
)

// serverField is an attribute of a server the page shows; Restart is requiresRestart in
// zimbra-attrs.xml.
type serverField struct {
	Attr, Label, Help string
	Kind              serverKind
	Choices           [][2]string
	Inherits          bool // serverInherited: unset, the server runs with the global configuration's
	Sensitive         bool // summary, then the second confirmation
	Required          bool // the global configuration has nothing above it: never emptied
	Restart           string
	// Zmconfigd: zmconfigd watches the attribute (a VAR of a section of zmconfigd.cf): when it changes,
	// zmconfigd rewrites the configuration of the service and restarts it by itself, at its next pass.
	// The attributes whose restart is mailboxd's are not marked: nothing established that it restarts it.
	Zmconfigd bool
	Host      hostForm // a host the MTA or mailboxd connects to: its form is checked
}

// hostForm: what a host field holds.
type hostForm int

const (
	notHost      hostForm = iota
	hostOnly              // a name or an address, no port
	hostWithPort          // host[:port], or [host]:port, as Postfix takes a relay
)

// labelOf is the label of a field as an argument of an error: shown in the language the error is shown in.
type labelOf string

func (k labelOf) Error() string          { return string(k) }
func (k labelOf) In(l *i18n.Lang) string { return l.T(string(k)) }

// fieldIn is the field with its words in the language l: the table above holds English keys.
func fieldIn(l *i18n.Lang, f serverField) serverField {
	f.Label, f.Help = l.T(f.Label), l.T(f.Help)
	if f.Choices != nil {
		c := make([][2]string, len(f.Choices))
		for i, x := range f.Choices {
			c[i] = [2]string{x[0], l.T(x[1])}
		}
		f.Choices = c
	}
	return f
}

type serverGroup struct {
	ID, Title string
	Help      string
	Fields    []serverField // written by the console
	Shown     []serverField // shown only
}

var (
	yesNo      = [][2]string{{"TRUE", i18n.Mark("yes")}, {"FALSE", i18n.Mark("no")}}
	saslChoice = [][2]string{{"yes", i18n.Mark("yes")}, {"no", i18n.Mark("no")}}
	dnsChoice  = [][2]string{{"disabled", i18n.Mark("disabled")}, {"enabled", i18n.Mark("enabled")}, {"dnssec", "DNSSEC"}}
)

func protocolGroup(id, title, p, enabled, sslEnabled string) serverGroup {
	return serverGroup{ID: id, Title: title, Fields: []serverField{
		{Attr: "zimbra" + p + "ServerEnabled", Label: enabled, Kind: sBool, Choices: yesNo, Inherits: true, Restart: "mailbox"},
		{Attr: "zimbra" + p + "SSLServerEnabled", Label: sslEnabled, Kind: sBool, Choices: yesNo, Inherits: true, Sensitive: true, Restart: "mailbox"},
		{Attr: "zimbra" + p + "CleartextLoginEnabled", Label: i18n.Mark("Clear-text login, without TLS"), Kind: sBool, Choices: yesNo, Inherits: true, Sensitive: true,
			Help: i18n.Mark("The password then goes in clear over the network.")},
		{Attr: "zimbra" + p + "NumThreads", Label: i18n.Mark("Number of threads"), Kind: sInt, Inherits: true, Restart: "mailbox"},
	}, Shown: []serverField{
		{Attr: "zimbra" + p + "BindPort", Label: i18n.Mark("Port")}, {Attr: "zimbra" + p + "SSLBindPort", Label: i18n.Mark("SSL port")},
		{Attr: "zimbra" + p + "ProxyBindPort", Label: i18n.Mark("Proxy port")}, {Attr: "zimbra" + p + "SSLProxyBindPort", Label: i18n.Mark("Proxy SSL port")},
	}}
}

// serverGroups: the attributes of the page, in Classic's groups (ZaServerXFormView).
var serverGroups = []serverGroup{
	{ID: "general", Title: i18n.Mark("General"), Fields: []serverField{
		{Attr: "description", Label: i18n.Mark("Description"), Kind: sText},
		{Attr: "zimbraNotes", Label: i18n.Mark("Notes"), Kind: sText},
	}, Shown: []serverField{
		{Attr: "zimbraServiceHostname", Label: i18n.Mark("Service name")},
		{Attr: "zimbraLmtpAdvertisedName", Label: i18n.Mark("Advertised LMTP name")},
		{Attr: "zimbraMailMode", Label: i18n.Mark("Web mode")},
		{Attr: "zimbraReverseProxyLookupTarget", Label: i18n.Mark("Proxy target"), Choices: yesNo},
	}},
	{ID: "mta", Title: "MTA", Fields: []serverField{
		{Attr: "zimbraMtaRelayHost", Label: i18n.Mark("Relays"), Help: i18n.Mark("host:port, one per line; all outgoing mail goes through it."),
			Kind: sLines, Inherits: true, Sensitive: true, Restart: "mta", Zmconfigd: true, Host: hostWithPort},
		{Attr: "zimbraMtaFallbackRelayHost", Label: i18n.Mark("Fallback relay"), Kind: sText, Inherits: true, Sensitive: true, Restart: "mta", Zmconfigd: true,
			Host: hostWithPort},
		{Attr: "zimbraMtaMyNetworks", Label: i18n.Mark("Trusted networks"),
			Help: i18n.Mark("These addresses relay mail without authenticating. Networks in CIDR, separated by spaces; IPv6 in brackets: [2001:db8::]/32. No wider than /8 in IPv4, /32 in IPv6."),
			Kind: sNetworks, Inherits: true, Sensitive: true, Restart: "mta", Zmconfigd: true},
		{Attr: "zimbraMtaSaslAuthEnable", Label: i18n.Mark("SMTP authentication (SASL)"), Kind: sEnum, Choices: saslChoice, Inherits: true, Sensitive: true, Restart: "mta", Zmconfigd: true},
		{Attr: "zimbraMtaTlsAuthOnly", Label: i18n.Mark("Authentication only under TLS"), Kind: sBool, Choices: yesNo, Inherits: true, Sensitive: true, Restart: "mta", Zmconfigd: true},
		{Attr: "zimbraSmtpHostname", Label: i18n.Mark("SMTP servers of mailboxd"), Help: i18n.Mark("One per line: where mailboxd hands over the mail it sends."),
			Kind: sLines, Inherits: true, Host: hostOnly},
		{Attr: "zimbraSmtpPort", Label: i18n.Mark("SMTP port"), Kind: sPort, Inherits: true, Restart: "mta"},
		{Attr: "zimbraSmtpTimeout", Label: i18n.Mark("SMTP timeout (seconds)"), Kind: sInt, Inherits: true},
		{Attr: "zimbraMtaSmtpDnsSupportLevel", Label: i18n.Mark("DNS of the SMTP client"), Kind: sEnum, Choices: dnsChoice, Inherits: true},
	}},
	protocolGroup("imap", "IMAP", "Imap", i18n.Mark("IMAP server enabled"), i18n.Mark("IMAP over SSL enabled")),
	protocolGroup("pop", "POP", "Pop3", i18n.Mark("POP server enabled"), i18n.Mark("POP over SSL enabled")),
}

// servicesAttr is written from the services form, among the installed ones.
const servicesAttr = "zimbraServiceEnabled"

// protectedServices: what the console needs on the server it runs against. mailbox answers it,
// ldap holds the directory, proxy serves it on 9071.
var protectedServices = []string{"mailbox", "ldap", "proxy"}

var restartLabels = map[string]string{"mta": i18n.Mark("of the MTA"), "mailbox": i18n.Mark("of mailboxd"), "nginxproxy": i18n.Mark("of the proxy"), "antispam": i18n.Mark("of the antispam")}

var zmconfigdText = i18n.Mark("zmconfigd applies it by itself, within a minute or two: there is nothing to restart.")

// effectOf says when changes take effect: zmconfigd applies those it watches by itself, the others
// wait for the restart Zimbra names. Empty when neither applies.
func effectOf(l *i18n.Lang, fields []serverField) string {
	var restarts, waiting []string
	applied := false
	for _, f := range fields {
		if f.Zmconfigd {
			applied = true
			continue
		}
		if w := restartLabels[f.Restart]; w != "" {
			w = l.T(w)
			waiting = append(waiting, l.Tf("“%s”", l.T(f.Label)))
			if !slices.Contains(restarts, w) {
				restarts = append(restarts, w)
			}
		}
	}
	and := " " + l.T("and") + " "
	switch {
	case applied && len(waiting) > 1:
		return l.Tf("According to Zimbra, %s take effect at the restart %s; zmconfigd applies the rest by itself, within a minute or two. The console restarts nothing.", strings.Join(waiting, ", "), strings.Join(restarts, and))
	case applied && len(waiting) > 0:
		return l.Tf("According to Zimbra, %s takes effect at the restart %s; zmconfigd applies the rest by itself, within a minute or two. The console restarts nothing.", strings.Join(waiting, ", "), strings.Join(restarts, and))
	case applied:
		return l.T(zmconfigdText)
	case len(restarts) > 0:
		return l.Tf("According to Zimbra, this takes effect at the restart %s: the console restarts nothing.", strings.Join(restarts, and))
	}
	return ""
}

func fieldOf(attr string) (serverField, bool) {
	if attr == servicesAttr {
		return serverField{Attr: servicesAttr, Label: i18n.Mark("Enabled services"), Kind: sLines, Sensitive: true}, true
	}
	for _, g := range serverGroups {
		for _, f := range g.Fields {
			if f.Attr == attr {
				return f, true
			}
		}
	}
	return serverField{}, false
}

// HostedOn names the Zimbra server the console talks to (-zimbra-nom, or the host of -zimbra).
// Unknown, or naming no server of the directory, every server is taken for it: the guards then
// hold everywhere.
func (s *Server) HostedOn(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.host = strings.TrimSpace(name)
}

func serverNamed(sv admin.Server, name string) bool {
	return name != "" && (strings.EqualFold(sv.Name, name) || strings.EqualFold(sv.Attrs.Get("zimbraServiceHostname"), name))
}

// ownServer tells whether sv may be the server the console runs against; known says whether the
// console knows which one that is.
func (s *Server) ownServer(sv admin.Server, all []admin.Server, listErr error) (own, known bool) {
	s.mu.Lock()
	host := s.host
	s.mu.Unlock()
	known = host != "" && listErr == nil && slices.ContainsFunc(all, func(x admin.Server) bool { return serverNamed(x, host) })
	if !known {
		return true, false
	}
	return serverNamed(sv, host), true
}

// --- Trusted networks ---

// networkEntries splits values of zimbraMtaMyNetworks as Postfix reads mynetworks: whitespace or
// commas.
func networkEntries(values []string) []string {
	var out []string
	for _, v := range values {
		out = append(out, strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' })...)
	}
	return out
}

// checkNetwork returns an entry of mynetworks in its canonical form, or why the console refuses it:
// only networks (no table, no file), IPv6 in brackets as Postfix wants it, no host bits, and no
// network wider than /8 in IPv4 or /32 in IPv6.
func checkNetwork(e string) (string, error) {
	addr, bits := e, -1
	if i := strings.LastIndexByte(e, '/'); i >= 0 {
		n, err := strconv.Atoi(e[i+1:])
		if err != nil || n < 0 {
			return "", i18n.Errorf("\"%s\": the length of the prefix is not a number", e)
		}
		addr, bits = e[:i], n
	}
	bracketed := strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]")
	if bracketed {
		addr = addr[1 : len(addr)-1]
	}
	ip, err := netip.ParseAddr(addr)
	if err != nil || ip.Zone() != "" {
		return "", i18n.Errorf("\"%s\" is not a network: an IPv4 or IPv6 address, and its prefix length", e)
	}
	switch {
	case ip.Is4() && bracketed:
		return "", i18n.Errorf("\"%s\": no brackets around an IPv4 address", e)
	case ip.Is6() && !bracketed:
		return "", i18n.Errorf("\"%s\": an IPv6 address is written in brackets, like [2001:db8::]/32", e)
	}
	if bits < 0 {
		bits = ip.BitLen()
	}
	if bits > ip.BitLen() {
		return "", i18n.Errorf("\"%s\": prefix longer than the address", e)
	}
	if min := map[bool]int{true: 8, false: 32}[ip.Is4()]; bits < min {
		return "", i18n.Errorf("\"%s\" is too wide: these addresses would relay mail without authenticating. No wider than /%d", e, min)
	}
	p := netip.PrefixFrom(ip, bits)
	if p.Masked().Addr() != ip {
		return "", i18n.Errorf("\"%s\" has host bits: write %s", e, canonicalNetwork(p.Masked()))
	}
	return canonicalNetwork(p), nil
}

// tlsVersions are the protocol names nginx and Jetty both take.
var tlsVersions = []string{"TLSv1", "TLSv1.1", "TLSv1.2", "TLSv1.3"}

// zimbraDuration: a number and its unit, as AttributeManager reads a duration (seconds without one).
var zimbraDuration = regexp.MustCompile(`^\d+(ms|[dhms])?$`)

// checkTrusted returns an entry of zimbraMailTrustedIP (or zimbraHttpThrottleSafeIPs) in its
// canonical form: an address or a network, IPv6 without brackets, no host bits, and nothing wider
// than /8 in IPv4 or /32 in IPv6. Who sits there is believed about the client's address, or let
// through the denial-of-service filter.
func checkTrusted(e string) (string, error) {
	if strings.ContainsAny(e, "[]") {
		return "", i18n.Errorf("\"%s\": without brackets here, like 2001:db8::/32", e)
	}
	addr, bits := e, -1
	if i := strings.LastIndexByte(e, '/'); i >= 0 {
		n, err := strconv.Atoi(e[i+1:])
		if err != nil || n < 0 {
			return "", i18n.Errorf("\"%s\": the length of the prefix is not a number", e)
		}
		addr, bits = e[:i], n
	}
	ip, err := netip.ParseAddr(addr)
	if err != nil || ip.Zone() != "" {
		return "", i18n.Errorf("\"%s\" is neither an address nor a network", e)
	}
	if bits < 0 {
		bits = ip.BitLen()
	}
	if bits > ip.BitLen() {
		return "", i18n.Errorf("\"%s\": prefix longer than the address", e)
	}
	if min := map[bool]int{true: 8, false: 32}[ip.Is4()]; bits < min {
		return "", i18n.Errorf("\"%s\" is too wide: no wider than /%d", e, min)
	}
	p := netip.PrefixFrom(ip, bits)
	if p.Masked().Addr() != ip {
		return "", i18n.Errorf("\"%s\" has host bits: write %s", e, p.Masked())
	}
	if bits == ip.BitLen() {
		return ip.String(), nil
	}
	return p.String(), nil
}

func canonicalNetwork(p netip.Prefix) string {
	if p.Addr().Is4() {
		return p.String()
	}
	return "[" + p.Addr().String() + "]/" + strconv.Itoa(p.Bits())
}

// networkSet reads entries already in the directory in their canonical form, as they are when the
// console cannot read them.
func networkSet(values []string, check func(string) (string, error)) []string {
	var out []string
	for _, e := range networkEntries(values) {
		if c, err := check(e); err == nil {
			e = c
		}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}

// networkDiff says what a change of the trusted networks adds and removes.
func networkDiff(cur, next []string, check func(string) (string, error)) (added, removed []string) {
	a, b := networkSet(cur, check), networkSet(next, check)
	for _, e := range b {
		if !slices.Contains(a, e) {
			added = append(added, e)
		}
	}
	for _, e := range a {
		if !slices.Contains(b, e) {
			removed = append(removed, e)
		}
	}
	return added, removed
}

// --- Reading the form ---

// serverForm reads the attributes the form says it offers (« champs ») and the administrator may
// set. Within them an empty value unsets the server's own: the global configuration then applies.
func serverForm(r *http.Request, sv *admin.Server, rg admin.Rights) (admin.Attrs, []string, error) {
	return readFields(r, fieldOf, sv.Denied, rg, func(attr string) ([]string, bool) {
		if attr == servicesAttr {
			return enabledFromForm(r, sv), true
		}
		return nil, false
	})
}

func (k serverKind) multiline() bool {
	return k == sLines || k == sNetworks || k == sTrusted || k == sProtocols
}

// readFields reads the fields the form says it offers (« champs »), known to lookup, not denied,
// that the administrator may set; special answers for the fields that are not plain inputs.
func readFields(r *http.Request, lookup func(string) (serverField, bool), denied []string, rg admin.Rights,
	special func(string) ([]string, bool)) (admin.Attrs, []string, error) {
	next := admin.Attrs{}
	var names []string
	for _, attr := range strings.Fields(r.PostFormValue("champs")) {
		if !rg.CanSet(attr) || slices.Contains(denied, attr) || slices.Contains(names, attr) {
			continue
		}
		f, ok := lookup(attr)
		if !ok {
			continue
		}
		if v, ok := special(attr); ok {
			next[attr] = v
			names = append(names, attr)
			continue
		}
		raw := r.PostFormValue(attr)
		var values []string
		if f.Kind.multiline() {
			for _, l := range strings.Split(raw, "\n") {
				if l = strings.TrimSpace(l); l != "" {
					values = append(values, l)
				}
			}
		} else if v := strings.TrimSpace(raw); v != "" {
			values = []string{v}
		}
		if f.Required && len(values) == 0 {
			return nil, nil, i18n.Errorf("%s: a value is required", labelOf(f.Label))
		}
		for _, v := range values {
			if err := checkValue(f, v); err != nil {
				return nil, nil, err
			}
		}
		next[attr] = values
		names = append(names, attr)
	}
	return next, names, nil
}

// typedServer is what the form held, as typed, to show it again after a refusal.
func typedServer(r *http.Request, sv *admin.Server) admin.Attrs {
	return typedFields(r, fieldOf, func(attr string) ([]string, bool) {
		if attr == servicesAttr {
			return enabledFromForm(r, sv), true
		}
		return nil, false
	})
}

func typedFields(r *http.Request, lookup func(string) (serverField, bool), special func(string) ([]string, bool)) admin.Attrs {
	out := admin.Attrs{}
	for _, attr := range strings.Fields(r.PostFormValue("champs")) {
		f, ok := lookup(attr)
		if !ok {
			continue
		}
		if v, ok := special(attr); ok {
			out[attr] = v
		} else if f.Kind.multiline() {
			out[attr] = strings.Split(strings.ReplaceAll(r.PostFormValue(attr), "\r", ""), "\n")
		} else {
			out[attr] = []string{r.PostFormValue(attr)}
		}
	}
	return out
}

// enabledFromForm: the installed services whose box is ticked, in the server's order; what is
// enabled without being installed is kept as it is.
func enabledFromForm(r *http.Request, sv *admin.Server) []string {
	installed := sv.Attrs.All("zimbraServiceInstalled")
	var out []string
	for _, x := range sv.Attrs.All(servicesAttr) {
		if !slices.Contains(installed, x) {
			out = append(out, x)
		}
	}
	for _, x := range installed {
		if r.PostFormValue("service-"+x) != "" {
			out = append(out, x)
		}
	}
	return out
}

// maxValue bounds one value of a field, and maxHost one host name (RFC 1035 gives 253).
const (
	maxValue = 1024
	maxHost  = 255
)

func checkValue(f serverField, v string) error {
	if utf8.RuneCountInString(v) > maxValue {
		return i18n.Errorf("%s: at most %d characters", labelOf(f.Label), maxValue)
	}
	if f.Host != notHost {
		if err := checkHost(v, f.Host == hostWithPort); err != nil {
			return i18n.Errorf("%s: %v", labelOf(f.Label), err)
		}
	}
	switch f.Kind {
	case sNetworks, sTrusted:
		check := checkNetwork
		if f.Kind == sTrusted {
			check = checkTrusted
		}
		for _, e := range networkEntries([]string{v}) {
			if _, err := check(e); err != nil {
				return i18n.Errorf("%s: %v", labelOf(f.Label), err)
			}
		}
	case sProtocols:
		if !slices.Contains(tlsVersions, v) {
			return i18n.Errorf("%s: \"%s\" is not a TLS version (%s)", labelOf(f.Label), v, strings.Join(tlsVersions, ", "))
		}
	case sDuration:
		if !zimbraDuration.MatchString(v) {
			return i18n.Errorf("%s: a duration such as 30d, 12h, 90m, 60s or 500ms", labelOf(f.Label))
		}
	case sBool, sEnum:
		if !slices.ContainsFunc(f.Choices, func(c [2]string) bool { return c[0] == v }) {
			return i18n.Errorf("%s: unexpected value", labelOf(f.Label))
		}
	case sInt:
		if n, err := strconv.Atoi(v); err != nil || n < 0 {
			return i18n.Errorf("%s: a positive whole number", labelOf(f.Label))
		}
	case sPort:
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 65535 {
			return i18n.Errorf("%s: a port, from 1 to 65535", labelOf(f.Label))
		}
	}
	return nil
}

// --- Guards on the services ---

// serviceGuard checks a change of the enabled services: a refusal, which no confirmation lifts, or
// warnings for the summary.
func (s *Server) serviceGuard(l *i18n.Lang, sv *admin.Server, changes admin.Attrs, all []admin.Server, listErr error) (*problem, []string) {
	next, ok := changes[servicesAttr]
	if !ok {
		return nil, nil
	}
	var removed []string
	for _, x := range sv.Attrs.All(servicesAttr) {
		if !slices.Contains(next, x) {
			removed = append(removed, x)
		}
	}
	own, known := s.ownServer(*sv, all, listErr)
	elsewhere := func(service string) int {
		n := 0
		for _, x := range all {
			if x.ID != sv.ID && slices.Contains(x.Attrs.All(servicesAttr), service) {
				n++
			}
		}
		return n
	}
	var warnings []string
	for _, x := range removed {
		if own && slices.Contains(protectedServices, x) {
			why := l.Tf("The console depends on “%s” on this server: it refuses to disable it, even confirmed.", x)
			if !known {
				why = l.Tf("The console does not know which server it runs on (-zimbra-name): it refuses to disable “%s”, which it depends on, on any server.", x)
			}
			return &problem{why, ""}, nil
		}
		// The servers unread, the console does not know its own (ownServer): ldap was refused above.
		switch {
		case x == "ldap" && elsewhere(x) == 0:
			return &problem{l.T("This is the last server of the directory where “ldap” is enabled: the console refuses to disable it, nothing would work any more."), ""}, nil
		case (x == "mailbox" || x == "mta") && listErr != nil:
			warnings = append(warnings, l.Tf("The console could not read the other servers: it does not know whether this is the last one where “%s” is enabled.", x))
		case x == "mailbox" && elsewhere(x) == 0:
			warnings = append(warnings, l.T("This is the last server of the directory where “mailbox” is enabled: no mailbox will be served any more."))
		case x == "mta" && elsewhere(x) == 0:
			warnings = append(warnings, l.T("This is the last server of the directory where “mta” is enabled: no mail will be received or sent any more."))
		}
	}
	return nil, warnings
}

// --- Pages ---

type serverRow struct {
	admin.Server
	Point    pointView
	Services []string
}

type serversView struct {
	Servers []serverRow
	Known   bool // the console knows which server it talks to
}

func (s *Server) serversPage(w http.ResponseWriter, r *http.Request, se *session) {
	all, err := s.dir.Servers(r.Context())
	if err != nil {
		s.notFound(w, r, se, "serveurs", err)
		return
	}
	slices.SortFunc(all, func(a, b admin.Server) int { return strings.Compare(a.Name, b.Name) })
	v := serversView{}
	point := s.servicePoints(r.Context(), se, lang(r))
	for _, x := range all {
		_, v.Known = s.ownServer(x, all, nil)
		v.Servers = append(v.Servers, serverRow{Server: x, Point: point(x), Services: x.Attrs.All(servicesAttr)})
	}
	s.render(w, r, se, http.StatusOK, "serveurs", page{Section: "serveurs", Title: "Servers", Data: v})
}

type fieldView struct {
	serverField
	l        *i18n.Lang
	InConfig bool // a setting of the global configuration: nothing to inherit from
	Own      []string
	Eff      []string
	Global   []string
	Denied   bool
	Editable bool
	Input    string
}

func (f fieldView) Inherited() bool { return len(f.Own) == 0 && len(f.Eff) > 0 }

// Value is the value as the server runs with it, in words.
func (f fieldView) Value() string {
	return choiceLabel(f.serverField, strings.Join(f.Eff, f.joiner()))
}

func (f fieldView) GlobalValue() string {
	return choiceLabel(f.serverField, strings.Join(f.Global, f.joiner()))
}

func (f fieldView) joiner() string {
	if f.Kind.multiline() {
		return " · "
	}
	return ", "
}

// EffectHelp says how a change of the field takes effect: zmconfigd, or the restart Zimbra names.
func (f fieldView) EffectHelp() string {
	if f.Zmconfigd {
		return f.language().T(zmconfigdText)
	}
	if l := restartLabels[f.Restart]; l != "" {
		return f.language().Tf("Takes effect at the restart %s.", f.language().T(l))
	}
	return ""
}

// language is the language of the view; French until the templates speak the language of the request.
func (f fieldView) language() *i18n.Lang {
	if f.l == nil {
		return i18n.Choose("fr")
	}
	return f.l
}

func (f fieldView) Multiline() bool { return f.Kind.multiline() }
func (f fieldView) Select() bool    { return f.Kind == sBool || f.Kind == sEnum }
func (f fieldView) Number() bool    { return f.Kind == sInt || f.Kind == sPort }

func choiceLabel(f serverField, v string) string {
	for _, c := range f.Choices {
		if c[0] == v {
			return c[1]
		}
	}
	return v
}

type groupView struct {
	ID, Title string
	Help      string
	Fields    []fieldView // the administrator may write them
	Shown     []fieldView // shown only: ports, denied, or not his to set
	Champs    string
}

// groupCard is a group with where its form goes: the template groupe-carte, for a server and for
// the global configuration.
type groupCard struct {
	groupView
	Action, CSRF string
	L            *i18n.Lang // the language of the template set that draws the card
}

type serviceView struct {
	Name, Label string
	Enabled     bool
	Protected   bool
}

type serverView struct {
	Server        *admin.Server
	Own, Known    bool
	Point         pointView
	Groups        []groupView
	Services      []serviceView
	CanServices   bool
	Volumes       []admin.Volume
	VolumesError  *problem
	Fresh         int
	GlobalUnknown bool
}

func (s *Server) serverPage(w http.ResponseWriter, r *http.Request, se *session) {
	sv, err := s.dir.Server(r.Context(), r.PathValue("serveur"))
	if err != nil {
		s.notFound(w, r, se, "serveurs", err)
		return
	}
	s.renderServer(w, r, se, sv, http.StatusOK, nil, nil)
}

// renderServer shows a server; input, after a refusal, holds what the administrator typed.
func (s *Server) renderServer(w http.ResponseWriter, r *http.Request, se *session, sv *admin.Server, status int, pb *problem, input admin.Attrs) {
	ctx := r.Context()
	rg := s.rights(ctx, se, admin.TargetServer, sv.Name)
	all, listErr := s.dir.Servers(ctx)
	global, gErr := s.dir.GlobalConfig(ctx)
	if gErr != nil {
		global = &admin.Config{}
	}
	l := lang(r)
	v := serverView{Server: sv, Fresh: s.fresh(se), GlobalUnknown: gErr != nil}
	v.Own, v.Known = s.ownServer(*sv, all, listErr)
	v.Point = s.servicePoints(ctx, se, l)(*sv)
	view := func(f serverField, editable bool) fieldView {
		fv := fieldView{serverField: fieldIn(l, f), l: l, Own: sv.Attrs.All(f.Attr), Eff: sv.Effective.All(f.Attr), Global: global.Attrs.All(f.Attr),
			Denied: slices.Contains(sv.Denied, f.Attr)}
		if len(fv.Eff) == 0 {
			fv.Eff = fv.Own
		}
		fv.Editable = editable && !fv.Denied && rg.CanSet(f.Attr)
		shown := fv.Own
		if in, ok := input[f.Attr]; ok {
			shown = in
		}
		fv.Input = strings.Join(shown, "\n")
		return fv
	}
	for _, g := range serverGroups {
		gv := groupView{ID: g.ID, Title: l.T(g.Title)}
		var champs []string
		for _, f := range g.Fields {
			fv := view(f, true)
			if fv.Editable {
				champs = append(champs, f.Attr)
				gv.Fields = append(gv.Fields, fv)
			} else {
				gv.Shown = append(gv.Shown, fv)
			}
		}
		for _, f := range g.Shown {
			gv.Shown = append(gv.Shown, view(f, false))
		}
		gv.Champs = strings.Join(champs, " ")
		v.Groups = append(v.Groups, gv)
	}
	enabled := sv.Attrs.All(servicesAttr)
	if in, ok := input[servicesAttr]; ok {
		enabled = in
	}
	for _, x := range sv.Attrs.All("zimbraServiceInstalled") {
		v.Services = append(v.Services, serviceView{Name: x, Label: l.T(serviceLabels[x]), Enabled: slices.Contains(enabled, x),
			Protected: v.Own && slices.Contains(protectedServices, x) && slices.Contains(sv.Attrs.All(servicesAttr), x)})
	}
	v.CanServices = rg.CanSet(servicesAttr) && !slices.Contains(sv.Denied, servicesAttr)
	vols, err := s.dir.Volumes(ctx, sv.ID)
	if err != nil {
		var ok bool
		if v.VolumesError, ok = s.part(w, r, se, err); !ok {
			return
		}
	}
	v.Volumes = vols
	s.render(w, r, se, status, "serveur", page{Section: "serveurs", Title: sv.Name, Problem: pb, Data: v})
}

// --- Changing a server ---

type changeView struct {
	Label, Before, After string
	Added, Removed       []string
	Networks, Services   bool
}

type serverRecapView struct {
	Where    string // what is changed: a server, or the global configuration
	Fil      [2]string
	Rows     int // changes shown in the table: all but the services, said apart
	Changes  []changeView
	Warnings []string
	Effect   string // when the changes take effect: effectOf
	Fields   [][2]string
	Back     string
	Action   string // where the form goes, when it is not Back
	Fresh    int
}

// serverFields: the fields the summary and the confirmation carry, as the request holds them.
func serverFields(r *http.Request, sv *admin.Server) []string {
	names := []string{"champs", "certain"}
	for _, attr := range strings.Fields(r.PostFormValue("champs")) {
		if _, ok := fieldOf(attr); ok && attr != servicesAttr && !slices.Contains(names, attr) {
			names = append(names, attr)
		}
	}
	for _, x := range sv.Attrs.All("zimbraServiceInstalled") {
		names = append(names, "service-"+x)
	}
	return names
}

func (s *Server) modifyServer(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	sv, err := s.dir.Server(ctx, r.PathValue("serveur"))
	if err != nil {
		s.notFound(w, r, se, "serveurs", err)
		return
	}
	back := s.prefix + "/serveurs/" + url.PathEscape(sv.Name)
	next, names, err := serverForm(r, sv, s.rights(ctx, se, admin.TargetServer, sv.Name))
	if err != nil {
		s.renderServer(w, r, se, sv, http.StatusBadRequest, &problem{i18n.In(lang(r), err), ""}, typedServer(r, sv))
		return
	}
	changes := admin.Changes(sv.Attrs, next, names...)
	if len(changes) == 0 {
		s.done(w, r, se, "Nothing to save.", back)
		return
	}
	all, listErr := s.dir.Servers(ctx)
	refusal, warnings := s.serviceGuard(lang(r), sv, changes, all, listErr)
	if refusal != nil {
		s.renderServer(w, r, se, sv, http.StatusConflict, refusal, next)
		return
	}
	sensitive, rows := false, 0
	var changed []serverField
	var recap []changeView
	for _, attr := range slices.Sorted(maps.Keys(changes)) {
		f, _ := fieldOf(attr)
		sensitive = sensitive || f.Sensitive
		changed = append(changed, f)
		c, err := s.describeChange(r, sv, f, next[attr])
		if err != nil {
			s.renderServer(w, r, se, sv, http.StatusConflict, &problem{i18n.In(lang(r), err), ""}, next)
			return
		}
		recap = append(recap, c)
		if !c.Services {
			rows++
		}
	}
	if sensitive {
		if r.PostFormValue("certain") == "" {
			var fields [][2]string
			for _, n := range serverFields(r, sv) {
				if v := r.PostFormValue(n); v != "" && n != "certain" {
					fields = append(fields, [2]string{n, v})
				}
			}
			s.render(w, r, se, http.StatusOK, "serveur-recap", page{Section: "serveurs", Title: "Check the changes", Data: serverRecapView{
				Where: sv.Name, Fil: [2]string{lang(r).T("Servers"), s.prefix + "/serveurs"}, Rows: rows, Changes: recap, Warnings: warnings, Effect: effectOf(lang(r), changed), Fields: fields, Back: back, Fresh: s.fresh(se)}})
			return
		}
		summary := lang(r).Tf("Change %s: %s.", sv.Name, strings.Join(changeLabels(recap), ", "))
		if !s.secondConfirmation(w, r, se, confirmable{Section: "serveurs", Back: back, Fields: serverFields(r, sv)}, summary) {
			return
		}
	}
	act, err := s.begin(r, se, "server.modify", []string{"ModifyServer"}, &Target{Type: "server", ID: sv.ID, Name: sv.Name},
		before(sv.Attrs, changes))
	if err != nil {
		s.auditDown(w, r, se, "serveurs", err)
		return
	}
	nsv, err := s.dir.ModifyServer(ctx, sv.ID, changes)
	act.End(err, after(nsv, changes))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderServer(w, r, se, sv, status, pb, next)
		}
		return
	}
	msg := lang(r).Tf("Server %s saved.", sv.Name)
	if e := effectOf(lang(r), changed); e != "" {
		msg += " " + e
	}
	s.done(w, r, se, msg, back)
}

// wordsOf writes values as the summary says them.
func wordsOf(f serverField) func([]string) string {
	return func(v []string) string {
		if f.Kind.multiline() {
			return strings.Join(v, " · ")
		}
		return choiceLabel(f, strings.Join(v, ", "))
	}
}

func changeLabels(c []changeView) []string {
	out := make([]string, 0, len(c))
	for _, x := range c {
		out = append(out, strings.ToLower(x.Label[:1])+x.Label[1:])
	}
	return out
}

// describeChange says a change in words, for the summary. For the trusted networks, it says what is
// added and removed, against the value the server runs with now: going back to the global value
// needs that value, and without it the console does not go on.
func (s *Server) describeChange(r *http.Request, sv *admin.Server, f serverField, next []string) (changeView, error) {
	f = fieldIn(lang(r), f)
	words := wordsOf(f)
	c := changeView{Label: f.Label, Before: words(sv.Attrs.All(f.Attr)), After: words(next)}
	if len(sv.Attrs.All(f.Attr)) == 0 && f.Inherits {
		c.Before = lang(r).Tf("global value: %s", words(sv.Effective.All(f.Attr)))
	}
	if len(next) == 0 {
		c.After = lang(r).T("not set")
		if f.Inherits {
			c.After = lang(r).T("the global value")
		}
	}
	if f.Attr == servicesAttr {
		c.Before, c.After, c.Services = words(sv.Attrs.All(f.Attr)), words(next), true
		for _, x := range next {
			if !slices.Contains(sv.Attrs.All(f.Attr), x) {
				c.Added = append(c.Added, x)
			}
		}
		for _, x := range sv.Attrs.All(f.Attr) {
			if !slices.Contains(next, x) {
				c.Removed = append(c.Removed, x)
			}
		}
	}
	if f.Kind != sNetworks {
		return c, nil
	}
	c.Networks = true
	target := next
	if len(next) == 0 {
		g, err := s.dir.GlobalConfig(r.Context())
		if err != nil || len(g.Attrs.All(f.Attr)) == 0 {
			return c, i18n.Errorf("The console cannot read the global value of %s to show what changes: give the value wanted on this server.", f.Attr)
		}
		target = g.Attrs.All(f.Attr)
		c.After = lang(r).Tf("the global value: %s", words(target))
	}
	cur := sv.Effective.All(f.Attr)
	if len(cur) == 0 {
		cur = sv.Attrs.All(f.Attr)
	}
	c.Added, c.Removed = networkDiff(cur, target, checkNetwork)
	return c, nil
}

// hostLabel: one label of a host name, letters, digits and hyphens, not at its ends.
var hostLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// checkHost checks a host the MTA or mailboxd will connect to: a DNS name or an address, with a port
// when withPort allows it (host:port, or [host]:port, the form by which Postfix skips the MX).
func checkHost(v string, withPort bool) error {
	if _, err := netip.ParseAddr(v); err == nil {
		return nil // an address alone, IPv6 included
	}
	host, port := v, ""
	if strings.HasPrefix(v, "[") {
		end := strings.Index(v, "]")
		if end < 0 {
			return i18n.Errorf("\"%s\": bracket not closed", v)
		}
		host, port = v[1:end], strings.TrimPrefix(v[end+1:], ":")
		if v[end+1:] != "" && !strings.HasPrefix(v[end+1:], ":") {
			return i18n.Errorf("\"%s\": after the bracket, only a colon and a port", v)
		}
	} else if i := strings.LastIndex(v, ":"); i >= 0 {
		host, port = v[:i], v[i+1:]
	}
	if port != "" || strings.HasSuffix(v, ":") {
		if !withPort {
			return i18n.Errorf("\"%s\": a host name, without a port", v)
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return i18n.Errorf("\"%s\": a port, from 1 to 65535", v)
		}
	}
	if host == "" || len(host) > maxHost {
		return i18n.Errorf("\"%s\": a host name or an address", v)
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	for _, l := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if !hostLabel.MatchString(l) {
			return i18n.Errorf("\"%s\": a host name or an address", v)
		}
	}
	return nil
}

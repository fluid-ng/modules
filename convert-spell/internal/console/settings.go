// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The global settings (docs/admin/conception.md, § 4, slice 3): the global configuration, grouped as
// Classic groups it (general, attachments, MTA, IMAP, POP, antispam and antivirus), with two groups
// for what touches security (TLS, trusted addresses and limits, second factor). Only the attributes
// of settingsGroups are written; the global configuration has nothing above it, so most cannot be
// emptied. Security settings go through a summary, then the second confirmation; the summary says
// what weakens the system, and which servers set their own value and are not changed. The second
// factor's algorithm, code length, window and encoding are shown, not written: changing them would
// break every enrolled authenticator, the administrators' included.

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// required makes the servers' fields those of the global configuration: nothing to inherit, and a
// value needed, but for the relays, which may be none.
func required(fs []serverField) []serverField {
	out := slices.Clone(fs)
	for i := range out {
		out[i].Inherits = false
		out[i].Required = out[i].Attr != "zimbraMtaRelayHost" && out[i].Attr != "zimbraMtaFallbackRelayHost"
	}
	return out
}

// settingsGroups: what the console writes in the global configuration. The MTA, IMAP and POP groups
// are the servers' (serverGroups), each required here.
var settingsGroups = []serverGroup{
	{ID: "general", Title: i18n.Mark("General"), Fields: []serverField{
		{Attr: "zimbraDefaultDomainName", Label: i18n.Mark("Default domain"), Kind: sText, Restart: "mailbox"},
		{Attr: "zimbraFileUploadMaxSize", Label: i18n.Mark("Maximum size of an uploaded file (bytes)"), Kind: sInt, Required: true},
		{Attr: "zimbraGalMaxResults", Label: i18n.Mark("GAL results, at most"), Kind: sInt, Required: true},
		{Attr: "zimbraMailPurgeSleepInterval", Label: i18n.Mark("Pause between two purges of the mailboxes"), Kind: sDuration, Required: true},
		{Attr: "zimbraScheduledTaskNumThreads", Label: i18n.Mark("Threads of the scheduled tasks"), Kind: sInt, Required: true, Restart: "mailbox"},
	}},
	{ID: "pieces", Title: i18n.Mark("Attachments"), Fields: []serverField{
		{Attr: "zimbraMtaBlockedExtension", Label: i18n.Mark("Refused extensions"), Help: i18n.Mark("One per line, without the dot."), Kind: sLines, Restart: "antispam", Zmconfigd: true},
		{Attr: "zimbraMtaBlockedExtensionWarnRecipient", Label: i18n.Mark("Warn the recipient of a refused attachment"), Kind: sBool, Choices: yesNo,
			Required: true, Restart: "mta", Zmconfigd: true},
		{Attr: "zimbraMtaMaxMessageSize", Label: i18n.Mark("Maximum size of a message (bytes)"), Kind: sInt, Required: true, Restart: "mta", Zmconfigd: true},
	}},
	{ID: "mta", Title: "MTA", Fields: append(required(serverGroups[1].Fields), serverField{Attr: "zimbraMtaTlsSecurityLevel",
		Label: i18n.Mark("TLS offered to remote servers"), Kind: sEnum, Choices: [][2]string{{"may", i18n.Mark("if possible")}, {"none", i18n.Mark("never")}},
		Required: true, Sensitive: true, Restart: "mta", Zmconfigd: true})},
	{ID: "imap", Title: "IMAP", Fields: required(serverGroups[2].Fields)},
	{ID: "pop", Title: "POP", Fields: required(serverGroups[3].Fields)},
	{ID: "antispam", Title: i18n.Mark("Antispam and antivirus"), Fields: []serverField{
		{Attr: "zimbraSpamKillPercent", Label: i18n.Mark("Refused above (%)"), Kind: sInt, Required: true, Restart: "antispam", Zmconfigd: true},
		{Attr: "zimbraSpamTagPercent", Label: i18n.Mark("Marked as spam above (%)"), Kind: sInt, Required: true, Restart: "antispam", Zmconfigd: true},
		{Attr: "zimbraSpamSubjectTag", Label: i18n.Mark("Prefix of the subject of a spam"), Kind: sText, Restart: "antispam", Zmconfigd: true},
		{Attr: "zimbraVirusDefinitionsUpdateFrequency", Label: i18n.Mark("Update of the signatures"), Kind: sDuration, Required: true, Restart: "mta", Zmconfigd: true},
		{Attr: "zimbraVirusBlockEncryptedArchive", Label: i18n.Mark("Refuse encrypted archives"), Kind: sBool, Choices: yesNo, Required: true, Restart: "mta", Zmconfigd: true},
		{Attr: "zimbraVirusWarnRecipient", Label: i18n.Mark("Warn the recipient of a virus"), Kind: sBool, Choices: yesNo, Required: true, Restart: "antispam", Zmconfigd: true},
	}},
	{ID: "tls", Title: "TLS", Fields: []serverField{
		{Attr: "zimbraReverseProxySSLProtocols", Label: i18n.Mark("TLS versions of the proxy"), Help: i18n.Mark("One per line: TLSv1.2, TLSv1.3."),
			Kind: sProtocols, Required: true, Sensitive: true, Restart: "nginxproxy", Zmconfigd: true},
		{Attr: "zimbraReverseProxySSLCiphers", Label: i18n.Mark("Proxy cipher suites (OpenSSL syntax)"), Kind: sText, Required: true, Sensitive: true, Restart: "nginxproxy", Zmconfigd: true},
		{Attr: "zimbraReverseProxyMailMode", Label: i18n.Mark("The proxy serves the webmail over"), Kind: sEnum,
			Choices:  [][2]string{{"https", "https"}, {"redirect", i18n.Mark("https, http redirected")}, {"both", i18n.Mark("http and https")}, {"mixed", i18n.Mark("mixed")}, {"http", "http"}},
			Required: true, Sensitive: true, Restart: "nginxproxy", Zmconfigd: true},
		{Attr: "zimbraReverseProxySSLToUpstreamEnabled", Label: i18n.Mark("The proxy talks to mailboxd over TLS"), Kind: sBool, Choices: yesNo,
			Required: true, Sensitive: true, Restart: "nginxproxy"},
		{Attr: "zimbraReverseProxyStrictServerNameEnabled", Label: i18n.Mark("The proxy refuses unknown host names"), Kind: sBool, Choices: yesNo,
			Required: true, Sensitive: true, Restart: "nginxproxy"},
		{Attr: "zimbraMailboxdSSLProtocols", Label: i18n.Mark("TLS versions of mailboxd"), Help: i18n.Mark("One per line."),
			Kind: sProtocols, Required: true, Sensitive: true, Restart: "mailbox"},
		{Attr: "zimbraSSLExcludeCipherSuites", Label: i18n.Mark("Cipher suites excluded by mailboxd"), Help: i18n.Mark("One per line."), Kind: sLines, Sensitive: true, Restart: "mailbox"},
		{Attr: "zimbraMtaSmtpdTlsProtocols", Label: i18n.Mark("TLS versions of the MTA (Postfix syntax)"), Kind: sText, Required: true, Sensitive: true, Restart: "mta", Zmconfigd: true},
		{Attr: "zimbraMtaSmtpdTlsCiphers", Label: i18n.Mark("Cipher suites of the MTA"), Kind: sEnum,
			Choices: [][2]string{{"high", i18n.Mark("strong")}, {"medium", i18n.Mark("medium")}, {"low", i18n.Mark("weak")}, {"export", i18n.Mark("export")}}, Required: true, Sensitive: true, Restart: "mta", Zmconfigd: true},
	}, Shown: []serverField{
		{Attr: "zimbraReverseProxyAdminEnabled", Label: i18n.Mark("Console on port 9071"), Choices: yesNo,
			Help: i18n.Mark("The console goes through it: it does not write it.")},
		{Attr: "zimbraMailMode", Label: i18n.Mark("Web mode of mailboxd"),
			Help: i18n.Mark("Changing it cuts the webmail and the console while mailboxd restarts: to be done by hand, knowingly.")},
	}},
	{ID: "acces", Title: i18n.Mark("Trusted addresses and limits"), Fields: []serverField{
		{Attr: "zimbraMailTrustedIP", Label: i18n.Mark("Trusted addresses"),
			Help: i18n.Mark("mailboxd believes them about the client's address (X-Forwarded-For): proxies, never a network of workstations. One per line, address or network; no wider than /8 in IPv4, /32 in IPv6."),
			Kind: sTrusted, Sensitive: true, Restart: "mailbox"},
		{Attr: "zimbraHttpThrottleSafeIPs", Label: i18n.Mark("Addresses exempt from the denial-of-service filter"), Help: i18n.Mark("One per line, address or network."),
			Kind: sTrusted, Sensitive: true, Restart: "mailbox"},
		{Attr: "zimbraHttpDosFilterMaxRequestsPerSec", Label: i18n.Mark("Requests per second and per address, at most"), Kind: sInt, Required: true,
			Sensitive: true, Restart: "mailbox"},
		{Attr: "zimbraReverseProxyIPLoginLimit", Label: i18n.Mark("Connections per address, at most (0: no limit)"), Kind: sInt, Required: true, Sensitive: true},
		{Attr: "zimbraReverseProxyIPLoginLimitTime", Label: i18n.Mark("… over (seconds)"), Kind: sInt, Required: true, Sensitive: true},
		{Attr: "zimbraReverseProxyUserLoginLimit", Label: i18n.Mark("Connections per account, at most (0: no limit)"), Kind: sInt, Required: true,
			Sensitive: true, Restart: "nginxproxy", Zmconfigd: true},
		{Attr: "zimbraReverseProxyUserLoginLimitTime", Label: i18n.Mark("… over (seconds)"), Kind: sInt, Required: true, Sensitive: true, Restart: "nginxproxy", Zmconfigd: true},
	}},
	{ID: "2fa", Title: i18n.Mark("Two-factor authentication"),
		Help: i18n.Mark("The algorithm, the length of the code, the window and the encoding are read here without being written: changing them would make wrong the codes of all the applications already enrolled, the administrators' included."),
		Fields: []serverField{
			{Attr: "zimbraTwoFactorTimeWindowOffset", Label: i18n.Mark("Tolerance, in windows on either side"), Kind: sInt, Required: true, Sensitive: true},
			{Attr: "zimbraTwoFactorAuthSecretLength", Label: i18n.Mark("Length of the secret (future enrolments)"), Kind: sInt, Required: true, Sensitive: true},
			{Attr: "zimbraTwoFactorScratchCodeLength", Label: i18n.Mark("Length of the backup codes (future ones)"), Kind: sInt, Required: true, Sensitive: true},
		}, Shown: []serverField{
			{Attr: "zimbraTwoFactorAuthHashAlgorithm", Label: i18n.Mark("Algorithm")}, {Attr: "zimbraTwoFactorCodeLength", Label: i18n.Mark("Length of the code")},
			{Attr: "zimbraTwoFactorTimeWindowLength", Label: i18n.Mark("Window")}, {Attr: "zimbraTwoFactorAuthSecretEncoding", Label: i18n.Mark("Encoding of the secret")},
		}},
}

func settingOf(attr string) (serverField, bool) {
	for _, g := range settingsGroups {
		for _, f := range g.Fields {
			if f.Attr == attr {
				return f, true
			}
		}
	}
	return serverField{}, false
}

// weakening says, for the summary, what a change of the global configuration weakens.
func weakening(l *i18n.Lang, changes admin.Attrs) []string {
	var out []string
	say := func(attr, value, what string) {
		if v, ok := changes[attr]; ok && slices.Contains(v, value) {
			out = append(out, what)
		}
	}
	for _, attr := range []string{"zimbraReverseProxySSLProtocols", "zimbraMailboxdSSLProtocols"} {
		if v, ok := changes[attr]; ok && (slices.Contains(v, "TLSv1") || slices.Contains(v, "TLSv1.1")) {
			f, _ := settingOf(attr)
			out = append(out, l.Tf("%s: TLSv1 and TLSv1.1 are obsolete, browsers refuse them.", l.T(f.Label)))
		}
	}
	say("zimbraImapCleartextLoginEnabled", "TRUE", l.T("IMAP will accept passwords in clear, without TLS."))
	say("zimbraPop3CleartextLoginEnabled", "TRUE", l.T("POP will accept passwords in clear, without TLS."))
	say("zimbraMtaTlsAuthOnly", "FALSE", l.T("The MTA will accept authentication without TLS: passwords in clear."))
	say("zimbraReverseProxySSLToUpstreamEnabled", "FALSE", l.T("Between the proxy and mailboxd, everything will go in clear."))
	say("zimbraMtaTlsSecurityLevel", "none", l.T("The MTA will no longer use TLS with remote servers."))
	say("zimbraReverseProxyMailMode", "http", l.T("The webmail will only be served over http: passwords in clear."))
	say("zimbraMtaSmtpdTlsCiphers", "export", l.T("“export” cipher suites: breakable."))
	say("zimbraMtaSmtpdTlsCiphers", "low", l.T("Weak cipher suites."))
	return out
}

type settingsView struct {
	Groups []groupView
	Fresh  int
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderSettings(w, r, se, http.StatusOK, nil, nil)
}

func (s *Server) renderSettings(w http.ResponseWriter, r *http.Request, se *session, status int, pb *problem, input admin.Attrs) {
	ctx := r.Context()
	l := lang(r)
	cfg, err := s.dir.GlobalConfig(ctx)
	if err != nil {
		s.notFound(w, r, se, "reglages", err)
		return
	}
	rg := s.rights(ctx, se, admin.TargetGlobal, "")
	v := settingsView{Fresh: s.fresh(se)}
	view := func(f serverField, editable bool) fieldView {
		fv := fieldView{serverField: fieldIn(l, f), l: l, InConfig: true, Own: cfg.Attrs.All(f.Attr), Denied: slices.Contains(cfg.Denied, f.Attr)}
		fv.Eff = fv.Own
		fv.Editable = editable && !fv.Denied && rg.CanSet(f.Attr)
		shown := fv.Own
		if in, ok := input[f.Attr]; ok {
			shown = in
		}
		fv.Input = strings.Join(shown, "\n")
		return fv
	}
	for _, g := range settingsGroups {
		gv := groupView{ID: g.ID, Title: l.T(g.Title), Help: l.T(g.Help)}
		var champs []string
		for _, f := range g.Fields {
			if fv := view(f, true); fv.Editable {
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
	s.render(w, r, se, status, "reglages", page{Section: "reglages", Title: "Global settings", Problem: pb, Data: v})
}

// settingsFields: the fields the summary and the confirmation carry.
func settingsFields(r *http.Request) []string {
	names := []string{"champs", "certain"}
	for _, attr := range strings.Fields(r.PostFormValue("champs")) {
		if _, ok := settingOf(attr); ok && !slices.Contains(names, attr) {
			names = append(names, attr)
		}
	}
	return names
}

func (s *Server) modifySettings(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	cfg, err := s.dir.GlobalConfig(ctx)
	if err != nil {
		s.notFound(w, r, se, "reglages", err)
		return
	}
	back := s.prefix + "/reglages"
	none := func(string) ([]string, bool) { return nil, false }
	next, names, err := readFields(r, settingOf, cfg.Denied, s.rights(ctx, se, admin.TargetGlobal, ""), none)
	if err != nil {
		s.renderSettings(w, r, se, http.StatusBadRequest, &problem{i18n.In(lang(r), err), ""}, typedFields(r, settingOf, none))
		return
	}
	changes := admin.Changes(cfg.Attrs, next, names...)
	if len(changes) == 0 {
		s.done(w, r, se, lang(r).T("Nothing to save."), back)
		return
	}
	sensitive, rows := false, 0
	var warnings []string
	var changed []serverField
	var recap []changeView
	// The servers that set their own value keep it: the summary names them.
	servers, _ := s.dir.Servers(ctx)
	for _, attr := range slices.Sorted(maps.Keys(changes)) {
		f, _ := settingOf(attr)
		sensitive = sensitive || f.Sensitive
		changed = append(changed, f)
		f = fieldIn(lang(r), f)
		words := wordsOf(f)
		c := changeView{Label: f.Label, Before: words(cfg.Attrs.All(attr)), After: words(next[attr])}
		if len(next[attr]) == 0 {
			c.After = lang(r).T("not set")
		}
		if f.Kind == sNetworks || f.Kind == sTrusted {
			check := checkNetwork
			if f.Kind == sTrusted {
				check = checkTrusted
			}
			c.Networks = true
			c.Added, c.Removed = networkDiff(cfg.Attrs.All(attr), next[attr], check)
		}
		recap, rows = append(recap, c), rows+1
		var own []string
		for _, x := range servers {
			if len(x.Attrs.All(attr)) > 0 {
				own = append(own, x.Name)
			}
		}
		if len(own) > 0 {
			warnings = append(warnings, lang(r).Tf("%s has its own value for “%s”: this change does not reach it.", strings.Join(own, ", "), f.Label))
		}
	}
	warnings = append(weakening(lang(r), changes), warnings...)
	if sensitive {
		if r.PostFormValue("certain") == "" {
			var fields [][2]string
			for _, n := range settingsFields(r) {
				if v := r.PostFormValue(n); v != "" && n != "certain" {
					fields = append(fields, [2]string{n, v})
				}
			}
			s.render(w, r, se, http.StatusOK, "serveur-recap", page{Section: "reglages", Title: "Check the changes", Data: serverRecapView{
				Where: lang(r).T("the global configuration"), Fil: [2]string{lang(r).T("Global settings"), back}, Rows: rows, Changes: recap,
				Warnings: warnings, Effect: effectOf(lang(r), changed), Fields: fields, Back: back, Fresh: s.fresh(se)}})
			return
		}
		summary := lang(r).Tf("Change the global configuration: %s.", strings.Join(changeLabels(recap), ", "))
		if !s.secondConfirmation(w, r, se, confirmable{Section: "reglages", Back: back, Fields: settingsFields(r)}, summary) {
			return
		}
	}
	act, err := s.begin(r, se, "settings.modify", []string{"ModifyConfig"}, &Target{Type: "config", Name: "global"}, before(cfg.Attrs, changes))
	if err != nil {
		s.auditDown(w, r, se, "reglages", err)
		return
	}
	ncfg, err := s.dir.ModifyConfig(ctx, changes)
	act.End(err, after(ncfg, changes))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderSettings(w, r, se, status, pb, next)
		}
		return
	}
	msg := lang(r).T("Global configuration saved.")
	if e := effectOf(lang(r), changed); e != "" {
		msg += " " + e
	}
	s.done(w, r, se, msg, back)
}

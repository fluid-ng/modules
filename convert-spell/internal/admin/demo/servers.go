// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// Host is the server the demo console talks to, as -zimbra-nom names it in production.
const Host = demoServer

// archiveServer: a second mailbox server, without MTA nor LDAP, so that the console's guards on
// the services show both ways.
const archiveServer = "archive.exemple.test"

// defaultConfig: the global configuration as a fresh install writes it, the values the servers
// inherit when they do not set them (serverInherited) among it. Each directory has its copy.
var defaultConfig = admin.Attrs{
	"zimbraDefaultDomainName": {"exemple.test"}, "zimbraFileUploadMaxSize": {"10485760"}, "zimbraGalMaxResults": {"100"},
	"zimbraMailPurgeSleepInterval": {"1m"}, "zimbraScheduledTaskNumThreads": {"20"},
	"zimbraMtaBlockedExtension": {"bat", "cmd", "com", "exe", "js", "scr", "vbs"}, "zimbraMtaBlockedExtensionWarnRecipient": {"TRUE"},
	"zimbraMtaMaxMessageSize": {"10240000"}, "zimbraMtaTlsSecurityLevel": {"may"},
	"zimbraSpamKillPercent": {"75"}, "zimbraSpamTagPercent": {"33"}, "zimbraVirusDefinitionsUpdateFrequency": {"2h"},
	"zimbraVirusBlockEncryptedArchive": {"TRUE"}, "zimbraVirusWarnRecipient": {"TRUE"},
	"zimbraReverseProxySSLProtocols": {"TLSv1.2", "TLSv1.3"},
	"zimbraReverseProxySSLCiphers":   {"ECDHE-ECDSA-AES256-GCM-SHA384:ECDHE-RSA-AES256-GCM-SHA384:ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-RSA-AES128-GCM-SHA256"},
	"zimbraMailboxdSSLProtocols":     {"TLSv1.2", "TLSv1.3"}, "zimbraSSLExcludeCipherSuites": {"SSL_RSA_WITH_RC4_128_MD5", "SSL_RSA_WITH_DES_CBC_SHA"},
	"zimbraReverseProxySSLToUpstreamEnabled": {"TRUE"}, "zimbraReverseProxyMailMode": {"https"},
	"zimbraReverseProxyStrictServerNameEnabled": {"FALSE"}, "zimbraMtaSmtpdTlsProtocols": {"!SSLv2, !SSLv3, !TLSv1, !TLSv1.1"},
	"zimbraMtaSmtpdTlsCiphers": {"medium"}, "zimbraReverseProxyAdminEnabled": {"TRUE"},
	"zimbraMailTrustedIP": {"127.0.0.1", "::1"}, "zimbraHttpDosFilterMaxRequestsPerSec": {"30"},
	"zimbraReverseProxyIPLoginLimit": {"0"}, "zimbraReverseProxyIPLoginLimitTime": {"3600"},
	"zimbraReverseProxyUserLoginLimit": {"0"}, "zimbraReverseProxyUserLoginLimitTime": {"3600"},
	"zimbraTwoFactorAuthHashAlgorithm": {"SHA1"}, "zimbraTwoFactorCodeLength": {"6"}, "zimbraTwoFactorTimeWindowLength": {"30s"},
	"zimbraTwoFactorTimeWindowOffset": {"1"}, "zimbraTwoFactorAuthSecretLength": {"16"}, "zimbraTwoFactorScratchCodeLength": {"8"},
	"zimbraTwoFactorAuthSecretEncoding": {"BASE32"},
	"zimbraMtaMyNetworks":               {"127.0.0.0/8 [::1]/128"}, "zimbraMtaSaslAuthEnable": {"yes"}, "zimbraMtaTlsAuthOnly": {"TRUE"},
	"zimbraSmtpHostname": {"localhost"}, "zimbraSmtpPort": {"25"}, "zimbraSmtpTimeout": {"60"},
	"zimbraMtaSmtpDnsSupportLevel": {"enabled"},
	"zimbraImapServerEnabled":      {"TRUE"}, "zimbraImapSSLServerEnabled": {"TRUE"}, "zimbraImapCleartextLoginEnabled": {"FALSE"},
	"zimbraImapNumThreads": {"200"}, "zimbraImapBindPort": {"143"}, "zimbraImapSSLBindPort": {"993"},
	"zimbraImapProxyBindPort": {"143"}, "zimbraImapSSLProxyBindPort": {"993"},
	"zimbraPop3ServerEnabled": {"TRUE"}, "zimbraPop3SSLServerEnabled": {"TRUE"}, "zimbraPop3CleartextLoginEnabled": {"FALSE"},
	"zimbraPop3NumThreads": {"100"}, "zimbraPop3BindPort": {"110"}, "zimbraPop3SSLBindPort": {"995"},
	"zimbraPop3ProxyBindPort": {"110"}, "zimbraPop3SSLProxyBindPort": {"995"},
	"zimbraMailMode": {"https"}, "zimbraReverseProxyLookupTarget": {"FALSE"},
	// The milter, which applies sendToDistList: off, as Zimbra installs it.
	"zimbraMilterServerEnabled": {"FALSE"},
}

// serverTypes: how the demo checks a value, as AttributeManager would, for the attributes the
// console writes. The others are taken as they come.
var serverTypes = map[string]string{
	"zimbraMtaSaslAuthEnable": "enum:yes,no", "zimbraMtaTlsAuthOnly": "boolean", "zimbraSmtpPort": "port",
	"zimbraSmtpTimeout": "integer", "zimbraMtaSmtpDnsSupportLevel": "enum:disabled,enabled,dnssec",
	"zimbraImapServerEnabled": "boolean", "zimbraImapSSLServerEnabled": "boolean", "zimbraImapCleartextLoginEnabled": "boolean",
	"zimbraImapNumThreads": "integer", "zimbraPop3ServerEnabled": "boolean", "zimbraPop3SSLServerEnabled": "boolean",
	"zimbraPop3CleartextLoginEnabled": "boolean", "zimbraPop3NumThreads": "integer",
	"zimbraFileUploadMaxSize": "integer", "zimbraGalMaxResults": "integer", "zimbraScheduledTaskNumThreads": "integer",
	"zimbraMtaBlockedExtensionWarnRecipient": "boolean", "zimbraMtaMaxMessageSize": "integer", "zimbraMtaTlsSecurityLevel": "enum:may,none",
	"zimbraSpamKillPercent": "integer", "zimbraSpamTagPercent": "integer", "zimbraVirusBlockEncryptedArchive": "boolean",
	"zimbraVirusWarnRecipient": "boolean", "zimbraReverseProxySSLToUpstreamEnabled": "boolean",
	"zimbraReverseProxyMailMode": "enum:http,https,both,mixed,redirect", "zimbraReverseProxyStrictServerNameEnabled": "boolean",
	"zimbraMtaSmtpdTlsCiphers": "enum:export,low,medium,high,null", "zimbraHttpDosFilterMaxRequestsPerSec": "integer",
	"zimbraReverseProxyIPLoginLimit": "integer", "zimbraReverseProxyIPLoginLimitTime": "integer",
	"zimbraReverseProxyUserLoginLimit": "integer", "zimbraReverseProxyUserLoginLimitTime": "integer",
	"zimbraTwoFactorTimeWindowOffset": "integer", "zimbraTwoFactorAuthSecretLength": "integer", "zimbraTwoFactorScratchCodeLength": "integer",
}

func (d *Directory) seedServers() {
	d.config = defaultConfig.Clone()
	all := []string{"amavis", "antispam", "antivirus", "ldap", "logger", "mailbox", "memcached", "mta", "opendkim",
		"proxy", "snmp", "spell", "stats", "zmconfigd"}
	d.servers = []*admin.Server{
		{ID: "5e7e0000-0000-4000-8000-000000000001", Name: demoServer, Attrs: admin.Attrs{
			"description": {"Serveur principal"}, "zimbraServiceHostname": {demoServer},
			"zimbraServiceInstalled": slices.Clone(all), "zimbraServiceEnabled": slices.Clone(all),
			"zimbraMtaMyNetworks": {"127.0.0.0/8 [::1]/128 10.20.0.0/24"}, "zimbraSmtpHostname": {demoServer},
			"zimbraImapBindPort": {"7143"}, "zimbraImapSSLBindPort": {"7993"}, "zimbraPop3BindPort": {"7110"},
			"zimbraPop3SSLBindPort": {"7995"}, "zimbraReverseProxyLookupTarget": {"TRUE"},
			"zimbraLmtpAdvertisedName": {demoServer},
			// Over the global https: port 80 redirects, and Let's Encrypt validates by HTTP-01.
			"zimbraReverseProxyMailMode": {"redirect"}}},
		{ID: "5e7e0000-0000-4000-8000-000000000002", Name: archiveServer, Attrs: admin.Attrs{
			"description": {"Boîtes archivées"}, "zimbraServiceHostname": {archiveServer},
			"zimbraServiceInstalled":          {"mailbox", "memcached", "snmp", "stats", "zmconfigd"},
			"zimbraServiceEnabled":            {"mailbox", "memcached", "snmp", "stats", "zmconfigd"},
			"zimbraImapCleartextLoginEnabled": {"TRUE"}, "zimbraLmtpAdvertisedName": {archiveServer}}},
	}
}

func (d *Directory) serverBy(key string, byID bool) *admin.Server {
	for _, s := range d.servers {
		if (byID && s.ID == key) || (!byID && strings.EqualFold(s.Name, key)) {
			return s
		}
	}
	return nil
}

// effective applies the global configuration, as applyConfig does.
func (d *Directory) effective(own admin.Attrs) admin.Attrs {
	out := own.Clone()
	for n, v := range d.config {
		if len(out[n]) == 0 {
			out[n] = slices.Clone(v)
		}
	}
	return out
}

// shown is a server as an administrator reads it: a delegated one reads no attribute of it (pd).
func (d *Directory) shown(me *admin.Account, s *admin.Server) *admin.Server {
	out := &admin.Server{ID: s.ID, Name: s.Name, Attrs: s.Attrs.Clone(), Effective: d.effective(s.Attrs)}
	if !global(me) {
		for n := range out.Effective {
			out.Denied = append(out.Denied, n)
		}
		slices.Sort(out.Denied)
		out.Attrs, out.Effective = admin.Attrs{}, admin.Attrs{}
	}
	return out
}

// Servers: listServer, which the delegated administrator of the demo does not hold: none listed,
// without a refusal.
func (d *Directory) Servers(ctx context.Context) ([]admin.Server, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	var out []admin.Server
	if !global(me) {
		return out, nil
	}
	for _, s := range d.servers {
		out = append(out, admin.Server{ID: s.ID, Name: s.Name, Attrs: s.Attrs.Clone()})
	}
	return out, nil
}

// Server: GetServer is always allowed; what a delegated administrator may not read comes as pd.
func (d *Directory) Server(ctx context.Context, name string) (*admin.Server, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	s := d.serverBy(name, false)
	if s == nil {
		return nil, fmt.Errorf("%w (account.NO_SUCH_SERVER %s)", admin.ErrNotFound, name)
	}
	return d.shown(me, s), nil
}

func (d *Directory) ModifyServer(ctx context.Context, id string, attrs admin.Attrs) (*admin.Server, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	s := d.serverBy(id, true)
	if s == nil {
		return nil, fmt.Errorf("%w (account.NO_SUCH_SERVER %s)", admin.ErrNotFound, id)
	}
	if !global(me) {
		return nil, refused("modifyServer", "server", s.Name)
	}
	for n, vs := range attrs {
		for _, v := range vs {
			if v != "" && !validServerValue(n, v) {
				return nil, &admin.Invalid{Code: "account.INVALID_ATTR_VALUE", Reason: n + " must be a valid " + serverTypes[n] + ": " + v}
			}
		}
	}
	for n, vs := range attrs {
		if len(vs) == 0 || (len(vs) == 1 && vs[0] == "") {
			delete(s.Attrs, n)
		} else {
			s.Attrs[n] = slices.Clone(vs)
		}
	}
	return d.shown(me, s), nil
}

func validServerValue(name, v string) bool {
	t := serverTypes[name]
	switch {
	case t == "boolean":
		return v == "TRUE" || v == "FALSE"
	case strings.HasPrefix(t, "enum:"):
		return slices.Contains(strings.Split(strings.TrimPrefix(t, "enum:"), ","), v)
	case t == "integer":
		_, err := strconv.Atoi(v)
		return err == nil
	case t == "port":
		n, err := strconv.Atoi(v)
		return err == nil && n >= 0 && n <= 65535
	}
	return true
}

// GlobalConfig: what a delegated administrator may not read comes as pd: he reads nothing.
func (d *Directory) GlobalConfig(ctx context.Context) (*admin.Config, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	return d.configFor(me), nil
}

func (d *Directory) configFor(me *admin.Account) *admin.Config {
	if global(me) {
		return &admin.Config{Attrs: d.config.Clone()}
	}
	c := &admin.Config{Attrs: admin.Attrs{}}
	for n := range d.config {
		c.Denied = append(c.Denied, n)
	}
	slices.Sort(c.Denied)
	return c
}

// ModifyConfig: the global administrator's only, values checked as for a server.
func (d *Directory) ModifyConfig(ctx context.Context, attrs admin.Attrs) (*admin.Config, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	if !global(me) {
		return nil, refused("modifyGlobalConfig", "config", "globalconfig")
	}
	for n, vs := range attrs {
		for _, v := range vs {
			if v != "" && !validServerValue(n, v) {
				return nil, &admin.Invalid{Code: "account.INVALID_ATTR_VALUE", Reason: n + " must be a valid " + serverTypes[n] + ": " + v}
			}
		}
	}
	for n, vs := range attrs {
		if len(vs) == 0 || (len(vs) == 1 && vs[0] == "") {
			delete(d.config, n)
		} else {
			d.config[n] = slices.Clone(vs)
		}
	}
	return d.configFor(me), nil
}

// Volumes: manageVolume on the server, the global administrator's only.
func (d *Directory) Volumes(ctx context.Context, serverID string) ([]admin.Volume, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	s := d.serverBy(serverID, true)
	if s == nil {
		return nil, fmt.Errorf("%w (account.NO_SUCH_SERVER %s)", admin.ErrNotFound, serverID)
	}
	if !global(me) {
		return nil, refused("manageVolume", "server", s.Name)
	}
	if s.Name == archiveServer {
		return []admin.Volume{
			{ID: "1", Name: "message1", Path: "/opt/zimbra/store", Type: 1, Threshold: 4096, Current: true},
			{ID: "3", Name: "archives-2024", Path: "/srv/archives/2024", Type: 2, Compress: true, Threshold: 4096},
			{ID: "2", Name: "index1", Path: "/opt/zimbra/index", Type: 10, Threshold: 4096, Current: true}}, nil
	}
	return []admin.Volume{
		{ID: "1", Name: "message1", Path: "/opt/zimbra/store", Type: 1, Threshold: 4096, Current: true},
		{ID: "2", Name: "index1", Path: "/opt/zimbra/index", Type: 10, Threshold: 4096, Current: true}}, nil
}

// seedCertificates: a commercial certificate on the main server, that expires soon, a self-signed
// one for its LDAP, and one about to expire on the archive server. Their dates are so many calendar
// days away in the console's zone, as the console counts them: 300 days read 300 days at any hour,
// across a change of the clock or not.
func (d *Directory) seedCertificates(now time.Time) {
	at := func(days int) time.Time { return now.In(time.Local).AddDate(0, 0, days).UTC().Truncate(time.Second) }
	comm := func(service string) admin.Certificate {
		return admin.Certificate{Server: demoServer, Service: service, Subject: "CN = " + demoServer, Issuer: "C = US, O = Let's Encrypt, CN = R13",
			Names: []string{demoServer, "webmail.exemple.test", "autodiscover.exemple.test"}, NotBefore: at(-78), Expiry: at(12)}
	}
	d.certs = []admin.Certificate{comm("mailboxd"), comm("mta"), comm("proxy"),
		{Server: demoServer, Service: "ldap", Subject: "OU = Zimbra Collaboration Server, CN = " + demoServer,
			Issuer: "O = CA, OU = Zimbra Collaboration Server, CN = " + demoServer, Names: []string{demoServer},
			NotBefore: at(-65), Expiry: at(300)},
		{Server: archiveServer, Service: "mailboxd", Subject: "OU = Zimbra Collaboration Server, CN = " + archiveServer,
			Issuer: "O = CA, OU = Zimbra Collaboration Server, CN = " + demoServer, Names: []string{archiveServer},
			NotBefore: at(-362), Expiry: at(3)},
	}
}

// Certificates: getCertificateInfo on the server, the global administrator's only.
func (d *Directory) Certificates(ctx context.Context, serverID string) ([]admin.Certificate, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	s := d.serverBy(serverID, true)
	if s == nil {
		return nil, &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "Server with id " + serverID + " could not be found"}
	}
	if !global(me) {
		return nil, refused("getCertificateInfo", "server", s.Name)
	}
	var out []admin.Certificate
	for _, c := range d.certs {
		if c.Server == s.Name {
			c.Names = slices.Clone(c.Names)
			out = append(out, c)
		}
	}
	return out, nil
}

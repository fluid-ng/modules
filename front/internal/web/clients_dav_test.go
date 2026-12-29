// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/xml"
	"net/http"
	"os"
	"strings"
	"testing"
)

// payloads reads the account payloads of a profile: for each, its keys and the text of their values (a boolean as « true » or « false »).
func payloads(t *testing.T, doc []byte) []map[string]string {
	t.Helper()
	d := xml.NewDecoder(strings.NewReader(string(doc)))
	var out []map[string]string
	var cur map[string]string
	var key string
	depth := 0 // the dicts opened: the profile's own (1), a payload's (2)
	var text strings.Builder
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch e := tok.(type) {
		case xml.StartElement:
			text.Reset()
			if e.Name.Local == "dict" {
				depth++
				if depth == 2 {
					cur = map[string]string{}
				}
			}
			if depth == 2 && (e.Name.Local == "true" || e.Name.Local == "false") && key != "" {
				cur[key] = e.Name.Local
			}
		case xml.CharData:
			text.Write(e)
		case xml.EndElement:
			switch {
			case e.Name.Local == "key" && depth == 2:
				key = text.String()
			case depth == 2 && (e.Name.Local == "string" || e.Name.Local == "integer") && key != "":
				cur[key] = text.String()
			case e.Name.Local == "dict":
				if depth == 2 {
					out = append(out, cur)
				}
				depth--
			}
		}
	}
	return out
}

const davSpec = clientsSpec + ",dav=dav.exemple.fr:8443"

func TestParseClientsDAV(t *testing.T) {
	c, err := ParseClients(davSpec)
	if err != nil || c.DAV != (Endpoint{"dav.exemple.fr", 8443}) || c.EAS.Host != "eas.exemple.fr" {
		t.Fatalf("%+v %v", c, err)
	}
	if c, err = ParseClients("web=a.fr,imap=a.fr,smtp=a.fr,dav=Dav.A.fr"); err != nil || c.DAV != (Endpoint{"dav.a.fr", 443}) {
		t.Errorf("the usual port: %+v %v", c, err)
	}
	if c, err = ParseClients(clientsSpec); err != nil || c.DAV.Host != "" {
		t.Errorf("none: %+v %v", c, err)
	}
	for _, bad := range []string{"web=a.fr,imap=a.fr,smtp=a.fr,dav=a.fr,dav=b.fr", "web=a.fr,imap=a.fr,smtp=a.fr,dav=192.0.2.1", "web=a.fr,imap=a.fr,smtp=a.fr,dav="} {
		if _, err := ParseClients(bad); err == nil {
			t.Errorf("%q accepté", bad)
		}
	}
}

// The Mac's profile, and an iPhone's in IMAP, carry the calendar and the contacts besides the mail, each by an account of its own with the
// application password; the iPhone's in ActiveSync does not change.
func TestProfilesCarryCalDAVAndCardDAV(t *testing.T) {
	clients, err := ParseClients(davSpec)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{kindMac, kindIPhone} {
		doc := mobileconfig(french, profileTicket{Account: "c@exemple.fr", Name: "Appareil", Kind: kind}, "mdp-app", *clients)
		ps := payloads(t, doc)
		if len(ps) != 3 || ps[0]["PayloadType"] != "com.apple.mail.managed" || ps[1]["PayloadType"] != "com.apple.caldav.account" || ps[2]["PayloadType"] != "com.apple.carddav.account" {
			t.Fatalf("%s: %+v", kind, ps)
		}
		seen := map[string]bool{}
		for i, p := range ps {
			if seen[p["PayloadIdentifier"]] || seen[p["PayloadUUID"]] || p["PayloadIdentifier"] == "" || p["PayloadUUID"] == "" {
				t.Errorf("%s: identifiers of payload %d: %+v", kind, i, p)
			}
			seen[p["PayloadIdentifier"]], seen[p["PayloadUUID"]] = true, true
		}
		for i, k := range []string{"CalDAV", "CardDAV"} {
			p := ps[i+1]
			if p[k+"HostName"] != "dav.exemple.fr" || p[k+"Port"] != "8443" || p[k+"UseSSL"] != "true" || p[k+"Username"] != "c@exemple.fr" || p[k+"Password"] != "mdp-app" ||
				p[k+"AccountDescription"] == "" || p["PayloadDisplayName"] == "" || p["PayloadVersion"] != "1" {
				t.Errorf("%s: %s: %+v", kind, k, p)
			}
		}
		if d := string(doc); !strings.Contains(d, "IMAP, SMTP, CalDAV et CardDAV") {
			t.Errorf("%s: the description of the profile does not say what it sets up", kind)
		}
	}
	// ActiveSync: one account, as it was; no DAV name: the mail alone, as it was.
	eas := payloads(t, mobileconfig(french, profileTicket{Account: "c@exemple.fr", Name: "Appareil", Kind: kindIPhone, EAS: true}, "mdp-app", *clients))
	if len(eas) != 1 || eas[0]["PayloadType"] != "com.apple.eas.account" {
		t.Errorf("ActiveSync: %+v", eas)
	}
	plain, _ := ParseClients(clientsSpec)
	if ps := payloads(t, mobileconfig(french, profileTicket{Account: "c@exemple.fr", Name: "Appareil", Kind: kindMac}, "mdp-app", *plain)); len(ps) != 1 {
		t.Errorf("without a DAV name: %+v", ps)
	}
}

// The pages say what a profile sets up, and the settings of a device already set up give the name of the CalDAV and CardDAV server.
func TestClientsPageSaysCalDAVAndCardDAV(t *testing.T) {
	const content = "le courrier (IMAP et SMTP), l’agenda et les contacts (CalDAV et CardDAV)"
	c := newClientsServer(t, davSpec)
	res, body := c.create(t, kindMac, "Mon Mac")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, content) {
		t.Fatalf("the Mac's page: %d", res.StatusCode)
	}
	link := profileLink.FindString(body)
	if link == "" {
		_, body = c.create(t, kindMac, "Mon Mac 2")
		link = profileLink.FindString(body)
	}
	if _, page := submit(t, c.h, http.MethodGet, link, nil, nil, nil); !strings.Contains(page, content) {
		t.Errorf("the page of the profile's link: %q", content)
	}
	_, body = c.create(t, kindOther, "Mon logiciel")
	if !strings.Contains(body, "Agenda et contacts (CalDAV et CardDAV)") || !strings.Contains(body, "<code>dav.exemple.fr</code>, port 8443") {
		t.Errorf("the settings to copy: %.600s", body)
	}
	// An iPhone in ActiveSync: its page does not change.
	_, body = c.create(t, kindIPhone, "Mon iPhone")
	if !strings.Contains(body, "L’appareil y mettra le courrier et l’agenda (ActiveSync).") {
		t.Errorf("the iPhone's page: %.300s", body)
	}
	// Without a DAV name, no page speaks of it.
	c = newClientsServer(t, clientsSpec)
	for _, kind := range []string{kindMac, kindOther} {
		if _, body := c.create(t, kind, "Appareil "+kind); strings.Contains(body, "CalDAV") {
			t.Errorf("%s: a page speaks of CalDAV without a name for it", kind)
		}
	}
}

// Without dav= in -clients, the profiles are what they were before the key: byte for byte (testdata/clients, made by the code that had no dav=),
// the Mac's, an iPhone's in IMAP, an iPhone's in ActiveSync (which carries the five Enable keys: TestTheActiveSyncProfileSaysWhichServices).
func TestWithoutDAVTheProfilesAreAsBefore(t *testing.T) {
	clients, err := ParseClients(clientsSpec)
	if err != nil {
		t.Fatal(err)
	}
	for name, tk := range map[string]profileTicket{
		"mac":    {Account: "c@exemple.fr", Name: "Appareil", Kind: kindMac},
		"iphone": {Account: "c@exemple.fr", Name: "Appareil", Kind: kindIPhone},
		"eas":    {Account: "c@exemple.fr", Name: "Appareil", Kind: kindIPhone, EAS: true},
	} {
		want, err := os.ReadFile("testdata/clients/sans-dav-" + name + ".plist")
		if err != nil {
			t.Fatal(err)
		}
		if got := mobileconfig(french, tk, "mdp-app", *clients); string(got) != string(want) {
			t.Errorf("%s: the profile is no longer what it was", name)
		}
	}
}

// The same for the page of the clients: the settings to copy (their list, character for character) and the sentence that says what a profile sets up.
func TestWithoutDAVTheClientsPageIsAsBefore(t *testing.T) {
	const list = `<dl class="reglages-serveur">
      <dt>Identifiant</dt><dd><code>camille.bernard@exemple.fr</code></dd>
      <dt>Réception (IMAP)</dt><dd><code>imap.exemple.fr</code>, port 993, SSL/TLS</dd>
      <dt>Envoi (SMTP)</dt><dd><code>smtp.exemple.fr</code>, port 587, STARTTLS</dd>
      <dt>ActiveSync</dt><dd><code>eas.exemple.fr</code></dd>
    </dl>`
	c := newClientsServer(t, clientsSpec)
	_, body := c.create(t, kindOther, "Mon logiciel")
	if !strings.Contains(body, list) {
		i := strings.Index(body, `<dl class="reglages-serveur">`)
		t.Errorf("the settings to copy: %.500s", body[max(i, 0):])
	}
	_, body = c.create(t, kindMac, "Mon Mac")
	if !strings.Contains(body, "Mac, avec le courrier (IMAP et SMTP)</label>") || !strings.Contains(body, "Il y mettra le courrier (IMAP et SMTP).") {
		t.Errorf("the sentences: %.300s", body)
	}
}

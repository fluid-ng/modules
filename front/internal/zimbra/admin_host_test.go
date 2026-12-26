// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// Reached at an address, mailboxd must be told which name the console means in Host as well as in
// SNI: Jetty compares the two once the certificate carries several names, and answers 400 ("Host
// does not match SNI") to a Host that is the address.
func TestNewAdminClientHost(t *testing.T) {
	ca, caKey := testCA(t, "Autorité de test")
	leaf := testLeaf(t, ca, caKey, "mail.exemple.test")
	var host, sni string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, sni = r.Host, r.TLS.ServerName
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	c, err := NewAdminClient(srv.URL, "mail.exemple.test", caPEMFile(t, ca))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.HTTP.Get(srv.URL) // https://127.0.0.1:port
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if want := "mail.exemple.test:" + portOf(t, srv.URL); host != want || sni != "mail.exemple.test" {
		t.Errorf("Host %q (attendu %q), SNI %q", host, want, sni)
	}
}

func TestWithHostEmptyName(t *testing.T) {
	rt := http.DefaultTransport
	if WithHost(rt, "") != rt {
		t.Error("sans nom, le transport doit rester tel quel")
	}
}

func portOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

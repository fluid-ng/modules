// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/soapcore/wire"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// Toward 127.0.0.1 with the name of the certificate in SNI, the authentication client names the
// server in Host too, port included: Jetty compares the two once the certificate has several names.
func TestAuthHostIsTheName(t *testing.T) {
	var host, sni string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, sni = r.Host, r.TLS.ServerName
	}))
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	c, err := New(Config{Mail: wire.New(zimbra.NewClientTLS(srv.URL, pool)), AuthURL: srv.URL,
		AuthTLS: &tls.Config{RootCAs: pool, ServerName: "example.com", MinVersion: tls.VersionTLS12}})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.authHTTP.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	u, _ := url.Parse(srv.URL)
	if want := "example.com:" + u.Port(); host != want || sni != "example.com" {
		t.Errorf("Host %q (attendu %q), SNI %q", host, want, sni)
	}
}

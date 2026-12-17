// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Zimbra's filter of failed sign-ins answers a suspended address with a 503 and nothing else: Jetty writes the page. That
// is told from the 503 or 502 of a gateway in front of a mailbox that is down, which is a server that cannot be reached.
func TestTheFilterOfFailedSignInsIsRecognized(t *testing.T) {
	for name, c := range map[string]struct {
		status    int
		body      string
		suspended bool
	}{
		"Jetty's page":   {503, "<html><head><title>Error 503 Service Unavailable</title></head><body><h2>HTTP ERROR 503 Service Unavailable</h2><hr><a href=\"https://eclipse.org/jetty\">Powered by Jetty:// 9.4</a></body></html>", true},
		"Jetty, short":   {503, "HTTP ERROR 503 Service Unavailable\nURI: /service/soap", true},
		"nginx down":     {503, "<html><head><title>503 Service Temporarily Unavailable</title></head><body><center><h1>503 Service Temporarily Unavailable</h1></center><hr><center>nginx</center></body></html>", false},
		"empty":          {503, "", false},
		"bad gateway":    {502, "<html><body>Bad Gateway</body></html>", false},
		"Jetty but 502":  {502, "Powered by Jetty://", false},
		"Jetty with 500": {500, "Powered by Jetty://", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html;charset=iso-8859-1")
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		s := New(NewClient(srv.URL))
		_, err := s.Login(context.Background(), "camille@exemple.fr", "secret", mail.Device{})
		srv.Close()
		if got := errors.Is(err, mail.ErrAddressSuspended); got != c.suspended {
			t.Errorf("%s: suspended = %v (%v)", name, got, err)
		}
		if c.status == 503 || c.status == 502 {
			// Told apart, but still a call that never got its answer: whoever asks for ErrUnreached has it.
			if !errors.Is(err, mail.ErrUnreached) {
				t.Errorf("%s: not unreached: %v", name, err)
			}
		}
		if errors.Is(err, mail.ErrCredentials) {
			t.Errorf("%s: taken for a wrong password", name)
		}
	}
}

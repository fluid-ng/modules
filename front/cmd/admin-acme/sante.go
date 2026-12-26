// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme"
)

// healthTimeout bounds -health: fluid-ng-admin-config waits 5 s at most.
const healthTimeout = 2 * time.Second

// health asks the agent on console.sock, at path, for /health: the check of fluid-ng-admin-config, run
// as fluid-ng-acme. A Unix socket only: the agent never listens on TCP. Never through an HTTP proxy of
// the environment: the transport has no Proxy.
func health(path string, timeout time.Duration) error {
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
	}}
	res, err := client.Get("http://localhost" + acme.HealthPath)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", acme.HealthPath, res.Status)
	}
	return nil
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"testing"
	"time"
)

// The gateway carries its own zone database: an account's time zone loads where the system has
// none, as in a bare container. Where the system has one, this test cannot tell them apart.
func TestZoneDatabase(t *testing.T) {
	for _, id := range []string{"Europe/Paris", "America/New_York", "Asia/Kolkata", "Pacific/Auckland"} {
		if _, err := time.LoadLocation(id); err != nil {
			t.Error(err)
		}
	}
}

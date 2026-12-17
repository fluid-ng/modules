// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import xacme "golang.org/x/crypto/acme"

// The ACME directories of Let's Encrypt (docs/admin/certificats.md, § 6.1). The agent's client is
// golang.org/x/crypto/acme, the only binary to link it; Pebble, on a test VM, is given by the bench's
// options.
const (
	// DirectoryProduction is Let's Encrypt's production directory.
	DirectoryProduction = xacme.LetsEncryptURL
	// DirectoryStaging is Let's Encrypt's staging directory.
	DirectoryStaging = "https://acme-staging-v02.api.letsencrypt.org/directory"
)

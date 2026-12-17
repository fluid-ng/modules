// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/binary"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// The servers of the tests share one key, so that a test can make the session's cookie a browser
// would hold, and read the one the server gives.
var testSessionKey = []byte("cle des essais, jamais ailleurs.")

func init() { newSessionKey = func() []byte { return testSessionKey } }

func testSeal() *httpsec.Seal {
	seal, err := httpsec.NewSeal(testSessionKey)
	if err != nil {
		panic(err)
	}
	return seal
}

// sealedSession is the cookie of a session of that token, good for sessionTerm.
func sealedSession(token string) string {
	return sealedSessionUntil(token, time.Now().Add(sessionTerm))
}

func sealedSessionUntil(token string, term time.Time) string {
	plain := binary.BigEndian.AppendUint64(nil, uint64(term.Unix()))
	return testSeal().Seal(cookieSession, append(plain, token...))
}

// openedSession is the token a session's cookie holds, or "" if it holds none.
func openedSession(v string) string {
	plain, err := testSeal().Open(cookieSession, v)
	if err != nil || len(plain) <= 8 {
		return ""
	}
	return string(plain[8:])
}

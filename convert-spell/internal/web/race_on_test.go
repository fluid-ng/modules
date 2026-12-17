// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build race

package web

// raceDetector says the tests run under the race detector, which makes the same work many times
// slower: the clock bounds of the tests that guard a cost are stretched there (bound), not dropped,
// so that a cost that runs away still fails.
const raceDetector = true

// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build race

package modeltext

// raceDetector says the tests run under the race detector, under which the extractor runs many
// times slower and allocates many times more: the time bounds of TestCost and FuzzModelText, and
// the allocation bounds of TestAllCost, measure the code, not the detector, and are not applied
// there.
const raceDetector = true

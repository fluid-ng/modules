// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// An object read without its attributes (the store read it again after a change that went through,
// and that reading failed) says nothing of them: no « avant », no « après ». Values said absent
// would be a claim the console cannot make. An attribute the object does not carry is absent, and
// said so.
func TestBeforeAfterUnknown(t *testing.T) {
	changes := admin.Attrs{"zimbraFeatureMobileSyncEnabled": nil}
	if got := before(nil, changes); got != nil {
		t.Errorf("avant = %v, attendu inconnu", got)
	}
	if got := masked(before(nil, changes)); got != nil {
		t.Errorf("avant écrit = %v, attendu rien", got)
	}
	if got := after(&admin.Account{ID: "u1", Name: "a@f.test"}, changes); got != nil {
		t.Errorf("après = %v, attendu inconnu", got)
	}
	got := after(&admin.Account{ID: "u1", Name: "a@f.test", Attrs: admin.Attrs{"zimbraMailQuota": {"0"}}}, changes)
	if v, ok := got["zimbraFeatureMobileSyncEnabled"]; !ok || v.([]string) != nil {
		t.Errorf("après = %v, attendu l'attribut absent", got)
	}
}

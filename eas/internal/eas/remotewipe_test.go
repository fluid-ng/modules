// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"net/http"
	"testing"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
)

// TestRemoteWipeFlow drives a full remote wipe end to end: a queued wipe forces the device to
// Provision with a 449, the Provision response carries the wipe directive, the wipe stays pending
// until the device acknowledges it, and ordinary sync resumes once it has.
func TestRemoteWipeFlow(t *testing.T) {
	a, _, srv := bench(t)
	const acct, dev = "camille@example.org", "TEL1"
	h := wbxml.PageFolderHierarchy
	p := wbxml.PageProvision
	folderSync := func() *http.Response {
		res, _ := a.http("FolderSync", wbxml.E(h, "FolderSync", e(h, "SyncKey", "0")))
		return res
	}

	// A first command records the device, and succeeds normally.
	if res := folderSync(); res.StatusCode != http.StatusOK {
		t.Fatalf("before any wipe: HTTP %d", res.StatusCode)
	}
	// Queue a full wipe for it.
	if err := srv.store.RequestWipe(acct, dev, WipeFull); err != nil {
		t.Fatal(err)
	}
	// Any non-Provision command is now answered with 449, forcing the device to Provision.
	if res := folderSync(); res.StatusCode != statusProvisionRequired {
		t.Fatalf("with a wipe queued: want 449, got %d", res.StatusCode)
	}
	// Provision delivers the wipe directive.
	prov := a.command("Provision", wbxml.E(p, "Provision",
		wbxml.E(p, "Policies", wbxml.E(p, "Policy", e(p, "PolicyType", "MS-EAS-Provisioning-WBXML")))))
	if prov.Find("RemoteWipe") == nil {
		t.Fatal("Provision did not carry RemoteWipe")
	}
	// Not acknowledged yet: still 449 on other commands, and still pending.
	if res := folderSync(); res.StatusCode != statusProvisionRequired {
		t.Fatalf("before the ack: want 449, got %d", res.StatusCode)
	}
	if k, _ := srv.store.WipePending(acct, dev); k != WipeFull {
		t.Fatalf("wipe cleared too early: %q", k)
	}
	// The device acknowledges the wipe.
	a.command("Provision", wbxml.E(p, "Provision", wbxml.E(p, "RemoteWipe", e(p, "Status", "1"))))
	if k, _ := srv.store.WipePending(acct, dev); k != "" {
		t.Fatalf("wipe not cleared after the ack: %q", k)
	}
	// Ordinary sync resumes.
	if res := folderSync(); res.StatusCode != http.StatusOK {
		t.Fatalf("after the ack: want 200, got %d", res.StatusCode)
	}
}

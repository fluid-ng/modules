package main

import (
	"strings"
	"testing"
)

// useSecrets turns the configuration of a test to the MCP secret, which setup leaves at the
// application password.
func useSecrets(t *testing.T, cfgPath string) {
	t.Helper()
	cfg := readConfig(t, cfgPath)
	cfg.Credential = "mcp"
	writeConfig(t, cfgPath, cfg)
}

// An account without a second factor has no application password: under credential app, mcp grant
// refuses it, and nothing is made. Under the MCP secret, it needs none.
func TestGrantNoSecondFactor(t *testing.T) {
	d := newMailboxd(t)
	d.twoFactor = false
	cfg, state := setup(t, d)
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Sans")
	if r.code == exitOK || len(grants(t, state)) != 0 || len(d.appPasswords()) != 0 || len(d.secrets) != 0 {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	useSecrets(t, cfg)
	r = play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Sans")
	if r.code != exitOK || len(grants(t, state)) != 1 || len(d.appPasswords()) != 0 {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	d.mu.Lock()
	_, there := d.secrets["MCP — Sans"]
	d.mu.Unlock()
	if !there {
		t.Fatal("no secret in the account")
	}
}

// A server whose extension has no MCP secret (credential app) answers service.UNKNOWN_DOCUMENT to
// the list of secrets: that does not stop the revocation of an application password.
func TestRevokeInAccountWithoutSecretSupport(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	one := grantNamed(t, cfg, state, "Un")
	d.hooks["ListMcpSecrets"] = func(map[string]any) string { return "service.UNKNOWN_DOCUMENT" }
	r := revokeIn(t, cfg, typing(), "--id", one.ID)
	if r.code != exitOK || !strings.Contains(r.out, "« MCP — Un » : révoqué dans le compte boite@example.org\n") || r.errOut != "" {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if _, ok := d.appPasswords()["MCP — Un"]; ok {
		t.Fatal("the application password is still in the account")
	}
}

// The same unreadable list, for a grant that holds a secret: nothing is revoked, and the command says so.
func TestRevokeInAccountSecretListUnreadable(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	useSecrets(t, cfg)
	one := grantNamed(t, cfg, state, "Un")
	d.hooks["ListMcpSecrets"] = func(map[string]any) string { return "service.UNKNOWN_DOCUMENT" }
	r := revokeIn(t, cfg, typing(), "--id", one.ID)
	d.mu.Lock()
	_, there := d.secrets["MCP — Un"]
	d.mu.Unlock()
	if r.code == exitOK || !there {
		t.Fatalf("%d %q %q, secret kept: %v", r.code, r.out, r.errOut, there)
	}
}

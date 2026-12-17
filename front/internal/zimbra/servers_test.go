// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// GetAllServers and GetServer as GetServer.encodeServer writes them: an attribute the administrator
// may not read comes with pd and no value, and must not read as empty.
func TestAdminServersShape(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetAllServers": `{"server":[{"name":"mail.f.test","id":"s1","a":[{"n":"zimbraServiceEnabled","_content":"mailbox"},
			{"n":"zimbraServiceEnabled","_content":"mta"},{"n":"zimbraMtaMyNetworks","pd":true}]}]}`,
	})
	ctx := admin.WithToken(context.Background(), "j")
	list, err := s.Servers(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "s1" || !slices.Equal(list[0].Attrs.All("zimbraServiceEnabled"), []string{"mailbox", "mta"}) {
		t.Fatalf("serveurs = %+v, %v", list, err)
	}
	if _, ok := list[0].Attrs["zimbraMtaMyNetworks"]; ok || !slices.Equal(list[0].Denied, []string{"zimbraMtaMyNetworks"}) {
		t.Errorf("attribut refusé : %+v", list[0])
	}
	if f.got["GetAllServers"]["applyConfig"] != false {
		t.Errorf("GetAllServers sans la configuration globale : %v", f.got["GetAllServers"])
	}
}

// The attributes that sign, decrypt or authenticate (the key that signs the tokens, the private key
// of a certificate) are dropped as they are read, whatever their case.
func TestAdminSecretsDropped(t *testing.T) {
	_, s := newFakeAdmin(t, map[string]string{
		"GetAllServers": `{"server":[{"name":"mail.f.test","id":"s1","a":[{"n":"zimbraServiceEnabled","_content":"mailbox"},
			{"n":"zimbraSSLPrivateKey","_content":"-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----"}]}]}`,
		"GetAllConfig": `{"a":[{"n":"zimbraGalMaxResults","_content":"100"},{"n":"zimbraAuthTokenKey","_content":"0:abcdef"},
			{"n":"zimbrasslcakey","_content":"-----BEGIN RSA PRIVATE KEY-----"}]}`,
	})
	ctx := admin.WithToken(context.Background(), "j")
	list, err := s.Servers(ctx)
	if err != nil || len(list) != 1 || list[0].Attrs.Get("zimbraServiceEnabled") != "mailbox" || len(list[0].Attrs) != 1 {
		t.Fatalf("serveurs = %+v, %v", list, err)
	}
	cfg, err := s.GlobalConfig(ctx)
	if err != nil || cfg.Attrs.Get("zimbraGalMaxResults") != "100" || len(cfg.Attrs) != 1 || len(cfg.Denied) != 0 {
		t.Fatalf("configuration = %+v, %v", cfg, err)
	}
}

func TestAdminServerOwnAndEffective(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{"ModifyServer": `{"server":[{"name":"mail.f.test","id":"s1"}]}`})
	f.by = map[string]func(map[string]any) string{"GetServer": func(b map[string]any) string {
		if b["applyConfig"] == true {
			return `{"server":[{"name":"mail.f.test","id":"s1","a":[{"n":"zimbraMtaRelayHost","_content":"relais.f.test:25"},
				{"n":"zimbraImapCleartextLoginEnabled","_content":"FALSE"}]}]}`
		}
		return `{"server":[{"name":"mail.f.test","id":"s1","a":[{"n":"zimbraMtaRelayHost","_content":"relais.f.test:25"}]}]}`
	}}
	ctx := admin.WithToken(context.Background(), "j")
	sv, err := s.Server(ctx, "mail.f.test")
	if err != nil || sv.ID != "s1" || sv.Attrs.Get("zimbraImapCleartextLoginEnabled") != "" ||
		sv.Effective.Get("zimbraImapCleartextLoginEnabled") != "FALSE" || sv.Attrs.Get("zimbraMtaRelayHost") != "relais.f.test:25" {
		t.Fatalf("serveur = %+v, %v", sv, err)
	}
	calls := f.calls["GetServer"]
	if len(calls) != 2 || calls[0]["applyConfig"] != false || calls[1]["applyConfig"] != true {
		t.Fatalf("deux lectures, propre puis effective : %v", calls)
	}
	if by := calls[0]["server"].(map[string]any); by["by"] != "name" || by["_content"] != "mail.f.test" {
		t.Errorf("par le nom : %v", by)
	}
	if by := calls[1]["server"].(map[string]any); by["by"] != "id" || by["_content"] != "s1" {
		t.Errorf("puis par l'identifiant : %v", by)
	}
	// ModifyServer: by id, an empty value to unset; then read again, both ways.
	if _, err := s.ModifyServer(ctx, "s1", admin.Attrs{"zimbraMtaRelayHost": {""}}); err != nil {
		t.Fatal(err)
	}
	got := f.got["ModifyServer"]
	a, _ := got["a"].([]any)
	if got["id"] != "s1" || len(a) != 1 || a[0].(map[string]any)["n"] != "zimbraMtaRelayHost" || a[0].(map[string]any)["_content"] != "" {
		t.Errorf("ModifyServer = %v", got)
	}
	if len(f.calls["GetServer"]) != 4 {
		t.Errorf("relu après la modification : %d lectures", len(f.calls["GetServer"]))
	}
}

// GetAllVolumes acts on the server that handles it: the request names its server in the context.
func TestAdminVolumesTargetServer(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetAllVolumes": `{"volume":[{"id":1,"name":"message1","rootpath":"/opt/zimbra/store","type":1,"compressBlobs":false,
			"compressionThreshold":4096,"mgbits":8,"mbits":12,"fgbits":8,"fbits":12,"current":true},
			{"id":2,"name":"index1","rootpath":"/opt/zimbra/index","type":10,"compressBlobs":false,"compressionThreshold":4096,"current":true}]}`,
		"GetAllConfig": `{"a":[{"n":"zimbraMtaMyNetworks","_content":"127.0.0.0/8 [::1]/128"},{"n":"zimbraMailTrustedIP","pd":true}]}`,
		"ModifyConfig": `{}`,
	})
	ctx := admin.WithToken(context.Background(), "j")
	v, err := s.Volumes(ctx, "s2")
	if err != nil || len(v) != 2 || v[0] != (admin.Volume{ID: "1", Name: "message1", Path: "/opt/zimbra/store", Type: 1, Threshold: 4096, Current: true}) ||
		v[1].Type != 10 {
		t.Fatalf("volumes = %+v, %v", v, err)
	}
	if ts, _ := f.scope["GetAllVolumes"]["targetServer"].(map[string]any); ts["_content"] != "s2" {
		t.Errorf("targetServer = %v", f.scope["GetAllVolumes"])
	}
	g, err := s.GlobalConfig(ctx)
	if err != nil || g.Attrs.Get("zimbraMtaMyNetworks") != "127.0.0.0/8 [::1]/128" {
		t.Errorf("configuration globale = %v, %v", g, err)
	}
	if _, ok := f.scope["GetAllConfig"]["targetServer"]; ok {
		t.Error("pas de targetServer hors des volumes")
	}
	if len(g.Denied) != 1 || g.Denied[0] != "zimbraMailTrustedIP" || g.Attrs.Get("zimbraMailTrustedIP") != "" {
		t.Errorf("attribut refusé de la configuration : %+v", g)
	}
	// ModifyConfig: the attributes, an empty value to unset; then read again.
	if _, err := s.ModifyConfig(ctx, admin.Attrs{"zimbraSpamTagPercent": {"25"}}); err != nil {
		t.Fatal(err)
	}
	a, _ := f.got["ModifyConfig"]["a"].([]any)
	if len(a) != 1 || a[0].(map[string]any)["n"] != "zimbraSpamTagPercent" || a[0].(map[string]any)["_content"] != "25" ||
		len(f.calls["GetAllConfig"]) != 2 {
		t.Errorf("ModifyConfig = %v, relue %d fois", f.got["ModifyConfig"], len(f.calls["GetAllConfig"]))
	}
}

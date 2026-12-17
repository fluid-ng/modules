// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"encoding/json"
	"encoding/xml"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The message that declines a share, as Classic sends it: from the account, to the owner, its text
// and HTML beside the share's description, which names the account by its identifier.
func TestDeclineShareZimbra(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"id": "zid-moi", "name": "moi@exemple.fr",
		"attrs": map[string]any{"_attrs": map[string]any{"displayName": `Moi "& co"`}}}), "SendMsg": fixed(map[string]any{})})
	d := mail.ShareDecline{
		Share: mail.ShareReceived{Owner: "anne@exemple.fr", NameOwner: "Anne <A>", IDOwner: "zid-anne", IDFolder: "10", Path: "/Projets/Été",
			View: "appointment", Rights: "rwidx"},
		To:      []mail.Address{{Name: "Anne", Email: "anne@exemple.fr"}, {Email: "secretariat@exemple.fr"}},
		Subject: "Partage refusé: Été partagé par Anne", Text: "texte", HTML: "<p>page</p>", Note: "non <merci> & à bientôt",
	}
	if err := s.DeclineShare(ctxSession, d); err != nil {
		t.Fatal(err)
	}
	if q := f.last("GetInfo"); q.Body["sections"] != "attrs" {
		t.Errorf("GetInfo : %v", q.Body)
	}
	raw, _ := json.Marshal(f.last("SendMsg").Body["m"])
	var m struct {
		E []struct {
			T, A, P string
		} `json:"e"`
		Su struct {
			Content string `json:"_content"`
		} `json:"su"`
		Mp []struct {
			Ct string `json:"ct"`
			Mp []struct {
				Ct      string `json:"ct"`
				Content struct {
					Content string `json:"_content"`
				} `json:"content"`
			} `json:"mp"`
		} `json:"mp"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.E) != 3 || m.E[0] != (struct{ T, A, P string }{"f", "moi@exemple.fr", `Moi "& co"`}) ||
		m.E[1] != (struct{ T, A, P string }{"t", "anne@exemple.fr", "Anne"}) || m.E[2] != (struct{ T, A, P string }{"t", "secretariat@exemple.fr", ""}) {
		t.Errorf("adresses : %+v", m.E)
	}
	if m.Su.Content != d.Subject || len(m.Mp) != 1 || m.Mp[0].Ct != "multipart/alternative" || len(m.Mp[0].Mp) != 3 {
		t.Fatalf("%s", raw)
	}
	parts := m.Mp[0].Mp
	if parts[0].Ct != "text/plain" || parts[0].Content.Content != "texte" || parts[1].Ct != "text/html" || parts[1].Content.Content != "<p>page</p>" ||
		parts[2].Ct != "xml/x-zimbra-share" {
		t.Errorf("parties : %+v", parts)
	}
	var share struct {
		XMLName xml.Name `xml:"urn:zimbraShare share"`
		Version string   `xml:"version,attr"`
		Action  string   `xml:"action,attr"`
		Grantee struct {
			ID    string `xml:"id,attr"`
			Email string `xml:"email,attr"`
			Name  string `xml:"name,attr"`
		} `xml:"grantee"`
		Grantor struct {
			ID    string `xml:"id,attr"`
			Email string `xml:"email,attr"`
			Name  string `xml:"name,attr"`
		} `xml:"grantor"`
		Link struct {
			ID   string `xml:"id,attr"`
			Name string `xml:"name,attr"`
			View string `xml:"view,attr"`
			Perm string `xml:"perm,attr"`
		} `xml:"link"`
		Notes string `xml:"notes"`
	}
	if err := xml.Unmarshal([]byte(parts[2].Content.Content), &share); err != nil {
		t.Fatalf("%v\n%s", err, parts[2].Content.Content)
	}
	if share.Version != "0.2" || share.Action != "decline" || share.Grantee.ID != "zid-moi" || share.Grantee.Email != "moi@exemple.fr" ||
		share.Grantee.Name != `Moi "& co"` || share.Grantor.ID != "zid-anne" || share.Grantor.Email != "anne@exemple.fr" || share.Grantor.Name != "Anne <A>" ||
		share.Link.ID != "10" || share.Link.Name != "Été" || share.Link.View != "appointment" || share.Link.Perm != "rwidx" || share.Notes != d.Note {
		t.Errorf("%+v", share)
	}
	// Without a display name, the account is named by its address; without the owner's name, by theirs.
	s, f = mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"id": "zid-moi", "name": "moi@exemple.fr"}), "SendMsg": fixed(map[string]any{})})
	d.Share.NameOwner = ""
	if err := s.DeclineShare(ctxSession, d); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(f.last("SendMsg").Body["m"])
	m.E, m.Mp = nil, nil
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal([]byte(m.Mp[0].Mp[2].Content.Content), &share); err != nil || share.Grantee.Name != "moi@exemple.fr" ||
		share.Grantor.Name != "anne@exemple.fr" || m.E[0].P != "" {
		t.Errorf("%v %+v %+v", err, share, m.E[0])
	}
}

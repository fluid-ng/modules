// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// publicFiles shares the files' folder with the public.
type publicFiles struct{ *demo.Store }

func (p publicFiles) SharesGiven(ctx context.Context) (map[string][]mail.Access, error) {
	m, err := p.Store.SharesGiven(ctx)
	m[mail.FolderFiles] = append(m[mail.FolderFiles], mail.Access{ID: "99999999-9999-9999-9999-999999999999", Rights: "r", Type: mail.GranteePublic})
	return m, err
}

// ampersandLink gives a link whose name holds a character HTML escapes.
type ampersandLink struct{ *demo.Store }

func (ampersandLink) FileLink(context.Context, mail.File) (string, error) {
	return "https://zimbra.exemple.fr/home/a@exemple.fr/Briefcase/Q&R.txt", nil
}

// « Envoyer le lien », as Classic's: the file's name as subject, its address at the top of the
// body, before the signature; who can open it said first, unless the folder is public.
func TestSendFileLink(t *testing.T) {
	account, h := serverAccount(t)
	hx := map[string]string{"HX-Request": "true"}
	_, card := get(t, h, "/ng/fichiers/d/16/f/f1", hx)
	if !strings.Contains(card, `href="/ng/nouveau?lien-fichier=f1" hx-get="/ng/nouveau?lien-fichier=f1" hx-target="#redaction-zone"`) || !strings.Contains(card, "Envoyer le lien") {
		t.Fatalf("pas de bouton : %.1500s", card)
	}
	_, panel := get(t, h, "/ng/nouveau?lien-fichier=f1", hx)
	link := "https://zimbra.exemple.fr/home/camille.bernard@exemple.fr/Briefcase/Compte%20rendu%20de%20r%C3%A9union.txt"
	if !strings.Contains(panel, `name="objet" value="Compte rendu de réunion.txt"`) || !strings.Contains(panel, `<template id="r-initial"><div><a href="`+link+`">`+link+`</a></div><div><br></div>`) {
		t.Errorf("objet ou corps : %.3000s", panel)
	}
	if !strings.Contains(panel, "Seules les personnes qui ont le droit de lire « Fichiers » pourront ouvrir ce lien.") || strings.Contains(panel, `name="piece"`) {
		t.Error("l'avis manque, ou le fichier est joint")
	}
	// In plain text, the address opens the text.
	if err := account.WriteComposeFormat(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if _, panel = get(t, h, "/ng/nouveau?lien-fichier=f1", hx); !strings.Contains(panel, "spellcheck=\"true\">\n"+link+"\n\n") {
		t.Errorf("texte : %.200s", panel[strings.Index(panel, `id="r-brut"`):])
	}
	// An unknown file: nothing opens.
	if res, _ := get(t, h, "/ng/nouveau?lien-fichier=inconnu", hx); res.StatusCode != 404 {
		t.Errorf("fichier inconnu : %d", res.StatusCode)
	}
	// A folder shared with the public: anyone can open the link, nothing to say.
	_, hp, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return publicFiles{s} })
	if _, panel = get(t, hp, "/ng/nouveau?lien-fichier=f1", hx); strings.Contains(panel, "r-avis") {
		t.Error("dossier public : pas d'avis")
	}
	_, ha, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return ampersandLink{s} })
	if _, panel = get(t, ha, "/ng/nouveau?lien-fichier=f1", hx); !strings.Contains(panel, `<a href="https://zimbra.exemple.fr/home/a@exemple.fr/Briefcase/Q&amp;R.txt">`) {
		t.Error("le lien n'est pas échappé")
	}
}

// sharedFile adds a file of a share mounted here. Its folder at the owner has the number of a
// folder of this account (280, « Contrats »), which this account shares with the public.
type sharedFile struct{ *demo.Store }

func (s sharedFile) File(ctx context.Context, id string) (*mail.File, error) {
	if id != "b-zid:500" {
		return s.Store.File(ctx, id)
	}
	return &mail.File{ID: id, FolderID: "280", Remote: "b-zid:280", Name: "Note.pdf"}, nil
}

func (s sharedFile) FoldersFiles(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.FoldersFiles(ctx)
	return append(l, mail.Folder{ID: "300", Name: "Partage RH", Short: "Partage RH", Share: true, Link: true, Remote: "b-zid:280", View: "document"}), err
}

func (s sharedFile) SharesGiven(ctx context.Context) (map[string][]mail.Access, error) {
	m, err := s.Store.SharesGiven(ctx)
	m["280"] = append(m["280"], mail.Access{ID: "99999999-9999-9999-9999-999999999999", Rights: "r", Type: mail.GranteePublic})
	return m, err
}

// The link of a shared file says who may open it by the share's name, and never takes the folder
// of this account that has the same number, nor what this account gives on it.
func TestSendLinkOfASharedFile(t *testing.T) {
	_, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return sharedFile{s} })
	_, panel := get(t, h, "/ng/nouveau?lien-fichier=b-zid:500", map[string]string{"HX-Request": "true"})
	if !strings.Contains(panel, "Seules les personnes qui ont le droit de lire « Partage RH » pourront ouvrir ce lien.") || strings.Contains(panel, "Contrats") {
		t.Errorf("%.3000s", panel)
	}
	// The folder of this account itself is still public.
	_, panel = get(t, h, "/ng/nouveau?lien-fichier=f5", map[string]string{"HX-Request": "true"})
	if strings.Contains(panel, "r-avis") {
		t.Error("own public folder: a notice")
	}
}

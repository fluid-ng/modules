// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// attachedStore is the demo where message 7, the letter, carries attachments as well, the messages
// among them answered by attached. html, when set, replaces the letter's HTML; policy, when set, is
// the account's image policy. calls counts the attached messages read.
type attachedStore struct {
	*demo.Store
	attachments []mail.Attachment
	attached    func(ctx context.Context, msg, part string) (*mail.Message, error)
	html        *string
	policy      *mail.ImagePolicy
	calls       *int
}

func newAttachedStore(attachments []mail.Attachment, attached func(ctx context.Context, msg, part string) (*mail.Message, error)) attachedStore {
	return attachedStore{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), attachments: attachments,
		attached: attached, html: new(string), calls: new(int)}
}

func (s attachedStore) letter(m *mail.Message) {
	m.Attachments = append(slices.Clone(m.Attachments), s.attachments...)
	if *s.html != "" {
		m.HTML = *s.html
	}
}

func (s attachedStore) Thread(ctx context.Context, id, folderID string) (*mail.Thread, error) {
	f, err := s.Store.Thread(ctx, id, folderID)
	if err != nil || id != "7" {
		return f, err
	}
	out := *f
	out.Messages = slices.Clone(f.Messages)
	s.letter(&out.Messages[0])
	return &out, nil
}

func (s attachedStore) Message(ctx context.Context, id string) (*mail.Message, error) {
	m, err := s.Store.Message(ctx, id)
	if err == nil && id == "7" {
		s.letter(m)
	}
	return m, err
}

func (s attachedStore) AttachedMessage(ctx context.Context, msg, part string) (*mail.Message, error) {
	*s.calls++
	return s.attached(ctx, msg, part)
}

func (s attachedStore) ImagePolicy(ctx context.Context) (mail.ImagePolicy, error) {
	if s.policy != nil {
		return *s.policy, nil
	}
	return s.Store.ImagePolicy(ctx)
}

// eml is a message attached as the part part.
func eml(part string) mail.Attachment {
	return mail.Attachment{Name: "joint-" + part + ".eml", Size: "2 Ko", Ext: "EML", Part: part, Type: "message/rfc822"}
}

// The demo's forwarded mail: its attached message shows under its body, headers, HTML body in its own
// frame, its remote images blocked, its attachments, and the message attached to it in turn, in text.
// Its .eml stays among the carrier's attachments; its own attachments are not removed from here.
func TestAttachedMessageShown(t *testing.T) {
	h := server(t)
	res, page := get(t, h, "/ng/d/2/m/9", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	for _, want := range []string{
		`<section class="joint" aria-label="Message joint">`,
		`<dd>Services généraux &lt;services.generaux@exemple.fr&gt;</dd>`,
		`<dd>Réservation confirmée — salle du conseil</dd>`,
		`<dt>Date</dt>`,
		`name="joint-9-2"`, `src="/ng/d/2/m/9/msg/9/joint/2/corps"`, `data-corps></iframe>`,
		`Les images distantes de ce message joint sont bloquées`,
		`href="/ng/d/2/m/9/msg/9/joint/2/corps?images=1" target="joint-9-2" data-images>Afficher les images</a>`,
		`href="/ng/d/2/m/9/msg/9/pj/2.3"`, "plan-acces.pdf",
		`<dd>Demande de réservation</dd>`, "Je voudrais réserver la salle du conseil",
		"Réservation confirmée — salle du conseil.eml",
		`name="pj" value="2"`, // the carrier's own attachment may be removed, as before
	} {
		if !strings.Contains(page, want) {
			t.Errorf("absent : %s", want)
		}
	}
	for _, unwanted := range []string{`name="pj" value="2.3"`, `name="pj" value="2.4"`, "joint/2.4/corps", "joint-absent",
		"services.exemple.fr", "faire confiance"} {
		if strings.Contains(page, unwanted) {
			t.Errorf("présent : %s", unwanted)
		}
	}
	if n := strings.Count(page, `<section class="joint"`); n != 2 {
		t.Errorf("%d blocs, attendu 2", n)
	}
	// Unfolded alone, as htmx asks for it.
	if _, part := get(t, h, "/ng/d/2/m/9/msg/9", map[string]string{"HX-Request": "true"}); !strings.Contains(part, `src="/ng/d/2/m/9/msg/9/joint/2/corps"`) ||
		!strings.Contains(part, "Je voudrais réserver la salle du conseil") {
		t.Errorf("message seul : %.600s", part)
	}
}

// The body of the attached message, served for its frame: its image by cid from the carrier, its
// remote image only when asked. Its parts download from the carrier. What is no attached message is
// not found.
func TestAttachedBodyServed(t *testing.T) {
	h := server(t)
	res, body := get(t, h, "/ng/d/2/m/9/msg/9/joint/2/corps", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "salle du conseil") || !strings.Contains(body, "/ng/d/2/m/9/msg/9/pj/2.2") {
		t.Fatalf("code %d : %.600s", res.StatusCode, body)
	}
	if csp := res.Header.Get("Content-Security-Policy"); strings.Contains(csp, "https:") || strings.Contains(body, "services.exemple.fr") {
		t.Errorf("image distante sans demande : %s", csp)
	}
	res, body = get(t, h, "/ng/d/2/m/9/msg/9/joint/2/corps?images=1", nil)
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "https:") || !strings.Contains(body, "https://services.exemple.fr/salles/conseil.jpg") {
		t.Errorf("images demandées : %s\n%.600s", csp, body)
	}
	for _, path := range []string{"/ng/d/2/m/9/msg/9/joint/2.9/corps", "/ng/d/2/m/9/msg/9/joint/x/corps", "/ng/d/2/m/9/msg/9/joint/2.TEXT/corps",
		"/ng/d/2/m/1/msg/1/joint/2/corps", "/ng/d/2/m/9/msg/404/joint/2/corps"} {
		if res, _ := get(t, h, path, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s : code %d", path, res.StatusCode)
		}
	}
	res, _ = get(t, h, "/ng/d/2/m/9/msg/9/pj/2.3", nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/pdf" {
		t.Errorf("pièce du joint : %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if res, _ = get(t, h, "/ng/d/2/m/9/msg/9/pj/2.2", nil); res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/png" {
		t.Errorf("image du joint : %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
}

// The body of an attached message and that of the message read go through the same code: the same
// HTML gives the same page, byte for byte, under the same headers, hostile corpus included, with or
// without images.
func TestAttachedBodyIsTheBody(t *testing.T) {
	st := newAttachedStore([]mail.Attachment{eml("9")}, nil)
	st.attached = func(ctx context.Context, msg, part string) (*mail.Message, error) {
		if msg != "7" || part != "9" {
			return nil, mail.ErrNotFound
		}
		return st.Message(ctx, "7")
	}
	h := serverWith(t, st)
	raw, err := os.ReadFile("testdata/hostile-mail.txt")
	if err != nil {
		t.Fatal(err)
	}
	payloads := append([]string{""}, strings.Split(strings.TrimSpace(string(raw)), "\n")...)
	for _, payload := range payloads {
		*st.html = strings.NewReplacer("LEAK", "https://leak.test/x", "XSS", "https://xss.test/x").Replace(payload)
		for _, query := range []string{"", "?images=1", "?r=salle"} {
			res, body := get(t, h, "/ng/d/2/m/7/msg/7/corps"+query, nil)
			resJ, bodyJ := get(t, h, "/ng/d/2/m/7/msg/7/joint/9/corps"+query, nil)
			if payload == "" && !strings.Contains(body, "Lettre d’information — novembre") {
				t.Fatalf("la lettre n'est pas servie : %.400s", body)
			}
			if res.StatusCode != http.StatusOK || resJ.StatusCode != res.StatusCode || bodyJ != body {
				t.Errorf("%s%s : codes %d %d, corps\n%.400s\n%.400s", payload, query, res.StatusCode, resJ.StatusCode, body, bodyJ)
			}
			for _, k := range []string{"Content-Security-Policy", "Content-Type", "Cache-Control", "X-Frame-Options", "Referrer-Policy"} {
				if res.Header.Get(k) != resJ.Header.Get(k) {
					t.Errorf("%s%s : %s %q, joint %q", payload, query, k, res.Header.Get(k), resJ.Header.Get(k))
				}
			}
		}
	}
	if *st.calls == 0 {
		t.Error("le joint n'a pas été lu")
	}
}

// Whatever the account says of images, those of an attached message only show when asked: its sender
// is written by whoever sent the message read. The body of the message read follows the account.
func TestAttachedImagesNeverByThemselves(t *testing.T) {
	for name, policy := range map[string]mail.ImagePolicy{
		"toujours":  {Always: true},
		"confiance": {Trusted: []string{"lettre@exemple.fr"}},
	} {
		st := newAttachedStore([]mail.Attachment{eml("9")}, nil)
		st.attached = func(ctx context.Context, msg, part string) (*mail.Message, error) { return st.Store.Message(ctx, "7") }
		st.policy = &policy
		h := serverWith(t, st)
		res, _ := get(t, h, "/ng/d/2/m/7/msg/7/corps", nil)
		if !strings.Contains(res.Header.Get("Content-Security-Policy"), "https:") {
			t.Fatalf("%s : la lettre devait montrer ses images", name)
		}
		res, body := get(t, h, "/ng/d/2/m/7/msg/7/joint/9/corps", nil)
		if strings.Contains(res.Header.Get("Content-Security-Policy"), "https:") || strings.Contains(body, "images.exemple.fr") {
			t.Errorf("%s : le joint montre ses images : %s", name, res.Header.Get("Content-Security-Policy"))
		}
		_, page := get(t, h, "/ng/d/2/m/7", nil)
		if !strings.Contains(page, `src="/ng/d/2/m/7/msg/7/joint/9/corps"`) || !strings.Contains(page, "Les images distantes de ce message joint sont bloquées") {
			t.Errorf("%s : cadre ou bandeau du joint", name)
		}
	}
}

// Attached messages shown are bounded: three deep, eight in all for one message read, all depths
// counted. Past them, a line says why, the .eml stays. One that cannot be read keeps a line and the
// reading goes on; an ended session ends it.
func TestAttachedBounds(t *testing.T) {
	nested := func(n int) func(ctx context.Context, msg, part string) (*mail.Message, error) {
		return func(_ context.Context, msg, part string) (*mail.Message, error) {
			m := &mail.Message{ID: msg, Subject: "niveau " + part, Paragraphs: []string{"Texte " + part}, Charge: true}
			for i := range n {
				m.Attachments = append(m.Attachments, eml(part+"."+strconv.Itoa(i+2)))
			}
			return m, nil
		}
	}
	// One in each, without end.
	st := newAttachedStore([]mail.Attachment{eml("9")}, nested(1))
	_, page := get(t, serverWith(t, st), "/ng/d/2/m/7", nil)
	for _, want := range []string{"<dd>niveau 9</dd>", "<dd>niveau 9.2</dd>", "<dd>niveau 9.2.2</dd>",
		"Message joint « joint-9.2.2.2.eml » non affiché ici : " + french.T(attachedTooDeep) + ". Il reste téléchargeable."} {
		if !strings.Contains(page, want) {
			t.Errorf("profondeur : absent %s", want)
		}
	}
	if strings.Contains(page, "<dd>niveau 9.2.2.2</dd>") || *st.calls != 3 {
		t.Errorf("profondeur : %d lus", *st.calls)
	}
	// Two attached, four in each and none below: the bound counts them all, the second's last two
	// are left out.
	st = newAttachedStore([]mail.Attachment{eml("9"), eml("10")}, func(ctx context.Context, msg, part string) (*mail.Message, error) {
		if strings.Contains(part, ".") {
			return nested(0)(ctx, msg, part)
		}
		return nested(4)(ctx, msg, part)
	})
	_, page = get(t, serverWith(t, st), "/ng/d/2/m/7", nil)
	if *st.calls != 8 || strings.Count(page, french.T(attachedTooMany)) != 2 || strings.Count(page, "<dd>niveau ") != 8 ||
		!strings.Contains(page, "<dd>niveau 10.3</dd>") || !strings.Contains(page, "« joint-10.4.eml »") || !strings.Contains(page, "« joint-10.5.eml »") {
		t.Errorf("nombre : %d lus, %d refusés", *st.calls, strings.Count(page, french.T(attachedTooMany)))
	}
	// Ten side by side.
	var ten []mail.Attachment
	for i := range 10 {
		ten = append(ten, eml(strconv.Itoa(i+9)))
	}
	st = newAttachedStore(ten, nested(0))
	_, page = get(t, serverWith(t, st), "/ng/d/2/m/7", nil)
	if *st.calls != 8 || strings.Count(page, french.T(attachedTooMany)) != 2 || !strings.Contains(page, "« joint-18.eml »") {
		t.Errorf("côte à côte : %d lus, %d refusés", *st.calls, strings.Count(page, french.T(attachedTooMany)))
	}
	// One unreadable: the letter still opens.
	st = newAttachedStore([]mail.Attachment{eml("9"), eml("10")}, func(ctx context.Context, msg, part string) (*mail.Message, error) {
		if part == "9" {
			return nil, errors.New("illisible")
		}
		return nested(0)(ctx, msg, part)
	})
	res, page := get(t, serverWith(t, st), "/ng/d/2/m/7", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(page, "Message joint « joint-9.eml » non affiché ici : "+french.T(attachedUnreadable)) ||
		!strings.Contains(page, "<dd>niveau 10</dd>") || !strings.Contains(page, `src="/ng/d/2/m/7/msg/7/corps"`) {
		t.Errorf("illisible : code %d", res.StatusCode)
	}
	// An ended session: to the sign-in, as for the message itself.
	st = newAttachedStore([]mail.Attachment{eml("9")}, func(context.Context, string, string) (*mail.Message, error) { return nil, mail.ErrSession })
	h := serverWith(t, st)
	if res, _ := get(t, h, "/ng/d/2/m/7", nil); res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/connexion") {
		t.Errorf("session : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if res, _ := get(t, h, "/ng/d/2/m/7/msg/7", map[string]string{"HX-Request": "true"}); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("session, message seul : %d", res.StatusCode)
	}
}

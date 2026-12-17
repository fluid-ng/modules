package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"html"
	"html/template"
	"net/http"
	netmail "net/mail"
	"slices"
	"strings"
	"time"
	"unicode"

	nethtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// AttachmentView is an attachment of the message in progress.
type AttachmentView struct {
	Name, Size, Ext string
	Reuse           string // « message:partie »
	Document        string // id of a file from the Files module
}

// ComposeView is what the compose panel receives.
type ComposeView struct {
	Title       string
	CSRF        string
	ID          string
	Token       string
	Origin      string
	ReplyType   string
	InReplyTo   string
	To, Cc, Bcc []mail.Address
	Subject     string
	Body        template.HTML
	Attachments []AttachmentView
	Senders     []SenderOption // more than one: the panel offers a choice
	From        string         // the one chosen from the start
	Signatures  []SignatureBlock
}

// SenderOption is a choice of the composer's From list.
type SenderOption struct {
	Value, Label, SignatureID string
}

// SignatureBlock is a signature the composer can put in when the From choice changes.
type SignatureBlock struct {
	ID   string
	HTML template.HTML
}

// senderFor chooses who carries on an exchange: the persona of a draft, then the address that wrote
// a message of ours, then, as in Classic, what the persona rules say for To, for Cc and for the
// folder, and finally any address of the account the message was sent to. folders is what
// folderChain gives for the message. nil: the first choice stands.
func senderFor(m *mail.Message, senders []mail.Sender, folders []string) *mail.Sender {
	find := func(match func(mail.Sender) bool) *mail.Sender {
		if i := slices.IndexFunc(senders, match); i >= 0 {
			return &senders[i]
		}
		return nil
	}
	if m.PersonaID != "" {
		if e := find(func(e mail.Sender) bool { return e.Persona != nil && e.Persona.ID == m.PersonaID }); e != nil {
			return e
		}
	}
	sameAddress := func(address string) func(mail.Sender) bool {
		return func(e mail.Sender) bool { return strings.EqualFold(e.Email, address) }
	}
	if e := find(sameAddress(m.Email)); e != nil {
		return e
	}
	for _, list := range [][]mail.Address{m.ListTo, m.ListCc} {
		for _, a := range list {
			if e := find(func(e mail.Sender) bool { return e.Persona != nil && e.Persona.AnswersTo(a.Email) }); e != nil {
				return e
			}
		}
	}
	if e := senderInFolder(senders, folders); e != nil {
		return e
	}
	for _, list := range [][]mail.Address{m.ListTo, m.ListCc} {
		for _, a := range list {
			if e := find(sameAddress(a.Email)); e != nil {
				return e
			}
		}
	}
	return nil
}

// senderInFolder finds the persona a folder calls for. folders starts with the folder itself and
// goes up: as in Classic, the nearest rule wins.
func senderInFolder(senders []mail.Sender, folders []string) *mail.Sender {
	for _, id := range folders {
		if i := slices.IndexFunc(senders, func(e mail.Sender) bool { return e.Persona != nil && e.Persona.RulesFolder(id) }); i >= 0 {
			return &senders[i]
		}
	}
	return nil
}

// folderChain lists a folder and those above it. Reading the folders takes a request, so this
// waits for a persona that has a folder rule.
func (s *Server) folderChain(ctx context.Context, senders []mail.Sender, id string) []string {
	ruled := func(e mail.Sender) bool { return e.Persona != nil && e.Persona.FolderRule }
	if id == "" || !slices.ContainsFunc(senders, ruled) {
		return nil
	}
	chain := []string{id}
	folders, err := s.store.Folders(ctx)
	if err != nil {
		s.log.Warn("dossiers", "err", err)
		return chain
	}
	i := slices.IndexFunc(folders, func(f mail.Folder) bool { return f.ID == id })
	if i < 0 {
		return chain
	}
	path := folders[i].Path
	for {
		cut := strings.LastIndexByte(path, '/')
		if cut <= 0 {
			return chain
		}
		path = path[:cut]
		if j := slices.IndexFunc(folders, func(f mail.Folder) bool { return f.Path == path }); j >= 0 {
			chain = append(chain, folders[j].ID)
		}
	}
}

// valueSender writes a sender into the form: « adresse|nom|d|persona », d if delegated. The address
// and the name are used only if there is no persona.
func valueSender(e mail.Sender) string {
	v := e.Email + "|" + strings.ReplaceAll(e.Name, "|", " ") + "|"
	if e.Delegate {
		v += "d"
	}
	v += "|"
	if e.Persona != nil {
		v += e.Persona.ID
	}
	return v
}

func senderLabel(e mail.Sender) string {
	label := e.Email
	if e.Name != "" {
		label = e.Name + " <" + e.Email + ">"
	}
	switch {
	case e.Delegate:
		label += " (de ma part)"
	case e.Persona != nil && !e.Persona.Default:
		label = e.Persona.Name + " · " + label
	}
	return label
}

// readSender reads this choice. None, or the account itself without persona, changes nothing in the
// message.
func readSender(v, me string) *mail.Sender {
	p := strings.Split(v, "|")
	if len(p) < 3 {
		return nil
	}
	persona := ""
	if len(p) > 3 {
		persona = p[3]
	}
	if persona == "" && strings.EqualFold(p[0], me) {
		return nil
	}
	e := &mail.Sender{Email: p[0], Name: p[1], Delegate: p[2] == "d"}
	if persona != "" {
		e.Persona = &mail.Persona{ID: persona}
	}
	return e
}

// realSender names who really writes a mail written for someone else. It comes from the server:
// the cookie is the browser's.
func (s *Server) realSender(ctx context.Context, red *mail.Compose) error {
	if red.From == nil || !red.From.Delegate {
		return nil
	}
	id, err := s.store.Identity(ctx)
	if err != nil {
		return err
	}
	red.Me = cmp.Or(id.Account, red.Me)
	return nil
}

// completeSender replaces what the form says of a persona with what is stored: a persona brings its
// reply-to address, and the address it sends from is not the browser's to decide.
func (s *Server) completeSender(ctx context.Context, red *mail.Compose) {
	if red.From == nil || red.From.Persona == nil {
		return
	}
	personas, err := s.store.Personas(ctx)
	if err != nil {
		s.log.Warn("personas", "err", err)
		red.From.Persona = nil
		return
	}
	i := slices.IndexFunc(personas, func(p mail.Persona) bool { return p.ID == red.From.Persona.ID })
	if i < 0 {
		red.From.Persona = nil
		return
	}
	red.From.Persona, red.From.Email, red.From.Name = &personas[i], personas[i].FromAddress, personas[i].FromName
}

// Recipient: the hidden field of a badge, « adresse|nom ». An address never contains |.
func valueAddress(a mail.Address) string { return a.Email + "|" + a.Name }

func readAddress(v string) mail.Address {
	email, name, _ := strings.Cut(v, "|")
	return mail.Address{Email: strings.TrimSpace(email), Name: strings.TrimSpace(name)}
}

// readAddresses gathers the badges and what remains in the free field: without JavaScript, one
// simply types addresses separated by commas. What is not an address is refused.
func readAddresses(r *http.Request, field string) ([]mail.Address, error) {
	var out []mail.Address
	for _, v := range r.PostForm[field] {
		if a := readAddress(v); a.Email != "" {
			out = append(out, a)
		}
	}
	if free := strings.TrimSpace(r.PostFormValue(field + "-libre")); free != "" {
		list, err := netmail.ParseAddressList(free)
		if err != nil {
			return nil, errAddress{free}
		}
		for _, a := range list {
			out = append(out, mail.Address{Name: a.Name, Email: a.Address})
		}
	}
	return out, nil
}

type errAddress struct{ value string }

func (e errAddress) Error() string { return "adresse illisible : " + e.value }

// policySend cleans what the editor produces: what goes out to the recipients is as clean as what
// we agree to read. Remote images remain: they come from the quoted text.
var policySend = policy(true)

// inText produces the text version of an HTML message: paragraphs, lists, and the quoted text
// prefixed with « > ».
func inText(source string) string {
	doc, err := nethtml.Parse(strings.NewReader(source))
	if err != nil {
		return ""
	}
	var b strings.Builder
	jump := func() {
		if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") {
			b.WriteByte('\n')
		}
	}
	var walk func(n *nethtml.Node, prefix string)
	write := func(t, prefix string) {
		for _, row := range strings.Split(t, "\n") {
			if s := b.String(); s == "" || strings.HasSuffix(s, "\n") {
				b.WriteString(prefix)
			}
			b.WriteString(row)
		}
	}
	walk = func(n *nethtml.Node, prefix string) {
		switch n.Type {
		case nethtml.TextNode:
			// The space around a tag counts: « Ligne <b>grasse</b> » keeps its two words.
			t := strings.Join(strings.Fields(n.Data), " ")
			startRow := b.Len() == 0 || strings.HasSuffix(b.String(), "\n")
			spaceBefore := strings.TrimLeftFunc(n.Data, unicode.IsSpace) != n.Data
			spaceAfter := strings.TrimRightFunc(n.Data, unicode.IsSpace) != n.Data
			if t == "" {
				if n.Data != "" && !startRow {
					b.WriteByte(' ')
				}
				return
			}
			if spaceBefore && !startRow {
				t = " " + t
			}
			if spaceAfter {
				t += " "
			}
			write(t, prefix)
			return
		case nethtml.ElementNode:
			switch n.DataAtom {
			case atom.Br:
				if s := b.String(); s == "" || strings.HasSuffix(s, "\n") {
					b.WriteString(prefix)
				}
				b.WriteByte('\n')
				return
			case atom.Style, atom.Script, atom.Head:
				return
			case atom.Li:
				jump()
				write("- ", prefix)
			case atom.Blockquote:
				jump()
				prefix += "> "
			case atom.P, atom.Div, atom.Table, atom.Tr, atom.Ul, atom.Ol, atom.H1, atom.H2, atom.H3, atom.Hr:
				jump()
			}
		}
		for e := n.FirstChild; e != nil; e = e.NextSibling {
			walk(e, prefix)
		}
		if n.DataAtom == atom.P || n.DataAtom == atom.Div || n.DataAtom == atom.Li || n.DataAtom == atom.Blockquote {
			jump()
		}
	}
	walk(doc, "")
	rows := strings.Split(b.String(), "\n")
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	return strings.TrimSpace(strings.Join(rows, "\n"))
}

// composeOfForm reads the panel's form.
func (s *Server) composeOfForm(r *http.Request) (*mail.Compose, error) {
	if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		return nil, err
	}
	var err error
	me := s.account(r)
	red := &mail.Compose{Me: me, From: readSender(r.PostFormValue("de"), me), ID: r.PostFormValue("id"), Token: r.PostFormValue("jeton"), Subject: strings.TrimSpace(r.PostFormValue("objet")),
		Origin: r.PostFormValue("origine"), ReplyType: r.PostFormValue("rt"), InReplyTo: r.PostFormValue("irt"), Attachments: r.PostForm["pj"], Documents: r.PostForm["document"]}
	if err = s.realSender(r.Context(), red); err != nil {
		return nil, err
	}
	if red.To, err = readAddresses(r, "a"); err != nil {
		return nil, err
	}
	if red.Cc, err = readAddresses(r, "cc"); err != nil {
		return nil, err
	}
	if red.Bcc, err = readAddresses(r, "cci"); err != nil {
		return nil, err
	}
	for _, v := range r.PostForm["reprise"] {
		if msg, part, ok := strings.Cut(v, ":"); ok {
			red.Reuses = append(red.Reuses, mail.Reuse{Msg: msg, Part: part})
		}
	}
	source := r.PostFormValue("corps")
	if source == "" {
		source = paragraphsHTML(strings.Split(strings.ReplaceAll(r.PostFormValue("texte"), "\r\n", "\n"), "\n\n"))
	}
	red.HTML = sanitize(policySend, source)
	red.Text = inText(red.HTML)
	s.completeSender(r.Context(), red)
	return red, nil
}

func paragraphsHTML(ps []string) string {
	var b strings.Builder
	for _, p := range ps {
		if p = strings.TrimSpace(p); p != "" {
			b.WriteString("<p>" + strings.ReplaceAll(html.EscapeString(p), "\n", "<br>") + "</p>")
		}
	}
	return b.String()
}

// dateAbsolute: a quotation is read later, « aujourd'hui » would no longer make sense in it.
func dateAbsolute(t time.Time) string {
	return t.Format("2") + " " + monthLong[t.Month()-1] + " " + t.Format("2006") + " à " + t.Format("15:04")
}

// quote writes the quoted text of a reply.
func quote(s *Server, m *mail.Message) string {
	body := paragraphsHTML(append(slices.Clone(m.Paragraphs), m.Quoted...))
	if m.HTML != "" {
		body = sanitize(policyCompose, m.HTML)
	}
	return "<p>Le " + dateAbsolute(m.Date) + ", " + html.EscapeString(m.ReplyTo.Label()) + " a écrit :</p><blockquote>" + body + "</blockquote>"
}

// header writes the header of a forward.
func header(s *Server, m *mail.Message) string {
	var b strings.Builder
	b.WriteString("<p>----- Mail transféré -----<br>De : " + html.EscapeString(m.ReplyTo.Label()) + " &lt;" + html.EscapeString(m.ReplyTo.Email) + "&gt;<br>")
	b.WriteString("Date : " + dateAbsolute(m.Date) + "<br>Objet : " + html.EscapeString(m.Subject) + "<br>À : " + html.EscapeString(m.To) + "</p>")
	if m.HTML != "" {
		b.WriteString(sanitize(policyCompose, m.HTML))
	} else {
		b.WriteString(paragraphsHTML(append(slices.Clone(m.Paragraphs), m.Quoted...)))
	}
	return b.String()
}

// withoutMe removes the account from the recipients of a reply to all.
func withoutMe(l []mail.Address, me string, already map[string]bool) []mail.Address {
	var out []mail.Address
	for _, a := range l {
		lookupKey := strings.ToLower(a.Email)
		if lookupKey == strings.ToLower(me) || already[lookupKey] {
			continue
		}
		already[lookupKey] = true
		out = append(out, a)
	}
	return out
}

// rowEmpty opens the editor: a <div>, because a list cannot live in a <p>.
const rowEmpty = "<div><br></div>"

func prefix(subject, prefix string) string {
	bottom := strings.ToLower(strings.TrimSpace(subject))
	for _, p := range []string{"re:", "fwd:", "fw:", "tr:"} {
		if strings.HasPrefix(bottom, p) {
			if p == strings.ToLower(prefix) {
				return subject
			}
			break
		}
	}
	return prefix + " " + subject
}

func newToken() string { return newCSRFRaw() }

// prepare builds the requested composition: new message, reply, reply to all, forward
// or resuming a draft.
// dossier is where a new message is written from.
func (s *Server) prepare(ctx context.Context, me, kind, msgID, recipient, folder string) (*ComposeView, error) {
	v := &ComposeView{Title: "Nouveau message", Token: newToken()}
	senders, err := s.store.Senders(ctx)
	if err != nil {
		s.log.Warn("expéditeurs", "err", err)
	}
	signatures, err := s.store.Signatures(ctx)
	if err != nil {
		s.log.Warn("signatures", "err", err)
	}
	for _, sig := range signatures {
		v.Signatures = append(v.Signatures, SignatureBlock{sig.ID, template.HTML(sanitize(policySignature, sig.HTML))})
	}
	// signatureOf gives the block to open with, and marks which signature each choice brings.
	signatureOf := func(chosen *mail.Sender, replying bool) string {
		if len(senders) > 1 {
			for _, e := range senders {
				o := SenderOption{Value: valueSender(e), Label: senderLabel(e)}
				if e.Persona != nil {
					o.SignatureID = e.Persona.SignatureID
					if replying {
						o.SignatureID = e.Persona.ReplySignatureID
					}
				}
				v.Senders = append(v.Senders, o)
			}
		}
		if chosen == nil {
			if len(senders) == 0 {
				return ""
			}
			chosen = &senders[0]
		}
		v.From = valueSender(*chosen)
		if chosen.Persona == nil {
			return ""
		}
		id := chosen.Persona.SignatureID
		if replying {
			id = chosen.Persona.ReplySignatureID
		}
		i := slices.IndexFunc(v.Signatures, func(b SignatureBlock) bool { return b.ID == id })
		if i < 0 {
			return ""
		}
		return `<div class="signature">` + string(v.Signatures[i].HTML) + `</div>`
	}
	if recipient != "" {
		v.To = []mail.Address{readAddress(recipient)}
	}
	if msgID == "" {
		v.Body = template.HTML(rowEmpty + signatureOf(senderInFolder(senders, s.folderChain(ctx, senders, folder)), false))
		return v, nil
	}
	m, err := s.store.Message(ctx, msgID)
	if err != nil {
		return nil, err
	}
	signature := signatureOf(senderFor(m, senders, s.folderChain(ctx, senders, m.FolderID)), kind != "brouillon")
	switch kind {
	case "brouillon":
		v.Title, v.ID, v.To, v.Cc, v.Subject = "Brouillon", m.ID, m.ListTo, m.ListCc, m.Subject
		body := paragraphsHTML(m.Paragraphs)
		if m.HTML != "" {
			body = sanitize(policyDraft, m.HTML)
		}
		v.Body = template.HTML(body)
		v.Attachments = reuses(m)
	case "f":
		v.Title, v.Origin, v.ReplyType, v.Subject = "Transférer", m.ID, "w", prefix(m.Subject, "Fwd:")
		v.Body = template.HTML(rowEmpty + signature + header(s, m))
		v.Attachments = reuses(m)
	default:
		v.Title, v.Origin, v.ReplyType, v.InReplyTo, v.Subject = "Répondre", m.ID, "r", m.MessageID, prefix(m.Subject, "Re:")
		v.To = m.Recipients(me)
		if kind == "a" {
			v.Title = "Répondre à tous"
			already := map[string]bool{strings.ToLower(m.ReplyTo.Email): true}
			if strings.EqualFold(m.ReplyTo.Email, me) {
				already = map[string]bool{}
			} else {
				v.To = append(v.To, withoutMe(m.ListTo, me, already)...)
			}
			v.Cc = withoutMe(m.ListCc, me, already)
		}
		v.Body = template.HTML(rowEmpty + signature + quote(s, m))
	}
	return v, nil
}

func reuses(m *mail.Message) []AttachmentView {
	var out []AttachmentView
	for _, a := range m.Attachments {
		out = append(out, AttachmentView{Name: a.Name, Size: a.Size, Ext: a.Ext, Reuse: m.ID + ":" + a.Part})
	}
	return out
}

// newItem opens the compose panel: the fragment for htmx, or the whole page with the panel open.
func (s *Server) newItem(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	red, err := s.prepare(r.Context(), s.account(r), q.Get("type"), q.Get("m"), q.Get("a"), q.Get("d"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	red.CSRF = tokenCSRF(w, r)
	for _, a := range q["a"][min(1, len(q["a"])):] { // write to a whole group
		red.To = append(red.To, readAddress(a))
	}
	if id := q.Get("fichier"); id != "" {
		f, err := s.store.File(r.Context(), id)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		red.Subject = f.Name
		red.Attachments = append(red.Attachments, AttachmentView{Name: f.Name, Size: mail.Size(f.Size), Ext: f.Ext(), Document: f.ID})
	}
	if r.Header.Get("HX-Request") == "true" {
		s.render(w, "redaction", red)
		return
	}
	v := s.view(w, r)
	v.Folder, v.Compose = mail.Folder{ID: "2"}, red
	if err := s.autocomplete(r.Context(), &v); err != nil {
		s.failure(w, r, err)
		return
	}
	s.loadInfo(r.Context(), &v)
	s.render(w, "page", v)
}

// verifyWrite applies what holds for every write of the composition.
func (s *Server) verifyWrite(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return false
	}
	return true
}

func (s *Server) refusalCompose(w http.ResponseWriter, r *http.Request, err error) {
	var ea errAddress
	if errors.As(err, &ea) {
		http.Error(w, ea.Error(), http.StatusUnprocessableEntity)
		return
	}
	s.failure(w, r, err)
}

// save writes the draft, and answers its identifier and the time, for the displayed state.
func (s *Server) save(w http.ResponseWriter, r *http.Request) {
	if !s.verifyWrite(w, r) {
		return
	}
	red, err := s.composeOfForm(r)
	if err != nil {
		s.refusalCompose(w, r, err)
		return
	}
	if r.PostFormValue("quand") != "" {
		t, err := time.ParseInLocation("2006-01-02T15:04", r.PostFormValue("quand"), s.now().Location())
		if err != nil || !t.After(s.now()) {
			http.Error(w, "date d'envoi invalide", http.StatusUnprocessableEntity)
			return
		}
		red.Send = t
	}
	id, err := s.store.Save(r.Context(), red)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "heure": s.now().Format("15:04")})
}

// submit sends the message.
func (s *Server) submit(w http.ResponseWriter, r *http.Request) {
	if !s.verifyWrite(w, r) {
		return
	}
	red, err := s.composeOfForm(r)
	if err != nil {
		s.refusalCompose(w, r, err)
		return
	}
	if !red.Recipients() {
		http.Error(w, "aucun destinataire", http.StatusUnprocessableEntity)
		return
	}
	if err := s.store.Send(r.Context(), red); err != nil {
		s.failure(w, r, err)
		return
	}
	if r.Header.Get("HX-Request") == "" && r.Header.Get("X-Front") == "" {
		http.Redirect(w, r, s.prefix+"/", http.StatusSeeOther) // ordinary form, without JavaScript
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// quick sends the quick reply of the reading panel: text, added to a prepared reply like the
// others.
func (s *Server) quick(w http.ResponseWriter, r *http.Request) {
	if !s.verifyWrite(w, r) {
		return
	}
	text := strings.TrimSpace(r.PostFormValue("texte"))
	if text == "" {
		http.Error(w, "message vide", http.StatusUnprocessableEntity)
		return
	}
	me := s.account(r)
	v, err := s.prepare(r.Context(), me, r.PostFormValue("type"), r.PostFormValue("m"), "", "")
	if err != nil {
		s.failure(w, r, err)
		return
	}
	body := sanitize(policySend, paragraphsHTML(strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n"))+string(v.Body))
	red := &mail.Compose{Me: me, Token: r.PostFormValue("jeton"), To: v.To, Cc: v.Cc, Subject: v.Subject, HTML: body, Text: inText(body),
		Origin: v.Origin, ReplyType: v.ReplyType, InReplyTo: v.InReplyTo}
	// As in the composer, a choice exists only when there are several senders. The body already
	// carries the signature of the one chosen: it must leave from that address.
	if len(v.Senders) > 0 {
		red.From = readSender(v.From, me)
	}
	if err := s.realSender(r.Context(), red); err != nil {
		s.failure(w, r, err)
		return
	}
	s.completeSender(r.Context(), red)
	if err := s.store.Send(r.Context(), red); err != nil {
		s.failure(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// abandon discards the draft.
func (s *Server) abandon(w http.ResponseWriter, r *http.Request) {
	if !s.verifyWrite(w, r) {
		return
	}
	if id := r.PostFormValue("id"); id != "" {
		if err := s.store.Abandon(r.Context(), id); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// contacts answers the recipient completion.
func (s *Server) contacts(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	var list []mail.Address
	if q != "" {
		var err error
		if list, err = s.store.Contacts(r.Context(), q); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	s.render(w, "suggestions", list[:min(len(list), 8)])
}

// attach passes a file on to Zimbra as it is received: the front keeps nothing of it.
func (s *Server) attach(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	name := r.URL.Query().Get("nom")
	aid, err := s.store.Upload(r.Context(), name, r.Header.Get("Content-Type"), r.Body)
	switch {
	case errors.Is(err, mail.ErrTooLarge):
		http.Error(w, "fichier trop volumineux", http.StatusRequestEntityTooLarge)
		return
	case err != nil:
		s.failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"aid": aid})
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"html"
	"html/template"
	"maps"
	"net/http"
	netmail "net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	nethtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/blocks"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// AttachmentView is an attachment of the message in progress.
type AttachmentView struct {
	Name, Size, Ext string
	Reuse           string // the « reprise » field: see reuseOfForm
	Document        string // id of a file from the Files module
	Message         string // id of a message attached whole (a forward as attachment)
	Contact         string // id of a contact attached as a vCard
	Card            bool   // that contact is the signature's card: it follows the signature
}

// ComposeView is what the compose panel receives.
type ComposeView struct {
	Title       string
	Unschedule  bool   // a scheduled draft opened to cancel its sending: the form saves it at once, without a time
	Domain      string // the account's: the right side of the Content-IDs of the images pasted
	CSRF        string
	ID          string
	Token       string
	Origin      string
	TrashAfter  string // a proposal received, declined by this reply: it goes to the trash once sent
	ReplyType   string
	InReplyTo   string
	To, Cc, Bcc []mail.Address
	// BccIdentity: the addresses the identity written from copies each message to, put on a new composition. They are shown apart from
	// Bcc so that the page takes them away again when the sender changes, and never the ones the writer typed.
	BccIdentity []mail.Address
	Subject     string
	Body        template.HTML
	Plain       bool        // written in plain text: Text fills the editor, Body stays empty
	Direction   bool        // the bar offers the writing direction (mail.Info.DirectionButtons)
	Font        composeFont // the account's, which the editor shows and the message leaves in
	Reminder    bool        // ask before sending about a forgotten attachment (mail.Info.AttachmentReminder)
	Text        string      // the plain-text editor's content
	Attachments []AttachmentView
	Inline      []string       // body images of a forwarded message, one hidden field each (inlineOf)
	Senders     []SenderOption // more than one: the panel offers a choice
	From        string         // the one chosen from the start
	Signatures  []SignatureBlock
	// The account may ask for read receipts, and this message asks for one: from the preference,
	// or as the draft was saved.
	ReceiptOffered, Receipt bool
	// The class of service offers a priority (mail.Info.Priority); a draft keeps its own.
	PriorityOffered bool
	Importance      mail.Importance
	Notice          string // what the panel says before writing: who can open a file's link (fichier_lien.go)
	// ArchiveOffered: a reply or a forward of a message of the account, whose conversation
	// « Envoyer et archiver » may archive; SendArchive: that is the main button (mail.FrontPrefs).
	ArchiveOffered, SendArchive bool
	// Held is how many seconds the source holds a message sent, for it to be taken back: the composer sends at once and offers the
	// undo. Zero: the browser holds it (the source holds none).
	Held int
}

// SenderOption is a choice of the composer's From list.
type SenderOption struct {
	Value, Label, SignatureID string
	Bcc                       string // the addresses of the identity's copy, separated by commas
}

// SignatureBlock is a signature the composer can put in when the From choice changes.
type SignatureBlock struct {
	ID   string
	HTML template.HTML
	Text string // the same in plain text, « -- » first
	Card string // the contact whose card goes with it, as a vCard (mail.Signature.ContactID)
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

func senderLabel(l *i18n.Lang, e mail.Sender) string {
	label := e.Email
	if e.Name != "" {
		label = e.Name + " <" + e.Email + ">"
	}
	switch {
	case e.Delegate:
		label = l.Tf("%s (on my behalf)", label)
	case e.Persona != nil && !e.Persona.Default && e.Persona.Name != "":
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

// errSender: the form names a sender that the server does not list for the account.
type errSender struct{ value string }

func (e errSender) Error() string { return "sender address not allowed: " + e.value }

// checkSender settles who sends, from the server alone: the account and the addresses it may send
// from come from Zimbra (GetInfo: the account, its aliases, zimbraAllowFromAddress), its personas
// and delegations too (Senders). The form only says which of them was chosen, and the cookie
// nothing: it is the browser's. A From that the server does not list is refused here, before
// anything reaches Zimbra. Call it after completeSender, which puts a persona's stored address.
func (s *Server) checkSender(ctx context.Context, red *mail.Compose) error {
	addresses, err := s.store.SendAddresses(ctx)
	if err != nil {
		return err
	}
	if len(addresses.Addresses) == 0 || addresses.Addresses[0] == "" {
		return errors.New("account unknown to the server")
	}
	red.Me = addresses.Addresses[0]
	f := red.From
	switch {
	case f == nil, f.Persona != nil: // the account's default, or a persona as stored
		return nil
	case !f.Delegate && strings.EqualFold(f.Email, red.Me):
		red.From = nil
		return nil
	case !f.Delegate && (addresses.Any || slices.ContainsFunc(addresses.Addresses, func(a string) bool { return strings.EqualFold(a, f.Email) })):
		return nil
	}
	// Someone else's address: only as the server delegates it, send as or on behalf of.
	senders, err := s.store.Senders(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(senders, func(e mail.Sender) bool {
		return e.Persona == nil && e.Delegate == f.Delegate && strings.EqualFold(e.Email, f.Email)
	})
	if i < 0 {
		return errSender{f.Email}
	}
	f.Email, f.Name = senders[i].Email, senders[i].Name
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

func (e errAddress) Error() string { return "unreadable address: " + e.value }

// policySend cleans what the editor produces: what goes out to the recipients is as clean as what
// we agree to read. Remote images remain: they come from the quoted text.
var policySend = lecture.Policy(true)

var blockTags = map[string]bool{"p": true, "div": true, "li": true, "tr": true, "h1": true, "h2": true, "h3": true, "h4": true,
	"h5": true, "h6": true, "blockquote": true}

// textOfTokens is the text of a message too large to be read as a tree: its text, a line break at each block.
func textOfTokens(source string) string {
	z := nethtml.NewTokenizer(strings.NewReader(source))
	var b strings.Builder
	for {
		tt := z.Next()
		switch tt {
		case nethtml.ErrorToken:
			return strings.TrimSpace(b.String())
		case nethtml.TextToken:
			b.Write(z.Text())
		case nethtml.StartTagToken, nethtml.EndTagToken, nethtml.SelfClosingTagToken:
			name, _ := z.TagName()
			if string(name) == "br" || tt != nethtml.StartTagToken && blockTags[string(name)] {
				b.WriteByte('\n')
			}
		}
	}
}

// inText produces the text version of an HTML message: paragraphs, lists, and the quoted text
// prefixed with « > ».
func inText(source string) string {
	doc, err := nethtml.Parse(strings.NewReader(source))
	if err != nil {
		return textOfTokens(source)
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
			// The signature delimiter of plain-text mail, which mail readers recognize.
			if n.DataAtom == atom.Div && hasClass(n, "signature") {
				jump()
				b.WriteString(prefix + "-- \n")
			}
			switch n.DataAtom {
			case atom.Br:
				if s := b.String(); s == "" || strings.HasSuffix(s, "\n") {
					b.WriteString(prefix)
				}
				b.WriteByte('\n')
				return
			case atom.Style, atom.Script, atom.Head:
				return
			case atom.Img:
				// An image is not text: in the signature, it leaves nothing in the text version, not even its alt.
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
		if strings.HasSuffix(rows[i], "-- ") && strings.Trim(strings.TrimSuffix(rows[i], "-- "), "> ") == "" {
			continue // « -- », quoted or not, keeps its space
		}
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	return strings.TrimSpace(strings.Join(rows, "\n"))
}

func hasClass(n *nethtml.Node, name string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" && slices.Contains(strings.Fields(a.Val), name) {
			return true
		}
	}
	return false
}

// quotedText prefixes every row with « > », as plain-text replies do. A row already quoted
// becomes « > > », and an empty row « > » with no trailing space.
func quotedText(text string) string { return quotedWith(text, ">") }

// quotedWith is quotedText with the account's prefix (mail.Info.QuotePrefix).
func quotedWith(text, prefix string) string {
	rows := strings.Split(text, "\n")
	for i, r := range rows {
		if r == "" {
			rows[i] = prefix
		} else {
			rows[i] = prefix + " " + r
		}
	}
	return strings.Join(rows, "\n")
}

// originalText is the text of the message being answered: its HTML turned into text, or its
// plain-text paragraphs.
func originalText(m *mail.Message) string {
	if m.HTML != "" {
		return inText(sanitize(lecture.PolicyCompose, m.HTML))
	}
	return strings.Join(append(slices.Clone(m.Paragraphs), m.Quoted...), "\n\n")
}

// plainBody reads the plain-text editor: line ends of the browser, no blank rows around. Inner
// spaces stay, the « -- » delimiter's included.
func plainBody(s string) string {
	return strings.Trim(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

// composeOfForm reads the panel's form.
func (s *Server) composeOfForm(r *http.Request) (*mail.Compose, error) {
	if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		return nil, err
	}
	var err error
	// The account is not known yet: checkSender reads it from the server, at the end.
	red := &mail.Compose{From: readSender(r.PostFormValue("de"), ""), ID: r.PostFormValue("id"), Token: r.PostFormValue("jeton"), Subject: strings.TrimSpace(r.PostFormValue("objet")),
		Origin: r.PostFormValue("origine"), ReplyType: r.PostFormValue("rt"), InReplyTo: r.PostFormValue("irt"), Attachments: r.PostForm["pj"], Documents: r.PostForm["document"], Messages: r.PostForm["message"],
		Contacts: r.PostForm["contact"], Receipt: r.PostFormValue("accuse") == "1"}
	// A priority only where the class of service offers one, as in Classic's composer.
	if red.Importance = mail.ReadImportance(r.PostFormValue("priorite")); red.Importance != mail.ImportanceNormal {
		if info, err := s.store.Info(r.Context()); err != nil || !info.Priority {
			red.Importance = mail.ImportanceNormal
		}
	}
	if len(red.Messages) > maxForwarded || len(red.Contacts) > maxForwarded || len(red.Documents) > maxForwarded {
		return nil, requestError(lang(r).T(tooManyForwarded))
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
		if x, ok := reuseOfForm(v); ok {
			red.Reuses = append(red.Reuses, x)
		}
	}
	if r.PostFormValue("format") == formatText {
		red.Plain, red.Text = true, plainBody(r.PostFormValue("texte"))
	} else {
		source := r.PostFormValue("corps")
		if source == "" {
			source = paragraphsHTML(strings.Split(strings.ReplaceAll(r.PostFormValue("texte"), "\r\n", "\n"), "\n\n"))
		}
		var inline []mail.InlineReuse
		var images []mail.InlineUpload
		source, inline = s.inlineOfForm(r.PostForm[inlineField], source)
		_, domain, _ := strings.Cut(s.account(r), "@")
		source, images = s.imagesInMessage(mail.WithMessageFile(r.Context()), source, domain) // its images are files of this message
		red.HTML = sanitize(policySend, source)
		red.Text = inText(red.HTML)
		red.Inline = stillCalled(inline, red.HTML)
		red.Images = append(imagesOfForm(r.PostForm[imageField], red.HTML), uploadsCalled(images, red.HTML)...)
	}
	// Every identifier the message carries, whatever it attaches: parts, mails, files, contacts, images.
	carried := slices.Concat(reusedIDs(red.Reuses), red.Messages, red.Documents, red.Contacts)
	for _, x := range red.Inline {
		carried = append(carried, x.Msg)
	}
	if !s.reusesShown(r, carried) {
		return nil, requestError(reusePrivate)
	}
	if err := s.currentParts(r.Context(), red); err != nil {
		return nil, err
	}
	s.completeSender(r.Context(), red)
	if err := s.checkSender(r.Context(), red); err != nil {
		return nil, err
	}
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
func dateAbsolute(l *i18n.Lang, t time.Time) string {
	return l.Tf("%s %s %s at %s", t.Format("2"), monthName(l, t.Month()), t.Format("2006"), t.Format("15:04"))
}

// quoting is how prepare includes the message a reply or a forward answers: the account's
// preference (mail.Quoting), the prefix of a quoted row in plain text, and which of the two it is.
type quoting struct {
	mail.Quoting
	prefix  string
	forward bool
}

// sender is who wrote the message, for the « a écrit » line and the quoted headers, as Classic
// takes it (the From, not the Reply-To).
func sender(m *mail.Message) mail.Address { return mail.Address{Name: m.From, Email: m.Email} }

// addressesShown writes addresses as Classic quotes them: « Name <address> », comma-separated.
func addressesShown(l []mail.Address) string {
	out := make([]string, 0, len(l))
	for _, a := range l {
		switch {
		case a.Email == "":
			out = append(out, a.Name)
		case a.Name == "" || a.Name == a.Email:
			out = append(out, a.Email)
		default:
			out = append(out, a.Name+" <"+a.Email+">")
		}
	}
	return strings.Join(out, ", ")
}

// quotedRows are Classic's quoted headers (ZmComposeView.QUOTED_HDRS), in its order and with its
// words; an empty one is left out.
func quotedRows(l *i18n.Lang, m *mail.Message) [][2]string {
	var rows [][2]string
	for _, r := range [][2]string{{l.T("From|quoted header"), addressesShown([]mail.Address{sender(m)})}, {l.T("To|quoted header"), addressesShown(m.ListTo)},
		{l.T("Cc|quoted header"), addressesShown(m.ListCc)}, {l.T("Sent|quoted header"), dateAbsolute(l, m.Date)}, {l.T("Subject|quoted header"), m.Subject}} {
		if r[1] != "" {
			rows = append(rows, r)
		}
	}
	return rows
}

// attributionOf is the line above a quote without its headers.
func attributionOf(l *i18n.Lang, m *mail.Message) string {
	return l.Tf("On %s, %s wrote:", dateAbsolute(l, m.Date), sender(m).Label())
}

// divider opens the quoted headers: Classic's <hr id="zwchr"> above a reply's, which mail clients
// recognize as the start of a quote, and a line that says so above a forward's, which stays
// whole when read.
func (q quoting) divider(l *i18n.Lang, htmlMode bool) string {
	switch {
	case q.forward && htmlMode:
		return "<p>" + html.EscapeString(l.T("----- Forwarded message -----")) + "</p>"
	case q.forward:
		return l.T("----- Forwarded message -----")
	case htmlMode:
		return `<hr id="zwchr">`
	}
	return l.T("----- Original message -----")
}

// ownHTML is what a message wrote itself: what comes before its quote (quotedStart), the whole of
// it when there is none.
func ownHTML(ctx context.Context, source string) string {
	body := lecture.ParseBody(source)
	if body == nil {
		return source
	}
	start := lecture.QuotedStart(ctx, body)
	if start == nil {
		return source
	}
	for n := start; n != nil; {
		next := n.NextSibling
		n.Parent.RemoveChild(n)
		n = next
	}
	out, err := lecture.RenderChildren(body)
	if err != nil {
		return source
	}
	return out
}

// bodyHTML is the text included. A reply's goes without the signatures and images that trimQuote
// leaves out; original is the message as it was sent (originalHTML), or empty: it only shows
// trimQuote where Classic's signatures were. « Le dernier mail » (QuoteSmart) is without what the
// message quotes itself. A forward's goes whole.
func (q quoting) bodyHTML(ctx context.Context, m *mail.Message, original string) string {
	paragraphs := append(slices.Clone(m.Paragraphs), m.Quoted...)
	if q.What == mail.QuoteSmart {
		paragraphs = m.Paragraphs
	}
	switch {
	case m.HTML == "":
		return paragraphsHTML(paragraphs)
	case q.forward:
		return sanitize(lecture.PolicyCompose, m.HTML)
	case q.What == mail.QuoteSmart:
		return sanitize(lecture.PolicyCompose, ownHTML(ctx, trimQuote(ctx, m.HTML, original)))
	}
	return sanitize(lecture.PolicyCompose, trimQuote(ctx, m.HTML, original))
}

// bodyText is bodyHTML in plain text; a reply's leaves out what follows its « -- » line
// (withoutSignature).
func (q quoting) bodyText(ctx context.Context, m *mail.Message, original string) string {
	if m.HTML == "" {
		if q.What == mail.QuoteSmart {
			return withoutSignature(strings.Join(m.Paragraphs, "\n\n"))
		}
		if q.forward {
			return originalText(m)
		}
		return withoutSignature(originalText(m))
	}
	text := inText(q.bodyHTML(ctx, m, original))
	if q.forward {
		return text
	}
	return withoutSignature(text)
}

// html writes the quote as Classic lays it out (ZmComposeView): under the headers, or the « a
// écrit » line; quoted (Prefix), the headers with the text in a <blockquote>.
func (q quoting) html(ctx context.Context, m *mail.Message, original string) string {
	l := i18n.From(ctx)
	inner := "<div>" + q.bodyHTML(ctx, m, original) + "</div>"
	if !q.Headers {
		if q.Prefix {
			inner = "<blockquote>" + inner + "</blockquote>"
		}
		return "<p>" + html.EscapeString(attributionOf(l, m)) + "</p>" + inner
	}
	var b strings.Builder
	b.WriteString("<p>")
	for i, r := range quotedRows(l, m) {
		if i > 0 {
			b.WriteString("<br>")
		}
		b.WriteString("<b>" + html.EscapeString(l.Tf("%s:", r[0])) + "</b> " + html.EscapeString(r[1]))
	}
	b.WriteString("</p>")
	inner = b.String() + inner
	if q.Prefix {
		inner = "<blockquote>" + inner + "</blockquote>"
	}
	return q.divider(l, true) + inner
}

// text is html in plain text: quoted, every row gets the account's prefix, the headers' too.
func (q quoting) text(ctx context.Context, m *mail.Message, original string) string {
	l := i18n.From(ctx)
	inner := q.bodyText(ctx, m, original)
	head := attributionOf(l, m)
	if q.Headers {
		var rows []string
		for _, r := range quotedRows(l, m) {
			rows = append(rows, l.Tf("%s: %s", r[0], r[1]))
		}
		head, inner = q.divider(l, false), strings.Join(rows, "\n")+"\n\n"+inner
	}
	if q.Prefix {
		inner = quotedWith(inner, cmp.Or(q.prefix, ">"))
	}
	return head + "\n" + inner
}

// maxSignatureRows is the most a signature takes after its « -- » line.
const maxSignatureRows = 10

// withoutSignature leaves out of a text what follows its last « -- » line (dash, dash, space: the
// delimiter of RFC 3676), the signature of the message answered, already in that message. Only
// the last such line, and only when what follows it is short: past maxSignatureRows rows, it more
// likely opens something else, and the text stays whole. So does a text that would be left
// empty. A « -- » already quoted (« > -- ») belongs to an older message: it is not that line.
func withoutSignature(text string) string {
	rows := strings.Split(text, "\n")
	i := len(rows) - 1
	for i >= 0 && rows[i] != "-- " {
		i--
	}
	if i < 0 {
		return text
	}
	after := strings.Split(strings.TrimRight(strings.Join(rows[i+1:], "\n"), " \n"), "\n")
	before := strings.TrimRight(strings.Join(rows[:i], "\n"), " \n")
	if len(after) > maxSignatureRows || strings.TrimSpace(before) == "" {
		return text
	}
	return before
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
	l := i18n.From(ctx)
	v := &ComposeView{Title: l.T("New message"), Token: newToken()}
	if _, d, _ := strings.Cut(me, "@"); hostSafe.MatchString(d) {
		v.Domain = strings.ToLower(d)
	}
	senders, err := s.store.Senders(ctx)
	if err != nil {
		s.log.Warn("senders", "err", err)
	}
	signatures, err := s.store.Signatures(ctx)
	if err != nil {
		s.log.Warn("signatures", "err", err)
	}
	for _, sig := range signatures {
		clean := s.shownImages(sanitize(lecture.PolicySignature, sig.HTML))
		v.Signatures = append(v.Signatures, SignatureBlock{ID: sig.ID, HTML: template.HTML(clean), Text: inText(`<div class="signature">` + clean + `</div>`), Card: sig.ContactID})
	}
	// The card of the signature opened with goes along, as Classic attaches it; a draft, or a
	// message edited as new, already carries it.
	card := ""
	withCard := func(v *ComposeView) *ComposeView {
		v.Held = s.heldSeconds(ctx)
		if kind != "brouillon" && kind != "copie" && kind != "copieconv" {
			v.BccIdentity = identityBcc(v, senders)
		}
		if card != "" && kind != "brouillon" && kind != "copie" {
			v.Attachments = append(v.Attachments, AttachmentView{Name: l.T("Business card.vcf"), Ext: "VCF", Contact: card, Card: true})
		}
		return v
	}
	// signatureOf gives the block to open with, and marks which signature each choice brings.
	signatureOf := func(chosen *mail.Sender, replying bool) string {
		if len(senders) > 1 {
			for _, e := range senders {
				o := SenderOption{Value: valueSender(e), Label: senderLabel(l, e)}
				if e.Persona != nil {
					o.Bcc = strings.Join(e.Persona.Bcc, ",")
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
		card = v.Signatures[i].Card
		return `<div class="signature">` + string(v.Signatures[i].HTML) + `</div>`
	}
	if recipient != "" {
		v.To = []mail.Address{readAddress(recipient)}
	}
	// The format comes from the account's preference, as in Classic. An unreadable preference
	// is not worth refusing the composer: HTML, as before.
	info, err := s.store.Info(ctx)
	if err != nil {
		s.log.Warn("composing preferences", "err", err)
		info.ReplyQuoting, info.ForwardQuoting = mail.ReadQuoting(""), mail.ReadForwardQuoting("") // the server's default
	}
	v.Plain = info.ComposeText
	v.Direction = info.DirectionButtons
	v.Font = fontOf(info)
	v.Reminder = info.AttachmentReminder || err != nil // Classic's zimlet is on by default
	v.PriorityOffered = info.Priority
	if policy, err := s.store.ReceiptPolicy(ctx); err != nil {
		s.log.Warn("read receipt preferences", "err", err)
	} else {
		v.ReceiptOffered, v.Receipt = policy.Enabled, policy.Enabled && policy.Request
	}
	// In plain text, the signature block becomes « -- » and its text (inText), above the quote.
	signatureText := func(block string) string {
		if block == "" {
			return ""
		}
		return inText(block) + "\n\n"
	}
	if msgID == "" {
		signature := signatureOf(senderInFolder(senders, s.folderChain(ctx, senders, folder)), false)
		v.Plain = v.Plain && !hasImage(signature) // an image only goes in HTML
		if v.Plain {
			v.Text = "\n\n" + strings.TrimSuffix(signatureText(signature), "\n\n")
		} else {
			v.Body = template.HTML(rowEmpty + signature)
		}
		return withCard(v), nil
	}
	if kind == "copieconv" {
		// « Send again » from a conversation: its latest message in the folder it is read from.
		last, err := s.mailInFolder(ctx, folder, msgID)
		if err != nil {
			return nil, err
		}
		kind, msgID = "copie", last.ID
	}
	if kind == "fconv" {
		v, err := s.forwardConversation(ctx, v, msgID, folder, senders, signatureOf, signatureText)
		if err != nil {
			return nil, err
		}
		return withCard(v), nil
	}
	m, err := s.store.Message(mail.WithBody(ctx), msgID)
	if err != nil {
		return nil, err
	}
	signature := signatureOf(senderFor(m, senders, s.folderChain(ctx, senders, m.FolderID)), kind != "brouillon" && kind != "copie")
	if kind == "f" && info.ForwardQuoting.What == mail.QuoteAttach {
		kind = "fpj" // Classic's « Transférer » forwards as an attachment when the account says so
	}
	// Above or below the quote, the signature; with no quote, as in a new message.
	around := func(quoteText, quoteHTML string) {
		switch {
		case v.Plain && quoteText == "":
			v.Text = "\n\n" + strings.TrimSuffix(signatureText(signature), "\n\n")
		case v.Plain && info.SignatureBelow:
			v.Text = "\n\n" + quoteText + signatureBelow(signatureText(signature))
		case v.Plain:
			v.Text = "\n\n" + signatureText(signature) + quoteText
		case info.SignatureBelow:
			v.Body = template.HTML(rowEmpty + quoteHTML + signature)
		default:
			v.Body = template.HTML(rowEmpty + signature + quoteHTML)
		}
	}
	if kind == "brouillon" || kind == "copie" {
		v.Plain = m.HTML == "" // a draft reopens as it was written, and so does a message edited as new
	} else {
		if info.ReplyInOriginalFormat && kind != "fpj" { // forwarded whole, nothing of it is written
			v.Plain = m.HTML == ""
		}
		v.Plain = v.Plain && !hasImage(signature) // an image only goes in HTML
	}
	switch kind {
	case "copie":
		// Classic's « Modifier comme nouveau »: the message reopens as a new draft, recipients,
		// subject, body and attachments, with nothing that ties it to the one it comes from.
		v.To, v.Cc, v.Bcc, v.Subject = m.ListTo, m.ListCc, m.ListBcc, m.Subject
		if v.Plain {
			v.Text = originalText(m)
		} else {
			body, inline := s.inlineOf(m, v.Font.unwrap(sanitize(lecture.PolicyDraft, m.HTML)))
			v.Body, v.Inline = template.HTML(body), inline
		}
		v.Attachments = reuses(m)
	case "fpj":
		// Forwarded as an attachment (Classic's FORWARD_ATT): the message goes whole, as a
		// message/rfc822 part; the text is the account's own, with its signature.
		v.Title, v.Origin, v.ReplyType, v.Subject = l.T("Forward"), m.ID, "w", prefix(m.Subject, "Fwd:")
		if v.Plain {
			v.Text = "\n\n" + strings.TrimSuffix(signatureText(signature), "\n\n")
		} else {
			v.Body = template.HTML(rowEmpty + signature)
		}
		v.Attachments = []AttachmentView{{Name: mail.EmlName(m.Subject), Ext: "EML", Message: m.ID}}
	case "brouillon":
		v.Title, v.ID, v.To, v.Cc, v.Bcc, v.Subject = l.T("Draft"), m.ID, m.ListTo, m.ListCc, m.ListBcc, m.Subject
		v.Receipt, v.Importance = len(m.ReceiptTo) > 0, m.Importance
		v.Origin, v.ReplyType, v.InReplyTo = m.Origin, m.OriginType, m.InReplyTo // what it answers or forwards, found again
		if v.Plain {
			v.Text = originalText(m)
		} else {
			// Its own body images, shown from the front and carried along as a forward's are.
			body, inline := s.inlineOf(m, v.Font.unwrap(sanitize(lecture.PolicyDraft, m.HTML)))
			v.Body, v.Inline = template.HTML(body), inline
		}
		v.Attachments = reuses(m)
	case "f":
		v.Title, v.Origin, v.ReplyType, v.Subject = l.T("Forward"), m.ID, "w", prefix(m.Subject, "Fwd:")
		q := quoting{Quoting: info.ForwardQuoting, prefix: info.QuotePrefix, forward: true}
		if v.Plain {
			around(q.text(ctx, m, ""), "")
		} else {
			forwarded, inline := s.inlineOf(m, q.html(ctx, m, ""))
			around("", forwarded)
			v.Inline = inline
		}
		v.Attachments = reuses(m)
	default:
		v.Title, v.Origin, v.ReplyType, v.InReplyTo, v.Subject = l.T("Reply"), m.ID, "r", m.MessageID, prefix(m.Subject, "Re:")
		v.To = m.Recipients(me)
		if kind == "a" {
			v.Title = l.T("Reply to all")
			already := map[string]bool{strings.ToLower(m.ReplyTo.Email): true}
			if strings.EqualFold(m.ReplyTo.Email, me) {
				already = map[string]bool{}
			} else {
				v.To = append(v.To, withoutMe(m.ListTo, me, already)...)
			}
			v.Cc = withoutMe(m.ListCc, me, already)
		}
		// What the account includes of the message answered, as Classic: nothing, the message itself
		// attached, or its text. For the text, one more read of the store; failing, it gives m.HTML
		// back, and the quote is made as without it. The signature goes above it, or below for the
		// account that says so, as Classic.
		switch q := (quoting{Quoting: info.ReplyQuoting, prefix: info.QuotePrefix}); q.What {
		case mail.QuoteBody, mail.QuoteSmart:
			original := s.originalHTML(ctx, msgID, m)
			if v.Plain {
				around(q.text(ctx, m, original), "")
			} else {
				around("", q.html(ctx, m, original))
			}
		case mail.QuoteAttach:
			v.Attachments = []AttachmentView{{Name: mail.EmlName(m.Subject), Ext: "EML", Message: m.ID}}
			fallthrough
		default:
			around("", "")
		}
		// Classic's « Refusé » on a proposal received (DECLINE_PROPOSAL): a reply to who proposed,
		// « Refusé - » before the subject; the proposal goes to the trash once it is sent.
		if kind == "refus" && m.Invitation != nil && m.Invitation.Method == "COUNTER" {
			v.Title, v.Subject, v.TrashAfter = l.T("Decline the proposal"), l.Tf("Refused - %s", m.Subject), m.ID
		}
	}
	// What it answers, when it is the account's own, may be archived with it (« Envoyer et archiver »).
	v.ArchiveOffered = archiveOffered(v.Origin, v.ReplyType)
	v.SendArchive = v.ArchiveOffered && frontOf(ctx).SendArchive
	return withCard(v), nil
}

// forwardConversation is Classic's « Transférer la conversation » (FORWARD_CONV): each message of
// the conversation, as the reading pane shows it in that folder, goes whole, as a message/rfc822
// part; drafts stay out. The text is the account's own, with its signature, as for a forward as
// attachment, and nothing ties the new message to one of them.
func (s *Server) forwardConversation(ctx context.Context, v *ComposeView, conv, folder string, senders []mail.Sender,
	signatureOf func(*mail.Sender, bool) string, signatureText func(string) string) (*ComposeView, error) {
	t, err := s.store.Thread(ctx, conv, folder)
	if err != nil {
		return nil, err
	}
	for _, m := range t.Messages {
		if !m.Draft {
			v.Attachments = append(v.Attachments, AttachmentView{Name: mail.EmlName(m.Subject), Ext: "EML", Message: m.ID})
		}
	}
	switch {
	case len(v.Attachments) == 0:
		return nil, mail.ErrNotFound // nothing but drafts: nothing to forward
	case len(v.Attachments) > maxForwarded:
		return nil, errTooLong(i18n.From(ctx).Tf("This conversation has %d messages: it cannot be forwarded at once, %d at most.", len(v.Attachments), maxForwarded))
	}
	last := t.Last()
	signature := signatureOf(senderFor(last, senders, s.folderChain(ctx, senders, last.FolderID)), true)
	v.Title, v.Subject = i18n.From(ctx).T("Forward the conversation"), prefix(t.Subject, "Fwd:")
	v.Plain = v.Plain && !hasImage(signature) // an image only goes in HTML
	if v.Plain {
		v.Text = "\n\n" + strings.TrimSuffix(signatureText(signature), "\n\n")
	} else {
		v.Body = template.HTML(rowEmpty + signature)
	}
	return v, nil
}

// maxForwarded bounds the mails attached whole to one message, as a conversation forwarded, and
// the contacts attached as vCards; the same bound as the attachments removed at once.
const maxForwarded = 100

var tooManyForwarded = i18n.Mark("One hundred mails, one hundred contacts and one hundred files, at most, as attachments of one message.")

// errTooLong is a conversation too long to forward at once: the composer says it, in its words.
type errTooLong string

func (e errTooLong) Error() string { return string(e) }

// hasImage says a block of HTML carries an image: a signature with a logo, which only goes in HTML.
func hasImage(block string) bool {
	return strings.Contains(strings.ToLower(block), "<img")
}

// signatureBelow puts a plain-text signature after the text answered, apart from it by a blank line.
func signatureBelow(text string) string {
	if text == "" {
		return ""
	}
	return "\n\n" + strings.TrimSuffix(text, "\n\n")
}

const formatText = "texte" // the « format » field of the composer: texte, or html

// formatSource is the composer's HTML source view coming back to the editor (docs/editeur-html.md).
const formatSource = "source"

// htmlOfText is the way back: paragraphs, and the « -- » paragraph as the composer's signature
// block, which the From choice can then replace.
func htmlOfText(text string) string {
	var b strings.Builder
	for i, p := range strings.Split(text, "\n\n") {
		if p == "" && i == 0 {
			b.WriteString(rowEmpty) // the empty row on top is where the person writes, above the signature
			continue
		}
		if rest, ok := strings.CutPrefix(p, "-- \n"); ok {
			b.WriteString(`<div class="signature">` + paragraphsHTML([]string{rest}) + `</div>`)
			continue
		}
		b.WriteString(paragraphsHTML([]string{p}))
	}
	return b.String()
}

// convertFormat turns the composer's content into the other format, when the person switches:
// the conversion is the one of the sent text (inText), so the two cannot disagree. The HTML
// source, edited by hand, goes back to the editor cleaned as a draft reopened is.
func (s *Server) convertFormat(w http.ResponseWriter, r *http.Request) {
	if !s.verifyWrite(w, r) {
		return
	}
	var out map[string]string
	switch r.PostFormValue("vers") {
	case formatText:
		text := inText(sanitize(policySend, r.PostFormValue("corps")))
		if strings.HasPrefix(text, "-- \n") {
			text = "\n\n" + text // the blank line above the signature stays: it is where the person writes
		}
		out = map[string]string{"texte": text}
	case formatSource:
		out = map[string]string{"html": sanitize(lecture.PolicyDraft, r.PostFormValue("corps"))}
	default:
		// The sanitizer takes an empty row away: the one on top, where the person writes, goes back after it.
		written := r.PostFormValue("texte")
		body := plainBody(written)
		if strings.HasPrefix(strings.ReplaceAll(written, "\r\n", "\n"), "\n\n") {
			body = "\n\n" + body // plainBody trims the blank line on top, which is the one the text starts with
		}
		h := htmlOfText(body)
		top := strings.HasPrefix(h, rowEmpty)
		h = sanitize(policySend, strings.TrimPrefix(h, rowEmpty))
		if top {
			h = rowEmpty + h
		}
		out = map[string]string{"html": h}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// Body images of a forwarded message. The composer shows them by their address on the front, a
// cid: meaning nothing to the browser; sent, they go back to cid:, and Zimbra copies each part
// into the new message with its Content-ID (InlineReuse). The forward thus calls the parts of the
// original, which do not change while it is being written; a draft reopened does not yet carry
// its own.

// inlineField names the hidden fields that carry them, one per image: m, p and c, the message,
// the part and the Content-ID, in the form of a query string.
const inlineField = "enligne"

// imageField carries an image pasted or inserted in the body: « a=upload&c=content-id ».
const imageField = "image"

// uploadID is what an upload identifier may be: Zimbra gives « uuid:uuid », the demo « depot-N ».
var uploadID = regexp.MustCompile(`^[A-Za-z0-9:_-]{1,200}$`)

// imagesOfForm reads the images pasted in the body, those it still calls: one removed from the
// text leaves its upload unused, and the server forgets it.
func imagesOfForm(fields []string, html string) []mail.InlineUpload {
	called := mail.CalledCIDs(html)
	var out []mail.InlineUpload
	seen := map[string]bool{}
	for _, v := range fields {
		q, err := url.ParseQuery(v)
		aid, cid := q.Get("a"), q.Get("c")
		if err != nil || !uploadID.MatchString(aid) || !contentID.MatchString(cid) || !called[cid] || seen[cid] {
			continue
		}
		seen[cid] = true
		out = append(out, mail.InlineUpload{Upload: aid, CID: cid})
	}
	return out
}

// contentID is what a Content-ID may hold here: it goes back into an attribute, and to the server.
var contentID = regexp.MustCompile(`^[^\s"'<>\\&]{1,250}$`)

// inlineOf shows in the composer the body images of m that body calls, and gives their fields.
func (s *Server) inlineOf(m *mail.Message, body string) (string, []string) {
	called := map[string]string{}
	for _, found := range sourceCID.FindAllStringSubmatch(body, -1) {
		cid := mail.DecodeCID(found[1])
		if part, ok := m.Inline[cid]; ok && contentID.MatchString(cid) {
			called[cid] = part
		}
	}
	if len(called) == 0 {
		return body, nil
	}
	fields := make([]string, 0, len(called))
	for _, cid := range slices.Sorted(maps.Keys(called)) {
		fields = append(fields, url.Values{"m": {m.ID}, "p": {called[cid]}, "c": {cid}}.Encode())
	}
	return linkImages(body, s.inlineLink(m.ID), called), fields
}

// inlineOfForm reads the fields of inlineOf, and puts each image's cid: back in source in place
// of the address it was shown from. A field the composer did not make is worth nothing more
// than a « reprise »: the server copies only what the session can read.
func (s *Server) inlineOfForm(fields []string, source string) (string, []mail.InlineReuse) {
	var out []mail.InlineReuse
	seen := map[string]bool{}
	cids := map[string]string{} // escaped message/part, as the address shows them → cid
	for _, v := range fields {
		q, err := url.ParseQuery(v)
		msg, part, cid := q.Get("m"), q.Get("p"), q.Get("c")
		if err != nil || msg == "" || part == "" || !contentID.MatchString(cid) || seen[cid] {
			continue
		}
		seen[cid] = true
		if key := url.PathEscape(msg) + "/" + url.PathEscape(part); cids[key] == "" {
			cids[key] = cid
		}
		out = append(out, mail.InlineReuse{Reuse: mail.Reuse{Msg: msg, Part: part}, CID: cid})
	}
	if len(cids) == 0 {
		return source, out
	}
	// One pass over the body, whatever the number of images. A page opened before the frame showed
	// it from the message's own path.
	shown := regexp.MustCompile(`src="` + regexp.QuoteMeta(s.prefix) + `(?:/enligne/|/d/[^/"]+/m/[^/"]+/msg/)([^/"]+)/pj/([^/"]+)"`)
	source = shown.ReplaceAllStringFunc(source, func(m string) string {
		g := shown.FindStringSubmatch(m)
		if cid := cids[g[1]+"/"+g[2]]; cid != "" {
			return `src="cid:` + cid + `"`
		}
		return m
	})
	return source, out
}

// currentParts names the draft's own parts by the number they have now. SaveDraft rebuilds the
// draft's tree (ParseMimeMessage) and keeps its identifier: its parts are numbered anew at each
// write, and the part the composer was opened with may name another one, or none. An attachment
// removed moves up those after it, and the next write would ask for a part the draft no longer
// has. The draft is read again just before: a body image is found by its Content-ID, which is
// copied with the part (attachUpload), an attachment by its name and size, as it has none. One
// the draft no longer has is left out, as an image removed would be. Parts of another message,
// the one forwarded, do not change.
func (s *Server) currentParts(ctx context.Context, red *mail.Compose) error {
	own := func(x mail.Reuse) bool { return red.ID != "" && x.Msg == red.ID }
	if !slices.ContainsFunc(red.Inline, func(i mail.InlineReuse) bool { return own(i.Reuse) }) &&
		!slices.ContainsFunc(red.Reuses, func(x mail.Reuse) bool { return own(x) && x.Name != "" }) {
		return nil
	}
	draft, err := s.store.Message(ctx, red.ID)
	if err != nil {
		return err
	}
	inline := red.Inline[:0]
	for _, i := range red.Inline {
		if own(i.Reuse) {
			part, ok := draft.Inline[i.CID]
			if !ok {
				s.log.Warn("draft: image not found", "cid", i.CID)
				continue
			}
			i.Part = part
		}
		inline = append(inline, i)
	}
	red.Inline = inline
	taken := map[string]bool{}
	reuses := red.Reuses[:0]
	for _, x := range red.Reuses {
		if own(x) && x.Name != "" { // a page of an earlier version gives the part alone
			a, ok := sameAttachment(draft.Attachments, x, taken)
			if !ok {
				s.log.Warn("draft: attachment not found", "part", x.Part)
				continue
			}
			x.Part, taken[a.Part] = a.Part, true
		}
		reuses = append(reuses, x)
	}
	red.Reuses = reuses
	return nil
}

// sameAttachment finds among the attachments not taken yet the one x was shown as: same name,
// then, among those that share it, same size, then same part.
func sameAttachment(attachments []mail.Attachment, x mail.Reuse, taken map[string]bool) (mail.Attachment, bool) {
	var found mail.Attachment
	best := -1
	for _, a := range attachments {
		if taken[a.Part] || a.Name != x.Name {
			continue
		}
		score := 0
		if a.Size == x.Size {
			score += 2
		}
		if a.Part == x.Part {
			score++
		}
		if score > best {
			found, best = a, score
		}
	}
	return found, best >= 0
}

// stillCalled keeps the images that the cleaned body still calls: one removed in the editor does
// not leave with the message.
// uploadsCalled keeps the images the sanitized body still calls.
func uploadsCalled(images []mail.InlineUpload, propre string) []mail.InlineUpload {
	called := mail.CalledCIDs(propre)
	return slices.DeleteFunc(images, func(i mail.InlineUpload) bool { return !called[i.CID] })
}

func stillCalled(inline []mail.InlineReuse, propre string) []mail.InlineReuse {
	called := mail.CalledCIDs(propre)
	return slices.DeleteFunc(inline, func(i mail.InlineReuse) bool { return !called[i.CID] })
}

// reuseOfForm reads a « reprise » field: m, p, n and s in the form of a query string, the message,
// the part, and the name and size the part was shown with. A page of an earlier version sends
// « message:part ».
func reuseOfForm(v string) (mail.Reuse, bool) {
	if q, err := url.ParseQuery(v); err == nil && q.Get("m") != "" && q.Get("p") != "" {
		return mail.Reuse{Msg: q.Get("m"), Part: q.Get("p"), Name: q.Get("n"), Size: q.Get("s")}, true
	}
	msg, part, ok := strings.Cut(v, ":")
	return mail.Reuse{Msg: msg, Part: part}, ok && msg != "" && part != ""
}

func reuses(m *mail.Message) []AttachmentView {
	var out []AttachmentView
	for _, a := range m.Attachments {
		out = append(out, AttachmentView{Name: a.Name, Size: a.Size, Ext: a.Ext, Reuse: url.Values{"m": {m.ID}, "p": {a.Part}, "n": {a.Name}, "s": {a.Size}}.Encode()})
	}
	return out
}

// newItem opens the compose panel: the fragment for htmx, or the whole page with the panel open.
func (s *Server) newItem(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	lead := "" // the text a plugin proposed for a reply: above the quotation
	// Several recipients chosen in a list (the contacts' selection): they come in the body, never in
	// the address, which an access log keeps.
	if r.Method == http.MethodPost {
		if !verifyCSRF(r) {
			http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
			return
		}
		q = url.Values{"a": r.PostForm["a"]}
		if r.PostFormValue("reponse") == "1" {
			// A reply a plugin proposed (the proposal block): the text comes in the body, and the user sends it themselves.
			q = url.Values{"type": {"r"}, "m": {r.PostFormValue("m")}}
			lead = r.PostFormValue("texte")
			if !blocks.UserText(lead, blocks.MaxMarkdown) || !blocks.ValidID(q.Get("m")) {
				http.Error(w, lang(r).T("This request is not understood."), http.StatusBadRequest)
				return
			}
		}
	}
	red, err := s.prepare(r.Context(), s.account(r), q.Get("type"), q.Get("m"), q.Get("a"), q.Get("d"))
	var tooLong errTooLong
	if errors.As(err, &tooLong) {
		s.refuse(w, r, string(tooLong))
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	red.CSRF = tokenCSRF(w, r)
	if lead != "" {
		if red.Plain {
			red.Text = lead + "\n\n" + strings.TrimLeft(red.Text, "\n")
		} else {
			red.Body = template.HTML(paragraphsHTML(strings.Split(lead, "\n\n"))) + red.Body
		}
	}
	// An opening that writes: only a request of the page itself (its token in the header, which htmx
	// adds), never a link followed from elsewhere.
	red.Unschedule = r.Method == http.MethodGet && q.Get("type") == "brouillon" && q.Get("annuler") == "1" && verifyCSRF(r)
	if id := q.Get("rdv"); id != "" && q.Get("m") == "" { // about an event (rdv_ecrire.go)
		if err := s.aboutEvent(r.Context(), red, id, q.Get("o"), q.Get("tous") == "1", s.account(r)); err != nil {
			s.failure(w, r, err)
			return
		}
	}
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
		red.Attachments = append(red.Attachments, AttachmentView{Name: f.Name, Size: mail.SizeIn(lang(r), f.Size), Ext: f.Ext(), Document: f.ID})
	}
	if id := q.Get("lien-fichier"); id != "" {
		if err := s.linkFile(r.Context(), red, id); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	if r.Header.Get("HX-Request") == "true" {
		s.render(w, r, "redaction", red)
		return
	}
	v := s.view(w, r)
	v.Folder, v.Compose = mail.Folder{ID: "2"}, red
	if err := s.autocomplete(r.Context(), &v); err != nil {
		s.failure(w, r, err)
		return
	}
	s.loadInfo(r.Context(), &v)
	s.render(w, r, "page", v)
}

// verifyWrite applies what holds for every write of the composition.
func (s *Server) verifyWrite(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return false
	}
	return true
}

func (s *Server) refusalCompose(w http.ResponseWriter, r *http.Request, err error) {
	var ea errAddress
	var es errSender
	switch {
	case errors.As(err, &ea):
		http.Error(w, lang(r).Tf("Unreadable address: %s", ea.value), http.StatusUnprocessableEntity)
		return
	case errors.As(err, &es):
		s.log.Warn("sender refused", "address", es.value)
		http.Error(w, lang(r).Tf("Sender address not allowed: %s", es.value), http.StatusUnprocessableEntity)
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
	// A time typed, and the time shown, are the account's (zimbraPrefTimeZoneId), as in Classic.
	loc := s.store.Timezone(r.Context())
	if r.PostFormValue("quand") != "" {
		t, err := time.ParseInLocation("2006-01-02T15:04", r.PostFormValue("quand"), loc)
		if err != nil || !t.After(s.now()) {
			http.Error(w, lang(r).T("Invalid sending date."), http.StatusUnprocessableEntity)
			return
		}
		red.Send = t
		s.dress(r.Context(), red) // it leaves at that time, as it is now
	}
	id, err := s.store.Save(r.Context(), red)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "heure": s.now().In(loc).Format("15:04")})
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
		http.Error(w, lang(r).T("No recipient."), http.StatusUnprocessableEntity)
		return
	}
	s.dress(r.Context(), red)
	archive := r.PostFormValue("archiver") == "1"
	if archive && !s.archivable(w, r, red) {
		return
	}
	if s.sentHeld(w, r, red, archive) {
		return
	}
	if err := s.store.Send(r.Context(), red); err != nil {
		s.failure(w, r, err)
		return
	}
	if p := r.PostFormValue("proposition"); p != "" {
		s.trashProposal(r.Context(), p)
	}
	if archive {
		s.archiveOrigin(w, r, red.Origin)
	}
	if r.Header.Get("HX-Request") == "" && r.Header.Get("X-Front") == "" {
		http.Redirect(w, r, s.prefix+"/", http.StatusSeeOther) // ordinary form, without JavaScript
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// sentHeld has the source hold the message sent, when the page asks for it (retenu) and nothing has to follow the sending (the
// archiving, a proposal declined): the answer carries what takes it back (X-Undo, for X-Undo-Delay seconds). It says whether it
// answered: if not, the message goes the ordinary way, held by the browser.
func (s *Server) sentHeld(w http.ResponseWriter, r *http.Request, red *mail.Compose, archive bool) bool {
	if s.undoer == nil || r.PostFormValue("retenu") != "1" || archive || r.PostFormValue("proposition") != "" {
		return false
	}
	window := s.undoer.UndoWindow(r.Context())
	if window <= 0 {
		return false
	}
	token, err := s.undoer.SendHeld(r.Context(), red, window)
	if err != nil {
		s.failure(w, r, err)
		return true
	}
	if token != "" {
		w.Header().Set("X-Undo", token)
		w.Header().Set("X-Undo-Delay", strconv.Itoa(int(window/time.Second)))
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}

// heldSeconds is how long the source holds a message sent, in whole seconds; zero when it holds none.
func (s *Server) heldSeconds(ctx context.Context) int {
	if s.undoer != nil {
		return int(s.undoer.UndoWindow(ctx) / time.Second)
	}
	return 0
}

// undo takes back a message the source holds: it returns to the drafts, and the composer reopens it as its own.
func (s *Server) undo(w http.ResponseWriter, r *http.Request) {
	if !s.verifyWrite(w, r) {
		return
	}
	if s.undoer == nil {
		s.failure(w, r, mail.ErrNotOffered)
		return
	}
	draft, err := s.undoer.CancelSend(r.Context(), r.PostFormValue("undo"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"id": draft})
}

// quick sends the quick reply of the reading panel: text, added to a prepared reply like the
// others.
func (s *Server) quick(w http.ResponseWriter, r *http.Request) {
	if !s.verifyWrite(w, r) {
		return
	}
	text := strings.TrimSpace(r.PostFormValue("texte"))
	if text == "" {
		http.Error(w, lang(r).T("Empty message."), http.StatusUnprocessableEntity)
		return
	}
	me := s.account(r)
	v, err := s.prepare(r.Context(), me, r.PostFormValue("type"), r.PostFormValue("m"), "", "")
	if errors.Is(err, mail.ErrNotFound) {
		// The message answered is gone: the reason is about a message, not about a page.
		s.refuseWith(w, r, http.StatusNotFound, lang(r).T("This message no longer exists."))
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	body := sanitize(policySend, paragraphsHTML(strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n"))+string(v.Body))
	// The draft a reply taken back is in, if it was: sent again, it replaces it (only a draft of the account's own is destroyed).
	red := &mail.Compose{ID: r.PostFormValue("id"), Token: r.PostFormValue("jeton"), To: v.To, Cc: v.Cc, Bcc: v.BccIdentity, Subject: v.Subject, HTML: body, Text: inText(body),
		Origin: v.Origin, ReplyType: v.ReplyType, InReplyTo: v.InReplyTo}
	// The message answered, when the account includes it attached (mail.QuoteAttach), as Classic's
	// quick reply, which goes through its composer.
	for _, a := range v.Attachments {
		if a.Message != "" {
			red.Messages = append(red.Messages, a.Message)
		}
	}
	// As in the composer, a choice exists only when there are several senders. The body already
	// carries the signature of the one chosen: it must leave from that address.
	if len(v.Senders) > 0 {
		red.From = readSender(v.From, "")
	}
	// No box to tick here: the preference decides, as for a new message.
	if policy, err := s.store.ReceiptPolicy(r.Context()); err == nil {
		red.Receipt = policy.Enabled && policy.Request
	}
	s.completeSender(r.Context(), red)
	if err := s.checkSender(r.Context(), red); err != nil {
		s.refusalCompose(w, r, err)
		return
	}
	archive := r.PostFormValue("archiver") == "1"
	if archive && !s.archivable(w, r, red) {
		return
	}
	if s.sentHeld(w, r, red, archive) {
		return
	}
	if err := s.store.Send(r.Context(), red); err != nil {
		s.failure(w, r, err)
		return
	}
	if archive {
		s.archiveOrigin(w, r, red.Origin)
	}
	w.WriteHeader(http.StatusNoContent)
}

// archiveOffered says whether « Envoyer et archiver » may archive what a message answers: a reply
// (r) or a forward (w) of a message of the account. An item of a share is never filed into the
// account's archives, as « Archiver » refuses it.
func archiveOffered(origin, replyType string) bool {
	return origin != "" && !remote(origin) && (replyType == "r" || replyType == "w")
}

// archivable says it before anything leaves, and refuses otherwise. false: the answer is written.
func (s *Server) archivable(w http.ResponseWriter, r *http.Request, red *mail.Compose) bool {
	if red.Origin == "" || (red.ReplyType != "r" && red.ReplyType != "w") {
		http.Error(w, lang(r).T("Nothing to archive: this message answers no other."), http.StatusBadRequest)
		return false
	}
	if remote(red.Origin) {
		s.refuse(w, r, lang(r).T("Archiving is not offered in a shared folder."))
		return false
	}
	return true
}

// archiveOrigin archives, once the message has left, what it answered, as « Archiver » in the
// reading does: its conversation, or the message alone in a list by message (Classic's archive
// zimlet, likewise). The message is sent whatever happens: a failure is only said (X-Front-Archive,
// a code, the browser writes the text).
func (s *Server) archiveOrigin(w http.ResponseWriter, r *http.Request, origin string) {
	ctx := r.Context()
	target := origin
	if !mail.ByMessage(ctx) {
		m, err := s.store.Message(ctx, origin)
		if err != nil || !convID.MatchString(m.ConvID) {
			s.log.Warn("send and archive: conversation", "err", err)
			w.Header().Set("X-Front-Archive", "echec")
			return
		}
		target = m.ConvID
	}
	if err := s.store.Act(ctx, target, mail.Archive, ""); err != nil {
		s.log.Warn("send and archive", "err", err)
		w.Header().Set("X-Front-Archive", "echec")
	}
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
	if s.queryTooLong(w, r, q) {
		return
	}
	var list []mail.Address
	if q != "" {
		var err error
		if list, err = s.store.Contacts(r.Context(), q); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	s.render(w, r, "suggestions", list[:min(len(list), 8)])
}

// attach passes a file on to Zimbra as it is received: the front keeps nothing of it.
func (s *Server) attach(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	name, err := uploadName(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	aid, err := s.store.Upload(mail.WithMessageFile(r.Context()), name, r.Header.Get("Content-Type"), r.Body)
	switch {
	case errors.Is(err, mail.ErrTooLarge):
		http.Error(w, lang(r).T("File too big."), http.StatusRequestEntityTooLarge)
		return
	case err != nil:
		s.failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"aid": aid})
}

// identityBcc gives the addresses the identity chosen to write from copies each message to, but only for a composition that is
// new (a message, a reply, a forward): a draft opened again keeps the Bcc it was saved with, so that an address the writer took away does
// not come back. An address already in To, Cc or Bcc is not put twice.
func identityBcc(v *ComposeView, senders []mail.Sender) []mail.Address {
	i := slices.IndexFunc(senders, func(e mail.Sender) bool { return valueSender(e) == v.From })
	if i < 0 || senders[i].Persona == nil {
		return nil
	}
	var out []mail.Address
	for _, a := range senders[i].Persona.Bcc {
		there := func(l []mail.Address) bool {
			return slices.ContainsFunc(l, func(x mail.Address) bool { return strings.EqualFold(x.Email, a) })
		}
		if !there(v.To) && !there(v.Cc) && !there(v.Bcc) && !there(out) {
			out = append(out, mail.Address{Email: a})
		}
	}
	return out
}

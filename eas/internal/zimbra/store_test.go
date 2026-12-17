package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// falseZimbra imitates the JSON SOAP API: it notes every request and answers according to the
// request's name. The responses take the shape of Zimbra 10's.
type falseZimbra struct {
	t         *testing.T
	mu        sync.Mutex
	queries   []query
	responses map[string]func(body map[string]any) any // name (« Search ») → response Body
}

// namedFault is a fault whose message counts.
type namedFault struct{ code, reason string }

type query struct {
	Name  string
	Token string
	Body  map[string]any
}

func (f *falseZimbra) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/service/soap/"), "Request")
	var env struct {
		Header struct {
			Context struct {
				AuthToken struct {
					Content string `json:"_content"`
				} `json:"authToken"`
			} `json:"context"`
		}
		Body map[string]map[string]any
	}
	if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
		f.t.Errorf("%s : enveloppe illisible : %v", name, err)
	}
	if r.Header.Get("Content-Type") != "application/json; charset=utf-8" {
		f.t.Errorf("%s : Content-Type %q", name, r.Header.Get("Content-Type"))
	}
	if _, err := r.Cookie("ZM_AUTH_TOKEN"); err == nil {
		f.t.Errorf("%s : le jeton ne doit pas voyager dans un cookie", name)
	}
	body := env.Body[name+"Request"]
	f.mu.Lock()
	f.queries = append(f.queries, query{name, env.Header.Context.AuthToken.Content, body})
	f.mu.Unlock()
	rep, ok := f.responses[name]
	if !ok {
		f.t.Errorf("requête inattendue : %s", name)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	answer := rep(body)
	if fault, ok := answer.(newFault); ok {
		answer = namedFault{string(fault), "refusé"}
	}
	if fault, ok := answer.(namedFault); ok {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"Body": map[string]any{"Fault": map[string]any{
			"Code": map[string]any{"Value": "soap:Sender"}, "Reason": map[string]any{"Text": fault.reason},
			"Detail": map[string]any{"Error": map[string]any{"Code": fault.code, "_jsns": "urn:zimbra"}},
		}}, "_jsns": "urn:zimbraSoap"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"Header": map[string]any{}, "Body": map[string]any{name + "Response": answer}, "_jsns": "urn:zimbraSoap"})
}

type newFault string

func (f *falseZimbra) last(name string) query {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.queries) - 1; i >= 0; i-- {
		if f.queries[i].Name == name {
			return f.queries[i]
		}
	}
	f.t.Fatalf("aucune requête %s", name)
	return query{}
}

func (f *falseZimbra) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var l []string
	for _, r := range f.queries {
		l = append(l, r.Name)
	}
	return l
}

func mount(t *testing.T, responses map[string]func(map[string]any) any) (*Store, *falseZimbra) {
	t.Helper()
	f := &falseZimbra{t: t, responses: responses}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return New(NewClient(srv.URL)), f
}

func fixed(v any) func(map[string]any) any { return func(map[string]any) any { return v } }

var ctxSession = mail.WithToken(context.Background(), "jeton-de-test")

// Typical responses, in the shape of Zimbra 10.

var root = map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{
	map[string]any{"id": "2", "name": "Inbox", "view": "message", "u": 3, "folder": []any{
		map[string]any{"id": "260", "name": "Clients", "view": "message", "u": 1},
	}},
	map[string]any{"id": "3", "name": "Trash", "view": "message"},
	map[string]any{"id": "4", "name": "Junk", "view": "message", "u": 2},
	map[string]any{"id": "5", "name": "Sent", "view": "message"},
	map[string]any{"id": "6", "name": "Drafts", "view": "message"},
	map[string]any{"id": "257", "name": "Projets", "view": "message", "folder": []any{
		map[string]any{"id": "259", "name": "Zèbre", "view": "message"},
		map[string]any{"id": "258", "name": "Appels d’offres", "view": "message"},
	}},
	map[string]any{"id": "300", "name": "Archives", "view": "message", "u": 0},
	map[string]any{"id": "16", "name": "Briefcase", "view": "document"},
}}}}

var tags = map[string]any{"tag": []any{
	map[string]any{"id": "64", "name": "Finance", "color": 9, "u": 1},
	map[string]any{"id": "65", "name": "Planning", "rgb": "#3366FF"},
}}

func TestLogin(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"Auth": func(c map[string]any) any {
			if c["password"].(map[string]any)["_content"] != "secret" {
				return newFault("account.AUTH_FAILED")
			}
			return map[string]any{"authToken": []any{map[string]any{"_content": "0_abc"}}, "lifetime": 172800000}
		},
	})
	token, err := s.Login(context.Background(), "camille@exemple.fr", "secret", mail.Device{})
	if err != nil || token != "0_abc" {
		t.Fatalf("jeton %q, err %v", token, err)
	}
	r := f.last("Auth")
	if r.Token != "" {
		t.Error("AuthRequest doit partir sans jeton")
	}
	if c := r.Body["account"].(map[string]any); c["by"] != "name" || c["_content"] != "camille@exemple.fr" || r.Body["_jsns"] != "urn:zimbraAccount" {
		t.Errorf("AuthRequest : %v", r.Body)
	}
	if _, err := s.Login(context.Background(), "camille@exemple.fr", "faux", mail.Device{}); !errors.Is(err, mail.ErrCredentials) {
		t.Errorf("mauvais mot de passe : %v, attendu ErrIdentifiants", err)
	}
}

func TestFolders(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(root), "GetTag": fixed(tags)})
	l, err := s.Folders(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	if f.last("GetFolder").Token != "jeton-de-test" {
		t.Error("le jeton du contexte doit partir dans l'en-tête SOAP")
	}
	var got []string
	for _, d := range l {
		got = append(got, d.ID+":"+d.Name+":"+d.Icon)
	}
	expected := []string{
		"2:Boîte de réception:inbox", "flag:Suivis:flag", "6:Brouillons:draft", "5:Envoyés:sent",
		"300:Archives:archive", "4:Indésirables:junk", "3:Corbeille:trash",
		"260:Boîte de réception / Clients:folder", "257:Projets:folder", "258:Appels d’offres:folder", "259:Zèbre:folder",
		"t-64:Finance:tag", "t-65:Planning:tag",
	}
	if strings.Join(got, "|") != strings.Join(expected, "|") {
		t.Errorf("dossiers :\n got %v\nwant %v", got, expected)
	}
	if l[0].Unread != 3 || l[5].Unread != 2 {
		t.Errorf("non lus : réception %d, indésirables %d", l[0].Unread, l[5].Unread)
	}
	if l[9].Depth != 1 || l[8].Depth != 0 {
		t.Errorf("profondeur : Projets %d, Appels d’offres %d", l[8].Depth, l[9].Depth)
	}
	if l[11].Color != "orange" || l[12].Color != "bleu" || !l[11].IsTag {
		t.Errorf("étiquettes : %+v %+v", l[11], l[12])
	}
}

func TestColor(t *testing.T) {
	for _, c := range []struct {
		i    int
		rgb  string
		name string
	}{{0, "", "bleu"}, {5, "", "rose"}, {9, "", "orange"}, {3, "", "sarcelle"}, {42, "", "orange"}, {-1, "", "bleu"},
		{0, "#FF0000", "rose"}, {0, "#22AA55", "sarcelle"}, {0, "#7744DD", "violet"}, {0, "#888888", "bleu"}, {0, "#F5A623", "orange"}} {
		if got := color(c.i, c.rgb); got != c.name {
			t.Errorf("couleur(%d, %q) = %s, attendu %s", c.i, c.rgb, got, c.name)
		}
	}
}

var results = map[string]any{"more": false, "offset": 0, "sortBy": "dateDesc", "c": []any{
	map[string]any{"id": "-701", "n": 1, "u": 1, "f": "ua", "tn": "Finance", "d": 1793782800000,
		"su": "Facture d’octobre", "fr": "Peux-tu valider…",
		"e": []any{map[string]any{"a": "compta@exemple.fr", "p": "Service Comptabilité", "t": "f"}},
		"m": []any{map[string]any{"id": "701", "l": "2"}}},
	map[string]any{"id": "702", "n": 3, "u": 0, "f": "", "d": 1793700000000, "su": "",
		"e": []any{
			map[string]any{"a": "julien.roux@exemple.fr", "p": "Julien Roux", "t": "f"},
			map[string]any{"a": "sarah@exemple.fr", "d": "Sarah", "t": "f"},
			map[string]any{"a": "julien.roux@exemple.fr", "p": "Julien Roux", "t": "f"},
		},
		"m": []any{map[string]any{"id": "710", "l": "257"}}},
}}

func TestList(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetTag": fixed(tags), "Search": fixed(results), "GetFolder": fixed(root)})
	l, err := s.List(ctxSession, "2", mail.WithoutFilter, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	r := f.last("Search")
	if r.Body["query"] != "inid:2" || r.Body["types"] != "conversation" || r.Body["sortBy"] != "dateDesc" || r.Body["limit"] != float64(50) {
		t.Errorf("SearchRequest : %v", r.Body)
	}
	if len(l) != 2 {
		t.Fatalf("%d conversations", len(l))
	}
	a, b := l[0], l[1]
	if a.ID != "-701" || a.FolderID != "2" || a.From != "Service Comptabilité" || a.Initials != "SC" || !a.Unread || !a.HasAtt || a.Flagged {
		t.Errorf("première : %+v", a)
	}
	if len(a.Tags) != 1 || a.Tags[0] != (mail.Tag{Name: "Finance", Color: "orange"}) || a.Date.UnixMilli() != 1793782800000 {
		t.Errorf("étiquette ou date : %+v", a)
	}
	if b.From != "Julien Roux, Sarah" || b.Subject != "(sans objet)" || b.Count != 3 || b.Unread {
		t.Errorf("seconde : %+v", b)
	}

	for folder, query := range map[string]string{"flag": "is:flagged", "t-65": `tag:"Planning"`, "archive": "inid:300", "260": "inid:260"} {
		if _, err := s.List(ctxSession, folder, mail.WithoutFilter, 0, 10); err != nil {
			t.Fatal(err)
		}
		if got := f.last("Search").Body["query"]; got != query {
			t.Errorf("dossier %s : requête %v, attendu %s", folder, got, query)
		}
	}
	for filter, query := range map[mail.Filter]string{mail.UnreadOnly: "inid:2 is:unread", mail.WithAttachment: "inid:2 has:attachment"} {
		if _, err := s.List(ctxSession, "2", filter, 0, 10); err != nil {
			t.Fatal(err)
		}
		if got := f.last("Search").Body["query"]; got != query {
			t.Errorf("filtre %s : requête %v, attendu %s", filter, got, query)
		}
	}
	for _, unknown := range []string{"t-999", "nimporte", "2 OR in:trash"} {
		if _, err := s.List(ctxSession, unknown, mail.WithoutFilter, 0, 10); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("dossier %q : %v, attendu ErrNotFound", unknown, err)
		}
	}
}

func TestSearchTranslation(t *testing.T) {
	for q, z := range map[string]string{
		"de:claire a:pj":              "from:claire has:attachment",
		"est:nonlu  facture":          "is:unread facture",
		`objet:"comité de direction"`: `subject:"comité de direction"`,
		"À:sarah est:suivi":           "to:sarah is:flagged",
		"from:x is:unread":            "from:x is:unread",
		"dépannage":                   "dépannage",
		"de:":                         "de:",
	} {
		if got := translate(q); got != z {
			t.Errorf("traduire(%q) = %q, attendu %q", q, got, z)
		}
	}
}

func TestSearchQueryInvalid(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetTag": fixed(tags), "Search": fixed(newFault("mail.QUERY_PARSE_ERROR"))})
	l, err := s.Search(ctxSession, `de:"claire`, 10)
	if err != nil || len(l) != 0 {
		t.Errorf("guillemet ouvert : %v, %v ; attendu aucun résultat et aucune erreur", l, err)
	}
}

// thread is a GetConv in the shape of Zimbra 10: messages from oldest to most recent, without body,
// with only their sender in « e ».
func thread(ms ...map[string]any) func(map[string]any) any {
	l := make([]any, len(ms))
	for i, m := range ms {
		l[i] = m
	}
	return fixed(map[string]any{"c": []any{map[string]any{"id": "702", "n": len(ms), "u": 1, "f": "uf", "tn": "Planning",
		"su": "Formation", "fr": "extrait", "m": l}}})
}

// summaryZ imitates a GetConv message: on a real server, its date « d » arrives as a string.
func summaryZ(id, l string, d int, f, fr, from string) map[string]any {
	return map[string]any{"id": id, "l": l, "d": strconv.Itoa(d), "f": f, "fr": fr, "e": []any{map[string]any{"a": from + "@exemple.fr", "p": from, "t": "f"}}}
}

// getMsg answers GetMsg according to the requested identifier.
func getMsg(ms map[string]map[string]any) func(map[string]any) any {
	return func(c map[string]any) any {
		m, ok := ms[c["m"].(map[string]any)["id"].(string)]
		if !ok {
			return newFault("mail.NO_SUCH_MSG")
		}
		return map[string]any{"m": []any{m}}
	}
}

func credentials(ms []mail.Message) (all, loads string) {
	var a, b []string
	for _, m := range ms {
		a = append(a, m.ID)
		if m.Charge {
			b = append(b, m.ID)
		}
	}
	return strings.Join(a, " "), strings.Join(b, " ")
}

func TestThread(t *testing.T) {
	full := map[string]any{"id": "712", "l": "2", "d": 3000, "f": "ua", "fr": "Ça me va",
		"e": []any{
			map[string]any{"a": "julien.roux@exemple.fr", "p": "Julien Roux", "t": "f"},
			map[string]any{"a": "sarah@exemple.fr", "p": "Sarah Benali", "t": "t"},
			map[string]any{"a": "moi@exemple.fr", "t": "t"},
			map[string]any{"a": "rh@exemple.fr", "t": "c"},
		},
		"mp": []any{map[string]any{"part": "TEXT", "ct": "multipart/mixed", "mp": []any{
			map[string]any{"part": "1", "ct": "multipart/alternative", "mp": []any{
				map[string]any{"part": "1.1", "ct": "text/plain", "s": 40},
				map[string]any{"part": "1.2", "ct": "text/html", "s": 90, "body": true, "content": `<p>Ça me va pour <b>jeudi</b>.</p><img src="cid:logo">`},
			}},
			map[string]any{"part": "2", "ct": "application/pdf", "s": 217088, "cd": "attachment", "filename": "programme.pdf"},
			map[string]any{"part": "3", "ct": "image/png", "s": 900, "cd": "inline", "filename": "logo.png", "ci": "<logo>"},
			map[string]any{"part": "4", "ct": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "s": 2621440, "filename": "inscrits.xlsx"},
		}}},
	}
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetTag": fixed(tags),
		"GetConv": thread(
			summaryZ("710", "2", 1000, "", "Quand ?", "Sarah Benali"),
			summaryZ("711", "3", 2000, "", "à la corbeille", "Spam"),
			summaryZ("712", "2", 3000, "ua", "Ça me va", "Julien Roux"),
			summaryZ("713", "5", 4000, "s", "Parfait", "Moi Même"),
			summaryZ("714", "6", 5000, "ds", "Brouillon en cours", "Moi Même"),
			summaryZ("715", "4", 6000, "", "indésirable", "Spam"),
		),
		"GetMsg": getMsg(map[string]map[string]any{
			"712": full,
			"713": {"id": "713", "l": "5", "d": 4000, "f": "s", "e": []any{map[string]any{"a": "moi@exemple.fr", "t": "f"}},
				"mp": []any{map[string]any{"part": "1", "ct": "text/plain", "body": true, "content": "Parfait"}}},
		}),
	})
	c, err := s.Thread(ctxSession, "702", "2")
	if err != nil {
		t.Fatal(err)
	}
	if _, present := f.last("GetConv").Body["c"].(map[string]any)["fetch"]; present {
		t.Error("GetConv ne doit pas ramener les corps : ils passent par GetMsg, qui connaît neuter")
	}
	for _, r := range f.queries {
		if r.Name != "GetMsg" {
			continue
		}
		if m := r.Body["m"].(map[string]any); m["neuter"] != float64(0) || m["html"] != float64(1) {
			t.Errorf("GetMsgRequest : %v", m)
		}
	}
	all, loads := credentials(c.Messages)
	if all != "710 712 713 714" {
		t.Errorf("messages affichés : %q (corbeille et indésirables exclus)", all)
	}
	if loads != "712 713" {
		t.Errorf("messages chargés : %q (le non lu, et le dernier hors brouillon)", loads)
	}
	if c.ID != "702" || c.Subject != "Formation" || !c.Unread || !c.Flagged || len(c.Tags) != 1 || c.Tags[0] != (mail.Tag{Name: "Planning", Color: "bleu"}) {
		t.Errorf("en-tête du fil : %+v", c.Conversation)
	}
	folded, opened, draft := c.Messages[0], c.Messages[1], c.Messages[3]
	if folded.From != "Sarah Benali" || folded.Initials != "SB" || folded.Snippet != "Quand ?" || folded.Charge || folded.Unread {
		t.Errorf("message replié : %+v", folded)
	}
	if !draft.Draft || draft.Charge {
		t.Errorf("brouillon : %+v", draft)
	}
	if opened.From != "Julien Roux" || opened.To != "Sarah Benali, moi@exemple.fr" || opened.Cc != "rh@exemple.fr" || !opened.Unread {
		t.Errorf("message ouvert : %+v", opened)
	}
	if opened.HTML != `<p>Ça me va pour <b>jeudi</b>.</p><img src="cid:logo">` || len(opened.Paragraphs) != 0 {
		t.Errorf("corps : %q %v", opened.HTML, opened.Paragraphs)
	}
	if len(opened.Attachments) != 2 || opened.Attachments[0] != (mail.Attachment{Name: "programme.pdf", Size: "212 Ko", Bytes: 217088, Ext: "PDF", Part: "2", Type: "application/pdf"}) ||
		opened.Attachments[1].Name != "inscrits.xlsx" || opened.Attachments[1].Size != "2,5 Mo" || opened.Attachments[1].Part != "4" {
		t.Errorf("pièces jointes : %+v", opened.Attachments)
	}
	if opened.Inline["logo"] != "3" {
		t.Errorf("image du corps : %v", opened.Inline)
	}
}

func TestWhole(t *testing.T) {
	var v struct {
		N, C, Z, V whole
	}
	if err := json.Unmarshal([]byte(`{"N": 1730000000000, "C": "1730000000000", "Z": null, "V": ""}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.N != 1730000000000 || v.C != 1730000000000 || v.Z != 0 || v.V != 0 {
		t.Errorf("%+v", v)
	}
	if err := json.Unmarshal([]byte(`{"N": "abc"}`), &v); err == nil {
		t.Error("une valeur qui n'est pas un nombre doit rester une erreur")
	}
}

func TestThreadPerFolder(t *testing.T) {
	scenario := []struct {
		name, folder, all string
		ms                []map[string]any
	}{
		{"depuis la corbeille, seul ce qu'elle contient", "3", "711",
			[]map[string]any{summaryZ("710", "2", 1, "", "", "A"), summaryZ("711", "3", 2, "", "", "B")}},
		{"depuis les indésirables, de même", "4", "712",
			[]map[string]any{summaryZ("711", "3", 1, "", "", "A"), summaryZ("712", "4", 2, "", "", "B")}},
		{"un fil tout entier à la corbeille reste affichable", "flag", "711",
			[]map[string]any{summaryZ("711", "3", 1, "", "", "A")}},
	}
	for _, c := range scenario {
		t.Run(c.name, func(t *testing.T) {
			s, _ := mount(t, map[string]func(map[string]any) any{
				"GetTag":  fixed(tags),
				"GetConv": thread(c.ms...),
				"GetMsg": func(r map[string]any) any {
					return map[string]any{"m": []any{map[string]any{"id": r["m"].(map[string]any)["id"], "mp": []any{}}}}
				},
			})
			f, err := s.Thread(ctxSession, "702", c.folder)
			if err != nil {
				t.Fatal(err)
			}
			if all, _ := credentials(f.Messages); all != c.all {
				t.Errorf("messages : %q, attendu %q", all, c.all)
			}
		})
	}
}

// A session that expired while the messages were loading must remain recognizable: it is what
// sends back to the login page.
func TestThreadSessionExpiree(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetTag":  fixed(tags),
		"GetConv": thread(summaryZ("710", "2", 1, "u", "", "A"), summaryZ("711", "2", 2, "u", "", "B")),
		"GetMsg":  fixed(newFault("service.AUTH_EXPIRED")),
	})
	if _, err := s.Thread(ctxSession, "702", "2"); !errors.Is(err, mail.ErrSession) {
		t.Errorf("erreur : %v", err)
	}
}

func TestMessageText(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "801", "l": "2",
			"mp": []any{map[string]any{"part": "1", "ct": "text/plain", "body": "1", "content": "Bonjour,\r\n\r\nLigne un\r\nligne deux\r\n\r\n\r\n-- \r\nClaire"}}}}}),
	})
	m, err := s.Message(ctxSession, "801")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(m.Paragraphs, "|") != "Bonjour,|Ligne un\nligne deux|-- \nClaire" || m.HTML != "" || !m.Charge {
		t.Errorf("paragraphes : %q", m.Paragraphs)
	}
}

// An image marked « inline » that the body does not call must not disappear.
func TestUncalledImageIsAttachment(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "801", "l": "2", "mp": []any{
			map[string]any{"part": "1", "ct": "text/html", "body": true, "content": "<p>Bonjour</p>"},
			map[string]any{"part": "2", "ct": "image/png", "s": 900, "cd": "inline", "filename": "photo.png", "ci": "<photo>"},
		}}}}),
	})
	m, err := s.Message(ctxSession, "801")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Attachments) != 1 || m.Attachments[0].Name != "photo.png" || m.Inline != nil {
		t.Errorf("%+v, inline %v", m.Attachments, m.Inline)
	}
}

func TestInfo(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetInfo": fixed(map[string]any{"used": 2048, "attrs": map[string]any{"_attrs": map[string]any{"zimbraMailQuota": "10240"}}}),
	})
	i, err := s.Info(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	if i.Used != 2048 || i.Quota != 10240 {
		t.Errorf("%+v", i)
	}
	if f.last("GetInfo").Body["sections"] != "mbox,attrs" {
		t.Errorf("GetInfo doit se limiter aux sections utiles : %v", f.last("GetInfo").Body)
	}
}

func TestAttachment(t *testing.T) {
	var token, query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RequestURI()
		if c, err := r.Cookie("ZM_AUTH_TOKEN"); err == nil {
			token = c.Value
		}
		switch r.URL.Query().Get("part") {
		case "404":
			http.NotFound(w, r)
		case "401":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", `attachment; filename="programme.pdf"`)
			_, _ = w.Write([]byte("%PDF"))
		}
	}))
	defer srv.Close()
	s := New(NewClient(srv.URL))
	p, err := s.AttachmentBlob(ctxSession, "712", "2")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Body.Close()
	if content, _ := io.ReadAll(p.Body); string(content) != "%PDF" || p.Name != "programme.pdf" || p.Type != "application/pdf" {
		t.Errorf("%+v", p)
	}
	if token != "jeton-de-test" || query != "/service/home/~/?auth=co&disp=a&id=712&part=2" {
		t.Errorf("jeton %q, requête %q", token, query)
	}
	if _, err := s.AttachmentBlob(ctxSession, "712", "404"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("404 : %v", err)
	}
	if _, err := s.AttachmentBlob(ctxSession, "712", "401"); !errors.Is(err, mail.ErrSession) {
		t.Errorf("401 : %v", err)
	}
}

// Zimbra calls "unknown" a part whose headers name nothing, and adds parameters to the type.
func TestAttachedMessageDownload(t *testing.T) {
	cases := []struct{ header, contentType, want string }{
		{`attachment; filename="unknown"`, "message/rfc822", "unknown.eml"},
		{`attachment; filename="message.EML"`, `Message/RFC822; name="message.EML"`, "message.EML"},
		{`attachment; filename="notes"`, "text/plain", "notes"},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", c.contentType)
			w.Header().Set("Content-Disposition", c.header)
		}))
		p, err := New(NewClient(srv.URL)).AttachmentBlob(ctxSession, "712", "2")
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		p.Body.Close()
		if p.Name != c.want {
			t.Errorf("%s: %q, want %q", c.contentType, p.Name, c.want)
		}
	}
}

// The file takes the name shown in the list, not the "unknown" of the download.
func TestAttachedMessageKeepsItsListedName(t *testing.T) {
	f := &falseZimbra{t: t, responses: map[string]func(map[string]any) any{
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "9", "l": "2", "mp": []any{
			map[string]any{"part": "TEXT", "ct": "multipart/mixed", "mp": []any{
				map[string]any{"part": "1", "ct": "text/plain", "body": "1", "content": "Je transfère."},
				map[string]any{"part": "2", "ct": "message/rfc822", "filename": "Compte rendu", "mp": []any{
					map[string]any{"part": "2.1", "ct": "text/plain"}}},
			}}}}}}),
	}}
	mux := http.NewServeMux()
	mux.Handle("/service/soap/", f)
	mux.HandleFunc("/service/home/~/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "message/rfc822")
		w.Header().Set("Content-Disposition", `attachment; filename="unknown"`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for part, want := range map[string]string{"2": "Compte rendu.eml", "3": "unknown.eml"} {
		p, err := New(NewClient(srv.URL)).AttachmentBlob(ctxSession, "9", part)
		if err != nil {
			t.Fatal(err)
		}
		p.Body.Close()
		if p.Name != want {
			t.Errorf("part %s: %q, want %q", part, p.Name, want)
		}
	}
}

func TestErrors(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetConv":   fixed(newFault("mail.NO_SUCH_CONV")),
		"GetMsg":    fixed(newFault("mail.NO_SUCH_MSG")),
		"GetFolder": fixed(newFault("service.AUTH_EXPIRED")),
		"GetTag":    fixed(newFault("service.FAILURE")),
	})
	if _, err := s.Thread(ctxSession, "999", "2"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("conversation inconnue : %v", err)
	}
	if _, err := s.Message(ctxSession, "999"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("message inconnu : %v", err)
	}
	if _, err := s.Folders(ctxSession); !errors.Is(err, mail.ErrSession) {
		t.Errorf("jeton expiré : %v", err)
	}
	var f *Fault
	if _, err := s.Search(ctxSession, "x", 5); !errors.As(err, &f) || f.Code != "service.FAILURE" {
		t.Errorf("autre erreur : %v", err)
	}
}

func TestAct(t *testing.T) {
	created := false
	withoutArchives := map[string]any{"folder": []any{map[string]any{"id": "1", "folder": []any{
		map[string]any{"id": "2", "name": "Inbox", "view": "message"}}}}}
	s, f := mount(t, map[string]func(map[string]any) any{
		"ConvAction": func(c map[string]any) any { return map[string]any{"action": map[string]any{"id": "702", "op": "x"}} },
		"GetFolder":  fixed(withoutArchives),
		"CreateFolder": func(c map[string]any) any {
			created = true
			return map[string]any{"folder": []any{map[string]any{"id": "301", "name": "Archives"}}}
		},
	})
	for _, scenario := range []struct {
		a                mail.Action
		target, expected string
	}{
		{mail.Read, "", "op=read"}, {mail.Unread, "", "op=!read"}, {mail.Flag, "", "op=flag"}, {mail.Unflag, "", "op=!flag"},
		{mail.Trash, "", "op=trash tcon=-ds"}, {mail.Archive, "", "op=move l=301 tcon=-dts"},
		{mail.Spam, "", "op=spam tcon=-ds"}, {mail.Move, "257", "op=move l=257 tcon=-dts"},
		{mail.ApplyTag, "Finance", "op=tag tn=Finance"}, {mail.RemoveTag, "Finance", "op=!tag tn=Finance"},
		{mail.Restore, "2", "op=move l=2 tcon=-ds"}, {mail.Destroy, "", "op=delete tcon=t"},
	} {
		a, expected := scenario.a, scenario.expected
		if err := s.Act(ctxSession, "702", a, scenario.target); err != nil {
			t.Fatal(err)
		}
		c := f.last("ConvAction").Body["action"].(map[string]any)
		got := "op=" + c["op"].(string)
		if l, ok := c["l"]; ok {
			got += " l=" + l.(string)
		}
		if tc, ok := c["tcon"]; ok {
			got += " tcon=" + tc.(string)
		}
		if tn, ok := c["tn"]; ok {
			got += " tn=" + tn.(string)
		}
		if got != expected || c["id"] != "702" {
			t.Errorf("%s : %s, attendu %s", a, got, expected)
		}
	}
	if !created {
		t.Error("Archiver doit créer le dossier d'archives s'il manque")
	}
	if c := f.last("CreateFolder").Body["folder"].(map[string]any); c["name"] != "Archives" || c["l"] != "1" || c["fie"] != float64(1) {
		t.Errorf("CreateFolderRequest : %v", c)
	}
	if err := s.Act(ctxSession, "702", mail.Action("inconnue"), ""); err == nil {
		t.Error("une action inconnue doit être refusée avant d'atteindre Zimbra")
	}
}

func TestLogout(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"EndSession": fixed(newFault("service.AUTH_EXPIRED"))})
	if err := s.Logout(context.Background(), "0_abc"); err != nil {
		t.Errorf("jeton déjà expiré : %v, attendu nil", err)
	}
	r := f.last("EndSession")
	if r.Token != "0_abc" || r.Body["logoff"] != true {
		t.Errorf("EndSessionRequest : %+v", r)
	}
	if strings.Join(f.names(), ",") != "EndSession" {
		t.Errorf("requêtes : %v", f.names())
	}
}

func TestFolderRemote(t *testing.T) {
	id := "2a692f57-1a5b-4542-9f8e-28dfdd0e3f43:258"
	s, f := mount(t, map[string]func(map[string]any) any{"GetTag": fixed(tags), "Search": fixed(map[string]any{})})
	if _, err := s.List(ctxSession, id, "", 0, 10); err != nil {
		t.Fatal(err)
	}
	if q := f.last("Search").Body["query"]; q != `inid:"`+id+`"` {
		t.Errorf("requête : %v", q)
	}
	for _, fake := range []string{"2 OR in:trash", `x:1" OR "y`, "2a692f57:258 OR in:inbox"} {
		if _, err := s.List(ctxSession, fake, "", 0, 10); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%q : %v, attendu ErrNotFound", fake, err)
		}
	}
}

func TestSharesInTree(t *testing.T) {
	tree := map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT",
		"folder": []any{map[string]any{"id": "2", "name": "Inbox", "u": 1}},
		"link": []any{
			map[string]any{"id": "300", "name": "Boîte d'Anne", "owner": "anne@exemple.test", "zid": "z1", "rid": 1, "perm": "r", "u": 2, "view": "message",
				"folder": []any{map[string]any{"id": "z1:258", "name": "Projets", "u": 1}}},
			map[string]any{"id": "301", "name": "Agenda", "owner": "b@exemple.test", "view": "appointment"},
			map[string]any{"id": "302", "name": "Parti", "owner": "c@exemple.test", "broken": true},
		}}}}
	s, f := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(tree), "GetTag": fixed(map[string]any{})})
	l, err := s.Folders(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	var shares []mail.Folder
	for _, d := range l {
		if d.Share {
			shares = append(shares, d)
		}
	}
	if len(shares) != 2 {
		t.Fatalf("courrier seulement, sans lien cassé : %+v", shares)
	}
	if a := shares[0]; !a.Link || a.Owner != "anne@exemple.test" || a.Rights != "r" || a.Unread != 2 || a.Icon != "user" {
		t.Errorf("lien : %+v", a)
	}
	if b := shares[1]; b.Link || b.ID != "z1:258" || b.Depth != 1 || b.Owner != "anne@exemple.test" {
		t.Errorf("sous-dossier : %+v", b)
	}
	if c := f.last("GetFolder").Body; c["tr"] != float64(1) {
		t.Errorf("les partages doivent être suivis : %v", c)
	}
}

func TestRightRefused(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"ConvAction": fixed(newFault("service.PERM_DENIED"))})
	if err := s.Act(ctxSession, "z1:5", mail.Trash, ""); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("erreur : %v", err)
	}
}

// « !spam » without a folder: the server puts it back in the inbox, and only what is in junk moves.
func TestNotMarkedSpam(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ConvAction": fixed(map[string]any{})})
	if err := s.Act(ctxSession, "c1", mail.NotSpam, ""); err != nil {
		t.Fatal(err)
	}
	a := f.last("ConvAction").Body["action"].(map[string]any)
	if _, l := a["l"]; a["op"] != "!spam" || a["tcon"] != "j" || l {
		t.Errorf("%v", a)
	}
}

// An attached message stays one attachment, however it is declared. The shapes are those a real
// Zimbra gives: it always sets a filename, the inner subject when the sender gave none, and the
// inner parts have no body flag.
func TestAttachedMessage(t *testing.T) {
	inner := func(part string, extra ...map[string]any) []any {
		parts := []any{map[string]any{"part": part + ".1", "ct": "text/plain", "s": 40}}
		for _, e := range extra {
			parts = append(parts, e)
		}
		return parts
	}
	attached := func(part, disposition, name string) map[string]any {
		p := map[string]any{"part": part, "ct": "message/rfc822", "filename": name, "s": 658, "mp": inner(part)}
		if disposition != "" {
			p["cd"] = disposition
		}
		return p
	}
	text := map[string]any{"part": "1", "ct": "text/plain", "body": "1", "content": "Je transfère."}
	mixed := func(parts ...any) []any {
		return []any{map[string]any{"part": "TEXT", "ct": "multipart/mixed", "mp": parts}}
	}
	cases := []struct {
		name  string
		parts []any
		want  []string // part, name and badge of each attachment
		body  bool
	}{
		{"attachment", mixed(text, attached("2", "attachment", "message.eml")), []string{"2 message.eml EML"}, true},
		{"inline", mixed(text, attached("2", "inline", "Compte rendu")), []string{"2 Compte rendu.eml EML"}, true},
		{"no disposition", mixed(text, attached("2", "", "Compte rendu")), []string{"2 Compte rendu.eml EML"}, true},
		{"only part", mixed(attached("1", "inline", "Compte rendu")), []string{"1 Compte rendu.eml EML"}, false},
		{"subject with a dot", mixed(text, attached("2", "", "Facture 2026.pdf")), []string{"2 Facture 2026.pdf.eml EML"}, true},
		{"upper case type", mixed(text, map[string]any{"part": "2", "ct": "MESSAGE/RFC822", "filename": "Compte rendu", "mp": inner("2")}),
			[]string{"2 Compte rendu.eml EML"}, true},
		{"digest", []any{map[string]any{"part": "TEXT", "ct": "multipart/digest", "mp": []any{
			attached("1", "", "Premier"), attached("2", "", "Second")}}},
			[]string{"1 Premier.eml EML", "2 Second.eml EML"}, false},
		{"root", []any{map[string]any{"part": "1", "ct": "message/rfc822", "body": "1", "filename": "Compte rendu", "mp": inner("1")}},
			[]string{"1 Compte rendu.eml EML"}, false},
		// As in Classic, what the attached message carries stays inside it.
		{"its own attachment", mixed(text, map[string]any{"part": "2", "ct": "message/rfc822", "cd": "attachment", "filename": "message.eml",
			"mp": []any{map[string]any{"part": "2.TEXT", "ct": "multipart/mixed",
				"mp": inner("2", map[string]any{"part": "2.2", "ct": "application/pdf", "cd": "attachment", "filename": "programme.pdf"})}}}),
			[]string{"2 message.eml EML"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _ := mount(t, map[string]func(map[string]any) any{
				"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "9", "l": "2", "mp": c.parts}}}),
			})
			m, err := s.Message(ctxSession, "9")
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, a := range m.Attachments {
				got = append(got, a.Part+" "+a.Name+" "+a.Ext)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("attachments: %q, want %q", got, c.want)
			}
			if body := len(m.Paragraphs) > 0; body != c.body {
				t.Errorf("body: %q, want one: %v", m.Paragraphs, c.body)
			}
		})
	}
}

func TestMessageNamesItsHTMLParts(t *testing.T) {
	part := func(n, ct string, body bool) map[string]any {
		return map[string]any{"part": n, "ct": ct, "body": body, "content": "<p>" + n + "</p>"}
	}
	store, _ := mount(t, map[string]func(map[string]any) any{"GetMsg": func(map[string]any) any {
		return map[string]any{"m": []any{map[string]any{"id": "7",
			"mp": []any{map[string]any{"part": "TEXT", "ct": "multipart/alternative", "mp": []any{part("1", "text/plain", false), part("2", "text/html", true)}}}}}}
	}})
	m, err := store.Message(ctxSession, "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.HTMLParts) != 1 || m.HTMLParts[0] != "2" {
		t.Errorf("parts: %v", m.HTMLParts)
	}
}

// Every path to Zimbra must say whose request it is: see originTransport.
func TestRequestsNameTheClient(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("X-Forwarded-For"))
		w.Write([]byte(`{"Header":{"context":{}},"Body":{"GetInfoResponse":{}}}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	ctx := mail.WithClientIP(ctxSession, "203.0.113.9")
	_ = c.Call(ctx, "j", "GetInfo", map[string]any{}, nil)
	if p, err := c.Download(ctx, "j", "1", "2"); err == nil {
		p.Body.Close()
	}
	_, _ = c.Upload(ctx, "j", "a.txt", "text/plain", strings.NewReader("x"))
	_, _ = c.WaitForChange(ctx, "j", &mail.WaitState{})
	_, _ = c.EditorPage(ctx, "j", "abc")
	if len(got) != 5 {
		t.Fatalf("%d requests", len(got))
	}
	for i, ip := range got {
		if ip != "203.0.113.9" {
			t.Errorf("request %d: %q", i, ip)
		}
	}
	got = nil
	_ = c.Call(ctxSession, "j", "GetInfo", map[string]any{}, nil)
	if got[0] != "" {
		t.Errorf("no client known, no header: %q", got[0])
	}
}

func TestListIDOf(t *testing.T) {
	for in, want := range map[any]string{
		"Lettre <lettre.exemple.fr>": "lettre.exemple.fr",
		"<lettre.exemple.fr>":        "lettre.exemple.fr",
		"sans crochets":              "",
		"<ouvert":                    "",
	} {
		if got := listIDOf(map[string]any{headerListID: in}); got != want {
			t.Errorf("%v : %q", in, got)
		}
	}
	if got := listIDOf(map[string]any{headerListID: []any{"<a.exemple.fr>", "<b.exemple.fr>"}}); got != "a.exemple.fr" {
		t.Errorf("en-tête répété : %q", got)
	}
	if got := listIDOf(nil); got != "" {
		t.Errorf("sans en-tête : %q", got)
	}
}

// The help promises quotes around a value with spaces.
func TestTranslateQuotedValue(t *testing.T) {
	if got, want := translate(`objet:"relevé de compte" de:qonto`), `subject:"relevé de compte" from:qonto`; got != want {
		t.Errorf("%q, attendu %q", got, want)
	}
}

func TestLoginOutcomes(t *testing.T) {
	cases := map[string]struct {
		response any
		want     error
	}{
		"password to change": {newFault("account.CHANGE_PASSWORD"), mail.ErrPasswordExpired},
		"to set up":          {newFault("account.TWO_FACTOR_SETUP_REQUIRED"), mail.ErrTwoFactorSetup},
		"wrong password":     {newFault("account.AUTH_FAILED"), mail.ErrCredentials},
	}
	for name, c := range cases {
		s, _ := mount(t, map[string]func(map[string]any) any{"Auth": fixed(c.response)})
		if token, err := s.Login(context.Background(), "c@exemple.fr", "x", mail.Device{}); !errors.Is(err, c.want) || token != "" {
			t.Errorf("%s: %q, %v", name, token, err)
		}
	}
}

// The first step opens no session, and the second sends what Classic sends.
func TestTwoSteps(t *testing.T) {
	first := map[string]any{"twoFactorAuthRequired": map[string]any{"_content": "true"}, "authToken": []any{map[string]any{"_content": "partial"}}}
	s, _ := mount(t, map[string]func(map[string]any) any{"Auth": fixed(first)})
	token, err := s.Login(context.Background(), "c@exemple.fr", "x", mail.Device{})
	var second *mail.SecondFactor
	if !errors.As(err, &second) || second.Token != "partial" || token != "" {
		t.Fatalf("%q, %v", token, err)
	}
	s, f := mount(t, map[string]func(map[string]any) any{"Auth": fixed(map[string]any{"authToken": []any{map[string]any{"_content": "session"}}})})
	if token, _, err = s.LoginCode(context.Background(), "c@exemple.fr", "partial", "123456", false); err != nil || token != "session" {
		t.Fatalf("%q, %v", token, err)
	}
	r := f.last("Auth").Body
	if token := r["authToken"].(map[string]any); token["_content"] != "partial" || token["verifyAccount"] != true {
		t.Errorf("token: %v", token)
	}
	if r["twoFactorCode"].(map[string]any)["_content"] != "123456" || r["password"] != nil {
		t.Errorf("request: %v", r)
	}
	for code, want := range map[string]error{
		"account.AUTH_FAILED":            mail.ErrCredentials,
		"account.TWO_FACTOR_AUTH_FAILED": mail.ErrCredentials,
		"service.AUTH_EXPIRED":           mail.ErrSession,
		"service.AUTH_REQUIRED":          mail.ErrSession,
		"account.CHANGE_PASSWORD":        mail.ErrPasswordExpired,
	} {
		s, _ = mount(t, map[string]func(map[string]any) any{"Auth": fixed(newFault(code))})
		if _, _, err = s.LoginCode(context.Background(), "c@exemple.fr", "partial", "000000", false); !errors.Is(err, want) {
			t.Errorf("%s: %v", code, err)
		}
	}
	// A password has no token to expire: this stays a refusal.
	s, _ = mount(t, map[string]func(map[string]any) any{"Auth": fixed(newFault("service.AUTH_REQUIRED"))})
	if _, err = s.Login(context.Background(), "c@exemple.fr", "x", mail.Device{}); !errors.Is(err, mail.ErrCredentials) {
		t.Errorf("password: %v", err)
	}
}

// The rights of a folder under a share, which the sidebar does not list.
func TestFolderRights(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetEffectiveFolderPerms": fixed(map[string]any{"folder": []any{map[string]any{"perm": "rwidx"}}}),
	})
	if got, err := s.FolderRights(ctxSession, "zid:77"); err != nil || got != "rwidx" {
		t.Fatalf("%q, %v", got, err)
	}
	if got := f.last("GetEffectiveFolderPerms").Body["folder"]; got.(map[string]any)["l"] != "zid:77" {
		t.Errorf("request: %v", got)
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"GetEffectiveFolderPerms": fixed(newFault("service.WRONG_HOST"))})
	if _, err := s.FolderRights(ctxSession, "zid:77"); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("a refusal means no known right: %v", err)
	}
}

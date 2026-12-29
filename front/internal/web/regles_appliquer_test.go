// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// ruleStore is the demo account with a folder « Gros » of n messages, numbered from n down to 1, the
// most recent first; a share and a folder in the trash that hold messages; the account's
// zimbraFilterBatchSize; the rule applied records what it ran on, and changes one message in ten.
type ruleStore struct {
	*demo.Store
	n, batch int
	moved    bool // the rule takes the messages it runs on out of the folder
	applied  *[]string
	listed   *[]int // the size of each listing asked
}

func newRuleStore(n, batch int) ruleStore {
	return ruleStore{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), n: n, batch: batch, applied: new([]string), listed: new([]int)}
}

func (s ruleStore) Folders(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.Folders(ctx)
	return append(l, mail.Folder{ID: "900", Name: "Gros", Count: s.n},
		mail.Folder{ID: "zid:901", Name: "Partagé", Count: 12, Share: true},
		mail.Folder{ID: "902", Name: "Corbeille / Vieux", Count: 5, Trash: true},
		mail.Folder{ID: "t-Gros", Name: "Gros", Count: 3, IsTag: true}), err
}

func (s ruleStore) FilterBatch(context.Context) (int, error) { return s.batch, nil }

func (s ruleStore) FolderMessages(ctx context.Context, folder, after string, limit int) ([]string, string, error) {
	if folder != "900" {
		return s.Store.FolderMessages(ctx, folder, after, limit)
	}
	*s.listed = append(*s.listed, limit)
	from := s.n
	if after != "" {
		id, _, _ := strings.Cut(after, ":")
		k, err := strconv.Atoi(id)
		if err != nil {
			return nil, "", mail.ErrNotFound
		}
		from = k - 1
	}
	var ids []string
	for k := from; k > 0 && len(ids) < limit; k-- {
		ids = append(ids, strconv.Itoa(k))
	}
	if len(ids) == 0 || from-len(ids) <= 0 {
		return ids, "", nil
	}
	last := ids[len(ids)-1]
	return ids, last + ":" + last + "000", nil
}

func (s ruleStore) ApplyRule(_ context.Context, _ mail.FilterSet, _ string, ids []string) (int, error) {
	*s.applied = append(*s.applied, ids...)
	return len(ids) / 10, nil
}

// postScript sends what the page's script sends: the form, and HX-Request.
func postScript(t *testing.T, h http.Handler, target string, form url.Values) (*http.Response, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("HX-Request", "true")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Result().Body)
	return w.Result(), string(body)
}

const applyAddress = "/ng/reglages/regles/appliquer"

// The folders offered: the account's own that hold mail, each with its count; neither a share, nor
// what lies in the trash, nor an empty folder, nor a label.
func TestApplyRuleChoice(t *testing.T) {
	h := serverWith(t, newRuleStore(250, 10000))
	res, body := get(t, h, applyAddress+"?nom=Factures", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Appliquer « Factures »") || !strings.Contains(body, `<option value="900">Gros · 250 mails</option>`) ||
		!strings.Contains(body, `<option value="2">Boîte de réception · `) {
		t.Errorf("%d %s", res.StatusCode, body)
	}
	for _, no := range []string{`value="zid:901"`, `value="902"`, `value="flag"`, `value="6"`, `value="t-`} {
		if strings.Contains(body, no) {
			t.Errorf("proposé : %s", no)
		}
	}
	if res, _ := get(t, h, applyAddress+"?nom=Inconnu", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("filtre inconnu : %d", res.StatusCode)
	}
	if _, body := get(t, serverWith(t, noMail{newRuleStore(0, 10000).Store}), applyAddress+"?nom=Factures", nil); !strings.Contains(body, "Aucun de vos dossiers ne contient de mail.") ||
		strings.Contains(body, `id="a-dossier"`) {
		t.Errorf("sans mail : %s", body)
	}
}

// noMail is an account whose folders hold no mail.
type noMail struct{ *demo.Store }

func (s noMail) Folders(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.Folders(ctx)
	for i := range l {
		l[i].Count = 0
	}
	return l, err
}

// The confirmation names the folder and its count, and changes nothing; a folder not offered, or
// above the server's batch size, is refused before anything.
func TestApplyRuleConfirms(t *testing.T) {
	st := newRuleStore(250, 10000)
	h := serverWith(t, st)
	res, body := sendForm(t, h, applyAddress, url.Values{"nom": {"Factures"}, "dossier": {"900"}})
	for _, want := range []string{"<strong>les 250 mails de « Gros »</strong>", "à son arrivée : ranger dans Projets, étiqueter Finance.</p>", "Appliquer aux 250 mails", `name="etape" value="lancer"`,
		`name="total" value="250"`, `name="vus" value="0"`, `name="depuis" value=""`, "data-filtrage-lancer", `href="/ng/reglages/filtres" data-filtrage-quitter>Annuler`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if res.StatusCode != http.StatusOK || len(*st.applied) != 0 || len(*st.listed) != 0 {
		t.Errorf("la confirmation n'applique rien : %d %v", res.StatusCode, *st.applied)
	}
	if strings.Contains(body, "suppression est définitive") || strings.Contains(body, "ignorés ici") {
		t.Error("ni suppression ni transfert dans « Factures »")
	}
	for _, folder := range []string{"zid:901", "902", "flag", "6", "t-Finance", ""} {
		if res, _ := sendForm(t, h, applyAddress, url.Values{"nom": {"Factures"}, "dossier": {folder}}); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%q : %d", folder, res.StatusCode)
		}
		if res, _ := sendForm(t, h, applyAddress, url.Values{"nom": {"Factures"}, "dossier": {folder}, "etape": {"lancer"}, "vus": {"0"}, "modifies": {"0"}, "total": {"5"}}); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("lancer %q : %d", folder, res.StatusCode)
		}
	}
	if res, _ := sendForm(t, h, applyAddress, url.Values{"nom": {"Inconnu"}, "dossier": {"900"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("filtre inconnu : %d", res.StatusCode)
	}
	// Above the server's batch size: in how many batches, never refused.
	for _, c := range []struct {
		n, batch int
		want     string
	}{
		{501, 500, "Le dossier dépasse ce que le serveur traite en une fois (500 mails) : le filtre passera en 6 lots de 100, l’un après l’autre."},
		{50001, 10000, "(10000 mails) : le filtre passera en 501 lots de 100,"},
		{120, 50, "(50 mails) : le filtre passera en 3 lots de 50,"},
		{500, 500, ""},
	} {
		res, body := sendForm(t, serverWith(t, newRuleStore(c.n, c.batch)), applyAddress, url.Values{"nom": {"Factures"}, "dossier": {"900"}})
		if res.StatusCode != http.StatusOK || c.want != "" && !strings.Contains(body, c.want) || c.want == "" && strings.Contains(body, "dépasse") ||
			!strings.Contains(body, fmt.Sprintf(`data-taille-lot="%d"`, min(100, c.batch))) {
			t.Errorf("%d mails, %d à la fois : %d %s", c.n, c.batch, res.StatusCode, body)
		}
	}
	if _, body := sendForm(t, serverWith(t, newRuleStore(1, 500)), applyAddress, url.Values{"nom": {"Factures"}, "dossier": {"900"}}); !strings.Contains(body, "le seul mail de « Gros »") || !strings.Contains(body, "Appliquer au mail<") {
		t.Errorf("un seul : %s", body)
	}
	r := httptest.NewRequest(http.MethodPost, applyAddress, strings.NewReader("nom=Factures&dossier=900"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-Front", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("sans jeton : %d", w.Code)
	}
}

// What the server leaves out on a message already received is said, and a deletion warned of: it
// is for good.
func TestApplyRuleWarns(t *testing.T) {
	st := newRuleStore(10, 10000)
	h := serverWith(t, st)
	for _, r := range []mail.Rule{
		{Name: "Purge", Active: true, Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompContains, Value: "pub"}}, Delete: true},
		{Name: "Renvoi", Active: true, Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompContains, Value: "x"}}, Redirect: "ailleurs@exemple.fr"},
	} {
		if err := st.SaveRule(t.Context(), mail.Incoming, "", r); err != nil {
			t.Fatal(err)
		}
	}
	_, body := sendForm(t, h, applyAddress, url.Values{"nom": {"Purge"}, "dossier": {"900"}})
	if !strings.Contains(body, "Ce filtre supprime : sur un mail déjà reçu, la suppression est définitive, sans passer par la corbeille.") || !strings.Contains(body, "à son arrivée : supprimer.</p>") {
		t.Errorf("suppression : %s", body)
	}
	_, body = sendForm(t, h, applyAddress, url.Values{"nom": {"Renvoi"}, "dossier": {"900"}})
	if !strings.Contains(body, "Le transfert, la réponse automatique, la notification et le rejet ne valent que pour un mail qui arrive") || strings.Contains(body, "définitive") {
		t.Errorf("transfert : %s", body)
	}
	for _, u := range []string{mail.UnknownReply, mail.UnknownNotify, mail.UnknownReject} {
		st.Rules_ = append(st.Rules_, mail.Rule{Name: "Avancé " + u, Active: true, Advanced: true, Unknown: []string{"variables", u}})
		if _, body := sendForm(t, h, applyAddress, url.Values{"nom": {"Avancé " + u}, "dossier": {"900"}}); !strings.Contains(body, "ignorés ici") || !strings.Contains(body, "comme à son arrivée.</p>") {
			t.Errorf("%s d'un filtre avancé", u)
		}
	}
	// The folder by its name; an advanced rule, whose actions the screen reads only in part, without them.
	st.Rules_ = append(st.Rules_, mail.Rule{Name: "Réception", Active: true, Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompContains, Value: "x"}}, Folder: "/Inbox"},
		mail.Rule{Name: "Avancé étiquette", Active: true, Advanced: true, Tag: "Finance", Unknown: []string{"variables"}})
	if _, body := sendForm(t, h, applyAddress, url.Values{"nom": {"Réception"}, "dossier": {"900"}}); !strings.Contains(body, "à son arrivée : ranger dans Boîte de réception.</p>") {
		t.Errorf("le nom du dossier : %s", body)
	}
	if _, body := sendForm(t, h, applyAddress, url.Values{"nom": {"Avancé étiquette"}, "dossier": {"900"}}); !strings.Contains(body, "comme à son arrivée.</p>") {
		t.Errorf("un filtre avancé : %s", body)
	}
	st.Rules_ = append(st.Rules_, mail.Rule{Name: "Avancé journal", Active: true, Advanced: true, Unknown: []string{"journal"}})
	if _, body := sendForm(t, h, applyAddress, url.Values{"nom": {"Avancé journal"}, "dossier": {"900"}}); strings.Contains(body, "ignorés ici") {
		t.Error("un journal n'est pas ignoré")
	}
}

// The run, as the page's script follows it: a batch at a time, each message once, the most recent
// first, until the folder is done.
func TestApplyRuleRuns(t *testing.T) {
	st := newRuleStore(250, 10000)
	h := serverWith(t, st)
	form := url.Values{"nom": {"Factures"}, "dossier": {"900"}, "etape": {"lancer"}, "vus": {"0"}, "modifies": {"0"}, "total": {"250"}, "depuis": {""}}
	var runs []ruleRun
	for range 10 {
		res, body := postScript(t, h, applyAddress, form)
		var run ruleRun
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/json" || json.Unmarshal([]byte(body), &run) != nil {
			t.Fatalf("%d %s", res.StatusCode, body)
		}
		runs = append(runs, run)
		if run.Next == "" {
			break
		}
		form.Set("vus", strconv.Itoa(run.Seen))
		form.Set("modifies", strconv.Itoa(run.Changed))
		form.Set("total", strconv.Itoa(run.Total))
		form.Set("depuis", run.Next)
	}
	want := []ruleRun{
		{Seen: 100, Total: 250, Changed: 10, Next: "151:151000", Message: "100 mails traités sur 250, 10 modifiés…", Stopped: "Filtrage arrêté : 100 mails traités sur 250, 10 modifiés."},
		{Seen: 200, Total: 250, Changed: 20, Next: "51:51000", Message: "200 mails traités sur 250, 20 modifiés…", Stopped: "Filtrage arrêté : 200 mails traités sur 250, 20 modifiés."},
		{Seen: 250, Total: 250, Changed: 25, Message: "Filtrage terminé : 250 mails traités, 25 modifiés.", Stopped: "Filtrage arrêté : 250 mails traités sur 250, 25 modifiés."},
	}
	if !slices.Equal(runs, want) {
		t.Errorf("%+v", runs)
	}
	var all []string
	for k := 250; k > 0; k-- {
		all = append(all, strconv.Itoa(k))
	}
	if !slices.Equal(*st.applied, all) || !slices.Equal(*st.listed, []int{100, 100, 100}) {
		t.Errorf("appliqué : %d mails, listes %v", len(*st.applied), *st.listed)
	}
}

// Without the script, a page per batch, with what the next one needs and « Continuer »; the last one
// says it is done.
func TestApplyRuleRunsWithoutScript(t *testing.T) {
	h := serverWith(t, newRuleStore(150, 10000))
	res, body := sendForm(t, h, applyAddress, url.Values{"nom": {"Factures"}, "dossier": {"900"}, "etape": {"lancer"}, "vus": {"0"}, "modifies": {"0"}, "total": {"150"}})
	for _, want := range []string{`<progress max="150" value="100">`, "100 mails traités sur 150, 10 modifiés…", `name="depuis" value="51:51000"`, `name="vus" value="100"`,
		`name="modifies" value="10"`, ">Continuer</button>", ">Arrêter</a>"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if res.StatusCode != http.StatusOK || strings.Contains(body, "data-filtrage-lancer") {
		t.Errorf("%d : le lot suivant part d'un bouton ordinaire", res.StatusCode)
	}
	_, body = sendForm(t, h, applyAddress, url.Values{"nom": {"Factures"}, "dossier": {"900"}, "etape": {"lancer"}, "vus": {"100"}, "modifies": {"10"}, "total": {"150"}, "depuis": {"51:51000"}})
	if !strings.Contains(body, "Filtrage terminé : 150 mails traités, 15 modifiés.") || strings.Contains(body, ">Continuer<") || !strings.Contains(body, ">Retour aux filtres</a>") {
		t.Errorf("fin : %s", body)
	}
}

// A request never runs on more messages than the account's batch size, but the run goes on past it,
// as Classic's; messages arrived since the confirmation raise the total.
func TestApplyRuleBatchBounded(t *testing.T) {
	st := newRuleStore(250, 60)
	h := serverWith(t, st)
	form := url.Values{"nom": {"Factures"}, "dossier": {"900"}, "etape": {"lancer"}, "vus": {"0"}, "modifies": {"0"}, "total": {"120"}, "depuis": {""}}
	var last ruleRun
	for range 10 {
		_, body := postScript(t, h, applyAddress, form)
		if err := json.Unmarshal([]byte(body), &last); err != nil {
			t.Fatal(body)
		}
		if last.Next == "" {
			break
		}
		form.Set("vus", strconv.Itoa(last.Seen))
		form.Set("modifies", strconv.Itoa(last.Changed))
		form.Set("total", strconv.Itoa(last.Total))
		form.Set("depuis", last.Next)
	}
	if last.Seen != 250 || last.Total != 250 || len(*st.applied) != 250 || !slices.Equal(*st.listed, []int{60, 60, 60, 60, 60}) {
		t.Errorf("%+v, %d appliqués, listes %v", last, len(*st.applied), *st.listed)
	}
	for _, c := range []url.Values{
		{"vus": {"-1"}, "modifies": {"0"}, "total": {"150"}},
		{"vus": {"10"}, "modifies": {"11"}, "total": {"150"}},
		{"vus": {"0"}, "modifies": {"-1"}, "total": {"150"}},
		{"vus": {"x"}, "modifies": {"0"}, "total": {"150"}},
		{"vus": {"0"}, "modifies": {"0"}, "total": {"-1"}},
		{"vus": {"0"}, "modifies": {"0"}},
	} {
		c.Set("nom", "Factures")
		c.Set("dossier", "900")
		c.Set("etape", "lancer")
		if res, _ := postScript(t, h, applyAddress, c); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%v : %d", c, res.StatusCode)
		}
	}
	if len(*st.applied) != 250 {
		t.Errorf("refusés sans rien appliquer : %d", len(*st.applied))
	}
}

// The demo's listing resumes after the last message listed even when it has left the folder: each
// message of the inbox once, none skipped.
func TestDemoFolderMessagesResume(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	ctx := mail.WithMessages(t.Context(), true)
	count := func() int {
		f, _ := account.Folders(ctx)
		return f[slices.IndexFunc(f, func(d mail.Folder) bool { return d.ID == "2" })].Count
	}
	n := count()
	// Without moving anything: each once, the most recent first.
	var seen []string
	for after := ""; ; {
		ids, next, err := account.FolderMessages(ctx, "2", after, 2)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, ids...)
		if next == "" {
			break
		}
		after = next
	}
	dates := make([]time.Time, len(seen))
	for i, id := range seen {
		m, err := account.Message(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		dates[i] = m.Date
	}
	if len(seen) != n || !slices.IsSortedFunc(dates, func(a, b time.Time) int { return b.Compare(a) }) {
		t.Errorf("sans déplacer : %v, %v", seen, dates)
	}
	var all []string
	for after := ""; ; {
		ids, next, err := account.FolderMessages(ctx, "2", after, 2)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, ids...)
		// The two listed leave the inbox, as a rule that files them elsewhere.
		if err := account.Act(ctx, strings.Join(ids, ","), mail.Move, "257"); err != nil {
			t.Fatal(err)
		}
		if next == "" {
			break
		}
		after = next
	}
	sorted := slices.Clone(all)
	slices.Sort(sorted)
	if n < 4 || len(all) != n || len(slices.Compact(sorted)) != n || count() != 0 {
		t.Errorf("%d dans la réception, %d listés : %v ; restés %d", n, len(all), all, count())
	}
}

// Le serveur applique une règle par son nom : avec deux règles de ce nom on ne sait pas laquelle il lancerait, et une règle peut supprimer des
// messages. Rien n'est proposé ni lancé, et la page dit de renommer l'une des deux.
func TestApplyRefusesAnAmbiguousName(t *testing.T) {
	st := newRuleStore(250, 10000)
	for _, v := range []string{"un", "deux"} {
		st.Rules_ = append(st.Rules_, mail.Rule{Name: "Doublon", Active: true, All: true, Delete: true,
			Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompContains, Value: v}}})
	}
	h := serverWith(t, st)
	res, body := get(t, h, applyAddress+"?nom=Doublon", nil)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Deux filtres portent ce nom") || strings.Contains(body, `id="a-dossier"`) {
		t.Errorf("le formulaire : %d %s", res.StatusCode, body)
	}
	res, _ = sendForm(t, h, applyAddress, url.Values{"nom": {"Doublon"}, "dossier": {"900"}, "etape": {"lancer"}, "vus": {"0"}, "modifies": {"0"}, "total": {"250"}, "depuis": {""}})
	if res.StatusCode != http.StatusUnprocessableEntity || len(*st.applied) != 0 {
		t.Errorf("l'application : %d, lancée %v", res.StatusCode, *st.applied)
	}
	// Une règle au nom unique s'applique toujours.
	if res, _ := get(t, h, applyAddress+"?nom=Factures", nil); res.StatusCode != http.StatusOK {
		t.Errorf("un nom unique : %d", res.StatusCode)
	}
}

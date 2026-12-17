package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	zmail "github.com/fluid-ng/modules/front/internal/mail"
)

// Option is a choice of a dropdown list.
type Option struct {
	Value, Name string
	Chosen      bool
}

// RuleView is a rule displayed in the settings.
type RuleView struct {
	zmail.Rule
	If, Then string
}

// RowCondition is a condition as the form presents it: the missing attachment is a field, and an
// inverted condition a comparison.
type RowCondition struct {
	Field, Comparison, Header, Value string
	Subject, Part, LetterCase        string
	Comparisons                      []Option
	WithoutValue                     bool
}

// RuleFormView is a rule's form.
type RuleFormView struct {
	SettingsHeader
	Old            string
	Direction      string // "envoi" for rules on sent mail
	Back           string // the mail this filter was started from
	Rule           zmail.Rule
	Rows           []RowCondition
	Fields, Topics []Option
	Parts          []Option
	Table          string // comparisons by field, for reglages.js
	Folders, Tags  []Option
}

func option(value, name string) Option { return Option{Value: value, Name: name} }

var (
	fieldsRule = []Option{option(zmail.FieldFrom, "De"), option(zmail.FieldTo, "À"), option(zmail.FieldCc, "Cc"), option(zmail.FieldToOrCc, "À ou Cc"),
		option(zmail.FieldBcc, "Cci"), option(zmail.FieldSubject, "Objet"), option(zmail.FieldBody, "Corps du message"), option(zmail.FieldHeader, "En-tête"),
		option(zmail.FieldAttachment, "Pièce jointe"), option(zmail.FieldSize, "Taille"), option(zmail.FieldDate, "Date"), option(zmail.FieldAddressBook, "Carnet d’adresses"),
		option(zmail.FieldInvitation, "Invitation"), option(zmail.FieldExchange, "Message"), option(zmail.FieldReceipt, "Accusé de réception")}
	topicsRule = []Option{option(zmail.FieldFrom, "De"), option(zmail.FieldTo, "À"), option(zmail.FieldCc, "Cc"), option(zmail.FieldToOrCc, "À ou Cc")}
	partsRule  = []Option{option("", "Adresse entière"), option(zmail.PartDomain, "Domaine"), option(zmail.PartLocal, "Avant le @")}

	textRule = []Option{option(zmail.CompContains, "contient"), option("!"+zmail.CompContains, "ne contient pas"),
		option(zmail.CompIs, "est"), option("!"+zmail.CompIs, "n’est pas"),
		option(zmail.CompPattern, "correspond à"), option("!"+zmail.CompPattern, "ne correspond pas à")}
	presenceRule = []Option{option(zmail.CompExists, "existe"), option("!"+zmail.CompExists, "n’existe pas")}

	// comparisonsRule lists what each field can be compared with.
	comparisonsRule = map[string][]Option{
		zmail.FieldFrom: textRule, zmail.FieldTo: textRule, zmail.FieldCc: textRule, zmail.FieldToOrCc: textRule, zmail.FieldBcc: textRule,
		zmail.FieldSubject:    slices.Concat(textRule, presenceRule),
		zmail.FieldHeader:     slices.Concat(textRule, presenceRule),
		zmail.FieldBody:       {option(zmail.CompContains, "contient"), option("!"+zmail.CompContains, "ne contient pas")},
		zmail.FieldAttachment: {option(zmail.CompExists, "présente"), option("!"+zmail.CompExists, "absente")},
		zmail.FieldSize: {option(zmail.CompPlus, "supérieure à"), option("!"+zmail.CompPlus, "n’est pas supérieure à"),
			option(zmail.CompMinus, "inférieure à"), option("!"+zmail.CompMinus, "n’est pas inférieure à")},
		zmail.FieldDate: {option(zmail.CompBefore, "avant le"), option("!"+zmail.CompBefore, "à partir du"),
			option(zmail.CompAfter, "après le"), option("!"+zmail.CompAfter, "jusqu’au")},
		zmail.FieldAddressBook: {option(zmail.CompContacts, "est dans mes contacts"), option("!"+zmail.CompContacts, "n’est pas dans mes contacts"),
			option(zmail.CompFrequent, "est un contact fréquent"), option("!"+zmail.CompFrequent, "n’est pas un contact fréquent"),
			option(zmail.CompMe, "est moi"), option("!"+zmail.CompMe, "n’est pas moi")},
		zmail.FieldInvitation: {option(zmail.CompRequest, "est une invitation"), option("!"+zmail.CompRequest, "n’est pas une invitation"),
			option(zmail.CompResponse, "est une réponse à une invitation"), option("!"+zmail.CompResponse, "n’est pas une réponse à une invitation")},
		zmail.FieldExchange: {option(zmail.CompLance, "dans un échange que j’ai lancé"), option("!"+zmail.CompLance, "pas dans un échange que j’ai lancé"),
			option(zmail.CompParticipates, "dans un échange où j’ai écrit"), option("!"+zmail.CompParticipates, "pas dans un échange où j’ai écrit"),
			option(zmail.CompBulk, "est un envoi en nombre"), option("!"+zmail.CompBulk, "n’est pas un envoi en nombre"),
			option(zmail.CompList, "vient d’une liste de diffusion"), option("!"+zmail.CompList, "ne vient pas d’une liste de diffusion"),
			option(zmail.CompHigh, "d’importance haute"), option(zmail.CompNormal, "d’importance normale"), option(zmail.CompLow, "d’importance basse"),
			option(zmail.CompFlagged, "est suivi"), option("!"+zmail.CompFlagged, "n’est pas suivi"),
			option(zmail.CompHighPriority, "est prioritaire"), option("!"+zmail.CompHighPriority, "n’est pas prioritaire"),
			option(zmail.CompRead, "est lu"), option("!"+zmail.CompRead, "n’est pas lu")},
		zmail.FieldReceipt: {option(zmail.CompExists, "est un accusé de lecture"), option("!"+zmail.CompExists, "n’est pas un accusé de lecture")},
	}

	sizeRule   = regexp.MustCompile(`^\d{1,10}[KMG]?$`)
	nameHeader = regexp.MustCompile(`^[A-Za-z0-9-]{1,100}$`)
)

// comparisonTable is what reglages.js needs to follow a change of field.
func comparisonTable() string {
	b, _ := json.Marshal(comparisonsRule)
	return string(b)
}

func hasValue(field, comparison string) bool {
	switch field {
	case zmail.FieldAttachment, zmail.FieldReceipt, zmail.FieldAddressBook, zmail.FieldInvitation, zmail.FieldExchange:
		return false
	}
	return strings.TrimPrefix(comparison, "!") != zmail.CompExists
}

func nameOption(l []Option, value string) string {
	if i := slices.IndexFunc(l, func(o Option) bool { return o.Value == value }); i >= 0 {
		return l[i].Name
	}
	return value
}

func rowOf(c zmail.Condition) RowCondition {
	l := RowCondition{Field: c.Field, Comparison: c.Comparison, Header: c.Header, Value: c.Value, Part: c.Part}
	if c.Except {
		l.Comparison = "!" + c.Comparison
	}
	if c.Field == zmail.FieldAddressBook {
		l.Subject, l.Header = c.Header, ""
	}
	if c.LetterCase {
		l.LetterCase = "1"
	}
	return l
}

// ifRule summarizes a rule's conditions in one line.
func ifRule(r zmail.Rule) string {
	chunks := make([]string, 0, len(r.Conditions))
	for _, c := range r.Conditions {
		l := rowOf(c)
		subject := nameOption(fieldsRule, c.Field)
		switch c.Field {
		case zmail.FieldHeader:
			subject = c.Header
		case zmail.FieldAddressBook:
			subject = nameOption(topicsRule, c.Header)
		case zmail.FieldExchange, zmail.FieldInvitation, zmail.FieldReceipt:
			subject = "Le message"
		}
		chunk := subject + " " + nameOption(comparisonsRule[c.Field], l.Comparison)
		if c.Part != "" {
			chunk = subject + " (" + strings.ToLower(nameOption(partsRule, c.Part)) + ") " + nameOption(comparisonsRule[c.Field], l.Comparison)
		}
		switch {
		case c.Field == zmail.FieldSize || c.Field == zmail.FieldDate:
			chunk += " " + c.Value
		case hasValue(c.Field, c.Comparison):
			chunk += " « " + c.Value + " »"
		}
		if c.LetterCase {
			chunk += " (casse exacte)"
		}
		chunks = append(chunks, chunk)
	}
	if r.All {
		return strings.Join(chunks, " et ")
	}
	return strings.Join(chunks, " ou ")
}

// thenRule summarizes what it does.
func thenRule(r zmail.Rule, names map[string]string) string {
	var l []string
	if r.Folder != "" {
		name := names[r.Folder]
		if name == "" {
			name = strings.TrimPrefix(r.Folder, "/")
		}
		l = append(l, "ranger dans "+name)
	}
	if r.Tag != "" {
		l = append(l, "étiqueter "+r.Tag)
	}
	if r.Redirect != "" {
		l = append(l, "rediriger vers "+r.Redirect)
	}
	if r.Flagged {
		l = append(l, "marquer comme suivi")
	}
	if r.Read {
		l = append(l, "marquer comme lu")
	}
	if r.HighPriority {
		l = append(l, "marquer comme prioritaire")
	}
	if r.Keep {
		l = append(l, "garder")
	}
	if r.Delete {
		l = append(l, "supprimer")
	}
	if r.Stop {
		l = append(l, "s’arrêter là")
	}
	return strings.Join(l, ", ")
}

// namesFolders gives the displayed name of each path. An unreadable folder list must not close the
// settings: the path will be displayed.
func (s *Server) namesFolders(ctx context.Context) map[string]string {
	names := map[string]string{}
	folders, err := s.store.Folders(ctx)
	if err != nil {
		return names
	}
	for _, d := range folders {
		if d.Path != "" {
			names[d.Path] = d.Name
		}
	}
	return names
}

// optionsRule prepares the form's lists. A folder or label that has disappeared remains offered:
// saving another change must not silently erase them.
func (s *Server) optionsRule(ctx context.Context, v *RuleFormView) error {
	folders, err := s.store.Folders(ctx)
	if err != nil {
		return err
	}
	folder, tag := v.Rule.Folder, v.Rule.Tag
	for _, d := range folders {
		switch {
		case d.IsTag:
			v.Tags = append(v.Tags, Option{Value: d.Name, Name: d.Name, Chosen: d.Name == tag})
			if d.Name == tag {
				tag = ""
			}
		case mailFolder(d):
			v.Folders = append(v.Folders, Option{Value: d.Path, Name: d.Name, Chosen: d.Path == folder})
			if d.Path == folder {
				folder = ""
			}
		}
	}
	if folder != "" {
		v.Folders = append(v.Folders, Option{Value: folder, Name: strings.TrimPrefix(folder, "/"), Chosen: true})
	}
	if tag != "" {
		v.Tags = append(v.Tags, Option{Value: tag, Name: tag, Chosen: true})
	}
	return nil
}

func (s *Server) renderFormRule(w http.ResponseWriter, r *http.Request, v RuleFormView, code int) {
	if err := s.optionsRule(r.Context(), &v); err != nil {
		s.failure(w, r, err)
		return
	}
	failure := v.Error
	v.SettingsHeader, v.Fields, v.Topics, v.Parts, v.Table = s.settingsHeader(w, r, "filtres"), fieldsRule, topicsRule, partsRule, comparisonTable()
	v.Error = failure
	if len(v.Rows) == 0 {
		v.Rows = []RowCondition{{Field: zmail.FieldFrom, Comparison: zmail.CompContains}}
	}
	for i := range v.Rows {
		l := &v.Rows[i]
		l.Comparisons, l.WithoutValue = comparisonsRule[l.Field], !hasValue(l.Field, l.Comparison)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, "regle-form", v)
}

// filterSetOf reads which rules a page is about.
func filterSetOf(r *http.Request) (zmail.FilterSet, string) {
	if r.FormValue("sens") == "envoi" {
		return zmail.Outgoing, "envoi"
	}
	return zmail.Incoming, ""
}

func (s *Server) rulesPage(direction, ok string) string {
	q := url.Values{}
	if direction != "" {
		q.Set("sens", direction)
	}
	if ok != "" {
		q.Set("ok", ok)
	}
	if len(q) == 0 {
		return s.prefix + "/reglages/filtres"
	}
	return s.prefix + "/reglages/filtres?" + q.Encode()
}

// formRule opens a rule, or an empty form without a name in the address.
func (s *Server) formRule(w http.ResponseWriter, r *http.Request) {
	set, direction := filterSetOf(r)
	name := r.URL.Query().Get("nom")
	if folder, conv := r.URL.Query().Get("fil"), r.URL.Query().Get("conv"); name == "" && conv != "" {
		m, err := s.mailInFolder(r.Context(), folder, conv)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		c, name, sent := filterFromMail(m)
		v := RuleFormView{Rule: zmail.Rule{Active: true, Name: name}, Rows: []RowCondition{rowOf(c)},
			Back: s.prefix + "/d/" + url.PathEscape(folder) + "/m/" + url.PathEscape(conv)}
		if sent {
			v.Direction = "envoi"
		}
		s.renderFormRule(w, r, v, http.StatusOK)
		return
	}
	if name == "" {
		s.renderFormRule(w, r, RuleFormView{Direction: direction, Rule: zmail.Rule{Active: true}}, http.StatusOK)
		return
	}
	rules, err := s.store.Rules(r.Context(), set)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	i := slices.IndexFunc(rules, func(e zmail.Rule) bool { return e.Name == name })
	if i < 0 || rules[i].Advanced {
		// An advanced rule does not open: saving it would truncate it.
		s.failure(w, r, zmail.ErrNotFound)
		return
	}
	v := RuleFormView{Old: name, Direction: direction, Rule: rules[i]}
	for _, c := range rules[i].Conditions {
		v.Rows = append(v.Rows, rowOf(c))
	}
	s.renderFormRule(w, r, v, http.StatusOK)
}

// ruleFromMailLink opens the filter form filled from a conversation.
func (s *Server) ruleFromMailLink(folder, conv string) string {
	return s.prefix + "/reglages/regles/modifier?fil=" + url.QueryEscape(folder) + "&conv=" + url.QueryEscape(conv)
}

// filterFromMail proposes what mail like this one has in common: its mailing list when it has one,
// its sender otherwise, and for mail we sent, its first recipient, in the rules on sent mail.
// Classic adds the Cc and the exact subject, and such a filter never matches again.
func filterFromMail(m *zmail.Message) (c zmail.Condition, name string, sent bool) {
	switch {
	case m.ListID != "":
		c, name = zmail.Condition{Field: zmail.FieldHeader, Header: "List-Id", Comparison: zmail.CompContains, Value: m.ListID}, "Liste "+m.ListID
	case m.FolderID == zmail.FolderSent && len(m.ListTo) > 0:
		a := m.ListTo[0]
		c, name, sent = zmail.Condition{Field: zmail.FieldTo, Comparison: zmail.CompContains, Value: a.Email}, "Messages à "+cmp.Or(a.Name, a.Email), true
	default:
		c, name = zmail.Condition{Field: zmail.FieldFrom, Comparison: zmail.CompContains, Value: m.Email}, "Messages de "+cmp.Or(m.From, m.Email)
	}
	if r := []rune(name); len(r) > 128 {
		name = string(r[:128])
	}
	return c, name, sent
}

// conditionOf translates a form line, and says what is wrong.
func conditionOf(l RowCondition) (zmail.Condition, string) {
	options, known := comparisonsRule[l.Field]
	if !known {
		return zmail.Condition{Field: l.Field}, "Ce champ n’existe pas."
	}
	if !slices.ContainsFunc(options, func(o Option) bool { return o.Value == l.Comparison }) {
		return zmail.Condition{Field: l.Field}, "Cette comparaison n’existe pas pour ce champ."
	}
	c := zmail.Condition{Field: l.Field, Comparison: strings.TrimPrefix(l.Comparison, "!"), Except: strings.HasPrefix(l.Comparison, "!")}
	switch l.Field {
	case zmail.FieldFrom, zmail.FieldTo, zmail.FieldCc, zmail.FieldToOrCc, zmail.FieldBcc:
		c.Value, c.LetterCase = strings.TrimSpace(l.Value), l.LetterCase != ""
		if l.Part == zmail.PartDomain || l.Part == zmail.PartLocal {
			c.Part = l.Part
		}
	case zmail.FieldSubject, zmail.FieldBody:
		c.Value, c.LetterCase = strings.TrimSpace(l.Value), l.LetterCase != ""
	case zmail.FieldHeader:
		c.Header, c.Value, c.LetterCase = strings.TrimSpace(l.Header), strings.TrimSpace(l.Value), l.LetterCase != ""
		if !nameHeader.MatchString(c.Header) {
			return c, "Écrivez le nom de l’en-tête, par exemple List-Id."
		}
	case zmail.FieldSize:
		c.Value = strings.ToUpper(strings.TrimSpace(l.Value))
		if !sizeRule.MatchString(c.Value) {
			return c, "Écrivez une taille comme 500K, 5M ou 2G."
		}
	case zmail.FieldDate:
		c.Value = strings.TrimSpace(l.Value)
		if _, err := time.Parse(time.DateOnly, c.Value); err != nil {
			return c, "Choisissez une date."
		}
	case zmail.FieldAddressBook:
		c.Header = l.Subject
		if !slices.ContainsFunc(topicsRule, func(o Option) bool { return o.Value == l.Subject }) {
			return c, "Choisissez l’adresse à vérifier."
		}
	}
	if c.Comparison == zmail.CompExists {
		c.Value, c.LetterCase = "", false
	}
	return c, ""
}

// ruleOfForm reads and checks the form. Without a reason for refusal, the rule is ready to go.
func ruleOfForm(r *http.Request) (zmail.Rule, []RowCondition, string) {
	f := r.PostForm
	e := zmail.Rule{Name: strings.TrimSpace(f.Get("nom")), Active: f.Get("active") != "", All: f.Get("mode") == "toutes",
		Folder: f.Get("dossier"), Tag: f.Get("etiquette"), Redirect: strings.TrimSpace(f.Get("rediriger")),
		Flagged: f.Get("suivi") != "", Read: f.Get("lu") != "", HighPriority: f.Get("prioritaire") != "", Keep: f.Get("garder") != "", Delete: f.Get("supprimer") != "", Stop: f.Get("arreter") != ""}
	fields, cmps, headers, values := f["champ"], f["comparaison"], f["entete"], f["valeur"]
	topics, parts, letterCases := f["sujet"], f["partie"], f["casse"]
	if len(cmps) != len(fields) || len(headers) != len(fields) || len(values) != len(fields) ||
		len(topics) != len(fields) || len(parts) != len(fields) || len(letterCases) != len(fields) {
		return e, nil, "Formulaire incomplet."
	}
	var rows []RowCondition
	pattern := ""
	for i := range fields {
		l := RowCondition{Field: fields[i], Comparison: cmps[i], Header: headers[i], Value: values[i],
			Subject: topics[i], Part: parts[i], LetterCase: letterCases[i]}
		if strings.TrimSpace(l.Value) == "" && hasValue(l.Field, l.Comparison) {
			continue // line left empty
		}
		rows = append(rows, l)
		c, m := conditionOf(l)
		if m != "" && pattern == "" {
			pattern = m
		}
		e.Conditions = append(e.Conditions, c)
	}
	switch {
	case pattern != "":
	case e.Name == "":
		pattern = "Donnez un nom à ce filtre."
	case utf8.RuneCountInString(e.Name) > 128 || strings.ContainsAny(e.Name, "\r\n"):
		pattern = "Ce nom ne convient pas : une ligne de 128 caractères au plus."
	case len(e.Conditions) == 0:
		pattern = "Ajoutez au moins une condition."
	case e.Folder == "" && e.Tag == "" && e.Redirect == "" && !e.Flagged && !e.Read && !e.HighPriority && !e.Keep && !e.Delete:
		pattern = "Choisissez ce que fait ce filtre."
	case e.Delete && (e.Folder != "" || e.Keep):
		pattern = "Un message supprimé ne peut pas aussi être rangé ou gardé."
	case e.Redirect != "":
		a, err := mail.ParseAddress(e.Redirect)
		if err != nil {
			pattern = "Cette adresse de redirection n’est pas valide."
		} else {
			e.Redirect = a.Address
		}
	}
	return e, rows, pattern
}

func (s *Server) saveRule(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	old := r.PostFormValue("ancien")
	set, direction := filterSetOf(r)
	e, rows, pattern := ruleOfForm(r)
	if pattern == "" {
		err := s.store.SaveRule(r.Context(), set, old, e)
		switch {
		case errors.Is(err, zmail.ErrExistsAlready):
			pattern = "Un filtre porte déjà ce nom."
		case errors.Is(err, zmail.ErrSession):
			s.failure(w, r, err)
			return
		case err != nil:
			// Nothing is lost: the form comes back with what was typed, and the list on the server
			// is untouched.
			s.log.Warn("filtre refusé", "err", err)
			pattern = "Le serveur a refusé ce filtre. Rien n’a changé."
		}
	}
	if pattern != "" {
		s.renderFormRule(w, r, RuleFormView{SettingsHeader: SettingsHeader{Error: pattern}, Old: old, Direction: direction, Rule: e, Rows: rows}, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, s.rulesPage(direction, "regle"), http.StatusSeeOther)
}

// actRule enables, moves or deletes a rule, without touching its content.
func (s *Server) actRule(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx, name, ok := r.Context(), r.PostFormValue("nom"), "regle"
	set, direction := filterSetOf(r)
	var err error
	switch r.PostFormValue("op") {
	case "activer":
		err = s.store.ActivateRule(ctx, set, name, true)
	case "desactiver":
		err = s.store.ActivateRule(ctx, set, name, false)
	case "monter":
		err = s.store.MoveRule(ctx, set, name, -1)
	case "descendre":
		err = s.store.MoveRule(ctx, set, name, 1)
	case "supprimer":
		err, ok = s.store.DeleteRule(ctx, set, name), "regle-supprimee"
	default:
		http.Error(w, "action inconnue", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	http.Redirect(w, r, s.rulesPage(direction, ok), http.StatusSeeOther)
}

// ApplyForm asks which folder to run a rule on.
type ApplyForm struct {
	SettingsHeader
	Name, Direction string
	Folders         []Option
}

func (s *Server) applyRuleForm(w http.ResponseWriter, r *http.Request) {
	_, direction := filterSetOf(r)
	f := ApplyForm{SettingsHeader: s.settingsHeader(w, r, "filtres"), Name: r.URL.Query().Get("nom"), Direction: direction}
	folders, err := s.store.Folders(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	for _, d := range folders {
		if !d.IsTag && d.View == "" && !d.Link && !d.Trash {
			f.Folders = append(f.Folders, Option{Value: d.ID, Name: d.Name})
		}
	}
	s.render(w, "rule-apply", f)
}

func (s *Server) applyRule(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	set, direction := filterSetOf(r)
	count, err := s.store.ApplyRule(r.Context(), set, r.PostFormValue("nom"), r.PostFormValue("dossier"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	http.Redirect(w, r, s.rulesPage(direction, "appliquee-"+strconv.Itoa(count)), http.StatusSeeOther)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Réglages › Comptes externes: the POP3 and IMAP mailboxes the server collects into the account
// (zimbraDataSource), as Classic's Préférences › Comptes adds them. The server checks neither the
// class of service nor the server it is asked to reach: the front does both (sources.go), lets only
// an encrypted connection be written, and bounds how often it makes the server connect elsewhere.

const (
	maxExternalName     = 128
	maxExternalUser     = 256
	maxExternalPassword = 1024
	maxExternalHost     = 128
	maxErrorShown       = 200 // of the server's last failure, which quotes the remote server
)

// remoteRules: tests, collections and saves that bring a password, per account
// (httpsec.LoginLimiter): each makes the server connect elsewhere. The address count is there for
// many accounts behind one; it is high, so that an office behind one address is not held back.
var remoteRules = httpsec.Rules{
	Pair:    httpsec.Rule{Limit: 10, Window: 15 * time.Minute},
	Address: httpsec.Rule{Limit: 100, Window: 15 * time.Minute},
	Account: httpsec.Rule{Limit: 10, Window: 15 * time.Minute},
}

const maxRemoteEntries = 10_000

// ExternalRow is an account of the list.
type ExternalRow struct {
	mail.ExternalAccount
	KindLabel, SecurityLabel string
	FolderName               string
	Collection               string // how often the server collects it
	Unsafe                   string // why its connection is not safe, if it is not
	Error                    string // the last failure, cut short
	Since                    string
	Refused                  string // its server no longer passes the address check (sources.go): why
	Allowed                  bool   // its kind is allowed: it may be changed and collected
	Trashable                bool   // its folder may go to the trash with it
}

// maxCheckTime bounds the checks of a listing's servers, together.
const maxCheckTime = 3 * time.Second

// ExternalView is the section.
type ExternalView struct {
	Settings mail.ExternalSettings
	Rows     []ExternalRow
}

var kindLabels = map[string]string{mail.ExternalPOP: "POP", mail.ExternalIMAP: "IMAP"}

var securityLabels = map[string]string{mail.SecuritySSL: "SSL/TLS", mail.SecurityStartTLS: "STARTTLS",
	mail.SecurityClear: i18n.Mark("no encryption"), mail.SecurityMaybeTLS: i18n.Mark("STARTTLS if possible")}

// unsafeText says why a connection made elsewhere is not one the front writes.
func unsafeText(l *i18n.Lang, security string) string {
	switch security {
	case mail.SecuritySSL, mail.SecurityStartTLS:
		return ""
	case mail.SecurityMaybeTLS:
		return l.T("This account's encryption is optional: without STARTTLS, the password goes in clear, without warning. Edit it to choose SSL/TLS or STARTTLS.")
	}
	return l.T("This account connects without encryption: the password goes in clear. Edit it to choose SSL/TLS or STARTTLS.")
}

// collectionText says how often the server collects, as it reports it.
func collectionText(l *i18n.Lang, a mail.ExternalAccount) string {
	if !a.Enabled {
		return l.T("Collection is off.")
	}
	d := a.Interval
	switch {
	case d <= 0:
		return l.T("No automatic collection: use 'Collect now'.")
	case d%(24*time.Hour) == 0 && d > 24*time.Hour:
		return l.Tf("Automatic collection every %d days.", int(d/(24*time.Hour)))
	case d == 24*time.Hour:
		return l.T("Automatic collection once a day.")
	case d%time.Hour == 0 && d > time.Hour:
		return l.Tf("Automatic collection every %d hours.", int(d/time.Hour))
	case d == time.Hour:
		return l.T("Automatic collection every hour.")
	case d > time.Minute:
		return l.Tf("Automatic collection every %d minutes.", int((d+time.Minute/2)/time.Minute))
	}
	return l.T("Automatic collection every minute.")
}

// cutText keeps a server's text short, on one line.
func cutText(s string, n int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// userFolder: the server's own folders (inbox, sent, root…) come before 256, and never go to the
// trash with an account.
func userFolder(id string) bool {
	n, err := strconv.Atoi(id)
	return err == nil && n >= 256
}

func (s *Server) foldersByID(ctx context.Context) map[string]string {
	names := map[string]string{}
	if folders, err := s.store.Folders(ctx); err == nil {
		for _, f := range folders {
			names[f.ID] = f.Name
		}
	}
	return names
}

func (s *Server) externalView(ctx context.Context) (*ExternalView, error) {
	settings, err := s.store.ExternalSettings(ctx)
	if err != nil {
		return nil, err
	}
	accounts, err := s.store.ExternalAccounts(ctx)
	if err != nil {
		return nil, err
	}
	v := &ExternalView{Settings: settings}
	names := s.foldersByID(ctx)
	loc, l := s.store.Timezone(ctx), i18n.From(ctx)
	// Each server is checked again, as at a test or a save: its name may lead elsewhere since. One
	// that no longer passes shows why, and not what its last collection reported.
	checking, cancel := context.WithTimeout(ctx, maxCheckTime)
	defer cancel()
	for _, a := range accounts {
		row := ExternalRow{ExternalAccount: a, KindLabel: kindLabels[a.Kind], SecurityLabel: l.T(securityLabels[a.Security]),
			FolderName: names[a.Folder], Collection: collectionText(l, a), Unsafe: unsafeText(l, a.Security),
			Error: cutText(a.LastError, maxErrorShown), Allowed: allowedKind(settings, a.Kind), Trashable: userFolder(a.Folder) && names[a.Folder] != ""}
		if row.SecurityLabel == "" {
			row.SecurityLabel = a.Security
		}
		if row.FolderName == "" {
			row.FolderName = l.T("a folder missing from this list")
		}
		if !a.FailingSince.IsZero() {
			row.Since = s.whenLong(l, a.FailingSince.In(loc))
		}
		if row.Refused = s.sources.checkServer(checking, a.Host, a.Port); row.Refused != "" {
			row.Error = ""
		}
		v.Rows = append(v.Rows, row)
	}
	return v, nil
}

func allowedKind(settings mail.ExternalSettings, kind string) bool {
	return kind == mail.ExternalPOP && settings.POP || kind == mail.ExternalIMAP && settings.IMAP
}

// ExternalForm is the page of one account.
type ExternalForm struct {
	SettingsHeader
	Account       mail.ExternalAccount
	New           bool
	Securities    []Choice
	Port          string
	Unsafe        string // the stored connection is not safe
	FolderName    string
	Collection    string
	Tested        string // what a test said, without JavaScript
	TestFailed    bool
	AskForce      bool // the test before saving failed: the form offers to save anyway
	PasswordTyped bool // one was typed and must be again: the page never writes it back
	AllowedPorts  string
}

func (s *Server) renderExternalForm(w http.ResponseWriter, r *http.Request, f ExternalForm, settings mail.ExternalSettings, code int) {
	problem := f.Error
	f.SettingsHeader = s.settingsHeader(w, r, "comptes")
	f.Error = problem
	f.New = f.Account.ID == ""
	f.Securities = []Choice{{Value: mail.SecuritySSL, Label: "SSL/TLS", Selected: f.Account.Security == mail.SecuritySSL},
		{Value: mail.SecurityStartTLS, Label: "STARTTLS", Selected: f.Account.Security == mail.SecurityStartTLS}}
	if f.Port == "" && f.Account.Port > 0 {
		f.Port = strconv.Itoa(f.Account.Port)
	}
	if !f.New {
		f.FolderName = s.foldersByID(r.Context())[f.Account.Folder]
		f.Collection = collectionText(lang(r), f.Account)
	}
	f.AllowedPorts = portsText(lang(r), s.sources.ports)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, r, "compte-externe-form", f)
}

// externalState reads what the class of service allows, and the accounts.
func (s *Server) externalState(ctx context.Context) (mail.ExternalSettings, []mail.ExternalAccount, error) {
	settings, err := s.store.ExternalSettings(ctx)
	if err != nil {
		return settings, nil, err
	}
	accounts, err := s.store.ExternalAccounts(ctx)
	return settings, accounts, err
}

func findExternal(accounts []mail.ExternalAccount, id string) (mail.ExternalAccount, bool) {
	i := slices.IndexFunc(accounts, func(a mail.ExternalAccount) bool { return a.ID == id })
	if i < 0 {
		return mail.ExternalAccount{}, false
	}
	return accounts[i], true
}

// externalForm opens an account, or an empty form: SSL/TLS, a copy left on the server, import only.
func (s *Server) externalForm(w http.ResponseWriter, r *http.Request) {
	settings, accounts, err := s.externalState(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	f := ExternalForm{}
	if id := r.URL.Query().Get("id"); id != "" {
		a, ok := findExternal(accounts, id)
		if !ok {
			s.failure(w, r, mail.ErrNotFound)
			return
		}
		f.Account, f.Unsafe = a, unsafeText(lang(r), a.Security)
		if f.Unsafe != "" {
			f.Account.Security = "" // to be chosen: the form offers no other
		}
		if !allowedKind(settings, a.Kind) {
			f.Error = lang(r).Tf("Your class of service no longer allows %s accounts: this account can only be deleted.", kindLabels[a.Kind])
		}
	} else {
		kind := r.URL.Query().Get("type")
		if !allowedKind(settings, kind) {
			kind = mail.ExternalPOP
			if !settings.POP {
				kind = mail.ExternalIMAP
			}
		}
		if !settings.POP && !settings.IMAP {
			s.refuseSetting(w, r, "comptes", lang(r).T("Your class of service does not allow adding an external account."), func(*SettingsView) {})
			return
		}
		f.Account = mail.ExternalAccount{Kind: kind, Security: mail.SecuritySSL, Enabled: true, LeaveOnServer: true}
	}
	s.renderExternalForm(w, r, f, settings, http.StatusOK)
}

// externalOfForm reads the form over what is stored, and says what is wrong with it. A password is
// needed for a new account, and as soon as the server, the port, the security or the user change:
// the stored one must not go anywhere else than where it was typed for. A test always needs one.
func (s *Server) externalOfForm(r *http.Request, stored mail.ExternalAccount, settings mail.ExternalSettings, others []mail.ExternalAccount, test bool) (mail.ExternalAccount, string, string) {
	a := stored
	if a.ID == "" {
		a.Kind = r.PostFormValue("type")
	}
	a.Name = strings.TrimSpace(r.PostFormValue("nom"))
	a.Host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.PostFormValue("serveur"))), ".")
	a.Security = r.PostFormValue("securite")
	a.Username = strings.TrimSpace(r.PostFormValue("utilisateur"))
	a.Enabled = r.PostFormValue("actif") != ""
	password := r.PostFormValue("motdepasse")
	l := lang(r)
	switch a.Kind {
	case mail.ExternalPOP:
		a.LeaveOnServer = r.PostFormValue("laisser") != ""
	case mail.ExternalIMAP:
		if a.ID == "" {
			a.TwoWay = r.PostFormValue("deux-sens") != ""
		}
	}
	portText := strings.TrimSpace(r.PostFormValue("port"))
	if portText == "" {
		a.Port = defaultPort(a.Kind, a.Security)
	} else if n, err := strconv.Atoi(portText); err == nil && n > 0 && n < 65536 {
		a.Port = n
	} else {
		a.Port = 0
	}
	changed := a.ID == "" || !strings.EqualFold(a.Host, stored.Host) || a.Port != stored.Port || a.Security != stored.Security || a.Username != stored.Username
	switch {
	case !slices.Contains([]string{mail.ExternalPOP, mail.ExternalIMAP}, a.Kind):
		return a, password, l.T("Choose POP or IMAP.")
	case !allowedKind(settings, a.Kind):
		return a, password, l.Tf("Your class of service does not allow %s accounts.", kindLabels[a.Kind])
	}
	if problem := nameInvalid(l, a.Name, l.T("Give the account a name."), "/:\"", l.T("An account name cannot contain slashes, colons or quotation marks: it becomes the name of its folder.")); problem != "" {
		return a, password, problem
	}
	switch {
	case slices.ContainsFunc(others, func(o mail.ExternalAccount) bool { return o.ID != a.ID && strings.EqualFold(o.Name, a.Name) }):
		return a, password, l.T("An external account already has this name.")
	case a.Host == "":
		return a, password, l.T("Give the mail server, for instance imap.example.com.")
	case len(a.Host) > maxExternalHost:
		return a, password, l.T("This server name is too long.")
	case a.Port == 0:
		return a, password, l.T("The port is a number, from 1 to 65535.")
	case a.Security != mail.SecuritySSL && a.Security != mail.SecurityStartTLS:
		return a, password, l.T("Choose SSL/TLS or STARTTLS: without encryption, the password would go in clear.")
	case a.Username == "":
		return a, password, l.T("Give the username of the remote account, often its address.")
	case utf8.RuneCountInString(a.Username) > maxExternalUser || strings.IndexFunc(a.Username, unicode.IsControl) >= 0:
		return a, password, l.T("This username is not valid.")
	case len(password) > maxExternalPassword || strings.IndexFunc(password, unicode.IsControl) >= 0:
		return a, "", l.T("This password is not valid.")
	case password == "" && test:
		return a, password, l.T("Type the password: the test never uses the one the server keeps.")
	case password == "" && changed && a.ID == "":
		return a, password, l.T("Give the password of the remote account.")
	case password == "" && changed:
		return a, password, l.T("Type the password again: the server, the port, the security or the user changed, and the stored password does not go elsewhere.")
	}
	if problem := s.sources.checkServer(r.Context(), a.Host, a.Port); problem != "" {
		return a, password, problem
	}
	return a, password, ""
}

// externalErrorText says a test's failure, without the remote server's words.
func externalErrorText(l *i18n.Lang, err error) string {
	switch {
	case errors.Is(err, mail.ErrExternalLogin):
		return l.T("The remote server refuses this username or password.")
	case errors.Is(err, mail.ErrExternalUnreachable):
		return l.T("The remote server does not answer: check its name and port.")
	case errors.Is(err, mail.ErrExternalTLS):
		return l.T("The encrypted connection failed: check the security chosen and the port.")
	}
	return l.T("The connection to the remote server failed.")
}

// reserveRemote counts one connection elsewhere, and says how long to wait when none is left.
func (s *Server) reserveRemote(r *http.Request) (string, error) {
	identity, err := s.store.Identity(r.Context())
	if err != nil {
		return "", err
	}
	if wait := s.remote.Reserve(s.clientAddr(r), identity.Account); wait > 0 {
		l := lang(r)
		return l.Tf("Too many connection attempts to external accounts: try again %s.", inMinutes(l, wait)), nil
	}
	return "", nil
}

// inMinutes says a wait, rounded up to the minute.
func inMinutes(l *i18n.Lang, d time.Duration) string {
	n := int((d + time.Minute - 1) / time.Minute)
	if n <= 1 {
		return l.T("in a minute")
	}
	return l.Tf("in %d minutes", n)
}

// fromScript: the page's script asks, and wants text back.
func fromScript(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

func answerText(w http.ResponseWriter, code int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(text))
}

// testExternal tries what was typed, never what the server keeps: the test goes out with the
// password of the form, and without the account's identifier.
func (s *Server) testExternal(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	settings, accounts, err := s.externalState(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	var stored mail.ExternalAccount
	if id := r.PostFormValue("id"); id != "" {
		var ok bool
		if stored, ok = findExternal(accounts, id); !ok {
			s.failure(w, r, mail.ErrNotFound)
			return
		}
	}
	a, password, problem := s.externalOfForm(r, stored, settings, accounts, true)
	if problem == "" {
		problem, err = s.reserveRemote(r)
		if err != nil {
			s.failure(w, r, err)
			return
		}
	}
	result, failed := lang(r).T("Connection succeeded: the remote server accepts these settings."), false
	if problem != "" {
		result, failed = problem, true
	} else if err := s.store.TestExternal(ctx, a, password); err != nil {
		if errors.Is(err, mail.ErrSession) || errors.Is(err, context.Canceled) {
			s.failure(w, r, err)
			return
		}
		result, failed = externalErrorText(lang(r), err), true
	}
	if fromScript(r) {
		code := http.StatusOK
		if failed {
			code = http.StatusUnprocessableEntity
		}
		answerText(w, code, result)
		return
	}
	f := ExternalForm{Account: a, Tested: result, TestFailed: failed, PasswordTyped: password != "", Port: r.PostFormValue("port")}
	s.renderExternalForm(w, r, f, settings, http.StatusOK)
}

// saveExternal tests the connection when a password comes with it, as Classic does before saving,
// and saves anyway only when asked to.
func (s *Server) saveExternal(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	settings, accounts, err := s.externalState(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	var stored mail.ExternalAccount
	if id := r.PostFormValue("id"); id != "" {
		var ok bool
		if stored, ok = findExternal(accounts, id); !ok {
			s.failure(w, r, mail.ErrNotFound)
			return
		}
	}
	a, password, problem := s.externalOfForm(r, stored, settings, accounts, false)
	askForce := false
	if problem == "" && password != "" {
		if problem, err = s.reserveRemote(r); err != nil {
			s.failure(w, r, err)
			return
		}
		if problem == "" && r.PostFormValue("forcer") == "" {
			if err := s.store.TestExternal(ctx, a, password); err != nil {
				if errors.Is(err, mail.ErrSession) || errors.Is(err, context.Canceled) {
					s.failure(w, r, err)
					return
				}
				problem, askForce = externalErrorText(lang(r), err)+" "+lang(r).T("Correct the settings, or tick 'Save despite the failed test'."), true
			}
		}
	}
	if problem == "" {
		_, err := s.store.SaveExternal(ctx, a, password)
		switch {
		case errors.Is(err, mail.ErrExistsAlready):
			problem = lang(r).T("An external account already has this name.")
		case errors.Is(err, mail.ErrTooManyExternal):
			problem = lang(r).T("This account has reached the number of external accounts the server allows.")
		case err != nil:
			s.failure(w, r, err)
			return
		}
	}
	if problem != "" {
		f := ExternalForm{SettingsHeader: SettingsHeader{Error: problem}, Account: a, AskForce: askForce, PasswordTyped: password != "", Port: r.PostFormValue("port")}
		s.renderExternalForm(w, r, f, settings, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, s.prefix+"/reglages/comptes?ok=compte-externe", http.StatusSeeOther)
}

// collectExternal asks the server to collect now. The connection it opens must be one the front
// would write: encrypted, to an allowed server.
func (s *Server) collectExternal(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	settings, accounts, err := s.externalState(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	a, ok := findExternal(accounts, r.PostFormValue("id"))
	if !ok {
		s.failure(w, r, mail.ErrNotFound)
		return
	}
	problem := ""
	switch {
	case !allowedKind(settings, a.Kind):
		problem = lang(r).Tf("Your class of service no longer allows %s accounts.", kindLabels[a.Kind])
	case unsafeText(lang(r), a.Security) != "":
		problem = unsafeText(lang(r), a.Security)
	default:
		problem = s.sources.checkServer(ctx, a.Host, a.Port)
	}
	if problem == "" {
		if problem, err = s.reserveRemote(r); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	if problem == "" {
		if err := s.store.ImportExternal(ctx, a.ID); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	switch {
	case fromScript(r) && problem != "":
		answerText(w, http.StatusUnprocessableEntity, problem)
	case fromScript(r):
		answerText(w, http.StatusAccepted, lang(r).T("Collection started."))
	case problem != "":
		s.refuseSetting(w, r, "comptes", lang(r).Tf("%s: %s", a.Name, problem), func(*SettingsView) {})
	default:
		http.Redirect(w, r, s.prefix+"/reglages/comptes?ok=releve", http.StatusSeeOther)
	}
}

// collectionState is what the script shows after « Relever maintenant ».
type collectionState struct {
	Done    bool   `json:"fini"`
	Failed  bool   `json:"echec"`
	Message string `json:"message"`
}

func (s *Server) collectionStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.ImportStatus(r.Context(), r.URL.Query().Get("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	l := lang(r)
	c := collectionState{Message: l.T("Collection in progress…")}
	switch {
	case st.Running:
	case st.Success:
		c.Done, c.Message = true, l.T("Collection finished.")
	case st.Failure != nil:
		c.Done, c.Failed, c.Message = true, true, l.T("The collection failed.")+" "+externalErrorText(l, st.Failure)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(c)
}

// ExternalDelete is the page that asks before removing an account.
type ExternalDelete struct {
	SettingsHeader
	Row ExternalRow
}

func (s *Server) externalDeletePage(w http.ResponseWriter, r *http.Request) {
	v, err := s.externalView(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	i := slices.IndexFunc(v.Rows, func(x ExternalRow) bool { return x.ID == r.URL.Query().Get("id") })
	if i < 0 {
		s.failure(w, r, mail.ErrNotFound)
		return
	}
	s.render(w, r, "compte-externe-suppression", ExternalDelete{SettingsHeader: s.settingsHeader(w, r, "comptes"), Row: v.Rows[i]})
}

// deleteExternal removes the account, whatever the class of service: its folder and its messages
// stay, unless the trash is asked for, and only a folder of the person's own goes there.
func (s *Server) deleteExternal(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	accounts, err := s.store.ExternalAccounts(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	a, ok := findExternal(accounts, r.PostFormValue("id"))
	if !ok {
		s.failure(w, r, mail.ErrNotFound)
		return
	}
	if err := s.store.DeleteExternal(ctx, a.ID); err != nil {
		s.failure(w, r, err)
		return
	}
	done := "compte-externe-supprime"
	if r.PostFormValue("corbeille") != "" && userFolder(a.Folder) {
		if err := s.store.ActFolder(ctx, a.Folder, mail.FolderTrash); err != nil {
			s.log.Warn("external account: folder to the trash", "err", err)
			done = "compte-externe-supprime-dossier-reste"
		} else {
			done = "compte-externe-supprime-corbeille"
		}
	}
	http.Redirect(w, r, s.prefix+"/reglages/comptes?ok="+done, http.StatusSeeOther)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// AdminPath lists and wipes a device; AdminDomainPath reads and sets a domain's remote-wipe opt-in.
// Both are the console's local interface, reached on a socket the console alone can open (see
// ServeAdmin), never published by nginx. The former paths answer too, until the console's easadmin
// moves to these.
const (
	AdminPath             = "/fluid-ng-eas/devices"
	AdminDomainPath       = "/fluid-ng-eas/domain"
	FormerAdminPath       = "/fluid-ng-eas/appareils"
	FormerAdminDomainPath = "/fluid-ng-eas/domaine"
)

// The Zimbra admin rights a caller must hold. On the target account, the right to set
// zimbraFeatureMobileSyncEnabled, to list or wipe its devices: who may turn ActiveSync off for an
// account may manage its devices, and a domain administrator holds it, in
// setDomainAdminAccountAndCalendarResourceAttrs. CheckRight takes it as an inline attribute right. On
// the target domain, getDomain to read its opt-in, and modifyDomain, which sets every attribute of the
// domain and is held by few, to change it: allowing a wipe with no undo stays with them.
const (
	rightAccountDevices = "set.account.zimbraFeatureMobileSyncEnabled"
	rightReadDomain     = "getDomain"
	rightModifyDomain   = "modifyDomain"
)

// Rights answers whether an administrator may act on a target. The console passes the calling
// administrator's own Zimbra token; EAS holds no token of its own for this.
type Rights interface {
	// AdminAccount resolves the administrator that adminToken belongs to, from the token itself (not
	// from any client-supplied header), so the acting administrator cannot be spoofed.
	AdminAccount(ctx context.Context, adminToken string) (Admin, error)
	// CheckRight says whether the administrator whose id is granteeID may exercise right on the
	// target, an "account" or a "domain" named by targetType. granteeID is the id AdminAccount
	// returned; adminToken is that same administrator's Zimbra token, which authorises the check.
	// Zimbra requires the grantee element, and checks the right alone only when the grantee is the
	// token's own account given by id: named any other way, it also asks for checkRightUsr on the
	// grantee, which a delegated administrator does not hold.
	CheckRight(ctx context.Context, adminToken, granteeID, targetType, target, right string) (bool, error)
}

// Admin is the administrator a token belongs to: its name, for the coherence control with
// X-Admin-Account and the logs, and its id, which names it to CheckRight.
type Admin struct{ Name, ID string }

// SetRights turns on the console interface, by giving it the way to check an administrator's rights.
// Without it, ServeAdmin answers 404: the interface is off (as under -demo).
func (s *Server) SetRights(r Rights) { s.rights = r }

// adminSOAP checks a right through Zimbra's admin SOAP (urn:zimbraAdmin, /service/admin/soap), which
// 443 does not expose: it is the admin port of mailboxd (7071 by default).
type adminSOAP struct {
	base string
	http *http.Client
}

// NewAdminRights checks rights against base (for example https://host:7071) over httpc, which must
// trust Zimbra's certificate authority.
func NewAdminRights(base string, httpc *http.Client) Rights {
	return &adminSOAP{base: strings.TrimRight(base, "/"), http: httpc}
}

func (a *adminSOAP) CheckRight(ctx context.Context, adminToken, granteeID, targetType, target, right string) (bool, error) {
	env := map[string]any{
		"Header": map[string]any{"context": map[string]any{"_jsns": "urn:zimbra",
			"authToken": map[string]any{"_content": adminToken}}},
		"Body": map[string]any{"CheckRightRequest": map[string]any{"_jsns": "urn:zimbraAdmin",
			"target":  map[string]any{"type": targetType, "by": "name", "_content": target},
			"grantee": map[string]any{"type": "usr", "by": "id", "_content": granteeID},
			"right":   map[string]any{"_content": right}}},
	}
	b, err := json.Marshal(env)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/service/admin/soap/CheckRightRequest", bytes.NewReader(b))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	res, err := a.http.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return false, err
	}
	var rep struct {
		Body struct {
			Resp struct {
				Allow json.RawMessage `json:"allow"`
			} `json:"CheckRightResponse"`
			Fault json.RawMessage `json:"Fault"`
		}
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		return false, fmt.Errorf("zimbra admin: unreadable CheckRight answer (HTTP %d): %w", res.StatusCode, err)
	}
	if len(rep.Body.Fault) > 0 {
		var fault struct {
			Detail struct{ Error struct{ Code string } }
		}
		_ = json.Unmarshal(rep.Body.Fault, &fault)
		// A delegated administrator who may not touch the target is told so by PERM_DENIED: that is a
		// clean "not allowed", answered upstream as a right refusal (403 droit), not a server fault.
		// Every other fault — a bad or expired token, an unknown target — stays closed and is raised.
		if fault.Detail.Error.Code == "service.PERM_DENIED" {
			return false, nil
		}
		return false, fmt.Errorf("zimbra admin: CheckRight refused (HTTP %d, %s)", res.StatusCode, fault.Detail.Error.Code)
	}
	return truthy(rep.Body.Resp.Allow), nil
}

// AdminAccount asks Zimbra who the token belongs to (GetInfo, urn:zimbraAccount, served on the admin
// port too), so the acting administrator is read from the token and never from a client header.
func (a *adminSOAP) AdminAccount(ctx context.Context, adminToken string) (Admin, error) {
	env := map[string]any{
		"Header": map[string]any{"context": map[string]any{"_jsns": "urn:zimbra",
			"authToken": map[string]any{"_content": adminToken}}},
		// Ask for the smallest section; the account's id and name are returned regardless.
		"Body": map[string]any{"GetInfoRequest": map[string]any{"_jsns": "urn:zimbraAccount", "sections": "mbox"}},
	}
	b, err := json.Marshal(env)
	if err != nil {
		return Admin{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/service/admin/soap/GetInfoRequest", bytes.NewReader(b))
	if err != nil {
		return Admin{}, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	res, err := a.http.Do(req)
	if err != nil {
		return Admin{}, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return Admin{}, err
	}
	var rep struct {
		Body struct {
			Resp struct {
				ID   json.RawMessage `json:"id"`
				Name json.RawMessage `json:"name"`
			} `json:"GetInfoResponse"`
			Fault json.RawMessage `json:"Fault"`
		}
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		return Admin{}, fmt.Errorf("zimbra admin: unreadable GetInfo answer (HTTP %d): %w", res.StatusCode, err)
	}
	if len(rep.Body.Fault) > 0 {
		// A fault here is a bad or expired token: fail closed.
		return Admin{}, fmt.Errorf("zimbra admin: GetInfo refused (HTTP %d)", res.StatusCode)
	}
	name := strings.ToLower(jsonText(rep.Body.Resp.Name))
	id := jsonText(rep.Body.Resp.ID)
	if name == "" || id == "" {
		return Admin{}, fmt.Errorf("zimbra admin: GetInfo returned no account name or id")
	}
	return Admin{Name: name, ID: id}, nil
}

// truthy reads Zimbra's allow, sent as the boolean true or the string "1"/"true".
func truthy(raw json.RawMessage) bool {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	return s == "true" || s == "1"
}

// jsonText reads a Zimbra JSON value that may be a bare string "x" or an element object {"_content":"x"}.
func jsonText(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if strings.HasPrefix(s, "{") {
		var o struct {
			Content string `json:"_content"`
		}
		_ = json.Unmarshal(raw, &o)
		return o.Content
	}
	return strings.Trim(s, `"`)
}

// deviceAPI is one device as the console reads it: the on-disk field names are kept to EAS. Each
// field is written under its English name and under its former one, which the console read before
// until the console has left them; Wipe gives the stored kind as "full" or "account",
// Effacement as stored.
type deviceAPI struct {
	Device    string `json:"device"`
	Type      string `json:"type,omitempty"`
	FirstSeen string `json:"first_seen"`
	LastSeen  string `json:"last_seen"`
	Wipe      string `json:"wipe,omitempty"`

	Appareil   string `json:"appareil"`
	Vu         string `json:"vu"`
	Dernier    string `json:"dernier"`
	Effacement string `json:"effacement,omitempty"`
}

// actingAdmin resolves the administrator from the token (not from any header) and returns it; its id
// is the CheckRight grantee. X-Admin-Account, when the console sends it, is only a coherence control:
// if it is present and names a different account, the request is refused (403, logged); if it is
// absent, the token alone decides. On any failure it writes the response and returns (Admin{}, false).
func (s *Server) actingAdmin(w http.ResponseWriter, r *http.Request, token string) (Admin, bool) {
	admin, err := s.rights.AdminAccount(r.Context(), token)
	if err != nil {
		s.logger.Warn("eas: admin identity", "error", logError(err))
		w.WriteHeader(http.StatusBadGateway)
		return Admin{}, false
	}
	if stated := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Admin-Account"))); stated != "" && stated != admin.Name {
		s.logger.Warn("eas: admin account mismatch", "token_admin", shortHash(admin.Name), "stated", shortHash(stated))
		adminError(w, http.StatusForbidden, "mismatch")
		return Admin{}, false
	}
	return admin, true
}

// ServeAdmin is the console's interface. The caller sends the administrator's Zimbra token in the
// X-Admin-Token header and the account in the "account" query; EAS checks rightAccountDevices on it
// before anything. GET lists the account's devices. POST asks for a wipe of one device (JSON body
// {"device": id, "type": "full"}); the domain must allow wipe, and "account" (account-only) is
// refused (409) until the module speaks 16.1.
//
// The former names are read too, until the console's easadmin moves: the "compte" query,
// "appareil" in the body, the types "complet" and "compte". The answers are written under both names,
// the English ones and the former ones, until easadmin, which reads both, has left the former ones;
// then they go, on the console's word.
func (s *Server) ServeAdmin(w http.ResponseWriter, r *http.Request) {
	if s.rights == nil {
		http.Error(w, "console interface off", http.StatusNotFound)
		return
	}
	token := r.Header.Get("X-Admin-Token")
	account := param(r, "account", "compte")
	if token == "" || account == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	admin, ok := s.actingAdmin(w, r, token)
	if !ok {
		return
	}
	allow, err := s.rights.CheckRight(r.Context(), token, admin.ID, "account", account, rightAccountDevices)
	if err != nil {
		s.logger.Warn("eas: checkright", "error", logError(err))
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if !allow {
		rightError(w, rightAccountDevices)
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.adminList(w, account)
	case http.MethodPost:
		s.adminWipe(w, r, account)
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) adminList(w http.ResponseWriter, account string) {
	devices, err := s.store.Devices(account)
	if err != nil {
		s.logger.Warn("eas: registry", "error", logError(err))
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	// The domain's opt-in tells the console whether to offer the wipe at all, before any click.
	setting, err := s.store.DomainSetting(domainOf(account))
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	out := make([]deviceAPI, 0, len(devices))
	for _, d := range devices {
		first, last := d.FirstSeen.Format(time.RFC3339), d.LastSeen.Format(time.RFC3339)
		out = append(out, deviceAPI{Device: d.DeviceID, Type: d.DeviceType, FirstSeen: first, LastSeen: last,
			Wipe: wipeName(d.Wipe), Appareil: d.DeviceID, Vu: first, Dernier: last, Effacement: d.Wipe})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"devices": out, "allow_wipe": setting.AllowWipe,
		"appareils": out, "effacement_permis": setting.AllowWipe})
}

func (s *Server) adminWipe(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		Device   string `json:"device"`
		Appareil string `json:"appareil"` // the former name, until easadmin moves
		Type     string `json:"type"`
	}
	err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req)
	device := either(req.Device, req.Appareil)
	if err != nil || device == "" {
		adminError(w, http.StatusBadRequest, "body")
		return
	}
	// The domain must have opted in before any wipe it allows.
	setting, err := s.store.DomainSetting(domainOf(account))
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if !setting.AllowWipe {
		adminError(w, http.StatusForbidden, "domain")
		return
	}
	switch err := s.store.RequestWipe(account, device, req.Type); {
	case errors.Is(err, ErrWipeKindLocked):
		adminError(w, http.StatusConflict, "protocol")
	case errors.Is(err, ErrUnknownDevice):
		adminError(w, http.StatusNotFound, "device")
	case errors.Is(err, ErrBadWipeKind):
		adminError(w, http.StatusBadRequest, "type")
	case err != nil:
		w.WriteHeader(http.StatusInternalServerError)
	default:
		s.logger.Info("eas: wipe requested", "admin", adminFingerprint(r), "account", shortHash(account),
			"device", device, "kind", wipeKind(req.Type))
		w.WriteHeader(http.StatusNoContent)
	}
}

// ServeDomain reads or sets a domain's remote-wipe opt-in. The caller proves itself as for
// ServeAdmin, but EAS checks getDomain on the domain to read it, modifyDomain to set it. GET returns
// {"allow_wipe": bool}; POST sets
// it from {"allow_wipe": bool} (false allowed, to take the authorization back). A change is logged
// like a wipe: the administrator by fingerprint, the domain, before and after — never the token.
func (s *Server) ServeDomain(w http.ResponseWriter, r *http.Request) {
	if s.rights == nil {
		http.Error(w, "console interface off", http.StatusNotFound)
		return
	}
	token := r.Header.Get("X-Admin-Token")
	domain := param(r, "domain", "domaine")
	if token == "" || domain == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	right := rightReadDomain
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		right = rightModifyDomain
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	admin, ok := s.actingAdmin(w, r, token)
	if !ok {
		return
	}
	allow, err := s.rights.CheckRight(r.Context(), token, admin.ID, "domain", domain, right)
	if err != nil {
		s.logger.Warn("eas: checkright", "error", logError(err))
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if !allow {
		rightError(w, right)
		return
	}
	switch r.Method {
	case http.MethodGet:
		setting, err := s.store.DomainSetting(domain)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"allow_wipe": setting.AllowWipe})
	case http.MethodPost:
		var req struct {
			AllowWipe *bool `json:"allow_wipe"` // a pointer, so false is told apart from absent
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil || req.AllowWipe == nil {
			adminError(w, http.StatusBadRequest, "body")
			return
		}
		before, err := s.store.DomainSetting(domain)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if err := s.store.SetDomainSetting(domain, DomainSetting{AllowWipe: *req.AllowWipe}); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		s.logger.Info("eas: domain wipe option", "admin", adminFingerprint(r), "domain", domain,
			"before", before.AllowWipe, "after", *req.AllowWipe)
		w.WriteHeader(http.StatusNoContent)
	}
}

// param reads a query parameter under its name or under its former French one, which the console's
// easadmin sends until it moves to the new names, trimmed and in lower case.
func param(r *http.Request, name, former string) string {
	q := r.URL.Query()
	return either(strings.ToLower(strings.TrimSpace(q.Get(name))), strings.ToLower(strings.TrimSpace(q.Get(former))))
}

// either is the value given under the new name or under the former one. Two different values read
// as none: the request is refused, not guessed.
func either(v, former string) string {
	switch {
	case v == "":
		return former
	case former != "" && former != v:
		return ""
	}
	return v
}

// adminFingerprint identifies the acting administrator in the log without naming them: the hash of
// the account the console states in X-Admin-Account, or of the token when it does not. Never the
// token itself.
func adminFingerprint(r *http.Request) string {
	if a := strings.TrimSpace(r.Header.Get("X-Admin-Account")); a != "" {
		return shortHash(strings.ToLower(a))
	}
	return shortHash(r.Header.Get("X-Admin-Token"))
}

// domainOf is the domain part of an address, or the whole string if there is no "@".
func domainOf(account string) string {
	if i := strings.LastIndex(account, "@"); i >= 0 {
		return account[i+1:]
	}
	return account
}

// adminError answers with a status and a one-word reason, so the console can tell a right it must
// grant from a domain it must enable without parsing prose. The reason names what to fix: "right"
// (CheckRight said no; rightError also names the right), "domain" (the domain has not opted in),
// "protocol" (account-only needs 16.1), "device" (unknown device), "body"/"type" (a malformed
// request), "mismatch" (X-Admin-Account is not the token's administrator). The reason is written as
// "reason" and, under its former name, as "raison", until the console has left the former names.
func adminError(w http.ResponseWriter, code int, reason string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"reason": reason, "raison": formerReasons[reason]})
}

// formerReasons are the names the reasons had before the renaming, which the console read: eas writes them
// next to the English ones until the console has left them, then they go.
var formerReasons = map[string]string{
	"right":    "droit",
	"domain":   "domaine",
	"protocol": "protocole",
	"device":   "appareil",
	"body":     "corps",
	"type":     "type",
	"mismatch": "incoherent",
}

// rightError refuses a caller without the right, 403 "right", and names the right EAS checked, so the
// console can say which one to grant; under the former names too, as adminError.
func rightError(w http.ResponseWriter, right string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{"reason": "right", "right": right,
		"raison": formerReasons["right"], "droit": right})
}

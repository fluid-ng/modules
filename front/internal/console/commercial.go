// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The commercial certificate of the server the console talks to (docs/admin/conception.md, § 4,
// slice 3). The request is made on the server: its key never leaves it, and the console never holds
// one. The signed certificate and its chain are pasted as PEM, checked here, summarised, confirmed,
// then sent to Zimbra, which checks them again with zmcertmgr (the chain, and the key it keeps) and
// deploys them; nothing is restarted. Zimbra deploys from files of the mailboxd that receives the
// request: the console offers this on its own server only.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

const (
	// maxChainPEM bounds what may be pasted: a certificate, two or three intermediates and a root
	// make under 10 KiB.
	maxChainPEM = 32 << 10
	// maxChainCerts: no chain needs more.
	maxChainCerts = 8
	maxCSRNames   = 20
)

var (
	// subjectText: what a field of a request's subject may hold: characters X.509 allows in a
	// PrintableString, fewer of them.
	subjectText = regexp.MustCompile(`^[A-Za-z0-9 .,:-]{1,64}$`)
	// dnsName: a host name of two labels or more, lower case, without a wildcard; the last label
	// begins with a letter, which no address does.
	dnsName    = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	keySizes   = []string{"2048", "3072", "4096"}
	csrDigests = []string{"sha256", "sha384", "sha512"}

	errPrivateKey = i18n.New("A private key was pasted: the console refuses it and sends it nowhere. This certificate's key is on the server, where the request created it; paste only the signed certificate, the intermediates and the root.")
	errTooLong    = i18n.Errorf("Too long: a chain of certificates fits in less than %d KB.", maxChainPEM>>10)
)

// --- The request ---

type csrInput struct {
	CN, O, OU, L, ST, C, Names, KeySize, Digest string
}

var csrFormFields = []string{"cn", "o", "ou", "l", "st", "c", "noms", "taille", "digest", "certain"}

func readCSRInput(r *http.Request) csrInput {
	v := func(n string) string { return strings.TrimSpace(r.PostFormValue(n)) }
	return csrInput{CN: v("cn"), O: v("o"), OU: v("ou"), L: v("l"), ST: v("st"), C: v("c"), Names: r.PostFormValue("noms"),
		KeySize: v("taille"), Digest: v("digest")}
}

// check makes the request, or says why not. The common name is among the names, and so is the
// server's: Zimbra's services reach one another under it.
func (in csrInput) check(server string) (admin.CSRRequest, error) {
	req := admin.CSRRequest{CN: strings.ToLower(in.CN), Digest: in.Digest}
	if !dnsName.MatchString(req.CN) || len(req.CN) > 253 {
		return req, i18n.Errorf("Common name: a DNS name, like %s.", server)
	}
	for _, f := range []struct {
		label, v string
		to       *string
	}{{i18n.Mark("Organization"), in.O, &req.O}, {i18n.Mark("Department"), in.OU, &req.OU}, {i18n.Mark("City"), in.L, &req.L}, {i18n.Mark("Region"), in.ST, &req.ST}} {
		if f.v != "" && !subjectText.MatchString(f.v) {
			return req, i18n.Errorf("%s: unaccented letters, digits, spaces and .,:- only, 64 at most.", labelOf(f.label))
		}
		*f.to = f.v
	}
	if in.C != "" {
		if len(in.C) != 2 || !subjectText.MatchString(in.C) || strings.ContainsAny(in.C, "0123456789 .,:-") {
			return req, i18n.New("Country: two letters, like FR.")
		}
		req.C = strings.ToUpper(in.C)
	}
	req.Names = []string{req.CN}
	for _, n := range strings.FieldsFunc(strings.ToLower(in.Names), func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ' ' || r == '\t' }) {
		if !dnsName.MatchString(n) || len(n) > 253 {
			return req, i18n.Errorf("Names: \"%.80s\" is not a DNS name (no wildcard, no IP address).", n)
		}
		if !slices.Contains(req.Names, n) {
			req.Names = append(req.Names, n)
		}
	}
	if len(req.Names) > maxCSRNames {
		return req, i18n.Errorf("Names: %d at most.", maxCSRNames)
	}
	if !slices.Contains(req.Names, strings.ToLower(server)) {
		return req, i18n.Errorf("The names must include %s: Zimbra's services are reached under this name.", server)
	}
	if !slices.Contains(keySizes, in.KeySize) {
		return req, i18n.New("Key size: 2048, 3072 or 4096 bits.")
	}
	req.KeySize, _ = strconv.Atoi(in.KeySize)
	if !slices.Contains(csrDigests, in.Digest) {
		return req, i18n.New("Signature digest: sha256, sha384 or sha512.")
	}
	return req, nil
}

// --- The chain ---

type certInfo struct {
	Subject, Issuer   string
	Names             []string
	NotBefore, Expiry time.Time
	SHA256            string
}

func infoOf(c *x509.Certificate) certInfo {
	return certInfo{Subject: c.Subject.String(), Issuer: c.Issuer.String(), Names: c.DNSNames, NotBefore: c.NotBefore,
		Expiry: c.NotAfter, SHA256: fingerprint(c.Raw)}
}

// fingerprint writes a SHA-256 as openssl does: pairs of upper-case hex digits, with colons.
func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

type chainCheck struct {
	Leaf          certInfo
	Intermediates []certInfo
	Root          certInfo
	Days          int // calendar days before the certificate expires
	Chain         admin.CertChain
}

// selfSigned: issued by itself, and signed by its own key (an authority or not).
func selfSigned(c *x509.Certificate) bool {
	return bytes.Equal(c.RawIssuer, c.RawSubject) && c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature) == nil
}

// checkChain reads what was pasted: PEM CERTIFICATE blocks only, nothing else but blank space, no
// private key anywhere. The certificate is the one whose key is that of the waiting request; the
// others must make its chain, each signed by the next, up to a root that signs itself. The
// certificate must be valid now, for a server, and name the server.
func checkChain(text, csrPEM, server string, now time.Time) (*chainCheck, error) {
	if len(text) > maxChainPEM {
		return nil, errTooLong
	}
	if strings.Contains(text, "PRIVATE KEY") {
		return nil, errPrivateKey
	}
	var certs []*x509.Certificate
	rest := []byte(text)
	for {
		trimmed := bytes.TrimSpace(rest)
		if len(trimmed) == 0 {
			break
		}
		if !bytes.HasPrefix(trimmed, []byte("-----BEGIN ")) {
			return nil, i18n.New("Text outside a PEM block: paste only the blocks \"-----BEGIN CERTIFICATE-----\" to \"-----END CERTIFICATE-----\".")
		}
		block, after := pem.Decode(trimmed)
		if block == nil {
			return nil, i18n.New("A PEM block is incomplete or unreadable.")
		}
		if block.Type != "CERTIFICATE" {
			return nil, i18n.Errorf("A \"%.40s\" block: only CERTIFICATE blocks are accepted.", block.Type)
		}
		if len(block.Headers) > 0 {
			return nil, i18n.New("A CERTIFICATE block carries headers: paste it as the authority gave it.")
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, i18n.Errorf("A certificate is unreadable: %v", err)
		}
		if slices.ContainsFunc(certs, func(x *x509.Certificate) bool { return bytes.Equal(x.Raw, c.Raw) }) {
			return nil, i18n.Errorf("\"%s\" is pasted twice.", c.Subject.String())
		}
		if certs = append(certs, c); len(certs) > maxChainCerts {
			return nil, i18n.Errorf("More than %d certificates: no chain has that many.", maxChainCerts)
		}
		rest = after
	}
	if len(certs) == 0 {
		return nil, i18n.New("No certificate pasted.")
	}
	block, _ := pem.Decode([]byte(csrPEM))
	if block == nil {
		return nil, i18n.New("The request in progress on the server is unreadable.")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, i18n.Errorf("The request in progress on the server is unreadable: %v", err)
	}
	var leaf *x509.Certificate
	for _, c := range certs {
		if bytes.Equal(c.RawSubjectPublicKeyInfo, csr.RawSubjectPublicKeyInfo) {
			if leaf != nil {
				return nil, i18n.New("Two certificates for the key of the request: paste only one.")
			}
			leaf = c
		}
	}
	switch {
	case leaf == nil:
		return nil, i18n.Errorf("None of these certificates has the key of the request in progress on %s: it was signed for another request. Have the one this page shows signed.", server)
	case leaf.IsCA:
		return nil, i18n.New("The certificate of the request is an authority's, not a server's.")
	case selfSigned(leaf):
		return nil, i18n.New("The certificate is self-signed: it is not a commercial certificate.")
	case len(leaf.ExtKeyUsage) > 0 && !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) && !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageAny):
		return nil, i18n.New("The certificate is not made for a server (serverAuth).")
	case now.Before(leaf.NotBefore):
		return nil, i18n.Errorf("The certificate is not valid yet: it is from %s.", leaf.NotBefore.Local().Format("02/01/2006 15:04"))
	case now.After(leaf.NotAfter):
		return nil, i18n.Errorf("The certificate expired on %s.", leaf.NotAfter.Local().Format("02/01/2006 15:04"))
	case leaf.VerifyHostname(server) != nil:
		return nil, i18n.Errorf("The certificate does not name %s: Zimbra's services are reached under this name.", server)
	}
	chk := &chainCheck{Leaf: infoOf(leaf), Days: daysLeft(now, leaf.NotAfter)}
	used := map[*x509.Certificate]bool{leaf: true}
	var inters []*x509.Certificate
	var root *x509.Certificate
	for cur := leaf; root == nil; {
		var next *x509.Certificate
		for _, c := range certs {
			if used[c] || !bytes.Equal(cur.RawIssuer, c.RawSubject) {
				continue
			}
			if !c.BasicConstraintsValid || !c.IsCA {
				return nil, i18n.Errorf("\"%s\" bears the name of the issuer of \"%s\", without being an authority.", c.Subject.String(), cur.Subject.String())
			}
			if err := cur.CheckSignatureFrom(c); err != nil {
				return nil, i18n.Errorf("The signature of \"%s\" by \"%s\" does not verify: %v", cur.Subject.String(), c.Subject.String(), err)
			}
			next = c
			break
		}
		if next == nil {
			return nil, i18n.Errorf("The chain stops at \"%s\", issued by \"%s\", which was not pasted: paste this certificate too, up to the root. Zimbra requires it to verify the chain.", cur.Subject.String(), cur.Issuer.String())
		}
		if now.After(next.NotAfter) {
			return nil, i18n.Errorf("\"%s\" expired on %s.", next.Subject.String(), next.NotAfter.Local().Format("02/01/2006"))
		}
		used[next] = true
		if selfSigned(next) {
			root = next
		} else {
			inters = append(inters, next)
			cur = next
		}
	}
	for _, c := range certs {
		if !used[c] {
			return nil, i18n.Errorf("\"%s\" is not part of this certificate's chain: remove it.", c.Subject.String())
		}
	}
	encode := func(c *x509.Certificate) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}))
	}
	chk.Chain = admin.CertChain{Cert: encode(leaf), Root: encode(root)}
	for _, c := range inters {
		chk.Intermediates = append(chk.Intermediates, infoOf(c))
		chk.Chain.Intermediates = append(chk.Chain.Intermediates, encode(c))
	}
	chk.Root = infoOf(root)
	return chk, nil
}

// --- Pages ---

type csrView struct {
	PEM      string
	Subject  string
	Names    []string
	Key      string
	SPKIHash string
}

func readCSRView(p string) *csrView {
	block, _ := pem.Decode([]byte(p))
	if block == nil {
		return nil
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil
	}
	v := &csrView{PEM: p, Subject: csr.Subject.String(), Names: csr.DNSNames, SPKIHash: fingerprint(csr.RawSubjectPublicKeyInfo)}
	if k, ok := csr.PublicKey.(interface{ Size() int }); ok && csr.PublicKeyAlgorithm == x509.RSA {
		v.Key = fmt.Sprintf("RSA %d bits", k.Size()*8)
	} else {
		v.Key = csr.PublicKeyAlgorithm.String()
	}
	return v
}

type commercialView struct {
	Server    string
	CSR       *csrView
	CSRError  *problem
	Form      csrInput
	Paste     string
	DemoChain string
	Fresh     int
	// Agent: the Let's Encrypt agent runs here (acmeThere), and its page reloads and restarts.
	Agent bool
}

// ownServerOnly loads the server of the path, and goes on only if it is the one the console talks
// to, known as such.
func (s *Server) ownServerOnly(w http.ResponseWriter, r *http.Request, se *session) (*admin.Server, bool) {
	return s.ownServerPage(w, r, se, i18n.Mark("Commercial certificate"), func(own, name string) string {
		return lang(r).Tf("The console deploys a certificate only on %s: Zimbra deploys it from the files of the mailboxd that receives the request. For %s, use the console of that server, or zmcertmgr.", own, name)
	}, i18n.Mark("The console does not know which server it talks to (-zimbra-name): it deploys no certificate anywhere."))
}

// ownServerPage is ownServerOnly for the page titled title: elsewhere says why for another server than own,
// unknown why when the console does not know its own.
func (s *Server) ownServerPage(w http.ResponseWriter, r *http.Request, se *session, title string, elsewhere func(own, name string) string,
	unknown string) (*admin.Server, bool) {
	sv, err := s.dir.Server(r.Context(), r.PathValue("serveur"))
	if err != nil {
		s.notFound(w, r, se, "certificats", err)
		return nil, false
	}
	all, listErr := s.dir.Servers(r.Context())
	if own, known := s.ownServer(*sv, all, listErr); !own || !known {
		why := unknown
		if known {
			why = elsewhere(s.hereAmong(all).Name, sv.Name)
		}
		s.render(w, r, se, http.StatusConflict, "erreur", page{Section: "certificats", Title: title, Problem: &problem{why, ""}})
		return nil, false
	}
	return sv, true
}

// demoChainer is the demo's authority: it signs the waiting request, for the page to offer.
type demoChainer interface {
	DemoChain(ctx context.Context, serverID string) (string, error)
}

func (s *Server) commercialPage(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.ownServerOnly(w, r, se)
	if !ok {
		return
	}
	s.renderCommercial(w, r, se, sv, http.StatusOK, nil, csrInput{CN: sv.Name, KeySize: "2048", Digest: "sha256"}, "")
}

func (s *Server) renderCommercial(w http.ResponseWriter, r *http.Request, se *session, sv *admin.Server, status int, pb *problem, form csrInput, paste string) {
	v := commercialView{Server: sv.Name, Form: form, Paste: paste, Fresh: s.fresh(se), Agent: s.acmeThere()}
	if form.Names == "" {
		v.Form.Names = sv.Name
	}
	csr, err := s.dir.CSR(r.Context(), sv.ID)
	if err != nil {
		var ok bool
		if v.CSRError, ok = s.part(w, r, se, err); !ok {
			return
		}
	} else if csr != nil {
		v.CSR = readCSRView(csr.PEM)
	}
	if d, ok := s.dir.(demoChainer); ok && s.demo && v.CSR != nil {
		v.DemoChain, _ = d.DemoChain(r.Context(), sv.ID)
	}
	s.render(w, r, se, status, "certificat-commercial", page{Section: "certificats", Title: "Commercial certificate", Problem: pb, Data: v})
}

// csrDownload gives the waiting request as a file, for the certificate authority.
func (s *Server) csrDownload(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.ownServerOnly(w, r, se)
	if !ok {
		return
	}
	csr, err := s.dir.CSR(r.Context(), sv.ID)
	if err != nil {
		s.notFound(w, r, se, "certificats", err)
		return
	}
	if csr == nil {
		s.render(w, r, se, http.StatusNotFound, "erreur", page{Section: "certificats", Title: "Not found",
			Problem: &problem{lang(r).Tf("No request pending on %s.", sv.Name), ""}})
		return
	}
	w.Header().Set("Content-Type", "application/pkcs10")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": sv.Name + ".csr"}))
	w.Write([]byte(csr.PEM))
}

type csrRecapView struct {
	Server  string
	Req     admin.CSRRequest
	Replace bool // a request already waits: its key is replaced
	Fields  [][2]string
	Back    string
	Fresh   int
}

func (s *Server) generateCSR(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.ownServerOnly(w, r, se)
	if !ok {
		return
	}
	ctx := r.Context()
	back := s.prefix + "/certificats/" + url.PathEscape(sv.Name) + "/commercial"
	in := readCSRInput(r)
	req, err := in.check(sv.Name)
	if err != nil {
		s.renderCommercial(w, r, se, sv, http.StatusBadRequest, &problem{i18n.In(lang(r), err), ""}, in, "")
		return
	}
	if r.PostFormValue("certain") == "" {
		cur, _ := s.dir.CSR(ctx, sv.ID)
		var fields [][2]string
		for _, n := range csrFormFields {
			if v := r.PostFormValue(n); v != "" && n != "certain" {
				fields = append(fields, [2]string{n, v})
			}
		}
		s.render(w, r, se, http.StatusOK, "certificat-demande-recap", page{Section: "certificats", Title: "Check the request",
			Data: csrRecapView{Server: sv.Name, Req: req, Replace: cur != nil, Fields: fields, Back: back, Fresh: s.fresh(se)}})
		return
	}
	summary := lang(r).Tf("New certificate request on %s for %s: a new key replaces the previous one there.", sv.Name, strings.Join(req.Names, ", "))
	if !s.secondConfirmation(w, r, se, confirmable{Section: "certificats", Back: back, Fields: csrFormFields, Wait: lang(r).T(waitRequest)}, summary) {
		return
	}
	asked := admin.Attrs{"cn": {req.CN}, "noms": req.Names, "taille": {in.KeySize}, "digest": {req.Digest}}
	for k, v := range map[string]string{"o": req.O, "ou": req.OU, "l": req.L, "st": req.ST, "c": req.C} {
		if v != "" {
			asked[k] = []string{v}
		}
	}
	act, err := s.begin(r, se, "certificate.csr", []string{"GenCSR"}, &Target{Type: "server", ID: sv.ID, Name: sv.Name}, asked)
	if err != nil {
		s.auditDown(w, r, se, "certificats", err)
		return
	}
	err = s.dir.GenerateCSR(ctx, sv.ID, req)
	var after map[string]any
	if err == nil {
		if csr, e := s.dir.CSR(ctx, sv.ID); e == nil && csr != nil {
			if v := readCSRView(csr.PEM); v != nil {
				after = map[string]any{"cle_publique_sha256": v.SPKIHash}
			}
		}
	}
	act.End(err, after)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderCommercial(w, r, se, sv, status, pb, in, "")
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("Request created on %s: have it signed by the certification authority, then paste here what it returns.", sv.Name), back)
}

// acmeThere: the console has the Let's Encrypt agent (-acme), and its socket is there. Without it,
// the commercial page says what it said before the agent: nothing restarts from the console.
func (s *Server) acmeThere() bool { return s.acme != nil && s.acme.Available() }

type deployRecapView struct {
	Server  string
	Check   *chainCheck
	Current *admin.Certificate // mailboxd's, as deployed now
	Soon    bool
	Fields  [][2]string
	Back    string
	Fresh   int
	Agent   bool // as commercialView.Agent
	// CurrentPending: the certificate in service is not read yet; the page asks for it.
	CurrentPending bool
}

func (s *Server) deployCommercial(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.ownServerOnly(w, r, se)
	if !ok {
		return
	}
	ctx := r.Context()
	back := s.prefix + "/certificats/" + url.PathEscape(sv.Name) + "/commercial"
	defaults := csrInput{CN: sv.Name, KeySize: "2048", Digest: "sha256"}
	// Pasted in the form, never sent as a file.
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/x-www-form-urlencoded" {
		s.renderCommercial(w, r, se, sv, http.StatusUnsupportedMediaType,
			&problem{lang(r).T("The certificate is pasted into the form, in PEM: the console does not accept a file upload."), ""}, defaults, "")
		return
	}
	text := r.PostFormValue("pem")
	csr, err := s.dir.CSR(ctx, sv.ID)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderCommercial(w, r, se, sv, status, pb, defaults, "")
		}
		return
	}
	if csr == nil {
		s.renderCommercial(w, r, se, sv, http.StatusConflict, &problem{lang(r).Tf("No request in progress on %s: the certificate's key must be that of a request made on the server. Create the request first.", sv.Name), ""}, defaults, "")
		return
	}
	chk, err := checkChain(text, csr.PEM, sv.Name, s.now())
	if err != nil {
		paste := text
		if errors.Is(err, errPrivateKey) || errors.Is(err, errTooLong) {
			paste = "" // what was pasted is not shown again
		}
		s.renderCommercial(w, r, se, sv, http.StatusBadRequest, &problem{i18n.In(lang(r), err), ""}, defaults, paste)
		return
	}
	if r.PostFormValue("certain") == "" {
		v := deployRecapView{Server: sv.Name, Check: chk, Soon: chk.Days <= soonDays, Back: back, Fresh: s.fresh(se),
			Fields: [][2]string{{"pem", text}}, Agent: s.acmeThere()}
		wait, cancel := s.patience(r)
		defer cancel()
		c := s.readCertificates(r, se, sv.ID)
		if v.CurrentPending = !c.ready(wait); !v.CurrentPending {
			s.shown(se, sv.ID, c)
			if c.err == nil {
				v.Current = mailboxdCert(c.certs)
			}
		}
		s.render(w, r, se, http.StatusOK, "certificat-recap", page{Section: "certificats", Title: "Check the certificate", Data: v})
		return
	}
	summary := lang(r).Tf("Deploy on %s the certificate of %s, issued by %s, valid until %s (SHA-256 %s…).", sv.Name, strings.Join(chk.Leaf.Names, ", "), chk.Leaf.Issuer, chk.Leaf.Expiry.Local().Format("02/01/2006"), chk.Leaf.SHA256[:23])
	if !s.secondConfirmation(w, r, se, confirmable{Section: "certificats", Back: back, Fields: []string{"pem", "certain"}, Wait: lang(r).T(waitDeploy)}, summary) {
		return
	}
	chain := []string{}
	for _, c := range chk.Intermediates {
		chain = append(chain, c.SHA256)
	}
	chain = append(chain, chk.Root.SHA256)
	act, err := s.begin(r, se, "certificate.deploy", []string{"upload", "InstallCert"}, &Target{Type: "server", ID: sv.ID, Name: sv.Name},
		admin.Attrs{"empreinte_sha256": {chk.Leaf.SHA256}, "sujet": {chk.Leaf.Subject}, "noms": chk.Leaf.Names, "emetteur": {chk.Leaf.Issuer},
			"debut": {chk.Leaf.NotBefore.UTC().Format(time.RFC3339)}, "fin": {chk.Leaf.Expiry.UTC().Format(time.RFC3339)}, "chaine_sha256": chain})
	if err != nil {
		s.auditDown(w, r, se, "certificats", err)
		return
	}
	err = s.dir.DeployCommercial(ctx, sv.ID, chk.Chain)
	act.End(err, nil)
	s.dropCertReadings(sv.ID)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderCommercial(w, r, se, sv, status, pb, defaults, text)
		}
		return
	}
	if s.acmeThere() {
		s.done(w, r, se, lang(r).Tf("Certificate deployed on %s. The proxy and the MTA take it when they reload, LDAP and mailboxd when they restart: the Let's Encrypt page offers both.", sv.Name), s.letsEncryptURL(sv))
		return
	}
	s.done(w, r, se, lang(r).Tf("Certificate deployed on %[1]s. Zimbra takes it when its services restart: zmcontrol restart, as zimbra, on %[1]s. The console restarts nothing.", sv.Name), s.prefix+"/certificats")
}

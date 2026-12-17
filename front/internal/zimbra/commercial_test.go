// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

func certPEM(t *testing.T, cn string) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func csrPEM(t *testing.T) string {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "mail.f.test"}}, k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}

// GenCSRRequest as its JAXB class reads it: attributes server, new, type, keysize, digest; the
// subject's parts and the names as elements; nothing for an empty part.
func TestAdminGenerateCSR(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{"GenCSR": `{"server":"mail.f.test"}`})
	err := s.GenerateCSR(admin.WithToken(context.Background(), "j"), "s1", admin.CSRRequest{CN: "mail.f.test", O: "Exemple", C: "FR",
		Names: []string{"mail.f.test", "webmail.f.test"}, KeySize: 3072, Digest: "sha256"})
	if err != nil {
		t.Fatal(err)
	}
	got := f.got["GenCSR"]
	if got["server"] != "s1" || got["new"] != "1" || got["type"] != "comm" || got["keysize"] != "3072" || got["digest"] != "sha256" {
		t.Errorf("attributs : %v", got)
	}
	if fmt.Sprint(got["CN"]) != "map[_content:mail.f.test]" || fmt.Sprint(got["O"]) != "map[_content:Exemple]" || fmt.Sprint(got["C"]) != "map[_content:FR]" {
		t.Errorf("sujet : %v", got)
	}
	if _, ok := got["OU"]; ok {
		t.Errorf("partie vide envoyée : %v", got)
	}
	if fmt.Sprint(got["SubjectAltName"]) != "[map[_content:mail.f.test] map[_content:webmail.f.test]]" {
		t.Errorf("noms : %v", got["SubjectAltName"])
	}
}

// GetCSR says whether a request waits; the PEM comes from downloadcsr, under the token's cookie.
func TestAdminCSR(t *testing.T) {
	exists := "0"
	f, s := newFakeAdmin(t, nil)
	f.by = map[string]func(map[string]any) string{"GetCSR": func(b map[string]any) string {
		return `{"csr_exists":"` + exists + `","isComm":"1","server":"mail.f.test"}`
	}}
	csr := csrPEM(t)
	var cookie, server string
	status := http.StatusOK
	f.http = map[string]http.HandlerFunc{csrPath: func(w http.ResponseWriter, r *http.Request) {
		c, _ := r.Cookie("ZM_ADMIN_AUTH_TOKEN")
		if c != nil {
			cookie = c.Value
		}
		server = r.URL.Query().Get("server")
		w.WriteHeader(status)
		io.WriteString(w, csr)
	}}
	ctx := admin.WithToken(context.Background(), "j")
	if got, err := s.CSR(ctx, "s1"); err != nil || got != nil || server != "" {
		t.Fatalf("sans demande : %+v, %v ; téléchargement %q", got, err, server)
	}
	if b := f.got["GetCSR"]; b["server"] != "s1" || b["type"] != "comm" {
		t.Errorf("GetCSR = %v", b)
	}
	exists = "1"
	got, err := s.CSR(ctx, "s1")
	if err != nil || got == nil || got.PEM != csr || cookie != "j" || server != "s1" {
		t.Fatalf("demande : %+v, %v ; cookie %q, serveur %q", got, err, cookie, server)
	}
	status = http.StatusUnauthorized
	var refused *admin.Refused
	if _, err := s.CSR(ctx, "s1"); !errors.As(err, &refused) {
		t.Errorf("droit getCSR manquant : %v", err)
	}
	status, csr = http.StatusOK, certPEM(t, "pas une demande")
	if _, err := s.CSR(ctx, "s1"); err == nil {
		t.Error("un certificat lu pour une demande")
	}
}

type uploads struct {
	mu    sync.Mutex
	files []string // what was received, in order
	types []string
	names []string
}

func (u *uploads) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c, _ := r.Cookie("ZM_ADMIN_AUTH_TOKEN"); c == nil || c.Value != "j" || r.Method != http.MethodPost || r.URL.Query().Get("fmt") != "raw,extended" {
			t.Errorf("envoi : %s %s, cookie %v", r.Method, r.URL, c)
		}
		b, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		defer u.mu.Unlock()
		u.files = append(u.files, string(b))
		u.types = append(u.types, r.Header.Get("Content-Type"))
		u.names = append(u.names, r.Header.Get("Content-Disposition"))
		fmt.Fprintf(w, `200,'null',[{"aid":"aid-secret-%d","ct":"application/x-pem-file","filename":"x","s":%d}]`, len(u.files), len(b))
	}
}

// Each certificate is its own upload, under the administrator's cookie, as PEM; InstallCert names
// them by their ids, the root apart, the intermediates in order.
func TestAdminDeployCommercial(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{"InstallCert": `{"server":"mail.f.test"}`})
	u := &uploads{}
	f.http = map[string]http.HandlerFunc{"/service/upload": u.handler(t)}
	chain := admin.CertChain{Cert: certPEM(t, "mail.f.test"), Intermediates: []string{certPEM(t, "I1"), certPEM(t, "I2")}, Root: certPEM(t, "R")}
	if err := s.DeployCommercial(admin.WithToken(context.Background(), "j"), "s1", chain); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(u.files, []string{chain.Cert, chain.Root, chain.Intermediates[0], chain.Intermediates[1]}) {
		t.Errorf("envois : %d", len(u.files))
	}
	for i, ct := range u.types {
		if ct != "application/x-pem-file" || !strings.HasPrefix(u.names[i], "attachment; filename=") {
			t.Errorf("envoi %d : %q, %q", i, ct, u.names[i])
		}
	}
	got := f.got["InstallCert"]
	want := "map[cert:map[aid:aid-secret-1 filename:certificat.pem] intermediateCA:[map[aid:aid-secret-3 filename:intermediaire-1.pem] " +
		"map[aid:aid-secret-4 filename:intermediaire-2.pem]] rootCA:map[aid:aid-secret-2 filename:racine.pem]]"
	if got["server"] != "s1" || got["type"] != "comm" || fmt.Sprint(got["comm_cert"]) != want {
		t.Errorf("InstallCert = %v", got)
	}
	// InstallCertRequest requires subject, even for comm; empty, since the certificate carries its own.
	if subject, ok := got["subject"].(map[string]any); !ok || len(subject) != 0 {
		t.Errorf("InstallCert sans sujet vide : %v", got["subject"])
	}
}

// What is not one certificate never leaves: a private key, two blocks, a request, text around,
// too many bytes.
func TestAdminUploadRefusedBeforeSending(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{"InstallCert": `{}`})
	u := &uploads{}
	f.http = map[string]http.HandlerFunc{"/service/upload": u.handler(t)}
	cert, root := certPEM(t, "mail.f.test"), certPEM(t, "R")
	key := "-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIA==\n-----END EC PRIVATE KEY-----\n"
	for name, c := range map[string]struct{ bad, want string }{
		"clé privée":           {cert + key, "private key"},
		"clé privée seule":     {key, "private key"},
		"deux blocs":           {cert + root, "single PEM CERTIFICATE block"},
		"demande":              {csrPEM(t), "not a PEM CERTIFICATE block"},
		"texte autour":         {"subject=x\n" + cert, "not a PEM CERTIFICATE block"},
		"en-tête":              {strings.Replace(cert, "-----\n", "-----\nProc-Type: 4,ENCRYPTED\n\n", 1), "single PEM CERTIFICATE block"},
		"trop gros":            {cert + strings.Repeat(" ", maxCertUpload), "more than"},
		"certificat illisible": {"-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n", "unreadable"},
	} {
		err := s.DeployCommercial(admin.WithToken(context.Background(), "j"), "s1", admin.CertChain{Cert: c.bad, Root: root})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s : %v", name, err)
		}
	}
	if len(u.files) != 0 || f.got["InstallCert"] != nil {
		t.Errorf("parti quand même : %d envois", len(u.files))
	}
}

// The server's refusal may name an upload by its id: the id is taken out, the kind of error kept.
func TestAdminDeployKeepsIDsOut(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{"InstallCert": "FAULT service.FAILURE File racine.pem uploaded as aid-secret-2 was not found."})
	u := &uploads{}
	f.http = map[string]http.HandlerFunc{"/service/upload": u.handler(t)}
	err := s.DeployCommercial(admin.WithToken(context.Background(), "j"), "s1", admin.CertChain{Cert: certPEM(t, "a"), Root: certPEM(t, "r")})
	var fault *Fault
	if !errors.As(err, &fault) || fault.Code != "service.FAILURE" || strings.Contains(err.Error(), "aid-secret") || !strings.Contains(err.Error(), "uploaded as … was") {
		t.Errorf("erreur : %v", err)
	}
	f.answers["InstallCert"] = "FAULT service.INVALID_REQUEST bad aid-secret-4"
	err = s.DeployCommercial(admin.WithToken(context.Background(), "j"), "s1", admin.CertChain{Cert: certPEM(t, "a"), Root: certPEM(t, "r")})
	var invalid *admin.Invalid
	if !errors.As(err, &invalid) || strings.Contains(err.Error(), "aid-secret") {
		t.Errorf("requête invalide : %v", err)
	}
}

func TestAdminUploadAnswers(t *testing.T) {
	f, s := newFakeAdmin(t, nil)
	answer := ""
	f.http = map[string]http.HandlerFunc{"/service/upload": func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, answer) }}
	ctx := admin.WithToken(context.Background(), "j")
	for a, want := range map[string]string{"413,'null'": "zimbraFileUploadMaxSize", "403,'null'": "blacklist", "200,'null',[]": "unreadable",
		"500,'null'": "response 500"} {
		answer = a
		if _, err := s.upload(ctx, "c.pem", certPEM(t, "a")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s : %v", a, err)
		}
	}
	answer = "401,'null'"
	if _, err := s.upload(ctx, "c.pem", certPEM(t, "a")); !errors.Is(err, admin.ErrSession) {
		t.Errorf("401 : %v", err)
	}
}

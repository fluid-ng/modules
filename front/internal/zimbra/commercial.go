// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

// The commercial certificate (zm-certificate-manager-store): a request made on the server
// (GenCSRRequest; zmcertmgr createcsr comm keeps the key on the server and in the directory), read
// back (GetCSRRequest, and the extension's downloadcsr handler for the PEM), then the signed
// certificate sent back with its chain (one /service/upload each, then InstallCertRequest type comm:
// the server checks the chain and the key with zmcertmgr, and deploys).
//
// InstallCert writes the uploads into the temporary directory of the mailboxd that receives it, and
// runs zmcertmgr deploycrt on the target server: the files are only there when the target is that
// mailboxd's own server. The console deploys on its own server only.

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/httpsec"
)

const (
	// cookieAdminToken is where Zimbra's servlets read an administrator's token on the
	// administration port (ZimbraServlet.getAdminAuthTokenFromCookie).
	cookieAdminToken = "ZM_ADMIN_AUTH_TOKEN"
	// maxCertUpload bounds one upload: one certificate, PEM. A certificate with a few names is 2 to
	// 3 KiB.
	maxCertUpload = 16 << 10
	// slowCall: zmcertmgr generates a key, or deploys a certificate for every service, through
	// RemoteManager (ssh, zmrcd).
	slowCall = 5 * time.Minute
	csrPath  = "/service/extension/com_zimbra_cert_manager/downloadcsr"
)

// slow returns a client like the console's, with a longer timeout.
func (s *AdminStore) slow() *AdminClient {
	return &AdminClient{Base: s.c.Base, HTTP: &http.Client{Transport: s.c.HTTP.Transport, Timeout: slowCall}}
}

func (s *AdminStore) GenerateCSR(ctx context.Context, serverID string, req admin.CSRRequest) error {
	body := map[string]any{"server": serverID, "new": "1", "type": "comm", "keysize": strconv.Itoa(req.KeySize),
		"digest": req.Digest, "CN": content{req.CN}}
	for k, v := range map[string]string{"C": req.C, "ST": req.ST, "L": req.L, "O": req.O, "OU": req.OU} {
		if v != "" {
			body[k] = content{v}
		}
	}
	if len(req.Names) > 0 {
		names := make([]content, 0, len(req.Names))
		for _, n := range req.Names {
			names = append(names, content{n})
		}
		body["SubjectAltName"] = names
	}
	return s.slow().Call(ctx, admin.Token(ctx), nsAdmin, "GenCSR", body, nil)
}

func (s *AdminStore) CSR(ctx context.Context, serverID string) (*admin.CSR, error) {
	var rep struct {
		Exists json.RawMessage `json:"csr_exists"`
	}
	if err := s.call(ctx, "GetCSR", map[string]any{"server": serverID, "type": "comm"}, &rep); err != nil {
		return nil, err
	}
	if text(rep.Exists) != "1" {
		return nil, nil
	}
	raw, err := s.adminGet(ctx, csrPath+"?"+url.Values{"server": {serverID}}.Encode(), maxCertUpload)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || (block.Type != "CERTIFICATE REQUEST" && block.Type != "NEW CERTIFICATE REQUEST") {
		return nil, errors.New("zimbra: the certificate request read is not a PEM request")
	}
	if _, err := x509.ParseCertificateRequest(block.Bytes); err != nil {
		return nil, fmt.Errorf("zimbra: unreadable certificate request: %w", err)
	}
	return &admin.CSR{PEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: block.Bytes}))}, nil
}

// adminGet reads a file a servlet of the administration port serves, under the administrator's token.
func (s *AdminStore) adminGet(ctx context.Context, path string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.c.Base+path, nil)
	if err != nil {
		return nil, err
	}
	req.AddCookie(&http.Cookie{Name: cookieAdminToken, Value: admin.Token(ctx)})
	req.Header.Set("User-Agent", adminAgent+"/"+adminVersion)
	res, err := httpsec.Do(s.c.HTTP, req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return nil, &admin.Refused{Reason: "getCSR"}
	case res.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("zimbra: %s, HTTP %d", path[:strings.IndexByte(path+"?", '?')], res.StatusCode)
	case int64(len(raw)) > limit:
		return nil, fmt.Errorf("zimbra: %s: more than %d bytes", path[:strings.IndexByte(path+"?", '?')], limit)
	}
	return raw, nil
}

// OneCertificate checks what may be uploaded: a single PEM CERTIFICATE block that parses, nothing
// around it but blank space, no header, and no private key anywhere.
func OneCertificate(text string) error {
	if len(text) > maxCertUpload {
		return fmt.Errorf("certificate of more than %d bytes", maxCertUpload)
	}
	if strings.Contains(text, "PRIVATE KEY") {
		return errors.New("a private key never leaves the console")
	}
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "-----BEGIN CERTIFICATE-----") {
		return errors.New("not a PEM CERTIFICATE block")
	}
	block, rest := pem.Decode([]byte(trimmed))
	if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) > 0 || strings.TrimSpace(string(rest)) != "" {
		return errors.New("a single PEM CERTIFICATE block, with no header or text around")
	}
	if _, err := x509.ParseCertificate(block.Bytes); err != nil {
		return fmt.Errorf("unreadable certificate: %w", err)
	}
	return nil
}

// upload sends one certificate to /service/upload as the administrator, and returns its id. What
// OneCertificate refuses is not sent. The id goes nowhere but into InstallCertRequest.
func (s *AdminStore) upload(ctx context.Context, filename, cert string) (string, error) {
	if err := OneCertificate(cert); err != nil {
		return "", fmt.Errorf("zimbra: upload refused before it left: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.c.Base+"/service/upload?fmt=raw,extended", strings.NewReader(cert))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-pem-file")
	req.Header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	req.Header.Set("User-Agent", adminAgent+"/"+adminVersion)
	req.AddCookie(&http.Cookie{Name: cookieAdminToken, Value: admin.Token(ctx)})
	res, err := httpsec.Do(s.c.HTTP, req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<10))
	if err != nil {
		return "", err
	}
	answer := strings.TrimSpace(string(raw))
	status, _, _ := strings.Cut(answer, ",")
	switch {
	case res.StatusCode == http.StatusUnauthorized || status == "401":
		return "", fmt.Errorf("%w: certificate upload refused (401)", admin.ErrSession)
	case status == "413":
		return "", errors.New("zimbra: certificate larger than zimbraFileUploadMaxSize")
	case status == "403":
		return "", errors.New("zimbra: file type refused on upload (zimbra_file_content_type_blacklist)")
	case status != "200":
		return "", fmt.Errorf("zimbra: certificate upload refused (HTTP %d, response %s)", res.StatusCode, status)
	}
	start, end := strings.IndexByte(answer, '['), strings.LastIndexByte(answer, ']')
	var sent []struct {
		AID string `json:"aid"`
	}
	if start < 0 || end < start || json.Unmarshal([]byte(answer[start:end+1]), &sent) != nil || len(sent) != 1 || sent[0].AID == "" {
		return "", errors.New("zimbra: unreadable upload response")
	}
	return sent[0].AID, nil
}

func (s *AdminStore) DeployCommercial(ctx context.Context, serverID string, chain admin.CertChain) error {
	if chain.Cert == "" || chain.Root == "" {
		return errors.New("zimbra: a certificate and its root are needed")
	}
	var ids []string
	file := func(name, cert string) (map[string]any, error) {
		aid, err := s.upload(ctx, name, cert)
		if err != nil {
			return nil, err
		}
		ids = append(ids, aid)
		return map[string]any{"aid": aid, "filename": name}, nil
	}
	leaf, err := file("certificat.pem", chain.Cert)
	if err != nil {
		return err
	}
	root, err := file("racine.pem", chain.Root)
	if err != nil {
		return err
	}
	comm := map[string]any{"cert": leaf, "rootCA": root}
	var inter []map[string]any
	for i, c := range chain.Intermediates {
		f, err := file(fmt.Sprintf("intermediaire-%d.pem", i+1), c)
		if err != nil {
			return err
		}
		inter = append(inter, f)
	}
	if len(inter) > 0 {
		comm["intermediateCA"] = inter
	}
	// InstallCertRequest requires the subject element, even for comm: the handler reads it before it
	// looks at the type (InstallCert.handle, GenerateCSR.getSubject). Empty is enough: for comm,
	// zmcertmgr deploycrt takes the subject from the certificate, and the request's is not used.
	err = s.slow().Call(ctx, admin.Token(ctx), nsAdmin, "InstallCert",
		map[string]any{"server": serverID, "type": "comm", "subject": map[string]any{}, "comm_cert": comm}, nil)
	return withoutIDs(err, ids)
}

// withoutIDs takes the uploads' ids out of what the server answers (« File certificat.pem uploaded
// as <id> was not found. »): they go nowhere else, not even into an error the console shows and
// writes in its journal. The kind of error is kept.
func withoutIDs(err error, ids []string) error {
	if err == nil {
		return nil
	}
	scrub := func(s string) string {
		for _, id := range ids {
			s = strings.ReplaceAll(s, id, "…")
		}
		return s
	}
	if scrub(err.Error()) == err.Error() {
		return err
	}
	var fault *Fault
	var invalid *admin.Invalid
	var refused *admin.Refused
	switch {
	case errors.As(err, &invalid):
		return &admin.Invalid{Code: invalid.Code, Reason: scrub(invalid.Reason)}
	case errors.As(err, &refused):
		return &admin.Refused{Reason: scrub(refused.Reason)}
	case errors.Is(err, admin.ErrSession):
		return fmt.Errorf("%w: %s", admin.ErrSession, scrub(err.Error()))
	case errors.As(err, &fault):
		return &Fault{Code: fault.Code, Reason: scrub(fault.Reason)}
	}
	return errors.New(scrub(err.Error()))
}

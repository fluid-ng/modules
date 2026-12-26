// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// defaultDays and maxDays: the life of a self-signed certificate, 365 days by default, from 1
	// to 3650 (docs/admin/certificats.md, § 6.8).
	defaultDays = 365
	maxDays     = 3650

	// zimbraServer holds Zimbra's self-signed certificate, server.crt, and its key, server.key:
	// createcrt replaces both, and deploycrt self deploys them (V5).
	zimbraServer = "/opt/zimbra/ssl/zimbra/server"
	serverCert   = "server.crt"
	serverKey    = "server.key"

	// returnDir holds, for the time of one auto-signe, the self-signed certificate in service that
	// it replaces, with its key (§ 6.8). It is kept after a going back that failed, until the next
	// auto-signe.
	returnDir = "retour"
)

// returnFile: a file of returnDir, or the temporary file of one (writeNew).
var returnFile = regexp.MustCompile(`^\.?server\.(crt|key)(\.[0-9a-f]{32})?$`)

func (g *Gestures) server() string {
	if g.Server != "" {
		return g.Server
	}
	return zimbraServer
}

// selfFile is a file of the self-signed certificate in service, with its mode.
type selfFile struct {
	name string
	data []byte
	mode fs.FileMode
}

// selfSet is the self-signed certificate in service: server.crt, then server.key.
type selfSet struct {
	leaf  *x509.Certificate
	files [2]selfFile
}

func (s *selfSet) clear() {
	if s != nil {
		clear(s.files[1].data)
	}
}

// selfInService reads server.crt and server.key, and gives them when the first certificate of
// server.crt is the one deployed, its key goes with it, and both are files of the gestures' user:
// they are put back by that user, in their mode (§ 6.8). Else it says why not.
func (g *Gestures) selfInService(deployed *x509.Certificate) (*selfSet, string) {
	if deployed == nil {
		return nil, "the certificate in service is unreadable"
	}
	s := &selfSet{}
	for i, name := range []string{serverCert, serverKey} {
		data, mode, err := readOwnFile(filepath.Join(g.server(), name))
		if err != nil {
			s.clear()
			return nil, fmt.Sprintf("%s: %v", name, err)
		}
		s.files[i] = selfFile{name: name, data: data, mode: mode}
	}
	certs, err := readCerts(filepath.Join(g.server(), serverCert))
	switch {
	case err != nil:
		s.clear()
		return nil, err.Error()
	case !bytes.Equal(certs[0].Raw, deployed.Raw):
		s.clear()
		return nil, "server.crt is not the certificate in service"
	case !keyMatches(s.files[1].data, certs[0]):
		s.clear()
		return nil, "server.key does not go with server.crt"
	}
	s.leaf = certs[0]
	return s, ""
}

// readOwnFile reads a regular file of the gestures' user, and its mode.
func readOwnFile(path string) ([]byte, fs.FileMode, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case !fi.Mode().IsRegular():
		return nil, 0, errors.New("it is not a file")
	case !ok || int(st.Uid) != os.Geteuid():
		return nil, 0, errors.New("it does not belong to the gestures' user")
	}
	data, err := readLimited(path)
	return data, fi.Mode().Perm(), err
}

// restore writes server.crt and server.key back, whole each, in their mode.
func (s *selfSet) restore(dir string) error {
	for _, f := range s.files {
		if err := replaceFile(filepath.Join(dir, f.name), f.data, f.mode); err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
	}
	return nil
}

// clearReturn empties returnDir of what an auto-signe put there. Nothing else is touched.
func (s *Store) clearReturn() error {
	dir := filepath.Join(s.Dir, returnDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("Gestures store: %w", err)
	}
	for _, e := range entries {
		if !returnFile.MatchString(e.Name()) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("Gestures store: %w", err)
		}
	}
	return nil
}

// keepReturn copies the self-signed certificate in service to returnDir, whole or not at all.
func (s *Store) keepReturn(self *selfSet) error {
	dir := filepath.Join(s.Dir, returnDir)
	for _, f := range self.files {
		if err := writeNew(dir, f.name, f.data); err != nil {
			s.clearReturn()
			return err
		}
	}
	return nil
}

// selfSign is the gesture self-signed (§ 6.8). createcrt writes the new key to the directory before
// deploycrt self deploys it (V5): a failure in between would leave the directory with a key that
// does not go with its certificate. So what is in service is copied first: the commercial set, as
// a previous one, when it can be (§ 4.2); else the self-signed certificate in service, to
// returnDir; else nothing, and the gesture is done all the same, the self-signed certificate being
// the recourse of all the others. Then `zmcertmgr createcrt -new` with the names, the days and the
// key size, then `zmcertmgr deploycrt self`. createcrt takes no <self|comm>: Zimbra 10.1 refuses
// `createcrt self`. On a failure of either, what was copied is deployed back, within RollbackBound.
// The reload is the agent's, by the relance.
func (g *Gestures) selfSign(ctx context.Context, req Request, now time.Time) Response {
	if err := CheckNames(req.Names); err != nil {
		return failure(err)
	}
	days := req.Days
	if days == 0 {
		days = defaultDays
	}
	if days < 1 || days > maxDays {
		return failure(&Refusal{Message: fmt.Sprintf("Duration of %d days: from 1 to %d.", days, maxDays)})
	}
	bits, err := KeyBits(req.KeyBits)
	if err != nil {
		return failure(err)
	}
	if err := g.Store.clearReturn(); err != nil {
		return failure(err)
	}
	cur := g.current(now)
	defer cur.set.clear()
	var (
		self     *selfSet
		previous string
		none     string
	)
	if cur.set != nil {
		if err := g.Store.keep(cur.set, now); err != nil {
			return failure(fmt.Errorf("Copying the set in service failed, and nothing is done: %w", err))
		}
		previous = Fingerprint(cur.set.leaf)
	} else if cur.inService {
		none = cur.reason
	} else if self, none = g.selfInService(cur.deployed); self != nil {
		defer self.clear()
		if err := g.Store.keepReturn(self); err != nil {
			return failure(fmt.Errorf("Copying the self-signed certificate in service failed, and nothing is done: %w", err))
		}
	}
	resp := Response{Previous: previous}
	create := g.run(ctx, maxOutput, "zmcertmgr", "createcrt", "-new", "-days", strconv.Itoa(days),
		"-subjectAltNames", strings.Join(req.Names, ","), "-keysize", strconv.Itoa(bits))
	resp.Steps = []Step{create}
	if !create.ok() {
		resp.Error = fmt.Sprintf("The self-signed certificate was not made (\"zmcertmgr createcrt\", code %d).", create.Code)
		return g.selfBack(ctx, resp, cur.set, self, none)
	}
	deploy := g.run(ctx, maxOutput, "zmcertmgr", "deploycrt", "self")
	resp.Steps = append(resp.Steps, deploy)
	if !deploy.ok() {
		resp.Error = fmt.Sprintf("Deploying the self-signed certificate failed (\"zmcertmgr deploycrt self\", code %d).", deploy.Code)
		return g.selfBack(ctx, resp, cur.set, self, none)
	}
	g.Store.clearReturn()
	resp.OK = true
	if d, err := readCerts(g.deployedPath()); err == nil {
		resp.Fingerprint = Fingerprint(d[0])
	}
	return resp
}

// selfBack deploys back, after an auto-signe that failed, what was in service: the commercial set
// by `deploycrt comm` with its files, or the self-signed certificate by server.crt and server.key
// written back, then `deploycrt self`. returnDir is emptied, unless putting the self-signed
// certificate back failed: its copy is then all that is left of it.
func (g *Gestures) selfBack(ctx context.Context, resp Response, back *certSet, self *selfSet, none string) Response {
	if back == nil && self == nil {
		resp.Error += fmt.Sprintf(" Nothing was in service to return to (%s): nothing is restored.", none)
		return resp
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), RollbackBound)
	defer cancel()
	const kept = " Its copy stays in the gestures store, under retour/, until the next self-signed one."
	var b Step
	if back != nil {
		resp.Rollback = &Rollback{To: RollbackPrevious, Fingerprint: Fingerprint(back.leaf)}
		tmp, err := os.MkdirTemp("", "gestes-")
		if err != nil {
			resp.Error += fmt.Sprintf(" Temporary directory: %v: nothing is restored.", err)
			return resp
		}
		defer os.RemoveAll(tmp)
		b = g.deploycrt(rctx, tmp, "b", back)
	} else {
		resp.Rollback = &Rollback{To: RollbackSelf, Fingerprint: Fingerprint(self.leaf)}
		if err := self.restore(g.server()); err != nil {
			resp.Error += fmt.Sprintf(" The previous self-signed one could not be put back (%v): nothing is restored.", err) + kept
			return resp
		}
		b = g.run(rctx, maxOutput, "zmcertmgr", "deploycrt", "self")
	}
	resp.Steps = append(resp.Steps, b)
	resp.Rollback.OK = b.ok()
	switch {
	case !b.ok() && back != nil:
		resp.Error += fmt.Sprintf(" The return to the commercial set failed too (\"%s\", code %d).", b.Command, b.Code)
	case !b.ok():
		resp.Error += fmt.Sprintf(" The return to the previous self-signed one failed too (\"%s\", code %d).", b.Command, b.Code) + kept
		return resp
	case back != nil:
		resp.Error += " The commercial set that was in service is back."
	default:
		resp.Error += " The self-signed one that was in service is back."
	}
	g.Store.clearReturn()
	return resp
}

// domains is the gesture domains: `zmprov -l gad`, the domains of Zimbra, one per line. A line
// that is not a DNS name in lower case is left out, and counted. An output beyond what is read is
// refused rather than cut: its last line could be a name cut short.
func (g *Gestures) domains(ctx context.Context) Response {
	s, raw, over := g.runCapture(ctx, maxOutput, "zmprov", "-l", "gad")
	if !s.ok() {
		return Response{Error: fmt.Sprintf("The list of domains was not read (\"zmprov -l gad\", code %d).", s.Code), Steps: []Step{s}}
	}
	if over {
		return failure(fmt.Errorf("The list of domains exceeds %d KiB: it is not read.", captureMax>>10))
	}
	resp := Response{OK: true}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case len(line) <= 253 && dnsName.MatchString(line):
			resp.Domains = append(resp.Domains, line)
		default:
			resp.Skipped++
		}
	}
	return resp
}

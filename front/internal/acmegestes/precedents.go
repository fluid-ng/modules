// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

const (
	// previousDir holds the previous commercial sets, one directory each, named by the fingerprint
	// of its certificate (§ 4.4).
	previousDir = "precedents"
	// keepPrevious: the two last sets replaced are kept.
	keepPrevious = 2
	// revertMargin: a previous set goes back only if it is valid 7 days more (§ 4.4).
	revertMargin = 7 * 24 * time.Hour

	previousCert  = "certificat.pem"
	previousChain = "chaine.pem"
	previousKey   = "cle.pem"
)

// previousTemp: the temporary directory of a copy that a crash left behind.
var previousTemp = regexp.MustCompile(`^\.[0-9a-f]{64}\.[0-9a-f]{32}$`)

// keep copies a set in service as a previous one, whole or not at all: a temporary directory,
// then renamed. A set already kept becomes the most recent. Then the previous sets beyond the two
// most recent are removed, and the expired ones.
func (s *Store) keep(set *certSet, now time.Time) error { return s.keepBut(set, now, "") }

// keepBut is keep for revenir: serving is the fingerprint of the previous set that goes back in
// service, and prune spares it.
func (s *Store) keepBut(set *certSet, now time.Time, serving string) error {
	dir := filepath.Join(s.Dir, previousDir)
	fp := Fingerprint(set.leaf)
	final := filepath.Join(dir, fp)
	fi, err := os.Lstat(final)
	switch {
	case err == nil && fi.IsDir():
		if err := os.Chtimes(final, now, now); err != nil {
			return fmt.Errorf("Gestures store: %w", err)
		}
	case err == nil:
		return fmt.Errorf("Gestures store: %s is not a directory.", fp)
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("Gestures store: %w", err)
	default:
		suffix, err := newID()
		if err != nil {
			return err
		}
		tmp := filepath.Join(dir, "."+fp+"."+suffix)
		if err := os.Mkdir(tmp, 0o700); err != nil {
			return fmt.Errorf("Gestures store: %w", err)
		}
		err = writeNew(tmp, previousCert, pemCerts(set.leaf))
		if err == nil {
			err = writeNew(tmp, previousChain, pemCerts(set.chain...))
		}
		if err == nil {
			err = writeNew(tmp, previousKey, set.key)
		}
		if err == nil {
			err = os.Chtimes(tmp, now, now)
		}
		if err == nil {
			err = os.Rename(tmp, final)
		}
		if err == nil {
			err = syncDir(dir)
		}
		if err != nil {
			os.RemoveAll(tmp)
			return fmt.Errorf("Gestures store: %w", err)
		}
	}
	return s.prune(now, serving)
}

// previous is one previous set of the store, as its directory holds it.
type previous struct {
	fp    string
	leaf  *x509.Certificate
	saved time.Time
}

// listPrevious lists the previous sets whose certificate can be read, the most recent first.
// The directories that are not one are left out.
func (s *Store) listPrevious() ([]previous, error) {
	dir := filepath.Join(s.Dir, previousDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("Gestures store: %w", err)
	}
	var out []previous
	for _, e := range entries {
		if !fingerprintPattern.MatchString(e.Name()) || !e.IsDir() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		p := previous{fp: e.Name(), saved: fi.ModTime()}
		if certs, err := ParseCertificates(readOrNil(filepath.Join(dir, e.Name(), previousCert))); err == nil && len(certs) == 1 && Fingerprint(certs[0]) == p.fp {
			p.leaf = certs[0]
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b previous) int { return b.saved.Compare(a.saved) })
	return out, nil
}

func readOrNil(path string) []byte {
	b, _ := readLimited(path)
	return b
}

// prune removes the temporary directories of copies a crash left behind, the previous sets that
// cannot be read or have expired, and those beyond the two most recent. serving, when not empty,
// is the fingerprint of the certificate in service, or of the one revenir puts back: its copy
// stays until it expires, and does not count in the two. It runs under the lock.
func (s *Store) prune(now time.Time, serving string) error {
	dir := filepath.Join(s.Dir, previousDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("Gestures store: %w", err)
	}
	for _, e := range entries {
		if previousTemp.MatchString(e.Name()) && e.IsDir() {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return fmt.Errorf("Gestures store: %w", err)
			}
		}
	}
	list, err := s.listPrevious()
	if err != nil {
		return err
	}
	kept := 0
	for _, p := range list {
		live := p.leaf != nil && !now.After(p.leaf.NotAfter)
		if live && p.fp == serving {
			continue
		}
		if live && kept < keepPrevious {
			kept++
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, p.fp)); err != nil {
			return fmt.Errorf("Gestures store: %w", err)
		}
	}
	return nil
}

// loadPrevious reads a previous set whole: its certificate, of the fingerprint given, its chain and
// its key.
func (s *Store) loadPrevious(fp string) (*certSet, error) {
	dir := filepath.Join(s.Dir, previousDir, fp)
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil, &Refusal{Message: "No previous one under this fingerprint."}
	}
	bad := func(what string, err error) error {
		return fmt.Errorf("Gestures store: the previous one %.16s…: %s: %v", fp, what, err)
	}
	b, err := readLimited(filepath.Join(dir, previousCert))
	if err != nil {
		return nil, bad("certificat", err)
	}
	leaf, err := ParseCertificates(b)
	if err != nil {
		return nil, bad("certificat", err)
	}
	if len(leaf) != 1 || Fingerprint(leaf[0]) != fp {
		return nil, bad("certificat", errors.New("it is not the fingerprint's"))
	}
	if b, err = readLimited(filepath.Join(dir, previousChain)); err != nil {
		return nil, bad("chaîne", err)
	}
	chain, err := ParseCertificates(b)
	if err != nil {
		return nil, bad("chaîne", err)
	}
	key, err := readLimited(filepath.Join(dir, previousKey))
	if err != nil {
		return nil, bad("clé", err)
	}
	return &certSet{leaf: leaf[0], chain: chain, key: key}, nil
}

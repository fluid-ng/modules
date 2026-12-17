// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

// A manifest's signature is an SSH signature (OpenSSH's PROTOCOL.sshsig), as
//
//	ssh-keygen -Y sign -f <key> -n fluid-ng-module module.json
//
// writes it to module.json.sig, by an Ed25519 key. It is read here with the standard library
// alone. The verifier asks for the magic SSHSIG and version 1, the namespace fluid-ng-module
// exactly and an empty reserved field, the hash sha512, and an ssh-ed25519 key equal, byte for
// byte, to a trusted one; no byte may be left over, in the envelope nor in the key or the
// signature it carries. Security keys (sk-*), RSA and ECDSA are refused.

// Namespace is the one a module's signature is made in.
const Namespace = "fluid-ng-module"

// ErrSignature is any signature that does not vouch for its manifest.
var ErrSignature = errors.New("modules: the signature is refused")

// What a signature is refused for. Each is wrapped in ErrSignature.
var (
	errArmor     = errors.New("not an armored SSH signature")
	errMagic     = errors.New("not an SSHSIG envelope")
	errVersion   = errors.New("not version 1")
	errNamespace = errors.New("not the namespace " + Namespace)
	errReserved  = errors.New("the reserved field is not empty")
	errHash      = errors.New("the hash is not sha512")
	errKeyType   = errors.New("not an ssh-ed25519 key")
	errUntrusted = errors.New("not a trusted key")
	errSigType   = errors.New("not an ssh-ed25519 signature")
	errLeftOver  = errors.New("bytes left over")
	errShort     = errors.New("cut short")
	errMismatch  = errors.New("does not match the manifest")
)

const (
	sigMagic   = "SSHSIG"
	sigVersion = 1
	sigHash    = "sha512"
	keyType    = "ssh-ed25519"
	armorBegin = "-----BEGIN SSH SIGNATURE-----"
	armorEnd   = "-----END SSH SIGNATURE-----"
	maxArmor   = 4 << 10 // an Ed25519 signature is some 300 bytes armored
	maxKeyFile = 4 << 10
)

// Key is a trusted public key: the wire form of an ssh-ed25519 key, as an envelope carries it.
type Key []byte

// Verify checks that sig, module.json.sig as ssh-keygen armors it, is a signature of message by
// one of the trusted keys, in the namespace fluid-ng-module.
func Verify(message, sig []byte, trusted []Key) error {
	if err := verify(message, sig, trusted); err != nil {
		return fmt.Errorf("%w: %w", ErrSignature, err)
	}
	return nil
}

func verify(message, sig []byte, trusted []Key) error {
	blob, err := unarmor(sig)
	if err != nil {
		return err
	}
	r := reader{b: blob}
	if magic := r.raw(len(sigMagic)); string(magic) != sigMagic {
		return errMagic
	}
	if v, ok := r.uint32(); !ok {
		return errShort
	} else if v != sigVersion {
		return errVersion
	}
	pub, namespace, reserved, hash, signature := r.str(), r.str(), r.str(), r.str(), r.str()
	if r.bad {
		return errShort
	}
	if len(r.b) != 0 {
		return errLeftOver
	}
	switch {
	case string(namespace) != Namespace:
		return errNamespace
	case len(reserved) != 0:
		return errReserved
	case string(hash) != sigHash:
		return errHash
	}
	key, err := parseKey(pub)
	if err != nil {
		return err
	}
	if !trustedKey(pub, trusted) {
		return errUntrusted
	}
	sr := reader{b: signature}
	algorithm, raw := sr.str(), sr.str()
	switch {
	case sr.bad:
		return errShort
	case string(algorithm) != keyType:
		return errSigType
	case len(sr.b) != 0:
		return errLeftOver
	case len(raw) != ed25519.SignatureSize:
		return errSigType
	}
	digest := sha512.Sum512(message)
	var signed bytes.Buffer
	signed.WriteString(sigMagic)
	for _, s := range [][]byte{namespace, reserved, hash, digest[:]} {
		writeString(&signed, s)
	}
	if !ed25519.Verify(key, signed.Bytes(), raw) {
		return errMismatch
	}
	return nil
}

func trustedKey(pub []byte, trusted []Key) bool {
	for _, k := range trusted {
		if bytes.Equal(pub, k) {
			return true
		}
	}
	return false
}

// parseKey reads the wire form of an ssh-ed25519 public key, with nothing after it.
func parseKey(blob []byte) (ed25519.PublicKey, error) {
	r := reader{b: blob}
	typ, key := r.str(), r.str()
	switch {
	case r.bad:
		return nil, errShort
	case string(typ) != keyType:
		return nil, errKeyType
	case len(r.b) != 0:
		return nil, errLeftOver
	case len(key) != ed25519.PublicKeySize:
		return nil, errKeyType
	}
	return ed25519.PublicKey(key), nil
}

// unarmor reads the one armored block of module.json.sig: its first line BEGIN, its last END,
// base64 between, and nothing else but line ends.
func unarmor(sig []byte) ([]byte, error) {
	if len(sig) > maxArmor {
		return nil, errArmor
	}
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(sig), "\r\n", "\n"), "\n"), "\n")
	if len(lines) < 3 || lines[0] != armorBegin || lines[len(lines)-1] != armorEnd {
		return nil, errArmor
	}
	body := strings.Join(lines[1:len(lines)-1], "")
	if strings.ContainsAny(body, " \t\r") {
		return nil, errArmor
	}
	blob, err := base64.StdEncoding.Strict().DecodeString(body)
	if err != nil || len(blob) == 0 {
		return nil, errArmor
	}
	return blob, nil
}

// ParseKey reads one trusted key as an OpenSSH public key file gives it: "ssh-ed25519 <base64>",
// then an optional comment, on one line.
func ParseKey(line []byte) (Key, error) {
	fields := strings.Fields(strings.TrimSpace(string(line)))
	if len(fields) < 2 || fields[0] != keyType || strings.Contains(strings.TrimSpace(string(line)), "\n") {
		return nil, fmt.Errorf("%w: %w", ErrSignature, errKeyType)
	}
	blob, err := base64.StdEncoding.Strict().DecodeString(fields[1])
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSignature, errKeyType)
	}
	if _, err := parseKey(blob); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSignature, err)
	}
	return Key(blob), nil
}

// LoadKeys reads the trusted keys of a directory: every file whose name ends in .pub holds one.
// A file that does not read as a key is an error, never skipped; so is a directory without one.
func LoadKeys(dir string) ([]Key, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("modules: the trusted keys: %w", err)
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("modules: the trusted keys: %w", err)
	}
	var keys []Key
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".pub") {
			continue
		}
		if !e.Type().IsRegular() {
			return nil, fmt.Errorf("modules: the trusted key %s is not a regular file", e.Name())
		}
		b, err := readBounded(root, e.Name(), maxKeyFile)
		if err != nil {
			return nil, fmt.Errorf("modules: the trusted key %s: %w", e.Name(), err)
		}
		k, err := ParseKey(b)
		if err != nil {
			return nil, fmt.Errorf("modules: the trusted key %s: %w", e.Name(), err)
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return nil, errors.New("modules: no trusted key")
	}
	return keys, nil
}

// readBounded reads a file of root, refusing one longer than n bytes.
func readBounded(root *os.Root, name string, n int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var b bytes.Buffer
	if _, err := b.ReadFrom(io.LimitReader(f, n+1)); err != nil {
		return nil, err
	}
	if int64(b.Len()) > n {
		return nil, fmt.Errorf("longer than %d bytes", n)
	}
	return b.Bytes(), nil
}

// reader reads the SSH wire encoding: a uint32 is big-endian, a string its uint32 length then its
// bytes. A read past the end sets bad and gives nothing.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) raw(n int) []byte {
	if r.bad || n > len(r.b) {
		r.bad = true
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) uint32() (uint32, bool) {
	b := r.raw(4)
	if b == nil {
		return 0, false
	}
	return binary.BigEndian.Uint32(b), true
}

func (r *reader) str() []byte {
	n, ok := r.uint32()
	if !ok || uint64(n) > uint64(len(r.b)) {
		r.bad = true
		return nil
	}
	return r.raw(int(n))
}

func writeString(w *bytes.Buffer, s []byte) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(s)))
	w.Write(n[:])
	w.Write(s)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The OpenSSH vector: testdata/module.json signed once by
//
//	ssh-keygen -Y sign -f <key> -n fluid-ng-module module.json
//
// with a key made for it and destroyed after; its public half is testdata/openssh.pub. It proves
// the verifier agrees with OpenSSH, not only with the signer of these tests.
func TestOpenSSHVector(t *testing.T) {
	message, sig, key := vector(t)
	if err := Verify(message, sig, []Key{key}); err != nil {
		t.Fatalf("the OpenSSH vector: %v", err)
	}
	changed := bytes.Replace(message, []byte(`"0.1.0"`), []byte(`"0.1.1"`), 1)
	if err := Verify(changed, sig, []Key{key}); !errors.Is(err, errMismatch) {
		t.Fatalf("the vector's message changed: %v", err)
	}
	other, _ := newKey(t)
	if err := Verify(message, sig, []Key{other}); !errors.Is(err, errUntrusted) {
		t.Fatalf("the vector against another key: %v", err)
	}
	if err := Verify(message, sig, nil); !errors.Is(err, ErrSignature) || !errors.Is(err, errUntrusted) {
		t.Fatalf("the vector without a trusted key: %v", err)
	}
}

func vector(t testing.TB) (message, sig []byte, key Key) {
	t.Helper()
	var err error
	if message, err = os.ReadFile(filepath.Join("testdata", "module.json")); err != nil {
		t.Fatal(err)
	}
	if sig, err = os.ReadFile(filepath.Join("testdata", "module.json.sig")); err != nil {
		t.Fatal(err)
	}
	pub, err := os.ReadFile(filepath.Join("testdata", "openssh.pub"))
	if err != nil {
		t.Fatal(err)
	}
	if key, err = ParseKey(pub); err != nil {
		t.Fatal(err)
	}
	return message, sig, key
}

// newKey draws a key for one test: never committed.
func newKey(t testing.TB) (Key, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return keyBlob(keyType, pub), priv
}

func keyBlob(typ string, pub []byte, more ...[]byte) []byte {
	var b bytes.Buffer
	writeString(&b, []byte(typ))
	writeString(&b, pub)
	for _, m := range more {
		b.Write(m)
	}
	return b.Bytes()
}

// envelope is a signature as these tests write it: each field may be set apart from the rule,
// and the signature is made over what the envelope says, with the hash it names, so that a
// verifier that left a rule out would take it.
type envelope struct {
	magic     string
	version   uint32
	key       []byte
	namespace string
	reserved  []byte
	hash      string
	sigType   string
	sigBytes  []byte // nil: made by priv
	sigMore   []byte // after the signature's two strings
	sigCut    int    // bytes cut from the end of the signature's blob, its length in the envelope kept true
	more      []byte // after the envelope's fields
}

func goodEnvelope(key Key) envelope {
	return envelope{magic: sigMagic, version: sigVersion, key: key, namespace: Namespace, hash: sigHash,
		sigType: keyType}
}

func (e envelope) sign(message []byte, priv ed25519.PrivateKey) []byte {
	var digest []byte
	switch e.hash {
	case "sha256":
		d := sha256.Sum256(message)
		digest = d[:]
	default:
		d := sha512.Sum512(message)
		digest = d[:]
	}
	var signed bytes.Buffer
	signed.WriteString(sigMagic)
	for _, s := range [][]byte{[]byte(e.namespace), e.reserved, []byte(e.hash), digest} {
		writeString(&signed, s)
	}
	raw := e.sigBytes
	if raw == nil {
		raw = ed25519.Sign(priv, signed.Bytes())
	}
	var sig bytes.Buffer
	writeString(&sig, []byte(e.sigType))
	writeString(&sig, raw)
	sig.Write(e.sigMore)
	signature := sig.Bytes()[:sig.Len()-e.sigCut]

	var b bytes.Buffer
	b.WriteString(e.magic)
	b.Write([]byte{byte(e.version >> 24), byte(e.version >> 16), byte(e.version >> 8), byte(e.version)})
	for _, s := range [][]byte{e.key, []byte(e.namespace), e.reserved, []byte(e.hash), signature} {
		writeString(&b, s)
	}
	b.Write(e.more)
	return armor(b.Bytes())
}

// armor writes a blob as ssh-keygen does: base64 in lines of 70.
func armor(blob []byte) []byte {
	enc := base64.StdEncoding.EncodeToString(blob)
	var b strings.Builder
	b.WriteString(armorBegin + "\n")
	for len(enc) > 70 {
		b.WriteString(enc[:70] + "\n")
		enc = enc[70:]
	}
	b.WriteString(enc + "\n" + armorEnd + "\n")
	return []byte(b.String())
}

// Every rule of the verifier, each with its refusal, after the witness that the same envelope,
// made right, is taken.
func TestVerifyRules(t *testing.T) {
	message := []byte(`{"id":"x"}`)
	key, priv := newKey(t)
	other, otherPriv := newKey(t)
	skKey := keyBlob("sk-ssh-ed25519@openssh.com", key[len(key)-ed25519.PublicKeySize:],
		[]byte{0, 0, 0, 4, 's', 's', 'h', ':'})
	rsaKey := keyBlob("ssh-rsa", []byte{1, 0, 1}, []byte{0, 0, 0, 1, 0xc3})
	longKey := keyBlob(keyType, key[len(key)-ed25519.PublicKeySize:], []byte{0})
	pub := key[len(key)-ed25519.PublicKeySize:]
	shortInner := keyBlob(keyType, pub[:ed25519.PublicKeySize-1])
	longInner := keyBlob(keyType, append(append([]byte(nil), pub...), 0))
	trusted := []Key{key, skKey, rsaKey, longKey, shortInner, longInner}

	if err := Verify(message, goodEnvelope(key).sign(message, priv), trusted); err != nil {
		t.Fatalf("witness: %v", err)
	}
	cases := []struct {
		name string
		edit func(*envelope)
		want error
	}{
		{"magic", func(e *envelope) { e.magic = "SSHSIH" }, errMagic},
		{"version 2", func(e *envelope) { e.version = 2 }, errVersion},
		{"version 0", func(e *envelope) { e.version = 0 }, errVersion},
		{"another namespace", func(e *envelope) { e.namespace = "file" }, errNamespace},
		{"a namespace that starts the same", func(e *envelope) { e.namespace = Namespace + "s" }, errNamespace},
		{"an empty namespace", func(e *envelope) { e.namespace = "" }, errNamespace},
		{"reserved not empty", func(e *envelope) { e.reserved = []byte("x") }, errReserved},
		{"sha256", func(e *envelope) { e.hash = "sha256" }, errHash},
		{"SHA512", func(e *envelope) { e.hash = "SHA512" }, errHash},
		{"a security key", func(e *envelope) { e.key = skKey }, errKeyType},
		{"an RSA key", func(e *envelope) { e.key = rsaKey }, errKeyType},
		{"a key with a byte left over", func(e *envelope) { e.key = longKey }, errLeftOver},
		{"an inner key of 31 bytes", func(e *envelope) { e.key = shortInner }, errKeyType},
		{"an inner key of 33 bytes", func(e *envelope) { e.key = longInner }, errKeyType},
		{"an untrusted key", func(e *envelope) { e.key = other }, errUntrusted},
		{"another signature's type", func(e *envelope) { e.sigType = "rsa-sha2-512" }, errSigType},
		{"a signature cut", func(e *envelope) { e.sigBytes = make([]byte, ed25519.SignatureSize-1) }, errSigType},
		{"a signature of 65 bytes", func(e *envelope) {
			e.sigBytes = make([]byte, ed25519.SignatureSize+1)
		}, errSigType},
		{"a signature cut inside a true envelope", func(e *envelope) { e.sigCut = 1 }, errShort},
		{"a signature's type cut inside a true envelope", func(e *envelope) { e.sigCut = 70 }, errShort},
		{"a signature with a byte left over", func(e *envelope) { e.sigMore = []byte{0} }, errLeftOver},
		{"an envelope with a byte left over", func(e *envelope) { e.more = []byte{0} }, errLeftOver},
		{"another key's signature", func(e *envelope) {
			e.sigBytes = ed25519.Sign(otherPriv, []byte("anything"))
		}, errMismatch},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := goodEnvelope(key)
			c.edit(&e)
			err := Verify(message, e.sign(message, priv), trusted)
			if !errors.Is(err, ErrSignature) || !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
	// The message changed by one byte.
	sig := goodEnvelope(key).sign(message, priv)
	if err := Verify([]byte(`{"id":"y"}`), sig, trusted); !errors.Is(err, errMismatch) {
		t.Fatalf("another message: %v", err)
	}
}

func TestEnvelopeCutShort(t *testing.T) {
	message := []byte("m")
	key, priv := newKey(t)
	blob, err := unarmor(goodEnvelope(key).sign(message, priv))
	if err != nil {
		t.Fatal(err)
	}
	for n := range len(blob) {
		err := Verify(message, armor(blob[:n]), []Key{key})
		if n == 0 && !errors.Is(err, errArmor) || n > 0 && err == nil {
			t.Fatalf("cut at %d: %v", n, err)
		}
	}
	// A string's length past the end.
	long := append([]byte(nil), blob...)
	long[len(sigMagic)+4+3] = 0xff
	if err := Verify(message, armor(long), []Key{key}); !errors.Is(err, errShort) {
		t.Fatalf("a length past the end: %v", err)
	}
}

func TestArmor(t *testing.T) {
	message := []byte("m")
	key, priv := newKey(t)
	good := goodEnvelope(key).sign(message, priv)
	if err := Verify(message, bytes.TrimSuffix(good, []byte("\n")), []Key{key}); err != nil {
		t.Fatalf("witness, without the last line end: %v", err)
	}
	if err := Verify(message, bytes.ReplaceAll(good, []byte("\n"), []byte("\r\n")), []Key{key}); err != nil {
		t.Fatalf("witness, CRLF: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(good), "\n"), "\n")
	cases := map[string]string{
		"empty":            "",
		"no BEGIN":         strings.Join(lines[1:], "\n"),
		"no END":           strings.Join(lines[:len(lines)-1], "\n"),
		"text before":      "x\n" + string(good),
		"text after":       string(good) + "x\n",
		"a space inside":   strings.Replace(string(good), lines[1], lines[1][:10]+" "+lines[1][10:], 1),
		"not base64":       strings.Replace(string(good), lines[1], "*"+lines[1][1:], 1),
		"another armor":    strings.Replace(string(good), "SSH SIGNATURE", "SIGNATURE", 2),
		"nothing between":  armorBegin + "\n" + armorEnd + "\n",
		"larger than 4KiB": armorBegin + "\n" + strings.Repeat("A", maxArmor) + "\n" + armorEnd + "\n",
	}
	for name, sig := range cases {
		if err := Verify(message, []byte(sig), []Key{key}); !errors.Is(err, ErrSignature) || !errors.Is(err, errArmor) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestParseKey(t *testing.T) {
	key, _ := newKey(t)
	line := keyType + " " + base64.StdEncoding.EncodeToString(key)
	for _, ok := range []string{line, line + " a comment", line + "\n", "  " + line + "  \n"} {
		k, err := ParseKey([]byte(ok))
		if err != nil || !bytes.Equal(k, key) {
			t.Errorf("%q: %v", ok, err)
		}
	}
	long := base64.StdEncoding.EncodeToString(append(append([]byte(nil), key...), 0))
	sk := base64.StdEncoding.EncodeToString(keyBlob("sk-ssh-ed25519@openssh.com", key[len(key)-32:]))
	for _, bad := range []string{
		"", keyType, "ssh-rsa " + base64.StdEncoding.EncodeToString(key), keyType + " ***",
		keyType + " " + long, "sk-ssh-ed25519@openssh.com " + sk, keyType + " " + sk,
		line + "\n" + line,
	} {
		if _, err := ParseKey([]byte(bad)); !errors.Is(err, ErrSignature) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestLoadKeys(t *testing.T) {
	key, _ := newKey(t)
	line := []byte(keyType + " " + base64.StdEncoding.EncodeToString(key) + " ours\n")
	dir := t.TempDir()
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LoadKeys(dir); err == nil {
		t.Fatal("a directory without a key")
	}
	write("ours.pub", line)
	write("README", []byte("not a key"))
	keys, err := LoadKeys(dir)
	if err != nil || len(keys) != 1 || !bytes.Equal(keys[0], key) {
		t.Fatalf("one key: %d %v", len(keys), err)
	}
	if err := os.Symlink(filepath.Join(dir, "ours.pub"), filepath.Join(dir, "link.pub")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKeys(dir); err == nil {
		t.Fatal("a link taken as a key")
	}
	if err := os.Remove(filepath.Join(dir, "link.pub")); err != nil {
		t.Fatal(err)
	}
	write("bad.pub", []byte("ssh-rsa AAAA"))
	if _, err := LoadKeys(dir); err == nil {
		t.Fatal("a file that is no key, skipped")
	}
	write("bad.pub", bytes.Repeat(line, maxKeyFile/len(line)+1))
	if _, err := LoadKeys(dir); err == nil {
		t.Fatal("a file too long, read")
	}
}

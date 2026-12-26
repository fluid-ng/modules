// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"bytes"
	"context"
	"crypto"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "magasin")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return &Store{Dir: dir}
}

func serve(t *testing.T, g *Gestures, req any) (Response, string) {
	t.Helper()
	var in bytes.Buffer
	if s, ok := req.(string); ok {
		in.WriteString(s)
	} else if err := json.NewEncoder(&in).Encode(req); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := g.Serve(context.Background(), &in, &out); err != nil {
		t.Fatal(err)
	}
	var resp Response
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("réponse %q : %v", out.String(), err)
	}
	return resp, out.String()
}

func TestCheckNames(t *testing.T) {
	ok := [][]string{
		{"mail.example.org"},
		{"mail.example.org", "autodiscover.example.org", "mail.example.net"},
		{"a-b.c1.example.org"},
	}
	for _, names := range ok {
		if err := CheckNames(names); err != nil {
			t.Errorf("%v : %v", names, err)
		}
	}
	many := make([]string, MaxNames+1)
	for i := range many {
		many[i] = "n" + strings.Repeat("x", i%5) + string(rune('a'+i%26)) + ".example.org"
	}
	bad := map[string][]string{
		"aucun":     nil,
		"majuscule": {"Mail.example.org"},
		"joker":     {"*.example.org"},
		"un label":  {"localhost"},
		"adresse":   {"192.0.2.1"},
		"tiret":     {"-mail.example.org"},
		"deux fois": {"mail.example.org", "mail.example.org"},
		"trop long": {strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61) + ".org"},
		"trop":      many,
	}
	for what, names := range bad {
		var r *Refusal
		if err := CheckNames(names); !errors.As(err, &r) {
			t.Errorf("%s: %v, attendu un refus", what, err)
		}
	}
}

func TestRequest(t *testing.T) {
	s := newStore(t)
	g := &Gestures{Set: SetGestures, Store: s}
	names := []string{"mail.example.org", "autodiscover.example.org"}
	resp, raw := serve(t, g, Request{Gesture: GestureRequest, Names: names})
	if !resp.OK {
		t.Fatalf("refusé : %s", resp.Error)
	}
	if strings.Contains(raw, "PRIVATE KEY") {
		t.Fatal("la réponse porte une clé")
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(resp.ID) {
		t.Fatalf("id %q", resp.ID)
	}
	block, _ := pem.Decode([]byte(resp.CSR))
	if block == nil || block.Type != "CERTIFICATE REQUEST" {
		t.Fatalf("demande %q", resp.CSR)
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := csr.CheckSignature(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(csr.DNSNames, " ") != strings.Join(names, " ") || csr.Subject.CommonName != names[0] {
		t.Fatalf("noms %v, CN %q", csr.DNSNames, csr.Subject.CommonName)
	}
	keyPath := filepath.Join(s.Dir, pendingDir, resp.ID+".key")
	fi, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("clé en %04o", fi.Mode().Perm())
	}
	data, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := pem.Decode(data)
	if kb == nil || kb.Type != "PRIVATE KEY" {
		t.Fatal("clé illisible")
	}
	key, err := x509.ParsePKCS8PrivateKey(kb.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := x509.MarshalPKIXPublicKey(key.(crypto.Signer).Public())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pub, csr.RawSubjectPublicKeyInfo) {
		t.Fatal("la clé n'est pas celle de la demande")
	}
	if got, _ := os.ReadFile(filepath.Join(s.Dir, pendingDir, resp.ID+".csr")); string(got) != resp.CSR {
		t.Fatal("la demande gardée diffère de celle rendue")
	}
	entries, _ := os.ReadDir(filepath.Join(s.Dir, pendingDir))
	if len(entries) != 2 {
		t.Fatalf("%d fichiers en attente, attendu 2 (pas de temporaire laissé)", len(entries))
	}
}

func TestRequestLongServerName(t *testing.T) {
	g := &Gestures{Set: SetGestures, Store: newStore(t)}
	long := strings.Repeat("a", 60) + ".example.org"
	resp, _ := serve(t, g, Request{Gesture: GestureRequest, Names: []string{long}})
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	block, _ := pem.Decode([]byte(resp.CSR))
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if csr.Subject.CommonName != "" || len(csr.DNSNames) != 1 || csr.DNSNames[0] != long {
		t.Fatalf("CN %q, noms %v : un nom de plus de 64 caractères ne va que dans les noms", csr.Subject.CommonName, csr.DNSNames)
	}
}

func TestRequestRefusals(t *testing.T) {
	g := &Gestures{Set: SetGestures, Store: newStore(t)}
	cases := map[string]any{
		"taille":        Request{Gesture: GestureRequest, Names: []string{"mail.example.org"}, KeyBits: 1024},
		"noms":          Request{Gesture: GestureRequest, Names: []string{"*.example.org"}},
		"geste inconnu": Request{Gesture: "shell"},
		"champ inconnu": `{"gesture":"request","names":["mail.example.org"],"cle":"x"}`,
		"illisible":     `{"gesture":`,
		"trop long":     `{"gesture":"request","names":["` + strings.Repeat("a", MaxRequest) + `"]}`,
	}
	for what, req := range cases {
		resp, _ := serve(t, g, req)
		if resp.OK || resp.Error == "" {
			t.Errorf("%s : %+v, attendu un refus", what, resp)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(g.Store.Dir, pendingDir)); len(entries) != 0 {
		t.Fatalf("%d fichiers laissés par des refus", len(entries))
	}
}

func TestPurgeAndBound(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	g := &Gestures{Set: SetGestures, Store: s, Now: func() time.Time { return now }}
	if err := s.check(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.Dir, pendingDir)
	put := func(name string, age time.Duration) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	old := strings.Repeat("0", 32)
	put(old+".key", 25*time.Hour)
	put(old+".csr", 25*time.Hour)
	put("autre", 48*time.Hour)
	tmp := "." + old + ".key." + strings.Repeat("f", 32)
	put(tmp, 25*time.Hour)
	for i := range maxPending {
		put(strings.Repeat(string(rune('1'+i)), 32)+".key", time.Hour)
	}
	resp, _ := serve(t, g, Request{Gesture: GestureRequest, Names: []string{"mail.example.org"}})
	if resp.OK || !strings.Contains(resp.Error, "already wait") {
		t.Fatalf("%+v, attendu le refus de la borne", resp)
	}
	for _, name := range []string{old + ".key", old + ".csr", tmp} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v, attendu effacé après 24 h", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "autre")); err != nil {
		t.Error("un fichier qui n'est pas une pending key a été touché")
	}
	now = now.Add(24*time.Hour + time.Minute)
	if resp, _ := serve(t, g, Request{Gesture: GestureRequest, Names: []string{"mail.example.org"}}); !resp.OK {
		t.Fatalf("après 24 h : %s", resp.Error)
	}
}

func TestStoreChecks(t *testing.T) {
	s := newStore(t)
	if err := os.Chmod(s.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	g := &Gestures{Set: SetGestures, Store: s}
	if resp, _ := serve(t, g, Request{Gesture: GestureRequest, Names: []string{"mail.example.org"}}); resp.OK || !strings.Contains(resp.Error, "0700") {
		t.Fatalf("%+v, attendu le refus d'un magasin ouvert", resp)
	}
	g = &Gestures{Set: SetGestures, Store: &Store{Dir: filepath.Join(t.TempDir(), "absent")}}
	if resp, _ := serve(t, g, Request{Gesture: GestureRequest, Names: []string{"mail.example.org"}}); resp.OK {
		t.Fatal("un magasin absent est accepté")
	}
}

func TestLock(t *testing.T) {
	s := newStore(t)
	if err := s.check(); err != nil {
		t.Fatal(err)
	}
	unlock, err := s.lock()
	if err != nil {
		t.Fatal(err)
	}
	g := &Gestures{Set: SetGestures, Store: s}
	resp, _ := serve(t, g, Request{Gesture: GestureRequest, Names: []string{"mail.example.org"}})
	if resp.OK || !strings.Contains(resp.Error, "busy") {
		t.Fatalf("%+v, attendu « occupé »", resp)
	}
	unlock()
	if resp, _ := serve(t, g, Request{Gesture: GestureRequest, Names: []string{"mail.example.org"}}); !resp.OK {
		t.Fatalf("après le verrou : %s", resp.Error)
	}
}

func TestCall(t *testing.T) {
	dir, err := os.MkdirTemp("", "g")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	g := &Gestures{Set: SetGestures, Store: newStore(t)}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			g.Serve(context.Background(), c, c)
			c.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := Call(ctx, sock, Request{Gesture: GestureRequest, Names: []string{"mail.example.org"}})
	if err != nil || resp.ID == "" || resp.CSR == "" {
		t.Fatalf("%+v, %v", resp, err)
	}
	_, err = Call(ctx, sock, Request{Gesture: GestureRequest, Names: []string{"*.example.org"}})
	var r *Refusal
	if !errors.As(err, &r) || r.Message == "" {
		t.Fatalf("%v, attendu un *Refusal", err)
	}
}

// listenOnce listens on a socket of its own and gives its first connection to serve.
func listenOnce(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "g")
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close(); os.RemoveAll(dir) })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		serve(c)
	}()
	return sock
}

// TestCallSendsTheRequestAlone: Call sends the request and not a byte after it. Read whole, it leaves
// nothing in the socket: a connection closed with bytes unread then says that the gestures did not
// read the request.
func TestCallSendsTheRequestAlone(t *testing.T) {
	req := Request{Gesture: GestureDeploy, ID: "ab", Certificate: "c", Chain: "d"}
	want, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan []byte, 1)
	sock := listenOnce(t, func(c net.Conn) {
		var b []byte
		buf := make([]byte, 4096)
		for {
			// After the request, 200 ms for a byte more.
			c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			n, err := c.Read(buf)
			b = append(b, buf[:n]...)
			if err != nil {
				break
			}
		}
		got <- b
		c.Write([]byte(`{"ok":true}`))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := Call(ctx, sock, req); err != nil {
		t.Fatal(err)
	}
	if b := <-got; !bytes.Equal(b, want) {
		t.Errorf("envoyé %q ; voulu %q, et rien après", b, want)
	}
}

// TestCallRefusesTooLong: a request longer than the gestures read does not leave: they read whole all
// that the agent sends.
func TestCallRefusesTooLong(t *testing.T) {
	accepted := make(chan struct{}, 1)
	sock := listenOnce(t, func(net.Conn) { accepted <- struct{}{} })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Call(ctx, sock, Request{Gesture: GestureDeploy, Certificate: strings.Repeat("a", MaxRequest)})
	var r *Refusal
	if err == nil || errors.As(err, &r) || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("demande trop longue : %v", err)
	}
	select {
	case <-accepted:
		t.Error("la demande trop longue est partie")
	case <-time.After(100 * time.Millisecond):
	}
}

// TestUnread: only a connection closed before the request was read whole is Unread; an end after the
// reading, a wait, a socket that does not take it, or a refusal are not.
func TestUnread(t *testing.T) {
	op := func(op, call string, errno syscall.Errno) error {
		return &net.OpError{Op: op, Net: "unix", Err: os.NewSyscallError(call, errno)}
	}
	for _, c := range []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("gestures: unreadable response: %w", op("read", "read", syscall.ECONNRESET)), true},
		{fmt.Errorf("gestures: %w", op("write", "write", syscall.EPIPE)), true},
		{fmt.Errorf("gestures: unreadable response: %w", io.EOF), false},
		{fmt.Errorf("gestures: unreadable response: %w", io.ErrUnexpectedEOF), false},
		{fmt.Errorf("gestures: unreadable response: %w", os.ErrDeadlineExceeded), false},
		{fmt.Errorf("gestures: %w", op("dial", "connect", syscall.ECONNREFUSED)), false},
		{fmt.Errorf("gestures: %w", op("dial", "connect", syscall.ENOENT)), false},
		{&Refusal{Message: "Refusé."}, false},
		{nil, false},
	} {
		if got := Unread(c.err); got != c.want {
			t.Errorf("Unread(%v) = %v", c.err, got)
		}
	}
}

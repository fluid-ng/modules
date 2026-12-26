// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The check of docs/admin/certificats.md, § 6.11: after each reload and each restart, the agent
// opens TLS on each port of the server, with the server's name in SNI, and compares the
// fingerprint of what it serves with the certificate just deployed. It reads the certificate; it
// does not judge it.

// Proto: how a port reaches TLS.
type Proto string

const (
	Direct Proto = "tls"
	SMTP   Proto = "smtp" // EHLO, then STARTTLS
	IMAP   Proto = "imap" // STARTTLS
	POP3   Proto = "pop3" // STLS
	LDAP   Proto = "ldap" // the StartTLS extended operation
)

// Port is one port of the server and how it reaches TLS.
type Port struct {
	Port  int
	Proto Proto
}

var (
	// AfterReload: what `recharger` changes (§ 6.11): the proxy, then the MTA (V12).
	AfterReload = []Port{{443, Direct}, {9071, Direct}, {993, Direct}, {995, Direct}, {465, Direct},
		{143, IMAP}, {110, POP3}, {25, SMTP}, {587, SMTP}}
	// AfterRestart: what `redemarrer` changes: LDAP, then mailboxd, 7073 included (V5). 636 counts
	// only when something served it before the gesture.
	AfterRestart = []Port{{389, LDAP}, {636, Direct}, {7071, Direct}, {7073, Direct}, {8443, Direct}, {7993, Direct},
		{7995, Direct}, {7143, IMAP}, {7110, POP3}}
)

// ldapPort: the ports of LDAP. slapd does not always listen on the loopback: they are reached at
// an address of the machine's own interfaces, and only there (§ 3.2). Every other port is reached
// on 127.0.0.1 only.
func ldapPort(port int) bool { return port == 389 || port == 636 }

const (
	// probeTimeout: one port, from the dial to the end of the handshake.
	probeTimeout = 5 * time.Second
	// maxLine and maxLines bound what a server says before TLS.
	maxLine  = 1024
	maxLines = 64
	// maxLDAP bounds the answer to StartTLS.
	maxLDAP = 4096
)

// Served is what one port serves, or why it could not be read.
type Served struct {
	Port        int    `json:"port"`
	Fingerprint string `json:"fingerprint,omitempty" former:"empreinte"`
	// NotAfter is the end of the certificate served.
	NotAfter time.Time `json:"not_after,omitzero" former:"fin"`
	Error    string    `json:"error,omitempty" former:"erreur"`
}

// Answered: the port gave a certificate.
func (s Served) Answered() bool { return s.Error == "" && s.Fingerprint != "" }

// Checked is one port after a gesture.
type Checked struct {
	Served
	// OK: the port serves the certificate wanted.
	OK bool `json:"ok"`
	// Skipped: the port gave no certificate before the gesture, and is not counted.
	Skipped bool `json:"skipped,omitempty" former:"ecarte"`
}

// Prober reads what the ports of this machine serve.
type Prober struct {
	// ServerName is sent in SNI, and in the EHLO of SMTP.
	ServerName string
	// Local holds the addresses of the machine's own interfaces, where LDAP is read (LocalAddrs).
	// When none gives a connection, the error said is that of the last.
	Local []netip.Addr
	// Dial opens a connection to an address already checked; nil is a net.Dialer that checks it
	// again. For the tests.
	Dial func(ctx context.Context, address netip.AddrPort) (net.Conn, error)
	// Timeout bounds one port; 0 is 5 s.
	Timeout time.Duration
}

var loopback = netip.MustParseAddr("127.0.0.1")

// allowed: 127.0.0.1, or for LDAP an address of the machine (§ 3.2).
func (p *Prober) allowed(ap netip.AddrPort) bool {
	a := ap.Addr().Unmap()
	if ldapPort(int(ap.Port())) {
		return slices.Contains(p.Local, a)
	}
	return a == loopback
}

func (p *Prober) dial(ctx context.Context, ap netip.AddrPort) (net.Conn, error) {
	if !p.allowed(ap) {
		return nil, fmt.Errorf("%w: %s", ErrDestination, ap)
	}
	if p.Dial != nil {
		return p.Dial(ctx, ap)
	}
	d := net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		got, err := netip.ParseAddrPort(address)
		if err != nil || !p.allowed(got) {
			return fmt.Errorf("%w: %s", ErrDestination, address)
		}
		return nil
	}}
	return d.DialContext(ctx, "tcp", ap.String())
}

// Probe reads what each port serves, one after the other.
func (p *Prober) Probe(ctx context.Context, ports []Port) []Served {
	out := make([]Served, 0, len(ports))
	for _, port := range ports {
		out = append(out, p.serve(ctx, port))
	}
	return out
}

// Check reads the ports after a gesture and compares them with want, the fingerprint of the
// certificate deployed. A port that was read before the gesture (before, from Probe) and gave no
// certificate then is read too, but not counted. A port not read before is counted.
func (p *Prober) Check(ctx context.Context, ports []Port, want string, before []Served) []Checked {
	answered := map[int]bool{}
	for _, s := range before {
		answered[s.Port] = s.Answered()
	}
	out := make([]Checked, 0, len(ports))
	for _, s := range p.Probe(ctx, ports) {
		was, read := answered[s.Port]
		out = append(out, Checked{Served: s, OK: s.Answered() && s.Fingerprint == want, Skipped: read && !was})
	}
	return out
}

// Stale: the ports counted that do not serve the certificate wanted.
func Stale(checked []Checked) []int {
	var out []int
	for _, c := range checked {
		if !c.Skipped && !c.OK {
			out = append(out, c.Port)
		}
	}
	return out
}

// serve reads one port. LDAP is dialled at every address of the machine at once (first).
func (p *Prober) serve(ctx context.Context, port Port) Served {
	s, _ := p.leaf(ctx, port)
	return s
}

// leaf is serve, with the certificate served, for the passage of the state from version 1
// (passage.go); it is nil when the port gave none.
func (p *Prober) leaf(ctx context.Context, port Port) (Served, *x509.Certificate) {
	timeout := p.Timeout
	if timeout == 0 {
		timeout = probeTimeout
	}
	addrs := []netip.Addr{loopback}
	if ldapPort(port.Port) {
		addrs = p.Local
		if len(addrs) == 0 {
			return Served{Port: port.Port, Error: "no address of the machine to reach LDAP at"}, nil
		}
	}
	// One deadline for the port, from the dials to the end of the handshake, whatever the number
	// of addresses.
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := p.first(ctx, addrs, port.Port)
	if err != nil {
		return Served{Port: port.Port, Error: err.Error()}, nil
	}
	leaf, err := p.read(ctx, conn, port.Proto)
	if err != nil {
		return Served{Port: port.Port, Error: err.Error()}, nil
	}
	sum := sha256.Sum256(leaf.Raw)
	return Served{Port: port.Port, Fingerprint: hex.EncodeToString(sum[:]), NotAfter: leaf.NotAfter.UTC()}, leaf
}

// first dials every address at once and returns the first connection made. The dials still under
// way are then called off, and a connection one of them makes all the same is closed; first
// returns only once every dial has ended. A silent address thus neither hides a good one placed
// after it nor adds its wait to theirs. When no connection is made, the error is that of the last
// address.
func (p *Prober) first(ctx context.Context, addrs []netip.Addr, port int) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type dialed struct {
		i    int
		conn net.Conn
		err  error
	}
	done := make(chan dialed, len(addrs))
	for i, a := range addrs {
		go func() {
			ap := netip.AddrPortFrom(a, uint16(port))
			conn, err := p.dial(ctx, ap)
			if err != nil && !errors.Is(err, ErrDestination) {
				err = fmt.Errorf("cannot connect to %s: %w", ap, err)
			}
			done <- dialed{i, conn, err}
		}()
	}
	errs := make([]error, len(addrs))
	var won net.Conn
	for range addrs {
		d := <-done
		switch {
		case d.err != nil:
			errs[d.i] = d.err
		case won == nil:
			won = d.conn
			cancel()
		default:
			d.conn.Close()
		}
	}
	if won == nil {
		return nil, errs[len(errs)-1]
	}
	return won, nil
}

// read reaches TLS on conn, which it closes, and returns the leaf. Only the first connection is
// read: a server that answered badly is not tried at another address.
func (p *Prober) read(ctx context.Context, conn net.Conn, proto Proto) (*x509.Certificate, error) {
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	r := bufio.NewReaderSize(conn, maxLine)
	if err := starttls(r, conn, proto, p.ServerName); err != nil {
		return nil, fmt.Errorf("%s: %w", proto, err)
	}
	if r.Buffered() > 0 {
		return nil, fmt.Errorf("%s: the server spoke before TLS", proto)
	}
	// The probe reads what is served and compares its fingerprint; it trusts nothing.
	tc := tls.Client(conn, &tls.Config{ServerName: p.ServerName, InsecureSkipVerify: true})
	if err := tc.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("TLS: %w", err)
	}
	certs := tc.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return nil, errors.New("TLS: no certificate")
	}
	return certs[0], nil
}

// starttls speaks the protocol up to the point where TLS begins.
func starttls(r *bufio.Reader, w io.Writer, proto Proto, name string) error {
	switch proto {
	case Direct:
		return nil
	case SMTP:
		if _, err := smtpReply(r, "220"); err != nil {
			return err
		}
		if _, err := io.WriteString(w, "EHLO "+name+"\r\n"); err != nil {
			return err
		}
		lines, err := smtpReply(r, "250")
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.EqualFold(strings.TrimSpace(l[4:]), "STARTTLS") }) {
			return errors.New("STARTTLS is not offered")
		}
		if _, err := io.WriteString(w, "STARTTLS\r\n"); err != nil {
			return err
		}
		_, err = smtpReply(r, "220")
		return err
	case IMAP:
		l, err := line(r)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(l, "* OK") {
			return fmt.Errorf("unexpected greeting %s", quote(l))
		}
		if _, err := io.WriteString(w, "a1 STARTTLS\r\n"); err != nil {
			return err
		}
		for range maxLines {
			l, err := line(r)
			if err != nil {
				return err
			}
			if strings.HasPrefix(l, "* ") {
				continue
			}
			if strings.HasPrefix(l, "a1 OK") {
				return nil
			}
			return fmt.Errorf("STARTTLS refused %s", quote(l))
		}
		return errors.New("too many lines before the response")
	case POP3:
		l, err := line(r)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(l, "+OK") {
			return fmt.Errorf("unexpected greeting %s", quote(l))
		}
		if _, err := io.WriteString(w, "STLS\r\n"); err != nil {
			return err
		}
		if l, err = line(r); err != nil {
			return err
		}
		if !strings.HasPrefix(l, "+OK") {
			return fmt.Errorf("STLS refused %s", quote(l))
		}
		return nil
	case LDAP:
		return ldapStartTLS(r, w)
	}
	return fmt.Errorf("unknown protocol %q", proto)
}

// line reads one line of at most maxLine bytes, without its end.
func line(r *bufio.Reader) (string, error) {
	b, err := r.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", errors.New("line too long")
	}
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

// smtpReply reads a reply of SMTP, one line or several, and checks its code.
func smtpReply(r *bufio.Reader, code string) ([]string, error) {
	var lines []string
	for range maxLines {
		l, err := line(r)
		if err != nil {
			return nil, err
		}
		if len(l) < 4 || l[:3] != code || (l[3] != ' ' && l[3] != '-') {
			return nil, fmt.Errorf("unexpected response %s, %s expected", quote(l), code)
		}
		lines = append(lines, l)
		if l[3] == ' ' {
			return lines, nil
		}
	}
	return nil, errors.New("response of too many lines")
}

// startTLSRequest: an LDAPMessage, messageID 1, holding an ExtendedRequest whose requestName is
// the OID of StartTLS (RFC 4511, § 4.14.1).
var startTLSRequest = func() []byte {
	oid := "1.3.6.1.4.1.1466.20037"
	ext := append([]byte{0x80, byte(len(oid))}, oid...)
	body := append([]byte{0x02, 0x01, 0x01, 0x77, byte(len(ext))}, ext...)
	return append([]byte{0x30, byte(len(body))}, body...)
}()

// ldapStartTLS sends StartTLS and reads the ExtendedResponse: its resultCode must be success.
func ldapStartTLS(r *bufio.Reader, w io.Writer) error {
	if _, err := w.Write(startTLSRequest); err != nil {
		return err
	}
	msg, err := berElement(r, 0x30, maxLDAP)
	if err != nil {
		return err
	}
	br := bufio.NewReader(strings.NewReader(string(msg)))
	id, err := berElement(br, 0x02, 4)
	if err != nil {
		return err
	}
	if len(id) != 1 || id[0] != 1 {
		return errors.New("response to another message")
	}
	resp, err := berElement(br, 0x78, maxLDAP)
	if err != nil {
		return err
	}
	code, err := berElement(bufio.NewReader(strings.NewReader(string(resp))), 0x0a, 4)
	if err != nil {
		return err
	}
	if len(code) != 1 || code[0] != 0 {
		n := 0
		for _, b := range code {
			n = n<<8 | int(b)
		}
		return fmt.Errorf("StartTLS refused, code %d", n)
	}
	return nil
}

// berElement reads one BER element of the given tag, of at most max bytes, and returns its
// content. Only the definite lengths LDAP uses are read.
func berElement(r *bufio.Reader, tag byte, max int) ([]byte, error) {
	t, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	if t != tag {
		return nil, fmt.Errorf("element 0x%02x, 0x%02x expected", t, tag)
	}
	l, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	n := int(l)
	if l&0x80 != 0 {
		k := int(l & 0x7f)
		if k == 0 || k > 2 {
			return nil, errors.New("unreadable length")
		}
		n = 0
		for range k {
			b, err := r.ReadByte()
			if err != nil {
				return nil, err
			}
			n = n<<8 | int(b)
		}
	}
	if n > max {
		return nil, fmt.Errorf("element of %d bytes, at most %d", n, max)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	return b, nil
}

// quote shows what a server said, short and printable.
func quote(s string) string {
	if len(s) > 80 {
		s = s[:80]
	}
	return strconv.QuoteToGraphic(s)
}

// LocalAddrs: the addresses of the machine's interfaces where LDAP may be reached, the loopback
// first, without the link-local and multicast ones.
func LocalAddrs() ([]netip.Addr, error) {
	ifaddrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, ia := range ifaddrs {
		pfx, err := netip.ParsePrefix(ia.String())
		if err != nil {
			continue
		}
		a := pfx.Addr().Unmap()
		if !a.IsValid() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || slices.Contains(out, a) {
			continue
		}
		out = append(out, a)
	}
	slices.SortStableFunc(out, func(x, y netip.Addr) int {
		switch {
		case x.IsLoopback() && !y.IsLoopback():
			return -1
		case !x.IsLoopback() && y.IsLoopback():
			return 1
		}
		return x.Compare(y)
	})
	return out, nil
}

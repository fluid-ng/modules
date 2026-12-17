// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"os/user"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

const (
	defaultZmprov     = "/opt/zimbra/bin/zmprov"
	defaultZimbraUser = "zimbra"
	// lookupTime bounds one zmprov: a Java program that starts, reads the directory, and stops.
	lookupTime = 2 * time.Minute
	maxLookup  = 64 << 10
)

// coreAccount is an account of the core as zmprov reads it: its identifier, which a rename keeps, and
// its name, the address GetInfo gives and the grants write.
type coreAccount struct{ id, name string }

// lookup reads an account in the core by one of its addresses (its name or an alias) or by its
// identifier, with "zmprov -l ga <key> zimbraId", run as the Zimbra user: through su when the command
// runs as another user. The key reaches zmprov as an argument, never in a shell's text. The
// administrator's command runs it, never the server: the service's unit cannot run it, and the administration socket reads
// its accounts through the administration port instead (adminsock.go). An account it cannot read is an error: no
// command falls back to the address it was given.
func (cfg *config) lookup(ctx context.Context, key string) (coreAccount, error) {
	if err := lookupKey(key); err != nil {
		return coreAccount{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, lookupTime)
	defer cancel()
	name, args := lookupCommand(cfg, key, currentUser())
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errOut limited
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, &out, &errOut
	if err := cmd.Run(); err != nil {
		why := firstLine(errOut.String())
		if why == "" {
			why = err.Error()
		}
		return coreAccount{}, i18n.Errorf("zmprov does not read the account %s: %s", key, why)
	}
	a, err := parseAccount(out.String())
	if err != nil {
		return coreAccount{}, i18n.Errorf("zmprov does not read the account %s: %w", key, err)
	}
	if !strings.Contains(key, "@") && a.id != key {
		return coreAccount{}, i18n.Errorf("zmprov does not read the account %s: it gives the account %s", key, a.id)
	}
	return a, nil
}

// lookupKey refuses a key zmprov would read as an option, or that is not one word.
func lookupKey(key string) error {
	if key == "" || len(key) > 320 || strings.HasPrefix(key, "-") || !utf8.ValidString(key) ||
		strings.ContainsFunc(key, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }) {
		return i18n.Errorf("account %q: neither an address nor an identifier", key)
	}
	return nil
}

// lookupCommand is the program and the arguments that read the account: zmprov itself when the
// command runs as the Zimbra user, otherwise su to that user, which runs zmprov with the same
// arguments, as positional parameters of its shell. su reads its options with getopt_long, which
// takes an option wherever it stands, after the user's name too: -l, zmprov's, would be su's. "--"
// ends su's options, and what follows goes to the shell as it is.
func lookupCommand(cfg *config, key, current string) (string, []string) {
	args := []string{"-l", "ga", key, "zimbraId"}
	if current == cfg.ZimbraUser {
		return cfg.Zmprov, args
	}
	return "su", append([]string{"-", cfg.ZimbraUser, "-c", `exec "$0" "$@"`, "--", cfg.Zmprov}, args...)
}

func currentUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

// parseAccount reads what zmprov ga prints: "# name <name>", then "zimbraId: <identifier>". Each
// must be there once.
func parseAccount(out string) (coreAccount, error) {
	var names, ids []string
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if v, ok := strings.CutPrefix(line, "# name "); ok {
			names = append(names, strings.TrimSpace(v))
		}
		if v, ok := strings.CutPrefix(line, "zimbraId: "); ok {
			ids = append(ids, strings.TrimSpace(v))
		}
	}
	if len(names) != 1 || len(ids) != 1 {
		return coreAccount{}, i18n.New("its answer does not have one name and one identifier")
	}
	name, err := grant.NormalizeAddress(names[0])
	if err != nil {
		return coreAccount{}, i18n.Errorf("unreadable name %q", names[0])
	}
	if lookupKey(ids[0]) != nil || len(ids[0]) > 128 {
		return coreAccount{}, i18n.Errorf("unreadable identifier %q", ids[0])
	}
	return coreAccount{id: ids[0], name: name}, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// limited keeps the first maxLookup bytes written to it, and takes the rest without keeping it. The
// buffer is a field, not embedded: an embedded bytes.Buffer would lend its ReadFrom, which io.Copy
// (exec's copy of the output) calls instead of Write.
type limited struct{ b bytes.Buffer }

func (l *limited) Write(p []byte) (int, error) {
	if room := maxLookup - l.b.Len(); room > 0 {
		l.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (l *limited) String() string { return l.b.String() }

var _ io.Writer = (*limited)(nil)

// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The DKIM key of a domain (docs/admin/courrier-recu.md), made by zmdkimkeyutil. The gesture:
//   - takes a DNS name in lower case, and nothing else;
//   - draws the selector, so that it knows the names of the files of the key, and leaves none whatever the
//     end; those of a gesture killed go at the next one;
//   - answers what the directory holds, read by zmprov: the public record alone;
//   - empties the cache of the domains, so that the page shows the key at once.

const (
	dkimTool = "zmdkimkeyutil"
	// zimbraTmp: where the tool has the two files of a key written.
	zimbraTmp = "/opt/zimbra/data/tmp"
	// DKIMReadBound: once the tool has ended, how long the reading of the directory and the emptying of the
	// cache may take, each, even past the bound of the gesture.
	DKIMReadBound = 30 * time.Second
	// selectorPrefix begins the selectors the gesture draws, and tells its files from any other.
	selectorPrefix = "fluid-"
)

// dkimFile: a file the tool made for a selector of the gesture.
var dkimFile = regexp.MustCompile(`^` + selectorPrefix + `[0-9a-f]{16}\.(private|txt)$`)

// DKIM is the public side of a domain's key, as the directory holds it.
type DKIM struct {
	Selector string `json:"selector"`
	// Record is the TXT record to publish, in the form of a zone file.
	Record string `json:"record"`
	// Created: this gesture made the key; otherwise the domain had one, which is left as it was.
	Created bool `json:"created"`
}

func (g *Gestures) tmp() string {
	if g.Tmp != "" {
		return g.Tmp
	}
	return zimbraTmp
}

func (g *Gestures) libexec() string {
	if g.Libexec != "" {
		return g.Libexec
	}
	return "/opt/zimbra/libexec"
}

// dkim is the gesture dkim. What it answers is what the directory holds at the end, not what the tool said:
// a tool stopped at the bound may have written the key.
func (g *Gestures) dkim(ctx context.Context, req Request) Response {
	domain := req.Domain
	if len(domain) > 253 || !dnsName.MatchString(domain) {
		return failure(&Refusal{Message: fmt.Sprintf("\"%.80s\" is not a lowercase DNS name.", domain)})
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return failure(err)
	}
	selector := selectorPrefix + hex.EncodeToString(b[:])
	if err := g.sweepDKIM(); err != nil {
		return failure(err)
	}
	// Once run has returned, all it started is gone: nothing writes a file any more.
	s := g.runAt(ctx, maxOutput, filepath.Join(g.libexec(), dkimTool), "-a", "-d", domain, "-s", selector)
	swept := g.sweepDKIM()
	resp := Response{Steps: []Step{s}}

	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), DKIMReadBound)
	defer cancel()
	read, raw, over := g.runCapture(rctx, maxOutput, "zmprov", "-l", "gd", domain, "DKIMSelector", "DKIMPublicKey")
	resp.Steps = append(resp.Steps, read)
	if !read.ok() || over {
		if s.ok() {
			resp.Error = "The key is made, but it could not be read back: read the domain again."
		} else {
			resp.Error = "It is not known whether the key was made: read the domain again before asking for another."
		}
		return resp
	}
	found := readDKIM(string(raw))
	if found == nil {
		resp.Error = fmt.Sprintf("The key was not made (\"%s\", code %d).", dkimTool, s.Code)
		return resp
	}
	found.Created = found.Selector == selector
	// The cache of every server: a failure leaves the page late by the life of the cache, never wrong here.
	fctx, stop := context.WithTimeout(context.WithoutCancel(ctx), DKIMReadBound)
	defer stop()
	resp.Steps = append(resp.Steps, g.run(fctx, maxOutput, "zmprov", "fc", "-a", "domain", domain))
	resp.DKIM = found
	if swept != nil {
		resp.Error = swept.Error()
		return resp
	}
	resp.OK = true
	return resp
}

// sweepDKIM removes the files of the gesture's selectors, whichever gesture they come from.
func (g *Gestures) sweepDKIM() error {
	entries, err := os.ReadDir(g.tmp())
	if err != nil {
		return fmt.Errorf("Zimbra's temporary directory cannot be read: %w", err)
	}
	for _, e := range entries {
		if !dkimFile.MatchString(e.Name()) {
			continue
		}
		p := filepath.Join(g.tmp(), e.Name())
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("A file of a DKIM key could not be removed, remove it by hand: %s.", p)
		}
	}
	return nil
}

// readDKIM reads what "zmprov gd" gives of the two attributes; the record runs over several lines. nil when
// the domain has no key.
func readDKIM(out string) *DKIM {
	var d DKIM
	var record []string
	in := ""
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, "DKIMSelector: "); ok {
			d.Selector, in = strings.TrimSpace(v), ""
			continue
		}
		if v, ok := strings.CutPrefix(line, "DKIMPublicKey: "); ok {
			in, record = "record", append(record, v)
			continue
		}
		if in != "" && line != "" {
			record = append(record, line)
		}
	}
	d.Record = strings.Join(record, "\n")
	if d.Selector == "" || d.Record == "" || strings.Contains(d.Record, "PRIVATE") {
		return nil
	}
	return &d
}

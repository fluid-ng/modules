// SPDX-License-Identifier: AGPL-3.0-or-later

package mailcheck

import (
	"encoding/base64"
	"errors"
	"strings"
)

// Record is a TXT record to publish: its name, relative to nothing, and its value in one piece.
type Record struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

var errZoneText = errors.New("the DKIM record of the directory cannot be read")

// ParseZone reads the record Zimbra keeps for a domain (DKIMPublicKey), in the form of a zone file, as
// opendkim-genkey writes it:
//
//	sel._domainkey	IN	TXT	( "v=DKIM1; k=rsa; "
//		  "p=MIIB..." )  ; ----- DKIM key sel for example.org
//
// The value is that of the strings put end to end. The name is the selector's, for domain.
func ParseZone(text, selector, domain string) (Record, error) {
	var value strings.Builder
	quoted, found := false, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quoted && c == '\\' && i+1 < len(text):
			i++
			value.WriteByte(text[i])
		case c == '"':
			quoted, found = !quoted, true
		case quoted:
			value.WriteByte(c)
		case c == ';': // a comment runs to the end of its line
			for i+1 < len(text) && text[i+1] != '\n' {
				i++
			}
		}
	}
	r := Record{Name: selector + "._domainkey." + domain, Value: value.String()}
	if !found || quoted || !Selector(selector) || !Name(domain) {
		return Record{}, errZoneText
	}
	if _, err := Key(r.Value); err != nil {
		return Record{}, errZoneText
	}
	return r, nil
}

var (
	errKey = errors.New("not a DKIM key")
	// ErrRevoked: the record says that the key is withdrawn, by an empty p=.
	ErrRevoked = errors.New("a revoked DKIM key")
)

// Key is the public key of a DKIM record (RFC 6376, § 3.6.1): the bytes of p=, for RSA and mail.
func Key(text string) ([]byte, error) {
	tags, first, err := Tags(text)
	if err != nil {
		return nil, errKey
	}
	if v, ok := tags["v"]; ok && (v != "DKIM1" || first != "v") {
		return nil, errKey
	}
	if k, ok := tags["k"]; ok && k != "rsa" {
		return nil, errKey
	}
	if s, ok := tags["s"]; ok && !listed(s, "*", "email") {
		return nil, errKey
	}
	if h, ok := tags["h"]; ok && !listed(h, "sha256") {
		return nil, errKey
	}
	p, ok := tags["p"]
	if !ok {
		return nil, errKey
	}
	p = strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \t\r\n", r) {
			return -1
		}
		return r
	}, p)
	if p == "" {
		return nil, ErrRevoked
	}
	key, err := base64.StdEncoding.DecodeString(p)
	if err != nil {
		return nil, errKey
	}
	return key, nil
}

func listed(list string, want ...string) bool {
	for _, x := range strings.Split(list, ":") {
		for _, w := range want {
			if strings.TrimSpace(x) == w {
				return true
			}
		}
	}
	return false
}

// Tags reads tag=value pairs (RFC 6376, § 3.2), which DMARC takes too. first is the first tag.
func Tags(text string) (tags map[string]string, first string, err error) {
	tags = map[string]string{}
	for _, pair := range strings.Split(text, ";") {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		tag, value, ok := strings.Cut(pair, "=")
		tag = strings.TrimSpace(tag)
		if _, twice := tags[tag]; !ok || tag == "" || twice {
			return nil, "", errors.New("unreadable list of tags")
		}
		if first == "" {
			first = tag
		}
		tags[tag] = strings.TrimSpace(value)
	}
	return tags, first, nil
}

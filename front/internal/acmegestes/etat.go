// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"crypto/x509"
	"time"
)

// State is what the gesture state reads: Zimbra's commercial set, the certificate deployed, and
// the previous sets of the store. The agent shows it before the second confirmation (§ 4.2).
type State struct {
	// Commercial: the certificate of commercial.crt, when there is one.
	Commercial *CommercialInfo `json:"commercial,omitempty"`
	// Deployed: the certificate the proxy's copy holds, when it can be read.
	Deployed *CertInfo `json:"deployed,omitempty" former:"deploye"`
	// Previous: the previous sets, the most recent first.
	Previous []CertInfo `json:"previous,omitempty" former:"precedents"`
}

// CertInfo describes a certificate, without anything of its key.
type CertInfo struct {
	Fingerprint string    `json:"fingerprint" former:"empreinte"`
	Names       []string  `json:"names,omitempty" former:"noms"`
	OtherNames  int       `json:"other_names,omitempty" former:"autres_noms"`
	Issuer      string    `json:"issuer" former:"emetteur"`
	NotBefore   time.Time `json:"not_before" former:"debut"`
	NotAfter    time.Time `json:"not_after" former:"fin"`
}

// CommercialInfo is Zimbra's commercial set, and what can be done with it.
type CommercialInfo struct {
	CertInfo
	// KeyMatches: commercial.key goes with commercial.crt. When not, a commercial request waits for
	// an authority, and a deployment loses it.
	KeyMatches bool `json:"key_matches" former:"cle_va"`
	// InService: its certificate is the one deployed.
	InService bool `json:"in_service" former:"en_service"`
	// Copyable: a deployment copies it as a previous set, and goes back to it on a failure.
	Copyable bool `json:"copyable" former:"copiable"`
	// Reason: why it cannot be copied.
	Reason string `json:"reason,omitempty" former:"raison"`
}

// infoOf describes a certificate; MaxNames names at most are listed, and the others counted.
func infoOf(c *x509.Certificate) CertInfo {
	names := c.DNSNames
	other := 0
	if len(names) > MaxNames {
		names, other = names[:MaxNames], len(names)-MaxNames
	}
	return CertInfo{
		Fingerprint: Fingerprint(c),
		Names:       names,
		OtherNames:  other,
		Issuer:      clip(c.Issuer.String(), 256),
		NotBefore:   c.NotBefore.UTC(),
		NotAfter:    c.NotAfter.UTC(),
	}
}

// clip cuts a text to max bytes, at a character, and makes it printable.
func clip(s string, max int) string {
	return cleanOutput([]byte(s), max)
}

// state is the gesture state: it reads, and changes nothing.
func (g *Gestures) state(now time.Time) Response {
	cur := g.current(now)
	defer cur.set.clear()
	st := &State{}
	if cur.leaf != nil {
		st.Commercial = &CommercialInfo{
			CertInfo:   infoOf(cur.leaf),
			KeyMatches: cur.keyMatches,
			InService:  cur.inService,
			Copyable:   cur.set != nil,
			Reason:     cur.reason,
		}
	}
	if cur.deployed != nil {
		d := infoOf(cur.deployed)
		st.Deployed = &d
	}
	list, err := g.Store.listPrevious()
	if err != nil {
		return failure(err)
	}
	for _, p := range list {
		// The certificate deployed is not a previous one, though the store holds it after revenir,
		// or after a deployment that went back to it.
		if p.leaf != nil && (cur.deployed == nil || p.fp != Fingerprint(cur.deployed)) {
			st.Previous = append(st.Previous, infoOf(p.leaf))
		}
	}
	return Response{OK: true, State: st}
}

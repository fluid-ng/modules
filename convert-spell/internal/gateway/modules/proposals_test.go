// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// digestOfContent is a proposal's digest as the webmail may compute it again: the SHA-256 of its
// JSON, the names in order, a message only for a reply.
func digestOfContent(kind, message, text string) string {
	m := map[string]string{"kind": kind, "text": text}
	if message != "" {
		m["message"] = message
	}
	b, _ := json.Marshal(m)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// mandateOf is a mandate of a ticket, as Issue makes it.
func mandateOf(account, module, ticket string, expires time.Time) Mandate {
	return Mandate{Module: module, Account: account, Expires: expires, ticket: digestOf(ticket)}
}

// The memory alone: made, listed in order, peeked, taken once by its account and its digest,
// dropped by module, forgotten at its end; the bounds of a ticket, of an account, of the bytes.
func TestProposalsMemory(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	p := NewProposals(func() time.Time { return now })
	m := mandateOf("a1", "mod-a", "t1", now.Add(2*time.Minute))
	reply, err := p.Make(m, ProposalReply, "M1", "Oui.")
	if err != nil || reply.Digest != digestOfContent("reply", "M1", "Oui.") || len(reply.ID) != 43 ||
		!reply.Expires.Equal(now.Add(proposalLife)) || reply.Module != "mod-a" {
		t.Fatalf("%+v %v", reply, err)
	}
	now = now.Add(time.Second)
	insert, _ := p.Make(m, ProposalInsertText, "", "Texte.")
	if insert.Digest != digestOfContent("insert_text", "", "Texte.") {
		t.Fatalf("%+v", insert)
	}
	now = now.Add(time.Second)
	other, _ := p.Make(mandateOf("a1", "mod-b", "t2", now.Add(time.Minute)), ProposalInsertText, "", "B.")
	if list := p.List("a1"); len(list) != 3 || list[0].ID != reply.ID || list[1].ID != insert.ID {
		t.Fatalf("the list: %+v", list)
	}
	if list := p.List("a2"); list == nil || len(list) != 0 {
		t.Fatalf("another account's: %+v", list)
	}
	if _, err := p.Peek("a2", reply.ID); !errors.Is(err, ErrNoProposal) {
		t.Fatalf("peeked by another account: %v", err)
	}
	if _, err := p.Take("a1", reply.ID, insert.Digest); !errors.Is(err, ErrProposalDigest) {
		t.Fatalf("another digest: %v", err)
	}
	if _, err := p.Take("a2", reply.ID, reply.Digest); !errors.Is(err, ErrNoProposal) {
		t.Fatalf("by another account: %v", err)
	}
	if got, err := p.Take("a1", reply.ID, reply.Digest); err != nil || got.Text != "Oui." || got.Message != "M1" {
		t.Fatalf("the take: %+v %v", got, err)
	}
	if _, err := p.Take("a1", reply.ID, reply.Digest); !errors.Is(err, ErrNoProposal) {
		t.Fatalf("taken again: %v", err)
	}
	if n := p.Drop("a1", "mod-b"); n != 1 {
		t.Fatalf("dropped %d", n)
	}
	if _, err := p.Peek("a1", other.ID); !errors.Is(err, ErrNoProposal) {
		t.Fatalf("a dropped proposal: %v", err)
	}
	// The ticket made three, taken and dropped ones included.
	if _, err := p.Make(m, ProposalInsertText, "", "Trois."); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Make(m, ProposalInsertText, "", "Quatre."); !errors.Is(err, ErrTicketSpent) {
		t.Fatalf("a fourth: %v", err)
	}
	// Past the ticket's end, its count is forgotten; past an hour, the proposals.
	now = now.Add(2 * time.Minute)
	if _, err := p.Make(m, ProposalInsertText, "", "Encore."); err != nil {
		t.Fatalf("a count forgotten: %v", err)
	}
	now = now.Add(proposalLife)
	if list := p.List("a1"); len(list) != 0 || p.bytes != 0 || len(p.byTicket) != 0 {
		t.Fatalf("an hour later: %d, %d bytes, %d counts", len(list), p.bytes, len(p.byTicket))
	}
}

func TestProposalsByAccount(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	p := NewProposals(func() time.Time { return now })
	for i := range proposalsByAccount {
		m := mandateOf("a1", "mod", fmt.Sprint("t", i), now.Add(time.Minute))
		if _, err := p.Make(m, ProposalInsertText, "", "Oui."); err != nil {
			t.Fatal(err)
		}
	}
	m := mandateOf("a1", "mod", "t-x", now.Add(time.Minute))
	if _, err := p.Make(m, ProposalInsertText, "", "Oui."); !errors.Is(err, ErrProposalsFull) {
		t.Fatalf("a 21st: %v", err)
	}
	m = mandateOf("a2", "mod", "t-y", now.Add(time.Minute))
	if _, err := p.Make(m, ProposalInsertText, "", "Oui."); err != nil {
		t.Fatalf("witness, another account: %v", err)
	}
	if n := p.Drop("a1", ""); n != proposalsByAccount {
		t.Fatalf("dropped %d", n)
	}
}

// The texts held, every account's, are bounded.
func TestProposalsBytes(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	p := NewProposals(func() time.Time { return now })
	text := strings.Repeat("é", proposalText/2) // 10 000 octets
	fit := proposalsBytes / len(text)
	for i := range fit {
		m := mandateOf(fmt.Sprint("a", i/proposalsByAccount), "mod", fmt.Sprint("t", i), now.Add(time.Minute))
		if _, err := p.Make(m, ProposalInsertText, "", text); err != nil {
			t.Fatalf("proposal %d: %v", i+1, err)
		}
	}
	m := mandateOf("dernier", "mod", "t-x", now.Add(time.Minute))
	if _, err := p.Make(m, ProposalInsertText, "", text); !errors.Is(err, ErrProposalsFull) {
		t.Fatalf("past the bytes: %v", err)
	}
	if _, err := p.Make(m, ProposalInsertText, "", "x"); err != nil {
		t.Fatalf("witness, a short one fits: %v", err)
	}
}

// The list keeps the order the proposals were made in: made at the same instant, its identifiers,
// drawn at random, do not reorder it; made after the clock was set back, the last stays last.
func TestProposalsOrder(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	p := NewProposals(func() time.Time { return now })
	var made []string
	for i := range proposalsByAccount {
		if i == proposalsByAccount-1 {
			now = now.Add(-time.Minute)
		}
		m := mandateOf("a1", "mod", fmt.Sprint("t", i), now.Add(time.Minute))
		got, err := p.Make(m, ProposalInsertText, "", fmt.Sprint("Texte ", i, "."))
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, got.ID)
	}
	list := p.List("a1")
	if len(list) != len(made) {
		t.Fatalf("%d listed, %d made", len(list), len(made))
	}
	for i, pr := range list {
		if pr.ID != made[i] {
			t.Fatalf("listed %d: %s, %s made there", i, pr.ID, made[i])
		}
	}
}

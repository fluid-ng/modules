// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// contractSum is the sum of contrat/admin-v1.yaml, the core's rendering of its contract at the head it was copied from.
// Changing the file means changing this line, and reading what the test then says is missing.
const contractSum = "08f6c1b42ed6a06e8770f56a3e30d0be070fff93ba8a85af012f1f8445206075"

// op is an operation of the contract.
type op struct {
	ID, Method, Path string
	Codes            []string // the codes of the "Refused (…)" answers, with their status: "403:reauth"
	Params           map[string]string
	Body             string // the schema of its request's body; "" for a gesture with none
}

// schema is what the fake needs of a schema of a body: its names, and those it requires.
type schema struct {
	Props    []string
	Required []string
}

var (
	pathLine   = regexp.MustCompile(`^  (/admin/v1[^ ]*):$`)
	methodLine = regexp.MustCompile(`^    (get|post|put|patch|delete):$`)
	idLine     = regexp.MustCompile(`^      operationId: (\S+)$`)
	statusLine = regexp.MustCompile(`^        "(\d{3})":$`)
	refusedRe  = regexp.MustCompile(`^          description: Refused \((.*)\)$`)
	paramName  = regexp.MustCompile(`^        - name: (\S+)$`)
	paramDesc  = regexp.MustCompile(`^          description: "?(.*?)"?$`)
	bodyRef    = regexp.MustCompile(`^              \$ref: "#/components/schemas/(\w+)"$`)
	schemaName = regexp.MustCompile(`^    (\w+):$`)
	reqItem    = regexp.MustCompile(`^        - (\w+)$`)
	propName   = regexp.MustCompile(`^        (\w+):$`)
)

// readContract reads the operations of the YAML of the contract. The file is the core's rendering of its catalogue, of
// a regular layout: a line reader is enough, and the floors of the tests below fail if a line stops matching.
func readContract(t *testing.T) []op {
	t.Helper()
	data, err := os.ReadFile("contrat/admin-v1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != contractSum {
		t.Fatalf("contrat/admin-v1.yaml has sum %s; contractSum says %s: change it with the file, and read what the tests say", got, contractSum)
	}
	var ops []op
	var path, status, param string
	inPaths := false
	for _, line := range strings.Split(string(data), "\n") {
		switch {
		case line == "paths:":
			inPaths = true
		case line == "components:":
			inPaths = false
		}
		if !inPaths {
			continue
		}
		if m := pathLine.FindStringSubmatch(line); m != nil {
			path = m[1]
		} else if m := methodLine.FindStringSubmatch(line); m != nil {
			ops = append(ops, op{Method: strings.ToUpper(m[1]), Path: path, Params: map[string]string{}})
		} else if m := idLine.FindStringSubmatch(line); m != nil {
			ops[len(ops)-1].ID = m[1]
		} else if m := statusLine.FindStringSubmatch(line); m != nil {
			status = m[1]
		} else if m := refusedRe.FindStringSubmatch(line); m != nil && len(ops) > 0 {
			for _, c := range strings.Split(m[1], ",") {
				ops[len(ops)-1].Codes = append(ops[len(ops)-1].Codes, status+":"+strings.TrimSpace(c))
			}
		} else if m := paramName.FindStringSubmatch(line); m != nil {
			param = m[1]
		} else if m := paramDesc.FindStringSubmatch(line); m != nil && param != "" && len(ops) > 0 {
			ops[len(ops)-1].Params[param] = m[1]
			param = ""
		} else if strings.HasPrefix(line, "        - $ref") || strings.HasPrefix(line, "      responses:") {
			param = ""
		} else if m := bodyRef.FindStringSubmatch(line); m != nil && len(ops) > 0 && ops[len(ops)-1].Body == "" && status == "" {
			ops[len(ops)-1].Body = m[1]
		}
		if strings.HasPrefix(line, "    ") && methodLine.MatchString(line) {
			status = ""
		}
	}
	return ops
}

// The floors: what the contract holds today. Under them the reading above has lost lines, and a test that finds
// nothing wrong would be empty. They go up with the contract: 1.1 added the lists and the quota (11 gestures, two
// codes); 1.2 the delegates and who the caller is (4 gestures, the code forbidden); 1.3 the retention of the backups and
// the age of the cold tier (2 gestures, the code not_tiered); 1.4 the keys, the targets, the start and the move of the
// backup, by the agent of the settings (5 gestures, 12 codes).
const (
	floorOps   = 45
	floorCodes = 36
)

func TestTheContractIsReadWhole(t *testing.T) {
	ops := readContract(t)
	if len(ops) < floorOps {
		t.Fatalf("%d operations read, the contract holds at least %d", len(ops), floorOps)
	}
	codes := map[string]bool{}
	for _, o := range ops {
		if o.ID == "" || o.Path == "" {
			t.Errorf("operation without id or path: %+v", o)
		}
		for _, c := range o.Codes {
			codes[c[strings.Index(c, ":")+1:]] = true
		}
	}
	if len(codes) < floorCodes {
		t.Errorf("%d codes of refusal read, the contract holds at least %d: %v", len(codes), floorCodes, codes)
	}
	// The bounds the console keeps to are written in prose: a sentence that changes must fail here.
	byID := map[string]op{}
	for _, o := range ops {
		byID[o.ID] = o
	}
	for _, c := range []struct{ op, param, want string }{
		{"domains", "limit", "how many lines at most: 100 unless said, 500 at most"},
		{"accounts", "limit", "how many lines at most: 100 unless said, 500 at most"},
		{"journal", "limit", "how many lines at most: 100 unless said, 500 at most"},
		{"search", "limit", "how many lines at most: 50 unless said, 50 at most"},
		{"lists", "limit", "how many lines at most: 100 unless said, 500 at most"},
		{"list-members", "limit", "how many lines at most: 100 unless said, 500 at most"},
	} {
		if got := byID[c.op].Params[c.param]; got != c.want {
			t.Errorf("%s %s: %q is not %q", c.op, c.param, got, c.want)
		}
	}
	// The bodies: twenty gestures have one in 1.4 (fifteen in 1.3, thirteen in 1.2, twelve in 1.1, seven in 1.0), and their schemas have names.
	bodies, sc := 0, readSchemas(t)
	for _, o := range ops {
		if o.Body != "" {
			bodies++
			if len(sc[o.Body].Props) == 0 {
				t.Errorf("%s: its body %s has no names read", o.ID, o.Body)
			}
		}
	}
	if bodies < 20 {
		t.Errorf("%d gestures with a body read, the contract holds at least 20", bodies)
	}
}

// Every code the contract says is one the console says to the administrator, in a sentence of its catalogue.
func TestEveryRefusalOfTheContractHasItsSentence(t *testing.T) {
	seen := map[string]bool{}
	for _, o := range readContract(t) {
		for _, c := range o.Codes {
			code := c[strings.Index(c, ":")+1:]
			if !seen[code] && RefusalText(code) == "" {
				t.Errorf("code %q (%s %s) has no sentence: add it to refusalText and to the catalogue", code, o.Method, o.Path)
			}
			seen[code] = true
		}
	}
}

// The codes with a sentence that the contract no longer says are noticed too: a sentence nobody can reach is noise.
func TestNoSentenceOfRefusalIsOrphan(t *testing.T) {
	said := map[string]bool{}
	for _, o := range readContract(t) {
		for _, c := range o.Codes {
			said[c[strings.Index(c, ":")+1:]] = true
		}
	}
	// What the core's socket of the console says, not zcsng-admin (README, « La prise de la console »).
	core := []string{"invalid", "disabled", "blocked", "unavailable", "code", "step", "enrol", "not-enrolling", "server", "request", "not-found"}
	for code := range refusalText {
		if !said[code] && !slices.Contains(core, code) {
			t.Errorf("sentence for %q, which no answer of the contract says", code)
		}
	}
}

// readSchemas reads the schemas of the contract: for each, its names and the names it requires.
func readSchemas(t *testing.T) map[string]schema {
	t.Helper()
	data, err := os.ReadFile("contrat/admin-v1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]schema{}
	in, cur, mode := false, "", ""
	for _, line := range strings.Split(string(data), "\n") {
		if line == "  schemas:" {
			in = true
			continue
		}
		if !in {
			continue
		}
		if m := schemaName.FindStringSubmatch(line); m != nil {
			cur, mode = m[1], ""
			out[cur] = schema{}
			continue
		}
		switch line {
		case "      required:":
			mode = "required"
			continue
		case "      properties:":
			mode = "props"
			continue
		}
		sc := out[cur]
		if strings.HasPrefix(line, "      ") && !strings.HasPrefix(line, "        ") {
			mode = ""
		}
		if m := reqItem.FindStringSubmatch(line); m != nil && mode == "required" {
			sc.Required = append(sc.Required, m[1])
		} else if m := propName.FindStringSubmatch(line); m != nil && mode == "props" {
			sc.Props = append(sc.Props, m[1])
		}
		out[cur] = sc
	}
	return out
}

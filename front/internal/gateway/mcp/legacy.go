// SPDX-License-Identifier: AGPL-3.0-or-later

package mcp

import (
	"encoding/json"
	"net/http"

	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// The forms of the revisions before 2026-07-28, which open with an initialize handshake, so that a
// client that does not speak 2026-07-28 yet lists and calls the tools all the same. The server
// stays stateless: it answers initialize and makes no session (a server of those revisions MAY
// give an MCP-Session-Id; this one never does), so every request is judged alone, its token
// included, as in 2026-07-28. Each later request names its revision in MCP-Protocol-Version, as
// those revisions require of a client over HTTP; a request that names none would be 2025-03-26,
// which is not served. GET stays 405: no SSE stream, in any revision.
//
// These forms are temporary. They are removed once the MCP client of the acceptance tests speaks
// 2026-07-28 in a released version, checked by listing and calling the tools without initialize.
// If it does not by 2027-07-28, twelve months after the revision, their removal is decided again
// then. Removing them is deleting this file and the two places in serve that lead to it.

// legacyVersions are the earlier revisions this server answers, newest first. 2025-06-18 is the
// first that names its version on every request; its tools and results have the shapes this server
// gives in 2025-11-25.
var legacyVersions = []string{"2025-11-25", "2025-06-18"}

// methodPing is a request of the earlier revisions; 2026-07-28 removed it.
const methodPing = "ping"

func isLegacyVersion(v string) bool {
	for _, l := range legacyVersions {
		if v == l {
			return true
		}
	}
	return false
}

// legacy says whether a request follows an earlier revision: its _meta names no protocol version,
// and MCP-Protocol-Version does not name this one. Any other request is judged by 2026-07-28.
func legacy(h http.Header, params map[string]json.RawMessage) bool {
	if modernMeta(params) {
		return false
	}
	for _, v := range h.Values(headerVersion) {
		if v == Version {
			return false
		}
	}
	return true
}

// modernMeta says whether a request's _meta carries the member in which 2026-07-28 names its
// version, whatever its value.
func modernMeta(params map[string]json.RawMessage) bool {
	var m map[string]json.RawMessage
	if raw := params["_meta"]; !object(raw) || json.Unmarshal(raw, &m) != nil {
		return false
	}
	_, ok := m[metaVersion]
	return ok
}

// legacyMeta checks the _meta of an earlier revision: an object when it is there, whose members
// are the client's own.
func legacyMeta(params map[string]json.RawMessage) string {
	if raw, ok := params["_meta"]; ok && !object(raw) {
		return "_meta must be an object"
	}
	return ""
}

// initialize answers the handshake of an earlier revision, and keeps nothing of it: the client then
// names the version agreed on in MCP-Protocol-Version, on each request. The version is the one the
// client asks for when this server answers it, the newest it answers otherwise, as those revisions
// want. MCP-Protocol-Version means nothing on initialize, and is not read.
func (s *Server) initialize(w http.ResponseWriter, r *http.Request, req *request) {
	if msg := legacyMeta(req.params); msg != "" {
		writeError(w, http.StatusBadRequest, req.id, codeInvalidParams, msg, nil)
		return
	}
	if msg := onlyParams(req.params, "protocolVersion", "capabilities", "clientInfo"); msg != "" {
		writeError(w, http.StatusBadRequest, req.id, codeInvalidParams, msg, nil)
		return
	}
	var asked string
	if !stringOf(req.params["protocolVersion"], &asked) {
		writeError(w, http.StatusBadRequest, req.id, codeInvalidParams, "params.protocolVersion must be a string", nil)
		return
	}
	if !object(req.params["capabilities"]) || !object(req.params["clientInfo"]) {
		writeError(w, http.StatusBadRequest, req.id, codeInvalidParams, "params.capabilities and params.clientInfo must be objects", nil)
		return
	}
	if msg := checkLegacyHeaders(r.Header, req.method, "", false); msg != "" {
		writeError(w, http.StatusBadRequest, req.id, codeHeaderMismatch, msg, nil)
		return
	}
	v := legacyVersions[0]
	if isLegacyVersion(asked) {
		v = asked
	}
	writeResult(w, req.id, initializeResult{
		ProtocolVersion: v, Capabilities: capabilities{}, ServerInfo: s.info, Instructions: instructions,
	})
}

// serveLegacy answers a request of an earlier revision, after initialize: ping, tools/list and
// tools/call, with the checks of 2026-07-28 where those revisions have the same thing to check.
func (s *Server) serveLegacy(w http.ResponseWriter, r *http.Request, sess Session, req *request) {
	if len(r.Header.Values(headerVersion)) == 0 {
		// No version named: 2025-03-26, which this server does not answer.
		writeError(w, http.StatusBadRequest, req.id, codeUnsupportedVersion, "Unsupported protocol version",
			versionData{Supported: supported, Requested: ""})
		return
	}
	v, msg := one(r.Header, headerVersion)
	if msg != "" {
		writeError(w, http.StatusBadRequest, req.id, codeHeaderMismatch, msg, nil)
		return
	}
	if !isLegacyVersion(v) {
		writeError(w, http.StatusBadRequest, req.id, codeUnsupportedVersion, "Unsupported protocol version",
			versionData{Supported: supported, Requested: printable(v)})
		return
	}
	if msg := legacyMeta(req.params); msg != "" {
		writeError(w, http.StatusBadRequest, req.id, codeInvalidParams, msg, nil)
		return
	}
	name, named, msg := nameOf(req)
	if msg != "" {
		writeError(w, http.StatusBadRequest, req.id, codeInvalidParams, msg, nil)
		return
	}
	if msg := checkLegacyHeaders(r.Header, req.method, name, named); msg != "" {
		writeError(w, http.StatusBadRequest, req.id, codeHeaderMismatch, msg, nil)
		return
	}
	switch req.method {
	case methodPing:
		if msg := onlyParams(req.params); msg != "" {
			writeError(w, http.StatusBadRequest, req.id, codeInvalidParams, msg, nil)
			return
		}
		writeResult(w, req.id, struct{}{})
	case methodToolsList:
		if msg := onlyParams(req.params, "cursor"); msg != "" {
			writeError(w, http.StatusBadRequest, req.id, codeInvalidParams, msg, nil)
			return
		}
		if present(req.params["cursor"]) {
			writeError(w, http.StatusBadRequest, req.id, codeInvalidParams, "invalid cursor", nil)
			return
		}
		writeResult(w, req.id, legacyList{Tools: s.catalog(sess)})
	case methodToolsCall:
		if msg := onlyParams(req.params, "name", "arguments"); msg != "" {
			writeError(w, http.StatusBadRequest, req.id, codeInvalidParams, msg, nil)
			return
		}
		s.call(w, r, sess, req, name, legacyCallResult)
	default:
		writeError(w, http.StatusNotFound, req.id, codeMethodNotFound, "Method not found", nil)
	}
}

// legacyCallResult is a tool's answer in an earlier revision.
func legacyCallResult(text string, structured json.RawMessage, isError bool) any {
	return legacyCall{Content: []textContent{{Type: "text", Text: text}}, Structured: structured, IsError: isError}
}

// The answers' shapes in the earlier revisions: no resultType, no cache hints, no _meta.
type initializeResult struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    capabilities   `json:"capabilities"`
	ServerInfo      implementation `json:"serverInfo"`
	Instructions    string         `json:"instructions"`
}

type legacyList struct {
	Tools []tools.Tool `json:"tools"`
}

type legacyCall struct {
	Content    []textContent   `json:"content"`
	Structured json.RawMessage `json:"structuredContent"`
	IsError    bool            `json:"isError,omitempty"`
}

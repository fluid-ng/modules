// SPDX-License-Identifier: AGPL-3.0-or-later

package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"unicode/utf8"
)

// The JSON-RPC codes this server answers with. The first five are JSON-RPC's, the next three
// MCP's. The last two are the gateway's, outside the range JSON-RPC reserves, as the
// specification asks of new codes; the problem in their data names the case.
const (
	codeParseError         = -32700
	codeInvalidRequest     = -32600
	codeMethodNotFound     = -32601
	codeInvalidParams      = -32602
	codeInternal           = -32603
	codeHeaderMismatch     = -32020
	codeUnsupportedVersion = -32022
	codeRateLimited        = -31001
	codeQuotaExceeded      = -31002
)

// maxDepth bounds the nesting of a request. No request this server answers comes near it.
const maxDepth = 32

// maxID bounds the id written back, in bytes of JSON.
const maxID = 256

// request is one JSON-RPC request or notification, read strictly.
type request struct {
	id     json.RawMessage            // nil: a notification
	method string                     //
	params map[string]json.RawMessage // nil: no params
}

// rpcError is a request refused before it is understood, with its id when it could be read.
type rpcError struct {
	id      json.RawMessage
	code    int
	message string
}

// parse reads a body as one JSON-RPC request or notification. It refuses invalid UTF-8, any name
// given twice in one object at any depth, nesting deeper than maxDepth, anything after the
// object, a batch, a response, and any member JSON-RPC does not define.
func parse(body []byte) (*request, *rpcError) {
	if !utf8.Valid(body) {
		return nil, &rpcError{code: codeParseError, message: "Parse error: the body is not UTF-8"}
	}
	if msg := strict(body); msg != "" {
		return nil, &rpcError{code: codeParseError, message: "Parse error: " + msg}
	}
	switch bytes.TrimLeft(body, " \t\r\n")[0] {
	case '{':
	case '[':
		return nil, &rpcError{code: codeInvalidRequest, message: "batches are not accepted"}
	default:
		return nil, &rpcError{code: codeInvalidRequest, message: "the request must be a JSON object"}
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, &rpcError{code: codeParseError, message: "Parse error"}
	}
	req := &request{}
	if raw, ok := env["id"]; ok {
		if !validID(raw) {
			return nil, &rpcError{code: codeInvalidRequest, message: "the id must be a string or an integer"}
		}
		req.id = raw
	}
	fail := func(msg string) (*request, *rpcError) {
		return nil, &rpcError{id: req.id, code: codeInvalidRequest, message: msg}
	}
	for k := range env {
		switch k {
		case "jsonrpc", "id", "method", "params":
		case "result", "error":
			return fail("a client sends no responses")
		default:
			return fail("unknown member in the request")
		}
	}
	if v, ok := env["jsonrpc"]; !ok || string(v) != `"2.0"` {
		return fail(`jsonrpc must be "2.0"`)
	}
	if !stringOf(env["method"], &req.method) || req.method == "" {
		return fail("the method must be a string")
	}
	if raw, ok := env["params"]; ok {
		if !object(raw) {
			return fail("params must be an object")
		}
		if err := json.Unmarshal(raw, &req.params); err != nil {
			return fail("params must be an object")
		}
	}
	return req, nil
}

// strict walks a JSON text and says what is wrong with it: not one value, a name given twice in an
// object, or nesting deeper than maxDepth. Empty: nothing.
func strict(body []byte) string {
	type frame struct {
		keys    map[string]bool // nil: an array
		wantKey bool
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var stack []frame
	done := false
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			switch {
			case len(stack) > 0:
				return "invalid JSON"
			case !done:
				return "no value"
			}
			return ""
		}
		if err != nil {
			return "invalid JSON"
		}
		if done {
			return "something follows the request"
		}
		if n := len(stack); n > 0 && stack[n-1].keys != nil && stack[n-1].wantKey {
			if tok == json.Delim('}') {
				stack = stack[:n-1]
			} else {
				k, _ := tok.(string)
				if stack[n-1].keys[k] {
					return "a name is given twice in an object"
				}
				stack[n-1].keys[k] = true
				stack[n-1].wantKey = false
				continue
			}
		} else {
			switch tok {
			case json.Delim('{'), json.Delim('['):
				if len(stack) >= maxDepth {
					return "the request is nested too deep"
				}
				f := frame{}
				if tok == json.Delim('{') {
					f = frame{keys: map[string]bool{}, wantKey: true}
				}
				stack = append(stack, f)
				continue
			case json.Delim(']'):
				stack = stack[:len(stack)-1]
			}
		}
		// A value is complete: its object waits for the next name, or the text is done.
		if n := len(stack); n > 0 {
			if stack[n-1].keys != nil {
				stack[n-1].wantKey = true
			}
		} else {
			done = true
		}
	}
}

// validID says whether an id is a string or an integer, within maxID bytes. Null is refused, as
// MCP asks.
func validID(raw json.RawMessage) bool {
	if len(raw) == 0 || len(raw) > maxID {
		return false
	}
	if raw[0] == '"' {
		var s string
		return json.Unmarshal(raw, &s) == nil
	}
	s := string(raw)
	if s[0] == '-' {
		s = s[1:]
	}
	if s == "" || s[0] == '0' && len(s) > 1 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// object says whether a JSON value is an object; null is not.
func object(raw json.RawMessage) bool { return len(raw) > 0 && raw[0] == '{' }

// present says whether a member is there and not null.
func present(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

// stringOf reads a JSON string; anything else is false.
func stringOf(raw json.RawMessage, s *string) bool {
	if len(raw) == 0 || raw[0] != '"' {
		return false
	}
	return json.Unmarshal(raw, s) == nil
}

// meta is what this server reads from a request's _meta.
type meta struct {
	version string
}

// The _meta members a request must carry.
const (
	metaVersion      = "io.modelcontextprotocol/protocolVersion"
	metaCapabilities = "io.modelcontextprotocol/clientCapabilities"
)

// readMeta reads the protocol version and checks the client's capabilities are an object. The
// other members are the client's own: clientInfo is not verified, so nothing depends on it. A
// message names what is wrong, without its value.
func readMeta(params map[string]json.RawMessage) (meta, string) {
	raw, ok := params["_meta"]
	if !ok || !object(raw) {
		return meta{}, "the request has no _meta"
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return meta{}, "the request has no _meta"
	}
	var out meta
	if !stringOf(m[metaVersion], &out.version) {
		return meta{}, "_meta has no " + metaVersion
	}
	if !object(m[metaCapabilities]) {
		return meta{}, "_meta has no " + metaCapabilities
	}
	return out, ""
}

// nameOf reads the body value Mcp-Name mirrors: params.name for tools/call and prompts/get,
// params.uri for resources/read. named is false for the other methods. For a method that has
// one, the value must be a string.
func nameOf(req *request) (name string, named bool, msg string) {
	field := ""
	switch req.method {
	case methodToolsCall, "prompts/get":
		field = "name"
	case "resources/read":
		field = "uri"
	default:
		return "", false, ""
	}
	if !stringOf(req.params[field], &name) {
		return "", true, "params." + field + " must be a string"
	}
	return name, true, ""
}

// onlyParams says which member of params a method does not define. _meta is always allowed.
func onlyParams(params map[string]json.RawMessage, allowed ...string) string {
next:
	for k := range params {
		if k == "_meta" {
			continue
		}
		for _, a := range allowed {
			if k == a {
				continue next
			}
		}
		return "unknown member in params"
	}
	return ""
}

// printable gives back a version a client asked for, when it is short visible ASCII; otherwise
// nothing, so that an answer never carries what a client could hide in it.
func printable(v string) string {
	if len(v) > 32 {
		return ""
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return ""
		}
	}
	return v
}

// response is one JSON-RPC answer.
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *errorObject    `json:"error,omitempty"`
}

type errorObject struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func writeResult(w http.ResponseWriter, id json.RawMessage, result any) {
	writeJSON(w, http.StatusOK, response{JSONRPC: "2.0", ID: id, Result: result})
}

// writeError answers an error. Without an id, the answer has none, as MCP's error responses allow
// when the id could not be read.
func writeError(w http.ResponseWriter, status int, id json.RawMessage, code int, message string, data any) {
	writeJSON(w, status, response{JSONRPC: "2.0", ID: id, Error: &errorObject{Code: code, Message: message, Data: data}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		writeEmpty(w, http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func writeEmpty(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(status)
}

// writeUnauthorized is the one answer to a refused token, whatever the cause: same status, same
// headers, no body.
func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Del(HeaderExpires) // a grant found dead during the call: the same 401 as any other
	w.Header().Del(HeaderExpiresFormer)
	w.Header().Set("WWW-Authenticate", `Bearer realm="fluid-ng"`)
	writeEmpty(w, http.StatusUnauthorized)
}

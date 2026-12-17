// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import "encoding/json"

// The output schemas: the shape of a tool's structured content, as tools/list gives it. The root is
// an object, as the earlier revisions require, and it is a success or a problem: a client that
// validates the structured content of a tool error too finds the problem in the schema.
//
// They are written by hand, without $ref, format, enum or additionalProperties. A client keeps
// tools/list for its whole session: a field, a role or a mark that an update adds must not fail
// its validation. required names the fields always given. TestOutputSchemas checks them against
// the shapes, and TestOutputsConform against what the tools return.
const (
	schemaAddress = `{"type":"object","properties":{"name":{"type":"string"},"address":{"type":"string"}},` +
		`"required":["address"]}`

	schemaRole = `{"type":"string","description":"What a system folder is for: inbox, sent, drafts, junk, trash ` +
		`or archive. Absent for a personal folder. Other values may come."}`

	schemaFolderRef = `{"type":"object","properties":{"id":{"type":"string"},"path":{"type":"string"},` +
		`"role":` + schemaRole + `},"required":["id","path"]}`

	schemaFolder = `{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},` +
		`"path":{"type":"string"},"role":` + schemaRole + `,"messages":{"type":"integer"}},` +
		`"required":["id","name","path","messages"]}`

	schemaStrings = `{"type":"array","items":{"type":"string"}}`

	headerProperties = `"id":{"type":"string"},"thread":{"type":"string"},"folder":` + schemaFolderRef + `,` +
		`"from":` + schemaAddress + `,"to":{"type":"array","items":` + schemaAddress + `},` +
		`"cc":{"type":"array","items":` + schemaAddress + `},"more_recipients":{"type":"integer"},` +
		`"subject":{"type":"string"},"date":{"type":"string"},"unread":{"type":"boolean"},` +
		`"flagged":{"type":"boolean"},"tags":` + schemaStrings + `,"has_attachment":{"type":"boolean"},` +
		`"message_id":{"type":"string"},"in_reply_to":` + schemaStrings + `,"list_id":{"type":"string"},` +
		`"list_unsubscribe":{"type":"boolean"},"auto_submitted":{"type":"string"},"precedence":{"type":"string"},` +
		`"delivered_to":` + schemaStrings + `,"headers_unavailable":{"type":"boolean"},"link":{"type":"string"}`

	headerRequired = `"id","folder","from","to","subject","date","unread","flagged","has_attachment","link"`

	schemaHeader = `{"type":"object","properties":{` + headerProperties + `},"required":[` + headerRequired + `]}`

	schemaMessage = `{"type":"object","properties":{` + headerProperties + `,"text":{"type":"string"},` +
		`"truncated":{"type":"boolean"},"marks":{"type":"array","items":{"type":"string"},` +
		`"description":"hidden_text, link_mismatch, link_deceptive, styles_unevaluated, plain_differs, external_sender. ` +
		`Other marks may come."}},"required":[` + headerRequired + `,"text","truncated","marks"]}`

	schemaProblem = `{"type":"object","properties":{"type":{"type":"string"},"title":{"type":"string"},` +
		`"status":{"type":"integer"},"code":{"type":"string"},"detail":{"type":"string"}},` +
		`"required":["type","title","status","code"]}`

	schemaFolders = `{"type":"object","properties":{"items":{"type":"array","items":` + schemaFolder + `}},` +
		`"required":["items"]}`

	schemaSearch = `{"type":"object","properties":{"items":{"type":"array","items":` + schemaHeader + `},` +
		`"next":{"type":"string"}},"required":["items"]}`

	// The modules' tools.
	schemaThread = `{"type":"object","properties":{"id":{"type":"string"},"items":{"type":"array","items":` +
		schemaHeader + `}},"required":["id","items"]}`

	schemaLabelled = `{"type":"object","properties":{"value":{"type":"string"},"label":{"type":"string"}},` +
		`"required":["value"]}`

	schemaContact = `{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},` +
		`"emails":{"type":"array","items":` + schemaLabelled + `},` +
		`"phones":{"type":"array","items":` + schemaLabelled + `},` +
		`"organizations":` + schemaStrings + `,"truncated":{"type":"boolean"}},` +
		`"required":["id","name","emails","phones","organizations","truncated"]}`

	schemaContacts = `{"type":"object","properties":{"items":{"type":"array","items":` + schemaContact + `},` +
		`"next":{"type":"string"}},"required":["items"]}`

	schemaEntry = `{"type":"object","properties":{"id":{"type":"string"},"kind":{"type":"string"},` +
		`"name":{"type":"string"},"address":{"type":"string"},"description":{"type":"string"}},` +
		`"required":["id","kind","name"]}`

	schemaDirectory = `{"type":"object","properties":{"items":{"type":"array","items":` + schemaEntry + `},` +
		`"next":{"type":"string"}},"required":["items"]}`
)

// output is a tool's output schema: its success, or a problem.
func output(success string) json.RawMessage {
	return json.RawMessage(`{"type":"object","anyOf":[` + success + `,` + schemaProblem + `]}`)
}

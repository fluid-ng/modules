// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// What the agent says, in the administrator's words: the console does not change the agent, whose
// messages and journal are in English and carry its codes. The codes are said in words, a failure
// that the console recognises is said in the reader's language with its own text behind
// « details », and the references to our documentation are left out.

import (
	"regexp"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// reasonWords: the codes of the agent, its reasons of failure.
var reasonWords = map[string]string{
	"actions":      i18n.Mark("a command failed on the server"),
	"acme":         i18n.Mark("Let's Encrypt refused"),
	"verification": i18n.Mark("a port does not serve the certificate"),
	"chain":        i18n.Mark("the chain is not the one asked for"),
	"challenges":   i18n.Mark("too many challenges under way"),
	"state":        i18n.Mark("the agent's state cannot be read or written"),
	"journal":      i18n.Mark("the agent's journal cannot be written"),
	"read":         i18n.Mark("the agent's journal cannot be read"),
	"right":        i18n.Mark("a right is missing"),
	"busy":         i18n.Mark("another action was under way"),
	"summary":      i18n.Mark("the summary is gone"),
	"limit":        i18n.Mark("certificate limit reached"),
	"names":        i18n.Mark("the server's name is refused"),
	"route":        i18n.Mark("the challenge route is missing"),
	"account":      i18n.Mark("no account"),
	"terms":        i18n.Mark("the terms have changed"),
	"mode":         i18n.Mark("mode refused"),
	"previous":     i18n.Mark("unknown previous certificate"),
	"drift":        i18n.Mark("another certificate is served"),
	"expiry":       i18n.Mark("the certificate still served expires"),
	"stop":         i18n.Mark("the agent stopped"),
	"silent":       i18n.Mark("no answer"),
	"zimbra":       i18n.Mark("Zimbra did not check the rights"),
	"request":      i18n.Mark("malformed request"),
	"closed":       i18n.Mark("request abandoned"),
}

// The sentences the agent gives for a commercial set it will not keep, which the recap shows: listed so that the
// catalogues translate them.
var _ = []string{
	i18n.Mark("No commercial set."),
	i18n.Mark("commercial.key does not go with commercial.crt: a commercial request waits for an authority's answer."),
	i18n.Mark("The commercial certificate is not the one in service."),
}

// reasonWordsIn says a code of the agent in the language l; one it does not know shows as it is.
func reasonWordsIn(l *i18n.Lang, code string) string {
	if w, ok := reasonWords[acmeadmin.WordOf(code)]; ok {
		return l.T(w)
	}
	return code
}

// unreached: what Let's Encrypt says of an HTTP validation whose connection did not succeed. Any
// other answer of a validation (a wrong page, a name that does not resolve) is a refusal.
var unreached = []string{"timeout during connect", "timeout after connect", "connection refused", "connection reset",
	"no route to host", "network unreachable", "network is unreachable", "likely firewall", "error getting validation data",
	"client.timeout exceeded", "i/o timeout", "dial tcp"}

// failureWords is the key of what an administrator is told of a failure, from its code and the
// agent's text; "" when the console has nothing better than that text.
func failureWords(reason, message string) string {
	low := strings.ToLower(message)
	switch acmeadmin.WordOf(reason) {
	case acmeadmin.ReasonACME:
		switch {
		case strings.Contains(low, "challenge of ") && slices.ContainsFunc(unreached, func(m string) bool { return strings.Contains(low, m) }):
			return i18n.Mark("Let's Encrypt could not reach this server on port 80. Open it from the Internet, then start again.")
		case strings.Contains(low, "does not answer"):
			return i18n.Mark("Let's Encrypt did not answer.")
		}
		return i18n.Mark("Let's Encrypt refused.")
	case acmeadmin.ReasonGestures:
		return i18n.Mark("A command the agent runs on the server failed.")
	}
	return ""
}

// docRef: a reference to a section of our documentation, in the agent's texts.
var docRef = regexp.MustCompile(`\s?\(§\s?[0-9]+(\.[0-9]+)*\)|\s(of|[da]u)\s§\s?[0-9]+(\.[0-9]+)*`)

// agentDetail is a text of the agent without those references.
func agentDetail(s string) string {
	return fullDigest.ReplaceAllString(docRef.ReplaceAllString(s, ""), "$1…")
}

// fullDigest: a SHA-256 in full. The agent repeats it for every port; its first 16 digits tell certificates apart, as the
// rest of the page writes them.
var fullDigest = regexp.MustCompile(`\b([0-9a-f]{16})[0-9a-f]{48}\b`)

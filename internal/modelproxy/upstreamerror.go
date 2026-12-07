package modelproxy

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"regexp"
	"strings"
)

// upstreamErrorKeep is how much of a failed answer's body is kept to read its error: an error is a short
// document, and a longer body is not one.
const upstreamErrorKeep = 16 << 10

// errorKinds are the error types the Messages API and Google's APIs publish; no other word comes out, since a
// word an upstream makes up could be anything.
var errorKinds = map[string]bool{
	"invalid_request_error": true, "authentication_error": true, "permission_error": true, "not_found_error": true,
	"request_too_large": true, "rate_limit_error": true, "api_error": true, "overloaded_error": true, "billing_error": true,
	"timeout_error":    true,
	"INVALID_ARGUMENT": true, "FAILED_PRECONDITION": true, "OUT_OF_RANGE": true, "UNAUTHENTICATED": true,
	"PERMISSION_DENIED": true, "NOT_FOUND": true, "ABORTED": true, "ALREADY_EXISTS": true, "RESOURCE_EXHAUSTED": true,
	"CANCELLED": true, "DATA_LOSS": true, "UNKNOWN": true, "INTERNAL": true, "UNIMPLEMENTED": true, "UNAVAILABLE": true,
	"DEADLINE_EXCEEDED": true,
}

// schemaWords are the names a request field path may hold after its first part: the Messages API's own. A path
// stops at the first other name, which is a caller's. listFields are the fields whose next part is an index;
// callerMaps are the fields whose keys the caller chooses, so a path stops right after one.
var schemaWords = map[string]bool{
	"content": true, "input_schema": true, "properties": true, "items": true, "name": true, "type": true, "text": true,
	"source": true, "tool_use_id": true, "input": true, "cache_control": true, "thinking": true, "signature": true,
	"data": true, "media_type": true, "citations": true, "description": true, "budget_tokens": true, "effort": true,
	"id": true, "role": true, "ttl": true,
}

var (
	listFields = map[string]bool{"messages": true, "tools": true, "system": true, "content": true, "citations": true, "stop_sequences": true}
	callerMaps = map[string]bool{"metadata": true, "input": true, "properties": true}
)

// errorField finds a request field path an error message names, as the Messages API writes one before a colon:
// messages.3.content.0, tools.12.input_schema. Only the path is read, never the words around it.
var errorField = regexp.MustCompile(`\b((?:messages|system|tools|tool_choice|thinking|metadata|max_tokens|model|output_config|context_management|stop_sequences|temperature|top_p|top_k|stream|service_tier|container|mcp_servers)(?:\.[A-Za-z0-9_]+){0,8})\s*:`)

// upstreamErrorFacts reads the start of a failed answer's body for the error's type and the field of the
// request it names. Both are names, never text: the message itself can quote the request, so it never leaves
// this function. The body may be cut off; what comes before the cut is read.
func upstreamErrorFacts(body []byte) (kind, at string) {
	typ, status, message := readUpstreamError(body)
	for _, k := range []string{typ, status} {
		if errorKinds[k] {
			kind = k
			break
		}
	}
	if message == "" {
		message = cutMessage(body)
	}
	if m := errorField.FindStringSubmatch(message); m != nil {
		at = schemaPath(m[1])
	}
	return kind, at
}

// schemaPath keeps a field path while each part is the API's own by its place: an index after a list field, an
// API name elsewhere, and nothing after a map the caller fills.
func schemaPath(path string) string {
	parts := strings.Split(path, ".")
	kept := parts[:1]
	for _, p := range parts[1:] {
		prev := kept[len(kept)-1]
		index := p != "" && strings.Trim(p, "0123456789") == ""
		if callerMaps[prev] || (index && !listFields[prev]) || (!index && !schemaWords[p]) {
			break
		}
		kept = append(kept, p)
	}
	out := strings.Join(kept, ".")
	if len(out) > 80 {
		return ""
	}
	return out
}

// readUpstreamError walks an error document, in the Messages API's shape or Google's (alone or first in a list),
// token by token, so a document cut off after its type still gives the type.
func readUpstreamError(body []byte) (typ, status, message string) {
	dec := json.NewDecoder(bytes.NewReader(body))
	tok, err := dec.Token()
	if d, ok := tok.(json.Delim); err == nil && ok && d == '[' {
		tok, err = dec.Token()
	}
	if d, ok := tok.(json.Delim); err != nil || !ok || d != '{' {
		return "", "", ""
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return typ, status, message
		}
		if key != "error" {
			if skipValue(dec) != nil {
				return typ, status, message
			}
			continue
		}
		if t, err := dec.Token(); err != nil || t != json.Delim('{') {
			return typ, status, message
		}
		for dec.More() {
			name, err := dec.Token()
			if err != nil {
				return typ, status, message
			}
			value, err := dec.Token()
			if err != nil {
				return typ, status, message
			}
			if d, ok := value.(json.Delim); ok && (d == '{' || d == '[') {
				if skipOpen(dec) != nil {
					return typ, status, message
				}
				continue
			}
			text, _ := value.(string)
			switch name {
			case "type":
				typ = text
			case "status":
				status = text
			case "message":
				message = text
			}
		}
		return typ, status, message
	}
	return typ, status, message
}

// skipValue reads one value; skipOpen the rest of an object or list whose opening was read.
func skipValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); ok && (d == '{' || d == '[') {
		return skipOpen(dec)
	}
	return nil
}

func skipOpen(dec *json.Decoder) error {
	for depth := 1; depth > 0; {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
	return nil
}

// cutMessage is the start of a message whose string the cut left unfinished: enough to hold a field path.
func cutMessage(body []byte) string {
	_, after, found := bytes.Cut(body, []byte(`"message":"`))
	if !found {
		return ""
	}
	return string(after[:min(len(after), 200)])
}

// decodedPrefix is the start of a failed answer as text: a gzip body decoded from the bytes kept, as far as they
// go. The session gets the upstream's bytes as they came; this copy is only read.
func decodedPrefix(kept []byte, encoding string) []byte {
	if !strings.EqualFold(strings.TrimSpace(encoding), "gzip") {
		return kept
	}
	zr, err := gzip.NewReader(bytes.NewReader(kept))
	if err != nil {
		return nil
	}
	text, _ := io.ReadAll(io.LimitReader(zr, upstreamErrorKeep)) // what decoded before the cut
	return text
}

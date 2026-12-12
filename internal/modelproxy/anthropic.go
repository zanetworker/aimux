package modelproxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// AnthropicUpstream is where the Anthropic engine sends requests.
const AnthropicUpstream = "https://api.anthropic.com"

// Outcomes of a forwarded request.
const (
	forwardOK          = "ok"
	forwardUpstreamErr = "upstream_error"       // the upstream answered, with something other than success
	forwardUnreachable = "upstream_unreachable" // no answer came back
	forwardClientGone  = "client_gone"
	forwardCutShort    = "stream_cut_short" // the answer started and did not finish
	forwardRefused     = "refused"          // not sent: the address held the proxy key
)

// anthropicEngine forwards a request to its upstream unchanged and reports how it went. The caller's credential
// goes to the upstream and nowhere else: it is not kept, logged or returned, and redirects are not followed.
type anthropicEngine struct {
	upstream *url.URL
	client   *http.Client // no overall timeout: a turn can stream for minutes; the client's context ends it
	proxyKey string       // removed from a request wherever the caller put it; the upstream never sees it
	// refusalNote, when set, is what the client is told instead of the upstream's own answer when the upstream
	// refuses the credential (401 or 403). It is set where the credential is the proxy's and not the caller's:
	// such an answer may repeat the key it was sent.
	refusalNote string
	// gzipOff: requests go as they came, never compressed. gzipRefusedAt: when this upstream refused a compressed
	// request (Unix milliseconds, 0 never), after which none is compressed to it until the proxy restarts; shared by
	// the copies a handler takes, since they send to the same upstream.
	gzipOff       bool
	gzipRefusedAt *atomic.Int64
}

// forwardResult is what the engine saw. It holds no credential and no text of the request or the answer.
type forwardResult struct {
	Status     int    // what the client was sent; 0 when it left before any answer
	Model      string // the model the response names; empty when it named none
	Usage      Usage
	UsageKnown bool // false when the response carried no usage, or none that could be read
	Outcome    string
	// ErrorType and ErrorAt are, for a failed answer, the error's type and the field of the request it names, as
	// upstreamErrorFacts reads them; never its message.
	ErrorType, ErrorAt string
	// KeyRefused: the upstream refused a credential that was the proxy's own, and the client was told so in the
	// proxy's words.
	KeyRefused bool
	// UpstreamStatus is the status the upstream refused the credential with (401 or 403), when KeyRefused.
	UpstreamStatus int
	// Allowance is what the answer said of the plan behind the credential; AllowanceKnown is false when it said
	// nothing. Limit is the kind of limit a failed call met, if it met one.
	Allowance      Allowance
	AllowanceKnown bool
	Limit          string
	// Asks is the tool calls the answer asked for, by the ids it gave them; Reasoned, whether it reasoned, nil
	// when the answer does not show it; RequestID, the upstream's own id for the request.
	Asks      []string
	Reasoned  *bool
	RequestID string
	// Upload is how long the request took to go out, from a connection being ready to its last byte written;
	// Uploaded is false when it never finished going out, and Upload is then zero.
	Upload   time.Duration
	Uploaded bool
	// SentBytes is the size of the request as it went out compressed; zero when it went as it came. Compression is
	// how a request of gzipFrom bytes or more went out (CompressionCompressed and the rest); empty for a smaller one.
	SentBytes   int64
	Compression string
}

// newAnthropicEngine checks upstream is a bare origin (scheme and host, nothing else), so a path, a query or a
// user name in a setting can never change where requests and credentials go.
func newAnthropicEngine(upstream, proxyKey string) (*anthropicEngine, error) {
	origin, err := url.Parse(upstream)
	if err != nil {
		return nil, fmt.Errorf("anthropic upstream: %w", err)
	}
	bare := origin.User == nil && origin.RawQuery == "" && origin.Fragment == "" && (origin.Path == "" || origin.Path == "/")
	if (origin.Scheme != "https" && origin.Scheme != "http") || origin.Host == "" || !bare {
		return nil, errors.New("anthropic upstream must be an http or https address with a host and nothing after it")
	}
	return &anthropicEngine{
		upstream:      &url.URL{Scheme: origin.Scheme, Host: origin.Host},
		proxyKey:      proxyKey,
		gzipRefusedAt: &atomic.Int64{},
		client: &http.Client{
			// A redirect would carry the caller's credential to another address. The client gets it instead.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// forward sends r to the upstream at requestPath (the path as it arrived, escapes included, less the proxy's own
// prefix), with the proxy's own key removed, copies the response to w as it
// arrives, and returns what it saw. The body bytes are sent as given and the answer's bytes reach the client as
// received. One header is narrowed: the upstream is asked for gzip or for no compression, never an encoding the
// usage reader cannot follow.
func (e *anthropicEngine) forward(w http.ResponseWriter, r *http.Request, requestPath string, body []byte) (result forwardResult) {
	if e.holdsProxyKey(requestPath) || e.holdsProxyKey(r.URL.RawQuery) {
		// Whatever put it there, the key does not leave in an address.
		writeError(w, http.StatusBadRequest, "invalid_request_error", keyInAddress)
		return forwardResult{Status: http.StatusBadRequest, Outcome: forwardRefused}
	}
	target := *e.upstream
	target.Path, target.RawPath, target.RawQuery = upstreamPath(requestPath), "", r.URL.RawQuery
	if plain, err := url.PathUnescape(target.Path); err == nil {
		// Sent with its escapes as they came: an escaped slash is not a slash.
		target.Path, target.RawPath = plain, target.Path
	}
	// Each attempt has a clock of its own, so a retry that never connects does not take an earlier attempt's
	// upload for its own; send sets it before anything can return.
	upload := &uploadClock{}
	payload, why := e.compress(body, r.Header)
	compressed := why == CompressionCompressed
	// Every return from here on says how the upload went, a refusal after it as much as an answer, and what went
	// over the wire when that was compressed and got there.
	defer func() {
		result.Upload, result.Uploaded = upload.took()
		result.Compression = why
		if compressed && result.Uploaded {
			result.SentBytes = int64(len(payload))
		}
	}()
	outgoing := e.outgoingHeader(r.Header)
	// send sends one attempt. Building the request cannot fail for a method and address that came this far, and
	// an error from it is answered as any other that keeps the request from the upstream.
	send := func(payload []byte, compressed bool) (*http.Response, error) {
		upload = &uploadClock{}
		traced := httptrace.WithClientTrace(r.Context(), upload.trace())
		out, err := http.NewRequestWithContext(traced, r.Method, target.String(), bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		out.Header = outgoing.Clone()
		if compressed {
			out.Header.Set("Content-Encoding", "gzip")
		}
		// The address is the engine's fixed upstream; the request supplies only the path and query.
		return e.client.Do(out) //nolint:gosec // G704: scheme and host come from newAnthropicEngine, never the request
	}
	resp, err := send(payload, compressed)
	if err == nil && compressed && mayRefuseCompression(resp.StatusCode) {
		// An upstream that cannot read a compressed body says so in its own words, or only that the body is not
		// JSON. Sent again as it came: when that succeeds, it was the encoding, and this upstream gets none
		// compressed again; when it fails, for whatever reason, its answer is the client's and gzip stays on. The
		// refusal's body is closed unread: one that never finishes must not hold up the retry.
		_ = resp.Body.Close()
		compressed, why = false, CompressionRetriedPlain
		resp, err = send(body, false)
		if err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			e.gzipRefusedAt.Store(time.Now().UnixMilli())
		}
	}
	if err != nil {
		if r.Context().Err() != nil {
			return forwardResult{Outcome: forwardClientGone}
		}
		// The error text can name addresses; the client gets a fixed sentence.
		writeError(w, http.StatusBadGateway, "api_error", "the model provider could not be reached")
		return forwardResult{Status: http.StatusBadGateway, Outcome: forwardUnreachable}
	}
	defer func() { _ = resp.Body.Close() }()
	// Where the credential sent is the proxy's own, the answer is the upstream's word to the proxy, and not all
	// of it is the caller's to read.
	own := ""
	if e.refusalNote != "" {
		own = outgoing.Get("X-Api-Key")
		if own == "" { // a Vertex engine's credential is the Mac's Google token
			own = strings.TrimPrefix(outgoing.Get("Authorization"), "Bearer ")
		}
		switch {
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			writeError(w, http.StatusBadGateway, "api_error", e.refusalNote)
			return forwardResult{Status: http.StatusBadGateway, Outcome: forwardUpstreamErr, KeyRefused: true, UpstreamStatus: resp.StatusCode}
		case resp.StatusCode >= 300 && resp.StatusCode < 400:
			// A client that followed it would take the conversation to an address nobody configured.
			writeError(w, http.StatusBadGateway, "api_error", "the upstream answered with a redirect, which is not followed or passed on")
			return forwardResult{Status: http.StatusBadGateway, Outcome: forwardUpstreamErr}
		case resp.StatusCode >= 400:
			// An error may repeat the credential it was about. It is small: read whole and looked at first.
			text, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody+1))
			// Checked as text: an error sent compressed is decoded first, and one that cannot be is not passed on.
			plain, readable := errorText(text, resp.Header.Values("Content-Encoding"))
			if err != nil || len(text) > maxErrorBody || !readable || errorHolds(text, own) || errorHolds(plain, own) {
				writeError(w, http.StatusBadGateway, "api_error", fmt.Sprintf("the upstream answered %d with an error that could not be passed on", resp.StatusCode))
				return forwardResult{Status: http.StatusBadGateway, Outcome: forwardUpstreamErr}
			}
			resp.Body = io.NopCloser(bytes.NewReader(text))
		}
	}

	result = forwardResult{Status: resp.StatusCode, Outcome: forwardOK}
	// The plan's allowance is read as the answer passes; the headers go on to the session unchanged.
	result.Allowance, result.AllowanceKnown = allowanceOf(resp.Header)
	result.Limit = limitKind(resp.StatusCode, result.Allowance, result.AllowanceKnown)
	succeeded := resp.StatusCode >= 200 && resp.StatusCode < 300
	if !succeeded {
		result.Outcome = forwardUpstreamErr
	}
	// Only a success with a body is read for usage. An error body is copied unread, and the answer to a HEAD
	// describes a body it does not send.
	bodyless := r.Method == http.MethodHead || resp.StatusCode == http.StatusNoContent
	usage := newUsageReader("", "")
	if succeeded && !bodyless {
		usage = newUsageReader(resp.Header.Get("Content-Type"), resp.Header.Get("Content-Encoding"))
	}
	header := w.Header()
	for name, values := range resp.Header {
		if !hopByHop(name, resp.Header) && !holds(strings.Join(values, "\n"), own) {
			header[name] = values
		}
	}
	if own != "" && !succeeded {
		header.Del("Content-Length") // the body was read and is written again
	}
	if usage.judges() {
		// With a promised length the client would take an answer found unfinished for a whole one: it gets
		// every promised byte before that is known. Without it, the connection can be broken.
		header.Del("Content-Length")
	}
	w.WriteHeader(resp.StatusCode)

	// Through the controller, so a writer that wraps another (to time the answer, say) still flushes.
	flusher := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	var failedBody []byte // the start of a failed answer, read for its error's type and field
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			_, _ = usage.Write(buf[:n])
			if !succeeded && len(failedBody) < upstreamErrorKeep {
				failedBody = append(failedBody, buf[:min(n, upstreamErrorKeep-len(failedBody))]...)
			}
			if _, err := w.Write(buf[:n]); err != nil {
				result.Outcome = forwardClientGone
				break
			}
			_ = flusher.Flush()
		}
		if readErr == nil {
			continue
		}
		switch {
		case errors.Is(readErr, io.EOF):
		case r.Context().Err() != nil:
			result.Outcome = forwardClientGone
		default:
			result.Outcome = forwardCutShort
		}
		break
	}
	result.Model, result.Usage, result.UsageKnown = usage.result()
	result.Asks, result.Reasoned = usage.asked()
	result.RequestID = ledgerID(resp.Header.Get("request-id"))
	if result.Outcome == forwardOK && !usage.complete() {
		result.Outcome = forwardCutShort
	}
	if result.Outcome == forwardCutShort {
		dropConnection(w)
	}
	if !succeeded {
		result.ErrorType, result.ErrorAt = upstreamErrorFacts(decodedPrefix(failedBody, resp.Header.Get("Content-Encoding")))
	}
	return result
}

// helloTimeout bounds the wait for Anthropic's answer to a session's opening request. The session is waiting on
// it, and may not use Anthropic at all.
var helloTimeout = 5 * time.Second

// hello sends a session's opening request, HEAD /api/hello, to the upstream, and reports whether it answered
// w. It is a new request, not the caller's passed on: nothing of the caller's travels with it but the name of
// its client, so no header the caller set can reach the upstream this way. When the upstream does not answer in
// time, nothing is written and the caller is answered as it was before there was a second engine.
func (e *anthropicEngine) hello(w http.ResponseWriter, r *http.Request) bool {
	ctx, cancel := context.WithTimeout(r.Context(), helloTimeout)
	defer cancel()
	target := *e.upstream
	target.Path = "/api/hello"
	out, err := http.NewRequestWithContext(ctx, http.MethodHead, target.String(), nil)
	if err != nil {
		return false
	}
	if agent := r.Header.Get("User-Agent"); agent != "" && !e.holdsProxyKey(agent) {
		out.Header.Set("User-Agent", agent)
	}
	resp, err := e.client.Do(out) //nolint:gosec // G704: the address is the engine's fixed upstream and a fixed path
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		// A redirect is not passed back: a client that followed it could name the address it came from, which
		// holds the key.
		return false
	}
	header := w.Header()
	for name, values := range resp.Header {
		if !hopByHop(name, resp.Header) {
			header[name] = values
		}
	}
	w.WriteHeader(resp.StatusCode)
	return true
}

// outgoingHeader is the caller's header as the upstream should get it: everything, less the headers that belong
// to one connection, less every value that holds the proxy's key (as a credential, inside an address in a
// Referer, anywhere), with the accepted encoding narrowed.
func (e *anthropicEngine) outgoingHeader(from http.Header) http.Header {
	to := make(http.Header, len(from))
	for name, values := range from {
		if !hopByHop(name, from) {
			to[name] = values
		}
	}
	to.Del("X-Aimux-Key")
	if e.proxyKey != "" {
		for name := range to {
			keepValues(to, name, func(value string) bool { return !e.holdsProxyKey(value) })
		}
	}
	encoding := "identity"
	for _, offered := range strings.Split(strings.Join(from.Values("Accept-Encoding"), ","), ",") {
		name, params, _ := strings.Cut(offered, ";")
		if strings.EqualFold(strings.TrimSpace(name), "gzip") && !refused(params) {
			encoding = "gzip"
		}
	}
	// Always set: left empty, the transport would add its own and decompress, and the answer would change.
	to.Set("Accept-Encoding", encoding)
	return to
}

// keepValues leaves only the values of a header that keep accepts, and removes the header when none are left.
func keepValues(header http.Header, name string, keep func(string) bool) {
	var kept []string
	for _, value := range header.Values(name) {
		if keep(value) {
			kept = append(kept, value)
		}
	}
	if len(kept) == 0 {
		header.Del(name)
		return
	}
	header[name] = kept
}

// refused reports whether an Accept-Encoding entry's parameters give it a weight of zero, which means "not this".
func refused(params string) bool {
	for _, param := range strings.Split(params, ";") {
		name, value, _ := strings.Cut(param, "=")
		if strings.EqualFold(strings.TrimSpace(name), "q") {
			weight, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			return err == nil && weight == 0
		}
	}
	return false
}

// upstreamPath is requestPath as the upstream is asked for it: unchanged but for a leading slash when it had none.
func upstreamPath(requestPath string) string {
	if strings.HasPrefix(requestPath, "/") {
		return requestPath
	}
	return "/" + requestPath
}

const keyInAddress = "the request's address holds the proxy key, which is not sent on"

// maxErrorBody bounds an upstream's error answer that is read whole before any of it is passed on.
const maxErrorBody = 1 << 20

// holdsProxyKey reports whether part of an address, or a header value, holds the proxy key, as written or behind
// percent escapes.
func (e *anthropicEngine) holdsProxyKey(part string) bool { return holds(part, e.proxyKey) }

// holds reports whether text holds secret, as written or behind percent escapes. An empty secret is held nowhere.
func holds(text, secret string) bool {
	return secret != "" && (strings.Contains(text, secret) || strings.Contains(unescapeWhatItCan(text), secret))
}

// unescapeWhatItCan decodes every well-formed percent escape and leaves the rest as written. A strict decoder
// gives up on the whole string at the first bad escape, which would hide a key written with good ones beside it.
func unescapeWhatItCan(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var plain strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			plain.WriteByte(unhex(s[i+1])<<4 | unhex(s[i+2]))
			i += 2
			continue
		}
		plain.WriteByte(s[i])
	}
	return plain.String()
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func unhex(c byte) byte {
	switch {
	case c >= 'a':
		return c - 'a' + 10
	case c >= 'A':
		return c - 'A' + 10
	default:
		return c - '0'
	}
}

var hopByHopHeaders = map[string]bool{
	"Connection": true, "Keep-Alive": true, "Proxy-Authenticate": true, "Proxy-Authorization": true,
	"Proxy-Connection": true, "Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
}

// hopByHop reports whether a header belongs to one connection and must not be passed on: the standard ones, and
// any the Connection header names.
func hopByHop(name string, all http.Header) bool {
	name = textproto.CanonicalMIMEHeaderKey(name)
	if hopByHopHeaders[name] {
		return true
	}
	for _, listed := range all.Values("Connection") {
		for _, token := range strings.Split(listed, ",") {
			if textproto.CanonicalMIMEHeaderKey(strings.TrimSpace(token)) == name {
				return true
			}
		}
	}
	return false
}

// dropConnection closes the client's connection without ending the response properly, so a client that was sent
// part of an answer sees it break and does not take the part for the whole.
func dropConnection(w http.ResponseWriter) {
	if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
		_ = conn.Close()
	}
}

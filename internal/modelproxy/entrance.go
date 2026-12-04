package modelproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// The sandbox entrance: what a sandboxed session reaches instead of a provider. It takes only a session's lease,
// carried in one X-Aimux-Lease header (never in the address, which OpenShell's request log keeps), checked before
// any of the body is read and removed before the request goes on. It adds no login and swaps none:
// a Claude model is answered with the login Claude Code itself sends, as on this machine, and a codex: model by the
// Codex here, with the proxy key the entrance carries inside. Who the caller is comes from the lease (leaseOf), so a
// sandbox cannot write ledger lines for another session or another place.

// LeaseHeader carries a session's lease to the entrance; Claude Code sends it through ANTHROPIC_CUSTOM_HEADERS.
const LeaseHeader = "X-Aimux-Lease"

// leaseRefused is what a caller without a live lease is told: what to do, not only what went wrong.
const leaseRefused = "this session's lease expired or is unknown: reattach the session (aimux claude --profile <name> -c, or reopen it in the TUI), or ask Wingman again"

type leaseKey struct{}

// leaseOf is the lease a request came in with through the entrance.
func leaseOf(r *http.Request) (Lease, bool) {
	l, ok := r.Context().Value(leaseKey{}).(Lease)
	return l, ok
}

// NewEntrance is next (the proxy's handler) behind the sandbox entrance. key is the proxy key, used only for
// codex: models and never sent on; without it, or without a lease table, the entrance would run open.
func NewEntrance(next http.Handler, leases *Leases, key string) (http.Handler, error) {
	return newEntrance(next, leases, key, time.Now, time.Now())
}

// EntranceRestartGrace is how long after the entrance starts an unknown lease is answered "restarting, retry"
// (503) rather than refused (401): a restarted proxy has lost every lease, Claude Code gives up at a 401 but
// retries a 503, and each holder puts its lease back within a renewal (10 s). Nothing is let through meanwhile.
const EntranceRestartGrace = 30 * time.Second

func newEntrance(next http.Handler, leases *Leases, key string, now func() time.Time, started time.Time) (http.Handler, error) {
	switch {
	case key == "":
		return nil, errors.New("the sandbox entrance needs the proxy key")
	case leases == nil:
		return nil, errors.New("the sandbox entrance needs a lease table")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := leaseOfRequest(r)
		if !ok {
			refuse(w, http.StatusUnauthorized, "authentication_error", leaseRefused)
			return
		}
		if _, ok := leases.Lookup(token, now()); !ok {
			if leaseValue.MatchString(token) && now().Sub(started) < EntranceRestartGrace {
				w.Header().Set("Retry-After", "2")
				refuse(w, http.StatusServiceUnavailable, "overloaded_error", "the model proxy has just restarted and is taking its sessions back; retry")
				return
			}
			refuse(w, http.StatusUnauthorized, "authentication_error", leaseRefused)
			return
		}
		path := r.URL.Path
		// Only the model routes: a lease is for metered model calls, not for whatever else the proxy passes on.
		if r.Method != http.MethodPost || (path != "/v1/messages" && path != "/v1/messages/count_tokens") {
			writeError(w, http.StatusNotFound, "not_found_error", "the sandbox entrance serves model calls only")
			return
		}
		// A slow upload cannot hold the lease's place: the body has bodyDeadline to arrive.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyDeadline))
		body, ok := readBody(w, r)
		if !ok {
			return
		}
		// The lease may have ended while the body arrived.
		lease, ok := leases.Lookup(token, now())
		if !ok {
			refuse(w, http.StatusUnauthorized, "authentication_error", leaseRefused)
			return
		}
		model, named, decoded := requestIdentity(body)
		if !decoded {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "the body is not a Messages request")
			return
		}
		for _, id := range []string{named, r.Header.Get(sessionHeader)} {
			if id != "" && id != lease.Session {
				refuse(w, http.StatusForbidden, "permission_error", "a lease speaks for its own session only")
				return
			}
		}
		codex := strings.HasPrefix(model, "codex:")
		if prefix, _, found := strings.Cut(model, ":"); found && !codex {
			refuse(w, http.StatusForbidden, "permission_error", "a sandbox may use Claude models and codex: models, not "+prefix)
			return
		}
		own, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !codex && (!bearer || strings.TrimSpace(own) == "" || sameKey(own, key)) {
			// The entrance never adds a login: Claude Code brings its own.
			refuse(w, http.StatusUnauthorized, "authentication_error", "a Claude model needs Claude Code's own login on the request")
			return
		}
		out := r.Clone(context.WithValue(r.Context(), leaseKey{}, lease))
		out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		out.Header.Del(LeaseHeader)      // the lease stays on this machine: the engines pass caller headers upstream
		out.Header.Set("x-api-key", key) // for codex: routing only; the Anthropic engine drops it before sending
		next.ServeHTTP(w, out)
	}), nil
}

// leaseOfRequest is the lease r carries: exactly one X-Aimux-Lease header with a value. Two of them, or an empty
// one, carry none.
func leaseOfRequest(r *http.Request) (string, bool) {
	values := r.Header.Values(LeaseHeader)
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	return values[0], true
}

// bodyDeadline is how long a request's body may take to arrive through the entrance.
const bodyDeadline = time.Minute

// requestIdentity is the model a request names and the session its metadata names ("" for either it lacks);
// decoded is false for a body that is not a JSON object with a string model.
func requestIdentity(body []byte) (model, session string, decoded bool) {
	var request struct {
		Model    string          `json:"model"`
		Metadata json.RawMessage `json:"metadata"`
	}
	if json.Unmarshal(body, &request) != nil {
		return "", "", false
	}
	if len(request.Metadata) > 0 {
		session = metadataSessionID(request.Metadata)
	}
	return request.Model, session, true
}

// refuse answers and closes the connection, so a caller without a lease cannot keep it open.
func refuse(w http.ResponseWriter, status int, kind, message string) {
	w.Header().Set("Connection", "close")
	writeError(w, status, kind, message)
}

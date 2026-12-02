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
// carried in the address (/l/<token>/...), checked before any of the body is read. It adds no login and swaps none:
// a Claude model is answered with the login Claude Code itself sends, as on this machine, and a codex: model by the
// Codex here, with the proxy key the entrance carries inside. Who the caller is comes from the lease (leaseOf), so a
// sandbox cannot write ledger lines for another session or another place.

const leasePathPrefix = "/l/"

type leaseKey struct{}

// leaseOf is the lease a request came in with through the entrance.
func leaseOf(r *http.Request) (Lease, bool) {
	l, ok := r.Context().Value(leaseKey{}).(Lease)
	return l, ok
}

// NewEntrance is next (the proxy's handler) behind the sandbox entrance. key is the proxy key, used only for
// codex: models and never sent on; without it, or without a lease table, the entrance would run open.
func NewEntrance(next http.Handler, leases *Leases, key string) (http.Handler, error) {
	switch {
	case key == "":
		return nil, errors.New("the sandbox entrance needs the proxy key")
	case leases == nil:
		return nil, errors.New("the sandbox entrance needs a lease table")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, path := leaseInPath(r)
		if _, ok := leases.Lookup(token, time.Now()); !ok {
			refuse(w, http.StatusUnauthorized, "authentication_error", "this entrance takes a session's lease in its address, and this request carries none that is live")
			return
		}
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
		lease, ok := leases.Lookup(token, time.Now())
		if !ok {
			refuse(w, http.StatusUnauthorized, "authentication_error", "the lease ended before the request arrived")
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
		own, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !codex && strings.TrimSpace(own) == "" {
			// The entrance never adds a login: Claude Code brings its own.
			refuse(w, http.StatusUnauthorized, "authentication_error", "a Claude model needs Claude Code's own login on the request")
			return
		}
		out := withoutKeyPrefix(r.Clone(context.WithValue(r.Context(), leaseKey{}, lease)), path)
		out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		out.Header.Set("x-api-key", key) // for codex: routing only; the Anthropic engine drops it before sending
		next.ServeHTTP(w, out)
	}), nil
}

// leaseInPath is the lease token in r's address and the path after it, or "" and the path as it is when the
// address does not start with the plain /l/<token>/ prefix.
func leaseInPath(r *http.Request) (token, path string) {
	escaped := r.URL.EscapedPath()
	rest, ok := strings.CutPrefix(escaped, leasePathPrefix)
	if !ok {
		return "", r.URL.Path
	}
	token, after, _ := strings.Cut(rest, "/")
	return token, "/" + after
}

// bodyDeadline is how long a request's body may take to arrive through the entrance.
const bodyDeadline = time.Minute

// presentedToken is the lease token a request carries, as a Bearer token or as x-api-key.
func presentedToken(r *http.Request) string {
	if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return bearer
	}
	return r.Header.Get("x-api-key")
}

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

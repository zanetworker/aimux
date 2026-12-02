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

// The sandbox entrance: what a sandboxed session reaches instead of a provider. It takes only a lease's token,
// checked before any of the body is read, and puts in what the session must never hold: the owner's login for
// Anthropic and the proxy key for Codex. Who the caller is comes from the lease (leaseOf), so a sandbox cannot
// write ledger lines for another session or another place.

const oauthBeta = "oauth-2025-04-20"

type leaseKey struct{}

// leaseOf is the lease a request came in with through the entrance.
func leaseOf(r *http.Request) (Lease, bool) {
	l, ok := r.Context().Value(leaseKey{}).(Lease)
	return l, ok
}

// NewEntrance is next (the proxy's handler) behind the sandbox entrance. key is the proxy key and login gives
// the owner's login; neither may be missing, or the entrance would run open or forward with nothing.
func NewEntrance(next http.Handler, leases *Leases, key string, login func() (string, error)) (http.Handler, error) {
	switch {
	case key == "":
		return nil, errors.New("the sandbox entrance needs the proxy key")
	case leases == nil:
		return nil, errors.New("the sandbox entrance needs a lease table")
	case login == nil:
		return nil, errors.New("the sandbox entrance needs the owner's login")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lease, ok := leases.Lookup(presentedToken(r), time.Now())
		if !ok {
			refuse(w, http.StatusUnauthorized, "authentication_error", "this entrance takes a session's lease, and this request carries none that is live")
			return
		}
		body, ok := readBody(w, r)
		if !ok {
			return
		}
		if named := namedSession(r, body); named != "" && named != lease.Session {
			refuse(w, http.StatusForbidden, "permission_error", "a lease speaks for its own session only")
			return
		}
		token, err := login()
		if err != nil || token == "" {
			writeError(w, http.StatusServiceUnavailable, "api_error", "the owner's login could not be read on the host")
			return
		}
		out := r.Clone(context.WithValue(r.Context(), leaseKey{}, lease))
		out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		out.Header.Set("Authorization", "Bearer "+token)
		out.Header.Set("x-api-key", key)
		out.Header.Set("anthropic-beta", withBeta(r.Header.Values("anthropic-beta"), oauthBeta))
		next.ServeHTTP(w, out)
	}), nil
}

// presentedToken is the lease token a request carries, as a Bearer token or as x-api-key.
func presentedToken(r *http.Request) string {
	if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return bearer
	}
	return r.Header.Get("x-api-key")
}

// namedSession is the session a request names, in its metadata or its session header; "" when it names none.
func namedSession(r *http.Request, body []byte) string {
	var request struct {
		Metadata json.RawMessage `json:"metadata"`
	}
	if json.Unmarshal(body, &request) == nil && len(request.Metadata) > 0 {
		if id := metadataSessionID(request.Metadata); id != "" {
			return id
		}
	}
	return r.Header.Get(sessionHeader)
}

// withBeta is the anthropic-beta values as one list, with beta added once.
func withBeta(values []string, beta string) string {
	var list []string
	for _, v := range values {
		for _, b := range strings.Split(v, ",") {
			if b = strings.TrimSpace(b); b != "" && b != beta {
				list = append(list, b)
			}
		}
	}
	return strings.Join(append(list, beta), ",")
}

// refuse answers and closes the connection, so a caller without a lease cannot keep it open.
func refuse(w http.ResponseWriter, status int, kind, message string) {
	w.Header().Set("Connection", "close")
	writeError(w, status, kind, message)
}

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
		token := presentedToken(r)
		if _, ok := leases.Lookup(token, time.Now()); !ok {
			refuse(w, http.StatusUnauthorized, "authentication_error", "this entrance takes a session's lease, and this request carries none that is live")
			return
		}
		// Only the model routes: a lease is for metered model calls, not for whatever else the proxy passes on.
		if r.Method != http.MethodPost || (r.URL.Path != "/v1/messages" && r.URL.Path != "/v1/messages/count_tokens") {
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
			// Nothing is added to a body that is not a request: a later reader must not choose its credential.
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
		out := r.Clone(context.WithValue(r.Context(), leaseKey{}, lease))
		out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		out.Header.Del("Authorization")
		out.Header.Set("x-api-key", key)
		if !codex {
			// The owner's login is read only for a call that goes to Anthropic.
			login, err := login()
			if err != nil || login == "" {
				writeError(w, http.StatusServiceUnavailable, "api_error", "the owner's login could not be read on the host")
				return
			}
			out.Header.Set("Authorization", "Bearer "+login)
			out.Header.Set("anthropic-beta", withBeta(r.Header.Values("anthropic-beta"), oauthBeta))
		}
		next.ServeHTTP(w, out)
	}), nil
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

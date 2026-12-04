package modelproxy

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

// LeaseAPI is the lease protocol this proxy speaks: 2 is leases renewed and ended by their token; 3 is the lease
// read from the X-Aimux-Lease header instead of the address. A client checks
// it in the put's answer, so a proxy a build behind is found before a turn starts.
const LeaseAPI = 3

// maxLeaseBody bounds a lease request.
const maxLeaseBody = 4 << 10

// LeaseControl is the API a launcher uses on the proxy's control socket: put a session's lease with the token it
// made (NewLeaseToken), and put it again after the proxy restarted; renew it and end it by its token, so a stale
// holder cannot touch the lease that replaced its own. It is served only on a socket only this user can reach; answers and
// errors never carry another session's token.
func LeaseControl(leases *Leases) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/leases", func(w http.ResponseWriter, r *http.Request) {
		var put struct {
			Lease
			Token string `json:"token"`
			// Again: the holder puts its lease back after the proxy lost it; refused over a newer lease.
			Again bool `json:"again,omitempty"`
		}
		decoder := json.NewDecoder(io.LimitReader(r.Body, maxLeaseBody))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&put); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "the body is not a lease")
			return
		}
		at := time.Now()
		putLease := leases.Put
		if put.Again {
			putLease = leases.PutAgain
		}
		if err := putLease(put.Lease, put.Token, at); err != nil {
			if errors.Is(err, ErrLeaseReplaced) {
				writeError(w, http.StatusConflict, "lease_replaced", err.Error())
				return
			}
			writeError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		_ = writeJSON(w, http.StatusOK, map[string]any{"expires": at.Add(LeaseTTL).UTC(), "api": LeaseAPI})
	})
	// The token is named in the body, never in the path, where a log could keep it.
	tokenOf := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		var body struct {
			Token string `json:"token"`
		}
		decoder := json.NewDecoder(io.LimitReader(r.Body, maxLeaseBody))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&body); err != nil || body.Token == "" {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "the body names no lease token")
			return "", false
		}
		return body.Token, true
	}
	mux.HandleFunc("POST /v1/leases/renew", func(w http.ResponseWriter, r *http.Request) {
		token, ok := tokenOf(w, r)
		if !ok {
			return
		}
		if err := leases.RenewToken(token, time.Now()); errors.Is(err, ErrUnknownLease) {
			writeError(w, http.StatusNotFound, "not_found_error", "no live lease holds this token")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/leases/end", func(w http.ResponseWriter, r *http.Request) {
		token, ok := tokenOf(w, r)
		if !ok {
			return
		}
		leases.DeleteToken(token)
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

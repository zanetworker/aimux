package modelproxy

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

// maxLeaseBody bounds a lease request.
const maxLeaseBody = 4 << 10

// LeaseControl is the API a launcher uses on the proxy's control socket: put a session's lease with the token it
// made (NewLeaseToken), and put it again after the proxy restarted; renew it while the session runs; end it. It is served only on a socket only this user can reach; answers and
// errors never carry another session's token.
func LeaseControl(leases *Leases) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/leases", func(w http.ResponseWriter, r *http.Request) {
		var put struct {
			Lease
			Token string `json:"token"`
		}
		decoder := json.NewDecoder(io.LimitReader(r.Body, maxLeaseBody))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&put); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "the body is not a lease")
			return
		}
		at := time.Now()
		if err := leases.Put(put.Lease, put.Token, at); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		_ = writeJSON(w, http.StatusOK, map[string]any{"expires": at.Add(LeaseTTL).UTC()})
	})
	mux.HandleFunc("POST /v1/leases/{session}/renew", func(w http.ResponseWriter, r *http.Request) {
		if err := leases.Renew(r.PathValue("session"), time.Now()); errors.Is(err, ErrUnknownLease) {
			writeError(w, http.StatusNotFound, "not_found_error", "no lease for this session")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /v1/leases/{session}", func(w http.ResponseWriter, r *http.Request) {
		leases.Delete(r.PathValue("session"))
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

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

// LeaseControl is the API a launcher uses on the proxy's control socket: put a session's lease and get its token,
// renew it while the session runs, end it. It is served only on a socket only this user can reach; answers and
// errors never carry another session's token.
func LeaseControl(leases *Leases) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/leases", func(w http.ResponseWriter, r *http.Request) {
		var l Lease
		decoder := json.NewDecoder(io.LimitReader(r.Body, maxLeaseBody))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&l); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "the body is not a lease")
			return
		}
		at := time.Now()
		token, err := leases.Put(l, at)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		_ = writeJSON(w, http.StatusOK, map[string]any{"token": token, "expires": at.Add(LeaseTTL).UTC()})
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

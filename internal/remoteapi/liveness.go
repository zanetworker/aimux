package remoteapi

import (
	"net/http"
	"strings"
	"time"
)

// LivenessPath is the keyless liveness answer of the tailnet listener, outside /v1 and its contract: which program
// listens, its build and when it started, for this machine's own readers (aimux status and the System screens). It
// answers only a GET this machine sends straight to the listener (see directLoopback); every other request on the
// path goes through the tailnet chain as before.
const LivenessPath = "/healthz"

// LivenessService is Liveness.Service, what tells remote serve from another program on its port.
const LivenessService = "aimux-remote-serve"

// Liveness is the answer on LivenessPath. Counts and names of nothing else: no login, no capability, no session.
type Liveness struct {
	Service   string    `json:"service"` // always LivenessService
	Status    string    `json:"status"`  // always "ok": a serve that answers serves
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
}

// withLiveness answers LivenessPath for a direct loopback request and hands everything else to next.
func (a *API) withLiveness(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != LivenessPath || !directLoopback(r) {
			next.ServeHTTP(w, r)
			return
		}
		writeJSON(w, http.StatusOK, Liveness{Service: LivenessService, Status: "ok", Version: a.Version, StartedAt: a.StartedAt})
	})
}

// directLoopback reports whether r comes from this machine straight to the listener: a loopback peer naming a
// loopback Host, with nothing tailscale serve or another proxy adds (Tailscale-* identity headers, forwarding
// headers) and nothing a web page sends (Origin, a cross-site fetch). A tailnet request always arrives through
// tailscale serve, so it never passes.
func directLoopback(r *http.Request) bool {
	if !fromLoopback(r.RemoteAddr) || r.Header.Get("Origin") != "" || !fromOwnPage(r) {
		return false
	}
	switch normalizeHost(r.Host) {
	case "127.0.0.1", "localhost", "[::1]", "::1":
	default:
		return false
	}
	for name := range r.Header {
		if strings.HasPrefix(name, "Tailscale-") || strings.HasPrefix(name, "X-Forwarded-") || name == "Forwarded" {
			return false
		}
	}
	return true
}

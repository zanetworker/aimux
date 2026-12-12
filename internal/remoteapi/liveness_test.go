package remoteapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// livenessRequest is GET /healthz as aimux status sends it: straight to the loopback listener, no tailnet headers.
func livenessRequest() *http.Request {
	r := httptest.NewRequest(http.MethodGet, LivenessPath, nil)
	r.Host = "127.0.0.1:7382"
	r.RemoteAddr = "127.0.0.1:50000"
	return r
}

func TestLiveness_AnswersThisMachineWithoutALogin(t *testing.T) {
	started := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	a := &API{Version: "v0.15.0-200-gabc1234", StartedAt: started}
	h := a.Handler([]string{"me@example.com"}, []string{"mac.tail1.ts.net"})
	for _, host := range []string{"127.0.0.1:7382", "localhost:7382", "[::1]:7382", "127.0.0.1"} {
		r := livenessRequest()
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("Host %q: status %d, want 200 (body %q)", host, w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("Host %q: Content-Type %q", host, ct)
		}
		var got Liveness
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		want := Liveness{Service: "aimux-remote-serve", Status: "ok", Version: "v0.15.0-200-gabc1234", StartedAt: started}
		if got != want {
			t.Fatalf("Host %q: liveness %+v, want %+v", host, got, want)
		}
		// Only what status needs: never who is allowed, the capabilities or anything of a session.
		var fields map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &fields)
		if len(fields) != 4 {
			t.Errorf("Host %q: fields %v, want service, status, version and started_at only", host, fields)
		}
	}
}

// Anything that is not this machine asking directly goes to the tailnet chain as before, which refuses it.
func TestLiveness_OnlyForDirectLoopbackRequests(t *testing.T) {
	a := &API{Version: "v0.15.0-200-gabc1234", StartedAt: time.Now()}
	h := a.Handler([]string{"me@example.com"}, []string{"mac.tail1.ts.net"})
	cases := map[string]func(r *http.Request){
		"through tailscale serve": func(r *http.Request) {
			r.Host = "mac.tail1.ts.net"
			r.Header.Set("Tailscale-User-Login", "me@example.com")
		},
		"a tailnet identity":         func(r *http.Request) { r.Header.Set("Tailscale-User-Login", "me@example.com") },
		"a tagged node via serve":    func(r *http.Request) { r.Header.Set("Tailscale-Headers-Info", "https://tailscale.com/s/serve-headers") },
		"forwarded":                  func(r *http.Request) { r.Header.Set("X-Forwarded-For", "100.64.1.2") },
		"forwarded, standard header": func(r *http.Request) { r.Header.Set("Forwarded", "for=100.64.1.2") },
		"a web page":                 func(r *http.Request) { r.Header.Set("Origin", "https://127.0.0.1:7382") },
		"a cross-site fetch":         func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"another Host (rebinding)":   func(r *http.Request) { r.Host = "evil.example:7382" },
		"not from this machine":      func(r *http.Request) { r.RemoteAddr = "100.64.1.2:50000" },
		"a POST":                     func(r *http.Request) { r.Method = http.MethodPost },
		"another path":               func(r *http.Request) { r.URL.Path = "/healthz/" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			r := livenessRequest()
			change(r)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code == http.StatusOK || strings.Contains(w.Body.String(), "aimux-remote-serve") {
				t.Fatalf("status %d, body %q: want the tailnet chain's refusal", w.Code, w.Body.String())
			}
		})
	}
}

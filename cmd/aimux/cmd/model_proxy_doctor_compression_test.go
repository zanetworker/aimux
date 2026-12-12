package cmd

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/ledger/index"
	"github.com/zanetworker/aimux/internal/modelproxy"
)

func findingOf(t *testing.T, report controller.ProxyReport, id string) controller.ProxyFinding {
	t.Helper()
	for _, f := range report.Findings {
		if f.ID == id {
			return f
		}
	}
	t.Fatalf("no %s finding in %+v", id, report.Findings)
	return controller.ProxyFinding{}
}

// Doctor reads how large requests went out from the ledger, and which upstream refused compression from the
// keyed health answer.
func TestProxyDoctor_Compression(t *testing.T) {
	now := time.Now().UTC()
	home := t.TempDir()
	w, err := ledger.OpenWriter(filepath.Join(home, ".aimux", "ledger"), "model-proxy")
	if err != nil {
		t.Fatal(err)
	}
	w.Write(ledger.Line{Kind: ledger.KindModelCall, Session: "s", Agent: ledger.AgentRoot, Turn: "1", Call: "m1",
		At: now.Add(-10 * time.Minute), Engine: "anthropic", Outcome: ledger.OutcomeOK,
		RequestBytes: 2_000_000, RequestSentBytes: 1_000_000, Compression: "compressed"})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	refused := now.Add(-5 * time.Minute)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(modelproxy.Liveness{
				Service: modelproxy.LivenessService, Status: "ok", StartedAt: now.Add(-time.Hour), Engines: []string{"codex", "anthropic"},
				Proof: modelproxy.LivenessProof(envTestKey, r.URL.Query().Get("challenge"), listenerPort(r)),
			})
		case "/health":
			if r.Header.Get("x-api-key") != envTestKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(modelproxy.Health{Status: "ok", Compression: []modelproxy.CompressionHealth{
				{Engine: "anthropic"}, {Engine: "vertex", RefusedAt: refused}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	_, portText, _ := net.SplitHostPort(server.Listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	deps := doctorDeps{key: testKey, home: home, cliBuild: "v0", now: func() time.Time { return now }, getenv: func(string) string { return "" }}

	report, err := proxyDoctorReport(context.Background(), port, deps, false)
	if err != nil {
		t.Fatal(err)
	}
	if f := findingOf(t, report, "compression"); f.Level != controller.FindingWarn || !strings.HasPrefix(f.Detail, "vertex refused a compressed request at "+refused.Format("15:04")) {
		t.Errorf("finding %+v; want a warning naming vertex's refusal", f)
	}

	// Nothing answers: no refusals to read, so the ledger alone speaks.
	report, err = proxyDoctorReport(context.Background(), 1, deps, false)
	if err != nil {
		t.Fatal(err)
	}
	if f := findingOf(t, report, "compression"); f.Level != controller.FindingOK || !strings.Contains(f.Detail, "1 of 1 went compressed, to 50% of their size") {
		t.Errorf("finding %+v; want the ledger's count", f)
	}

	// An index that cannot be opened: the check says it could not be made.
	broken := t.TempDir()
	if err := os.MkdirAll(filepath.Join(broken, ".aimux", "ledger", index.Name), 0o700); err != nil {
		t.Fatal(err)
	}
	deps.home = broken
	report, err = proxyDoctorReport(context.Background(), 1, deps, false)
	if err != nil {
		t.Fatal(err)
	}
	if f := findingOf(t, report, "compression"); !strings.Contains(f.Detail, "could not be checked") {
		t.Errorf("finding %+v; want that the check could not be made", f)
	}
}

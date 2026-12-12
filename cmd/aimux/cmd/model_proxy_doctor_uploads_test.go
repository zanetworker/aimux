package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/ledger/index"
)

func uploadsFinding(t *testing.T, report controller.ProxyReport) controller.ProxyFinding {
	t.Helper()
	for _, f := range report.Findings {
		if f.ID == "uploads" {
			return f
		}
	}
	t.Fatalf("no uploads finding in %+v", report.Findings)
	return controller.ProxyFinding{}
}

// Doctor reads how long requests took to go out from the ledger, and says so when it cannot.
func TestProxyDoctor_Uploads(t *testing.T) {
	now := time.Now().UTC()
	home := t.TempDir()
	dir := filepath.Join(home, ".aimux", "ledger")
	w, err := ledger.OpenWriter(dir, "model-proxy")
	if err != nil {
		t.Fatal(err)
	}
	upload := int64(27_400)
	w.Write(ledger.Line{Kind: ledger.KindModelCall, Session: "54c6c510-8c95-449c-bd55-f2c771073d63", Agent: ledger.AgentRoot, Turn: "1",
		Call: "m1", At: now.Add(-10 * time.Minute), Engine: "anthropic", Outcome: ledger.OutcomeOK,
		RequestBytes: 50_100_000, Images: 178, UploadMillis: &upload})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	deps := doctorDeps{key: testKey, home: home, cliBuild: "v0", now: func() time.Time { return now }, getenv: func(string) string { return "" }}
	report, err := proxyDoctorReport(context.Background(), 1, deps, false)
	if err != nil {
		t.Fatal(err)
	}
	if f := uploadsFinding(t, report); f.Level != controller.FindingWarn || !strings.Contains(f.Detail, "uploaded in 27.4s") {
		t.Errorf("finding %+v; want a warning naming the 27.4s upload", f)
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
	if f := uploadsFinding(t, report); f.Level != controller.FindingWarn || !strings.Contains(f.Detail, "could not be checked") {
		t.Errorf("finding %+v; want a warning that the check could not be made", f)
	}
}

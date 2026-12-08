package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/parts"
)

// The listener that publishes the budgets is the installed proxy: its job file's port, else the stable one.
func TestPublishesBudgets(t *testing.T) {
	home := t.TempDir()
	if !publishesBudgets(home, modelproxy.StablePort) || publishesBudgets(home, 7999) {
		t.Fatal("with no job file, only the stable port publishes")
	}
	job := filepath.Join(home, "Library", "LaunchAgents", parts.MustService("model-proxy").Label+".plist")
	if err := os.MkdirAll(filepath.Dir(job), 0o700); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>ProgramArguments</key><array>` +
		`<string>/x/aimux</string><string>model</string><string>proxy</string><string>serve</string><string>--port</string><string>7999</string></array></dict></plist>`
	if err := os.WriteFile(job, []byte(plist), 0o600); err != nil {
		t.Fatal(err)
	}
	if !publishesBudgets(home, 7999) || publishesBudgets(home, modelproxy.StablePort) {
		t.Fatal("the installed port publishes, the stable one then does not")
	}
}

// No ledger loses every call: every report says so, published or not.
func TestLedgerLoss_NoLedger(t *testing.T) {
	loss := newLedgerLoss(nil)
	for report := 1; report <= 2; report++ {
		if !loss.lost() {
			t.Fatalf("no ledger, report %d: every report must say calls are lost", report)
		}
		loss.published()
	}
}

// A loss stays pending until a report saying so is published: when the report
// cannot be written, the next one still says calls were lost.
func TestLedgerLoss_PendingUntilPublished(t *testing.T) {
	w, err := ledger.OpenWriter(filepath.Join(t.TempDir(), "ledger"), "model-proxy")
	if err != nil {
		t.Fatal(err)
	}
	loss := newLedgerLoss(w)
	_ = w.Close()
	w.Write(ledger.Line{Kind: ledger.KindModelCall}) // after Close: counted as failed
	if !loss.lost() {
		t.Fatal("a failed write was not reported")
	}
	// The report saying so was not written: the loss is still pending.
	if !loss.lost() {
		t.Fatal("a loss whose report was never published was forgotten")
	}
	loss.published()
	if loss.lost() {
		t.Fatal("a published loss was reported again")
	}
	// A failure between the check and the publish is not acknowledged by it.
	w.Write(ledger.Line{Kind: ledger.KindModelCall})
	loss.published()
	if !loss.lost() {
		t.Fatal("a failure after the last check was acknowledged without being reported")
	}
}

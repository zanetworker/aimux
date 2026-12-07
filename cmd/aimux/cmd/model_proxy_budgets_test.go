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

// Calls are lost when the proxy has no ledger, or its ledger failed a write.
func TestLedgerLost(t *testing.T) {
	if !ledgerLost(nil) {
		t.Fatal("no ledger is not lost")
	}
	w, err := ledger.OpenWriter(filepath.Join(t.TempDir(), "ledger"), "model-proxy")
	if err != nil {
		t.Fatal(err)
	}
	if ledgerLost(w) {
		t.Fatal("a ledger that wrote everything is lost")
	}
	_ = w.Close()
	w.Write(ledger.Line{Kind: ledger.KindModelCall}) // after Close: counted as failed
	if !ledgerLost(w) {
		t.Fatal("a failed write is not lost")
	}
}

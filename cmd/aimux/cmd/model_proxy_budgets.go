package cmd

import (
	"path/filepath"

	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/parts"
)

// publishesBudgets says whether the listener on port writes ~/.aimux/budgets.json: the installed proxy (its job
// file's port, the stable port when there is none). One publisher, so an older reading never overwrites a newer.
func publishesBudgets(home string, port int) bool {
	job := filepath.Join(home, "Library", "LaunchAgents", parts.MustService("model-proxy").Label+".plist")
	return port == parts.InstalledProxyPort(job, modelproxy.StablePort)
}

// ledgerLost says the proxy is losing calls its ledger should hold: it has none, or one failed a write.
func ledgerLost(w *ledger.Writer) bool {
	return w == nil || w.Stats().Failed > 0
}

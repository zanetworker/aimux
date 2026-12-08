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

// ledgerLoss tells the budgets publisher whether the proxy lost calls its last published report did not
// show: it has no ledger, or a write failed since. A loss stays pending until a report saying so is written
// (published), so a report that fails to write cannot swallow it. Used from the publisher's goroutine only.
type ledgerLoss struct {
	w           *ledger.Writer
	seen, shown uint64
}

func newLedgerLoss(w *ledger.Writer) *ledgerLoss { return &ledgerLoss{w: w} }

// lost says whether there are failures no published report has shown, and remembers how many it saw.
func (l *ledgerLoss) lost() bool {
	if l.w == nil {
		return true
	}
	l.seen = l.w.Stats().Failed
	return l.seen > l.shown
}

// published records that the report built after the last lost() was written: the failures it saw are shown.
func (l *ledgerLoss) published() { l.shown = l.seen }

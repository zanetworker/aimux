package cmd

import (
	"testing"

	"github.com/zanetworker/aimux/internal/controller"
)

func TestNeedsYouNote_SaysWhereToLookWithoutALink(t *testing.T) {
	items := []controller.NeedsYou{{Text: "sandbox dev-1 is in Error"}}
	if _, body := needsYouNote(items, "", true); body != "sandbox dev-1 is in Error · System view: M in aimux" {
		t.Errorf("no link: %q", body)
	}
	if _, body := needsYouNote(items, "http://127.0.0.1:3000/#system", true); body != "sandbox dev-1 is in Error" {
		t.Errorf("with a link: %q", body)
	}
	// A dashboard, but nothing that can make a note open it: the note says where to look.
	if _, body := needsYouNote(items, "http://127.0.0.1:3000/#system", false); body != "sandbox dev-1 is in Error · System view: M in aimux" {
		t.Errorf("link but no terminal-notifier: %q", body)
	}
}

// A part that could not be read hides its needs-you items, so the reading must not be recorded as what is
// there: a budget past its warning would drop out of the seen list and be notified again once it reads.
func TestNeedsYouOverview_APartUnreadIsNoReading(t *testing.T) {
	warn := controller.BudgetState{Engine: "vertex", State: controller.BudgetWarn, Share: 0.85, Limit: 300, Spent: 255}
	if o, err := needsYouOverview(controller.SystemSnapshot{Budgets: []controller.BudgetState{warn}}); err != nil || len(o.NeedsYou) != 1 {
		t.Fatalf("a full reading: %v, %+v", err, o.NeedsYou)
	}
	for _, snap := range []controller.SystemSnapshot{{BudgetsErr: "ledger locked"}, {DoctorErr: "no answer"}, {FindingsErr: "index"}} {
		if _, err := needsYouOverview(snap); err == nil {
			t.Errorf("%+v: taken as a reading", snap)
		}
	}
}

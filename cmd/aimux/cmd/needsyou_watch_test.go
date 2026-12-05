package cmd

import (
	"testing"

	"github.com/zanetworker/aimux/internal/controller"
)

func TestNeedsYouNote_SaysWhereToLookWithoutALink(t *testing.T) {
	items := []controller.NeedsYou{{Text: "sandbox dev-1 is in Error"}}
	if _, body := needsYouNote(items, ""); body != "sandbox dev-1 is in Error · System view: M in aimux" {
		t.Errorf("no link: %q", body)
	}
	if _, body := needsYouNote(items, "http://127.0.0.1:3000/#system"); body != "sandbox dev-1 is in Error" {
		t.Errorf("with a link: %q", body)
	}
}

package remoteapp

import (
	"path/filepath"
	"testing"

	"github.com/zanetworker/aimux/internal/catalog"
	"github.com/zanetworker/aimux/internal/provider"
	"github.com/zanetworker/aimux/internal/search"
)

// Remote serve's session context reads the local Claude Code store (its
// transcript folder is the eligibility root), keeps grants under ~/.aimux
// and searches with the keyword-only reader.
func TestBuildSessionContext(t *testing.T) {
	home := t.TempDir()
	projects := filepath.Join(home, ".claude", "projects")
	ps := []catalog.Provider{{Store: &provider.Claude{ProjectsDir: projects}}}
	svc := buildSessionContext(home, ps, &search.Service{DBPath: filepath.Join(home, "x.db")})
	if svc == nil {
		t.Fatal("no service with a Claude store")
	}
	if svc.Root != projects || svc.Grants.Path != filepath.Join(home, ".aimux", "session-shares.json") {
		t.Fatalf("root %q grants %q", svc.Root, svc.Grants.Path)
	}
	if svc.Tail == nil || svc.Scanner == nil || svc.Sessions == nil || svc.Search == nil {
		t.Fatalf("service %+v is missing a part", svc)
	}
	if buildSessionContext(home, nil, nil) != nil {
		t.Fatal("a service without a Claude store")
	}
}

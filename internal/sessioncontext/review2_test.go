package sessioncontext

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/history"
)

// One alias bound to two folders in the file is refused: Match would
// share both under one name.
func TestGrants_LoadRefusesConflictingAliases(t *testing.T) {
	s := newGrantStore(t)
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"projects":[{"alias":"a","path":"/w/a"},{"alias":"a","path":"/w/secret"}]}`
	if err := os.WriteFile(s.Path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err == nil {
		t.Fatal("conflicting aliases loaded")
	}
}

// Visibility comes from the strict metadata read itself: a session the
// discovery saw as visible but whose sidecar now says hidden is left out.
func TestCatalog_HiddenInTheStrictReadIsLeftOut(t *testing.T) {
	r := newRig(t)
	p := r.session("aaaa-1", "/w/aimux", nil, chat("q", "a"))
	_ = r.grants.ShareProject("aimux", "/w/aimux")
	discover := r.svc.Sessions
	r.svc.Sessions = func(ctx context.Context) ([]history.Session, error) {
		all, err := discover(ctx)
		// Hidden after discovery read it, before the strict read.
		_ = history.UpdateMeta(p, func(m *history.Meta) { m.Hidden = true })
		return all, err
	}
	if got, _ := r.svc.Catalog(context.Background(), "wingman", "", 10); len(got) != 0 {
		t.Fatalf("a hidden session is listed: %+v", got)
	}
}

// Authorization values with surrounding whitespace are registered too.
func TestScan_AuthorizationEnvValueWithWhitespace(t *testing.T) {
	cred := base64.StdEncoding.EncodeToString([]byte("svcuser:SYNTHpassword88"))
	sc := NewScanner([]string{"SERVICE_AUTHORIZATION=  Basic " + cred + "\n"})
	for _, text := range []string{"cred " + cred, "pw SYNTHpassword88"} {
		if reason, _ := sc.Scan(text); reason == "" {
			t.Errorf("Scan(%q) passed", text)
		}
	}
}

// In an explicit Authorization header, any long bearer value counts, even
// one of lowercase letters only; in prose such a word does not.
func TestScan_HeaderBearerLowercase(t *testing.T) {
	sc := NewScanner(nil)
	tok := strings.Repeat("abcdefgh", 4)
	for _, text := range []string{"Authorization: Bearer " + tok, `"authorization": "bearer ` + tok + `"`} {
		if reason, _ := sc.Scan(text); reason == "" {
			t.Errorf("Scan(%q) passed", text)
		}
	}
	if reason, _ := sc.Scan("the bearer " + tok); reason != "" {
		t.Errorf("prose blocked: %q", reason)
	}
}

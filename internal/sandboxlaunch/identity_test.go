package sandboxlaunch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/errcode"
)

// identityRig is a sandbox the gateway lists Ready with the given live id.
func identityRig(liveID string) *fakeRunner {
	return &fakeRunner{respond: func(argv []string) (string, error) {
		switch argv[3] + " " + argv[4] {
		case "sandbox list":
			return listHeader + "aimux-work-readonly  2026-12-10 16:11:22  Ready\n", nil
		case "sandbox get":
			return `{"id":"` + liveID + `","name":"aimux-work-readonly"}`, nil
		}
		return "", nil
	}}
}

func idFile(dir string) string { return filepath.Join(dir, "aimux-work-readonly.id") }

// Ensure records the id of a sandbox it creates, read from the gateway.
func TestCLIEnsure_CreateRecordsSandboxID(t *testing.T) {
	dir := t.TempDir()
	lists := 0
	f := &fakeRunner{respond: func(argv []string) (string, error) {
		switch argv[3] + " " + argv[4] {
		case "sandbox list":
			lists++
			if lists == 1 {
				return listHeader, nil
			}
			return listHeader + "aimux-work-readonly  2026-12-16 10:00:00  Ready\n", nil
		case "sandbox create", "sandbox get":
			return `{"id":"new-id"}`, nil
		}
		return "", nil
	}}
	if err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:one")); err != nil {
		t.Fatal(err)
	}
	want := []string{"openshell", "-g", "local", "sandbox", "get", "-o", "json", "aimux-work-readonly"}
	if got := f.call("sandbox get"); !slices.Equal(got, want) {
		t.Fatalf("get = %q", got)
	}
	if b, err := os.ReadFile(idFile(dir)); err != nil || string(b) != "new-id" { //nolint:gosec // G304: test temp dir
		t.Fatalf("id file %q %v", b, err)
	}
	if st, _ := os.Stat(idFile(dir)); st.Mode().Perm() != 0o600 {
		t.Fatalf("id file mode %v", st.Mode().Perm())
	}
}

// The sandbox aimux made, with the policy it set: nothing to change.
func TestCLIEnsure_SameSandboxTrusted(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{"aimux-work-readonly.id": "sb-own", "aimux-work-readonly.digest": "sha256:one"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := identityRig("sb-own")
	if err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:one")); err != nil {
		t.Fatal(err)
	}
	if f.call("policy set") != nil {
		t.Fatal("set the policy of an unchanged sandbox")
	}
}

// A sandbox recreated under the same name outside aimux is refused: its
// policy and image were never checked, so no turn or transcript goes in,
// and aimux deletes nothing it did not make.
func TestCLIEnsure_RecreatedOutsideAimuxRefused(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{"aimux-work-readonly.id": "sb-own", "aimux-work-readonly.digest": "sha256:one"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := identityRig("sb-foreign")
	err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:one"))
	if !errors.Is(err, ErrSandboxReplaced) || !strings.Contains(err.Error(), "openshell -g local sandbox delete aimux-work-readonly") {
		t.Fatalf("err %v, want ErrSandboxReplaced naming the delete command", err)
	}
	for _, verb := range []string{"policy set", "sandbox delete", "sandbox create", "sandbox provider"} {
		if f.call(verb) != nil {
			t.Fatalf("ran %s on a foreign sandbox", verb)
		}
	}
	if b, _ := os.ReadFile(idFile(dir)); string(b) != "sb-own" { //nolint:gosec // G304: test temp dir
		t.Fatalf("id file rewritten to %q", b)
	}
}

// A sandbox from before ids were recorded is adopted once: its id is
// recorded and Ensure goes on as before.
func TestCLIEnsure_UnrecordedSandboxAdopted(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "aimux-work-readonly.digest"), []byte("sha256:one"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := identityRig("sb-old")
	if err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:one")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(idFile(dir)); string(b) != "sb-old" { //nolint:gosec // G304: test temp dir
		t.Fatalf("id file %q", b)
	}
}

// An identity the gateway will not give, or gives garbled, is an error.
func TestCLIEnsure_IdentityUnreadable(t *testing.T) {
	for name, answer := range map[string]struct {
		out string
		err error
	}{
		"get fails": {"", errExit},
		"not json":  {"Sandbox: x", nil},
		"empty id":  {`{"id":""}`, nil},
	} {
		f := &fakeRunner{noDefaultID: true, respond: func(argv []string) (string, error) {
			switch argv[3] + " " + argv[4] {
			case "sandbox list":
				return listHeader + "aimux-work-readonly  2026-12-10 16:11:22  Ready\n", nil
			case "sandbox get":
				return answer.out, answer.err
			}
			return "", nil
		}}
		if err := newTestCLI(f, t.TempDir()).Ensure(context.Background(), compiled("sha256:one")); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Replacing a dead sandbox forgets its recorded id with its digest.
func TestCLIEnsure_ReplaceDeadForgetsID(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(idFile(dir), []byte("sb-dead"), 0o600); err != nil {
		t.Fatal(err)
	}
	lists := 0
	f := &fakeRunner{respond: func(argv []string) (string, error) {
		switch argv[3] + " " + argv[4] {
		case "sandbox list":
			lists++
			switch lists {
			case 1:
				return listHeader + "aimux-work-readonly  2026-12-10 16:11:22  Error\n", nil
			case 2:
				return listHeader, nil
			}
			return listHeader + "aimux-work-readonly  2026-12-16 10:00:00  Ready\n", nil
		case "sandbox create":
			return `{"id":"sb-new"}`, nil
		case "sandbox get":
			if lists <= 1 {
				return `{"id":"sb-dead"}`, nil // the dead one, aimux's own
			}
			return `{"id":"sb-new"}`, nil
		}
		return "", nil
	}}
	if err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:one")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(idFile(dir)); string(b) != "sb-new" { //nolint:gosec // G304: test temp dir
		t.Fatalf("id file %q, want the new sandbox's", b)
	}
}

// The id recorded for a new sandbox is the one `sandbox create` returned: a
// sandbox swapped in between create and the identity read is refused.
func TestCLIEnsure_CreateBindsIDFromCreate(t *testing.T) {
	dir := t.TempDir()
	lists := 0
	f := &fakeRunner{respond: func(argv []string) (string, error) {
		switch argv[3] + " " + argv[4] {
		case "sandbox list":
			lists++
			if lists == 1 {
				return listHeader, nil
			}
			return listHeader + "aimux-work-readonly  2026-12-16 10:00:00  Ready\n", nil
		case "sandbox create":
			return `{"id":"created-id"}`, nil
		case "sandbox get":
			return `{"id":"swapped-id"}`, nil
		}
		return "", nil
	}}
	err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:one"))
	if !errors.Is(err, ErrSandboxReplaced) {
		t.Fatalf("err %v, want ErrSandboxReplaced", err)
	}
	// The created id is kept, so a retry still refuses the swapped sandbox.
	if b, _ := os.ReadFile(idFile(dir)); string(b) != "created-id" { //nolint:gosec // G304: test temp dir
		t.Fatalf("id file %q, want the created id", b)
	}
	if err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:one")); !errors.Is(err, ErrSandboxReplaced) {
		t.Fatalf("retry: %v, want ErrSandboxReplaced", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "aimux-work-readonly.digest")); err == nil {
		t.Fatal("recorded a digest for the swapped sandbox")
	}

	// A create answer without an id is an error too.
	f = &fakeRunner{noDefaultID: true, respond: func(argv []string) (string, error) {
		if argv[3]+" "+argv[4] == "sandbox list" {
			return listHeader, nil
		}
		return "", nil
	}}
	if err := newTestCLI(f, t.TempDir()).Ensure(context.Background(), compiled("sha256:one")); err == nil {
		t.Fatal("a create without an id was accepted")
	}
}

// A sandbox aimux creates again (after it was deleted by hand) replaces the
// stale recorded id.
func TestCLIEnsure_RecreateReplacesStaleID(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(idFile(dir), []byte("sb-deleted"), 0o600); err != nil {
		t.Fatal(err)
	}
	lists := 0
	f := &fakeRunner{respond: func(argv []string) (string, error) {
		switch argv[3] + " " + argv[4] {
		case "sandbox list":
			lists++
			if lists == 1 {
				return listHeader, nil
			}
			return listHeader + "aimux-work-readonly  2026-12-16 10:00:00  Ready\n", nil
		case "sandbox create", "sandbox get":
			return `{"id":"sb-new"}`, nil
		}
		return "", nil
	}}
	if err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:one")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(idFile(dir)); string(b) != "sb-new" { //nolint:gosec // G304: test temp dir
		t.Fatalf("id file %q", b)
	}
}

// An id record that cannot be read is an error, not a sandbox to adopt.
func TestCLIEnsure_UnreadableIDRecord(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(idFile(dir), 0o700); err != nil { // a folder where the file goes
		t.Fatal(err)
	}
	if err := newTestCLI(identityRig("sb-x"), dir).Ensure(context.Background(), compiled("sha256:one")); err == nil {
		t.Fatal("an unreadable id record was accepted")
	}
}

// The refusal carries a code, so a client shows how to recover.
func TestCLIEnsure_ReplacedIsCoded(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(idFile(dir), []byte("sb-own"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := newTestCLI(identityRig("sb-foreign"), dir).Ensure(context.Background(), compiled("sha256:one"))
	if e, ok := errcode.Of(err); !ok || e.Code != errcode.SandboxReplaced {
		t.Fatalf("err %v not coded %s", err, errcode.SandboxReplaced)
	}
}

// A dead sandbox is deleted only when it is the one aimux made.
func TestCLIEnsure_DeadForeignSandboxNotDeleted(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(idFile(dir), []byte("sb-own"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fakeRunner{respond: func(argv []string) (string, error) {
		switch argv[3] + " " + argv[4] {
		case "sandbox list":
			return listHeader + "aimux-work-readonly  2026-12-10 16:11:22  Error\n", nil
		case "sandbox get":
			return `{"id":"sb-foreign"}`, nil
		}
		return "", nil
	}}
	if err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:one")); !errors.Is(err, ErrSandboxReplaced) {
		t.Fatalf("err %v, want ErrSandboxReplaced", err)
	}
	if f.call("sandbox delete") != nil {
		t.Fatal("deleted a sandbox aimux did not make")
	}
	if b, _ := os.ReadFile(idFile(dir)); string(b) != "sb-own" { //nolint:gosec // G304: test temp dir
		t.Fatalf("id record %q", b)
	}
}

// A sandbox with no record of aimux at all (no id, digest or providers
// file) is not adopted.
func TestCLIEnsure_UnknownSandboxNotAdopted(t *testing.T) {
	dir := t.TempDir()
	f := identityRig("sb-stranger")
	if err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:one")); !errors.Is(err, ErrSandboxReplaced) {
		t.Fatalf("err %v, want ErrSandboxReplaced", err)
	}
	if _, err := os.Stat(idFile(dir)); err == nil {
		t.Fatal("recorded a stranger's sandbox")
	}
	if f.call("policy set") != nil {
		t.Fatal("set the policy of a stranger's sandbox")
	}
}

// Creating a sandbox drops the digest of the one before it, so a retry
// after a failed identity read sets the policy instead of trusting the old
// sandbox's digest.
func TestCLIEnsure_CreateDropsStaleDigest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "aimux-work-readonly.digest"), []byte("sha256:one"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, gets := false, 0
	f := &fakeRunner{respond: func(argv []string) (string, error) {
		switch argv[3] + " " + argv[4] {
		case "sandbox list":
			if !created {
				return listHeader, nil
			}
			return listHeader + "aimux-work-readonly  2026-12-16 10:00:00  Ready\n", nil
		case "sandbox create":
			created = true
			return `{"id":"sb-new"}`, nil
		case "sandbox get":
			gets++
			if gets == 1 {
				return "", errExit // the identity read fails once
			}
			return `{"id":"sb-new"}`, nil
		}
		return "", nil
	}}
	b := newTestCLI(f, dir)
	if err := b.Ensure(context.Background(), compiled("sha256:one")); err == nil {
		t.Fatal("a failed identity read succeeded")
	}
	if err := b.Ensure(context.Background(), compiled("sha256:one")); err != nil {
		t.Fatal(err)
	}
	if f.call("policy set") == nil {
		t.Fatal("the retry trusted the deleted sandbox's digest")
	}
}

// ownedDir is a records folder in which aimux created the profile and tool
// sandboxes the fake gateway answers for (id sb-1, its default).
func ownedDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"aimux-work-readonly", "aimux-tools"} {
		if err := os.WriteFile(filepath.Join(dir, name+".id"), []byte("sb-1"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// CheckOwned is the per-turn check: the live sandbox must have the recorded
// id; no record (Ensure always leaves one) is refused too.
func TestCLICheckOwned(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(idFile(dir), []byte("sb-own"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := newTestCLI(identityRig("sb-own"), dir).CheckOwned(context.Background(), "aimux-work-readonly"); err != nil {
		t.Fatalf("own sandbox: %v", err)
	}
	err := newTestCLI(identityRig("sb-foreign"), dir).CheckOwned(context.Background(), "aimux-work-readonly")
	if e, ok := errcode.Of(err); !errors.Is(err, ErrSandboxReplaced) || !ok || e.Code != errcode.SandboxReplaced {
		t.Fatalf("foreign: %v", err)
	}
	if err := newTestCLI(identityRig("sb-own"), t.TempDir()).CheckOwned(context.Background(), "aimux-work-readonly"); !errors.Is(err, ErrSandboxReplaced) {
		t.Fatalf("no record: %v", err)
	}
	down := &fakeRunner{noDefaultID: true, respond: func([]string) (string, error) { return "", errExit }}
	if err := newTestCLI(down, dir).CheckOwned(context.Background(), "aimux-work-readonly"); err == nil || errors.Is(err, ErrSandboxReplaced) {
		t.Fatalf("unreachable gateway: %v, want an error that is not a refusal", err)
	}
	if err := newTestCLI(identityRig("sb-own"), dir).CheckOwned(context.Background(), "-g"); err == nil {
		t.Fatal("a flag-like sandbox name was accepted")
	}
}

// A sandbox that is swapped while Ensure waits for it to be Ready is
// checked again once Ready.
func TestCLIEnsure_RechecksAfterReady(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{"aimux-work-readonly.id": "sb-own", "aimux-work-readonly.digest": "sha256:old"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lists, gets := 0, 0
	f := &fakeRunner{respond: func(argv []string) (string, error) {
		switch argv[3] + " " + argv[4] {
		case "sandbox list":
			lists++
			if lists == 1 {
				return listHeader + "aimux-work-readonly  2026-12-10 16:11:22  Provisioning\n", nil
			}
			return listHeader + "aimux-work-readonly  2026-12-16 10:00:00  Ready\n", nil
		case "sandbox get":
			gets++
			if gets == 1 {
				return `{"id":"sb-own"}`, nil
			}
			return `{"id":"sb-foreign"}`, nil
		}
		return "", nil
	}}
	if err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:new")); !errors.Is(err, ErrSandboxReplaced) {
		t.Fatalf("err %v, want ErrSandboxReplaced", err)
	}
	if f.call("policy set") != nil {
		t.Fatal("set the policy of the swapped sandbox")
	}
}

// When the sandbox is gone, aimux's old records of it go before a create:
// a failed create leaves nothing that could vouch for a stranger later.
func TestCLIEnsure_CreateDropsLegacyRecords(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"aimux-work-readonly.providers", "aimux-work-readonly.digest"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeRunner{respond: func(argv []string) (string, error) {
		switch argv[3] + " " + argv[4] {
		case "sandbox list":
			return listHeader, nil
		case "sandbox create":
			return "", errExit
		}
		return "", nil
	}}
	if err := newTestCLI(f, dir).Ensure(context.Background(), compiled("sha256:one")); err == nil {
		t.Fatal("a failed create succeeded")
	}
	if err := newTestCLI(identityRig("sb-stranger"), dir).Ensure(context.Background(), compiled("sha256:one")); !errors.Is(err, ErrSandboxReplaced) {
		t.Fatalf("stranger after a failed create: %v, want ErrSandboxReplaced", err)
	}
}

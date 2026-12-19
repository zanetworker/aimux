//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var binaryPath string

func TestMain(m *testing.M) {
	tmpDir, err := os.MkdirTemp("", "aimux-e2e-*")
	if err != nil {
		panic("cannot create temp dir: " + err.Error())
	}
	defer os.RemoveAll(tmpDir)

	binaryPath = filepath.Join(tmpDir, "aimux")
	buildCmd := exec.Command("go", "build", "-o", binaryPath, "../../cmd/aimux")
	buildCmd.Stderr = os.Stderr
	if err := buildCmd.Run(); err != nil {
		panic("cannot build aimux: " + err.Error())
	}

	os.Exit(m.Run())
}

func TestVersion(t *testing.T) {
	out, err := exec.Command(binaryPath, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("version failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "aimux") {
		t.Errorf("expected 'aimux' in version output, got: %s", out)
	}
}

func TestVersionJSON(t *testing.T) {
	out, err := exec.Command(binaryPath, "version", "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("version --json failed: %v\n%s", err, out)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("version --json output is not valid JSON: %v\n%s", err, out)
	}
	if _, ok := result["version"]; !ok {
		t.Error("expected 'version' field in JSON output")
	}
	if _, ok := result["go"]; !ok {
		t.Error("expected 'go' field in JSON output")
	}
}

func TestAgentsJSON(t *testing.T) {
	out, err := exec.Command(binaryPath, "agents", "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("agents --json failed: %v\n%s", err, out)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("agents --json is not valid JSON: %v\n%s", err, out)
	}
	if _, ok := result["agents"]; !ok {
		t.Error("expected 'agents' field in JSON output")
	}
	if _, ok := result["count"]; !ok {
		t.Error("expected 'count' field in JSON output")
	}
}

func TestSessionsList(t *testing.T) {
	out, err := exec.Command(binaryPath, "sessions", "--list", "--json", "--limit", "1").CombinedOutput()
	if err != nil {
		t.Fatalf("sessions --list --json failed: %v\n%s", err, out)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("sessions --list --json is not valid JSON: %v\n%s", err, out)
	}
	if _, ok := result["sessions"]; !ok {
		t.Error("expected 'sessions' field in JSON output")
	}
}

// A session started from a profile: the profile names the agent, and a sandboxed one is refused with where it starts.
func TestSpawnProfileDryRun(t *testing.T) {
	cmd := exec.Command(binaryPath, "spawn", "--profile", "base", "--dry-run", "--json", "--dir", "/tmp")
	cmd.Env = append(os.Environ(), "AIMUX_PROFILE_DIR="+t.TempDir())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("spawn --profile base --dry-run: %v\n%s%s", err, out, stderr.String())
	}
	var result map[string]interface{}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if result["provider"] != "claude" || result["profile"] != "base" || result["dry_run"] != true {
		t.Errorf("plan: %v", result)
	}
	if notes, _ := result["not_enforced"].([]interface{}); len(notes) != 1 {
		t.Errorf("not_enforced: %v", result["not_enforced"])
	}
	if !strings.Contains(stderr.String(), "not enforced on the host") {
		t.Errorf("stderr does not say what the host does not hold: %q", stderr.String())
	}

	// A sandbox profile starts from the same command. With the entrance off it says how to turn it on; with it
	// on, a dry run plans the sandbox session and makes nothing.
	home := t.TempDir()
	env := append(os.Environ(), "HOME="+home, "AIMUX_PROFILE_DIR="+t.TempDir())
	cmd = exec.Command(binaryPath, "spawn", "--profile", "research", "--dry-run")
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "sandbox_entrance") {
		t.Errorf("a sandboxed profile, entrance off: err %v, out %s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(home, ".aimux"), 0o700); err != nil {
		t.Fatal(err)
	}
	on := "parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n    sandbox_entrance: true\n"
	if err := os.WriteFile(filepath.Join(home, ".aimux", "config.yaml"), []byte(on), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(binaryPath, "spawn", "--profile", "research", "--mode", "plan", "--dry-run", "--json")
	cmd.Env = env
	out, err = cmd.Output()
	var plan map[string]interface{}
	if err != nil || json.Unmarshal(out, &plan) != nil || plan["runs"] != "sandbox" || plan["profile"] != "research" ||
		!strings.HasPrefix(fmt.Sprint(plan["sandbox"]), "ax-") || !strings.Contains(fmt.Sprint(plan["extra_args"]), "plan") {
		t.Errorf("a sandboxed profile, entrance on: err %v, out %s", err, out)
	}
}

func TestSpawnDryRun(t *testing.T) {
	out, err := exec.Command(binaryPath, "spawn", "claude", "--dry-run", "--json", "--dir", "/tmp").CombinedOutput()
	if err != nil {
		t.Fatalf("spawn --dry-run failed: %v\n%s", err, out)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("spawn --dry-run --json is not valid JSON: %v\n%s", err, out)
	}
	if _, ok := result["provider"]; !ok {
		t.Error("expected 'provider' field in dry-run output")
	}
	if result["dry_run"] != true {
		t.Error("expected 'dry_run' to be true")
	}
}

func TestAgentContext(t *testing.T) {
	out, err := exec.Command(binaryPath, "agent-context").CombinedOutput()
	if err != nil {
		t.Fatalf("agent-context failed: %v\n%s", err, out)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("agent-context output is not valid JSON: %v\n%s", err, out)
	}
	if _, ok := result["commands"]; !ok {
		t.Error("expected 'commands' field in agent-context output")
	}
	if _, ok := result["schema_version"]; !ok {
		t.Error("expected 'schema_version' field in agent-context output")
	}
}

func TestKillNoArgs(t *testing.T) {
	err := exec.Command(binaryPath, "kill").Run()
	if err == nil {
		t.Error("kill without args should fail")
	}
}

func TestExportNoArgs(t *testing.T) {
	err := exec.Command(binaryPath, "export").Run()
	if err == nil {
		t.Error("export without args should fail")
	}
}

func TestAgentsSortFlag(t *testing.T) {
	out, err := exec.Command(binaryPath, "agents", "--json", "--sort", "name").CombinedOutput()
	if err != nil {
		t.Fatalf("agents --sort name failed: %v\n%s", err, out)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, out)
	}
}

func TestAgentsFilterFlag(t *testing.T) {
	out, err := exec.Command(binaryPath, "agents", "--json", "--filter", "nonexistent").CombinedOutput()
	if err != nil {
		t.Fatalf("agents --filter failed: %v\n%s", err, out)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, out)
	}
}

func TestUnknownCommand(t *testing.T) {
	cmd := exec.Command(binaryPath, "nonexistent-cmd")
	err := cmd.Run()
	if err == nil {
		t.Error("expected non-zero exit code for unknown command")
	}
}

// A top-level word that only names a nested command points at that command.
func TestUnknownCommandSuggestsNested(t *testing.T) {
	var stderr bytes.Buffer
	cmd := exec.Command(binaryPath, "star")
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		t.Fatal("expected non-zero exit code for unknown command")
	}
	got := stderr.String()
	for _, want := range []string{`Error: unknown command "star" for "aimux"`, "Did you mean: aimux sessions star  (Toggle star on a session)"} {
		if !strings.Contains(got, want) {
			t.Errorf("stderr missing %q:\n%s", want, got)
		}
	}
}

// A dry-run upgrade in a home with no services lists both as not installed, changes nothing and exits 0.
func TestUpgradeDryRunJSON(t *testing.T) {
	home := t.TempDir()
	cmd := exec.Command(binaryPath, "upgrade", "--dry-run", "--json")
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("upgrade --dry-run --json failed: %v\n%s", err, out)
	}
	var result struct {
		DryRun   bool `json:"dry_run"`
		Services []struct{ ID, Outcome string }
		NotMoved []struct{ ID, Update string } `json:"not_moved"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if !result.DryRun || len(result.Services) != 3 || result.Services[0].ID != "model-proxy" || result.Services[1].ID != "mcp-proxy" || result.Services[2].ID != "collector" {
		t.Fatalf("unexpected services: %s", out)
	}
	for _, svc := range result.Services {
		if svc.Outcome != "not installed" {
			t.Errorf("%s: outcome %q, want not installed", svc.ID, svc.Outcome)
		}
	}
	if len(result.NotMoved) != 2 || result.NotMoved[0].ID != "remote-serve" || result.NotMoved[1].ID != "tool-gateway" || result.NotMoved[0].Update == "" || result.NotMoved[1].Update == "" {
		t.Errorf("not_moved should name remote serve and the tool gateway, each with its command: %s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".aimux", "services")); !os.IsNotExist(err) {
		t.Errorf("a dry run wrote to the home folder: %v", err)
	}
}

func TestUpgradeUnknownService(t *testing.T) {
	out, err := exec.Command(binaryPath, "upgrade", "nope", "--dry-run").CombinedOutput()
	if err == nil {
		t.Fatal("upgrade with an unknown service should fail")
	}
	if !strings.Contains(string(out), `unknown service "nope"`) || !strings.Contains(string(out), "model-proxy, mcp-proxy, collector") {
		t.Errorf("error should list the valid names: %s", out)
	}
}

// With no ledger yet, aimux cost answers with an empty, complete report and exits 0.
func TestCostJSON(t *testing.T) {
	cmd := exec.Command(binaryPath, "cost", "--json")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("cost --json failed: %v\n%s", err, out)
	}
	var report struct {
		Rows       []json.RawMessage `json:"rows"`
		Incomplete bool              `json:"incomplete"`
		Total      struct {
			Requests int `json:"requests"`
		} `json:"total"`
	}
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if report.Rows == nil || len(report.Rows) != 0 || report.Incomplete || report.Total.Requests != 0 {
		t.Fatalf("unexpected report: %s", out)
	}
}

// By tool, with no ledger yet: an empty, complete report, exit 0, and no ledger folder made by asking.
func TestCostByToolJSON(t *testing.T) {
	home := t.TempDir()
	cmd := exec.Command(binaryPath, "cost", "--by", "tool", "--json")
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("cost --by tool --json failed: %v\n%s", err, out)
	}
	var report struct {
		Rows        []json.RawMessage `json:"rows"`
		Incomplete  bool              `json:"incomplete"`
		NotReturned *int              `json:"not_returned"`
	}
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if report.Rows == nil || len(report.Rows) != 0 || report.Incomplete || report.NotReturned == nil {
		t.Fatalf("unexpected report: %s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".aimux", "ledger")); err == nil {
		t.Error("asking made a ledger folder")
	}
}

// aimux timeline on a session the ledger does not hold says so and exits non-zero, in both views; --by takes
// call or agent.
func TestTimelineUnknownSession(t *testing.T) {
	for _, args := range [][]string{{"timeline", "nope"}, {"timeline", "nope", "--by", "agent", "--json"}} {
		cmd := exec.Command(binaryPath, args...)
		cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "no such session in the ledger") {
			t.Errorf("%v: %v\n%s", args, err, out)
		}
	}
	out, err := exec.Command(binaryPath, "timeline", "x", "--by", "week").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "choose call, agent or span") {
		t.Errorf("timeline --by week: %v\n%s", err, out)
	}
}

func TestCostBadBy(t *testing.T) {
	out, err := exec.Command(binaryPath, "cost", "--by", "week").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "session, model, day, role, tool or subagent") {
		t.Fatalf("cost --by week: %v\n%s", err, out)
	}
}

// setup --check on a home with no parts section says aimux manages nothing, as JSON too, and exits 0; with a
// section it cannot use, it lists the problems and exits non-zero without changing anything.
func TestSetupCheckJSON(t *testing.T) {
	home := t.TempDir()
	cmd := exec.Command(binaryPath, "setup", "--check", "--json")
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("setup --check --json failed: %v\n%s", err, out)
	}
	var report struct {
		Stated  bool              `json:"stated"`
		Changes bool              `json:"changes"`
		Plan    []json.RawMessage `json:"plan"`
	}
	if err := json.Unmarshal(out, &report); err != nil || report.Stated || report.Changes || report.Plan == nil || len(report.Plan) != 0 {
		t.Fatalf("unexpected report (%v): %s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(home, ".aimux"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".aimux", "config.yaml")
	if err := os.WriteFile(config, []byte("parts:\n  inference-proxy:\n    port: 70000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(binaryPath, "setup", "--check")
	cmd.Env = append(os.Environ(), "HOME="+home)
	text, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(text), "line 3") || !strings.Contains(string(text), "enabled") {
		t.Fatalf("setup --check with a broken section: %v\n%s", err, text)
	}
	if after, _ := os.ReadFile(config); string(after) != "parts:\n  inference-proxy:\n    port: 70000\n" { // #nosec G304 -- the test's own file
		t.Error("a check changed the config file")
	}
	both := exec.Command(binaryPath, "setup", "--check", "--apply")
	both.Env = append(os.Environ(), "HOME="+home)
	if text, err := both.CombinedOutput(); err == nil || !strings.Contains(string(text), "give one") {
		t.Fatalf("setup --check --apply: %v\n%s", err, text)
	}
}

// The engine commands against a scratch home: the file is changed, read back by list, and --check then says what
// the services would need. Nothing is applied: there is no job in a scratch home.
func TestEngineCommands(t *testing.T) {
	home := t.TempDir()
	run := func(args ...string) (string, error) {
		cmd := exec.Command(binaryPath, args...)
		cmd.Env = append(os.Environ(), "HOME="+home)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("engine", "enable", "anthropic", "--no-apply"); err != nil {
		t.Fatalf("engine enable: %v\n%s", err, out)
	}
	if out, err := run("engine", "add", "lab=https://gw.example", "--no-apply"); err != nil {
		t.Fatalf("engine add: %v\n%s", err, out)
	}
	if out, err := run("engine", "disable", "lab", "--no-apply"); err != nil {
		t.Fatalf("engine disable: %v\n%s", err, out)
	}
	out, err := run("engine", "list", "--json")
	if err != nil {
		t.Fatalf("engine list --json: %v\n%s", err, out)
	}
	var report struct {
		Engines []struct {
			Name string `json:"name"`
			On   bool   `json:"on"`
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"engines"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	got := map[string]bool{}
	for _, e := range report.Engines {
		got[e.Name] = e.On
		if e.Name == "lab" && (e.URL != "https://gw.example" || e.Type != "messages") {
			t.Errorf("lab = %+v", e)
		}
	}
	if !got["codex"] || !got["anthropic"] || got["lab"] {
		t.Errorf("engines on = %v; want codex and anthropic on, lab off", got)
	}
	if out, err := run("engine", "disable", "codex", "--no-apply"); err == nil || !strings.Contains(out, "cannot be turned off") {
		t.Errorf("engine disable codex: %v\n%s", err, out)
	}
	if out, err := run("enable", "nope", "--no-apply"); err == nil || !strings.Contains(out, "inference-proxy") {
		t.Errorf("enable nope: %v\n%s", err, out)
	}
	// With a part stated and no job on this scratch machine, --check has nothing it would change.
	if out, err := run("setup", "--check"); err != nil || !strings.Contains(out, "be left alone") {
		t.Errorf("setup --check: %v\n%s", err, out)
	}
}

// With nothing on the machine, aimux models answers with the default model alone, says Codex's list is missing,
// and exits 0.
func TestModelsJSON(t *testing.T) {
	cmd := exec.Command(binaryPath, "models", "--json")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "CODEX_HOME=")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("models --json failed: %v\n%s", err, out)
	}
	var report struct {
		Rows []struct {
			Name    string `json:"name"`
			Default bool   `json:"default"`
			Window  int    `json:"window"`
		} `json:"rows"`
		Problems []string `json:"problems"`
	}
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(report.Rows) != 1 || !report.Rows[0].Default || report.Rows[0].Window != 0 || len(report.Problems) != 1 {
		t.Errorf("unexpected report: %s", out)
	}
}

// The tasks command is registered, lists an empty store as [] from a fresh home, and refuses a start with no
// implement role by saying how to set one.
func TestTasks(t *testing.T) {
	home := t.TempDir()
	run := func(args ...string) (string, error) {
		cmd := exec.Command(binaryPath, args...)
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Dir = home
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run("tasks", "--json")
	if err != nil {
		t.Fatalf("tasks --json failed: %v\n%s", err, out)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 0 {
		t.Fatalf("tasks --json on a fresh home = %q (%v), want []", out, err)
	}
	if out, err := run("tasks", "start"); err == nil || !strings.Contains(out, "aimux engine role update implement") {
		t.Fatalf("tasks start with no role = %v\n%s", err, out)
	}
	// With --json an error is JSON as well, as every command's is.
	out, err = run("tasks", "start", "--json")
	var e map[string]any
	if err == nil || json.Unmarshal([]byte(strings.TrimSpace(out)), &e) != nil || !strings.Contains(fmt.Sprint(e["error"]), "implement") {
		t.Fatalf("tasks start --json with no role = %v\n%s; want a JSON error", err, out)
	}
	// tasks drop of an unknown task says so.
	if out, err := run("tasks", "drop", "t-nope"); err == nil || !strings.Contains(out, "no task") {
		t.Fatalf("tasks drop t-nope = %v\n%s", err, out)
	}
	// tasks retry of an unknown task says so.
	if out, err := run("tasks", "retry", "t-nope"); err == nil || !strings.Contains(out, "no task") {
		t.Fatalf("tasks retry t-nope = %v\n%s", err, out)
	}
	// tasks get: an unknown task is an error, as JSON with --json.
	if out, err := run("tasks", "get", "t-nope", "--json"); err == nil || !strings.Contains(out, `"error"`) || !strings.Contains(out, "no task") {
		t.Fatalf("tasks get t-nope --json = %v\n%s", err, out)
	}
	if out, err := run("tasks", "create", "x"); err == nil || !strings.Contains(out, "number") {
		t.Fatalf("tasks create x = %v\n%s", err, out)
	}
}

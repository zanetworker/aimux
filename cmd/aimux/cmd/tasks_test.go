package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/parts"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

// fakeGh answers the two gh calls the tasks command makes, from FAKE_ISSUE (the issue's JSON).
const fakeGh = `#!/bin/sh
case "$*" in
"issue view "*"--repo github.com/zanetworker/aimux "*) printf '%s' "$FAKE_ISSUE" ;;
*) echo "unexpected gh $*" >&2; exit 2 ;;
esac
`

// fakeClaude records its arguments and edits app.go, as a session that fixed something.
const fakeClaude = `#!/bin/sh
printf '%s\0' "$@" > "$FAKE_ARGS"
[ -n "$FAKE_ENV" ] && env > "$FAKE_ENV"
cat > /dev/null
[ "$FAKE_CHANGE" = none ] || printf 'package app // fixed\n' > app.go
`

func tasksGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...) // #nosec G204 -- test helper running git with fixed arguments
	cmd.Dir = dir
	cmd.Env = worktree.CleanGitEnv(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// tasksRig is a home, a clone of a real repository with an origin, and stand-ins for gh and claude.
func tasksRig(t *testing.T, config string) tasksEnv {
	t.Helper()
	base := t.TempDir()
	home, remote, clone := filepath.Join(base, "home"), filepath.Join(base, "remote.git"), filepath.Join(base, "src", "aimux")
	for _, d := range []string{filepath.Join(home, ".aimux"), filepath.Dir(clone)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	tasksGit(t, base, "init", "-q", "--bare", "-b", "main", remote)
	tasksGit(t, base, "clone", "-q", remote, clone)
	if err := os.WriteFile(filepath.Join(clone, "app.go"), []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tasksGit(t, clone, "add", ".")
	tasksGit(t, clone, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")
	tasksGit(t, clone, "push", "-q", "origin", "HEAD:main")
	tasksGit(t, clone, "config", "user.email", "owner@example.com")
	tasksGit(t, clone, "config", "user.name", "Owner")
	// The origin is GitHub's address, as in a real clone; git fetches it from the local remote instead.
	tasksGit(t, clone, "config", "remote.origin.url", "https://github.com/zanetworker/aimux.git")
	tasksGit(t, clone, "config", "url."+remote+".insteadOf", "https://github.com/zanetworker/aimux.git")
	if config != "" {
		if err := os.WriteFile(filepath.Join(home, ".aimux", "config.yaml"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gh, claude := filepath.Join(base, "gh"), filepath.Join(base, "claude")
	for p, body := range map[string]string{gh: fakeGh, claude: fakeClaude} {
		if err := os.WriteFile(p, []byte(body), 0o700); err != nil { // #nosec G306 -- executable test scripts
			t.Fatal(err)
		}
	}
	t.Setenv("FAKE_ARGS", filepath.Join(base, "claude-args"))
	return tasksEnv{Home: home, Cwd: clone, Gh: gh, Claude: claude, PassEnv: []string{"FAKE_"},
		// What git would report for a clone of github.com/zanetworker/aimux; fetches still reach the local remote.
		Origin: func(context.Context, string) (string, error) { return "https://github.com/zanetworker/aimux.git", nil },
		ProxyEnv: func(context.Context, parts.PartSettings, string) (proxySession, error) {
			return proxySession{Env: []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/test-key", "ANTHROPIC_API_KEY"},
				Hidden: []string{"test-key"}}, nil
		}}
}

func runTasks(t *testing.T, env tasksEnv, args ...string) (string, error) {
	t.Helper()
	// --json sets the package's shared flag; put it back so no later test inherits it.
	was := jsonOutput
	t.Cleanup(func() { jsonOutput = was })
	cmd := newTasksCmdWith(env)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

const roleConfig = "parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n    models:\n      opus: claude-opus-5-5\n    roles:\n      implement: opus\n"

func TestTasksAdd_AnIssueBecomesATaskAndIsListed(t *testing.T) {
	env := tasksRig(t, "")
	t.Setenv("FAKE_ISSUE", `{"number":353,"title":"Esc clears a hidden filter","body":"Open Costs, press Esc.","state":"OPEN","labels":[{"name":"ux"},{"name":"p1"}]}`)
	out, err := runTasks(t, env, "create", "353")
	if err != nil {
		t.Fatalf("tasks create: %v\n%s", err, out)
	}
	if !strings.Contains(out, "#353") || !strings.Contains(out, "ux, p1") {
		t.Fatalf("add said %q", out)
	}
	out, err = runTasks(t, env, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("tasks --json is not JSON: %v\n%s", err, out)
	}
	if len(list) != 1 || list[0]["issue"] != float64(353) || list[0]["kind"] != "ux" || list[0]["priority"] != "p1" ||
		list[0]["status"] != "waiting" || list[0]["repo"] != "zanetworker/aimux" {
		t.Fatalf("list = %v", list)
	}
	table, _ := runTasks(t, env)
	if !strings.Contains(table, "Esc clears a hidden filter") || !strings.Contains(table, "waiting") {
		t.Fatalf("table = %q", table)
	}
}

func TestTasksAdd_AFeatureIsRefusedAndSaysHowToGoOn(t *testing.T) {
	env := tasksRig(t, "")
	t.Setenv("FAKE_ISSUE", `{"number":12,"title":"Swarm view","body":"","state":"OPEN","labels":[{"name":"feature"}]}`)
	out, err := runTasks(t, env, "create", "12")
	if err == nil || !strings.Contains(err.Error(), "--kind") {
		t.Fatalf("err = %v (%s); want a refusal naming --kind", err, out)
	}
	if list, _ := runTasks(t, env, "--json"); strings.TrimSpace(list) != "[]" {
		t.Fatalf("a refused issue was added: %s", list)
	}
}

func TestTasksStart_WithoutAnImplementRoleSaysHowToSetOne(t *testing.T) {
	env := tasksRig(t, "")
	_, err := runTasks(t, env, "start")
	if err == nil || !strings.Contains(err.Error(), "aimux engine role update implement") {
		t.Fatalf("err = %v; want how to set the implement role", err)
	}
}

func TestTasksStart_RunsTheNextTaskOnTheImplementModelThroughTheProxy(t *testing.T) {
	env := tasksRig(t, roleConfig)
	t.Setenv("FAKE_ISSUE", `{"number":353,"title":"Esc clears a hidden filter","body":"Open Costs, press Esc.","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "353"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	out, err := runTasks(t, env, "start", "--json")
	if err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("start --json is not JSON: %v\n%s", err, out)
	}
	if res["reason"] != "branch_ready" || res["commit"] == "" || res["model"] != "claude-opus-5-5" || res["session"] == "" {
		t.Fatalf("start = %v", res)
	}
	wt, _ := res["worktree"].(string)
	clone, _ := filepath.EvalSymlinks(env.Cwd)
	if !strings.HasPrefix(wt, clone+"-worktrees"+string(filepath.Separator)+"tasks") {
		t.Fatalf("worktree %s is not beside the clone", wt)
	}
	args, _ := os.ReadFile(os.Getenv("FAKE_ARGS")) // #nosec G703 G304 -- the test's own temp file
	if !strings.Contains(string(args), "--model\x00claude-opus-5-5") {
		t.Fatalf("the session was not started on the implement model: %q", args)
	}
	if strings.Contains(out, "test-key") {
		t.Fatal("the proxy key appeared in the output")
	}
	if list, _ := runTasks(t, env, "--json"); !strings.Contains(list, `"status":"ready for review"`) {
		t.Fatalf("after start the list says %s", list)
	}
}

func TestTasksStart_NothingWaiting(t *testing.T) {
	env := tasksRig(t, roleConfig)
	out, err := runTasks(t, env, "start")
	if err != nil || !strings.Contains(out, "No task is waiting") {
		t.Fatalf("start with nothing waiting = %q, %v", out, err)
	}
}

func TestTasksCreate_TheRepositoryIsTheOriginsNotWhatGhPicks(t *testing.T) {
	env := tasksRig(t, "")
	t.Setenv("GH_REPO", "someone/else") // gh would pick this; the tasks command must not
	t.Setenv("FAKE_ISSUE", `{"number":7,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	out, err := runTasks(t, env, "create", "7")
	if err != nil || !strings.Contains(out, "zanetworker/aimux#7") {
		t.Fatalf("create = %q, %v; want the origin's repository", out, err)
	}
}

func TestTasksCreate_RefusesWhatIsNotAnIssueNumber(t *testing.T) {
	env := tasksRig(t, "")
	for _, arg := range []string{"0", "x"} { // -3 is refused as an unknown flag before this check
		if _, err := runTasks(t, env, "create", arg); err == nil || !strings.Contains(err.Error(), "number") {
			t.Errorf("create %s: err = %v", arg, err)
		}
	}
}

func TestTasks_RefuseWithoutAHomeFolder(t *testing.T) {
	env := tasksRig(t, roleConfig)
	env.Home = ""
	for _, args := range [][]string{{}, {"create", "1"}, {"start"}} {
		if _, err := runTasks(t, env, args...); !errors.Is(err, errNoHome) {
			t.Errorf("tasks %v: err = %v, want errNoHome", args, err)
		}
	}
}

func TestTasksStart_AConfigWithAProblemIsRefused(t *testing.T) {
	env := tasksRig(t, roleConfig+"      planner: opus\n")
	if _, err := runTasks(t, env, "start"); err == nil || !strings.Contains(err.Error(), "problem to fix first") {
		t.Fatalf("err = %v; want the config's problem", err)
	}
}

func TestTasksStart_NothingWaitingAsJSON(t *testing.T) {
	env := tasksRig(t, roleConfig)
	out, err := runTasks(t, env, "start", "--json")
	if err != nil || strings.TrimSpace(out) != `{"reason":"no_task","repo":"zanetworker/aimux"}` {
		t.Fatalf("start --json with nothing waiting = %q, %v", out, err)
	}
}

func TestTasksStart_CodexDefaultIsTheProxysDefaultCodexModel(t *testing.T) {
	env := tasksRig(t, "parts:\n  inference-proxy:\n    enabled: true\n    models:\n      c: codex:default\n    roles:\n      implement: c\n")
	var gotModel string
	env.ProxyEnv = func(_ context.Context, _ parts.PartSettings, model string) (proxySession, error) {
		gotModel = model
		return proxySession{}, nil
	}
	if _, err := runTasks(t, env, "start"); err != nil {
		t.Fatal(err)
	}
	if gotModel != "codex:"+modelproxy.DefaultCodexModel {
		t.Fatalf("model = %q, want codex:%s", gotModel, modelproxy.DefaultCodexModel)
	}
}

func TestTasksStart_FromALinkedWorktreeTheTasksLiveBesideTheMainClone(t *testing.T) {
	env := tasksRig(t, roleConfig)
	t.Setenv("FAKE_ISSUE", `{"number":5,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "5"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	linked := filepath.Join(filepath.Dir(env.Cwd), "aimux-worktrees", "mine")
	tasksGit(t, env.Cwd, "worktree", "add", "-q", "-b", "mine", linked, "origin/main")
	env.Cwd = linked
	out, err := runTasks(t, env, "start", "--json")
	if err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	clone, _ := filepath.EvalSymlinks(filepath.Dir(linked))
	if want := filepath.Join(filepath.Dir(clone), "aimux-worktrees", "tasks"); !strings.Contains(out, want) {
		t.Fatalf("start from a linked worktree = %s; want the task under %s", out, want)
	}
}

func TestEngineRoleHelp_NamesEveryRole(t *testing.T) {
	cmd := newEngineCmdWith(frontEnv{})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"role", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"subagent", "implement", "review"} {
		if !strings.Contains(out.String(), role) {
			t.Errorf("the role help does not name %s:\n%s", role, out.String())
		}
	}
}

func TestTaskProxyCheck(t *testing.T) {
	settings, err := parts.Parse([]byte("parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n      vertex:\n        type: vertex\n        project: p1\n        location: global\n"))
	if err != nil {
		t.Fatal(err)
	}
	proxy := settings.Parts["inference-proxy"]
	const key, nonce, port = "k", "n", 7385
	live := func(engines, types, targets []string) modelproxy.Liveness {
		return modelproxy.Liveness{Service: modelproxy.LivenessService, Proof: modelproxy.LivenessProof(key, nonce, port),
			Engines: engines, EngineTypes: types, EngineTargets: targets}
	}
	all := live([]string{"codex", "anthropic", "vertex"}, []string{"codex-app-server", "messages", "vertex"},
		[]string{"", "", modelproxy.EngineTarget("p1", "global")})
	for name, tc := range map[string]struct {
		live  modelproxy.Liveness
		model string
		ok    bool
		says  string
	}{
		"vertex as configured":            {all, "vertex:claude-opus-5-5", true, ""},
		"vertex in another project":       {live([]string{"codex", "anthropic", "vertex"}, []string{"codex-app-server", "messages", "vertex"}, []string{"", "", modelproxy.EngineTarget("p2", "global")}), "vertex:claude-opus-5-5", false, "aimux setup --apply"},
		"anthropic":                       {all, "claude-opus-5-5", true, ""},
		"codex on a codex-only proxy":     {live([]string{"codex"}, []string{"codex-app-server"}, []string{""}), "codex:gpt-6.3-astra", true, ""},
		"anthropic on a codex-only proxy": {live([]string{"codex"}, []string{"codex-app-server"}, []string{""}), "claude-opus-5-5", false, "Anthropic engine"},
		"a listener without the key":      {modelproxy.Liveness{Service: modelproxy.LivenessService, Proof: "forged", Engines: []string{"codex", "anthropic"}}, "claude-opus-5-5", false, "cannot take task sessions"},
	} {
		err := taskProxyCheck(tc.live, proxy, tc.model, key, nonce, port)
		if (err == nil) != tc.ok || (err != nil && !strings.Contains(err.Error(), tc.says)) {
			t.Errorf("%s: err = %v; want ok %v, saying %q", name, err, tc.ok, tc.says)
		}
	}
}

func TestTasks_OutsideAClone_OrWithoutAnOrigin(t *testing.T) {
	env := tasksRig(t, roleConfig)
	outside := env
	outside.Cwd = t.TempDir()
	if _, err := runTasks(t, outside, "create", "1"); err == nil || !strings.Contains(err.Error(), "clone of the repository") {
		t.Errorf("outside a clone: err = %v", err)
	}
	noOrigin := env
	noOrigin.Origin = func(context.Context, string) (string, error) { return "", errors.New("no such remote") }
	if _, err := runTasks(t, noOrigin, "start"); err == nil || !strings.Contains(err.Error(), "no origin") {
		t.Errorf("no origin: err = %v", err)
	}
	elsewhere := env
	elsewhere.Origin = func(context.Context, string) (string, error) { return "https://gitlab.example/a/b.git", nil }
	if _, err := runTasks(t, elsewhere, "create", "1"); !errors.Is(err, controller.ErrNotGitHub) {
		t.Errorf("an origin off GitHub: err = %v", err)
	}
}

func TestTasks_ARelativeHomeIsRefused(t *testing.T) {
	env := tasksRig(t, roleConfig)
	env.Home = "."
	if _, err := runTasks(t, env, "start"); !errors.Is(err, errNoHome) {
		t.Fatalf("err = %v, want errNoHome", err)
	}
}

func TestTasksStart_TheInferenceProxyTurnedOffIsRefused(t *testing.T) {
	env := tasksRig(t, strings.Replace(roleConfig, "enabled: true", "enabled: false", 1))
	if _, err := runTasks(t, env, "start"); err == nil || !strings.Contains(err.Error(), "aimux enable inference-proxy") {
		t.Fatalf("err = %v; want how to turn the proxy on", err)
	}
}

func TestTasksStart_ANamedMessagesEngineIsRefused(t *testing.T) {
	env := tasksRig(t, "parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      lab:\n        type: messages\n        url: http://127.0.0.1:9000\n    models:\n      l: lab:deepseek-v4\n    roles:\n      implement: l\n")
	if _, err := runTasks(t, env, "start"); err == nil || !strings.Contains(err.Error(), "messages engine") {
		t.Fatalf("err = %v; want the messages engine refused", err)
	}
}

func TestTasksStart_ModelAliasesNeverReachTheSession(t *testing.T) {
	env := tasksRig(t, roleConfig)
	t.Setenv("ANTHROPIC_DEFAULT_OPUS_MODEL", "lab:other-model")
	t.Setenv("CLAUDE_CODE_SUBAGENT_MODEL", "lab:other-model")
	t.Setenv("FAKE_ISSUE", `{"number":9,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "9"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	// The stand-in records its environment when FAKE_ENV names a file.
	envFile := filepath.Join(t.TempDir(), "env")
	t.Setenv("FAKE_ENV", envFile)
	if out, err := runTasks(t, env, "start"); err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	got, err := os.ReadFile(envFile) // #nosec G304 -- the test's own temp file
	if err != nil || !strings.Contains(string(got), "FAKE_ENV=") {
		t.Fatalf("the session's environment was not recorded (%v); the check below would prove nothing", err)
	}
	for _, name := range []string{"ANTHROPIC_DEFAULT_OPUS_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL"} {
		if strings.Contains(string(got), name+"=") {
			t.Errorf("%s reached the session", name) // names only: the environment may hold credentials
		}
	}
}

func TestFetchOrigin_IsTheAddressGitFetchesWithItsRewrites(t *testing.T) {
	// A home of its own: a rewrite in the owner's global git config (one may carry a token) must not apply here.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	repo := t.TempDir()
	tasksGit(t, repo, "init", "-q")
	tasksGit(t, repo, "remote", "add", "origin", "https://github.com/zanetworker/aimux.git")
	tasksGit(t, repo, "config", "url.git@github.com:.insteadOf", "https://github.com/")
	got, err := fetchOrigin(context.Background(), repo)
	if err != nil || got != "git@github.com:zanetworker/aimux.git" {
		t.Fatalf("fetchOrigin did not return the rewritten address (%v)", err) // the address itself is never printed
	}
}

func TestProxySessionEnv_AgainstAProxyThatAnswers(t *testing.T) {
	settings, _ := parts.Parse([]byte("parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n"))
	proxy := settings.Parts["inference-proxy"]
	port := proxyAnswering(t, "codex", "anthropic")
	get := proxySessionEnv(func() int { return port }, testKey)

	s, err := get(context.Background(), proxy, "claude-opus-5-5")
	if err != nil {
		t.Fatalf("anthropic model: %v", err)
	}
	for _, unused := range []string{"ANTHROPIC_FOUNDRY_API_KEY", "ANTHROPIC_AWS_API_KEY", "ANTHROPIC_CUSTOM_HEADERS"} {
		if !slices.Contains(s.Env, unused) {
			t.Errorf("%s is not removed: a provider key the session does not use", unused)
		}
	}
	if !slices.Contains(s.Env, "ANTHROPIC_BASE_URL="+modelproxy.SessionBaseURL(port, envTestKey)) || !slices.Contains(s.Env, "ANTHROPIC_API_KEY") ||
		!slices.Equal(s.Hidden, []string{envTestKey}) {
		t.Fatalf("anthropic session = %+v", s)
	}
	s, err = get(context.Background(), proxy, "codex:gpt-6.3-astra")
	if err != nil || !slices.Contains(s.Env, "ANTHROPIC_API_KEY="+envTestKey) {
		t.Fatalf("codex session = %+v, %v; want the key as its API key", s, err)
	}
	none := proxySessionEnv(func() int { return 1 }, testKey)
	if _, err := none(context.Background(), proxy, "claude-opus-5-5"); err == nil || !strings.Contains(err.Error(), "nothing answers") {
		t.Fatalf("no proxy: err = %v", err)
	}
	noKey := proxySessionEnv(func() int { return port }, func(context.Context) (string, error) { return "", errors.New("no entry") })
	if _, err := noKey(context.Background(), proxy, "claude-opus-5-5"); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("no key: err = %v", err)
	}
}

func TestTasksStart_TheTextSaysWhatToReadAndWhatItSpent(t *testing.T) {
	env := tasksRig(t, roleConfig)
	t.Setenv("FAKE_ISSUE", `{"number":11,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "11"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	out, err := runTasks(t, env, "start")
	if err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	for _, want := range []string{"Ready for review: commit", "log -p origin/main..HEAD", "What it spent: aimux cost --session "} {
		if !strings.Contains(out, want) {
			t.Errorf("start said %q; want %q", out, want)
		}
	}
}

func TestTasksStart_ABlockedEndingNamesTheWorktree(t *testing.T) {
	env := tasksRig(t, roleConfig)
	t.Setenv("FAKE_CHANGE", "none")
	t.Setenv("FAKE_ISSUE", `{"number":12,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "12"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	out, err := runTasks(t, env, "start")
	if err != nil || !strings.Contains(out, "Ended: blocked") || !strings.Contains(out, "Worktree: ") {
		t.Fatalf("start = %q, %v; want the blocked ending and its worktree", out, err)
	}
}

func TestInstalledProxyPort_TheStablePortWithoutAJob(t *testing.T) {
	if got := installedProxyPort(t.TempDir()); got != modelproxy.StablePort {
		t.Fatalf("port = %d, want %d", got, modelproxy.StablePort)
	}
}

func TestTasksStart_ACrashedSessionExitsWithAnError(t *testing.T) {
	env := tasksRig(t, roleConfig)
	crash := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(crash, []byte("#!/bin/sh\ncat > /dev/null\necho boom >&2\nexit 3\n"), 0o700); err != nil { // #nosec G306 -- an executable test script
		t.Fatal(err)
	}
	env.Claude = crash
	t.Setenv("FAKE_ISSUE", `{"number":13,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "13"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	out, err := runTasks(t, env, "start")
	if err == nil || !strings.Contains(out, "Ended: crashed") {
		t.Fatalf("start = %q, %v; want the ending shown and an error, so the exit code says it failed", out, err)
	}
}

func TestFailedEnding(t *testing.T) {
	if err := failedEnding(store.EndBranchReady, nil); err != nil {
		t.Errorf("a ready branch is not a failure: %v", err)
	}
	if err := failedEnding(store.EndCrashed, nil); err == nil || !strings.Contains(err.Error(), "waits to be tried again") {
		t.Errorf("crashed, recorded: %v", err)
	}
	err := failedEnding(store.EndDeadline, errors.New("store gone"))
	if err == nil || !strings.Contains(err.Error(), "ended deadline") || strings.Contains(err.Error(), "waits") {
		t.Errorf("deadline, not recorded: %v; must not promise a retry", err)
	}
}

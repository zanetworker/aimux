package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/parts"
	"github.com/zanetworker/aimux/internal/task"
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
if [ -n "$FAKE_REVIEW" ]; then printf '%s' "$FAKE_REVIEW" > .aimux-review.json; exit 0; fi
[ "$FAKE_CHANGE" = none ] || printf 'package app // fixed %s\n' "$FAKE_LINE" > app.go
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
	for _, want := range []string{", fix on claude-opus-5-5", "Ready for review: commit", "log -p origin/main..HEAD", "What it spent: aimux cost --session "} {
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

const reviewConfig = "parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n    models:\n      opus: claude-opus-5-5\n      astra: codex:gpt-6.3-astra\n    roles:\n      implement: opus\n      review: astra\n"

func TestTasksStart_AReadyBranchIsReviewedAndShown(t *testing.T) {
	env := tasksRig(t, reviewConfig)
	var models []string
	env.ProxyEnv = func(_ context.Context, _ parts.PartSettings, model string) (proxySession, error) {
		models = append(models, model)
		return proxySession{Env: []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/test-key"}, Hidden: []string{"test-key"}}, nil
	}
	t.Setenv("FAKE_ISSUE", `{"number":21,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "21"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	if out, err := runTasks(t, env, "start"); err != nil {
		t.Fatalf("fix: %v\n%s", err, out)
	}
	if !slices.Equal(models, []string{"claude-opus-5-5", "codex:gpt-6.3-astra"}) {
		t.Fatalf("the proxy was checked for %v; want both the fix's and the review's model", models)
	}
	t.Setenv("FAKE_REVIEW", `{"findings":[{"severity":"P3","file":"app.go","line":1,"summary":"a nit"}]}`)
	out, err := runTasks(t, env, "start", "--json")
	if err != nil {
		t.Fatalf("review: %v\n%s", err, out)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("not JSON: %s", out)
	}
	review, _ := res["review"].(map[string]any)
	if res["reason"] != "reviewed" || review["verdict"] != "approve" || review["model"] != "codex:gpt-6.3-astra" || review["round"] != float64(1) {
		t.Fatalf("start = %v", res)
	}
	if list, _ := runTasks(t, env, "--json"); !strings.Contains(list, `"status":"ready to merge"`) {
		t.Fatalf("list = %s", list)
	}
	id, _ := res["task"].(string)
	got, err := runTasks(t, env, "get", id)
	if err != nil || !strings.Contains(got, "gpt-6.3-astra · - · approved: 1 P3") || !strings.Contains(got, "Findings of round 1") ||
		!strings.Contains(got, "P3  app.go:1\n      a nit") || !strings.Contains(got, "ready to merge") || !strings.Contains(got, "aimux tasks accept "+id) {
		t.Fatalf("get = %q, %v", got, err)
	}
	asJSON, err := runTasks(t, env, "get", id, "--json")
	var doc struct {
		Status  string `json:"status"`
		Reviews []struct {
			Round   int    `json:"round"`
			Model   string `json:"model"`
			Verdict string `json:"verdict"`
		} `json:"reviews"`
	}
	if err != nil || json.Unmarshal([]byte(asJSON), &doc) != nil || doc.Status != "ready to merge" || len(doc.Reviews) != 1 ||
		doc.Reviews[0].Model != "codex:gpt-6.3-astra" || doc.Reviews[0].Verdict != "approve" {
		t.Fatalf("get --json = %s, %v", asJSON, err)
	}
}

func TestTasksStart_AReviewerFromTheFixersVendorIsRefused(t *testing.T) {
	env := tasksRig(t, strings.Replace(reviewConfig, "astra: codex:gpt-6.3-astra", "astra: claude-sonnet-5-5", 1))
	if _, err := runTasks(t, env, "start"); err == nil || !strings.Contains(err.Error(), "another vendor") {
		t.Fatalf("err = %v; want the review role refused for the fixer's vendor", err)
	}
}

func TestTasksGet_AnUnknownTask(t *testing.T) {
	env := tasksRig(t, "")
	if _, err := runTasks(t, env, "get", "t-nope"); err == nil || !strings.Contains(err.Error(), "no task") {
		t.Fatalf("err = %v", err)
	}
}

func TestTasksRetry_ABlockedTaskGoesBackInTheQueue(t *testing.T) {
	env := tasksRig(t, roleConfig)
	t.Setenv("FAKE_CHANGE", "none")
	t.Setenv("FAKE_ISSUE", `{"number":31,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "31"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	out, err := runTasks(t, env, "start", "--json")
	var res map[string]any
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || res["reason"] != "blocked" {
		t.Fatalf("start = %s, %v; want blocked (the session changed nothing)", out, err)
	}
	id, _ := res["task"].(string)
	if out, err := runTasks(t, env, "retry", id); err != nil || !strings.Contains(out, "waiting") {
		t.Fatalf("retry = %q, %v", out, err)
	}
	if list, _ := runTasks(t, env, "--json"); !strings.Contains(list, `"status":"waiting"`) {
		t.Fatalf("after retry: %s", list)
	}
	// A task already waiting needs no retry: say what it waits for and what runs it, not a store error.
	if _, err := runTasks(t, env, "retry", id); err == nil || !strings.Contains(err.Error(), id+" is already waiting for a fix; run it with: aimux tasks start") {
		t.Fatalf("retry of a waiting task: err = %v", err)
	}
	if _, err := runTasks(t, env, "retry", "t-nope"); err == nil || !strings.Contains(err.Error(), "no task") {
		t.Fatalf("retry of an unknown task: err = %v", err)
	}
}

func TestTasksStart_AfterAReviewTheOutcomeIsNamed(t *testing.T) {
	env := tasksRig(t, reviewConfig)
	env.ProxyEnv = func(context.Context, parts.PartSettings, string) (proxySession, error) { return proxySession{}, nil }
	t.Setenv("FAKE_ISSUE", `{"number":32,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "32"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	if out, err := runTasks(t, env, "start"); err != nil {
		t.Fatalf("fix: %v\n%s", err, out)
	}
	t.Setenv("FAKE_REVIEW", `{"findings":[{"severity":"P1","file":"app.go","line":1,"summary":"wrong"}]}`)
	out, err := runTasks(t, env, "start")
	if err != nil || !strings.Contains(out, ", review on codex:gpt-6.3-astra") || !strings.Contains(out, "Back to a fix: the next aimux tasks start answers these findings") {
		t.Fatalf("start = %q, %v; want the outcome named", out, err)
	}
}

// A review that finds again what the fix before it was asked to fix stops the loop: the task needs you, and
// start says why, from the task screen.
func TestTasksStart_AStuckLoopSaysTheTaskNeedsYou(t *testing.T) {
	env := tasksRig(t, reviewConfig)
	env.ProxyEnv = func(context.Context, parts.PartSettings, string) (proxySession, error) { return proxySession{}, nil }
	t.Setenv("FAKE_ISSUE", `{"number":33,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "33"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	var out string
	for round := 1; round <= 2; round++ {
		t.Setenv("FAKE_REVIEW", "")
		t.Setenv("FAKE_LINE", fmt.Sprint(round)) // each fix changes something new
		if o, err := runTasks(t, env, "start"); err != nil {
			t.Fatalf("fix %d: %v\n%s", round, err, o)
		}
		t.Setenv("FAKE_REVIEW", `{"findings":[{"severity":"P1","file":"app.go","line":1,"summary":"still wrong"}]}`)
		o, err := runTasks(t, env, "start")
		if err != nil {
			t.Fatalf("review %d: %v\n%s", round, err, o)
		}
		if round == 1 && !strings.Contains(o, "Back to a fix") {
			t.Fatalf("after round 1 = %q, want another fix", o)
		}
		out = o
	}
	if !strings.Contains(out, "Needs you. Stuck:") || !strings.Contains(out, "came back in round 2") || !strings.Contains(out, "aimux tasks get") {
		t.Fatalf("after round 2 = %q", out)
	}
	if list, _ := runTasks(t, env, "--json"); !strings.Contains(list, `"status":"needs you"`) {
		t.Errorf("list = %s", list)
	}
	var id string
	if list, _ := runTasks(t, env, "--json"); strings.Contains(list, `"id":"`) {
		id = strings.SplitN(strings.SplitN(list, `"id":"`, 2)[1], `"`, 2)[0]
	}
	if got, _ := runTasks(t, env, "get", id, "--json"); !strings.Contains(got, `"stop":"stuck"`) {
		t.Errorf("get --json = %s; want the last review's stop", got)
	}
}

func TestStatusOf_FoundAndUnknown(t *testing.T) {
	env := tasksRig(t, "")
	t.Setenv("FAKE_ISSUE", `{"number":41,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "41"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	st, err := openTaskStore(env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	all, _ := st.List(context.Background(), store.Filter{})
	if got := statusOf(context.Background(), st, all[0].ID); got != task.StatusPending {
		t.Errorf("statusOf(the only task) = %q, want pending", got)
	}
	if got := statusOf(context.Background(), st, "t-nope"); got != "" {
		t.Errorf("statusOf(unknown) = %q, want empty", got)
	}
}

// drop ends a task: listed as dropped, never run again, its worktree removed and its branch kept; a second drop
// is refused.
func TestTasksDrop(t *testing.T) {
	env := tasksRig(t, roleConfig)
	t.Setenv("FAKE_ISSUE", `{"number":32,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "32"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	out, err := runTasks(t, env, "start", "--json") // a fix: the task gets a worktree and a branch
	var res map[string]any
	if err != nil || json.Unmarshal([]byte(out), &res) != nil {
		t.Fatalf("start = %s, %v", out, err)
	}
	id, _ := res["task"].(string)
	_, root := controller.TaskPaths(env.Home, env.Cwd)
	if _, err := os.Stat(filepath.Join(root, id)); err != nil {
		t.Fatalf("no worktree before the drop: %v", err)
	}
	out, err = runTasks(t, env, "drop", id)
	if err != nil || !strings.Contains(out, "dropped") || !strings.Contains(out, "worktree is removed") {
		t.Fatalf("drop = %s, %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(root, id)); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
	if branch := tasksGit(t, env.Cwd, "branch", "--list", "task/"+id); !strings.Contains(branch, "task/"+id) {
		t.Errorf("the branch is gone: %q", branch)
	}
	if list, _ := runTasks(t, env, "--json"); !strings.Contains(list, `"status":"dropped"`) {
		t.Errorf("list = %s", list)
	}
	if out, err := runTasks(t, env, "drop", id); err == nil {
		t.Errorf("dropped twice: %s", out)
	}
	if out, err := runTasks(t, env, "drop", "t-nope"); err == nil || !strings.Contains(out, "no task") {
		t.Errorf("unknown task: %s, %v", out, err)
	}
}

// A worktree holding changes of the owner's is never deleted by drop: the task is dropped, the worktree kept, and
// the output says so.
func TestTasksDrop_KeepsAWorktreeWithChanges(t *testing.T) {
	env := tasksRig(t, roleConfig)
	t.Setenv("FAKE_ISSUE", `{"number":34,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "34"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	out, err := runTasks(t, env, "start", "--json")
	var res map[string]any
	if err != nil || json.Unmarshal([]byte(out), &res) != nil {
		t.Fatalf("start = %s, %v", out, err)
	}
	id, _ := res["task"].(string)
	_, root := controller.TaskPaths(env.Home, env.Cwd)
	mine := filepath.Join(root, id, "notes.txt")
	if err := os.WriteFile(mine, []byte("the owner's notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = runTasks(t, env, "drop", id)
	if err != nil || !strings.Contains(out, "dropped") || !strings.Contains(out, "worktree is kept") {
		t.Fatalf("drop = %s, %v", out, err)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Errorf("the owner's file is gone: %v", err)
	}
}

// An approved task whose branch is not where the review read it (here: gone from this clone) is not ready to
// merge: get and the list say so, and retry asks for another review.
func TestTasksRetry_AnApprovalThatNoLongerCoversTheBranch(t *testing.T) {
	env := tasksRig(t, roleConfig)
	st, err := openTaskStore(env)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tk, err := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 33, Title: "t", Kind: task.KindBug, Priority: task.P2})
	if err != nil {
		t.Fatal(err)
	}
	_, fix, _ := st.ClaimNext(ctx, store.Next{Repo: tk.Repo, Kinds: []task.Kind{task.KindBug}, Session: "f", Model: "m", Vendor: "anthropic"})
	_ = st.EndFix(ctx, fix.ID, fix.Generation, "abc123")
	_, rev, _ := st.ClaimNext(ctx, store.Next{Repo: tk.Repo, Kinds: []task.Kind{task.KindBug}, Session: "r", Model: "codex:x", Vendor: "openai", Step: store.StepReview})
	if _, err := st.EndReview(ctx, rev.ID, rev.Generation, "abc123", nil); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if out, _ := runTasks(t, env, "get", tk.ID); !strings.Contains(out, "changed since review") || !strings.Contains(out, "not in this clone") {
		t.Errorf("get = %s", out)
	}
	if asJSON, _ := runTasks(t, env, "get", tk.ID, "--json"); !strings.Contains(asJSON, `"stats_known":false`) {
		t.Errorf("get --json = %s; want the branch's change marked unknown", asJSON)
	}
	if list, _ := runTasks(t, env, "--json"); !strings.Contains(list, `"status":"changed since review"`) {
		t.Errorf("list = %s", list)
	}
	out, err := runTasks(t, env, "retry", tk.ID, "--json")
	if err != nil || !strings.Contains(out, `"status":"ready for review"`) {
		t.Errorf("retry = %s, %v; want it back for a review, as JSON", out, err)
	}
}

// start says what it is about to run before the session starts: the task, the step, the model, where, how long
// it may take, and how to follow and stop it.
func TestTasksStart_SaysWhatItRuns(t *testing.T) {
	env := tasksRig(t, roleConfig)
	t.Setenv("FAKE_ISSUE", `{"number":35,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "35"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	out, err := runTasks(t, env, "start")
	if err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	first := strings.SplitN(out, "\n", 3)
	if len(first) < 2 || !strings.HasPrefix(first[0], "Fixing #35 on claude-opus-5-5 in ") || !strings.Contains(first[0], "(stops after 30m)") ||
		!strings.HasPrefix(first[1], "Follow it: aimux timeline ") || !strings.Contains(first[1], "Stop it: Ctrl+C") {
		t.Errorf("start began with:\n%s", out)
	}
	if out, err := runTasks(t, env, "start", "--json"); err == nil && strings.Contains(out, "Fixing #") {
		t.Errorf("--json printed the start line: %s", out)
	}
}

// heartbeat says a session still runs every interval, and stops when told.
func TestHeartbeat(t *testing.T) {
	was := heartbeatEvery
	heartbeatEvery = 5 * time.Millisecond
	defer func() { heartbeatEvery = was }()
	var b lockedBuffer
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() { heartbeat(&b, done, time.Now()); close(stopped) }()
	time.Sleep(30 * time.Millisecond)
	close(done)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("heartbeat did not stop")
	}
	if n := strings.Count(b.String(), "still running"); n < 2 {
		t.Errorf("%d lines in 30 ms at 5 ms: %q", n, b.String())
	}
}

// lockedBuffer is a bytes.Buffer two goroutines may write to.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// A timeout reads as it was given: 30m, 1m30s, 2h.
func TestTimeoutWords(t *testing.T) {
	for d, want := range map[time.Duration]string{30 * time.Minute: "30m", 90 * time.Second: "1m30s", 2 * time.Hour: "2h", 45 * time.Second: "45s", time.Hour + time.Minute: "1h1m"} {
		if got := timeoutWords(d); got != want {
			t.Errorf("timeoutWords(%s) = %q, want %q", d, got, want)
		}
	}
}

// retry on a task whose runner is gone (killed mid-session) releases it back to its queue; one whose runner still
// runs is left alone.
func TestTasksRetry_ReleasesATaskItsRunnerLeft(t *testing.T) {
	env := tasksRig(t, roleConfig)
	st, err := openTaskStore(env)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tk, _ := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 37, Title: "t", Kind: task.KindBug, Priority: task.P2})
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ClaimNext(ctx, store.Next{Repo: tk.Repo, Kinds: []task.Kind{task.KindBug}, Session: "0f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "m", RunnerPID: gone.Process.Pid}); err != nil {
		t.Fatal(err)
	}
	live, _ := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 38, Title: "t", Kind: task.KindBug, Priority: task.P2})
	if _, _, err := st.ClaimNext(ctx, store.Next{Repo: tk.Repo, Kinds: []task.Kind{task.KindBug}, Session: "1f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "m", RunnerPID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	// Nothing proves a run has ended (a command its agent started may outlive both), so a release is the owner's
	// word: a plain retry only says how.
	if _, err := runTasks(t, env, "retry", tk.ID); err == nil || !strings.Contains(err.Error(), "aimux tasks retry --abandoned "+tk.ID) {
		t.Fatalf("a plain retry of a running task: %v; want the --abandoned hint", err)
	}
	if got := taskStatus(t, env, tk.ID); got != task.StatusClaimed {
		t.Fatalf("a plain retry changed the task to %s", got)
	}
	out, err := runTasks(t, env, "retry", "--abandoned", tk.ID)
	if err != nil || !strings.Contains(out, "released") || !strings.Contains(out, "waiting") {
		t.Fatalf("retry --abandoned of a task whose runner is gone = %q, %v", out, err)
	}
	if _, err := runTasks(t, env, "retry", "--abandoned", live.ID); err == nil || !strings.Contains(err.Error(), "still runs") {
		t.Errorf("retry --abandoned of a task its runner still holds: %v", err)
	}
	// --abandoned is only for a running task: on one that waits it would quietly retry what still needs you.
	if _, err := runTasks(t, env, "retry", "--abandoned", tk.ID); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("retry --abandoned of a waiting task: %v; want refused", err)
	}
	if _, err := runTasks(t, env, "retry", "--abandoned", live.ID+"x"); err == nil {
		t.Error("retry --abandoned of an unknown task succeeded")
	}
}

func taskStatus(t *testing.T, env tasksEnv, id string) task.Status {
	t.Helper()
	st, err := openTaskStore(env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	return statusOf(context.Background(), st, id)
}

// The dashboard's queue endpoints serve the documents aimux tasks --json and aimux tasks get --json print: the
// same functions, so a page and a terminal cannot disagree.
func TestTaskReaders_ServeWhatTheCommandsPrint(t *testing.T) {
	env := tasksRig(t, roleConfig)
	ctx := context.Background()
	st, err := openTaskStore(env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 37, Title: "t", Kind: task.KindBug, Priority: task.P2}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	asJSON := func(v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	printed, err := runTasks(t, env, "--json")
	if err != nil {
		t.Fatal(err)
	}
	listed, err := taskListReader(env)(ctx)
	var rows []map[string]any
	if err != nil || json.Unmarshal([]byte(printed), &rows) != nil || len(rows) != 1 || asJSON(listed) != asJSON(rows) {
		t.Fatalf("the list reader serves %s, the command prints %s (%v)", asJSON(listed), printed, err)
	}
	id, _ := rows[0]["id"].(string)
	printed, err = runTasks(t, env, "get", id, "--json")
	if err != nil {
		t.Fatal(err)
	}
	screen, err := taskScreenReader(env)(ctx, id)
	var doc map[string]any
	if err != nil || json.Unmarshal([]byte(printed), &doc) != nil || asJSON(screen) != asJSON(doc) {
		t.Fatalf("the screen reader serves %s, the command prints %s (%v)", asJSON(screen), printed, err)
	}
	if _, err := taskScreenReader(env)(ctx, "t-nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown task: %v, want store.ErrNotFound", err)
	}
	empty := env
	empty.Home = t.TempDir()
	if doc, err := taskListReader(empty)(ctx); err != nil || asJSON(doc) != "[]" {
		t.Errorf("a home with no tasks: %s, %v", asJSON(doc), err)
	}
}

// The dashboard's diff endpoint reads a task's change through controller.ReadTaskDiff, and with a file that file's
// patch with its findings placed.
func TestTaskDiffReader(t *testing.T) {
	env := tasksRig(t, roleConfig)
	ctx := context.Background()
	st, err := openTaskStore(env)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 37, Title: "t", Kind: task.KindBug, Priority: task.P2})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	read := taskDiffReader(env)
	if _, err := read(ctx, tk.ID, "", false); err == nil || !strings.Contains(err.Error(), "not in this clone") {
		t.Errorf("a task with no branch yet: %v", err)
	}
	clone := env.Cwd
	tasksGit(t, clone, "checkout", "-q", "-b", "task/"+tk.ID)
	if err := os.WriteFile(filepath.Join(clone, "app.go"), []byte("package app\n\nvar x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tasksGit(t, clone, "commit", "-qam", "fix")
	tasksGit(t, clone, "checkout", "-q", "main")
	tasksGit(t, clone, "fetch", "-q", "origin")
	doc, err := read(ctx, tk.ID, "", false)
	d, ok := doc.(controller.TaskDiff)
	if err != nil || !ok || len(d.Files) != 1 || d.Files[0].Path != "app.go" {
		t.Fatalf("the change: %+v, %v", doc, err)
	}
	doc, err = read(ctx, tk.ID, "app.go", false)
	if p, ok := doc.(controller.TaskFilePatch); err != nil || !ok || p.Path != "app.go" || len(p.Lines) == 0 {
		t.Errorf("one file: %+v, %v", doc, err)
	}
	if _, err := read(ctx, tk.ID, "", true); err == nil || !strings.Contains(err.Error(), "no fix since") {
		t.Errorf("a round of a task with no review: %v", err)
	}
	if _, err := read(ctx, "t-nope", "", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown task: %v, want store.ErrNotFound", err)
	}
}

// The dashboard's actions do what aimux tasks retry and drop do, through the same controller functions.
func TestTaskActionReader(t *testing.T) {
	env := tasksRig(t, roleConfig)
	ctx := context.Background()
	st, err := openTaskStore(env)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 37, Title: "t", Kind: task.KindBug, Priority: task.P2})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	act := taskActionReader(env)
	var refusal *controller.TaskRefusal
	if _, err := act(ctx, tk.ID, "retry", false); !errors.As(err, &refusal) {
		t.Errorf("retry of a waiting task: %v, want a refusal", err)
	}
	doc, err := act(ctx, tk.ID, "drop", false)
	if r, ok := doc.(controller.TaskActionResult); err != nil || !ok || r.Status != "dropped" {
		t.Errorf("drop: %+v, %v", doc, err)
	}
	if _, err := act(ctx, tk.ID, "sweep", false); err == nil {
		t.Error("an action that is not one ran")
	}
}

// aimux tasks revise sends a task back with the owner's words, which the next fix answers.
func TestTasksRevise(t *testing.T) {
	env := tasksRig(t, roleConfig)
	ctx := context.Background()
	st, err := openTaskStore(env)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 37, Title: "t", Kind: task.KindBug, Priority: task.P2})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	out, err := runTasks(t, env, "revise", tk.ID, "keep", "the old flag name")
	if err != nil || !strings.Contains(out, "next fix answers") {
		t.Fatalf("revise: %q, %v", out, err)
	}
	st, _ = openTaskStore(env)
	notes, _ := st.OwnerNotes(ctx, tk.ID)
	_ = st.Close()
	if len(notes) != 1 || notes[0] != "keep the old flag name" {
		t.Errorf("notes = %v", notes)
	}
	if _, err := runTasks(t, env, "revise", tk.ID); err == nil {
		t.Error("revise with no words ran")
	}
	if _, err := runTasks(t, env, "revise", "t-nope", "x"); err == nil || !strings.Contains(err.Error(), "no task t-nope") {
		t.Errorf("an unknown task: %v", err)
	}
}

// aimux tasks accept refuses what is not approved, before it touches git or GitHub.
func TestTasksAccept_RefusesATaskNotApproved(t *testing.T) {
	env := tasksRig(t, roleConfig)
	ctx := context.Background()
	st, err := openTaskStore(env)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 37, Title: "t", Kind: task.KindBug, Priority: task.P2})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if _, err := runTasks(t, env, "accept", tk.ID); err == nil || !strings.Contains(err.Error(), "not approved") {
		t.Errorf("accept of a waiting task: %v", err)
	}
	if _, err := runTasks(t, env, "accept", "t-nope"); err == nil || !strings.Contains(err.Error(), "no task t-nope") {
		t.Errorf("accept of an unknown task: %v", err)
	}
}

// aimux tasks start --all runs steps until nothing waits, within a spending cap. A session whose spend the ledger
// cannot show stops the run after it, since the cap cannot be kept; the run says what it did and why it stopped.
func TestTasksStartAll_StopsWhenItCannotCountTheSpend(t *testing.T) {
	env := tasksRig(t, reviewConfig)
	env.ProxyEnv = func(context.Context, parts.PartSettings, string) (proxySession, error) {
		return proxySession{Env: []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/test-key"}, Hidden: []string{"test-key"}}, nil
	}
	t.Setenv("FAKE_ISSUE", `{"number":21,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
	if out, err := runTasks(t, env, "create", "21"); err != nil {
		t.Fatalf("create: %v\n%s", err, out)
	}
	out, err := runTasks(t, env, "start", "--all")
	if err != nil {
		t.Fatalf("start --all: %v\n%s", err, out)
	}
	for _, want := range []string{"Ready for review", "Stopped after 1 step", "could not be counted", "$20.00"} {
		if !strings.Contains(out, want) {
			t.Errorf("start --all lacks %q:\n%s", want, out)
		}
	}
	t.Setenv("FAKE_REVIEW", `{"findings":[]}`)
	js, err := runTasks(t, env, "start", "--all", "--json") // the review step, then the same stop
	var res struct {
		Steps int    `json:"steps"`
		Stop  string `json:"stop"`
	}
	if err != nil || json.Unmarshal([]byte(lastLine(js)), &res) != nil || res.Steps != 1 || res.Stop != "spend_unknown" {
		t.Errorf("start --all --json: %v\n%s", err, js)
	}
}

func TestTasksStartAll_Refusals(t *testing.T) {
	env := tasksRig(t, reviewConfig)
	for _, cap := range []string{"0", "-1", "NaN", "+Inf"} {
		if _, err := runTasks(t, env, "start", "--all", "--max-usd", cap); err == nil || !strings.Contains(err.Error(), "--max-usd must be above zero") {
			t.Errorf("--max-usd %s: %v", cap, err)
		}
	}
	if _, err := runTasks(t, env, "start", "--max-usd", "5"); err == nil || !strings.Contains(err.Error(), "--all") {
		t.Errorf("--max-usd without --all: %v", err)
	}
	out, err := runTasks(t, env, "start", "--all")
	if err != nil || !strings.Contains(out, "No task is waiting") {
		t.Errorf("nothing waiting: %v\n%s", err, out)
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

// meteredClaude is fakeClaude that also records one model call of its session in the ledger at $FAKE_LEDGER, as the
// model proxy would: 1M input tokens of claude-opus-5-5, so each session spends $4.00.
const meteredClaude = `#!/bin/sh
sid=""; prev=""
for a in "$@"; do [ "$prev" = "--session-id" ] && sid="$a"; prev="$a"; done
mkdir -p "$FAKE_LEDGER"
n=$(( $(cat "$FAKE_LEDGER/fake.jsonl" 2>/dev/null | wc -l) + 1 ))
printf '{"schema":"aimux.ledger/1","kind":"model_call","seq":%d,"writer":"fake","session":"%s","call":"c%d","at":"2026-12-21T07:00:00Z","gen_ai.request.model":"claude-opus-5-5","gen_ai.response.model":"claude-opus-5-5","gen_ai.usage.input_tokens":1000000,"gen_ai.usage.output_tokens":0,"aimux.outcome":"ok"}\n' "$n" "$sid" "$n" >> "$FAKE_LEDGER/fake.jsonl"
cat > /dev/null
printf 'package app // fixed %s\n' "$sid" > app.go
`

// startAllRig is a rig with n waiting tasks whose sessions the ledger prices at $4.00 each.
func startAllRig(t *testing.T, n int) tasksEnv {
	t.Helper()
	env := tasksRig(t, roleConfig)
	metered := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(metered, []byte(meteredClaude), 0o700); err != nil { // #nosec G306 -- an executable test script
		t.Fatal(err)
	}
	env.Claude = metered
	t.Setenv("FAKE_LEDGER", filepath.Join(env.Home, ".aimux", "ledger"))
	for i := range n {
		t.Setenv("FAKE_ISSUE", fmt.Sprintf(`{"number":%d,"title":"t%d","body":"","state":"OPEN","labels":[{"name":"bug"}]}`, 30+i, i))
		if out, err := runTasks(t, env, "create", strconv.Itoa(30+i)); err != nil {
			t.Fatalf("create: %v\n%s", err, out)
		}
	}
	return env
}

func TestTasksStartAll_RunsEveryWaitingTask(t *testing.T) {
	env := startAllRig(t, 2)
	out, err := runTasks(t, env, "start", "--all")
	if err != nil || strings.Count(out, "Ready for review") != 2 || !strings.Contains(out, "Stopped after 2 steps, $8.00 of $20.00 spent: no task waits.") {
		t.Fatalf("start --all: %v\n%s", err, out)
	}
}

func TestTasksStartAll_StopsAtTheCap(t *testing.T) {
	env := startAllRig(t, 2)
	out, err := runTasks(t, env, "start", "--all", "--max-usd", "6")
	if err != nil || strings.Count(out, "Ready for review") != 1 || !strings.Contains(out, "Stopped after 1 step, $4.00 of $6.00 spent: the next step could take the run past its cap") {
		t.Fatalf("start --all --max-usd 6: %v\n%s", err, out)
	}
}

// The model proxy is checked again before every step: one that stopped answering, or another listener on its
// port, ends the run before a session gets its credentials.
func TestTasksStartAll_ChecksTheProxyBeforeEachStep(t *testing.T) {
	env := startAllRig(t, 2)
	calls := 0
	env.ProxyEnv = func(context.Context, parts.PartSettings, string) (proxySession, error) {
		calls++
		if calls > 1 {
			return proxySession{}, errors.New("the model proxy on port 7385 did not prove it holds the key")
		}
		return proxySession{Env: []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/test-key"}, Hidden: []string{"test-key"}}, nil
	}
	out, err := runTasks(t, env, "start", "--all")
	if err == nil || !strings.Contains(err.Error(), "did not prove") || strings.Count(out, "Ready for review") != 1 || !strings.Contains(out, "Stopped after 1 step") {
		t.Fatalf("a proxy that fails its check before step 2: %v\n%s", err, out)
	}
}

// A session that ran and changed nothing still spent: with no ledger record of it, the run stops.
func TestTasksStartAll_ASessionThatRanAndChangedNothingIsCounted(t *testing.T) {
	env := tasksRig(t, roleConfig)
	t.Setenv("FAKE_CHANGE", "none")
	for _, n := range []string{"41", "42"} {
		t.Setenv("FAKE_ISSUE", `{"number":`+n+`,"title":"t","body":"","state":"OPEN","labels":[{"name":"bug"}]}`)
		if out, err := runTasks(t, env, "create", n); err != nil {
			t.Fatalf("create: %v\n%s", err, out)
		}
	}
	out, err := runTasks(t, env, "start", "--all")
	if err != nil || !strings.Contains(out, "Stopped after 1 step") || !strings.Contains(out, "could not be counted") {
		t.Fatalf("a blocked session with no ledger record: %v\n%s", err, out)
	}
}

// --all refuses a model proxy whose ledger is off: the run's spend could not be counted, so its cap not kept.
func TestTasksStartAll_RefusesAProxyWithItsLedgerOff(t *testing.T) {
	env := startAllRig(t, 1)
	env.ProxyEnv = func(context.Context, parts.PartSettings, string) (proxySession, error) {
		return proxySession{Env: []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/test-key"}, Hidden: []string{"test-key"}, LedgerOff: true}, nil
	}
	out, err := runTasks(t, env, "start", "--all")
	if err == nil || !strings.Contains(err.Error(), "ledger is off") || strings.Contains(out, "Ready for review") {
		t.Fatalf("a proxy with its ledger off: %v\n%s", err, out)
	}
}

// The review model's proxy answer is held to the same rule: a ledger that is off refuses the run.
func TestTasksStartAll_RefusesTheReviewProxyWithItsLedgerOff(t *testing.T) {
	env := tasksRig(t, reviewConfig)
	env.ProxyEnv = func(_ context.Context, _ parts.PartSettings, model string) (proxySession, error) {
		return proxySession{Env: []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/test-key"}, Hidden: []string{"test-key"}, LedgerOff: model == "codex:gpt-6.3-astra"}, nil
	}
	if _, err := runTasks(t, env, "start", "--all"); err == nil || !strings.Contains(err.Error(), "ledger is off") {
		t.Fatalf("a review proxy with its ledger off: %v", err)
	}
}

// A write the ledger failed leaves no trace in the file: the proxy counts it. A count that changed since the step
// before (failures, or a restart that reset it) means that step's spend may be short, and the run stops.
func TestTasksStartAll_StopsWhenTheProxyLostLedgerWrites(t *testing.T) {
	env := startAllRig(t, 2)
	var failed uint64 // one more failed write on each check: the first check sees none
	env.ProxyEnv = func(context.Context, parts.PartSettings, string) (proxySession, error) {
		defer func() { failed++ }()
		return proxySession{Env: []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/test-key"}, Hidden: []string{"test-key"}, LedgerFailed: failed}, nil
	}
	out, err := runTasks(t, env, "start", "--all")
	if err == nil || !strings.Contains(err.Error(), "lost") || strings.Count(out, "Ready for review") != 1 || !strings.Contains(out, "Stopped after 1 step") {
		t.Fatalf("lost ledger writes during step 1: %v\n%s", err, out)
	}
}

// A proxy that restarted between steps reset its count of failed writes: a write the step lost before the
// restart would not show, so a new start time stops the run too.
func TestTasksStartAll_StopsWhenTheProxyRestarted(t *testing.T) {
	env := startAllRig(t, 2)
	started := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	env.ProxyEnv = func(context.Context, parts.PartSettings, string) (proxySession, error) {
		defer func() { started = started.Add(time.Minute) }() // each check sees a newer start: a restart
		return proxySession{Env: []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/test-key"}, Hidden: []string{"test-key"}, StartedAt: started}, nil
	}
	out, err := runTasks(t, env, "start", "--all")
	if err == nil || !strings.Contains(err.Error(), "restarted") || strings.Count(out, "Ready for review") != 1 {
		t.Fatalf("a proxy that restarted after step 1: %v\n%s", err, out)
	}
}

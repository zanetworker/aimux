package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/correlator"
	"github.com/zanetworker/aimux/internal/cost"
	"github.com/zanetworker/aimux/internal/discovery"
	"github.com/zanetworker/aimux/internal/jsonl"
	"github.com/zanetworker/aimux/internal/statusdetect"
	"github.com/zanetworker/aimux/internal/subagent"
	"github.com/zanetworker/aimux/internal/trace"
)

// Claude is a Provider implementation for the Claude Code CLI.
type Claude struct {
	// ProjectsDir is where the session store reads transcripts
	// (SessionFile, Fingerprint); "": ~/.claude/projects.
	ProjectsDir string
	// RegistryDir is Claude Code's session registry that LiveSessions
	// reads; "": ~/.claude/sessions.
	RegistryDir string

	liveMu sync.Mutex
	lives  map[time.Duration]*discovery.LiveCache // one registry reader per ttl (liveCache)
}

func (c *Claude) Name() string { return "claude" }

// Discover finds all running Claude Code processes, then enriches each agent
// with CWD, tmux session, session JSONL data, and estimated cost. SDK-spawned
// agents sharing the same directory and model are grouped into single entries.
func (c *Claude) Discover() ([]agent.Agent, error) {
	agents, err := discovery.ScanProcesses()
	if err != nil {
		return nil, err
	}
	return c.discoverFromAgents(agents, discovery.ListTmuxSessions(), nil)
}

// DiscoverWithSnapshot uses a shared ps/tmux snapshot instead of running
// its own subprocess calls.
func (c *Claude) DiscoverWithSnapshot(snap *discovery.Snapshot) ([]agent.Agent, error) {
	agents := discovery.ScanProcessesFromOutput(snap.PsOutput)
	return c.discoverFromAgents(agents, snap.TmuxSessions, snap)
}

// discoverFromAgents enriches the scanned processes; snap, when not nil,
// supplies parents and start times so no per-process ps runs.
func (c *Claude) discoverFromAgents(agents []agent.Agent, tmuxSessions []discovery.TmuxSession, snap *discovery.Snapshot) ([]agent.Agent, error) {
	home, _ := os.UserHomeDir()
	projectsDir := filepath.Join(home, ".claude", "projects")

	// Batch CWD and start-time lookups in parallel — each is a subprocess
	// call (~50-100ms) that blocks when done sequentially per agent.
	c.batchResolveProcessInfo(agents, snap)

	// Claude Code records each running session's ID by PID. It is more
	// accurate than the command line (stale after /clear or a fork) and than
	// start-time file matching.
	// Read through the shared reader, so the state service's holders right
	// after reuse this read (and its ps) instead of making their own.
	registry := c.liveCache(discovery.LiveTTL).Registry()
	fromRegistry := make(map[int]bool)
	for i := range agents {
		fromRegistry[i] = applyRegistryEntry(&agents[i], registry)
	}

	// Match tmux sessions: try name-based first (cheap), then PID-based
	// fallback for aimux-launched sessions where the CWD changed.
	for i := range agents {
		if agents[i].WorkingDir != "" {
			agents[i].TMuxSession = discovery.MatchTmuxSession(tmuxSessions, agents[i].WorkingDir)
		}
		if agents[i].TMuxSession == "" && agents[i].PID > 0 {
			agents[i].TMuxSession = discovery.MatchTmuxSessionByPID(tmuxSessions, agents[i].PID)
		}
	}

	// Phase 1: match session files sequentially (cheap glob + stat calls,
	// needs assignedFiles tracking to avoid double-claiming).
	// The transcript is normally in the working directory's project folder:
	// look there first (one stat) before searching every project folder.
	cwdOf := make(map[string]string)
	for i := range agents {
		if fromRegistry[i] {
			cwdOf[agents[i].SessionID] = agents[i].WorkingDir
		}
	}
	assignSessionFiles(agents, fromRegistry,
		func(id string) string { return discovery.FindSessionFileAt(id, cwdOf[id], projectsDir) },
		func(a *agent.Agent, assigned map[string]bool) { c.matchSessionFile(a, projectsDir, assigned) })
	for i := range agents {
		agents[i].ProviderName = "claude"
		if agents[i].Name == "" {
			agents[i].Name = agents[i].ShortProject()
		}
	}

	// Phase 2: parse all matched session files in parallel (expensive I/O).
	c.batchParseSessionFiles(agents)

	// Tag subagent relationships from process tree before dedup.
	correlator.TagFromProcessTree(agents, snap.ParentPID)

	// Deduplicate: group SDK agents by (WorkingDir, Model), CLI by PID.
	// Subagents are excluded — they'll be nested under parents in the TUI.
	agents = deduplicateAgents(agents)

	return agents, nil
}

// batchResolveProcessInfo resolves CWD and start time for all agents: the
// working directories with one lsof, the start times from snap, and with
// one ps per process (in parallel) only for those snap lacks.
func (c *Claude) batchResolveProcessInfo(agents []agent.Agent, snap *discovery.Snapshot) {
	pids := make([]int, len(agents))
	for i := range agents {
		pids[i] = agents[i].PID
	}
	cwds := discovery.GetProcessCwds(pids)

	type result struct {
		idx       int
		startTime time.Time
	}
	ch := make(chan result, len(agents))
	asked := 0
	for i := range agents {
		if agents[i].WorkingDir == "" {
			agents[i].WorkingDir = cwds[agents[i].PID]
		}
		if !agents[i].StartTime.IsZero() {
			continue
		}
		if t, ok := snap.StartTime(agents[i].PID); ok {
			agents[i].StartTime = t
			continue
		}
		asked++
		go func(idx, pid int) { ch <- result{idx, getProcessStartTime(pid)} }(i, agents[i].PID)
	}
	for range asked {
		r := <-ch
		agents[r.idx].StartTime = r.startTime
	}
}

// assignSessionFiles gives each agent its session file. Agents known from
// Claude's registry go first: their ID is authoritative, so their files are
// reserved before any other agent falls back to matching by start time and
// could claim one of them. A registry agent whose file does not exist yet
// stays without one rather than borrowing another session's.
func assignSessionFiles(agents []agent.Agent, fromRegistry map[int]bool, find func(id string) string, fallback func(a *agent.Agent, assigned map[string]bool)) {
	assigned := make(map[string]bool)
	for i := range agents {
		if !fromRegistry[i] {
			continue
		}
		if f := find(agents[i].SessionID); f != "" {
			assigned[f] = true
			agents[i].SessionFile = f
		} else {
			agents[i].Status = agent.StatusActive
		}
	}
	for i := range agents {
		if !fromRegistry[i] {
			fallback(&agents[i], assigned)
		}
	}
}

// applyRegistryEntry sets the agent's session ID (and working dir, if
// unknown) from Claude's registry. It reports whether an entry was applied.
// An entry whose recorded start time differs from the process's by more than
// two seconds belongs to an earlier process that had the same PID.
func applyRegistryEntry(inst *agent.Agent, registry map[int]discovery.ClaudeRegistryEntry) bool {
	e, ok := registry[inst.PID]
	if !ok {
		return false
	}
	if started, ok := e.StartedAt(); ok && !inst.StartTime.IsZero() {
		if d := inst.StartTime.Sub(started); d > 2*time.Second || d < -2*time.Second {
			return false
		}
	}
	inst.SessionID = e.SessionID
	if inst.WorkingDir == "" {
		inst.WorkingDir = e.CWD
	}
	return true
}

// matchSessionFile finds the session file for an agent (cheap: glob + stat).
// Must be called sequentially to respect assignedFiles tracking.
func (c *Claude) matchSessionFile(inst *agent.Agent, projectsDir string, assignedFiles map[string]bool) {
	sessionFile := ""
	if inst.SessionID != "" {
		sessionFile = discovery.FindSessionFileAt(inst.SessionID, inst.WorkingDir, projectsDir)
	}
	if sessionFile == "" && inst.WorkingDir != "" {
		sessionFile = c.matchSessionFileByStartTime(inst.StartTime, inst.WorkingDir, assignedFiles)
	}

	if sessionFile != "" {
		assignedFiles[sessionFile] = true
		inst.SessionFile = sessionFile
	} else {
		inst.Status = agent.StatusActive
	}
}

// batchParseSessionFiles parses all matched session files in parallel.
func (c *Claude) batchParseSessionFiles(agents []agent.Agent) {
	type parseResult struct {
		idx    int
		info   discovery.SessionInfo
		status agent.Status
	}

	// Count agents that need parsing
	var toparse []int
	for i := range agents {
		if agents[i].SessionFile != "" {
			toparse = append(toparse, i)
		}
	}

	ch := make(chan parseResult, len(toparse))
	for _, idx := range toparse {
		go func(i int) {
			r := parseResult{idx: i}
			info, err := discovery.ParseSessionFile(agents[i].SessionFile)
			if err == nil {
				r.info = info
				r.status = statusdetect.DetectFromJSONL(agents[i].SessionFile, 8192)
			}
			ch <- r
		}(idx)
	}

	for range toparse {
		r := <-ch
		inst := &agents[r.idx]
		if r.info.SessionID == "" && r.info.MessageCount == 0 {
			continue
		}
		if inst.SessionID == "" {
			inst.SessionID = r.info.SessionID
		}
		inst.GitBranch = r.info.GitBranch
		if inst.Model == "" && r.info.Model != "" {
			inst.Model = r.info.Model
		}
		inst.TokensIn = r.info.TokensIn
		inst.TokensOut = r.info.TokensOut
		inst.LastAction = r.info.LastAction
		inst.LastActivity = r.info.LastTimestamp
		inst.EstCostUSD = cost.Calculate(
			inst.Model,
			r.info.TokensIn,
			r.info.TokensOut,
			r.info.CacheReadTokens,
			r.info.CacheWriteTokens,
		)
		// The transcript guess: an input to the session state service
		// (controller.LocalActivity's fallback), which decides what the
		// TUI and the dashboard show; the registry and hook markers win.
		inst.Status = r.status
	}
}

// discoverRecentSessions finds idle Claude sessions — one per project directory,
// using the newest session file from the last 24 hours. Only shows projects that
// don't already have a running process.
func (c *Claude) discoverRecentSessions(running []agent.Agent, projectsDir string) []agent.Agent {
	cutoff := time.Now().Add(-24 * time.Hour)

	// Collect all identifiers from running agents for dedup
	runningIDs := make(map[string]bool)
	runningDirs := make(map[string]bool)
	runningFiles := make(map[string]bool)
	for _, a := range running {
		if a.SessionID != "" {
			runningIDs[a.SessionID] = true
		}
		if a.WorkingDir != "" {
			runningDirs[a.WorkingDir] = true
		}
		if a.SessionFile != "" {
			runningFiles[a.SessionFile] = true
		}
	}

	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil
	}

	// Collect candidate files (cheap: just stat calls, no parsing)
	type candidate struct {
		dirKey     string
		derivedDir string
		filePath   string
		modTime    time.Time
	}
	var candidates []candidate

	for _, dirEntry := range entries {
		if !dirEntry.IsDir() {
			continue
		}
		dirKey := dirEntry.Name()

		derivedDir := decodeDirKey(dirKey)
		if derivedDir != "" && runningDirs[derivedDir] {
			continue
		}

		subdir := filepath.Join(projectsDir, dirKey)
		newestPath, newestMod := newestJSONL(subdir, cutoff)
		if newestPath == "" || runningFiles[newestPath] {
			continue
		}

		candidates = append(candidates, candidate{dirKey, derivedDir, newestPath, newestMod})
	}

	// Parse all candidate session files in parallel
	type parseResult struct {
		idx  int
		info discovery.SessionInfo
		err  error
	}
	ch := make(chan parseResult, len(candidates))
	for i, c := range candidates {
		go func(idx int, path string) {
			info, err := discovery.ParseSessionFile(path)
			ch <- parseResult{idx, info, err}
		}(i, c.filePath)
	}

	results := make([]parseResult, len(candidates))
	for range candidates {
		r := <-ch
		results[r.idx] = r
	}

	var agents []agent.Agent
	for i, c := range candidates {
		r := results[i]
		if r.err != nil {
			continue
		}
		info := r.info

		if info.SessionID != "" && runningIDs[info.SessionID] {
			continue
		}

		a := agent.Agent{
			PID:          0,
			SessionID:    info.SessionID,
			ProviderName: "claude",
			SessionFile:  c.filePath,
			Status:       agent.StatusIdle,
			Source:       agent.SourceCLI,
			GroupCount:   1,
			GroupPIDs:    []int{},
			Model:        info.Model,
			TokensIn:     info.TokensIn,
			TokensOut:    info.TokensOut,
			LastAction:   info.LastAction,
			GitBranch:    info.GitBranch,
		}

		a.EstCostUSD = cost.Calculate(
			info.Model,
			info.TokensIn,
			info.TokensOut,
			info.CacheReadTokens,
			info.CacheWriteTokens,
		)

		if c.derivedDir != "" {
			a.WorkingDir = c.derivedDir
			a.Name = filepath.Base(c.derivedDir)
		} else {
			a.Name = c.dirKey
		}

		if !info.LastTimestamp.IsZero() {
			a.LastActivity = info.LastTimestamp
			a.StartTime = info.LastTimestamp
		} else {
			a.LastActivity = c.modTime
			a.StartTime = c.modTime
		}

		agents = append(agents, a)
	}

	return agents
}

// newestJSONL returns the path and mod time of the most recently modified
// .jsonl file in dir that was modified after cutoff. Returns ("", zero) if none.
func newestJSONL(dir string, cutoff time.Time) (string, time.Time) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return "", time.Time{}
	}
	var bestPath string
	var bestMod time.Time
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
			continue
		}
		info, err := f.Info()
		if err != nil || info.ModTime().Before(cutoff) {
			continue
		}
		if info.ModTime().After(bestMod) {
			bestPath = filepath.Join(dir, f.Name())
			bestMod = info.ModTime()
		}
	}
	return bestPath, bestMod
}

// decodeDirKey attempts to reverse Claude's dir-key encoding. Claude encodes
// working directory paths by replacing "/" with "-". The result has a leading
// "-" (from the leading "/"). This decoding tries the naive replacement first,
// then progressively tries to fix common patterns (github.com, dots in paths)
// by checking if the decoded path exists on disk.
func decodeDirKey(key string) string {
	if !strings.HasPrefix(key, "-") {
		return ""
	}

	// Naive: replace all hyphens with /
	naive := strings.ReplaceAll(key, "-", "/")

	// Check if it exists
	if _, err := os.Stat(naive); err == nil {
		return naive
	}

	// Try common fix: "github/com" -> "github.com"
	fixed := strings.ReplaceAll(naive, "github/com", "github.com")
	if _, err := os.Stat(fixed); err == nil {
		return fixed
	}

	// Try reconstructing by walking from root. For each segment after the
	// leading /, check if the segment exists. If not, try joining it with
	// the next segment using "-" or "." instead of "/".
	parts := strings.Split(naive[1:], "/") // skip leading /
	path := "/"
	for i := 0; i < len(parts); i++ {
		candidate := filepath.Join(path, parts[i])
		if _, err := os.Stat(candidate); err == nil {
			path = candidate
			continue
		}
		// Try joining with next segment using hyphen
		if i+1 < len(parts) {
			hyphenJoin := filepath.Join(path, parts[i]+"-"+parts[i+1])
			if _, err := os.Stat(hyphenJoin); err == nil {
				path = hyphenJoin
				i++ // skip next part
				continue
			}
			// Try dot join
			dotJoin := filepath.Join(path, parts[i]+"."+parts[i+1])
			if _, err := os.Stat(dotJoin); err == nil {
				path = dotJoin
				i++
				continue
			}
		}
		// Give up on reconstruction, use what we have
		for j := i; j < len(parts); j++ {
			path = filepath.Join(path, parts[j])
		}
		break
	}

	if _, err := os.Stat(path); err == nil {
		return path
	}

	// Last resort: return the naive decode
	return naive
}

// deduplicateAgents groups SDK agents sharing the same (WorkingDir, Model) into
// single entries with a GroupCount. CLI agents are kept separate by PID since
// deduplicateAgents groups SDK/VSCode agents by (WorkingDir, Model) and keeps
// CLI agents as distinct entries by PID. Subagents (tagged by TagFromProcessTree)
// are passed through without dedup — they'll be nested in the TUI.
func deduplicateAgents(agents []agent.Agent) []agent.Agent {
	groups := make(map[string]*agent.Agent)
	order := make([]string, 0) // preserve discovery order
	var subagents []agent.Agent

	for i := range agents {
		a := &agents[i]

		// Subagents pass through — they'll be nested under parents in the TUI.
		if a.IsSubagent() {
			subagents = append(subagents, *a)
			continue
		}

		var key string
		switch a.Source {
		case agent.SourceSDK:
			key = fmt.Sprintf("sdk:%s:%s", a.WorkingDir, a.Model)
		case agent.SourceVSCode:
			key = fmt.Sprintf("vsc:%s:%s", a.WorkingDir, a.Model)
		default:
			key = fmt.Sprintf("cli:pid:%d", a.PID)
		}

		if existing, ok := groups[key]; ok {
			// Merge into existing: keep the more active one, accumulate count
			existing.GroupCount++
			existing.GroupPIDs = append(existing.GroupPIDs, a.PID)
			// Keep the one with more recent activity
			if a.LastActivity.After(existing.LastActivity) {
				pid := existing.PID
				gpids := existing.GroupPIDs
				gc := existing.GroupCount
				*existing = *a
				existing.GroupPIDs = append([]int{pid}, gpids...)
				existing.GroupCount = gc
			}
		} else {
			copy := *a
			copy.GroupCount = 1
			copy.GroupPIDs = []int{a.PID}
			groups[key] = &copy
			order = append(order, key)
		}
	}

	result := make([]agent.Agent, 0, len(groups)+len(subagents))
	for _, key := range order {
		result = append(result, *groups[key])
	}
	result = append(result, subagents...)
	return result
}

// matchSessionFileByStartTime finds the session file whose first timestamp
// best matches this process's start time. This correctly pairs each Claude
// process with its own session file, even when multiple sessions share a
// directory. Falls back to newest-unassigned if start time can't be obtained.
func (c *Claude) matchSessionFileByStartTime(startTime time.Time, workingDir string, assignedFiles map[string]bool) string {
	files := discovery.SessionFilesForDir(workingDir)
	if len(files) == 0 {
		return ""
	}

	// Try timing-based match first.
	if !startTime.IsZero() {
		var bestFile string
		var bestDelta time.Duration = 1<<63 - 1

		for _, f := range files {
			if assignedFiles[f] {
				continue
			}
			firstTS := sessionFirstTimestamp(f)
			if firstTS.IsZero() {
				continue
			}
			delta := firstTS.Sub(startTime)
			if delta < 0 {
				delta = -delta
			}
			if delta < bestDelta {
				bestDelta = delta
				bestFile = f
			}
		}
		if bestFile != "" {
			return bestFile
		}
	}

	// Fallback: newest unassigned file.
	var newest string
	var newestTime time.Time
	for _, f := range files {
		if assignedFiles[f] {
			continue
		}
		info, err := os.Stat(f)
		if err == nil && info.ModTime().After(newestTime) {
			newest = f
			newestTime = info.ModTime()
		}
	}
	return newest
}

// sessionFirstTimestamp reads the first timestamp from a Claude JSONL file.
func sessionFirstTimestamp(path string) time.Time {
	f, err := os.Open(path) // #nosec G304
	if err != nil {
		return time.Time{}
	}
	defer func() { _ = f.Close() }()

	scanner := jsonl.NewScanner(f)
	for scanner.Scan() {
		var entry struct {
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal(scanner.Bytes(), &entry) == nil && entry.Timestamp != "" {
			if ts, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err == nil {
				return ts
			}
		}
	}
	return time.Time{}
}

func (c *Claude) ResumeCommand(a agent.Agent) *exec.Cmd {
	bin := findBinary("claude")
	var cmd *exec.Cmd
	if a.SessionID != "" {
		cmd = exec.Command(bin, "--resume", a.SessionID) // #nosec G204
	} else if a.WorkingDir != "" {
		cmd = exec.Command(bin, "--continue") // #nosec G204
	} else {
		return nil
	}
	if a.WorkingDir != "" {
		cmd.Dir = a.WorkingDir
	}
	return cmd
}

// CanEmbed returns true because Claude's TUI works inside an embedded PTY.
func (c *Claude) CanEmbed() bool { return true }

// FindSessionFile resolves the session/trace file for a Claude agent.
// It first tries the session ID lookup, then falls back to finding the
// newest JSONL in the agent's working directory.
func (c *Claude) FindSessionFile(a agent.Agent) string {
	if a.SessionID != "" {
		if sf := discovery.FindSessionFileDefault(a.SessionID); sf != "" {
			return sf
		}
	}
	if a.WorkingDir != "" {
		files := discovery.SessionFilesForDir(a.WorkingDir)
		if len(files) > 0 {
			var newest string
			var newestTime time.Time
			for _, f := range files {
				info, err := os.Stat(f)
				if err == nil && info.ModTime().After(newestTime) {
					newest = f
					newestTime = info.ModTime()
				}
			}
			return newest
		}
	}
	return ""
}

// RecentDirs returns recently-used project directories from Claude's
// session history (~/.claude/projects/). Each subdirectory is a dir-key
// (the encoded working directory path). The newest .jsonl in each
// subdirectory determines LastUsed.
func (c *Claude) RecentDirs(max int) []RecentDir {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	projectsDir := filepath.Join(home, ".claude", "projects")
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil
	}

	var dirs []RecentDir
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		subdir := filepath.Join(projectsDir, e.Name())
		newest := newestFileModTime(subdir, "*.jsonl")
		if newest.IsZero() {
			continue
		}
		// Decode dir-key to absolute path
		absPath := decodeDirKey(e.Name())
		if absPath == "" {
			absPath = e.Name() // fallback to raw key
		}
		dirs = append(dirs, RecentDir{
			Path:     absPath,
			LastUsed: newest,
		})
	}

	// Sort by most recent first
	sort.Slice(dirs, func(i, j int) bool {
		return dirs[i].LastUsed.After(dirs[j].LastUsed)
	})

	if max > 0 && len(dirs) > max {
		dirs = dirs[:max]
	}
	return dirs
}

// SpawnCommand builds the exec.Cmd to launch a new Claude session.
//
// Flags:
//   - --model <model> if model is set and not "default"
//   - --dangerously-skip-permissions if mode == "bypass"
//   - --permission-mode plan if mode == "plan"
func (c *Claude) SpawnCommand(dir, model, mode string) *exec.Cmd {
	bin := findBinary("claude")
	var args []string

	if model != "" && model != "default" {
		args = append(args, "--model", model)
	}

	// A mode Claude Code does not have adds no flag: its own default, which asks. A launch refuses it earlier.
	modeArgs, _ := c.ModeArgs(mode)
	args = append(args, modeArgs...)

	cmd := exec.Command(bin, args...) // #nosec G204
	cmd.Dir = dir
	return cmd
}

// SpawnArgs returns the available models and modes for launching Claude.
func (c *Claude) SpawnArgs() SpawnArgs {
	return SpawnArgs{
		Models: []string{"default", "opus", "sonnet", "haiku"},
		Modes:  append([]string(nil), Modes...),
	}
}

// OTELEnv returns env vars to enable Claude Code's OTEL tracing.
// Sets both generic and signal-specific endpoints with explicit paths
// to avoid OTEL SDK path-appending issues across different Node.js
// SDK versions. Uses http/protobuf protocol (port 4318).
func (c *Claude) OTELEnv(endpoint string) string {
	return fmt.Sprintf(
		"CLAUDE_CODE_ENABLE_TELEMETRY=1 "+
			"OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf "+
			"OTEL_EXPORTER_OTLP_ENDPOINT=%s "+
			"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=%s/v1/logs "+
			"OTEL_EXPORTER_OTLP_LOGS_PROTOCOL=http/protobuf "+
			"OTEL_METRICS_EXPORTER=otlp "+
			"OTEL_LOGS_EXPORTER=otlp "+
			"OTEL_LOG_USER_PROMPTS=1 "+
			"OTEL_LOG_TOOL_DETAILS=1 "+
			"OTEL_METRIC_EXPORT_INTERVAL=30000 "+
			"OTEL_LOGS_EXPORT_INTERVAL=2000 ",
		endpoint, endpoint,
	)
}

func (c *Claude) OTELServiceName() string { return "claude-code" }

// SubagentAttrKeys returns the OTEL attribute names Claude uses for subagent identity.
func (c *Claude) SubagentAttrKeys() subagent.AttrKeys {
	return subagent.AttrKeys{
		ID:       "agent_id",
		Type:     "agent_type",
		ParentID: "parent_agent_id",
	}
}

func findBinary(name string) string {
	path, err := exec.LookPath(name)
	if err != nil {
		return name
	}
	return path
}

// ParseTrace reads a Claude JSONL session file and parses it into trace turns.
func (c *Claude) ParseTrace(filePath string) ([]trace.Turn, error) {
	data, err := os.ReadFile(filePath) // #nosec G304
	if err != nil {
		return nil, fmt.Errorf("read Claude trace %s: %w", filePath, err)
	}
	return parseClaudeJSONL(string(data)), nil
}

// traceTailWindow is the first read size of ParseTraceTail; it doubles until
// the window holds enough turns or covers the file.
var traceTailWindow int64 = 1 << 20

// ParseTraceTail returns at least the last n turns of a session (all of them
// if it has fewer), reading only as much of the end of the file as needed:
// session files grow to hundreds of MB. Turn numbers count from the start of
// the part read, not of the session.
func (c *Claude) ParseTraceTail(filePath string, n int) ([]trace.Turn, error) {
	f, err := os.Open(filePath) // #nosec G304 -- a session file the caller found
	if err != nil {
		return nil, fmt.Errorf("read Claude trace %s: %w", filePath, err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("read Claude trace %s: %w", filePath, err)
	}
	size := fi.Size()
	for window := traceTailWindow; ; window *= 2 {
		start := max(size-window, 0)
		buf := make([]byte, size-start)
		if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
			return nil, fmt.Errorf("read Claude trace %s: %w", filePath, err)
		}
		data := string(buf)
		if start > 0 {
			// Start at a line boundary, and drop the first turn, which may
			// have begun before the window.
			if i := strings.IndexByte(data, '\n'); i >= 0 {
				data = data[i+1:]
			} else {
				data = ""
			}
		}
		turns := parseClaudeJSONL(data)
		if start == 0 {
			return turns, nil
		}
		if len(turns) > n {
			return turns[1:], nil
		}
	}
}

// --- Claude JSONL trace parsing ---

type claudeContentBlock struct {
	blockType     string
	text          string
	raw           string // a text block as written (text is trimmed)
	toolName      string
	toolSnippet   string
	toolInput     string
	toolUseID     string
	toolFilePath  string
	editOldString string
	editNewString string
	writeContent  string
}

type claudeToolResultEntry struct {
	toolUseID string
	content   string
	isError   bool
}

type claudeJSONLEntry struct {
	entryType      string
	timestamp      time.Time
	isHumanMessage bool
	textContent    string
	hookFeedback   string // a Stop hook's feedback (isMeta string content): a step, not a message
	taskNote       string // a background task's notification: a step, not a message
	blocks         []claudeContentBlock
	tokensIn       int64
	tokensOut      int64
	model          string
	hasToolResults bool
	toolResults    []claudeToolResultEntry
}

func parseClaudeRawEntry(line string) claudeJSONLEntry {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return claudeJSONLEntry{}
	}

	var e claudeJSONLEntry
	_ = json.Unmarshal(raw["type"], &e.entryType)

	var tsStr string
	if err := json.Unmarshal(raw["timestamp"], &tsStr); err == nil {
		e.timestamp, _ = time.Parse(time.RFC3339Nano, tsStr)
	}

	switch e.entryType {
	case "user":
		e.parseClaudeUser(raw)
	case "assistant":
		e.parseClaudeAssistant(raw)
	case "attachment":
		e.parseClaudeQueuedCommand(raw)
	}

	return e
}

// parseClaudeQueuedCommand reads a message typed while Claude was busy:
// Claude Code saves it as an attachment of type queued_command rather than a
// user entry, so it is turned into one. A background task's notification
// delivered the same way (commandMode task-notification) becomes a step.
// Other attachments are ignored.
func (e *claudeJSONLEntry) parseClaudeQueuedCommand(raw map[string]json.RawMessage) {
	var att struct {
		Type        string          `json:"type"`
		Prompt      string          `json:"prompt"`
		CommandMode string          `json:"commandMode"`
		Origin      json.RawMessage `json:"origin"`
	}
	if err := json.Unmarshal(raw["attachment"], &att); err != nil || att.Type != "queued_command" || strings.TrimSpace(att.Prompt) == "" {
		e.entryType = ""
		return
	}
	e.entryType = "user"
	if att.CommandMode == "task-notification" || isTaskNotification(map[string]json.RawMessage{"origin": att.Origin}, att.Prompt) {
		e.taskNote = strings.TrimSpace(att.Prompt)
		return
	}
	e.isHumanMessage = true
	e.textContent = att.Prompt
}

func (e *claudeJSONLEntry) parseClaudeUser(raw map[string]json.RawMessage) {
	msgRaw := raw["message"]
	if msgRaw == nil {
		return
	}

	var msgObj map[string]json.RawMessage
	if err := json.Unmarshal(msgRaw, &msgObj); err != nil {
		return
	}

	contentRaw := msgObj["content"]
	if contentRaw == nil {
		return
	}

	// Try as simple string (human message). Text Claude Code injects is
	// marked isMeta and is never the person's: a Stop hook's feedback
	// becomes a step of the turn; the rest (such as a caveat) is skipped.
	var contentStr string
	if err := json.Unmarshal(contentRaw, &contentStr); err == nil {
		var meta bool
		_ = json.Unmarshal(raw["isMeta"], &meta)
		if meta {
			if strings.HasPrefix(strings.TrimSpace(contentStr), stopHookPrefix) {
				e.hookFeedback = strings.TrimSpace(contentStr)
			}
			return
		}
		if isTaskNotification(raw, contentStr) {
			e.taskNote = strings.TrimSpace(contentStr)
			return
		}
		e.isHumanMessage = true
		e.textContent = contentStr
		return
	}

	// Try as array: tool_result blocks, or a prompt stored as blocks (sent
	// through the ACP adapter, or typed with a pasted image).
	var contentArr []map[string]interface{}
	if err := json.Unmarshal(contentRaw, &contentArr); err == nil {
		var texts []string
		for _, item := range contentArr {
			itemType, _ := item["type"].(string)
			if itemType == "text" {
				if text, ok := item["text"].(string); ok {
					texts = append(texts, text)
				}
			}
			if itemType == "tool_result" {
				e.hasToolResults = true
				tr := claudeToolResultEntry{}
				tr.toolUseID, _ = item["tool_use_id"].(string)
				if isErr, ok := item["is_error"].(bool); ok {
					tr.isError = isErr
				}
				switch c := item["content"].(type) {
				case string:
					tr.content = c
				case []interface{}:
					var parts []string
					for _, block := range c {
						if bm, ok := block.(map[string]interface{}); ok {
							if text, ok := bm["text"].(string); ok {
								parts = append(parts, text)
							}
						}
					}
					tr.content = strings.Join(parts, "\n")
				}
				e.toolResults = append(e.toolResults, tr)
			}
		}
		prompt := strings.Join(texts, "\n")
		var meta bool // text Claude Code injects, such as a loaded skill
		_ = json.Unmarshal(raw["isMeta"], &meta)
		if !e.hasToolResults && !meta && prompt != "" && !strings.HasPrefix(prompt, "[Request interrupted") {
			e.isHumanMessage = true
			e.textContent = prompt
			return
		}
	}

	e.isHumanMessage = false
}

func (e *claudeJSONLEntry) parseClaudeAssistant(raw map[string]json.RawMessage) {
	msgRaw := raw["message"]
	if msgRaw == nil {
		return
	}

	var msgObj map[string]json.RawMessage
	if err := json.Unmarshal(msgRaw, &msgObj); err != nil {
		return
	}

	// Parse model name
	if modelRaw := msgObj["model"]; modelRaw != nil {
		_ = json.Unmarshal(modelRaw, &e.model)
	}

	if usageRaw := msgObj["usage"]; usageRaw != nil {
		var usage struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		}
		_ = json.Unmarshal(usageRaw, &usage)
		e.tokensIn = usage.InputTokens
		e.tokensOut = usage.OutputTokens
	}

	var blocks []map[string]interface{}
	if err := json.Unmarshal(msgObj["content"], &blocks); err != nil {
		return
	}

	for _, block := range blocks {
		blockType, _ := block["type"].(string)
		switch blockType {
		case "text":
			text, _ := block["text"].(string)
			raw := text
			text = strings.TrimSpace(text)
			if text != "" {
				e.blocks = append(e.blocks, claudeContentBlock{
					blockType: "text",
					text:      text,
					raw:       raw,
				})
			}
		case "tool_use":
			name, _ := block["name"].(string)
			id, _ := block["id"].(string)
			snippet, fullInput := "", ""
			var editOld, editNew, filePath, writeContent string
			if input, ok := block["input"].(map[string]interface{}); ok {
				snippet = claudeToolInputSnippet(name, input)
				fullInput = claudeToolInput(name, input)
				if fp, ok := input["file_path"].(string); ok {
					filePath = fp
				}
				if name == "Edit" {
					if old, ok := input["old_string"].(string); ok {
						editOld = old
					}
					if ns, ok := input["new_string"].(string); ok {
						editNew = ns
					}
				}
				if name == "Write" {
					if c, ok := input["content"].(string); ok {
						writeContent = c
					}
				}
			}
			e.blocks = append(e.blocks, claudeContentBlock{
				blockType:     "tool_use",
				toolName:      name,
				toolSnippet:   snippet,
				toolInput:     fullInput,
				toolUseID:     id,
				toolFilePath:  filePath,
				editOldString: editOld,
				editNewString: editNew,
				writeContent:  writeContent,
			})
		}
	}
}

// stopHookPrefix starts the text Claude Code saves for a Stop hook's feedback.
const stopHookPrefix = "Stop hook feedback:"

// stopHookMessage is a Stop hook's feedback without its prefix and the hook's
// command ("[/path/hook.py]: "): the first line of what the hook said.
func stopHookMessage(feedback string) string {
	msg := strings.TrimSpace(strings.TrimPrefix(feedback, stopHookPrefix))
	if strings.HasPrefix(msg, "[") {
		if i := strings.Index(msg, "]: "); i > 0 {
			msg = msg[i+3:]
		}
	}
	msg, _, _ = strings.Cut(msg, "\n")
	return strings.TrimSpace(msg)
}

// isTaskNotification reports a background task's notification, which Claude
// Code saves as a user entry: marked by its origin, or by its opening tag.
func isTaskNotification(raw map[string]json.RawMessage, content string) bool {
	var origin struct {
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(raw["origin"], &origin)
	return origin.Kind == "task-notification" || strings.HasPrefix(strings.TrimSpace(content), "<task-notification>")
}

// taskNoteStep is a background task's notification as a step: its summary,
// and its result (or the summary) as the step's detail.
func taskNoteStep(note string) trace.ToolSpan {
	summary := tagText(note, "summary")
	if summary == "" {
		summary = "Background task finished"
	}
	status := tagText(note, "status")
	detail := tagText(note, "result")
	if detail == "" {
		detail = summary
	}
	return trace.ToolSpan{Name: "Background task", Snippet: summary, Input: detail,
		Success: status == "" || status == "completed"}
}

// tagText is the trimmed text between <tag> and </tag>, or "".
func tagText(s, tag string) string {
	_, rest, ok := strings.Cut(s, "<"+tag+">")
	if !ok {
		return ""
	}
	inner, _, ok := strings.Cut(rest, "</"+tag+">")
	if !ok {
		return ""
	}
	return strings.TrimSpace(inner)
}

func parseClaudeJSONL(data string) []trace.Turn {
	var entries []claudeJSONLEntry
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		e := parseClaudeRawEntry(line)
		if e.entryType != "" {
			entries = append(entries, e)
		}
	}

	var turns []trace.Turn
	var current *trace.Turn
	turnNum := 0

	// Index of tool_use_id -> pointer to the ToolSpan (across turns).
	pendingTools := make(map[string]*trace.ToolSpan)

	for _, e := range entries {
		switch e.entryType {
		case "user":
			if e.isHumanMessage && e.textContent != "" {
				if current != nil {
					turns = append(turns, *current)
				}
				turnNum++
				current = &trace.Turn{
					Number:    turnNum,
					Timestamp: e.timestamp,
					UserText:  e.textContent,
				}
				for _, line := range strings.Split(e.textContent, "\n") {
					trimmed := strings.TrimSpace(line)
					if trimmed != "" {
						current.UserLines = append(current.UserLines, trimmed)
					}
				}
			} else if e.hookFeedback != "" && current != nil {
				current.Actions = append(current.Actions, trace.ToolSpan{
					Name: "Stop hook", Snippet: stopHookMessage(e.hookFeedback), Input: e.hookFeedback, Success: true,
				})
			} else if e.taskNote != "" && current != nil {
				current.Actions = append(current.Actions, taskNoteStep(e.taskNote))
			} else if e.hasToolResults {
				for _, tr := range e.toolResults {
					if span, ok := pendingTools[tr.toolUseID]; ok {
						span.Success = !tr.isError
						if tr.isError {
							errMsg := tr.content
							if len(errMsg) > 200 {
								errMsg = errMsg[:200]
							}
							span.ErrorMsg = errMsg
						}
						delete(pendingTools, tr.toolUseID)
					}
				}
			}

		case "assistant":
			if current == nil {
				turnNum++
				current = &trace.Turn{
					Number:    turnNum,
					Timestamp: e.timestamp,
				}
			}
			current.TokensIn += e.tokensIn
			current.TokensOut += e.tokensOut

			if !e.timestamp.IsZero() {
				current.EndTime = e.timestamp
			}

			if e.model != "" && current.Model == "" {
				current.Model = e.model
			}

			for _, block := range e.blocks {
				switch block.blockType {
				case "text":
					// block.text is trimmed and non-empty (parseClaudeRawEntry).
					if current.OutputText != "" {
						current.OutputText += "\n\n"
					}
					current.OutputText += block.text
					if current.OutputRaw != "" {
						current.OutputRaw += "\n\n"
					}
					current.OutputRaw += block.raw
					for _, line := range strings.Split(block.text, "\n") {
						trimmed := strings.TrimRight(line, " \t\r")
						if strings.TrimSpace(trimmed) != "" {
							current.OutputLines = append(current.OutputLines, trimmed)
						}
					}
				case "tool_use":
					span := trace.ToolSpan{
						Name:      block.toolName,
						Snippet:   block.toolSnippet,
						Input:     block.toolInput,
						Success:   true,
						ToolUseID: block.toolUseID,
						FilePath:  block.toolFilePath,
						OldString: block.editOldString,
						NewString: block.editNewString,
						Content:   block.writeContent,
					}
					current.Actions = append(current.Actions, span)
					if block.toolUseID != "" {
						idx := len(current.Actions) - 1
						pendingTools[block.toolUseID] = &current.Actions[idx]
					}
				}
			}
		}
	}

	if current != nil {
		turns = append(turns, *current)
	}

	// Calculate per-turn cost using the cost package
	for i := range turns {
		turns[i].CostUSD = trace.EstimateTurnCost(turns[i].Model, turns[i].TokensIn, turns[i].TokensOut)
	}

	return turns
}

// claudeToolInputSnippet extracts a human-readable snippet from tool input.
func claudeToolInputSnippet(toolName string, input map[string]interface{}) string {
	switch toolName {
	case "Bash":
		if cmd, ok := input["command"].(string); ok {
			cmd = strings.TrimSpace(cmd)
			if len(cmd) > 60 {
				cmd = cmd[:57] + "..."
			}
			return "$ " + cmd
		}
	case "Read":
		if path, ok := input["file_path"].(string); ok {
			return path
		}
	case "Write":
		if path, ok := input["file_path"].(string); ok {
			return path
		}
	case "Edit":
		if path, ok := input["file_path"].(string); ok {
			return path
		}
	case "Grep":
		if pattern, ok := input["pattern"].(string); ok {
			return "/" + pattern + "/"
		}
	case "Glob":
		if pattern, ok := input["pattern"].(string); ok {
			return pattern
		}
	case "Task":
		if desc, ok := input["description"].(string); ok {
			return desc
		}
	case "WebSearch":
		if query, ok := input["query"].(string); ok {
			return query
		}
	case "WebFetch":
		if url, ok := input["url"].(string); ok {
			if len(url) > 50 {
				url = url[:47] + "..."
			}
			return url
		}
	}
	return ""
}

// claudeToolInput returns the full, untruncated input of a tool call: the
// command, pattern, query, url, description or path. Unknown tools give "".
func claudeToolInput(toolName string, input map[string]interface{}) string {
	key := ""
	switch toolName {
	case "Bash":
		key = "command"
	case "Read", "Write", "Edit":
		key = "file_path"
	case "Grep", "Glob":
		key = "pattern"
	case "Task":
		key = "description"
	case "WebSearch":
		key = "query"
	case "WebFetch":
		key = "url"
	default:
		return ""
	}
	v, _ := input[key].(string)
	return strings.TrimSpace(v)
}

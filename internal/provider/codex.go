package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/cost"
	"github.com/zanetworker/aimux/internal/discovery"
	"github.com/zanetworker/aimux/internal/jsonl"
	"github.com/zanetworker/aimux/internal/statusdetect"
	"github.com/zanetworker/aimux/internal/subagent"
	"github.com/zanetworker/aimux/internal/trace"
)

// Codex is a Provider implementation for the OpenAI Codex CLI.
type Codex struct{}

func (c *Codex) Name() string { return "codex" }

// Discover finds running Codex CLI processes and recent session files.
// Running processes are discovered via ps; recent sessions (last 24h) without
// a running process are shown as idle so they can be resumed.
func (c *Codex) Discover() ([]agent.Agent, error) {
	out, err := exec.Command("ps", "aux").Output()
	if err != nil {
		return nil, fmt.Errorf("ps aux: %w", err)
	}
	return c.discoverFromLines(discovery.PsLines(string(out)), discovery.ListTmuxSessions())
}

// DiscoverWithSnapshot uses a shared ps/tmux snapshot.
func (c *Codex) DiscoverWithSnapshot(snap *discovery.Snapshot) ([]agent.Agent, error) {
	return c.discoverFromLines(discovery.PsLines(snap.PsOutput), snap.TmuxSessions)
}

func (c *Codex) discoverFromLines(lines []string, tmuxSessions []discovery.TmuxSession) ([]agent.Agent, error) {
	var agents []agent.Agent
	for _, line := range lines {
		if !isCodexProcess(line) {
			continue
		}
		a := c.parseProcess(line)
		if a != nil {
			agents = append(agents, *a)
		}
	}

	agents = c.dedup(agents)

	for i := range agents {
		c.enrichAgent(&agents[i], tmuxSessions)
	}

	return agents, nil
}

// isCodexProcess returns true if a ps line represents a Codex CLI process
// worth tracking.
func isCodexProcess(line string) bool {
	fields := strings.Fields(line)
	if len(fields) < 11 {
		return false
	}

	cmd := strings.Join(fields[10:], " ")

	// Must contain "codex" somewhere in the command
	if !strings.Contains(cmd, "codex") {
		return false
	}

	// Exclude non-session processes
	if strings.Contains(cmd, "app-server") {
		return false
	}
	if strings.Contains(cmd, "mcp-server") {
		return false
	}
	if strings.Contains(cmd, "grep") || strings.Contains(cmd, "aimux") {
		return false
	}
	// Exclude tmux sessions
	if strings.Contains(cmd, "tmux") {
		return false
	}

	// Must be an actual codex binary (not a random script mentioning codex)
	binary := fields[10]
	isCLI := strings.HasSuffix(binary, "/codex") || binary == "codex"
	isNode := (binary == "node" || strings.HasSuffix(binary, "/node")) &&
		strings.Contains(cmd, "/codex")
	if !isCLI && !isNode {
		return false
	}

	return true
}

func (c *Codex) parseProcess(line string) *agent.Agent {
	fields := strings.Fields(line)
	if len(fields) < 11 {
		return nil
	}

	pid, err := strconv.Atoi(fields[1])
	if err != nil {
		return nil
	}

	cpu, _ := strconv.ParseFloat(fields[2], 64)
	rss, _ := strconv.ParseUint(fields[5], 10, 64)

	cmd := strings.Join(fields[10:], " ")
	binary := fields[10]

	// Determine source
	source := agent.SourceCLI
	if strings.Contains(cmd, ".vscode") {
		source = agent.SourceVSCode
	}

	// Detect if this is the node wrapper vs native binary
	isNodeWrapper := (binary == "node" || strings.HasSuffix(binary, "/node"))

	// Extract model if specified
	model := codexExtractFlag(cmd, "--model")
	if model == "" {
		model = codexExtractFlag(cmd, "-m")
	}

	// Extract sandbox mode
	perm := codexExtractFlag(cmd, "--sandbox")
	if perm == "" {
		perm = codexExtractFlag(cmd, "-s")
	}
	if strings.Contains(cmd, "--dangerously-bypass-approvals-and-sandbox") {
		perm = "bypass"
	}
	if strings.Contains(cmd, "--full-auto") {
		perm = "full-auto"
	}
	if perm == "" {
		perm = "default"
	}

	return &agent.Agent{
		PID:            pid,
		CPUPercent:     cpu,
		MemoryMB:       rss / 1024,
		Source:         source,
		Model:          model,
		ProviderName:   "codex",
		PermissionMode: perm,
		Status:         agent.StatusUnknown,
		StartTime:      getProcessStartTime(pid),
		LastActivity:   time.Now(),
		Name: fmt.Sprintf("codex-%s", func() string {
			if isNodeWrapper {
				return "node"
			}
			return "native"
		}()),
	}
}

// dedup removes node wrapper processes when the native binary is also present
// (same session), and groups by process tree. Separate sessions in the same
// directory remain as separate entries.
func (c *Codex) dedup(agents []agent.Agent) []agent.Agent {
	// First resolve CWDs
	for i := range agents {
		if agents[i].WorkingDir == "" {
			// #nosec G204
			if cwd, err := exec.Command("lsof", "-a", "-d", "cwd", "-p", strconv.Itoa(agents[i].PID), "-Fn").Output(); err == nil {
				for _, line := range strings.Split(string(cwd), "\n") {
					if strings.HasPrefix(line, "n/") {
						agents[i].WorkingDir = line[1:]
						break
					}
				}
			}
			// Fallback to /proc or pwdx-style
			if agents[i].WorkingDir == "" {
				// #nosec G204
				if cwd, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(agents[i].PID)).Output(); err == nil {
					if cd := codexExtractFlag(string(cwd), "-C"); cd != "" {
						agents[i].WorkingDir = cd
					} else if cd := codexExtractFlag(string(cwd), "--cd"); cd != "" {
						agents[i].WorkingDir = cd
					}
				}
			}
		}
	}

	if len(agents) <= 1 {
		return agents
	}

	// Find each process's root ancestor within the Codex process set.
	pids := make([]int, len(agents))
	for i, a := range agents {
		pids[i] = a.PID
	}
	roots := findProcessRoots(pids)

	// Group by root PID — processes sharing a root are the same session.
	groups := make(map[int]*agent.Agent)
	var order []int

	for i := range agents {
		a := &agents[i]
		root := roots[a.PID]
		if existing, ok := groups[root]; ok {
			existing.GroupCount++
			existing.GroupPIDs = append(existing.GroupPIDs, a.PID)
		} else {
			copy := *a
			copy.GroupCount = 1
			copy.GroupPIDs = []int{a.PID}
			groups[root] = &copy
			order = append(order, root)
		}
	}

	result := make([]agent.Agent, 0, len(groups))
	for _, k := range order {
		result = append(result, *groups[k])
	}
	return result
}

// enrichAgent resolves CWD, matches a tmux session, and finds the latest session file.
func (c *Codex) enrichAgent(a *agent.Agent, tmuxSessions []discovery.TmuxSession) {
	// Resolve CWD if not already set
	if a.WorkingDir == "" {
		if cwd, err := getCwd(a.PID); err == nil {
			a.WorkingDir = cwd
		}
	}

	// Match tmux session
	if a.WorkingDir != "" {
		a.TMuxSession = discovery.MatchTmuxSession(tmuxSessions, a.WorkingDir)
	}

	a.Name = a.ShortProject()

	// Find the most recent session file for this CWD
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	sessionsDir := filepath.Join(home, ".codex", "sessions")

	sessionFile := c.findSessionFile(sessionsDir, a.WorkingDir)
	if sessionFile == "" {
		return
	}

	// Don't show stale session files for recently started agents.
	// If the session file was last modified more than 30s before the agent
	// started, it belongs to a previous session.
	if info, err := os.Stat(sessionFile); err == nil {
		if !a.StartTime.IsZero() && info.ModTime().Before(a.StartTime.Add(-30*time.Second)) {
			return
		}
	}

	a.SessionFile = sessionFile

	// Parse session for metadata
	info := c.parseSession(sessionFile)
	if info.sessionID != "" {
		a.SessionID = info.sessionID
	}
	if info.model != "" && a.Model == "" {
		a.Model = info.model
	}
	if info.tokensIn > 0 || info.tokensOut > 0 {
		a.TokensIn = info.tokensIn
		a.TokensOut = info.tokensOut
		a.EstCostUSD = codexSessionCost(a.Model, info.tokensIn, info.tokensOut, info.cachedIn)
	}
	if !info.lastTimestamp.IsZero() {
		a.LastActivity = info.lastTimestamp
	}
	if a.SessionFile != "" {
		// The transcript guess, the state service's fallback for a harness
		// without a registry (controller.LocalActivity).
		a.Status = statusdetect.DetectFromJSONL(a.SessionFile, 8192)
	} else {
		// No session file — running process is likely active
		a.Status = agent.StatusActive
	}
	if info.cwd != "" && a.WorkingDir == "" {
		a.WorkingDir = info.cwd
	}
}

// getCwd resolves the current working directory for a PID.
func getCwd(pid int) (string, error) {
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn").Output() // #nosec G204
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "n/") {
			return line[1:], nil
		}
	}
	return "", fmt.Errorf("cwd not found for pid %d", pid)
}

type codexSessionInfo struct {
	sessionID     string
	cwd           string
	model         string
	lastTimestamp time.Time
	tokensIn      int64
	tokensOut     int64
	cachedIn      int64
}

// findSessionFile finds the most recent Codex session file matching a CWD.
// Only considers files modified in the last 24 hours. Returns "" if no
// matching recent file is found.
func (c *Codex) findSessionFile(sessionsDir, workingDir string) string {
	cutoff := time.Now().Add(-24 * time.Hour)

	var candidates []string
	_ = filepath.Walk(sessionsDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		// Only consider recent files
		if info.ModTime().Before(cutoff) {
			return nil
		}
		candidates = append(candidates, path)
		return nil
	})

	if len(candidates) == 0 {
		return ""
	}

	// Find the newest file that matches the CWD
	var best string
	var bestTime time.Time

	for _, path := range candidates {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}

		// Must match the working directory
		if workingDir != "" {
			meta := c.readSessionMeta(path)
			if meta.cwd != "" && meta.cwd != workingDir {
				continue
			}
		}

		if info.ModTime().After(bestTime) {
			best = path
			bestTime = info.ModTime()
		}
	}

	// No fallback — only return files that actually match the CWD

	return best
}

// readSessionMeta reads just the first session_meta line from a Codex JSONL.
func (c *Codex) readSessionMeta(path string) codexSessionInfo {
	f, err := os.Open(path) // #nosec G304
	if err != nil {
		return codexSessionInfo{}
	}
	defer func() { _ = f.Close() }()

	scanner := jsonl.NewScanner(f)

	for scanner.Scan() {
		var entry struct {
			Type    string `json:"type"`
			Payload struct {
				ID  string `json:"id"`
				CWD string `json:"cwd"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}
		if entry.Type == "session_meta" {
			return codexSessionInfo{
				sessionID: entry.Payload.ID,
				cwd:       entry.Payload.CWD,
			}
		}
	}
	return codexSessionInfo{}
}

// parseSession reads a Codex JSONL session for metadata including token usage.
func (c *Codex) parseSession(path string) codexSessionInfo {
	f, err := os.Open(path) // #nosec G304
	if err != nil {
		return codexSessionInfo{}
	}
	defer func() { _ = f.Close() }()

	var info codexSessionInfo
	scanner := jsonl.NewScanner(f)

	for scanner.Scan() {
		var entry struct {
			Timestamp string          `json:"timestamp"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}

		if entry.Type == "session_meta" {
			var meta struct {
				ID    string `json:"id"`
				CWD   string `json:"cwd"`
				Model string `json:"model"`
			}
			if json.Unmarshal(entry.Payload, &meta) == nil {
				info.sessionID = meta.ID
				info.cwd = meta.CWD
				if meta.Model != "" {
					info.model = meta.Model
				}
			}
		}

		// Current Codex records the model a turn runs on in its turn context; the last turn's is the session's.
		if entry.Type == "turn_context" {
			var turn struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(entry.Payload, &turn) == nil && turn.Model != "" {
				info.model = turn.Model
			}
		}

		// Extract token counts from event_msg with type=token_count
		if entry.Type == "event_msg" {
			var evt struct {
				Type string `json:"type"`
				Info struct {
					TotalTokenUsage struct {
						InputTokens       int64 `json:"input_tokens"`
						CachedInputTokens int64 `json:"cached_input_tokens"`
						OutputTokens      int64 `json:"output_tokens"`
					} `json:"total_token_usage"`
				} `json:"info"`
			}
			if json.Unmarshal(entry.Payload, &evt) == nil && evt.Type == "token_count" {
				info.tokensIn = evt.Info.TotalTokenUsage.InputTokens
				info.tokensOut = evt.Info.TotalTokenUsage.OutputTokens
				info.cachedIn = evt.Info.TotalTokenUsage.CachedInputTokens
			}
		}

		// Extract model from response entries
		var modelEntry struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(scanner.Bytes(), &modelEntry) == nil && modelEntry.Model != "" {
			info.model = modelEntry.Model
		}

		if entry.Timestamp != "" {
			if ts, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err == nil {
				info.lastTimestamp = ts
			}
		}
	}

	return info
}

func (c *Codex) ResumeCommand(a agent.Agent) *exec.Cmd {
	bin := findBinary("codex")
	// --no-alt-screen prevents Codex's TUI from fighting with aimux's
	// Bubble Tea for the alternate screen buffer.
	if a.SessionID != "" {
		cmd := exec.Command(bin, "resume", "--no-alt-screen", a.SessionID) // #nosec G204
		if a.WorkingDir != "" {
			cmd.Dir = a.WorkingDir
		}
		return cmd
	}
	if a.WorkingDir != "" {
		cmd := exec.Command(bin, "resume", "--no-alt-screen", "--last") // #nosec G204
		cmd.Dir = a.WorkingDir
		return cmd
	}
	return nil
}

// CanEmbed returns false — Codex's TUI hangs inside an embedded PTY even
// with --no-alt-screen. Use trace view + J to jump out instead.
func (c *Codex) CanEmbed() bool { return false }

// FindSessionFile resolves the session/trace file for a Codex agent.
// Returns "" if the agent has no WorkingDir or if the session file is stale
// (not modified in the last 24 hours).
func (c *Codex) FindSessionFile(a agent.Agent) string {
	if a.WorkingDir == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	sessionsDir := filepath.Join(home, ".codex", "sessions")
	sf := c.findSessionFile(sessionsDir, a.WorkingDir)
	if sf == "" {
		return ""
	}
	// Stale file check: files must be modified in last 24h
	info, err := os.Stat(sf)
	if err != nil {
		return ""
	}
	if time.Since(info.ModTime()) > 24*time.Hour {
		return ""
	}
	return sf
}

// RecentDirs returns recently-used project directories from Codex's
// session history (~/.codex/sessions/). Scans recursively for .jsonl
// files from the last 30 days, reads session_meta for CWD, deduplicates
// by path, sorts by newest first, and caps at max.
func (c *Codex) RecentDirs(max int) []RecentDir {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	sessionsDir := filepath.Join(home, ".codex", "sessions")
	cutoff := time.Now().Add(-30 * 24 * time.Hour)
	byPath := make(map[string]*RecentDir)

	_ = filepath.Walk(sessionsDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if info.IsDir() {
			return nil
		}
		if filepath.Ext(path) != ".jsonl" {
			return nil
		}
		if info.ModTime().Before(cutoff) {
			return nil
		}

		cwd := extractCodexCWD(path)
		if cwd == "" {
			return nil
		}

		if existing, ok := byPath[cwd]; ok {
			if info.ModTime().After(existing.LastUsed) {
				existing.LastUsed = info.ModTime()
			}
		} else {
			byPath[cwd] = &RecentDir{
				Path:     cwd,
				LastUsed: info.ModTime(),
			}
		}
		return nil
	})

	result := make([]RecentDir, 0, len(byPath))
	for _, rd := range byPath {
		result = append(result, *rd)
	}

	// Sort by most recent first
	sort.Slice(result, func(i, j int) bool {
		return result[i].LastUsed.After(result[j].LastUsed)
	})

	if max > 0 && len(result) > max {
		result = result[:max]
	}
	return result
}

// SpawnCommand builds the exec.Cmd to launch a new Codex session.
//
// Flags:
//   - --no-alt-screen always
//   - --model <model> if model is set and not "default"
//   - --full-auto if mode == "full-auto"
//   - --sandbox workspace-write if mode is empty or "default"
func (c *Codex) SpawnCommand(dir, model, mode string) *exec.Cmd {
	bin := findBinary("codex")
	args := []string{"--no-alt-screen"}

	if model != "" && model != "default" {
		args = append(args, "--model", model)
	}

	// A mode Codex does not have keeps its workspace sandbox, never no sandbox flag. A launch refuses it earlier.
	modeArgs, err := c.ModeArgs(mode)
	if err != nil {
		modeArgs = codexDefaultMode
	}
	args = append(args, modeArgs...)

	cmd := exec.Command(bin, args...) // #nosec G204
	cmd.Dir = dir
	return cmd
}

// SpawnArgs returns the available models and modes for launching Codex.
func (c *Codex) SpawnArgs() SpawnArgs {
	return SpawnArgs{
		Models: []string{"default", "o3", "o4-mini"},
		Modes:  append([]string(nil), Modes...),
	}
}

// OTELEnv returns env vars to enable Codex CLI's OTEL tracing.
// Codex exports both traces (session spans) and log events.
func (c *Codex) OTELEnv(endpoint string) string {
	return fmt.Sprintf(
		"OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf "+
			"OTEL_EXPORTER_OTLP_ENDPOINT=%s "+
			"OTEL_TRACES_EXPORTER=otlp "+
			"OTEL_LOGS_EXPORTER=otlp ",
		endpoint,
	)
}

func (c *Codex) OTELServiceName() string { return "codex-cli" }

// SubagentAttrKeys returns zero AttrKeys — Codex doesn't support subagent tracking.
func (c *Codex) SubagentAttrKeys() subagent.AttrKeys {
	return subagent.AttrKeys{}
}

// codexExtractFlag extracts the value following a CLI flag from a command string.
func codexExtractFlag(args, flag string) string {
	fields := strings.Fields(args)
	for i, f := range fields {
		if f == flag && i+1 < len(fields) {
			return fields[i+1]
		}
	}
	return ""
}

// ParseTrace reads a Codex JSONL session file and parses it into trace turns.
func (c *Codex) ParseTrace(filePath string) ([]trace.Turn, error) {
	data, err := os.ReadFile(filePath) // #nosec G304
	if err != nil {
		return nil, fmt.Errorf("read Codex trace %s: %w", filePath, err)
	}
	return parseCodexJSONL(string(data)), nil
}

// --- Codex JSONL trace parsing ---

// parseCodexJSONL parses Codex CLI session JSONL into trace turns.
// Codex format uses: session_meta, event_msg (user_message, token_count),
// response_item (message role=assistant, function_call, function_call_output).
func parseCodexJSONL(data string) []trace.Turn {
	var turns []trace.Turn
	var current *trace.Turn
	turnNum := 0
	// call_id -> index in current.Actions. An index, not a pointer: appending later calls may move the
	// slice, and a result written through an old pointer would be lost.
	pendingCalls := make(map[string]int)
	// Codex reports running token totals; each turn holds the share since the previous turn ended.
	var totalIn, totalOut, baseIn, baseOut int64
	openedByEvent := false // the turn was opened by a user_message event, which a UserMessage item may repeat
	startTurn := func(ts time.Time, text string, fromItem bool) {
		// In the item form, a turn opened by the records before the first prompt holds nothing yet: the
		// prompt takes its place. The older form keeps that turn, so its turn numbers, which saved labels
		// and notes are found by, stay the same.
		if fromItem && current != nil && len(current.UserLines) == 0 && len(current.Actions) == 0 && len(current.OutputLines) == 0 {
			current = nil
			turnNum--
		}
		if current != nil {
			turns = append(turns, *current)
		}
		baseIn, baseOut = totalIn, totalOut
		openedByEvent = !fromItem
		turnNum++
		current = &trace.Turn{Number: turnNum, Timestamp: ts}
		for _, l := range strings.Split(text, "\n") {
			if trimmed := strings.TrimSpace(l); trimmed != "" {
				current.UserLines = append(current.UserLines, trimmed)
			}
		}
		clear(pendingCalls)
	}

	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}

		var entryType string
		_ = json.Unmarshal(raw["type"], &entryType)

		var ts time.Time
		var tsStr string
		if err := json.Unmarshal(raw["timestamp"], &tsStr); err == nil {
			ts, _ = time.Parse(time.RFC3339Nano, tsStr)
		}

		switch entryType {
		case "event_msg":
			var payload struct {
				Type    string `json:"type"`
				Message string `json:"message"`
				Info    *struct {
					TotalTokenUsage *struct {
						InputTokens  int64 `json:"input_tokens"`
						OutputTokens int64 `json:"output_tokens"`
					} `json:"total_token_usage"`
				} `json:"info"`
			}
			_ = json.Unmarshal(raw["payload"], &payload)

			if payload.Type == "user_message" && payload.Message != "" {
				startTurn(ts, payload.Message, false)
			}

			if payload.Type == "item_completed" {
				var it codexItem
				if err := json.Unmarshal(raw["payload"], &struct {
					Item *codexItem `json:"item"`
				}{&it}); err == nil {
					if it.Type == "UserMessage" {
						text := it.text()
						// The item that repeats the user_message event just before it is the same prompt.
						same := current != nil && openedByEvent && len(current.Actions) == 0 && len(current.OutputLines) == 0 &&
							strings.Join(current.UserLines, "\n") == normalizedLines(text)
						if !same {
							startTurn(ts, text, true)
						}
						openedByEvent = false
					} else if span, ok := it.action(); ok {
						if current == nil {
							turnNum++
							current = &trace.Turn{Number: turnNum, Timestamp: ts}
						}
						current.Actions = append(current.Actions, span)
						if !ts.IsZero() {
							current.EndTime = ts
						}
					}
				}
			}

			if payload.Type == "token_count" && payload.Info != nil && payload.Info.TotalTokenUsage != nil && current != nil {
				totalIn = payload.Info.TotalTokenUsage.InputTokens
				totalOut = payload.Info.TotalTokenUsage.OutputTokens
				current.TokensIn = totalIn - baseIn
				current.TokensOut = totalOut - baseOut
			}

		case "response_item":
			var payload struct {
				Type      string          `json:"type"`
				Role      string          `json:"role"`
				Name      string          `json:"name"`
				CallID    string          `json:"call_id"`
				Arguments string          `json:"arguments"`
				Output    string          `json:"output"`
				Content   json.RawMessage `json:"content"`
			}
			_ = json.Unmarshal(raw["payload"], &payload)

			if current == nil {
				turnNum++
				current = &trace.Turn{Number: turnNum, Timestamp: ts}
			}

			// The owner's and the developer's messages belong to the next prompt, so they do not stretch
			// this turn to when the owner came back.
			if !ts.IsZero() && (payload.Type != "message" || payload.Role == "assistant") {
				current.EndTime = ts
			}

			switch payload.Type {
			case "message":
				if payload.Role == "assistant" {
					var contentBlocks []map[string]interface{}
					if err := json.Unmarshal(payload.Content, &contentBlocks); err == nil {
						for _, block := range contentBlocks {
							if blockType, _ := block["type"].(string); blockType == "output_text" {
								if text, _ := block["text"].(string); text != "" {
									for _, l := range strings.Split(text, "\n") {
										trimmed := strings.TrimRight(l, " \t\r")
										if strings.TrimSpace(trimmed) != "" {
											current.OutputLines = append(current.OutputLines, trimmed)
										}
									}
								}
							}
						}
					}
				}

			case "function_call":
				name := payload.Name
				snippet := ""
				if payload.Arguments != "" {
					var args map[string]interface{}
					if err := json.Unmarshal([]byte(payload.Arguments), &args); err == nil {
						if cmd, ok := args["cmd"].(string); ok {
							cmd = strings.TrimSpace(cmd)
							if len(cmd) > 60 {
								cmd = cmd[:57] + "..."
							}
							snippet = "$ " + cmd
						} else if path, ok := args["file_path"].(string); ok {
							snippet = path
						}
					} else {
						s := payload.Arguments
						if len(s) > 60 {
							s = s[:57] + "..."
						}
						snippet = s
					}
				}

				displayName := codexToolName(name)

				span := trace.ToolSpan{
					Name:      displayName,
					Snippet:   snippet,
					Success:   true,
					ToolUseID: payload.CallID,
				}
				current.Actions = append(current.Actions, span)
				if payload.CallID != "" {
					pendingCalls[payload.CallID] = len(current.Actions) - 1
				}

			case "function_call_output":
				if payload.CallID != "" {
					if idx, ok := pendingCalls[payload.CallID]; ok {
						span := &current.Actions[idx]
						output := payload.Output
						if strings.Contains(strings.ToLower(output), "error") ||
							strings.Contains(output, "Process exited with code 1") {
							span.Success = false
							if len(output) > 200 {
								output = output[:200]
							}
							span.ErrorMsg = output
						}
						delete(pendingCalls, payload.CallID)
					}
				}
			}
		}
	}

	if current != nil {
		turns = append(turns, *current)
	}

	// Calculate per-turn cost
	for i := range turns {
		turns[i].CostUSD = trace.EstimateTurnCost(turns[i].Model, turns[i].TokensIn, turns[i].TokensOut)
	}

	return turns
}

// codexToolName maps Codex function names to shorter display names.
func codexToolName(name string) string {
	switch name {
	case "exec_command", "shell":
		return "Bash"
	case "read_file":
		return "Read"
	case "write_file":
		return "Write"
	case "apply_patch", "edit_file":
		return "Edit"
	case "search_files", "grep":
		return "Grep"
	case "list_directory", "ls":
		return "Ls"
	default:
		if len(name) > 12 {
			return name[:12]
		}
		return name
	}
}

// codexSessionCost prices a Codex session's token totals. Codex counts cached input inside its input tokens; the
// price table charges the two apart, so each token is charged once.
func codexSessionCost(model string, tokensIn, tokensOut, cachedIn int64) float64 {
	return cost.Calculate(model, max(tokensIn-cachedIn, 0), tokensOut, cachedIn, 0)
}

// codexItem is an item_completed record's item: the kinds a trace shows. Codex runs commands from one
// `exec` script tool (custom_tool_call), and each command it ran arrives as a CommandExecution item, so
// the trace shows the commands, not the script around them.
type codexItem struct {
	Type    string `json:"type"`
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	Command          []string        `json:"command"`
	Status           string          `json:"status"`
	ExitCode         *int            `json:"exit_code"`
	AggregatedOutput string          `json:"aggregated_output"`
	Server           string          `json:"server"`
	Tool             string          `json:"tool"`
	Arguments        json.RawMessage `json:"arguments"`
	Result           *struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
}

func (it codexItem) text() string {
	var parts []string
	for _, c := range it.Content {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n")
}

// action is the step an item shows in the trace; false for items that are not one.
func (it codexItem) action() (trace.ToolSpan, bool) {
	switch it.Type {
	case "CommandExecution":
		cmd := shellCommand(it.Command)
		span := trace.ToolSpan{Name: "Bash", Snippet: "$ " + shorten(cmd, 60), Input: cmd}
		// Passed only when it ran to the end with exit 0; declined, failed or interrupted is not a pass.
		span.Success = it.Status == "completed" && (it.ExitCode == nil || *it.ExitCode == 0)
		if !span.Success {
			span.ErrorMsg = cutRunes(it.AggregatedOutput, 200)
			if strings.TrimSpace(span.ErrorMsg) == "" {
				span.ErrorMsg = it.Status
			}
		}
		return span, true
	case "McpToolCall":
		input := strings.TrimSpace(string(it.Arguments))
		span := trace.ToolSpan{Name: it.Server + "." + it.Tool, Snippet: shorten(input, 60), Input: input}
		span.Success = it.Status != "failed" && (it.Result == nil || !it.Result.IsError)
		if !span.Success {
			var parts []string
			if it.Result != nil {
				for _, c := range it.Result.Content {
					parts = append(parts, c.Text)
				}
			}
			span.ErrorMsg = cutRunes(strings.Join(parts, "\n"), 200)
			if span.ErrorMsg == "" {
				span.ErrorMsg = it.Status
			}
		}
		return span, true
	}
	return trace.ToolSpan{}, false
}

// shellCommand is the command a user would type: the script of a `<shell> -c|-lc <script>` run, else the
// words, each quoted when it would otherwise read as more than one.
func shellCommand(argv []string) string {
	if len(argv) == 3 && (argv[1] == "-lc" || argv[1] == "-c") {
		switch filepath.Base(argv[0]) {
		case "sh", "bash", "zsh", "dash", "ksh", "fish":
			return argv[2]
		}
	}
	words := make([]string, len(argv))
	for i, w := range argv {
		words[i] = shellWord(w)
	}
	return strings.Join(words, " ")
}

// shellWord quotes a word in single quotes when a shell would not read it as one word as it stands.
func shellWord(w string) string {
	if w != "" && !strings.ContainsAny(w, " \t\n'\"\\$`;&|<>()*?[]{}~#!") {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}

// shorten cuts s to at most n bytes on a character boundary, marking the cut with "...".
func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return cutRunes(s, n-3) + "..."
}

// cutRunes is s cut to at most n bytes, never inside a character.
func cutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// normalizedLines is a prompt as a turn stores it: trimmed, non-empty lines.
func normalizedLines(text string) string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

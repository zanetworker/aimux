// Package history discovers and manages past AI agent sessions.
// It scans provider session directories (starting with Claude's
// ~/.claude/projects/) and builds a unified list of past sessions
// with metadata for browsing, resuming, and eval annotation.
package history

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/cost"
	"github.com/zanetworker/aimux/internal/jsonl"
)

// Session represents a past agent session discovered from session files.
type Session struct {
	ID               string    `json:"id"`
	Provider         string    `json:"provider"`
	Project          string    `json:"project"`     // decoded directory path
	FilePath         string    `json:"file_path"`   // full path to session file
	StartTime        time.Time `json:"start_time"`  // first entry timestamp
	LastActive       time.Time `json:"last_active"` // last entry timestamp
	TurnCount        int       `json:"turn_count"`  // approximate conversation turns
	TokensIn         int64     `json:"tokens_in"`
	TokensOut        int64     `json:"tokens_out"`
	CacheReadTokens  int64     `json:"cache_read_tokens"`
	CacheWriteTokens int64     `json:"cache_write_tokens"`
	CostUSD          float64   `json:"cost_usd"`
	FirstPrompt      string    `json:"first_prompt"`             // first user message (cleaned, for display)
	Title            string    `json:"title"`                    // title from meta (the owner's or the namer's), or empty
	TitleBy          string    `json:"title_by"`                 // who wrote Title: "owner", or "model"/empty for the namer (from meta)
	CustomTitle      string    `json:"custom_title"`             // the name given with Claude Code's /rename (its latest custom-title entry)
	AITitle          string    `json:"ai_title"`                 // the name Claude Code gave the session (its latest ai-title entry)
	AwaySummary      string    `json:"away_summary"`             // Claude Code's latest away_summary recap (trimmed, at most awaySummaryMax characters)
	AwaySummaryAt    time.Time `json:"away_summary_at,omitzero"` // when Claude Code wrote that recap; omitted without one
	Description      string    `json:"description"`              // description from meta (owner's or model's), or empty
	DescriptionBy    string    `json:"description_by"`           // "owner" or "model" (from meta)
	DescribedAt      string    `json:"described_at"`             // when the model last described it (from meta, RFC 3339)
	Cwd              string    `json:"cwd"`                      // working directory recorded in the session (Project is reconstructed from the folder name)
	Resumable        bool      `json:"resumable"`                // true if provider supports resume
	Annotation       string    `json:"annotation"`               // achieved/partial/failed/abandoned
	Note             string    `json:"note"`                     // free-text rationale
	Tags             []string  `json:"tags"`                     // failure mode tags
	IsSubagent       bool      `json:"is_subagent"`
	Automated        bool      `json:"automated"` // started by a program (cron, SDK, analyzers), see IsAutomated
	PermissionMode   string    `json:"permission_mode"`
	Starred          bool      `json:"starred"`
	Hidden           bool      `json:"hidden,omitempty"` // the owner hid it (Wingman's history delete); from meta
	GitBranch        string    `json:"git_branch"`
	LastPrompt       string    `json:"last_prompt"`
	LastAction       string    `json:"last_action"`
	Model            string    `json:"model"`
	ROIMultiplier    float64   `json:"roi_multiplier"`
	TaskType         string    `json:"task_type"`
	DurationMin      float64   `json:"duration_min"`

	// scan-time only (not serialized): inputs to Automated
	entrypoint string
	cwd        string
}

// Meta holds session-level annotation data stored in sidecar .meta.json files.
type Meta struct {
	Annotation    string   `json:"annotation,omitempty"`
	Note          string   `json:"note,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	Title         string   `json:"title,omitempty"`
	Starred       bool     `json:"starred,omitempty"`
	ROIMultiplier float64  `json:"roi_multiplier,omitempty"`
	TaskType      string   `json:"task_type,omitempty"`
	UpdatedAt     string   `json:"updated_at,omitempty"`

	Description    string `json:"description,omitempty"`
	TitleBy        string `json:"title_by,omitempty"`       // "model" or "owner"; empty means model
	DescriptionBy  string `json:"description_by,omitempty"` // "model" or "owner"
	DescribedAt    string `json:"described_at,omitempty"`   // RFC 3339
	DescribedTurns int    `json:"described_turns,omitempty"`
	// Hidden: the owner removed it from the remote lists (Wingman's history
	// delete). The transcript stays.
	Hidden bool `json:"hidden,omitempty"`
}

// DiscoverOpts controls the scope of session discovery.
type DiscoverOpts struct {
	Dir      string // scope to this working directory ("" = all)
	Provider string // filter by provider ("" = all)
	Limit    int    // max results (0 = unlimited)
}

// isDefaultProjectsDir reports whether dir is Claude's own projects folder,
// given as "" or spelled out (~/.claude/projects): only that one is cached.
func isDefaultProjectsDir(dir string) bool {
	if dir == "" {
		return true
	}
	home, err := os.UserHomeDir()
	return err == nil && filepath.Clean(dir) == filepath.Join(home, ".claude", "projects")
}

// Discover scans session directories and returns past sessions sorted
// by LastActive descending (most recent first).
//
// Currently supports Claude sessions in ~/.claude/projects/.
// The projectsDir parameter overrides the default location (for testing).
func Discover(opts DiscoverOpts, projectsDir string) ([]Session, error) {
	cachePath := scanCacheFile(projectsDir, isDefaultProjectsDir(projectsDir))
	if projectsDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("get home directory: %w", err)
		}
		projectsDir = filepath.Join(home, ".claude", "projects")
	}

	if opts.Provider != "" && opts.Provider != "claude" {
		// Only Claude is supported for now
		return nil, nil
	}

	var jobs []scanJob

	// Find all project directories
	projectDirs, err := os.ReadDir(projectsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read projects directory %s: %w", projectsDir, err)
	}

	// Encode the filter directory the same way Claude encodes project paths,
	// so we compare encoded-to-encoded (avoids ambiguous decode).
	var encodedDir string
	if opts.Dir != "" {
		encodedDir = encodeProjectDir(opts.Dir)
	}

	for _, pd := range projectDirs {
		if !pd.IsDir() || IsWingmanProjectDir(pd.Name()) {
			continue
		}

		// Try to resolve the real filesystem path; fall back to decoded name for display
		projectPath := ResolveProjectDir(pd.Name())
		if projectPath == "" {
			projectPath = decodeProjectDir(pd.Name())
		}

		// If scoped to a directory, compare encoded names
		if encodedDir != "" && pd.Name() != encodedDir {
			continue
		}

		dirPath := filepath.Join(projectsDir, pd.Name())
		entries, err := os.ReadDir(dirPath)
		if err != nil {
			continue
		}

		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}

			info, err := e.Info()
			if err == nil && e.Type()&os.ModeSymlink != 0 {
				// key the cache on the target: that is what gets parsed
				info, err = os.Stat(filepath.Join(dirPath, e.Name()))
			}
			if err != nil {
				continue
			}
			jobs = append(jobs, scanJob{
				id:      strings.TrimSuffix(e.Name(), ".jsonl"),
				path:    filepath.Join(dirPath, e.Name()),
				project: projectPath,
				modTime: info.ModTime().UnixNano(),
				size:    info.Size(),
			})
		}
	}

	// Parse only new or changed files (unreadable ones are skipped).
	cache := loadScanCache(cachePath)
	sessions, cacheChanged := scanAll(jobs, cache)
	if cache != nil {
		if encodedDir == "" { // a full scan: forget files that are gone
			seen := make(map[string]bool, len(jobs))
			for _, j := range jobs {
				seen[j.path] = true
			}
			for path := range cache {
				if !seen[path] {
					delete(cache, path)
					cacheChanged = true
				}
			}
		}
		if cacheChanged {
			_ = saveScanCache(cachePath, cache) // a failed save only costs a rescan
		}
	}

	// Sidecar metadata is always read fresh: it changes without the session file.
	for i := range sessions {
		applyMeta(&sessions[i])
	}

	// Auto-infer ROI from skill-usage data for sessions without user-set values
	ApplyAutoROI(sessions)

	// Sort by LastActive descending
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].LastActive.After(sessions[j].LastActive)
	})

	if opts.Limit > 0 && len(sessions) > opts.Limit {
		sessions = sessions[:opts.Limit]
	}

	return sessions, nil
}

// applyMeta copies the session's .meta.json fields onto it.
func applyMeta(s *Session) {
	meta := LoadMeta(s.FilePath)
	s.Annotation = meta.Annotation
	s.Note = meta.Note
	s.Tags = meta.Tags
	s.Title = meta.Title
	s.TitleBy = meta.TitleBy
	s.Description = meta.Description
	s.DescriptionBy = meta.DescriptionBy
	s.DescribedAt = meta.DescribedAt
	s.Starred = meta.Starred
	s.Hidden = meta.Hidden
	s.ROIMultiplier = meta.ROIMultiplier
	s.TaskType = meta.TaskType
}

// Reread is one session's record read again, as Discover would give it
// now: its transcript (a /rename, new turns) and its .meta.json. It keeps
// s's ID and Project and reads only s.FilePath; an error when the record
// has no file or the file cannot be read.
func Reread(s Session) (Session, error) {
	if s.FilePath == "" {
		return Session{}, fmt.Errorf("reread session %s: no session file", s.ID)
	}
	fresh, err := scanSession(s.ID, s.FilePath, s.Project)
	if err != nil {
		return Session{}, err
	}
	applyMeta(&fresh)
	one := []Session{fresh}
	ApplyAutoROI(one)
	return one[0], nil
}

// scanSession reads the first and last few lines of a session JSONL file
// to extract metadata without parsing the entire file.
func scanSession(id, filePath, project string) (Session, error) {
	f, err := os.Open(filePath) // #nosec G304
	if err != nil {
		return Session{}, fmt.Errorf("open session file %s: %w", filePath, err)
	}
	defer func() { _ = f.Close() }()

	s := Session{
		ID:        id,
		Provider:  "claude",
		Project:   project,
		FilePath:  filePath,
		Resumable: true,
	}

	scanner := jsonl.NewScanner(f)

	lineCount := 0
	humanTurnCount := 0

	// Defer expensive content parsing for LastPrompt and LastAction:
	// save the last raw content bytes and extract once after the loop.
	var lastUserContent json.RawMessage
	var lastAssistantContent json.RawMessage

	// Active time tracking: sum inter-entry gaps < 5 minutes.
	// Wall clock (LastActive - StartTime) inflates duration by including
	// idle periods (breaks, meetings). Active time is what the AI was
	// actually engaged on.
	var prevTimestamp time.Time
	var activeSeconds float64
	const activeGapThreshold = 5 * time.Minute

	// Parse all lines to accumulate tokens/cost accurately.
	// First 10 lines also extract the first user prompt.
	var model string
	for scanner.Scan() {
		lineCount++
		raw := make(json.RawMessage, len(scanner.Bytes()))
		copy(raw, scanner.Bytes())

		// keep looking until the first prompt is found: it also decides
		// IsAutomated, which must agree with the search index
		extractPrompt := s.FirstPrompt == ""
		entryTS, m, isHuman, role, content := parseSessionLine(raw, &s, extractPrompt)
		if m != "" {
			model = m
		}
		if isHuman {
			humanTurnCount++
		}

		// Accumulate active time from inter-entry gaps
		if !entryTS.IsZero() && !prevTimestamp.IsZero() {
			gap := entryTS.Sub(prevTimestamp)
			if gap > 0 && gap < activeGapThreshold {
				activeSeconds += gap.Seconds()
			}
		}
		if !entryTS.IsZero() {
			prevTimestamp = entryTS
		}

		// Track last content per role for deferred extraction (no extra unmarshal)
		if content != nil {
			switch role {
			case "user":
				// Not a tool result (which usually ends the file), and not
				// text Claude Code wrote in the user's place.
				if isHuman && !machinePrompt(allUserText(content)) {
					lastUserContent = content
				}
			case "assistant":
				lastAssistantContent = content
			}
		}
	}

	s.Automated = IsAutomated(s.entrypoint, s.cwd, s.FirstPrompt, DefaultAutomatedPrefixes)
	s.Cwd = s.cwd

	// Extract last prompt and action once (not per-line)
	if raw := imagePlaceholder.ReplaceAllString(allUserText(lastUserContent), ""); strings.TrimSpace(raw) != "" {
		if text := singleLinePrompt(raw); text != "" && text != "(no prompt)" {
			s.LastPrompt = text
		}
	}
	if action := extractLastToolAction(lastAssistantContent); action != "" {
		s.LastAction = action
	}

	if err := scanner.Err(); err != nil {
		return Session{}, fmt.Errorf("scan session file %s: %w", filePath, err)
	}

	// Filesystem fallback: if JSONL entries had no timestamps, use file mtime/ctime.
	if s.StartTime.IsZero() || s.LastActive.IsZero() {
		if info, err := os.Stat(filePath); err == nil {
			mtime := info.ModTime()
			if s.LastActive.IsZero() {
				s.LastActive = mtime
			}
			if s.StartTime.IsZero() {
				s.StartTime = mtime
			}
		}
	}

	// Apply subagent detection logic
	if humanTurnCount == 0 {
		if s.PermissionMode == "bypassPermissions" {
			s.IsSubagent = true
		} else if !s.StartTime.IsZero() && !s.LastActive.IsZero() &&
			s.LastActive.Sub(s.StartTime) < 5*time.Minute {
			s.IsSubagent = true
		}
	}

	// Compute cost from accumulated tokens
	if model != "" {
		s.CostUSD = cost.Calculate(model, s.TokensIn, s.TokensOut, s.CacheReadTokens, s.CacheWriteTokens)
	}

	// Set active duration (excludes idle gaps > 5 min)
	s.DurationMin = activeSeconds / 60.0

	s.Model = model

	// Approximate turn count from message count (rough: ~2 messages per turn)
	s.TurnCount = lineCount / 4
	if s.TurnCount < 1 && lineCount > 0 {
		s.TurnCount = 1
	}

	return s, nil
}

// awaySummaryMax caps the stored recap, in characters.
const awaySummaryMax = 600

// awaySummaryText returns the trimmed, capped text of an away_summary
// entry's content, or "" when it is not a non-empty string.
func awaySummaryText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) != nil {
		return ""
	}
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > awaySummaryMax {
		text = strings.TrimSpace(string(r[:awaySummaryMax]))
	}
	return text
}

// sessionEntry is the minimal structure for fast-scanning JSONL entries.
type sessionEntry struct {
	Type           string          `json:"type"`
	IsMeta         bool            `json:"isMeta"`      // text Claude Code adds in the user's place
	AITitle        string          `json:"aiTitle"`     // on ai-title entries
	CustomTitle    string          `json:"customTitle"` // on custom-title entries (/rename)
	Subtype        string          `json:"subtype"`     // on system entries, e.g. away_summary
	Content        json.RawMessage `json:"content"`     // top-level content of system entries; raw so any shape parses
	Entrypoint     string          `json:"entrypoint"`
	CWD            string          `json:"cwd"`
	Timestamp      time.Time       `json:"timestamp"`
	GitBranch      string          `json:"gitBranch"`
	PermissionMode string          `json:"permissionMode"`
	Message        *struct {
		Model   string          `json:"model"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// isHumanMessage returns true if the content appears to be a human-written message.
// Returns false for tool_result-only content, system-generated content with markers
// like <local-command-caveat> or <command-name>, or empty content.
// machinePromptPrefixes start the messages Claude Code itself puts in the
// user's turn: hook output, background notifications, other sessions.
var machinePromptPrefixes = []string{
	"Stop hook feedback:", "<task-notification>", "<system-reminder>", "[SYSTEM NOTIFICATION",
	"Another Claude session sent a message", "<command-", "<local-command-",
}

var imagePlaceholder = regexp.MustCompile(`\[Image(?: #\d+|: [^\]]*)\]?`)

// machinePrompt reports a user-turn text nobody typed: one of Claude Code's
// own messages, or only image placeholders.
func machinePrompt(text string) bool {
	t := strings.TrimSpace(text)
	for _, p := range machinePromptPrefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return strings.TrimSpace(imagePlaceholder.ReplaceAllString(t, "")) == ""
}

func isHumanMessage(content json.RawMessage) bool {
	if content == nil {
		return false
	}

	// Try parsing as plain string first
	var text string
	if err := json.Unmarshal(content, &text); err == nil {
		if text == "" {
			return false
		}
		// Check for system markers
		if strings.Contains(text, "<local-command-caveat>") || strings.Contains(text, "<command-name>") {
			return false
		}
		return true
	}

	// Try parsing as array of blocks
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(content, &blocks); err == nil {
		for _, b := range blocks {
			if b.Type == "text" && b.Text != "" {
				// Check for system markers in text blocks
				if strings.Contains(b.Text, "<local-command-caveat>") || strings.Contains(b.Text, "<command-name>") {
					return false
				}
				return true
			}
		}
		// All blocks are non-text (e.g., tool_result)
		return false
	}

	return false
}

// parseSessionLine extracts metadata from a single JSONL entry.
// If extractPrompt is true, it also looks for the first user message.
// Returns the entry timestamp, model name, whether this is a human message,
// the message role, and the raw content bytes (for deferred extraction).
func parseSessionLine(raw json.RawMessage, s *Session, extractPrompt bool) (time.Time, string, bool, string, json.RawMessage) {
	var entry sessionEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return time.Time{}, "", false, "", nil
	}

	if !entry.Timestamp.IsZero() {
		if s.StartTime.IsZero() || entry.Timestamp.Before(s.StartTime) {
			s.StartTime = entry.Timestamp
		}
		if entry.Timestamp.After(s.LastActive) {
			s.LastActive = entry.Timestamp
		}
	}

	// Remember how and where the session started (first one wins), for IsAutomated.
	if entry.Entrypoint != "" && s.entrypoint == "" {
		s.entrypoint = entry.Entrypoint
	}
	if entry.CWD != "" && s.cwd == "" {
		s.cwd = entry.CWD
	}

	// Track permission mode (first one wins)
	if entry.PermissionMode != "" && s.PermissionMode == "" {
		s.PermissionMode = entry.PermissionMode
	}

	if entry.GitBranch != "" {
		s.GitBranch = entry.GitBranch
	}

	if entry.Type == "ai-title" && entry.AITitle != "" {
		s.AITitle = entry.AITitle // the latest name wins
	}
	if entry.Type == "custom-title" && entry.CustomTitle != "" {
		s.CustomTitle = entry.CustomTitle // the latest /rename wins
	}

	if entry.Type == "system" && entry.Subtype == "away_summary" {
		if summary := awaySummaryText(entry.Content); summary != "" {
			s.AwaySummary = summary // the latest recap wins
			s.AwaySummaryAt = entry.Timestamp
		}
	}

	if entry.Message == nil {
		return entry.Timestamp, "", false, "", nil
	}

	// Only user entries count: newer files also hold request records
	// (api-request-blob, attachment) whose messages have the user role.
	var isHuman bool
	if entry.Message.Role == "user" && (entry.Type == "user" || entry.Type == "human" || entry.Type == "") && !entry.IsMeta {
		isHuman = isHumanMessage(entry.Message.Content)
	}

	var model string
	if entry.Message.Model != "" {
		model = entry.Message.Model
	}

	if entry.Message.Usage != nil {
		s.TokensIn += entry.Message.Usage.InputTokens
		s.TokensOut += entry.Message.Usage.OutputTokens
		s.CacheReadTokens += entry.Message.Usage.CacheReadInputTokens
		s.CacheWriteTokens += entry.Message.Usage.CacheCreationInputTokens
	}

	// Extract first meaningful user prompt (skip image-only or noise-only messages)
	if extractPrompt && (s.FirstPrompt == "" || s.FirstPrompt == "(no prompt)") && entry.Message.Role == "user" {
		if text := extractUserText(entry.Message.Content); text != "" && text != "(no prompt)" {
			s.FirstPrompt = text
		}
	}

	// Return content for deferred extraction by the caller
	var content json.RawMessage
	if entry.Message.Content != nil {
		content = make(json.RawMessage, len(entry.Message.Content))
		copy(content, entry.Message.Content)
	}

	return entry.Timestamp, model, isHuman, entry.Message.Role, content
}

// extractUserText pulls the text from a user message content array.
// Returns a single-line, truncated preview suitable for display.
func extractUserText(content json.RawMessage) string {
	raw := rawUserText(content)
	if raw == "" {
		return ""
	}
	return singleLinePrompt(raw)
}

// allUserText joins every text block of a user message, as stored.
func allUserText(content json.RawMessage) string {
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	var text string
	_ = json.Unmarshal(content, &text)
	return text
}

// rawUserText is a user message's first text, as stored.
func rawUserText(content json.RawMessage) string {
	if content == nil {
		return ""
	}

	var raw string

	// Try as array of blocks first (Claude format)
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(content, &blocks); err == nil {
		for _, b := range blocks {
			if b.Type == "text" && b.Text != "" {
				raw = b.Text
				break
			}
		}
	}

	// Try as plain string
	if raw == "" {
		var text string
		if err := json.Unmarshal(content, &text); err == nil {
			raw = text
		}
	}

	return raw
}

// singleLinePrompt normalizes a user prompt for single-line display.
// Extracts the first meaningful sentence, strips noise like pasted
// content, markdown headers, Slack messages, and system prompts.
func singleLinePrompt(text string) string {
	// Split into lines and find the first meaningful one
	lines := strings.Split(text, "\n")
	var best string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Skip noise lines
		if isNoiseLine(line) {
			continue
		}
		// Strip markdown header prefix
		line = strings.TrimLeft(line, "# ")
		line = strings.TrimSpace(line)
		if len(line) < 5 {
			continue
		}
		best = line
		break
	}

	if best == "" {
		// Fallback: collapse non-noise lines
		var fallbackParts []string
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line != "" && !isNoiseLine(line) {
				fallbackParts = append(fallbackParts, line)
			}
		}
		if len(fallbackParts) > 0 {
			best = strings.Join(fallbackParts, " ")
		} else {
			return "(no prompt)"
		}
	}

	// Strip any remaining XML-like tags
	for strings.Contains(best, "<") && strings.Contains(best, ">") {
		start := strings.Index(best, "<")
		end := strings.Index(best[start:], ">")
		if end < 0 {
			break
		}
		best = best[:start] + best[start+end+1:]
	}

	// Collapse whitespace
	for strings.Contains(best, "  ") {
		best = strings.ReplaceAll(best, "  ", " ")
	}
	best = strings.TrimSpace(best)

	// Take first sentence if there are multiple
	for _, sep := range []string{". ", "? ", "! "} {
		if idx := strings.Index(best, sep); idx > 10 && idx < 100 {
			best = best[:idx+1]
			break
		}
	}

	if len(best) > 80 {
		best = best[:77] + "..."
	}
	return best
}

// isNoiseLine returns true for lines that are likely pasted content,
// system prompts, or other noise rather than a real user request.
func isNoiseLine(line string) bool {
	lower := strings.ToLower(line)

	// Pasted Slack/chat messages
	if strings.Contains(line, "PM]") || strings.Contains(line, "AM]") {
		return true
	}
	// Calendar/leave data
	if strings.Contains(lower, "annual leave") || strings.Contains(lower, "approved") {
		return true
	}
	// System/eval prompts
	if strings.HasPrefix(lower, "# session evaluation") || strings.HasPrefix(lower, "analyze this claude") {
		return true
	}
	// XML-like tags from system messages
	if strings.HasPrefix(line, "<") {
		return true
	}
	// Box-drawing characters (pasted terminal output)
	if strings.ContainsAny(line[:minInt(3, len(line))], "┌┐└┘├┤┬┴│─╭╮╰╯║═") {
		return true
	}
	// Lines starting with special characters (shell prompts, unicode markers)
	if len(line) > 0 {
		first := rune(line[0])
		if first == 0x276F || first == 0x25CF { // ❯ ●
			return true
		}
	}
	if strings.HasPrefix(line, "❯") || strings.HasPrefix(line, "⏺") {
		return true
	}
	// Very short or numeric-only lines
	if len(strings.TrimSpace(line)) < 3 {
		return true
	}
	// Date-only lines
	if len(line) <= 12 && (strings.Contains(line, "/") || strings.Contains(line, "-")) {
		digits := 0
		for _, r := range line {
			if r >= '0' && r <= '9' {
				digits++
			}
		}
		if digits > len(line)/2 {
			return true
		}
	}
	return false
}

func extractLastToolAction(content json.RawMessage) string {
	if content == nil {
		return ""
	}
	var blocks []struct {
		Type  string                 `json:"type"`
		Name  string                 `json:"name"`
		Input map[string]interface{} `json:"input"`
	}
	if err := json.Unmarshal(content, &blocks); err != nil {
		return ""
	}
	var lastTool string
	var lastInput map[string]interface{}
	for _, b := range blocks {
		if b.Type == "tool_use" && b.Name != "" {
			lastTool = b.Name
			lastInput = b.Input
		}
	}
	if lastTool == "" {
		return ""
	}
	short := shortToolLabel(lastTool)
	snippet := toolSnippetForAction(lastTool, lastInput)
	if snippet != "" {
		return short + " " + snippet
	}
	return short
}

func shortToolLabel(name string) string {
	switch name {
	case "Read":
		return "Rd"
	case "Write":
		return "Wr"
	case "Edit":
		return "Ed"
	case "Bash":
		return "Sh"
	case "Grep":
		return "Gr"
	case "Glob":
		return "Gl"
	case "Task":
		return "Tk"
	default:
		if len(name) > 3 {
			return name[:3]
		}
		return name
	}
}

func toolSnippetForAction(name string, input map[string]interface{}) string {
	if input == nil {
		return ""
	}
	switch name {
	case "Read", "Write", "Edit":
		if path, ok := input["file_path"].(string); ok {
			return filepath.Base(path)
		}
	case "Bash":
		if cmd, ok := input["command"].(string); ok {
			cmd = strings.TrimSpace(cmd)
			if len(cmd) > 20 {
				cmd = cmd[:17] + "..."
			}
			return cmd
		}
	case "Grep":
		if p, ok := input["pattern"].(string); ok {
			if len(p) > 15 {
				p = p[:12] + "..."
			}
			return "/" + p + "/"
		}
	case "Glob":
		if p, ok := input["pattern"].(string); ok {
			return p
		}
	}
	return ""
}

// encodeProjectDir converts an absolute path to a Claude project directory name.
// This matches Claude's encoding: replace "/" and "." with "-".
// e.g., "/Users/foo/my.project" → "-Users-foo-my-project"
func encodeProjectDir(path string) string {
	s := strings.ReplaceAll(path, "/", "-")
	s = strings.ReplaceAll(s, ".", "-")
	return s
}

// decodeProjectDir converts a Claude project directory name back to an
// absolute path. Claude encodes paths by replacing "/" and "." with "-".
// e.g., "-Users-foo-my-project" → "/Users/foo/my-project"
//
// This is a best-effort decode: since both "/" and "." map to "-", the
// original path cannot be perfectly reconstructed. We restore the leading
// "/" and leave the rest hyphenated, which is good enough for display.
func decodeProjectDir(dirName string) string {
	if strings.HasPrefix(dirName, "-") {
		// Restore leading slash (the "-" comes from the leading "/")
		return "/" + strings.TrimPrefix(dirName, "-")
	}
	return dirName
}

// ResolveProjectDir attempts to reconstruct the real filesystem path from
// a Claude-encoded project directory name by verifying each path component
// against the filesystem.
//
// Claude encodes "/" and "." as "-", making reconstruction ambiguous.
// This function walks the encoded segments and at each step tries three
// interpretations: "/" separator, "." join, or "-" literal (real hyphen).
// It greedily picks the first existing directory at each level.
//
// Returns the real path if found, or "" if reconstruction fails.
func ResolveProjectDir(encodedName string) string {
	if !strings.HasPrefix(encodedName, "-") {
		return ""
	}

	inner := strings.TrimPrefix(encodedName, "-")
	segments := strings.Split(inner, "-")
	if len(segments) == 0 {
		return ""
	}

	result := resolveSegments(segments, "")
	if result != "" && dirExists(result) {
		return result
	}
	return ""
}

// resolveSegments recursively tries to reconstruct a real path from
// encoded segments. At each position, it tries consuming one or more
// segments joined with "-" (real hyphen) or "." (encoded dot) before
// adding a "/" separator.
func resolveSegments(segments []string, prefix string) string {
	if len(segments) == 0 {
		return prefix
	}

	// Try consuming 1, 2, 3... segments as a single directory component
	// joined by different separators (real hyphen or dot)
	for take := 1; take <= len(segments); take++ {
		consumed := segments[:take]
		rest := segments[take:]

		// Try different join strategies for the consumed segments
		candidates := buildCandidates(consumed)

		for _, component := range candidates {
			path := prefix + "/" + component
			if dirExists(path) {
				if len(rest) == 0 {
					return path
				}
				// Recurse with remaining segments
				result := resolveSegments(rest, path)
				if result != "" {
					return result
				}
			}
		}
	}
	return ""
}

// buildCandidates generates possible directory names from segments.
// For ["github", "com"] it produces: "github" (just first), "github-com", "github.com"
// For ["azaalouk"] it produces: "azaalouk"
// For ["azaalouk", "marketplace"] it produces: "azaalouk-marketplace", "azaalouk.marketplace"
func buildCandidates(segments []string) []string {
	if len(segments) == 1 {
		return []string{segments[0]}
	}

	// Join all with hyphen (real hyphen in name)
	hyphenJoin := strings.Join(segments, "-")
	// Join all with dot (encoded dot)
	dotJoin := strings.Join(segments, ".")

	candidates := []string{hyphenJoin}
	if dotJoin != hyphenJoin {
		candidates = append(candidates, dotJoin)
	}
	return candidates
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// FindEmpty returns sessions with very low activity (<=2 turns and $0 cost).
func FindEmpty(sessions []Session) []Session {
	var result []Session
	for _, s := range sessions {
		if s.TurnCount <= 2 && s.CostUSD == 0 {
			result = append(result, s)
		}
	}
	return result
}

// FindDuplicates returns duplicate session candidates. Sessions with the same
// FirstPrompt (or Title) within the same project are grouped; the one with the
// most turns is kept, the rest are returned as duplicates.
func FindDuplicates(sessions []Session) []Session {
	type groupKey struct {
		project string
		prompt  string
	}

	groups := make(map[groupKey][]Session)
	for _, s := range sessions {
		prompt := s.Title
		if prompt == "" {
			prompt = s.FirstPrompt
		}
		if prompt == "" || prompt == "(no prompt)" {
			continue
		}
		key := groupKey{project: s.Project, prompt: prompt}
		groups[key] = append(groups[key], s)
	}

	var dupes []Session
	for _, group := range groups {
		if len(group) < 2 {
			continue
		}
		bestIdx := 0
		for i, s := range group {
			if s.TurnCount > group[bestIdx].TurnCount {
				bestIdx = i
			}
		}
		for i, s := range group {
			if i != bestIdx {
				dupes = append(dupes, s)
			}
		}
	}
	return dupes
}

// MetaPath returns the sidecar metadata file path for a session file.
// e.g., /path/to/abc123.jsonl → /path/to/abc123.meta.json
func MetaPath(sessionFilePath string) string {
	base := strings.TrimSuffix(sessionFilePath, filepath.Ext(sessionFilePath))
	return base + ".meta.json"
}

// MetaModTime is the mtime (UnixNano) of a session's .meta.json, 0 without
// one: readers that cache a session (the search index) re-read it when this
// changes.
func MetaModTime(sessionFilePath string) int64 {
	info, err := os.Stat(MetaPath(sessionFilePath))
	if err != nil {
		return 0
	}
	return info.ModTime().UnixNano()
}

// LoadMeta reads session metadata from a sidecar .meta.json file.
// Returns an empty Meta if the file doesn't exist.
func LoadMeta(sessionFilePath string) Meta {
	metaPath := MetaPath(sessionFilePath)
	data, err := os.ReadFile(metaPath) // #nosec G304
	if err != nil {
		return Meta{}
	}
	var m Meta
	if err := json.Unmarshal(data, &m); err != nil {
		return Meta{}
	}
	return m
}

// CollectTags returns a deduplicated, sorted list of all tags used across
// all session metadata files in the given projects directory. This builds
// the autocomplete vocabulary for the tag input.
func CollectTags(projectsDir string) []string {
	if projectsDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		projectsDir = filepath.Join(home, ".claude", "projects")
	}

	tagSet := make(map[string]bool)

	pattern := filepath.Join(projectsDir, "*", "*.meta.json")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil
	}

	for _, metaPath := range matches {
		data, err := os.ReadFile(metaPath) // #nosec G304
		if err != nil {
			continue
		}
		var m Meta
		if err := json.Unmarshal(data, &m); err != nil {
			continue
		}
		for _, tag := range m.Tags {
			tagSet[tag] = true
		}
	}

	tags := make([]string, 0, len(tagSet))
	for tag := range tagSet {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	return tags
}

// ResumeDir is the folder a resume of the session starts in: the working directory recorded in it, else Project,
// which is rebuilt from the transcript's folder name and can name the wrong folder (/work/my-app and /work/my/app
// share one).
func (s Session) ResumeDir() string {
	if s.Cwd != "" {
		return s.Cwd
	}
	return s.Project
}

// IsMachinePrompt reports a user-turn text nobody typed (machinePrompt):
// one of Claude Code's own messages, or only image placeholders.
func IsMachinePrompt(text string) bool { return machinePrompt(text) }

// ReadMeta is LoadMeta that tells a missing sidecar (an empty Meta, nil)
// from one that cannot be read or parsed (an error), for callers that must
// fail closed when visibility is unknown.
func ReadMeta(sessionFilePath string) (Meta, error) {
	data, err := os.ReadFile(MetaPath(sessionFilePath)) // #nosec G304
	if errors.Is(err, fs.ErrNotExist) {
		return Meta{}, nil
	}
	if err != nil {
		return Meta{}, err
	}
	var m Meta
	if err := json.Unmarshal(data, &m); err != nil {
		return Meta{}, err
	}
	return m, nil
}

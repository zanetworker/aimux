package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/debuglog"
	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/evaluation"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/insight"
	"github.com/zanetworker/aimux/internal/plugin"
	"github.com/zanetworker/aimux/internal/profile"
	"github.com/zanetworker/aimux/internal/provider"
	"github.com/zanetworker/aimux/internal/sessiondiff"
	"github.com/zanetworker/aimux/internal/spawn"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/tasks"
	"github.com/zanetworker/aimux/internal/team"
	"github.com/zanetworker/aimux/internal/trace"
)

type launchRequest struct {
	Provider       string `json:"provider"`
	Dir            string `json:"dir"`
	Model          string `json:"model"`
	Mode           string `json:"mode"`
	Runtime        string `json:"runtime"`
	Execution      string `json:"execution"`
	Shell          string `json:"shell"`
	SessionManager string `json:"session_manager"`
	OTELEnabled    bool   `json:"otel_enabled"`
	TaskID         string `json:"task_id,omitempty"`
	TaskListID     string `json:"task_list_id,omitempty"`
	UserPrompt     string `json:"user_prompt,omitempty"`
	Environment    string `json:"environment,omitempty"`
	// Profile is the profile to start from, one that runs on this machine; empty for none.
	Profile     string `json:"profile,omitempty"`
	AgentConfig string `json:"agent_config,omitempty"`
}

func (s *Server) handleLaunch(w http.ResponseWriter, r *http.Request) {
	var req launchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if s.launchFn == nil {
		http.Error(w, "launch not configured", http.StatusServiceUnavailable)
		return
	}
	if req.Dir == "" {
		http.Error(w, "directory is required", http.StatusBadRequest)
		return
	}
	if info, err := os.Stat(req.Dir); err != nil || !info.IsDir() {
		http.Error(w, fmt.Sprintf("directory does not exist: %s", req.Dir), http.StatusBadRequest)
		return
	}

	// Assemble prompt: direct user prompt, or from task context
	prompt := req.UserPrompt
	if req.TaskID != "" && s.taskProvider != nil {
		taskList, err := s.taskProvider.ListTasks(req.TaskListID)
		if err != nil {
			http.Error(w, fmt.Sprintf("failed to fetch task: %v", err), http.StatusInternalServerError)
			return
		}

		// Find the task by ID
		var task *tasks.Task
		for i := range taskList {
			if taskList[i].ID == req.TaskID {
				task = &taskList[i]
				break
			}
		}
		if task == nil {
			http.Error(w, "task not found", http.StatusNotFound)
			return
		}

		// Render the prompt using the task template
		template := s.cfg.Tasks.PromptTemplate
		if template == "" {
			template = "Task: {title}\n\nNotes:\n{notes}\n\n{user_prompt}"
		}
		prompt = tasks.RenderPrompt(template, task.Title, task.Notes, req.UserPrompt)

		// Add a started note to the task
		note := "Session started by aimux at " + time.Now().Format(time.RFC3339)
		if err := s.taskProvider.AddNote(req.TaskListID, req.TaskID, note); err != nil {
			// Log but don't fail — note is nice-to-have
			fmt.Fprintf(os.Stderr, "Warning: failed to add note to task %s: %v\n", req.TaskID, err)
		}
	}

	runtime := req.Runtime
	if req.Environment != "" {
		if envCfg, ok := s.cfg.Environments[req.Environment]; ok {
			runtime = controller.ResolveLaunchRuntime(envCfg)
		} else {
			http.Error(w, fmt.Sprintf("unknown environment %q", req.Environment), http.StatusBadRequest)
			return
		}
	}

	opts := spawn.LaunchOpts{
		Provider:       req.Provider,
		Dir:            req.Dir,
		Model:          req.Model,
		Mode:           req.Mode,
		Prompt:         prompt,
		Runtime:        runtime,
		Execution:      req.Execution,
		Shell:          req.Shell,
		SessionManager: req.SessionManager,
		OTELEnabled:    req.OTELEnabled,
		Profile:        req.Profile,
	}
	result, err := s.launchFn(opts)
	if err != nil {
		// A profile that cannot be started this way, or a mode the agent lacks, is what was asked for being wrong.
		status := http.StatusInternalServerError
		for _, asked := range []error{controller.ErrProfileNotHost, controller.ErrProfileConflict, controller.ErrProfileUnsupported, controller.ErrRuntimeNotLocal, profile.ErrUnknownProfile, provider.ErrModeUnsupported} {
			if errors.Is(err, asked) {
				status = http.StatusBadRequest
			}
		}
		http.Error(w, err.Error(), status)
		return
	}
	if result.SandboxName != "" && result.OTELSessionID != "" && s.sessionStore != nil {
		s.sessionStore.PutMeta(result.SandboxName, controller.LaunchMeta{
			SessionID: result.OTELSessionID,
			Provider:  opts.Provider,
			Dir:       opts.Dir,
		})
	}
	w.WriteHeader(http.StatusOK)
	resp := map[string]interface{}{
		"status":       "launched",
		"tmux_session": result.TmuxSession,
	}
	if result.SandboxName != "" {
		resp["sandbox_name"] = result.SandboxName
	}
	if result.OTELSessionID != "" {
		resp["otel_session_id"] = result.OTELSessionID
	}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		debuglog.Log("encode launch response: %v", err)
	}
}

func (s *Server) handleAnnotateTurn(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	var req struct {
		Turn  int    `json:"turn"`
		Label string `json:"label"`
		Note  string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	store := evaluation.NewStore(sessionID)
	if req.Label == "" {
		if err := store.Remove(req.Turn); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		if err := store.Save(evaluation.Annotation{
			Turn: req.Turn, Label: req.Label, Note: req.Note, Timestamp: time.Now(),
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]string{"status": "ok"}); err != nil {
		debuglog.Log("encode annotate response: %v", err)
	}
}

func (s *Server) handleGetAnnotations(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	store := evaluation.NewStore(sessionID)
	annotations, err := store.Load()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if annotations == nil {
		annotations = []evaluation.Annotation{}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"annotations": annotations}); err != nil {
		debuglog.Log("encode annotations response: %v", err)
	}
}

func (s *Server) handleUpdateSessionMeta(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FilePath      string   `json:"filePath"`
		Annotation    *string  `json:"annotation"`
		Tags          []string `json:"tags"`
		Note          *string  `json:"note"`
		Starred       *bool    `json:"starred"`
		ROIMultiplier *float64 `json:"roiMultiplier"`
		TaskType      *string  `json:"taskType"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.FilePath == "" {
		http.Error(w, "filePath required", http.StatusBadRequest)
		return
	}
	if !s.requireSessionFile(w, req.FilePath) {
		return
	}
	err := controller.UpdateSessionMeta(req.FilePath, controller.MetaPatch{
		Annotation:    req.Annotation,
		Tags:          req.Tags,
		Note:          req.Note,
		Starred:       req.Starred,
		ROIMultiplier: req.ROIMultiplier,
		TaskType:      req.TaskType,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]string{"status": "ok"}); err != nil {
		debuglog.Log("encode update meta response: %v", err)
	}
}

func (s *Server) handleGetSessionMeta(w http.ResponseWriter, r *http.Request) {
	filePath := r.URL.Query().Get("file")
	if filePath == "" {
		http.Error(w, "missing file param", http.StatusBadRequest)
		return
	}
	if !s.requireSessionFile(w, filePath) {
		return
	}
	meta := history.LoadMeta(filePath)
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(meta); err != nil {
		debuglog.Log("encode meta response: %v", err)
	}
}

func (s *Server) handleArchive(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")

	if s.discoverFn == nil {
		http.Error(w, "not configured", http.StatusServiceUnavailable)
		return
	}

	agents, err := s.cachedDiscover()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	for i := range agents {
		a := agents[i]
		if a.SessionID != sessionID && fmt.Sprintf("%d", a.PID) != sessionID {
			continue
		}
		action := controller.DetermineKillAction(a)
		switch action.Type {
		case controller.KillProcess:
			if s.killFn != nil {
				if err := s.killFn(a.PID, a.TMuxSession); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
			}
		case controller.KillSandbox:
			if s.composeEngine != nil {
				if err := controller.ExecuteKillSandbox(action, s.composeEngine); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
			}
		}
		w.WriteHeader(http.StatusOK)
		if err := json.NewEncoder(w).Encode(map[string]string{"status": "killed"}); err != nil {
			debuglog.Log("encode archive response: %v", err)
		}
		return
	}
	http.Error(w, "agent not found", http.StatusNotFound)
}

func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]string{"status": "not implemented"}); err != nil {
		debuglog.Log("encode diff response: %v", err)
	}
}

// dashboardHistory is /api/history's list: history.Visible with the
// dashboard's options. Each row's hidden names the reveals
// (history.DashboardReveals) that must all be on for the React app to show
// it; the app reads it and applies no rule.
func dashboardHistory(sessions []history.Session) []map[string]any {
	return historyRows(sessions, history.DashboardOpts(), history.DashboardReveals)
}

// historyRows drops a session hidden by a kind no reveal covers, so the
// client never shows it by default.
func historyRows(sessions []history.Session, opts history.VisibleOpts, reveals []history.Reveal) []map[string]any {
	var covered history.Kind
	for _, r := range reveals {
		covered |= r.Kinds
	}
	result := []map[string]any{}
	for _, s := range sessions {
		if history.HiddenBy(s, opts)&^covered != 0 {
			continue
		}
		result = append(result, historyRow(s, history.HiddenUntil(s, opts, reveals)))
	}
	return result
}

// historyRow is one session of /api/history.
func historyRow(s history.Session, hidden []string) map[string]any {
	return map[string]any{
		"id":             s.ID,
		"provider":       s.Provider,
		"project":        s.Project,
		"filePath":       s.FilePath,
		"startTime":      s.StartTime.Format(time.RFC3339),
		"lastActive":     s.LastActive.Format(time.RFC3339),
		"turnCount":      s.TurnCount,
		"tokensIn":       s.TokensIn,
		"tokensOut":      s.TokensOut,
		"costUSD":        s.CostUSD,
		"firstPrompt":    s.FirstPrompt,
		"title":          s.Title,
		"shownTitle":     history.ShownTitle(s), // the title to show; the client never picks one
		"hidden":         hidden,                // reveals needed to show it; the client never decides
		"resumable":      s.Resumable,
		"annotation":     s.Annotation,
		"tags":           s.Tags,
		"note":           s.Note,
		"isSubagent":     s.IsSubagent,
		"permissionMode": s.PermissionMode,
		"starred":        s.Starred,
		"gitBranch":      s.GitBranch,
		"lastPrompt":     s.LastPrompt,
		"lastAction":     s.LastAction,
		"model":          s.Model,
		"roiMultiplier":  s.ROIMultiplier,
		"taskType":       s.TaskType,
		"durationMin":    s.DurationMin,
		// Infer location from file path: sandbox sessions run in /sandbox
		// so their project hash is "-sandbox".
		"location": func() string {
			if strings.Contains(s.FilePath, "/-sandbox/") {
				return "remote"
			}
			return "local"
		}(),
	}
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	opts := history.DiscoverOpts{Dir: dir}
	sessions, err := history.Discover(opts, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	result := dashboardHistory(sessions)

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"sessions": result}); err != nil {
		debuglog.Log("encode history response: %v", err)
	}
}

func (s *Server) handleTraceSubscribe(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]string{"status": "subscribed"}); err != nil {
		debuglog.Log("encode subscribe response: %v", err)
	}
}

func (s *Server) handleTraceUnsubscribe(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]string{"status": "unsubscribed"}); err != nil {
		debuglog.Log("encode unsubscribe response: %v", err)
	}
}

func (s *Server) handleFastTrace(w http.ResponseWriter, r *http.Request) {
	file := r.URL.Query().Get("file")
	if file == "" {
		http.Error(w, "missing file param", http.StatusBadRequest)
		return
	}
	if !strings.HasSuffix(file, ".jsonl") && !strings.HasSuffix(file, ".json") {
		http.Error(w, "invalid file", http.StatusBadRequest)
		return
	}
	if !s.requireSessionFile(w, file) {
		return
	}
	providerName := r.URL.Query().Get("provider")
	if providerName == "" {
		providerName = "claude"
	}
	if s.providerLookupFn == nil {
		http.Error(w, "not configured", http.StatusServiceUnavailable)
		return
	}
	p := s.providerLookupFn(providerName)
	if p == nil {
		http.Error(w, "unknown provider", http.StatusInternalServerError)
		return
	}
	turns, err := p.ParseTrace(file)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"turns": turnsToJSON(turns)}); err != nil {
		debuglog.Log("encode fast trace response: %v", err)
	}
}

func (s *Server) handleGetTrace(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")

	if s.discoverFn == nil || s.providerLookupFn == nil {
		http.Error(w, "not configured", http.StatusServiceUnavailable)
		return
	}
	agents, err := s.cachedDiscover()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var matched *agent.Agent
	for i := range agents {
		// A sandbox has no process here, so every sandbox's process id is 0: it is found by its session id or
		// its own name, never by that number.
		ag := &agents[i]
		byPID := ag.PID != 0 && fmt.Sprintf("%d", ag.PID) == sessionID
		bySandbox := ag.Location == "remote" && ag.SandboxName != "" && ag.SandboxName == sessionID
		if (ag.SessionID != "" && ag.SessionID == sessionID) || byPID || bySandbox {
			matched = ag
			break
		}
	}
	if matched == nil {
		http.Error(w, "agent not found", http.StatusNotFound)
		return
	}

	var turns []trace.Turn

	if matched.Location == "remote" && matched.SessionFile == "" {
		sandboxName := matched.SandboxName
		if sandboxName == "" {
			sandboxName = matched.Name
		}
		sid := matched.SessionID
		if !controller.UUIDValid(sid) {
			if s.sessionStore != nil {
				if mapped := s.sessionStore.Get(sandboxName); mapped != "" {
					sid = mapped
				}
			}
		}
		turns = s.remoteTraces().Turns(sid, sandboxName)
	} else {
		sessionFile := matched.SessionFile
		providerName := matched.ProviderName
		p := s.providerLookupFn(providerName)
		if p == nil {
			http.Error(w, "unknown provider", http.StatusInternalServerError)
			return
		}
		var parseErr error
		turns, parseErr = p.ParseTrace(sessionFile)
		if parseErr != nil {
			http.Error(w, parseErr.Error(), http.StatusInternalServerError)
			return
		}
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"turns": turnsToJSON(turns)}); err != nil {
		debuglog.Log("encode trace response: %v", err)
	}
}

func turnsToJSON(turns []trace.Turn) []map[string]any {
	result := make([]map[string]any, len(turns))
	for i, t := range turns {
		actions := make([]map[string]any, len(t.Actions))
		for j, a := range t.Actions {
			action := map[string]any{
				"name":     a.Name,
				"snippet":  a.Snippet,
				"success":  a.Success,
				"errorMsg": a.ErrorMsg,
			}
			if a.FilePath != "" {
				action["filePath"] = a.FilePath
			}
			if a.OldString != "" {
				action["oldString"] = a.OldString
			}
			if a.NewString != "" {
				action["newString"] = a.NewString
			}
			if a.Content != "" {
				action["content"] = a.Content
			}
			actions[j] = action
		}
		result[i] = map[string]any{
			"number":     t.Number,
			"timestamp":  t.Timestamp.Format(time.RFC3339),
			"userText":   strings.Join(t.UserLines, "\n"),
			"outputText": strings.Join(t.OutputLines, "\n"),
			"actions":    actions,
			"tokensIn":   t.TokensIn,
			"tokensOut":  t.TokensOut,
			"costUSD":    t.CostUSD,
			"model":      t.Model,
		}
	}
	return result
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"results": []any{}}); err != nil {
			debuglog.Log("encode empty search response: %v", err)
		}
		return
	}
	results := []map[string]string{}
	if s.searchFn != nil {
		matches, err := s.searchFn(q, r.URL.Query().Get("automated") == "1")
		if err != nil {
			debuglog.Log("session search %q: %v", q, err) // details stay in the log
			http.Error(w, "search failed", http.StatusInternalServerError)
			return
		}
		// best match first; field names are what the web frontend reads
		for _, m := range matches {
			results = append(results, map[string]string{
				"sessionId": m.SessionID,
				"filePath":  m.Path,
				"snippet":   m.Snippet,
				"title":     m.Title,
				"project":   m.CWD,
			})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"results": results}); err != nil {
		debuglog.Log("encode search results response: %v", err)
	}
}

func (s *Server) handleExportJSONL(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	sessionFile := r.URL.Query().Get("file")
	providerName := r.URL.Query().Get("provider")
	if providerName == "" {
		providerName = "claude"
	}
	// Local providers read files; the K8s provider resolves its own k8s:// ids.
	k8sID := providerName == "k8s" && strings.HasPrefix(sessionFile, "k8s://")
	if !k8sID && !s.requireSessionFile(w, sessionFile) {
		return
	}

	if s.ctrl == nil || s.providerLookupFn == nil {
		http.Error(w, "not configured", http.StatusServiceUnavailable)
		return
	}

	p := s.providerLookupFn(providerName)
	if p == nil {
		http.Error(w, "unknown provider", http.StatusBadRequest)
		return
	}
	turns, err := p.ParseTrace(sessionFile)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	ctx := controller.ExportContext{
		SessionID:    sessionID,
		SessionFile:  sessionFile,
		ProviderName: providerName,
		Turns:        controller.TurnsToInputs(turns),
		EvalStore:    evaluation.NewStore(sessionID),
	}

	result, err := s.ctrl.ExportJSONL(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"status": "exported",
		"path":   result.Path,
		"count":  result.Count,
	}); err != nil {
		debuglog.Log("encode export JSONL response: %v", err)
	}
}

func (s *Server) handleExportOTEL(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	sessionFile := r.URL.Query().Get("file")
	providerName := r.URL.Query().Get("provider")
	if providerName == "" {
		providerName = "claude"
	}
	// Local providers read files; the K8s provider resolves its own k8s:// ids.
	k8sID := providerName == "k8s" && strings.HasPrefix(sessionFile, "k8s://")
	if !k8sID && !s.requireSessionFile(w, sessionFile) {
		return
	}

	if s.ctrl == nil || s.providerLookupFn == nil {
		http.Error(w, "not configured", http.StatusServiceUnavailable)
		return
	}

	p := s.providerLookupFn(providerName)
	if p == nil {
		http.Error(w, "unknown provider", http.StatusBadRequest)
		return
	}
	turns, err := p.ParseTrace(sessionFile)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	ctx := controller.ExportContext{
		SessionID:    sessionID,
		SessionFile:  sessionFile,
		ProviderName: providerName,
		Turns:        controller.TurnsToInputs(turns),
		EvalStore:    evaluation.NewStore(sessionID),
	}

	result, err := s.ctrl.ExportOTEL(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"status":   "exported",
		"endpoint": result.Path,
		"count":    result.Count,
	}); err != nil {
		debuglog.Log("encode export OTEL response: %v", err)
	}
}

func (s *Server) handlePlugins(w http.ResponseWriter, r *http.Request) {
	var plugins []plugin.Plugin
	if s.pluginExec != nil {
		plugins = s.pluginExec.Plugins()
	}
	if plugins == nil {
		plugins = []plugin.Plugin{}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"plugins": plugins}); err != nil {
		debuglog.Log("encode plugins response: %v", err)
	}
}

func (s *Server) handlePluginData(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if s.pluginExec == nil {
		http.Error(w, "plugins not configured", http.StatusServiceUnavailable)
		return
	}
	data, err := s.pluginExec.Execute(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		debuglog.Log("encode plugin data response: %v", err)
	}
}

func (s *Server) handleInsight(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Data   json.RawMessage `json:"data"`
		Prompt string          `json:"prompt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}

	if s.cfg.Sessions.APIKey == "" {
		http.Error(w, "insight requires an API key (set sessions.api_key in config)", http.StatusServiceUnavailable)
		return
	}

	cfg := insight.Config{
		Model:  s.cfg.Sessions.TitleModel, // empty is insight's default, haiku
		APIKey: s.cfg.Sessions.APIKey,
	}

	prompt := insight.DashboardPrompt(req.Prompt, req.Data)

	result, err := insight.Generate(cfg, prompt)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]string{"insight": result}); err != nil {
		debuglog.Log("encode insight response: %v", err)
	}
}

func (s *Server) handleBrowseDir(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if path == "" {
		homeDir, err := os.UserHomeDir()
		if err != nil {
			http.Error(w, "unable to determine home directory", http.StatusInternalServerError)
			return
		}
		path = homeDir
	}

	entries, err := os.ReadDir(path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	type dirEntry struct {
		Name  string `json:"name"`
		IsDir bool   `json:"isDir"`
	}

	var result []dirEntry
	for _, e := range entries {
		// Filter hidden files
		if len(e.Name()) > 0 && e.Name()[0] == '.' {
			continue
		}
		result = append(result, dirEntry{
			Name:  e.Name(),
			IsDir: e.IsDir(),
		})
	}

	// Sort: directories first, then alphabetically
	sort.Slice(result, func(i, j int) bool {
		if result[i].IsDir != result[j].IsDir {
			return result[i].IsDir
		}
		return result[i].Name < result[j].Name
	})

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"path":    path,
		"entries": result,
	}); err != nil {
		debuglog.Log("encode browse dir response: %v", err)
	}
}

func (s *Server) handleRecentDirs(w http.ResponseWriter, r *http.Request) {
	if s.recentDirsFn == nil {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"directories": []RecentDirInfo{}}); err != nil {
			debuglog.Log("encode empty recent dirs response: %v", err)
		}
		return
	}

	dirs := s.recentDirsFn(20)
	if dirs == nil {
		dirs = []RecentDirInfo{}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"directories": dirs}); err != nil {
		debuglog.Log("encode recent dirs response: %v", err)
	}
}

func (s *Server) handleSessionDiffs(w http.ResponseWriter, r *http.Request) {
	sessionFile := r.URL.Query().Get("file")
	if sessionFile == "" {
		http.Error(w, "file parameter required", http.StatusBadRequest)
		return
	}
	if !s.requireSessionFile(w, sessionFile) {
		return
	}

	if s.providerLookupFn == nil {
		http.Error(w, "trace parser not configured", http.StatusServiceUnavailable)
		return
	}

	parser := s.providerLookupFn("claude")
	turns, err := parser.ParseTrace(sessionFile)
	if err != nil {
		http.Error(w, fmt.Sprintf("parse trace: %v", err), http.StatusNotFound)
		return
	}

	diffs := sessiondiff.Extract(turns)

	totalAdded, totalRemoved := 0, 0
	for _, d := range diffs {
		totalAdded += d.Added
		totalRemoved += d.Removed
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"files":        diffs,
		"totalFiles":   len(diffs),
		"totalAdded":   totalAdded,
		"totalRemoved": totalRemoved,
	}); err != nil {
		debuglog.Log("encode session diffs: %v", err)
	}
}

func (s *Server) handleCosts(w http.ResponseWriter, r *http.Request) {
	if s.discoverFn == nil {
		http.Error(w, "not configured", http.StatusServiceUnavailable)
		return
	}
	agents, err := s.cachedDiscover()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	result := controller.CostsByProject(agents)

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"costs": result}); err != nil {
		debuglog.Log("encode costs response: %v", err)
	}
}

func (s *Server) handleAgents(w http.ResponseWriter, r *http.Request) {
	if s.discoverFn == nil {
		http.Error(w, "not configured", http.StatusServiceUnavailable)
		return
	}
	agents, err := s.cachedDiscover()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Copy to avoid mutating cached slice
	result := make([]agent.Agent, len(agents))
	copy(result, agents)

	if q := r.URL.Query().Get("filter"); q != "" {
		result = controller.FilterAgents(result, q)
	}
	if sortField := r.URL.Query().Get("sort"); sortField != "" {
		controller.SortAgents(result, sortField)
	}

	// Serialize
	items := make([]map[string]any, len(result))
	for i, a := range result {
		items[i] = map[string]any{
			"pid":            a.PID,
			"sessionId":      a.SessionID,
			"name":           a.Name,
			"provider":       a.ProviderName,
			"model":          a.Model,
			"shortModel":     a.ShortModel(),
			"project":        a.ShortProject(),
			"workingDir":     a.WorkingDir,
			"status":         a.Status.String(),
			"activity":       a.Activity,
			"profile":        a.Profile,
			"profileNote":    a.ProfileNote,
			"launcher":       a.Launcher,
			"source":         a.Source.String(),
			"sessionFile":    a.SessionFile,
			"tmuxSession":    a.TMuxSession,
			"tokensIn":       a.TokensIn,
			"tokensOut":      a.TokensOut,
			"costUSD":        a.EstCostUSD,
			"costFromLedger": a.CostFromLedger, // the priced ledger's cost, not the transcript's estimate
			"costFloor":      a.CostFloor,      // part of it priced at the cheap end of a guess, or not at all
			"costUnknown":    a.CostUnknown,    // nothing measured it: a sandbox whose calls bypass the model proxy
			"costKey":        a.CostKey,        // a total counts each non-empty key once (controller.TotalCost's rule)
			"cpuPercent":     a.CPUPercent,
			"memoryMB":       a.MemoryMB,
			"gitBranch":      a.GitBranch,
			"lastAction":     a.LastAction,
			"startTime":      a.StartTime.Format(time.RFC3339),
			"lastActivity":   a.LastActivity.Format(time.RFC3339),
		}
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"agents": items}); err != nil {
		debuglog.Log("encode agents response: %v", err)
	}
}

func (s *Server) handleEnvironments(w http.ResponseWriter, r *http.Request) {
	type entry struct {
		Name      string `json:"name"`
		Type      string `json:"type"`
		Gateway   string `json:"gateway,omitempty"`
		Namespace string `json:"namespace,omitempty"`
	}
	names := controller.EnvironmentNames(s.cfg.Environments)
	envs := make([]entry, len(names))
	for i, name := range names {
		ec := s.cfg.Environments[name]
		envs[i] = entry{
			Name:      name,
			Type:      ec.Type,
			Gateway:   ec.Gateway,
			Namespace: ec.Namespace,
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"environments": envs})
}

func (s *Server) handleAgentConfigs(w http.ResponseWriter, r *http.Request) {
	type entry struct {
		Name      string   `json:"name"`
		Runtime   string   `json:"runtime"`
		Inference string   `json:"inference,omitempty"`
		Model     string   `json:"model,omitempty"`
		Prompt    string   `json:"prompt,omitempty"`
		MCP       []string `json:"mcp,omitempty"`
		Skills    []string `json:"skills,omitempty"`
		Policy    string   `json:"policy,omitempty"`
	}
	configs := make([]entry, len(s.cfg.AgentConfigs))
	for i, ac := range s.cfg.AgentConfigs {
		configs[i] = entry{
			Name:      ac.Name,
			Runtime:   ac.Runtime,
			Inference: ac.Inference,
			Model:     ac.Model,
			Prompt:    ac.Prompt,
			MCP:       ac.MCP,
			Skills:    ac.Skills,
			Policy:    ac.Policy,
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"configs": configs})
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if sessionID == "" {
		http.Error(w, "session ID required", http.StatusBadRequest)
		return
	}

	sessions, err := history.Discover(history.DiscoverOpts{}, "")
	if err != nil {
		http.Error(w, fmt.Sprintf("discover sessions: %v", err), http.StatusInternalServerError)
		return
	}

	for _, sess := range sessions {
		if sess.ID == sessionID {
			if err := controller.DeleteSession(sess); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(map[string]string{"status": "deleted"}); err != nil {
				debuglog.Log("encode delete session response: %v", err)
			}
			return
		}
	}
	http.Error(w, "session not found", http.StatusNotFound)
}

func (s *Server) handleKill(w http.ResponseWriter, r *http.Request) {
	agentID := r.PathValue("id")
	if agentID == "" {
		http.Error(w, "agent ID required", http.StatusBadRequest)
		return
	}

	if s.discoverFn == nil {
		http.Error(w, "not configured", http.StatusServiceUnavailable)
		return
	}
	agents, err := s.cachedDiscover()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Find the agent by PID or session ID
	var target *agent.Agent
	for i := range agents {
		if agents[i].SessionID == agentID || fmt.Sprintf("%d", agents[i].PID) == agentID {
			target = &agents[i]
			break
		}
	}
	if target == nil {
		http.Error(w, "agent not found", http.StatusNotFound)
		return
	}

	action := controller.DetermineKillAction(*target)

	switch action.Type {
	case controller.KillProcess:
		if s.killFn == nil {
			http.Error(w, "kill not configured", http.StatusServiceUnavailable)
			return
		}
		if err := s.killFn(target.PID, target.TMuxSession); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	case controller.KillPod:
		// Use kubectl to delete the pod
		cmd := exec.Command("kubectl", "delete", "pod", action.PodName, "-n", action.Namespace) // #nosec G204
		if out, err := cmd.CombinedOutput(); err != nil {
			http.Error(w, fmt.Sprintf("kubectl delete: %s: %v", string(out), err), http.StatusInternalServerError)
			return
		}
	case controller.KillRemoveOnly:
		// Session-only entry, nothing to kill
	case controller.KillSandbox:
		if s.composeEngine != nil {
			if err := controller.ExecuteKillSandbox(action, s.composeEngine); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"status":   "killed",
		"killType": action.Type,
	}); err != nil {
		debuglog.Log("encode kill response: %v", err)
	}
}

func (s *Server) handleGenerateTitles(w http.ResponseWriter, r *http.Request) {
	sessions, err := history.Discover(history.DiscoverOpts{}, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	cfg := history.TitleConfig{
		Enabled: true,
		Model:   s.cfg.Sessions.TitleModel,
		APIKey:  s.cfg.Sessions.APIKey,
		Output:  io.Discard,
	}

	count, err := history.GenerateTitles(sessions, cfg)

	result := map[string]any{"generated": count}
	if err != nil {
		result["error"] = err.Error()
	}

	w.Header().Set("Content-Type", "application/json")
	if encErr := json.NewEncoder(w).Encode(result); encErr != nil {
		debuglog.Log("encode generate-titles response: %v", encErr)
	}
}

func (s *Server) handleTeams(w http.ResponseWriter, r *http.Request) {
	teams, err := team.ListTeamsDefault()
	if err != nil {
		// No teams directory or unreadable is not an error for the API;
		// just return an empty list.
		teams = nil
	}

	type teamResp struct {
		Name        string        `json:"name"`
		Description string        `json:"description"`
		Members     []team.Member `json:"members"`
	}

	items := make([]teamResp, len(teams))
	for i, t := range teams {
		members := t.Members
		if members == nil {
			members = []team.Member{}
		}
		items[i] = teamResp{
			Name:        t.Name,
			Description: t.Description,
			Members:     members,
		}
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"teams": items}); err != nil {
		debuglog.Log("encode teams response: %v", err)
	}
}

func (s *Server) handleProviderHealth(w http.ResponseWriter, r *http.Request) {
	type providerStatus struct {
		Name      string `json:"name"`
		Enabled   bool   `json:"enabled"`
		Installed bool   `json:"installed"`
	}

	names := []string{"claude", "codex"}
	providers := make([]providerStatus, 0, len(names))
	for _, name := range names {
		_, err := exec.LookPath(name)
		providers = append(providers, providerStatus{
			Name:      name,
			Enabled:   s.cfg.IsProviderEnabled(name),
			Installed: err == nil,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"providers": providers}); err != nil {
		debuglog.Log("encode provider health response: %v", err)
	}
}

func (s *Server) handleRemoteHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if s.composeEngine == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "unconfigured",
			"available": false,
			"message":   "remote backend not configured — set remote.backend: openshell in ~/.aimux/config.yaml",
		})
		return
	}

	gatewayURL := s.cfg.Remote.Gateway
	if gatewayURL == "" {
		gatewayURL = "http://127.0.0.1:8090"
	}

	// Probe the gateway with a short timeout. Any HTTP response (even 404)
	// means the gateway process is up. Connection refused means it's down.
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(gatewayURL) // #nosec G107
	if err != nil {
		msg := "gateway unreachable"
		if strings.Contains(err.Error(), "connection refused") {
			msg = fmt.Sprintf("gateway not running at %s — start with: openshell-gateway --config ~/.config/openshell/gateway-podman.toml", gatewayURL)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "error",
			"available": false,
			"gateway":   gatewayURL,
			"message":   msg,
		})
		return
	}
	_ = resp.Body.Close()

	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":    "connected",
		"available": true,
		"gateway":   gatewayURL,
		"message":   "",
	})
}

func (s *Server) handleGetROIConfig(w http.ResponseWriter, _ *http.Request) {
	rate := s.cfg.ROI.HourlyRate
	if rate <= 0 {
		rate = 150.0
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"hourlyRate":  rate,
		"multipliers": history.TaskMultiplier,
	})
}

// handleFocus brings the iTerm2 pane of the running agent {id} (session ID,
// unique prefix or PID) to the front.
func (s *Server) handleFocus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fail := func(status int, err error, extra map[string]any) {
		body := map[string]any{"error": err.Error(), "focused": false}
		for k, v := range extra {
			body[k] = v
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	if s.discoverFn == nil {
		fail(http.StatusServiceUnavailable, errors.New("not configured"), nil)
		return
	}
	agents, err := s.cachedDiscover()
	if err != nil {
		fail(http.StatusInternalServerError, err, nil)
		return
	}
	target, err := controller.FindLiveAgent(agents, r.PathValue("id"))
	switch {
	case errors.Is(err, controller.ErrAmbiguousAgent):
		fail(http.StatusConflict, err, nil)
		return
	case err != nil:
		fail(http.StatusNotFound, err, nil)
		return
	}
	res, err := controller.FocusAgent(target, s.focuser)
	switch {
	case errors.Is(err, controller.ErrNoPane):
		fail(http.StatusUnprocessableEntity, err, map[string]any{"hint": res.Hint, "pid": res.PID, "session_id": res.SessionID})
		return
	case err != nil:
		fail(http.StatusBadGateway, err, map[string]any{"hint": res.Hint})
		return
	}
	_ = json.NewEncoder(w).Encode(res)
}

// ledgerFolder is where the ledger is read from: what SetLedgerDir said, else ~/.aimux/ledger.
func (s *Server) ledgerFolder() (string, error) {
	if s.ledgerDir != "" {
		return s.ledgerDir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.New("the home folder is not known, so the ledger cannot be found")
	}
	return filepath.Join(home, ".aimux", "ledger"), nil
}

// sessionReport answers a request that names one session (?session=, an id or the start of one) with what read
// returns for it: 404 when the ledger holds no such session, 400 when the start names several.
func sessionReport[T any](s *Server, w http.ResponseWriter, r *http.Request, read func(dir, session string) (T, error)) {
	w.Header().Set("Content-Type", "application/json")
	dir, err := s.ledgerFolder()
	status := http.StatusInternalServerError
	if err == nil {
		var report T
		if report, err = read(dir, r.URL.Query().Get("session")); err == nil {
			if encodeErr := json.NewEncoder(w).Encode(report); encodeErr != nil {
				debuglog.Log("encode session report: %v", encodeErr)
			}
			return
		}
		switch {
		case errors.Is(err, controller.ErrNoSession):
			status = http.StatusNotFound
		case errors.Is(err, controller.ErrAmbiguousSession), errors.Is(err, controller.ErrSessionBy):
			status = http.StatusBadRequest
		}
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// handleTimeline serves GET /api/timeline?session=: what happened in one session, each model call and the tool
// calls it asked for; with by=agent, the session summed per agent as a tree. They are the reports `aimux timeline`
// prints, from the same functions.
func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	sessionReport(s, w, r, func(dir, session string) (any, error) {
		query := r.URL.Query()
		if query.Get("by") == "span" {
			// For a page that draws: the session's spans, and one window of it placed (turn: a turn, "latest"
			// when left out, "all" for the whole session). The page multiplies; it lays nothing out itself.
			turn := query.Get("turn")
			switch turn {
			case "":
				turn = "latest"
			case "all":
				turn = ""
			}
			return controller.SessionWaterfallPage(dir, session, turn)
		}
		return controller.SessionView(dir, session, query.Get("by"))
	})
}

// handleMeter serves the ledger's meter: the model calls that passed the model proxy, summed per session, model,
// day or role. It is the report `aimux cost` prints, from the same function, so the two cannot disagree. Query:
// since (a duration, a number of days as 7d, or all; default 24h), by (session, model, day or role, or tool for the ledger's tool calls and subagent for its subagent runs, as `aimux cost --by tool` and `--by subagent` print them; default
// session), session (an id or the start of one).
func (s *Server) handleMeter(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	since := query.Get("since")
	if since == "" {
		since = "24h"
	}
	w.Header().Set("Content-Type", "application/json")
	dir, err := s.ledgerFolder()
	if err == nil {
		var report any
		if report, err = controller.Usage(dir, since, query.Get("by"), query.Get("session"), time.Now()); err == nil {
			if encodeErr := json.NewEncoder(w).Encode(report); encodeErr != nil {
				debuglog.Log("encode meter response: %v", encodeErr)
			}
			return
		}
	}
	status := http.StatusInternalServerError
	if errors.Is(err, controller.ErrMeterBy) || errors.Is(err, controller.ErrMeterSince) || errors.Is(err, controller.ErrAmbiguousSession) || errors.Is(err, controller.ErrNoSession) {
		status = http.StatusBadRequest
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// machineLimit bounds one read of this machine's services: each probe has its own shorter limit inside.
const machineLimit = 10 * time.Second

// writeMachine answers one of the machine endpoints: 503 when the server was handed no reader for it, the
// reader's document, or its error as JSON.
func writeMachine[T any](w http.ResponseWriter, r *http.Request, what string, read func(context.Context) (T, error)) {
	w.Header().Set("Content-Type", "application/json")
	if read == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "this server was not given a way to read " + what})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), machineLimit)
	defer cancel()
	doc, err := read(ctx)
	if err != nil {
		if errors.As(err, new(notFound)) {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		if errors.As(err, new(conflict)) {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	if err := json.NewEncoder(w).Encode(doc); err != nil {
		debuglog.Log("encode %s response: %v", what, err)
	}
}

// handleFindings serves what is worth a look on this machine and what to do about each: what `aimux findings
// --json` prints. Query: since (a duration, a number of days as 7d, or all; 7d when left out).
func (s *Server) handleFindings(w http.ResponseWriter, r *http.Request) {
	since := r.URL.Query().Get("since")
	if since == "" {
		since = "7d"
	}
	opts, err := controller.ParseMeterOptions(since, "", "", time.Now())
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	var read func(context.Context) (controller.FindingsReport, error)
	if s.machine.Findings != nil {
		read = func(ctx context.Context) (controller.FindingsReport, error) {
			return s.machine.Findings(ctx, opts.Since)
		}
	}
	writeMachine(w, r, "the findings", read)
}

// handleCorrections serves the corrections detection recorded: what `aimux evals corrections --json` prints.
// evalsWindow reads ?since= (a duration, a number of days as 7d, or all; def when left out) as a window, 0 for all;
// a value that is none of these is answered with a 400 and false.
func evalsWindow(w http.ResponseWriter, r *http.Request, def string) (time.Duration, bool) {
	since := r.URL.Query().Get("since")
	if since == "" {
		since = def
	}
	now := time.Now()
	opts, err := controller.ParseMeterOptions(since, "", "", now)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return 0, false
	}
	if opts.Since.IsZero() {
		return 0, true
	}
	return now.Sub(opts.Since), true
}

// handleCorrections serves the corrections detection recorded: what `aimux evals corrections --json` prints, or,
// with ?type= (a failure type, preferences or untyped), one pattern's corrections as reviewed with the standing
// reviews by case key (the Evals tab). Query: since (7d when left out). Read only.
func (s *Server) handleCorrections(w http.ResponseWriter, r *http.Request) {
	window, ok := evalsWindow(w, r, "7d")
	if !ok {
		return
	}
	if id := r.URL.Query().Get("type"); id != "" {
		type patternDoc struct {
			controller.CorrectionList
			Reviews map[string]evals.Review `json:"reviews"`
		}
		var read func(context.Context) (patternDoc, error)
		if s.machine.PatternCorrections != nil {
			read = func(ctx context.Context) (patternDoc, error) {
				list, reviews, err := s.machine.PatternCorrections(ctx, id, window)
				if reviews == nil {
					reviews = map[string]evals.Review{}
				}
				return patternDoc{list, reviews}, err
			}
		}
		writeMachine(w, r, "the corrections", read)
		return
	}
	var read func(context.Context) (controller.CorrectionList, error)
	if s.machine.Corrections != nil {
		read = func(ctx context.Context) (controller.CorrectionList, error) {
			return s.machine.Corrections(ctx, window)
		}
	}
	writeMachine(w, r, "the corrections", read)
}

// handleEvalsPatterns serves the Evals tab's front page: controller.Patterns, what `aimux evals patterns --json`
// prints. Query: since (30d when left out). Read only.
func (s *Server) handleEvalsPatterns(w http.ResponseWriter, r *http.Request) {
	window, ok := evalsWindow(w, r, "30d")
	if !ok {
		return
	}
	var read func(context.Context) (controller.PatternReport, error)
	if s.machine.Patterns != nil {
		read = func(ctx context.Context) (controller.PatternReport, error) { return s.machine.Patterns(ctx, window) }
	}
	writeMachine(w, r, "the patterns", read)
}

// handleEvalsFixes serves a failure type's fix page: controller.ReadFixPage, what `aimux evals fixes <type> --json`
// prints. Query: type (required). Read only: proposing, notes and approval stay in the CLI and the TUI for now.
func (s *Server) handleEvalsFixes(w http.ResponseWriter, r *http.Request) {
	typ := r.URL.Query().Get("type")
	var read func(context.Context) (controller.FixPage, error)
	if s.machine.FixPage != nil {
		if typ == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "say which failure type: ?type=<id>"})
			return
		}
		read = func(ctx context.Context) (controller.FixPage, error) {
			page, err := s.machine.FixPage(ctx, typ)
			if errors.Is(err, controller.ErrNotAFailureType) {
				return page, notFound{err}
			}
			return page, err
		}
	}
	writeMachine(w, r, "the fixes", read)
}

// handleSystemOverview serves the System tab's first screen: controller.SystemOverview over one reading of the
// machine, the same reading and the same answer as the TUI's System view.
func (s *Server) handleSystemOverview(w http.ResponseWriter, r *http.Request) {
	var read func(context.Context) (controller.Overview, error)
	if s.machine.System != nil {
		read = func(ctx context.Context) (controller.Overview, error) {
			return controller.SystemOverview(s.machine.System(ctx)), nil
		}
	}
	writeMachine(w, r, "this machine", read)
}

// handleServices serves the background services and their health: what `aimux status --json` prints.
func (s *Server) handleServices(w http.ResponseWriter, r *http.Request) {
	writeMachine(w, r, "the services", s.machine.Services)
}

// handleProxyDoctor serves the model proxy's diagnosis: what `aimux model proxy doctor --json` prints, without
// the finding about the shell, since a page is not in one.
func (s *Server) handleProxyDoctor(w http.ResponseWriter, r *http.Request) {
	writeMachine(w, r, "the model proxy's diagnosis", s.machine.ProxyDoctor)
}

// handleEngines serves the engines, the roles and the subagent definitions: what `aimux engine list --json`
// prints.
func (s *Server) handleEngines(w http.ResponseWriter, r *http.Request) {
	writeMachine(w, r, "the engines", s.machine.Engines)
}

// handleQueueTasks serves this machine's task queue as `aimux tasks --json` prints it. The queue's routes are under
// /api/queue: /api/tasks is the dashboard's other task lists.
func (s *Server) handleQueueTasks(w http.ResponseWriter, r *http.Request) {
	writeMachine(w, r, "the task queue", s.machine.TaskList)
}

// handleQueueTask serves one queue task's screen as `aimux tasks get <id> --json` prints it; 404 for an unknown task.
func (s *Server) handleQueueTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	read := s.machine.TaskScreen
	if read == nil {
		writeMachine[any](w, r, "the task queue", nil)
		return
	}
	writeMachine(w, r, "the task", func(ctx context.Context) (any, error) {
		doc, err := read(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return nil, notFound{err}
		}
		return doc, err
	})
}

// handleQueueTaskDiff serves a task's change with its review's findings, ?round=1 what its last fix changed since
// the review before it; ?file= one file's patch with the findings placed at their lines. 404 for an unknown task.
func (s *Server) handleQueueTaskDiff(w http.ResponseWriter, r *http.Request) {
	id, file, round := r.PathValue("id"), r.URL.Query().Get("file"), r.URL.Query().Get("round") == "1"
	read := s.machine.TaskDiff
	if read == nil {
		writeMachine[any](w, r, "a task's change", nil)
		return
	}
	writeMachine(w, r, "the task's change", func(ctx context.Context) (any, error) {
		doc, err := read(ctx, id, file, round)
		if errors.Is(err, store.ErrNotFound) {
			return nil, notFound{err}
		}
		return doc, err
	})
}

// handleQueueTaskRetry does what aimux tasks retry does (?abandoned=1: --abandoned): 409 when the task's state
// does not allow it, 404 for an unknown task.
func (s *Server) handleQueueTaskRetry(w http.ResponseWriter, r *http.Request) {
	s.queueTaskAction(w, r, "retry", r.URL.Query().Get("abandoned") == "1")
}

// handleQueueTaskDrop does what aimux tasks drop does: 409 for a running task, 404 for an unknown one.
func (s *Server) handleQueueTaskDrop(w http.ResponseWriter, r *http.Request) {
	s.queueTaskAction(w, r, "drop", false)
}

func (s *Server) queueTaskAction(w http.ResponseWriter, r *http.Request, kind string, abandoned bool) {
	act := s.machine.TaskAction
	if act == nil {
		writeMachine[any](w, r, "an action on a task", nil)
		return
	}
	id := r.PathValue("id")
	var refusal *controller.TaskRefusal
	writeMachine(w, r, "the task", func(ctx context.Context) (any, error) {
		doc, err := act(ctx, id, kind, abandoned)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil, notFound{err}
		case errors.As(err, &refusal):
			return nil, conflict{err}
		}
		return doc, err
	})
}

// handleBudgets serves each budgeted engine's spend this period (controller.Budgets), as aimux engine list shows it.
func (s *Server) handleBudgets(w http.ResponseWriter, r *http.Request) {
	writeMachine(w, r, "the budgets", s.machine.Budgets)
}

// handleModels serves the report `aimux models --json` prints.
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	writeMachine(w, r, "the models", s.machine.Models)
}

// handleProfiles lists the profiles as every frontend does (controller.ListProfiles): the ones that start on
// this machine first, each with what it means.
func (s *Server) handleProfiles(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"profiles": controller.ListProfiles(s.profileDir)})
}

// notFound marks a reader's error as a missing item: writeMachine answers it 404, not 500.
type notFound struct{ error }

// conflict marks an action the item's state does not allow: writeMachine answers it 409.
type conflict struct{ error }

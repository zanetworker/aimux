package otel

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/subagent"
	collectorlogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	collectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// Service names a receiver reports in its health response. Only `aimux collect` builds the collector; the TUI
// starts the same receiver for itself.
const (
	CollectorService = "aimux-collector"
	ReceiverService  = "aimux-receiver"
)

// ReceiverHealth is the receiver's health response.
type ReceiverHealth struct {
	Service    string     `json:"service"`
	Version    string     `json:"version"`
	StartedAt  time.Time  `json:"started_at"`
	LastSpanAt *time.Time `json:"last_span_at,omitempty"`
	// The ledger, when the collector writes to it: its latest line's number, writes that failed, events of a kind
	// it keeps that lacked the ids to place them, and off when its file could not be opened at start.
	LedgerSeq     uint64 `json:"ledger_seq,omitempty"`
	LedgerFailed  uint64 `json:"ledger_failed,omitempty"`
	LedgerRefused uint64 `json:"ledger_refused,omitempty"`
	LedgerOff     bool   `json:"ledger_off,omitempty"`
	// Replay: this receiver keeps what it receives for readers on this machine, so they need not listen.
	Replay bool `json:"replay,omitempty"`
}

// Receiver is an OTLP/HTTP trace receiver that listens for incoming spans
// from Claude Code, Codex CLI, or any OTEL-instrumented agent.
// It stores spans in a SpanStore for the TUI to display.
type Receiver struct {
	store         *SpanStore
	server        *http.Server
	port          int
	keysByService map[string]subagent.AttrKeys
	version       string
	service       string
	startedAt     time.Time

	mu         sync.Mutex // protects counters and debugLog
	traceCount int        // number of /v1/traces requests received
	logsCount  int        // number of /v1/logs requests received
	otherCount int        // number of other requests received
	debugLog   []string   // recent request log for diagnostics
	bindAll    bool       // bind to 0.0.0.0 instead of 127.0.0.1 (for remote sandbox access)

	facts  *ledgerFacts // what the ledger learns from events; nil: nothing is written
	replay *replayLog   // the requests kept for readers on this machine; nil: none are kept
}

// SetLedger makes the receiver write what only the harness knows (a tool call's duration and class of failure,
// a subagent's kind) to w. A nil w records that a ledger was wanted and could not be opened: health says off.
// Call it before Start.
func (r *Receiver) SetLedger(w *ledger.Writer) {
	r.facts = &ledgerFacts{writer: w, wanted: true}
}

// noteLedger hands an event to the ledger's facts, under the name the harness gave it (the stored span's name
// may be rewritten for display). It reads the span and changes nothing in it.
func (r *Receiver) noteLedger(lr *logspb.LogRecord, span *Span) {
	if r.facts == nil || span == nil {
		return
	}
	event := lr.EventName
	if event == "" {
		event, _ = span.Attrs["event.name"].(string)
	}
	if i := strings.LastIndex(event, "."); i >= 0 {
		event = event[i+1:]
	}
	r.facts.note(event, span.Attrs, span.Start)
}

// NewReceiverWithKeys creates a new OTLP/HTTP receiver with per-service
// subagent attribute keys for automatic extraction.
func NewReceiverWithKeys(store *SpanStore, port int, keys map[string]subagent.AttrKeys) *Receiver {
	return &Receiver{
		store:         store,
		port:          port,
		keysByService: keys,
		service:       ReceiverService,
		startedAt:     time.Now().UTC(),
	}
}

// NewReceiver creates a new OTLP/HTTP receiver.
func NewReceiver(store *SpanStore, port int) *Receiver {
	return NewReceiverWithKeys(store, port, nil)
}

// NewReceiverWithVersion creates the collector's receiver: its health response names the collector and its build.
func NewReceiverWithVersion(store *SpanStore, port int, version string) *Receiver {
	r := NewReceiver(store, port)
	r.version, r.service = version, CollectorService
	return r
}

// SetBindAll configures the receiver to listen on all interfaces (0.0.0.0)
// instead of localhost only. Required when remote sandboxes send OTEL data
// via host.openshell.internal.
func (r *Receiver) SetBindAll(v bool) {
	r.bindAll = v
}

// Start begins listening for OTLP/HTTP trace data on the configured port.
// Non-blocking -- runs the server in a goroutine.
func (r *Receiver) Start() error {
	bindAddr := "127.0.0.1"
	if r.bindAll {
		bindAddr = "0.0.0.0"
	}
	r.server = &http.Server{
		Addr:         fmt.Sprintf("%s:%d", bindAddr, r.port),
		Handler:      r.loggingMiddleware(r.routes()),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	go func() {
		if err := r.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			// Log but don't crash -- the TUI continues without OTEL
			_ = err
		}
	}()

	return nil
}

// routes is the receiver's handlers by path, the same whether a request arrives or is replayed into it.
func (r *Receiver) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", r.handleHealth)
	mux.HandleFunc(replayPath, r.handleReplay)
	mux.HandleFunc("/v1/traces", r.handleTraces)
	mux.HandleFunc("/v1/logs", r.handleLogs)
	mux.HandleFunc("/v1/metrics", r.handleMetrics) // accept but ignore metrics
	mux.HandleFunc("/debug", r.handleDebug)        // diagnostic endpoint
	mux.HandleFunc("/v1/hooks", r.handleHooks)     // hook events from agents
	// Catch-all: some agents may send to "/" instead of signal-specific paths.
	mux.HandleFunc("/", r.handleFallback)
	return mux
}

func (r *Receiver) handleHealth(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	health := ReceiverHealth{
		Service:   r.service,
		Version:   r.version,
		StartedAt: r.startedAt,
	}
	if lastSpanAt := r.store.LastUpdate(); !lastSpanAt.IsZero() {
		lastSpanAt = lastSpanAt.UTC()
		health.LastSpanAt = &lastSpanAt
	}
	r.facts.health(&health)
	health.Replay = r.replay != nil

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(health)
}

// loggingMiddleware records every incoming request for diagnostics.
func (r *Receiver) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		urlStr := req.URL.Path
		if req.URL.RawQuery != "" {
			urlStr += "?" + req.URL.RawQuery
		}
		entry := fmt.Sprintf("%s %s %s cl=%d proto=%s",
			time.Now().Format("15:04:05"),
			req.Method, urlStr,
			req.ContentLength, req.Proto)
		r.mu.Lock()
		r.debugLog = append(r.debugLog, entry)
		if len(r.debugLog) > 50 {
			r.debugLog = r.debugLog[len(r.debugLog)-50:]
		}
		r.mu.Unlock()
		if r.replay != nil && keepable(req) {
			r.replay.keep(req)
		}
		next.ServeHTTP(w, req)
	})
}

// handleDebug returns receiver diagnostics as plain text.
// Access via: curl -H "X-Aimux-Replay-Token: $(cat ~/.aimux/collector-replay.token)" http://127.0.0.1:4318/debug
// Add ?events=1 to dump all stored events with attributes.
func (r *Receiver) handleDebug(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	traces, logs, other := r.traceCount, r.logsCount, r.otherCount
	logCopy := make([]string, len(r.debugLog))
	copy(logCopy, r.debugLog)
	r.mu.Unlock()

	w.Header().Set("Content-Type", "text/plain")
	_, _ = fmt.Fprintf(w, "aimux OTEL receiver debug\n")
	_, _ = fmt.Fprintf(w, "port: %d\n", r.port)
	_, _ = fmt.Fprintf(w, "traces: %d, logs: %d, other: %d\n", traces, logs, other)
	_, _ = fmt.Fprintf(w, "store entries: %d\n", r.store.TraceCount())
	// Everything below names sessions or shows what they said. A sandbox may send telemetry here, and through a
	// local container runtime it arrives from this machine's own address, so the address proves nothing: the rest
	// is for a caller that presents the owner's token.
	if !r.ownerAsks(req) {
		_, _ = fmt.Fprintf(w, "\nsessions, recent requests and events are shown to the owner: send the token in %s as the %s header\n",
			"~/.aimux/collector-replay.token", ReplayTokenHeader)
		return
	}
	_, _ = fmt.Fprintf(w, "store conversations: %s\n", strings.Join(r.store.ConversationIDs(), ", "))
	_, _ = fmt.Fprintf(w, "\n--- recent requests (%d) ---\n", len(logCopy))
	for _, entry := range logCopy {
		_, _ = fmt.Fprintf(w, "%s\n", entry)
	}

	// Show SpansToTurns output for each conversation
	if req.URL.Query().Get("turns") == "1" {
		_, _ = fmt.Fprintf(w, "\n--- SpansToTurns diagnostic ---\n")
		for _, convID := range r.store.ConversationIDs() {
			root := r.store.GetByConversation(convID)
			if root == nil {
				continue
			}
			turns := SpansToTurns(root)
			_, _ = fmt.Fprintf(w, "\n%s: root=%s children=%d → %d turns\n",
				convID, root.Name, len(root.Children), len(turns))
			for i, t := range turns {
				prompt := strings.Join(t.UserLines, " ")
				if len(prompt) > 60 {
					prompt = prompt[:57] + "..."
				}
				_, _ = fmt.Fprintf(w, "  turn %d: prompt=%q model=%s in=%d out=%d actions=%d\n",
					i, prompt, t.Model, t.TokensIn, t.TokensOut, len(t.Actions))
			}
		}
	}

	// Dump events if requested
	if req.URL.Query().Get("events") == "1" {
		_, _ = fmt.Fprintf(w, "\n--- stored events ---\n")
		for _, convID := range r.store.ConversationIDs() {
			root := r.store.GetByConversation(convID)
			if root == nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "\nconversation: %s\n", convID)
			dumpSpan(w, root, 0)
			for _, child := range root.Children {
				dumpSpan(w, child, 1)
			}
		}
	}
}

func dumpSpan(w http.ResponseWriter, s *Span, indent int) {
	prefix := strings.Repeat("  ", indent)
	_, _ = fmt.Fprintf(w, "%s[%s] %s (id=%s)\n", prefix, s.Start.Format("15:04:05"), s.Name, s.SpanID)
	for k, v := range s.Attrs {
		_, _ = fmt.Fprintf(w, "%s  %s = %v\n", prefix, k, v)
	}
}

// Stop shuts down the receiver.
func (r *Receiver) Stop() {
	if r.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = r.server.Shutdown(ctx)
	}
}

// Port returns the configured port.
func (r *Receiver) Port() int {
	return r.port
}

// Stats returns request counts for debugging. Thread-safe.
func (r *Receiver) Stats() (traces, logs, other int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.traceCount, r.logsCount, r.otherCount
}

// handleTraces processes incoming OTLP/HTTP POST /v1/traces requests.
// Accepts protobuf-encoded ExportTraceServiceRequest.
func (r *Receiver) handleTraces(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.traceCount++
	r.mu.Unlock()
	if req.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	defer func() { _ = req.Body.Close() }()
	body, err := io.ReadAll(req.Body)
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}

	var traceReq collectorpb.ExportTraceServiceRequest
	if err := proto.Unmarshal(body, &traceReq); err != nil {
		http.Error(w, "invalid protobuf", http.StatusBadRequest)
		return
	}

	// Process and store spans
	for _, resourceSpans := range traceReq.ResourceSpans {
		var protoAttrs []*commonpb.KeyValue
		if resourceSpans.Resource != nil {
			protoAttrs = resourceSpans.Resource.Attributes
		}
		resourceAttrs := extractResourceAttrs(protoAttrs, req)

		for _, scopeSpans := range resourceSpans.ScopeSpans {
			for _, protoSpan := range scopeSpans.Spans {
				span := protoSpanToSpan(protoSpan, resourceAttrs)
				r.enrichSubagent(span)
				r.store.Add(span)
			}
		}

		// Assemble trees for all traces we received
		traceIDs := make(map[string]bool)
		for _, scopeSpans := range resourceSpans.ScopeSpans {
			for _, protoSpan := range scopeSpans.Spans {
				tid := hex.EncodeToString(protoSpan.TraceId)
				traceIDs[tid] = true
			}
		}
		for tid := range traceIDs {
			r.store.AssembleTree(tid)
		}
	}

	// Return success (empty ExportTraceServiceResponse)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("{}"))
}

// protoSpanToSpan converts an OTLP protobuf span to our internal Span type.
func protoSpanToSpan(ps *tracepb.Span, resourceAttrs map[string]any) *Span {
	attrs := make(map[string]any)

	// Copy resource attributes
	for k, v := range resourceAttrs {
		attrs[k] = v
	}

	// Copy span attributes
	for _, kv := range ps.Attributes {
		attrs[kv.Key] = extractValue(kv.Value)
	}

	status := StatusUnset
	if ps.Status != nil {
		switch ps.Status.Code {
		case tracepb.Status_STATUS_CODE_OK:
			status = StatusOK
		case tracepb.Status_STATUS_CODE_ERROR:
			status = StatusError
		}
	}

	return &Span{
		SpanID:   hex.EncodeToString(ps.SpanId),
		TraceID:  hex.EncodeToString(ps.TraceId),
		ParentID: hex.EncodeToString(ps.ParentSpanId),
		Name:     ps.Name,
		Start:    time.Unix(0, int64(ps.StartTimeUnixNano)), // #nosec G115 -- OTEL nanos won't overflow int64
		End:      time.Unix(0, int64(ps.EndTimeUnixNano)),   // #nosec G115 -- OTEL nanos won't overflow int64
		Status:   status,
		Attrs:    attrs,
	}
}

// handleLogs processes incoming OTLP/HTTP POST /v1/logs requests.
// Claude Code exports events (user_prompt, tool_result, api_request) via
// the OTEL logs protocol. We convert these into our Span model so the
// trace viewer can display them.
func (r *Receiver) handleLogs(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.logsCount++
	r.mu.Unlock()
	if req.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	defer func() { _ = req.Body.Close() }()
	body, err := io.ReadAll(req.Body)
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}

	var logsReq collectorlogspb.ExportLogsServiceRequest
	if err := proto.Unmarshal(body, &logsReq); err != nil {
		http.Error(w, "invalid protobuf", http.StatusBadRequest)
		return
	}

	for _, resourceLogs := range logsReq.ResourceLogs {
		var protoAttrs []*commonpb.KeyValue
		if resourceLogs.Resource != nil {
			protoAttrs = resourceLogs.Resource.Attributes
		}
		resourceAttrs := extractResourceAttrs(protoAttrs, req)

		for _, scopeLogs := range resourceLogs.ScopeLogs {
			for _, logRecord := range scopeLogs.LogRecords {
				span := logRecordToSpan(logRecord, resourceAttrs)
				if span != nil {
					r.noteLedger(logRecord, span)
					r.enrichSubagent(span)
					r.store.Add(span)
				}
			}
		}
	}

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("{}"))
}

// logRecordToSpan converts a Claude Code OTEL log event into a Span.
// Claude events have attributes like session.id, event.name, tool_name, etc.
func logRecordToSpan(lr *logspb.LogRecord, resourceAttrs map[string]any) *Span {
	attrs := make(map[string]any)
	for k, v := range resourceAttrs {
		attrs[k] = v
	}
	for _, kv := range lr.Attributes {
		attrs[kv.Key] = extractValue(kv.Value)
	}

	// Extract event name from multiple sources:
	// 1. LogRecord.EventName field (OTLP spec field 12)
	// 2. "event.name" attribute (Claude Code convention)
	// 3. Body string value as fallback
	eventName := lr.EventName
	if eventName == "" {
		eventName, _ = attrs["event.name"].(string)
	}
	if eventName == "" && lr.Body != nil {
		if sv, ok := lr.Body.Value.(*commonpb.AnyValue_StringValue); ok {
			eventName = sv.StringValue
		}
	}
	if eventName == "" {
		// Accept any log record even without event name -- store raw attributes
		eventName = "unknown_event"
	}

	// Use session.id as the conversation ID for store indexing
	sessionID, _ := attrs["session.id"].(string)
	if sessionID != "" {
		attrs["gen_ai.conversation.id"] = sessionID
	}

	ts := time.Unix(0, int64(lr.TimeUnixNano)) // #nosec G115 -- OTEL nanos won't overflow int64

	// Map Claude events to our span model
	span := &Span{
		SpanID:  fmt.Sprintf("log-%d", lr.TimeUnixNano),
		TraceID: sessionID,
		Name:    eventName,
		Start:   ts,
		End:     ts,
		Status:  StatusOK,
		Attrs:   attrs,
	}

	// Normalize event name: strip "claude_code." prefix for matching
	shortName := eventName
	if idx := strings.LastIndex(eventName, "."); idx >= 0 {
		shortName = eventName[idx+1:]
	}

	// Enrich based on event type
	switch shortName {
	case "user_prompt":
		span.ParentID = ""
		attrs["gen_ai.operation.name"] = "invoke_agent"
		if prompt, ok := attrs["prompt"].(string); ok {
			attrs["gen_ai.input.messages"] = prompt
		}

	case "api_request":
		attrs["gen_ai.operation.name"] = "chat"
		if model, ok := attrs["model"].(string); ok {
			attrs["gen_ai.request.model"] = model
		}
		if tokens, ok := attrs["input_tokens"]; ok {
			attrs["gen_ai.usage.input_tokens"] = tokens
		}
		if tokens, ok := attrs["output_tokens"]; ok {
			attrs["gen_ai.usage.output_tokens"] = tokens
		}
		if cost, ok := attrs["cost_usd"]; ok {
			attrs["gen_ai.usage.cost"] = cost
		}

	case "tool_result":
		attrs["gen_ai.operation.name"] = "execute_tool"
		if toolName, ok := attrs["tool_name"].(string); ok {
			attrs["gen_ai.tool.name"] = toolName
		}
		if success, ok := attrs["success"].(string); ok && success == "false" {
			span.Status = StatusError
		}

	case "api_error":
		span.Status = StatusError

	case "tool_decision":
		attrs["gen_ai.operation.name"] = "tool_decision"
	}

	return span
}

// handleMetrics accepts but ignores metrics -- we don't process them but
// need to return 200 so the exporter doesn't error.
func (r *Receiver) handleMetrics(w http.ResponseWriter, req *http.Request) {
	if req.Method == http.MethodPost {
		_, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("{}"))
}

// handleFallback tries to parse the body as traces or logs.
// Some agents may send to "/" instead of signal-specific paths.
// We detect the actual type by checking for non-empty inner records,
// since protobuf can cross-deserialize between trace and log request
// types (same field numbers) but only the correct type has inner data.
func (r *Receiver) handleFallback(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.otherCount++
	r.mu.Unlock()
	if req.Method != http.MethodPost {
		w.WriteHeader(http.StatusOK)
		return
	}

	defer func() { _ = req.Body.Close() }()
	body, err := io.ReadAll(req.Body)
	if err != nil {
		w.WriteHeader(http.StatusOK)
		return
	}

	// Try as traces -- check for actual spans (not just non-empty containers)
	var traceReq collectorpb.ExportTraceServiceRequest
	if err := proto.Unmarshal(body, &traceReq); err == nil && hasValidSpans(&traceReq) {
		for _, rs := range traceReq.ResourceSpans {
			var protoAttrs []*commonpb.KeyValue
			if rs.Resource != nil {
				protoAttrs = rs.Resource.Attributes
			}
			resourceAttrs := extractResourceAttrs(protoAttrs, req)
			for _, ss := range rs.ScopeSpans {
				for _, ps := range ss.Spans {
					span := protoSpanToSpan(ps, resourceAttrs)
					r.enrichSubagent(span)
					r.store.Add(span)
				}
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{}"))
		return
	}

	// Try as logs -- check for actual log records
	var logsReq collectorlogspb.ExportLogsServiceRequest
	if err := proto.Unmarshal(body, &logsReq); err == nil && hasValidLogRecords(&logsReq) {
		for _, rl := range logsReq.ResourceLogs {
			var protoAttrs []*commonpb.KeyValue
			if rl.Resource != nil {
				protoAttrs = rl.Resource.Attributes
			}
			resourceAttrs := extractResourceAttrs(protoAttrs, req)
			for _, sl := range rl.ScopeLogs {
				for _, lr := range sl.LogRecords {
					span := logRecordToSpan(lr, resourceAttrs)
					if span != nil {
						r.noteLedger(lr, span)
						r.enrichSubagent(span)
						r.store.Add(span)
					}
				}
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{}"))
		return
	}

	// Unknown format -- accept silently
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("{}"))
}

// hasValidSpans checks if a trace request has actual spans (not cross-deserialized
// log records). A valid span must have a non-empty TraceId.
func hasValidSpans(req *collectorpb.ExportTraceServiceRequest) bool {
	for _, rs := range req.ResourceSpans {
		for _, ss := range rs.ScopeSpans {
			for _, s := range ss.Spans {
				if len(s.TraceId) > 0 {
					return true
				}
			}
		}
	}
	return false
}

// hasValidLogRecords checks if a logs request has actual log records (not
// cross-deserialized spans). A valid log record must have a non-zero timestamp.
func hasValidLogRecords(req *collectorlogspb.ExportLogsServiceRequest) bool {
	for _, rl := range req.ResourceLogs {
		for _, sl := range rl.ScopeLogs {
			for _, lr := range sl.LogRecords {
				if lr.TimeUnixNano > 0 {
					return true
				}
			}
		}
	}
	return false
}

// enrichSubagent extracts subagent identity from span attributes using
// per-service attribute key mappings.
func (r *Receiver) enrichSubagent(span *Span) {
	if r.keysByService == nil {
		return
	}
	serviceName, _ := span.Attrs["service.name"].(string)
	keys, ok := r.keysByService[serviceName]
	if !ok || keys.Empty() {
		return
	}
	span.Subagent = keys.Extract(span.Attrs)
}

// hookPayload is the JSON body for POST /v1/hooks.
type hookPayload struct {
	SessionID string `json:"session_id"`
	HookEvent string `json:"hook_event_name"`
	ToolName  string `json:"tool_name"`
	ToolUseID string `json:"tool_use_id"`
	AgentID   string `json:"agent_id"`
	AgentType string `json:"agent_type"`
}

// handleHooks accepts hook events from agents and stores them as spans.
func (r *Receiver) handleHooks(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	defer func() { _ = req.Body.Close() }()
	body, err := io.ReadAll(req.Body)
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}
	var h hookPayload
	if err := json.Unmarshal(body, &h); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	ts := time.Now()
	spanID := fmt.Sprintf("hook-%s", h.ToolUseID)
	if h.ToolUseID == "" {
		spanID = fmt.Sprintf("hook-%d", ts.UnixNano())
	}
	span := &Span{
		SpanID: spanID, TraceID: h.SessionID, Name: "tool_result",
		Start: ts, End: ts, Status: StatusOK,
		Attrs: map[string]any{
			"gen_ai.conversation.id": h.SessionID,
			"gen_ai.tool.name":       h.ToolName,
			"tool_use_id":            h.ToolUseID,
			"source":                 "hook",
		},
		Subagent: subagent.Info{ID: h.AgentID, Type: h.AgentType},
	}
	r.store.Add(span)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("{}"))
}

// extractResourceAttrs builds the resource attribute map from a protobuf
// resource. When aimux.session_id is not in the resource (Claude Code's
// OTEL SDK ignores OTEL_RESOURCE_ATTRIBUTES), it falls back to:
//  1. ?aimux_session= query parameter (proxy-proof, survives egress proxy)
//  2. X-Aimux-Session-Id HTTP header (may be stripped by egress proxy)
func extractResourceAttrs(attrs []*commonpb.KeyValue, req *http.Request) map[string]any {
	m := make(map[string]any, len(attrs))
	for _, kv := range attrs {
		m[kv.Key] = extractValue(kv.Value)
	}
	if _, ok := m["aimux.session_id"]; !ok && req != nil {
		if sid := req.URL.Query().Get("aimux_session"); sid != "" {
			m["aimux.session_id"] = sid
		} else if sid := req.Header.Get("X-Aimux-Session-Id"); sid != "" {
			m["aimux.session_id"] = sid
		}
	}
	return m
}

// extractValue converts an OTLP AnyValue to a Go value.
func extractValue(v *commonpb.AnyValue) any {
	if v == nil {
		return nil
	}
	switch val := v.Value.(type) {
	case *commonpb.AnyValue_StringValue:
		return val.StringValue
	case *commonpb.AnyValue_IntValue:
		return val.IntValue
	case *commonpb.AnyValue_DoubleValue:
		return val.DoubleValue
	case *commonpb.AnyValue_BoolValue:
		return val.BoolValue
	default:
		return fmt.Sprintf("%v", v.Value)
	}
}

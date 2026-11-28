package controller

import (
	"context"
	"path/filepath"
	"time"

	"github.com/zanetworker/aimux/internal/debuglog"
	aimuxotel "github.com/zanetworker/aimux/internal/otel"
	"github.com/zanetworker/aimux/internal/sandboxsync"
	"github.com/zanetworker/aimux/internal/trace"
)

// OTELLookup is the minimal interface over *otel.SpanStore needed by the
// remote trace parser. Both the TUI and web frontends satisfy this via the
// shared SpanStore.
type OTELLookup interface {
	HasData() bool
	GetByConversation(id string) *aimuxotel.Span
	ConversationIDs() []string
}

// RemoteTraces reads the trace of a session that runs in a sandbox. The sandbox's own transcript comes first: it
// is read through the gateway (Sync), so it needs nothing sent from the sandbox and works the same for a gateway
// on this machine or on a cluster, and it is parsed as a local transcript is (Parse). Telemetry (Store) is what
// is left for a session whose transcript does not exist yet.
type RemoteTraces struct {
	Store OTELLookup
	Sync  *sandboxsync.Syncer
	Parse func(path string) ([]trace.Turn, error)
	// NoWait: take the copy of the transcript as it stands and never wait for the gateway; a look is started
	// behind the caller when one is due. For a view that parses on the thread it draws on.
	NoWait bool
}

// sandboxSyncEvery is the least time between two looks at one sandbox: each look is a round trip through the
// gateway, about a second.
const sandboxSyncEvery = 5 * time.Second

// NewSandboxSync is the copier of sandbox transcripts a front shares across its views, keeping them under the
// aimux folder dir (~/.aimux).
func NewSandboxSync(dir string) *sandboxsync.Syncer {
	return &sandboxsync.Syncer{Dir: filepath.Join(dir, "sandbox-transcripts"), Every: sandboxSyncEvery}
}

// Transcript is the local copy of the sandbox's transcript, brought up to date: the session named, or its newest
// when sessionID is not a session id. Empty when there is none or it cannot be read.
func (r RemoteTraces) Transcript(sessionID, sandbox string) string {
	if r.Sync == nil || sandbox == "" {
		return ""
	}
	if !UUIDValid(sessionID) {
		sessionID = "" // a placeholder name, or none: the newest is the one being looked at
	}
	if r.NoWait {
		return r.Sync.Cached(sandbox, sessionID).Path
	}
	got, err := r.Sync.Transcript(context.Background(), sandbox, sessionID)
	if err != nil {
		debuglog.Log("sandbox transcript: %v", err)
		return ""
	}
	return got.Path
}

// Turns is the session's trace.
func (r RemoteTraces) Turns(sessionID, sandbox string) []trace.Turn {
	if path := r.Transcript(sessionID, sandbox); path != "" && r.Parse != nil {
		if turns, err := r.Parse(path); err == nil && len(turns) > 0 {
			return turns
		}
	}
	if r.Sync == nil {
		if r.Store == nil && sandbox == "" {
			return nil
		}
		return RemoteTraceParser(r.Store, sessionID, sandbox)
	}
	// The transcript is read above, so nothing more is asked of the sandbox: what is left is the telemetry of
	// this session, for the moments before its transcript exists.
	if r.Store != nil && r.Store.HasData() && UUIDValid(sessionID) {
		if root := r.Store.GetByConversation(sessionID); root != nil {
			return aimuxotel.SpansToTurns(root)
		}
	}
	return nil
}

// RemoteTraceParser reads OTEL spans (or falls back to the sandbox session
// file) and returns trace turns for a remote agent session. This is the
// shared logic extracted from the TUI's parserForRemote; any frontend can
// call it directly.
func RemoteTraceParser(store OTELLookup, otelSessionID, sandboxName string) []trace.Turn {
	if store == nil || !store.HasData() {
		return aimuxotel.FetchSessionTurns(sandboxName, otelSessionID)
	}

	enrich := func(turns []trace.Turn) []trace.Turn {
		if len(turns) > 0 && sandboxName != "" {
			replies := aimuxotel.FetchSessionReplies(sandboxName, otelSessionID)
			aimuxotel.EnrichTurnsWithReplies(turns, replies)
		}
		return turns
	}

	if otelSessionID != "" {
		if root := store.GetByConversation(otelSessionID); root != nil {
			turns := aimuxotel.SpansToTurns(root)
			if len(turns) > 0 {
				return enrich(turns)
			}
		}
	}

	return aimuxotel.FetchSessionTurns(sandboxName, otelSessionID)
}

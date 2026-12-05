package mcpproxy

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Every idle session the sweeper ends used to log an INFO line, one per
// session per server endpoint: 479k lines (51 MB) in four weeks of the
// daemon's stderr, which nothing rotates.
func TestEndpoint_SweptSessionLogsNothing(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	e := newEndpoints(100 * time.Millisecond)
	// The sweeper logs, then ends the session; ending it runs the unregister hook.
	swept := make(chan struct{}, 1)
	hooks := &server.Hooks{}
	hooks.AddOnUnregisterSession(func(context.Context, server.ClientSession) {
		select {
		case swept <- struct{}{}:
		default:
		}
	})
	e.add("weather", server.NewMCPServer("weather", "1", server.WithHooks(hooks)))
	t.Cleanup(func() { e.remove("weather") })
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + mcp.LATEST_LEGACY_PROTOCOL_VERSION + `","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec := httptest.NewRecorder()
	e.get("weather").http.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Mcp-Session-Id") == "" {
		t.Fatalf("initialize: %d session %q", rec.Code, rec.Header().Get("Mcp-Session-Id"))
	}

	select {
	case <-swept:
	case <-time.After(5 * time.Second): // the sweeper ticks every second at the least
		t.Fatal("the session was not swept")
	}
	if strings.Contains(buf.String(), "Sweeping") {
		t.Fatalf("the session sweep was logged:\n%s", buf.String())
	}
}

func TestTransportLogger_KeepsWarningsDropsInfo(t *testing.T) {
	var buf bytes.Buffer
	l := transportLogger(&buf)
	l.Info("Sweeping expired session")
	if buf.Len() != 0 {
		t.Fatalf("info was written: %q", buf.String())
	}
	l.Warn("w")
	l.Error("Failed to write response")
	if got := buf.String(); !strings.Contains(got, "level=WARN") || !strings.Contains(got, "Failed to write response") {
		t.Fatalf("warnings and errors must be kept, got %q", got)
	}
}

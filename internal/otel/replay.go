package otel

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// One receiver is shared. The collector is the one process that listens for telemetry; it keeps the requests it
// received, up to a size, and hands them to readers on the same machine. A reader (the TUI, the dashboard) runs
// each through its own Receiver without listening, so its store holds what it would have held had it received
// the events itself, and nothing a reader does with a store has to know where the events came from.

const (
	replayPath = "/v1/replay"
	// maxReplayBody is the largest request kept for readers; a larger one is received and not kept.
	maxReplayBody = 16 << 20
	// replayPageBytes bounds one answer to a reader; it asks again for the rest.
	replayPageBytes = 8 << 20
)

// keptRequest is one request as it arrived: enough to run it through a receiver again.
type keptRequest struct {
	Seq    uint64      `json:"seq"`
	Path   string      `json:"path"`
	Query  string      `json:"query,omitempty"`
	Header http.Header `json:"header,omitempty"`
	Body   []byte      `json:"body"`
}

// replayPage is one answer to a reader: the requests after the number it gave, the number to give next, and the
// epoch, which changes when the collector starts again and its numbering with it.
type replayPage struct {
	Epoch    string        `json:"epoch"`
	Next     uint64        `json:"next"`
	Requests []keptRequest `json:"requests"`
}

// replayLog is the requests kept for readers, oldest first, within a size.
type replayLog struct {
	mu       sync.Mutex
	token    string // what a reader must present: the content of a file only the owner can read
	epoch    string
	maxBytes int
	bytes    int
	seq      uint64
	kept     []keptRequest
}

// ReplayTokenHeader carries a reader's token.
const ReplayTokenHeader = "X-Aimux-Replay-Token" // #nosec G101 -- a header's name, not a credential

// KeepForReplay makes the receiver keep the requests it receives, up to maxBytes, for readers (Mirror). What it
// keeps may hold prompts, so a reader must present a token: a new random one is written to tokenPath, readable
// by the owner alone, and only a process that can read that file can read the replay. The collector calls it; a
// reader's own receiver does not. Call it before Start.
func (r *Receiver) KeepForReplay(maxBytes int, tokenPath string) error {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	token := hex.EncodeToString(raw)
	if err := os.MkdirAll(filepath.Dir(tokenPath), 0o700); err != nil {
		return err
	}
	// Written beside its place and renamed, so a reader never finds half a token.
	tmp := tokenPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(token), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, tokenPath); err != nil {
		return err
	}
	r.replay = &replayLog{token: token, epoch: strconv.FormatInt(time.Now().UnixNano(), 36), maxBytes: maxBytes}
	return nil
}

// keepable reports whether a request is telemetry a reader's store is built from.
func keepable(req *http.Request) bool {
	return req.Method == http.MethodPost && req.URL.Path != "/v1/metrics" && req.URL.Path != replayPath
}

// keep reads a request's body, remembers the request, and leaves the body readable for the handler.
func (l *replayLog) keep(req *http.Request) {
	rest := req.Body
	body, err := io.ReadAll(io.LimitReader(rest, maxReplayBody+1))
	if err != nil || len(body) > maxReplayBody {
		// Too large to keep, or cut off: the handler still gets all of it, what was read and what was not.
		req.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(body), rest), rest}
		return
	}
	_ = rest.Close()
	req.Body = io.NopCloser(bytes.NewReader(body))
	header := http.Header{}
	for name, values := range req.Header {
		switch name {
		case "Authorization", "Cookie", "Proxy-Authorization": // never a reader's to have
		default:
			header[name] = values
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	k := keptRequest{Seq: l.seq, Path: req.URL.Path, Query: req.URL.RawQuery, Header: header, Body: body}
	l.kept = append(l.kept, k)
	l.bytes += k.size()
	for len(l.kept) > 1 && l.bytes > l.maxBytes {
		l.bytes -= l.kept[0].size()
		l.kept = l.kept[1:]
	}
}

// size is what a kept request holds in memory: its body, and its path, query and headers.
func (k keptRequest) size() int {
	n := len(k.Body) + len(k.Path) + len(k.Query)
	for name, values := range k.Header {
		n += len(name)
		for _, v := range values {
			n += len(v)
		}
	}
	return n
}

func (l *replayLog) page(after uint64) replayPage {
	l.mu.Lock()
	defer l.mu.Unlock()
	page := replayPage{Epoch: l.epoch, Next: after, Requests: []keptRequest{}}
	size := 0
	for _, k := range l.kept {
		if k.Seq <= after {
			continue
		}
		if size > 0 && size+len(k.Body) > replayPageBytes {
			break
		}
		page.Requests, page.Next, size = append(page.Requests, k), k.Seq, size+len(k.Body)
	}
	return page
}

// ownerAsks reports whether a request presents the token only the collector's owner can read. A receiver that
// keeps nothing for readers has no token, and nobody is its owner.
func (r *Receiver) ownerAsks(req *http.Request) bool {
	return r.replay != nil && subtle.ConstantTimeCompare([]byte(req.Header.Get(ReplayTokenHeader)), []byte(r.replay.token)) == 1
}

// handleReplay serves GET /v1/replay?after=N. What was received may hold prompts, so it is handed only to a
// caller on this machine, whatever address the receiver listens on.
func (r *Receiver) handleReplay(w http.ResponseWriter, req *http.Request) {
	if r.replay == nil || req.Method != http.MethodGet {
		http.NotFound(w, req)
		return
	}
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		http.Error(w, "replay is for this machine only", http.StatusForbidden)
		return
	}
	if !r.ownerAsks(req) {
		http.Error(w, "replay is for the collector's owner: present its token", http.StatusForbidden)
		return
	}
	after, _ := strconv.ParseUint(req.URL.Query().Get("after"), 10, 64)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(r.replay.page(after))
}

// discard is a response nobody reads: a replayed request has no client.
type discard struct{ header http.Header }

func (d discard) Header() http.Header       { return d.header }
func (discard) Write(p []byte) (int, error) { return len(p), nil }
func (discard) WriteHeader(int)             {}

// replayInto runs one kept request through the receiver's handlers, as if it had arrived.
func (r *Receiver) replayInto(k keptRequest) {
	target := k.Path
	if k.Query != "" {
		target += "?" + k.Query
	}
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(k.Body))
	if err != nil {
		return
	}
	req.Header = k.Header.Clone()
	if req.Header == nil {
		req.Header = http.Header{}
	}
	req.RemoteAddr = "127.0.0.1:0"
	r.routes().ServeHTTP(discard{header: http.Header{}}, req)
}

// CollectorURL is where the collector listens on this machine.
func CollectorURL(port int) string { return fmt.Sprintf("http://127.0.0.1:%d", port) }

// Mirror fills a reader's receiver from the collector at URL, so the reader need not listen itself.
type Mirror struct {
	URL  string
	Into *Receiver
	// TokenPath is the file the collector wrote its replay token to (ReplayTokenPath). It is read at each poll: a
	// collector that started again has a new one.
	TokenPath string
	// Every is how often Run asks; zero is one second.
	Every time.Duration

	epoch string
	next  uint64
}

var mirrorClient = &http.Client{Timeout: 5 * time.Second}

// Available reports whether a collector that keeps its requests answers at URL. False for an older collector,
// for a TUI's own receiver, and for nothing at all: the reader then listens itself, as it did before.
func (m *Mirror) Available(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.URL+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := mirrorClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	var health ReceiverHealth
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&health) != nil || !health.Replay {
		return false
	}
	// It keeps its requests; whether this reader may have them is settled by asking for none.
	held := *m
	held.Into = nil
	_, err = held.fetch(ctx, ^uint64(0))
	return err == nil
}

// ReplayTokenPath is where the collector of the aimux folder dir (~/.aimux) writes its replay token.
func ReplayTokenPath(dir string) string { return filepath.Join(dir, "collector-replay.token") }

// fetch asks the collector for one page after a number.
func (m *Mirror) fetch(ctx context.Context, after uint64) (replayPage, error) {
	var page replayPage
	token, err := os.ReadFile(m.TokenPath) // #nosec G304 -- aimux's own token file, in the owner's aimux folder
	if err != nil {
		return page, fmt.Errorf("the collector's replay token cannot be read: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s%s?after=%d", m.URL, replayPath, after), nil)
	if err != nil {
		return page, err
	}
	req.Header.Set(ReplayTokenHeader, strings.TrimSpace(string(token)))
	resp, err := mirrorClient.Do(req)
	if err != nil {
		return page, err
	}
	err = json.NewDecoder(resp.Body).Decode(&page)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || err != nil || page.Epoch == "" {
		return page, fmt.Errorf("the collector at %s gave no replay (status %d)", m.URL, resp.StatusCode)
	}
	return page, nil
}

// Poll asks once for what the collector received since the last Poll and runs it through the reader's receiver.
// It returns how many requests that was. A collector that started again is read from its beginning.
func (m *Mirror) Poll(ctx context.Context) (int, error) {
	total := 0
	for {
		page, err := m.fetch(ctx, m.next)
		if err != nil {
			return total, err
		}
		if page.Epoch != m.epoch {
			restarted := m.epoch != ""
			m.epoch = page.Epoch
			if restarted && m.next != 0 {
				m.next = 0 // its numbering began again: ask from the start, and drop this answer to the old number
				continue
			}
		}
		for _, k := range page.Requests {
			m.Into.replayInto(k)
		}
		total += len(page.Requests)
		m.next = page.Next
		if len(page.Requests) == 0 {
			return total, nil
		}
	}
}

// Run polls until ctx ends. A poll that fails is tried again at the next tick: the collector may be restarting.
func (m *Mirror) Run(ctx context.Context) {
	every := m.Every
	if every <= 0 {
		every = time.Second
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		_, _ = m.Poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

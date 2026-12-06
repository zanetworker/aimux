package cmd

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/zanetworker/aimux/internal/modelproxy"
)

// --vertex is name=project/location, once per name, never a name a Messages upstream already has.
func TestParseVertexEngines(t *testing.T) {
	got, err := parseVertexEngines([]string{"corp=my-corp-ai-123/global", "eu-corp=my-corp-ai-123/eu"}, nil)
	if err != nil || len(got) != 2 || got[0] != (vertexEngine{"corp", "my-corp-ai-123", "global"}) || got[1].location != "eu" {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, bad := range [][]string{{"corp"}, {"corp=my-corp-ai-123"}, {"=p/global"}, {"corp=/global"}, {"corp=p/"},
		{"corp=my-corp-ai-123/global", "corp=other-project-1/us"}} {
		if _, err := parseVertexEngines(bad, nil); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
	if _, err := parseVertexEngines([]string{"enmaas=my-corp-ai-123/global"}, []messagesUpstream{{name: "enmaas"}}); err == nil {
		t.Error("a name a Messages upstream has was taken")
	}
}

// A starting proxy says where each Vertex engine's calls go, as it does for the others.
func TestServeEngineLines_Vertex(t *testing.T) {
	lines := strings.Join(serveEngineLines(true, nil, []vertexEngine{{"corp", "my-corp-ai-123", "global"}}), "\n")
	if !strings.Contains(lines, "corp") || !strings.Contains(lines, "Google Vertex AI, project my-corp-ai-123, global") || !strings.Contains(lines, "Google login") {
		t.Errorf("lines:\n%s", lines)
	}
}

// stuckSource is a Google token source whose Token does not return until release is closed.
type stuckSource struct{ release chan struct{} }

func (s stuckSource) Token() (*oauth2.Token, error) {
	<-s.release
	return &oauth2.Token{AccessToken: "late"}, nil
}

// fixedSource gives the same token every time and counts how often it is asked.
type fixedSource struct {
	token string
	asked *atomic.Int32
}

func (s fixedSource) Token() (*oauth2.Token, error) {
	s.asked.Add(1)
	return &oauth2.Token{AccessToken: s.token}, nil
}

// A Google login that stalls fails the request that waits on it, within the limit or the request's own end,
// whichever comes first, and says it was slow rather than missing. A lookup stuck past the limit is given up
// once, so the next request looks the login up afresh; while that one is stuck too, no third is started, so a
// login that never answers leaves at most two lookups behind however many requests come.
func TestGoogleLogin_AStalledLoginIsBounded(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var looked, asked atomic.Int32
	const fresh = false
	login := newGoogleLogin(func(context.Context) (oauth2.TokenSource, error) {
		looked.Add(1)
		if fresh {
			return fixedSource{token: "fresh", asked: &asked}, nil
		}
		return stuckSource{release: release}, nil
	}, 400*time.Millisecond)

	// A request whose own context ends first returns then, well before the limit.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := login.Token(ctx); err == nil || time.Since(start) > 300*time.Millisecond {
		t.Fatalf("a request that ends early: err %v after %s", err, time.Since(start))
	}
	// One that waits gives up at the limit, says the login was slow, and does not start a second lookup.
	_, err := login.Token(context.Background())
	if !errors.Is(err, modelproxy.ErrVertexLoginSlow) || looked.Load() != 1 {
		t.Fatalf("a stalled login: %v, looked up %d times", err, looked.Load())
	}
	// Past the limit one more lookup is started, and it is stuck too; however many requests follow, no third.
	time.Sleep(450 * time.Millisecond)
	for range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		_, _ = login.Token(ctx)
		cancel()
	}
	time.Sleep(450 * time.Millisecond)
	for range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		_, _ = login.Token(ctx)
		cancel()
	}
	if looked.Load() != 2 {
		t.Fatalf("a login that never answers was looked up %d times, want at most 2", looked.Load())
	}
}

// The login is looked up once and reused; Forget makes the next request look it up again, and a lookup that
// fails is tried again on the next request. What went wrong is never repeated, since it may name files and
// accounts.
func TestGoogleLogin_ForgetAndFailures(t *testing.T) {
	var looked, asked atomic.Int32
	fail := true
	login := newGoogleLogin(func(context.Context) (oauth2.TokenSource, error) {
		looked.Add(1)
		if fail {
			return nil, errors.New("open /Users/someone/.config/gcloud/application_default_credentials.json: no such file")
		}
		return fixedSource{token: "t1", asked: &asked}, nil
	}, time.Second)
	_, err := login.Token(context.Background())
	if err == nil || strings.Contains(err.Error(), "someone") || strings.Contains(err.Error(), "gcloud") {
		t.Fatalf("no login: %v", err)
	}
	fail = false
	for range 2 {
		if got, err := login.Token(context.Background()); err != nil || got != "t1" {
			t.Fatalf("%q, %v", got, err)
		}
	}
	if looked.Load() != 2 || asked.Load() != 2 {
		t.Fatalf("looked up %d times, asked %d times; want 2 and 2", looked.Load(), asked.Load())
	}
	// A refusal of an older token than the one held now forgets nothing.
	login.Forget("an-older-token")
	if _, err := login.Token(context.Background()); err != nil || looked.Load() != 2 {
		t.Fatalf("a late refusal of an older token: %v, looked up %d times", err, looked.Load())
	}
	login.Forget("t1")
	if _, err := login.Token(context.Background()); err != nil || looked.Load() != 3 {
		t.Fatalf("after the token in use was refused: %v, looked up %d times", err, looked.Load())
	}
}

// A request that comes after the login was forgotten never gets the old token from a lookup that was already
// running when it was forgotten.
func TestGoogleLogin_NoOldTokenAfterForget(t *testing.T) {
	gate := make(chan struct{})
	var n atomic.Int32
	login := newGoogleLogin(func(context.Context) (oauth2.TokenSource, error) {
		if n.Add(1) == 1 {
			return gatedSource{token: "old", gate: gate}, nil
		}
		return gatedSource{token: "new"}, nil
	}, 2*time.Second)
	first := make(chan string, 1)
	go func() { got, _ := login.Token(context.Background()); first <- got }()
	time.Sleep(50 * time.Millisecond) // the first lookup is running and held at the gate
	login.mu.Lock()
	login.last = "old" // as if "old" had been handed out and then refused
	login.mu.Unlock()
	login.Forget("old")
	got, err := login.Token(context.Background())
	close(gate)
	if err != nil || got != "new" {
		t.Fatalf("after Forget: %q, %v, want the new token", got, err)
	}
	<-first
}

// gatedSource gives its token once gate, when set, is closed.
type gatedSource struct {
	token string
	gate  chan struct{}
}

func (s gatedSource) Token() (*oauth2.Token, error) {
	if s.gate != nil {
		<-s.gate
	}
	return &oauth2.Token{AccessToken: s.token}, nil
}

// staleSource gives "ok" until stall is set, then does not return until release is closed.
type staleSource struct {
	stall   *atomic.Bool
	release chan struct{}
}

func (s staleSource) Token() (*oauth2.Token, error) {
	if s.stall.Load() {
		<-s.release
	}
	return &oauth2.Token{AccessToken: "ok"}, nil
}

// A refresh of a login that worked and then stalls is not tried again on the same source once given up: the
// next request looks the login up afresh.
func TestGoogleLogin_AStuckRefreshLooksTheLoginUpAgain(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var stall atomic.Bool
	var looked atomic.Int32
	login := newGoogleLogin(func(context.Context) (oauth2.TokenSource, error) {
		if looked.Add(1) == 1 {
			return staleSource{stall: &stall, release: release}, nil
		}
		return gatedSource{token: "relooked"}, nil
	}, 150*time.Millisecond)
	if got, err := login.Token(context.Background()); err != nil || got != "ok" {
		t.Fatalf("the first token: %q, %v", got, err)
	}
	stall.Store(true)
	if _, err := login.Token(context.Background()); !errors.Is(err, modelproxy.ErrVertexLoginSlow) {
		t.Fatalf("a stalled refresh: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if got, err := login.Token(context.Background()); err != nil || got != "relooked" || looked.Load() != 2 {
		t.Fatalf("after the stuck refresh was given up: %q, %v, looked up %d times", got, err, looked.Load())
	}
}

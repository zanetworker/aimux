package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/parts"
)

// vertexEngine is one --vertex: Claude on Google Vertex AI under a name, in a project and location.
type vertexEngine struct {
	name, project, location string
}

// parseVertexEngines reads the repeated --vertex flag, name=project/location. A name given twice, or one a
// Messages upstream already has, is an error; the project and location are checked by modelproxy.WithVertex.
func parseVertexEngines(pairs []string, upstreams []messagesUpstream) ([]vertexEngine, error) {
	var out []vertexEngine
	seen := map[string]bool{}
	for _, u := range upstreams {
		seen[u.name] = true
	}
	for _, pair := range pairs {
		name, where, ok := strings.Cut(pair, "=")
		project, location, slash := strings.Cut(where, "/")
		if !ok || !slash || name == "" || project == "" || location == "" {
			return nil, fmt.Errorf("--vertex %q: give it as name=project/location, for example corp=my-project/global", pair)
		}
		if seen[name] {
			return nil, fmt.Errorf("--vertex: the name %q is given twice", name)
		}
		seen[name] = true
		out = append(out, vertexEngine{name: name, project: project, location: location})
	}
	return out, nil
}

// googleCloudScope is what a Vertex call needs of the Mac's Google login.
const googleCloudScope = "https://www.googleapis.com/auth/cloud-platform"

// googleLoginLimit is the longest a request waits for the Mac's Google token, and the timeout of each call the
// login makes to Google.
const googleLoginLimit = 20 * time.Second

// googleLogin is the Mac's Google application-default login as the Vertex engines use it: looked up when a
// request first needs it, not at start, so a proxy starts without one and picks it up once the owner has run
// gcloud auth application-default login. Every request waiting on a lookup or refresh gives up at the limit or
// when the request ends. A lookup that cannot be stopped (a file read that blocks) is given up once it is past
// the limit or belongs to a login since forgotten, and a fresh one started; never more than maxLookups run at
// once, so a login that never answers leaves at most that many behind. What went wrong is never repeated: it may
// name files and accounts.
type googleLogin struct {
	find  func(context.Context) (oauth2.TokenSource, error)
	limit time.Duration

	mu      sync.Mutex
	source  oauth2.TokenSource
	last    string      // the token the source last gave; a refusal of another one forgets nothing
	gen     int         // bumped when the login is forgotten; a lookup of an older one is not joined or kept
	pending *tokenFetch // the newest lookup or refresh
	running int         // lookups still running, the given-up ones included
}

// maxLookups is how many lookups may run at once: the newest, and one given up while stuck.
const maxLookups = 2

// tokenFetch is one lookup or refresh; done is closed when token or err is set.
type tokenFetch struct {
	done    chan struct{}
	started time.Time
	gen     int
	token   string
	err     error
}

// newGoogleLogin is a login over find, which looks the login up; limit bounds each request's wait.
func newGoogleLogin(find func(context.Context) (oauth2.TokenSource, error), limit time.Duration) *googleLogin {
	return &googleLogin{find: find, limit: limit}
}

// macGoogleLogin is the login over the Mac's application-default credentials. Its token source refreshes for the
// proxy's whole life, so it is made with no request's context (one that ended with its request would fail every
// later refresh), but with an HTTP client whose calls to Google time out.
func macGoogleLogin() *googleLogin {
	return newGoogleLogin(func(context.Context) (oauth2.TokenSource, error) {
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Timeout: googleLoginLimit})
		creds, err := google.FindDefaultCredentials(ctx, googleCloudScope)
		if err != nil {
			return nil, err
		}
		return oauth2.ReuseTokenSource(nil, creds.TokenSource), nil
	}, googleLoginLimit)
}

// VertexLogin is the login as modelproxy takes it.
func (g *googleLogin) VertexLogin() modelproxy.VertexLogin {
	return modelproxy.VertexLogin{Token: g.Token, Forget: g.Forget}
}

// Token gives a token for one request, or an error when none came within the limit or before ctx ended; one
// that came too late wraps modelproxy.ErrVertexLoginSlow.
func (g *googleLogin) Token(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, g.limit)
	defer cancel()
	g.mu.Lock()
	f := g.pending
	stale := f != nil && (f.gen != g.gen || time.Since(f.started) > g.limit)
	if (f == nil || stale) && g.running < maxLookups {
		if stale && f.gen == g.gen {
			g.source = nil // stuck: the login is looked up afresh rather than refreshed again
		}
		f = &tokenFetch{done: make(chan struct{}), started: time.Now(), gen: g.gen}
		g.pending = f
		g.running++
		go g.fetch(f, g.source) // #nosec G118 -- the lookup is shared and outlives this request; the request's wait is bounded below
	}
	g.mu.Unlock()
	select {
	case <-f.done:
		return f.token, f.err
	case <-ctx.Done():
		return "", fmt.Errorf("waited for the Google login: %w", modelproxy.ErrVertexLoginSlow)
	}
}

// fetch looks the login up when there is no source, asks it for a token, and keeps the source when that worked
// and the login was not forgotten meanwhile.
func (g *googleLogin) fetch(f *tokenFetch, source oauth2.TokenSource) {
	defer close(f.done)
	if source == nil {
		found, err := g.find(context.Background())
		if err != nil || found == nil {
			f.err = errors.New("no Google application-default login")
			g.finish(f, nil)
			return
		}
		source = found
	}
	token, err := source.Token()
	if err != nil || token == nil || token.AccessToken == "" {
		f.err = errors.New("the Google login could not give a token")
		source = nil // looked up again next time: the owner may have logged in again meanwhile
	} else {
		f.token = token.AccessToken
	}
	g.finish(f, source)
}

func (g *googleLogin) finish(f *tokenFetch, source oauth2.TokenSource) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.running--
	if g.pending == f {
		g.pending = nil
	}
	if f.gen == g.gen {
		g.source, g.last = source, f.token
	}
}

// Forget drops the login when refused is the token it holds, so the next request looks it up again: Vertex
// refused the token, and the owner is told to log in again. A late refusal of an older token forgets nothing.
func (g *googleLogin) Forget(refused string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if refused == "" || refused != g.last {
		return
	}
	g.source, g.last = nil, ""
	g.gen++
}

// sameKindEngines is the engines the running proxy answers with, less a name it answers as another kind of
// engine than kind says the config file has (the file changed since the proxy started, so that name's calls
// would go where the file no longer says). kind gives "" for a name the file does not describe. A proxy that
// says no kinds is taken at its word.
func sameKindEngines(live modelproxy.Liveness, want func(name string) (kind, target string)) []string {
	if live.Engines == nil {
		return nil
	}
	typed := len(live.EngineTypes) == len(live.Engines)
	targeted := len(live.EngineTargets) == len(live.Engines)
	var out []string
	for i, name := range live.Engines {
		kind, target := want(name)
		switch {
		case !typed && kind == parts.TypeVertex:
			// A proxy that says no kinds is older than the Vertex engine: a name the file gives to one is not it.
		case !typed || kind == "":
			out = append(out, name)
		case kind != live.EngineTypes[i]:
		case target != "" && (!targeted || target != live.EngineTargets[i]):
			// The same kind, sent elsewhere: another project or location than the file says.
		default:
			out = append(out, name)
		}
	}
	return out
}

// engineWant is what the file says an engine of the inference proxy is: its kind, and for a Vertex engine its
// target as the proxy reports it.
func engineWant(proxy parts.PartSettings) func(name string) (string, string) {
	return func(name string) (string, string) {
		view := proxy.Engine(name)
		if view.Type == parts.TypeVertex {
			return view.Type, modelproxy.EngineTarget(view.Project, view.Location)
		}
		return view.Type, ""
	}
}

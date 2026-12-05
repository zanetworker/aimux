package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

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

// googleToken gives the Mac's Google application-default token, refreshed as it expires. The login is looked up
// when a request first needs it, not at start, so a proxy starts without one and picks it up once the owner has
// run gcloud auth application-default login. What went wrong is never repeated: it may name files and accounts.
func googleToken() func(context.Context) (string, error) {
	var mu sync.Mutex
	var source oauth2.TokenSource
	return func(context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if source == nil {
			// The source refreshes the token for the proxy's whole life, so it is made with no request's context:
			// one that ends with its request would make every later refresh fail.
			creds, err := google.FindDefaultCredentials(context.Background(), googleCloudScope)
			if err != nil {
				return "", errors.New("no Google application-default login")
			}
			source = oauth2.ReuseTokenSource(nil, creds.TokenSource)
		}
		token, err := source.Token()
		if err != nil || token.AccessToken == "" {
			source = nil // looked up again next time: the owner may have logged in again meanwhile
			return "", errors.New("the Google login could not give a token")
		}
		return token.AccessToken, nil
	}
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

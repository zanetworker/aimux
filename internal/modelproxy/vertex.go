package modelproxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// A Vertex engine answers a model named <name>:<model> with Claude on Google Vertex AI, in one project and
// location, paid for by the Mac's Google login. The proxy builds each request to Google itself: the model goes
// into the path, out of the body, the body gains anthropic_version, and the only credential sent is the Google
// token. The caller's login, cookies and the proxy key stay here. Like a named upstream it needs the proxy key,
// since it spends the owner's project. Design: docs/superpowers/specs/2026-12-01-vertex-engine.md.
type vertexTarget struct {
	project, location string
	login             VertexLogin

	mu      sync.Mutex
	refused map[string]bool // betas Vertex refused, by name: left out of every later request

	// served is, for the last few tokens, the models Vertex answered with each; order is those tokens, oldest
	// first.
	served map[string]map[string]bool
	order  []string
}

// vertexTokensKept is how many tokens' answers are remembered: a token lasts an hour, so this covers the ones
// still in use by streams that started before a refresh.
const vertexTokensKept = 4

// The kinds of engine the keyless answer names (Liveness.EngineTypes), as the config file names them.
const (
	EngineTypeCodex    = "codex-app-server"
	EngineTypeMessages = "messages"
	EngineTypeVertex   = "vertex"
)

// EngineTarget is how the keyless answer says where a Vertex engine sends: a short digest of its project and
// location, which a reader computes the same way from the config file.
func EngineTarget(project, location string) string {
	sum := sha256.Sum256([]byte("vertex\x00" + project + "\x00" + location))
	return hex.EncodeToString(sum[:8])
}

// vertexAnthropicVersion is the API version Vertex asks for in the body.
const vertexAnthropicVersion = "vertex-2023-10-16"

var (
	vertexProjectID = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	vertexLocation  = regexp.MustCompile(`^(global|us|eu|[a-z]+-[a-z]+[0-9]+)$`)
	// A model as one path segment: Vertex's publisher model id, with an optional dated version.
	vertexModel = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*(@[0-9]{8})?$`)
	// The names Vertex gives in a refusal of anthropic-beta values: Unexpected value(s) `a`, `b` for the ...
	refusedBetas = regexp.MustCompile("`([a-z0-9][a-z0-9.-]*)`")
)

var errNoGoogleLogin = "the proxy has no Google login for %s: run gcloud auth application-default login on this Mac"

// vertexOrigin is the Google host for location: global, a multi-region (us, eu) or a region.
func vertexOrigin(location string) string {
	switch location {
	case "global":
		return "https://aiplatform.googleapis.com"
	case "us", "eu":
		return "https://aiplatform." + location + ".rep.googleapis.com"
	}
	return "https://" + location + "-aiplatform.googleapis.com"
}

// VertexLogin is the Mac's Google login as a Vertex engine uses it. Token gives the access token for a request;
// it must return by the request's context, so a login that stalls fails that request alone, and an error that
// wraps ErrVertexLoginSlow says the login was slow rather than missing. Forget is called with a token Vertex
// refused, since the owner is then told to log in again: if that is the token the login holds, it is dropped and
// the next Token looks the login up again. Forget may be nil.
type VertexLogin struct {
	Token  func(context.Context) (string, error)
	Forget func(refused string)
}

// ErrVertexLoginSlow is a Google login that gave no token in time: the call is worth trying again, and the
// login is not to be replaced.
var ErrVertexLoginSlow = errors.New("the Google login gave no token in time")

// WithVertex adds a Vertex engine called name, for project and location. login gives the Mac's Google token
// when a request needs one; it is sent to Google and nowhere else, and written nowhere.
func WithVertex(name, project, location string, login VertexLogin) (HandlerOption, error) {
	if !vertexLocation.MatchString(location) {
		return nil, fmt.Errorf("vertex %s: the location is global, us, eu or a region such as us-east5", name)
	}
	return withVertexAt(name, project, location, vertexOrigin(location), login)
}

// withVertexAt is WithVertex with the Google origin given, for tests.
func withVertexAt(name, project, location, origin string, login VertexLogin) (HandlerOption, error) {
	if !upstreamName.MatchString(name) || name == engineCodex || name == engineAnthropic {
		return nil, fmt.Errorf("vertex engine name %q: use lower-case letters, digits and hyphens, starting with a letter, and not %s or %s", name, engineCodex, engineAnthropic)
	}
	if !vertexProjectID.MatchString(project) {
		return nil, fmt.Errorf("vertex %s: the project is a Google Cloud project id", name)
	}
	if !vertexLocation.MatchString(location) {
		return nil, fmt.Errorf("vertex %s: the location is global, us, eu or a region such as us-east5", name)
	}
	engine, err := newAnthropicEngine(origin, "")
	if err != nil {
		return nil, fmt.Errorf("vertex %s: %w", name, err)
	}
	engine.refusalNote = fmt.Sprintf("Vertex refused the Mac's Google login for %s (project %s); check gcloud auth application-default login and that the project may use Claude", name, project)
	return func(c *handlerConfig) {
		if c.upstreams == nil {
			c.upstreams = map[string]*namedUpstream{}
		}
		own := *engine
		c.upstreams[name] = &namedUpstream{name: name, engine: &own, vertex: &vertexTarget{project: project, location: location, login: login}}
	}, nil
}

// serveVertex answers a model call or a count for the Vertex engine u. The caller has carried the proxy key.
func serveVertex(w http.ResponseWriter, r *http.Request, path string, body []byte, model string, request messageRequest, u *namedUpstream, config *handlerConfig, message bool) {
	if !message {
		// A count is answered here, as the proxy answers one for Codex: never a call to Vertex.
		_ = writeJSON(w, http.StatusOK, map[string]int{"input_tokens": max(1, len(body)/4)})
		return
	}
	if !vertexModel.MatchString(model) {
		writeError(w, http.StatusBadRequest, "invalid_request_error", fmt.Sprintf("%s: the model is a Vertex publisher model id, such as claude-opus-5-5", u.name))
		return
	}
	token, err := u.vertex.login.Token(r.Context())
	switch {
	case errors.Is(err, ErrVertexLoginSlow):
		writeError(w, http.StatusGatewayTimeout, "api_error", u.name+": the Google login did not answer in time; try again")
		return
	case err != nil || token == "":
		// What went wrong may name files and accounts; the session is told what to run.
		writeError(w, http.StatusBadGateway, "api_error", fmt.Sprintf(errNoGoogleLogin, u.name))
		return
	}
	sent, ok := vertexBody(body)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "the request could not be sent to "+u.name)
		return
	}
	method := "rawPredict"
	if request.Stream {
		method = "streamRawPredict"
	}
	target := "/v1/projects/" + u.vertex.project + "/locations/" + u.vertex.location + "/publishers/anthropic/models/" + model + ":" + method

	attempt := func(w http.ResponseWriter, first bool) (forwardResult, *holdRefusal) {
		h := &holdRefusal{w: w, first: first}
		out := r.Clone(r.Context())
		out.URL.RawQuery = ""
		out.Header = http.Header{}
		// No Accept-Encoding: the forwarder then asks for an uncompressed answer, which it can read for the token
		// check and the refusal it retries.
		for _, header := range []string{"Accept", "Content-Type", "User-Agent"} {
			if values := r.Header.Values(header); len(values) > 0 {
				out.Header[header] = values
			}
		}
		if betas := u.vertex.betas(r.Header.Values("Anthropic-Beta")); betas != "" {
			out.Header.Set("Anthropic-Beta", betas)
			h.sentBetas = betas
		}
		out.Header.Set("Authorization", "Bearer "+token)
		return serveForwardedMessage(h, r, out, target, sent, request, u.name, u.engine, config, true), h
	}
	result, held := attempt(w, true)
	// Matched against what this attempt sent, not what the client asked for: a beta already left out is no
	// reason to send the same request again.
	if held.status == http.StatusBadRequest && u.vertex.learn(held.body.Bytes(), []string{held.sentBetas}) {
		// A beta Vertex does not take: sent again once without it, and left out from now on.
		result, held = attempt(w, false)
	}
	switch {
	case result.KeyRefused:
		// Vertex refused the token. A 403 on a token it has answered another call with is about this model; any
		// other refusal may be the login's, which is then dropped so the next call uses a new one.
		modelOnly := result.UpstreamStatus == http.StatusForbidden && u.vertex.modelRefused(token, model)
		if !modelOnly && u.vertex.login.Forget != nil {
			u.vertex.login.Forget(token)
		}
		writeError(w, http.StatusBadGateway, "api_error", u.vertex.refusal(u.name, model, result.UpstreamStatus, modelOnly))
	case held.held:
		held.release()
	}
	if result.Outcome == forwardOK {
		u.vertex.serve(token, model)
	}
}

// modelRefused says whether a 403 for model on token is the model's: Vertex answered another model with that
// token and never this one. A token that served this very model before has lost access, which is the login's or
// the project's; a token nothing was answered with says nothing.
func (v *vertexTarget) modelRefused(token, model string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	models := v.served[token]
	return token != "" && len(models) > 0 && !models[model]
}

// serve records that Vertex answered model with token. Each token keeps its own record, so a stream on an older
// token that ends late adds to that token's and leaves a newer one's alone; only the last few are kept.
func (v *vertexTarget) serve(token, model string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.served == nil {
		v.served = map[string]map[string]bool{}
	}
	if v.served[token] == nil {
		v.served[token] = map[string]bool{}
		v.order = append(v.order, token)
		for len(v.order) > vertexTokensKept {
			delete(v.served, v.order[0])
			v.order = v.order[1:]
		}
	}
	v.served[token][model] = true
}

// refusal is what a session is told when Vertex refused its call with status: about the model when another
// call was answered with the same login, about the login when the refusal was a 401, and both otherwise.
func (v *vertexTarget) refusal(name, model string, status int, modelOnly bool) string {
	switch {
	case modelOnly:
		return fmt.Sprintf("Vertex will not serve %s in project %s, though it answers other models with the same Google login: enable the model for the project in Vertex AI Model Garden and accept its terms, or choose another model", model, v.project)
	case status == http.StatusUnauthorized:
		return fmt.Sprintf("Vertex did not accept the Mac's Google login for %s (project %s): run gcloud auth application-default login", name, v.project)
	}
	return fmt.Sprintf("Vertex refused %s in project %s: the model may not be enabled for the project in Vertex AI Model Garden, or the Mac's Google login may not call Vertex there; check Model Garden, and gcloud auth application-default login", model, v.project)
}

// vertexBody is body as Vertex takes it: the model out (it is in the path) and anthropic_version in. Every
// other field is kept as it came, thinking blocks and their signatures included.
func vertexBody(body []byte) ([]byte, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return nil, false
	}
	delete(fields, "model")
	fields["anthropic_version"] = json.RawMessage(`"` + vertexAnthropicVersion + `"`)
	out, err := json.Marshal(fields)
	return out, err == nil
}

// betas is the request's anthropic-beta values less the ones Vertex refused, in their order, as one header.
func (v *vertexTarget) betas(values []string) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	var kept []string
	for _, value := range values {
		for _, beta := range strings.Split(value, ",") {
			if beta = strings.TrimSpace(beta); beta != "" && !v.refused[beta] {
				kept = append(kept, beta)
			}
		}
	}
	return strings.Join(kept, ",")
}

// learn reads a refusal: when Vertex refused anthropic-beta values the request sent, it remembers them and
// reports true. Only names the request sent are taken from the text, so an answer cannot add another.
func (v *vertexTarget) learn(refusal []byte, sent []string) bool {
	refused := refusedSent(refusal, sent)
	v.mu.Lock()
	defer v.mu.Unlock()
	// Retry whenever this request sent a beta the refusal names, learned now or by a request in flight beside it:
	// the retry leaves out every refused beta, so it is sent again at most once.
	for _, beta := range refused {
		if v.refused == nil {
			v.refused = map[string]bool{}
		}
		v.refused[beta] = true
	}
	return len(refused) > 0
}

// refusedSent is the values a beta refusal names that the request sent; none when the answer is not Vertex's
// refusal of anthropic-beta values. It changes nothing, so the record of an attempt can ask it too.
func refusedSent(refusal []byte, sent []string) []string {
	text, ok := betaRefusal(refusal)
	if !ok {
		return nil
	}
	var asked []string
	for _, value := range sent {
		for _, beta := range strings.Split(value, ",") {
			asked = append(asked, strings.TrimSpace(beta))
		}
	}
	var out []string
	for _, m := range refusedBetas.FindAllStringSubmatch(text, -1) {
		if slices.Contains(asked, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

// betaRefusal is the list of values in Vertex's refusal of anthropic-beta values: an invalid_request_error
// whose message is "Unexpected value(s) `a`, `b` for the `anthropic-beta` header...", read from the error itself
// and cut before "for the", so a value named anywhere else in the answer is not taken for a refused one.
func betaRefusal(refusal []byte) (string, bool) {
	kind, _, message := readUpstreamError(refusal)
	values, found := strings.CutPrefix(message, "Unexpected value(s) ")
	if kind != "invalid_request_error" || !found {
		return "", false
	}
	values, _, found = strings.Cut(values, " for the `anthropic-beta` header")
	return values, found
}

// Refused is the betas this engine leaves out, sorted.
func (v *vertexTarget) Refused() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]string, 0, len(v.refused))
	for beta := range v.refused {
		out = append(out, beta)
	}
	slices.Sort(out)
	return out
}

// holdRefusal passes an answer on as it comes, except a 400, which it holds so the engine can read it and try
// again, and a 502, which may be the proxy's word for a refused login that the engine words for itself; release
// then writes it as it came.
type holdRefusal struct {
	sentBetas string // the anthropic-beta header this attempt sent
	first     bool   // the first attempt, the only one sent again

	w      http.ResponseWriter
	header http.Header
	status int
	held   bool
	body   bytes.Buffer
}

// sentAgain reports that this attempt was refused for a beta it sent and will be sent again without it: the
// first attempt, under the rule learn applies, asked before learn runs so the attempt's record can say so. A
// second attempt is never sent again, so its refusal is the request's.
func (h *holdRefusal) sentAgain() bool {
	return h.first && h.status == http.StatusBadRequest && len(refusedSent(h.body.Bytes(), []string{h.sentBetas})) > 0
}

func (h *holdRefusal) Header() http.Header {
	if h.header == nil {
		h.header = http.Header{}
	}
	return h.header
}

func (h *holdRefusal) WriteHeader(status int) {
	if h.status != 0 {
		return
	}
	h.status = status
	if status == http.StatusBadRequest || status == http.StatusBadGateway {
		h.held = true
		return
	}
	for name, values := range h.Header() {
		h.w.Header()[name] = values
	}
	h.w.WriteHeader(status)
}

func (h *holdRefusal) Write(p []byte) (int, error) {
	if h.status == 0 {
		h.WriteHeader(http.StatusOK)
	}
	if h.held {
		return h.body.Write(p)
	}
	return h.w.Write(p)
}

// Unwrap lets the forwarder reach the connection, to break it when a stream ends early.
func (h *holdRefusal) Unwrap() http.ResponseWriter { return h.w }

// Flush passes a flush on, for a stream; a held answer is not flushed.
func (h *holdRefusal) Flush() {
	if !h.held {
		_ = http.NewResponseController(h.w).Flush()
	}
}

func (h *holdRefusal) release() {
	for name, values := range h.Header() {
		h.w.Header()[name] = values
	}
	h.w.WriteHeader(h.status)
	_, _ = h.w.Write(h.body.Bytes())
}

// The states of a Vertex engine's login, as health reports them.
const (
	VertexLoginOK     = "ok"
	VertexLoginFailed = "failed"
	VertexLoginSlow   = "slow" // no token in the time health waits, which a refresh can take
)

// VertexHealth is what the keyed health answer says of one Vertex engine: where it sends, and whether the
// proxy's own Google login gives it a token now. It never holds the token.
type VertexHealth struct {
	Engine   string `json:"engine"`
	Project  string `json:"project"`
	Location string `json:"location"`
	Login    string `json:"login"`
	Error    string `json:"error,omitempty"`
}

// vertexHealthWait bounds how long a health answer waits on the logins, all of them together: a doctor run must
// not hang on Google.
const vertexHealthWait = 3 * time.Second

// vertexHealth asks each Vertex engine's login for a token, as a call would, and makes no model call. A token
// held and still good is answered from memory; one that expired is refreshed, which is the check.
func vertexHealth(ctx context.Context, upstreams map[string]*namedUpstream) []VertexHealth {
	var out []VertexHealth
	wait, cancel := context.WithTimeout(ctx, vertexHealthWait)
	defer cancel()
	for name, upstream := range upstreams {
		if upstream.vertex == nil {
			continue
		}
		row := VertexHealth{Engine: name, Project: upstream.vertex.project, Location: upstream.vertex.location, Login: VertexLoginOK}
		if _, err := upstream.vertex.login.Token(wait); err != nil {
			row.Login, row.Error = VertexLoginFailed, err.Error()
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrVertexLoginSlow) {
				row.Login = VertexLoginSlow
			}
			if len(row.Error) > 300 { // a reason, not a document
				row.Error = strings.ToValidUTF8(row.Error[:300], "")
			}
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b VertexHealth) int { return strings.Compare(a.Engine, b.Engine) })
	return out
}

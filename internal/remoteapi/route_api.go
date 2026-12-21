package remoteapi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/autoroute"
	"github.com/zanetworker/aimux/internal/decide"
)

// routeRequest is POST /v1/route: the question and the three facts the
// client knows about the page. Nothing else may be sent.
type routeRequest struct {
	Text  string `json:"text"`
	Facts struct {
		SitePrivate  bool `json:"sitePrivate"`
		PageReadable bool `json:"pageReadable"`
		UsePage      bool `json:"usePage"`
	} `json:"facts"`
}

// RouteResult answers POST /v1/route (autoroute.Result). Mode and Profile
// are "" when no mode is in the client's scope, for source
// override_blocked, and for reason steering. Reason says why the answer is
// undecided (override_blocked's sentence, steering, or the decider's
// reason such as no_key). DecisionID is set when the model was asked, for
// `routed` on the session that follows.
type RouteResult struct {
	Mode          string             `json:"mode"`
	Profile       string             `json:"profile"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
	Decided       bool               `json:"decided"`
	Source        string             `json:"source"`
	Reason        string             `json:"reason,omitempty"`
	Text          string             `json:"text"`
	DecisionID    string             `json:"decisionId,omitempty"`
	// Run: answer in Mode now without asking the person (autoroute
	// Result.RunNow): a decided route, or an undecided one whose suggestion
	// is Page. A client that does not know run asks when undecided.
	Run bool `json:"run"`
}

// routesPerMinute caps each client's POST /v1/route calls that ask the
// model (overrides are free). Every paired device of a client shares the
// client's one budget.
const routesPerMinute = 60

var errRouteLimit = errors.New("this client is routing too many questions; try again shortly")

// route picks the mode for a question (autoroute.Route) among the modes
// whose profile the client may use and the Mac can run. It never fails for
// want of a decider: the answer is then undecided, for the client to ask
// the person. The audit line gets the question's SHA-256, never its text.
func (a *API) route(w http.ResponseWriter, r *http.Request) {
	var req routeRequest
	if err := decodeStrict(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Errorf("body must be JSON with text and facts, at most 64 KiB: %w", err))
		return
	}
	_, rest, override := autoroute.ParseOverride(req.Text)
	if strings.TrimSpace(req.Text) == "" || override && rest == "" {
		writeError(w, http.StatusBadRequest, "bad_request", errors.New("text is empty")) // nothing to ask, with or without an override
		return
	}
	client := a.clientOf(r)
	// An override never reaches the model, so it costs nothing and is not counted.
	if !override {
		if wait, ok := a.routeCalls.admit(client, a.now(), routesPerMinute); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			writeError(w, http.StatusTooManyRequests, "client_limit", errRouteLimit)
			return
		}
	}
	facts := autoroute.Facts{SitePrivate: req.Facts.SitePrivate, PageReadable: req.Facts.PageReadable, UsePage: req.Facts.UsePage}
	res := autoroute.Route(r.Context(), a.ModeRouter, req.Text, facts, a.routeProfiles(client))
	sum := sha256.Sum256([]byte(req.Text))
	noteRoute(w, r, routeAudit{questionSHA: hex.EncodeToString(sum[:]), decisionID: res.DecisionID, source: res.Source})
	if !res.Decided {
		// The serve log (host.log for the serve Wingman starts) says why
		// Auto asked the person and where the time went; never the question.
		a.logf("route: undecided reason=%s source=%s key_ms=%d request_ms=%d total_ms=%d backend=%s decision=%s",
			orDash(res.Reason), res.Source, res.KeyMs, res.CallMs, res.Ms, orDash(res.Backend), orDash(res.DecisionID))
	}
	probs := res.Probabilities
	if probs == nil {
		probs = map[string]float64{}
	}
	writeJSON(w, http.StatusOK, RouteResult{Mode: res.Mode, Profile: res.Profile, Confidence: res.Confidence, Probabilities: probs,
		Decided: res.Decided, Source: res.Source, Reason: res.Reason, Text: res.Text, DecisionID: res.DecisionID, Run: res.RunNow(facts)})
}

// orDash is s, or "-" when empty, so a log field is never blank.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// routeProfiles are the profiles client may ask for that the Mac can run,
// sorted; none when the catalog cannot be read.
func (a *API) routeProfiles(client string) []string {
	if a.Profiles == nil {
		return nil
	}
	all, err := a.Profiles()
	if err != nil {
		a.logf("route: profiles: %v", err)
		return nil
	}
	var out []string
	for _, m := range all {
		if m.Available && a.profileAllowed(client, m) {
			out = append(out, m.Name)
		}
	}
	sort.Strings(out)
	return out
}

// routedRequest is `routed` on POST /v1/sessions: the /v1/route answer the
// client acted on. Only DecisionID is used: the session's own profile says
// which mode it finally ran in.
type routedRequest struct {
	DecisionID string `json:"decisionId"`
	Mode       string `json:"mode"`
	Source     string `json:"source"`
	// How says how the client reached the session's mode: decided (Auto's
	// confident pick), unsure (Auto's Page suggestion run without asking)
	// or pick (the person chose, in the picker or with Change). Recorded on
	// the feedback line; any other value is left out (a typed @mode has no
	// decision id, so it never reaches the log).
	How string `json:"how,omitempty"`
}

// routedHows are the values of routed.how the decision log records.
var routedHows = map[string]bool{"decided": true, "unsure": true, "pick": true}

// routedModes are the modes a route answer can suggest.
var routedModes = map[string]bool{"page": true, "web": true, "workspace": true, "both": true}

// routeFeedback records which mode a routed session finally ran in
// (decide.Log.Feedback), so the decision log says whether the pick was
// kept. An id the log does not hold (an override, a decision from before a
// restart's log rotation, a made-up id) is ignored.
func (a *API) routeFeedback(client, profileName string, routed *routedRequest) {
	if routed == nil || routed.DecisionID == "" || a.ModeRouter == nil || a.ModeRouter.Log == nil {
		return
	}
	extra := map[string]any{"client": client}
	if routedHows[routed.How] {
		extra["how"] = routed.How
	}
	// The mode the route answer gave (its pick, or its suggestion when
	// undecided): the decision line keeps only the model's choice, so a
	// suggestion run as is would otherwise read as a correction.
	if routedModes[routed.Mode] {
		extra["suggested"] = routed.Mode
	}
	err := a.ModeRouter.Log.Feedback(routed.DecisionID, modeOfProfile(profileName), extra)
	if err != nil && !errors.Is(err, decide.ErrUnknownDecision) {
		a.logf("route feedback for decision %s: %v", routed.DecisionID, err)
	}
}

// routeLabelRequest is POST /v1/route/label: the person's thumbs on the
// answer that followed a route. Nothing else may be sent.
type routeLabelRequest struct {
	DecisionID string `json:"decisionId"`
	Label      string `json:"label"`
	// Mode is the mode of the answer rated (a retry in another mode keeps
	// the decision id); optional.
	Mode string `json:"mode,omitempty"`
}

// routeLabel records a thumbs up or down for the answer that followed a
// decision (decide.Log.Label), with the client and no text.
func (a *API) routeLabel(w http.ResponseWriter, r *http.Request) {
	var req routeLabelRequest
	if err := decodeStrict(w, r, &req); err != nil || req.DecisionID == "" || req.Label != "up" && req.Label != "down" || req.Mode != "" && !routedModes[req.Mode] {
		writeError(w, http.StatusBadRequest, "bad_request", errors.New("body must be JSON with decisionId, label (up or down) and optionally mode (page, web, workspace or both)"))
		return
	}
	if a.ModeRouter == nil || a.ModeRouter.Log == nil {
		writeError(w, http.StatusNotFound, "unknown_decision", errors.New("this aimux keeps no decision log"))
		return
	}
	extra := map[string]any{"client": a.clientOf(r)}
	if req.Mode != "" {
		extra["mode"] = req.Mode
	}
	err := a.ModeRouter.Log.Label(req.DecisionID, req.Label, extra)
	switch {
	case errors.Is(err, decide.ErrBadLabel):
		writeError(w, http.StatusBadRequest, "bad_request", err)
	case errors.Is(err, decide.ErrUnknownDecision):
		writeError(w, http.StatusNotFound, "unknown_decision", errors.New("no such decision"))
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", errors.New("the label could not be recorded"))
		a.logf("route label for decision %s: %v", req.DecisionID, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// modeOfProfile is the mode that runs under profile, or the profile's own
// name when no mode does (the session left Auto's modes).
func modeOfProfile(profile string) string {
	for mode := range autoroute.ModeQuestion.Options {
		if autoroute.ProfileOf(mode) == profile {
			return mode
		}
	}
	return profile
}

// routeAudit is what a /v1/route call adds to its audit line.
type routeAudit struct {
	questionSHA, decisionID, source string
}

// noteRoute puts ra on the request's audit line: the local note, or the
// device's recorder.
func noteRoute(w http.ResponseWriter, r *http.Request, ra routeAudit) {
	if n := noteOf(r); n != nil {
		n.routeAudit = ra
		return
	}
	if rec, ok := w.(*statusRecorder); ok {
		rec.route = ra
	}
}

// routeLimiter counts each client's calls of one route in the last minute
// (/v1/route, the session catalog).
type routeLimiter struct {
	mu    sync.Mutex
	calls map[string][]time.Time // oldest first
}

// admit counts one call of client at now, or says how long to wait.
func (l *routeLimiter) admit(client string, now time.Time, perMinute int) (wait time.Duration, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.calls == nil {
		l.calls = map[string][]time.Time{}
	}
	recent := l.calls[client]
	for len(recent) > 0 && now.Sub(recent[0]) >= time.Minute {
		recent = recent[1:]
	}
	if len(recent) >= perMinute {
		l.calls[client] = recent
		return recent[0].Add(time.Minute).Sub(now), false
	}
	l.calls[client] = append(recent, now)
	return 0, true
}

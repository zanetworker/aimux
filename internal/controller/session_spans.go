package controller

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"time"
)

// WaterfallVersion names the shape of Waterfall.
const WaterfallVersion = "aimux.waterfall/1"

// WaterfallSpan is one model call or tool call as a stretch of time, for a view that draws calls on a clock.
type WaterfallSpan struct {
	ID    string `json:"id"`   // the call's id
	Kind  string `json:"kind"` // TimelineModel or TimelineTool
	Agent string `json:"agent"`
	// Depth is how far in the span sits: an agent's model calls at the agent's own depth (root 0, a subagent 1,
	// a subagent of one 2), its tool calls one further.
	Depth   int    `json:"depth"`
	Name    string `json:"name"` // the model that answered, or the tool
	Server  string `json:"server,omitempty"`
	AskedBy string `json:"asked_by,omitempty"`
	Turn    string `json:"turn,omitempty"`
	// Start and End are when it ran. A model call runs from its arrival for its duration. A tool call ends when
	// the harness reported it finished, and started its reported duration before; when the harness reported
	// nothing, Timed is false and Start equals End: the moment the model proxy saw its result, not a stretch.
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	Timed        bool      `json:"timed"`
	Outcome      string    `json:"outcome,omitempty"`
	ErrorType    string    `json:"error_type,omitempty"`
	Learned      string    `json:"learned,omitempty"`
	Engine       string    `json:"engine,omitempty"`
	Effort       string    `json:"effort,omitempty"`
	Reasoned     *bool     `json:"reasoned,omitempty"`
	UsageUnknown bool      `json:"usage_unknown,omitempty"`
	InputTokens  int64     `json:"input_tokens,omitempty"`
	CachedTokens int64     `json:"cached_input_tokens,omitempty"`
	OutputTokens int64     `json:"output_tokens,omitempty"`
	// Why a failed call failed: Reason in words (FailureReason), and the facts it is said from.
	Reason    string `json:"reason,omitempty"`
	Status    int    `json:"http_status,omitempty"`
	Limit     string `json:"limit,omitempty"`
	Asked     string `json:"asked,omitempty"` // the model asked for, when another answered or none did
	RequestID string `json:"request_id,omitempty"`
	TTFBMs    int64  `json:"ttfb_ms,omitempty"`
	// RequestBytes is the size of the request a model call sent, Images how many images it carried; UploadMs how
	// long it took to go out, nil when the model proxy did not time it (an engine that sends its own requests).
	RequestBytes int64  `json:"request_bytes,omitempty"`
	SentBytes    int64  `json:"sent_bytes,omitempty"` // what went over the wire, when it went compressed
	Images       int    `json:"images,omitempty"`
	UploadMs     *int64 `json:"upload_ms,omitempty"`
	// Request is the three above in words (RequestLine), what a screen shows.
	Request string `json:"request,omitempty"`
}

// WaterfallAgent is one agent of the session's tree, flattened in the order a tree is drawn.
type WaterfallAgent struct {
	ID            string      `json:"id"`
	Parent        string      `json:"parent,omitempty"`
	ParentAssumed bool        `json:"parent_assumed,omitempty"`
	Type          string      `json:"type,omitempty"`
	Depth         int         `json:"depth"`
	Total         ProfileSums `json:"total"` // with the agents under it
}

// WaterfallTurn is one turn of the session: the stretch of time its calls cover.
type WaterfallTurn struct {
	Turn  string    `json:"turn"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	Spans int       `json:"spans"`
}

// Waterfall is one session for a view that draws it: the agents with their totals, and every call as a span, each
// model call followed by the tool calls it asked for. The TUI and the dashboard draw the same Waterfall, so they
// cannot disagree about what ran, when, or under what.
type Waterfall struct {
	Version     string           `json:"version"`
	Session     TimelineSession  `json:"session"`
	Agents      []WaterfallAgent `json:"agents"`
	Total       ProfileSums      `json:"total"`
	Spans       []WaterfallSpan  `json:"spans"`
	Turns       []WaterfallTurn  `json:"turns"` // in the order they happened
	Start       time.Time        `json:"start"` // the first span's start; zero with no spans
	End         time.Time        `json:"end"`
	NotSeen     []string         `json:"not_seen"`
	NotReturned []string         `json:"not_returned"`
	Reported    int              `json:"reported"`
	Incomplete  bool             `json:"incomplete"`
}

// SessionWaterfall reads one session through the ledger's index, once, and shapes it for drawing.
func SessionWaterfall(dir, session string) (Waterfall, error) {
	act := Waterfall{Version: WaterfallVersion, Agents: []WaterfallAgent{}, Spans: []WaterfallSpan{}, Turns: []WaterfallTurn{}, NotSeen: []string{}, NotReturned: []string{}}
	tl, err := Timeline(dir, session)
	if err != nil {
		return act, err
	}
	profile := profileOf(tl)
	act.Session, act.Total, act.NotSeen, act.NotReturned = tl.Session, profile.Total, tl.NotSeen, tl.NotReturned
	act.Reported, act.Incomplete = tl.Reported, tl.Incomplete

	depth := map[string]int{}
	var walk func(a *ProfileAgent, d int)
	walk = func(a *ProfileAgent, d int) {
		depth[a.ID] = d
		act.Agents = append(act.Agents, WaterfallAgent{ID: a.ID, Parent: a.Parent, ParentAssumed: a.ParentAssumed, Type: a.Type, Depth: d, Total: a.Total})
		for _, child := range a.Agents {
			walk(child, d+1)
		}
	}
	for _, a := range profile.Agents {
		walk(a, 0)
	}

	turns := map[string]*WaterfallTurn{}
	for _, e := range tl.Entries {
		s := WaterfallSpan{
			ID: e.Call, Kind: e.Kind, Agent: e.Agent, Depth: depth[cmp.Or(e.Agent, AgentBackground)], Name: e.What, Server: e.Server,
			AskedBy: e.AskedBy, Turn: e.Turn, Outcome: e.Outcome, ErrorType: e.ErrorType, Learned: e.Learned, Engine: e.Engine, Effort: e.Effort,
			Reasoned: e.Reasoned, UsageUnknown: e.UsageUnknown, InputTokens: e.InputTokens, CachedTokens: e.CachedTokens, OutputTokens: e.OutputTokens,
			Timed: e.DurationKnown, Status: e.Status, Limit: e.Limit, Asked: e.Asked, RequestID: e.RequestID, TTFBMs: e.TTFBMs,
			RequestBytes: e.RequestBytes, SentBytes: e.SentBytes, Images: e.Images, UploadMs: e.UploadMs,
			Request: RequestLine(RequestSize{Bytes: e.RequestBytes, Sent: e.SentBytes, Images: e.Images, UploadMs: e.UploadMs}),
			Reason:  FailureReason(e.Outcome, e.Status, e.Limit, e.ErrorType),
		}
		took := time.Duration(e.DurationMs) * time.Millisecond
		if e.Kind == TimelineModel {
			s.Start, s.End = e.At, e.At
			if s.Timed {
				s.End = e.At.Add(took)
			}
		} else {
			s.Depth++
			// When the harness said the call finished is where its bar ends; the time the proxy saw the result
			// stands in only when the harness said nothing.
			done := e.At
			if !e.EndedAt.IsZero() {
				done = e.EndedAt
			}
			s.Start, s.End = done, done
			if s.Timed {
				s.Start = done.Add(-took)
			}
		}
		act.Spans = append(act.Spans, s)
		if act.Start.IsZero() || s.Start.Before(act.Start) {
			act.Start = s.Start
		}
		if s.End.After(act.End) {
			act.End = s.End
		}
		turn := turns[s.Turn]
		if turn == nil {
			turn = &WaterfallTurn{Turn: s.Turn, Start: s.Start, End: s.End}
			turns[s.Turn] = turn
		}
		turn.Spans++
		if s.Start.Before(turn.Start) {
			turn.Start = s.Start
		}
		if s.End.After(turn.End) {
			turn.End = s.End
		}
	}
	for _, turn := range turns {
		act.Turns = append(act.Turns, *turn)
	}
	// By when each began; the proxy's turn numbers break a tie, as numbers.
	slices.SortFunc(act.Turns, func(a, b WaterfallTurn) int {
		an, _ := strconv.Atoi(a.Turn)
		bn, _ := strconv.Atoi(b.Turn)
		return cmp.Or(a.Start.Compare(b.Start), cmp.Compare(an, bn), cmp.Compare(a.Turn, b.Turn))
	})
	return act, nil
}

// Window is the spans of one turn and the stretch of time they cover, or of the whole session when turn is empty.
// A view draws one window at a time, so a long wait between turns does not flatten every bar.
func (a Waterfall) Window(turn string) (start, end time.Time, spans []WaterfallSpan) {
	if turn == "" {
		return a.Start, a.End, a.Spans
	}
	for _, t := range a.Turns {
		if t.Turn == turn {
			start, end = t.Start, t.End
		}
	}
	for _, s := range a.Spans {
		if s.Turn == turn {
			spans = append(spans, s)
		}
	}
	return start, end, spans
}

// Bar is where a span is drawn on an axis of columns: from which column, for how many. Point marks a call with no
// measured duration, drawn as a mark where it returned.
type Bar struct {
	From  int  `json:"from"`
	Len   int  `json:"len"`
	Point bool `json:"point,omitempty"`
}

// SpanBars places spans on an axis cols wide that runs from start to end. Every span gets at least one column,
// inside the axis: too short to see is still something that happened. It is the one layout both screens use.
func SpanBars(spans []WaterfallSpan, start, end time.Time, cols int) []Bar {
	bars := make([]Bar, len(spans))
	if cols <= 0 {
		return bars
	}
	total := end.Sub(start).Seconds()
	col := func(t time.Time) float64 {
		if total <= 0 {
			return 0
		}
		return math.Min(math.Max(t.Sub(start).Seconds()/total, 0), 1) * float64(cols)
	}
	for i, s := range spans {
		from := min(int(math.Floor(col(s.Start))), cols-1)
		to := min(int(math.Ceil(col(s.End))), cols)
		if !s.Timed {
			from = min(int(math.Floor(col(s.End))), cols-1)
			to = from + 1
		}
		bars[i] = Bar{From: from, Len: max(to-from, 1), Point: !s.Timed}
	}
	return bars
}

// PlacedSpan is a span with where it sits in a window, as fractions of the window's length: Left from its start,
// Width its own length. A call that was not timed has no width. A screen that draws in pixels multiplies; one
// that draws in columns uses SpanBars, which rounds the same fractions outward.
type PlacedSpan struct {
	WaterfallSpan
	Left  float64 `json:"left"`
	Width float64 `json:"width"`
}

// WaterfallWindow is the part of a session on the screen: one turn, or all of it.
type WaterfallWindow struct {
	Turn   string       `json:"turn"`   // empty: the whole session
	Index  int          `json:"index"`  // the turn's place among the turns, from 1; 0 for the whole session
	Of     int          `json:"of"`     // how many turns there are
	Latest bool         `json:"latest"` // this is the last turn, where a running session is
	Start  time.Time    `json:"start"`
	End    time.Time    `json:"end"`
	Spans  []PlacedSpan `json:"spans"`
}

// Place is one window with every span placed in it: the turn named, the last one for "latest", the whole session
// for an empty name.
func (a Waterfall) Place(turn string) WaterfallWindow {
	win := WaterfallWindow{Of: len(a.Turns), Spans: []PlacedSpan{}}
	if turn == "latest" {
		if len(a.Turns) == 0 {
			return win
		}
		turn = a.Turns[len(a.Turns)-1].Turn
	}
	win.Turn = turn
	for i, t := range a.Turns {
		if turn != "" && t.Turn == turn {
			win.Index, win.Latest = i+1, i == len(a.Turns)-1
		}
	}
	var spans []WaterfallSpan
	win.Start, win.End, spans = a.Window(turn)
	total := win.End.Sub(win.Start).Seconds()
	at := func(t time.Time) float64 {
		if total <= 0 {
			return 0
		}
		return math.Min(math.Max(t.Sub(win.Start).Seconds()/total, 0), 1)
	}
	for _, s := range spans {
		p := PlacedSpan{WaterfallSpan: s, Left: at(s.End)}
		if s.Timed {
			p.Left = at(s.Start)
			p.Width = at(s.End) - p.Left
		}
		win.Spans = append(win.Spans, p)
	}
	return win
}

// WaterfallPage is a session's waterfall with one window placed, what a screen asks for in one request.
type WaterfallPage struct {
	Waterfall
	Window WaterfallWindow `json:"window"`
}

// SessionWaterfallPage reads a session and places one window of it: a turn, "latest", or all of it when empty.
func SessionWaterfallPage(dir, session, turn string) (WaterfallPage, error) {
	act, err := SessionWaterfall(dir, session)
	if err != nil {
		return WaterfallPage{Waterfall: act, Window: WaterfallWindow{Spans: []PlacedSpan{}}}, err
	}
	return WaterfallPage{Waterfall: act, Window: act.Place(turn)}, nil
}

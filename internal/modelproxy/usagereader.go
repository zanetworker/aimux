package modelproxy

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"mime"
	"strings"
	"sync"
)

const (
	// maxUsageLine bounds one kept line of a stream. The events that carry usage are a few hundred bytes.
	maxUsageLine = 64 << 10
	// maxUsageBody bounds a kept non-streamed body, which has to be whole before its usage can be read.
	maxUsageBody = 8 << 20
	// ssePrefix is how much of a line is needed to tell an event name or a data line from anything else.
	ssePrefix = len("event:")
)

// usageReader watches a response body pass and keeps only its usage figures and model name. It reads an Anthropic
// Messages response, streamed or not, plain or gzip-compressed; anything else passes unread. It never reports an
// error, so it cannot slow or break the copy it is attached to.
type usageReader struct {
	// asks is the tool calls the answer asked for, by id; reasoned, whether it held reasoning; blocks, whether
	// any block of it was read at all.
	asks     []string
	reasoned bool
	// write5m and write1h are the cache writes split by lifetime, as last reported; final, whether the answer's
	// final usage came (a message_delta's, or a whole answer's).
	write5m, write1h *int
	final            bool
	blocks           bool
	kind             usageKind
	sse              sseUsage
	body             []byte // a non-streamed body, dropped once read
	full             bool   // body passed maxUsageBody: its usage stays unknown

	gz     *io.PipeWriter // set when the body is gzip: Write feeds it, a goroutine parses what comes out
	gzDone chan struct{}
	broken bool // the gzip stream was not whole and valid to its end
	finish sync.Once

	model string
	usage Usage
	known bool
}

type usageKind int

const (
	usageUnreadable usageKind = iota
	usageStream
	usageJSON
)

// sseUsage follows a server-sent event stream line by line. Only event names and the data lines of the events
// that carry usage are collected; every other line is skipped unread, so no response text is held.
type sseUsage struct {
	line  []byte
	mode  sseMode
	event string
	some  bool // the line so far holds something other than a carriage return, kept or not
	stop  bool // a whole message_stop event was seen, to the blank line that ends it
}

type sseMode int

const (
	sseDeciding sseMode = iota
	sseKeeping
	sseSkipping
)

func newUsageReader(contentType, contentEncoding string) *usageReader {
	u := &usageReader{}
	switch mediaType, _, _ := mime.ParseMediaType(contentType); mediaType {
	case "text/event-stream":
		u.kind = usageStream
	case "application/json":
		u.kind = usageJSON
	default:
		return u
	}
	switch strings.ToLower(strings.TrimSpace(contentEncoding)) {
	case "", "identity":
	case "gzip":
		reader, writer := io.Pipe()
		u.gz, u.gzDone = writer, make(chan struct{})
		go u.readGzip(reader)
	default:
		u.kind = usageUnreadable
	}
	return u
}

// Write always reports the whole of p as written.
func (u *usageReader) Write(p []byte) (int, error) {
	switch {
	case u.kind == usageUnreadable:
	case u.gz != nil:
		// readGzip reads until the pipe closes, whatever it finds, so this cannot block for good or fail.
		_, _ = u.gz.Write(p)
	default:
		u.take(p)
	}
	return len(p), nil
}

func (u *usageReader) readGzip(compressed *io.PipeReader) {
	defer close(u.gzDone)
	// Whatever goes wrong, keep reading so Write never blocks. A stream cut short still gives what came before.
	defer func() { _, _ = io.Copy(io.Discard, compressed) }()
	plain, err := gzip.NewReader(compressed)
	if err != nil {
		u.broken = true
		return
	}
	buf := make([]byte, 32<<10)
	for {
		n, err := plain.Read(buf)
		u.take(buf[:n])
		if err != nil {
			// A missing or wrong checksum arrives here, after everything before it was read.
			u.broken = err != io.EOF
			return
		}
	}
}

func (u *usageReader) take(p []byte) {
	if u.kind == usageStream {
		u.takeStream(p)
		return
	}
	if u.full {
		return
	}
	if len(u.body)+len(p) > maxUsageBody {
		u.full, u.body = true, nil
		return
	}
	u.body = append(u.body, p...)
}

func (u *usageReader) takeStream(p []byte) {
	s := &u.sse
	for len(p) > 0 {
		end := bytes.IndexByte(p, '\n')
		piece := p
		if end >= 0 {
			piece = p[:end]
		}
		s.some = s.some || len(bytes.Trim(piece, "\r")) > 0
		switch s.mode {
		case sseSkipping:
		case sseKeeping:
			if len(s.line)+len(piece) > maxUsageLine {
				s.mode, s.line = sseSkipping, s.line[:0]
				break
			}
			s.line = append(s.line, piece...)
		case sseDeciding:
			need := min(ssePrefix-len(s.line), len(piece))
			s.line = append(s.line, piece[:need]...)
			if len(s.line) < ssePrefix && end < 0 {
				break // the line's start has not all arrived
			}
			if s.wanted() {
				s.mode = sseKeeping
				s.line = append(s.line, piece[need:]...)
			} else {
				s.mode, s.line = sseSkipping, s.line[:0]
			}
		}
		if end < 0 {
			return
		}
		u.endLine()
		p = p[end+1:]
	}
}

// wanted reports whether the line now starting is an event name, or the data of an event that carries usage.
func (s *sseUsage) wanted() bool {
	if bytes.HasPrefix(s.line, []byte("event:")) {
		return true
	}
	// content_block_start opens a block and names its kind, and for a tool its id and name; what the block
	// holds comes in later events, which are skipped.
	return bytes.HasPrefix(s.line, []byte("data:")) && (s.event == "message_start" || s.event == "message_delta" || s.event == "content_block_start")
}

func (u *usageReader) endLine() {
	s := &u.sse
	line := bytes.TrimRight(s.line, "\r")
	kept, blank := s.mode == sseKeeping, !s.some
	s.mode, s.line, s.some = sseDeciding, s.line[:0], false
	if name, ok := bytes.CutPrefix(line, []byte("event:")); ok && kept {
		s.event = string(bytes.TrimSpace(name))
		return
	}
	if data, ok := bytes.CutPrefix(line, []byte("data:")); ok && kept {
		var event struct {
			Message messageUsage    `json:"message"`
			Usage   *reportedUsage  `json:"usage"`
			Block   json.RawMessage `json:"content_block"`
		}
		if json.Unmarshal(data, &event) == nil {
			u.record(event.Message)
			u.record(messageUsage{Usage: event.Usage})
			// The final figures come in message_delta, the one event with usage at its top level; message_start
			// nests the prompt's under "message".
			u.final = u.final || (event.Usage != nil && event.Usage.OutputTokens != nil)
			var block answerBlock
			if len(event.Block) > 0 && json.Unmarshal(event.Block, &block) == nil {
				u.note(block)
			}
		}
		return
	}
	if blank { // a blank line ends the event; a line that was skipped unread is not one
		s.stop = s.stop || s.event == "message_stop"
		s.event = ""
	}
}

type messageUsage struct {
	Model string         `json:"model"`
	Usage *reportedUsage `json:"usage"`
}

// answerBlock is the little of an answer's content block that is kept: its kind, and for a tool the model asks
// for, the id it gives the call. What the block holds is not decoded.
type answerBlock struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// maxAsks bounds the tool calls noted from one answer.
const maxAsks = 256

// note takes one block of the answer: a tool the model asks for, or reasoning.
func (u *usageReader) note(block answerBlock) {
	u.blocks = true
	switch block.Type {
	case "tool_use":
		if id := ledgerID(block.ID); id != "" && len(u.asks) < maxAsks {
			u.asks = append(u.asks, id)
		}
	case "thinking", "redacted_thinking":
		u.reasoned = true
	}
}

// asked is the tool calls the answer asked for, by the ids it gave them, and whether it reasoned. reasoned is
// nil when the answer could not be read as one this reader follows: not known is never said as "did not". Call
// it after result.
func (u *usageReader) asked() (asks []string, reasoned *bool) {
	if !u.blocks && !u.known {
		return nil, nil
	}
	// An answer cut off before its end may have reasoned in the part that never came: only a yes is known.
	if !u.complete() && !u.reasoned {
		return u.asks, nil
	}
	did := u.reasoned
	return u.asks, &did
}

// reportedUsage tells a figure that was absent from one that was zero: a later event restates only some figures.
type reportedUsage struct {
	InputTokens              *int `json:"input_tokens"`
	OutputTokens             *int `json:"output_tokens"`
	CacheReadInputTokens     *int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int `json:"cache_creation_input_tokens"`
	CacheCreation            *struct {
		FiveMinute *int `json:"ephemeral_5m_input_tokens"`
		OneHour    *int `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	// Iterations lists each model call inside the answer; advisor calls are the ones of type advisor_message. It is
	// decoded on its own, so a list of a shape this reader does not know costs the advisor figures only.
	Iterations json.RawMessage `json:"iterations"`
}

type usageIteration struct {
	Type                     string `json:"type"`
	Model                    string `json:"model"`
	InputTokens              int    `json:"input_tokens"`
	CacheReadInputTokens     int    `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int    `json:"cache_creation_input_tokens"`
	OutputTokens             int    `json:"output_tokens"`
}

// advisorOf sums the advisor calls in a list of iterations.
func advisorOf(iterations []usageIteration) advisorUsage {
	var a advisorUsage
	for _, it := range iterations {
		if it.Type != "advisor_message" {
			continue
		}
		if a.Calls == 0 {
			a.Model = it.Model
		} else if a.Model != it.Model {
			a.Model = ""
		}
		a.Calls++
		a.InputTokens += it.InputTokens
		a.CacheReadInputTokens += it.CacheReadInputTokens
		a.CacheCreationInputTokens += it.CacheCreationInputTokens
		a.OutputTokens += it.OutputTokens
	}
	return a
}

func (u *usageReader) record(m messageUsage) {
	if m.Model != "" {
		u.model = m.Model
	}
	if m.Usage == nil {
		return
	}
	for _, figure := range []struct {
		from *int
		to   *int
	}{
		{m.Usage.InputTokens, &u.usage.InputTokens},
		{m.Usage.OutputTokens, &u.usage.OutputTokens},
		{m.Usage.CacheReadInputTokens, &u.usage.CacheReadInputTokens},
		{m.Usage.CacheCreationInputTokens, &u.usage.CacheCreationInputTokens},
	} {
		if figure.from != nil {
			*figure.to = *figure.from
			u.known = true // a count was read, even a zero; a usage object with none leaves it unknown
		}
	}
	if raw := bytes.TrimSpace(m.Usage.Iterations); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		// Each list restates the answer's calls so far: the latest replaces the last, never adds to it. One that
		// cannot be read leaves the last good reading, a count that is short at worst.
		var iterations []usageIteration
		if json.Unmarshal(raw, &iterations) == nil {
			u.usage.advisor = advisorOf(iterations)
		}
	}
	if c := m.Usage.CacheCreation; c != nil {
		if c.FiveMinute != nil {
			u.write5m = c.FiveMinute
		}
		if c.OneHour != nil {
			u.write1h = c.OneHour
		}
	}
}

// result ends the reading and returns what was seen. known is false when the response carried no token count or
// could not be read; the usage is then empty. The model is returned whenever the response named one.
func (u *usageReader) result() (model string, usage Usage, known bool) {
	u.finish.Do(func() {
		if u.gz != nil {
			_ = u.gz.Close()
			<-u.gzDone
		}
		if u.kind == usageJSON {
			// The content is decoded apart from the usage, so a block of an unexpected shape costs the
			// asks and never the token figures.
			var message struct {
				messageUsage
				Content json.RawMessage `json:"content"`
			}
			if json.Unmarshal(u.body, &message) == nil {
				u.record(message.messageUsage)
				u.final = message.Usage != nil && message.Usage.OutputTokens != nil // a whole answer's usage is its final one
				var blocks []json.RawMessage
				_ = json.Unmarshal(message.Content, &blocks)
				for _, raw := range blocks {
					var block answerBlock
					if json.Unmarshal(raw, &block) == nil {
						u.note(block)
					}
				}
			}
			u.body = nil
		}
		u.sse.line = nil
	})
	if !u.known {
		return u.model, Usage{}, false
	}
	usage = u.usage
	// The split counts only when both parts came, neither is negative, and they add up to the total: anything
	// else leaves the mix unknown.
	if u.write5m != nil && u.write1h != nil && *u.write5m >= 0 && *u.write1h >= 0 && *u.write5m+*u.write1h == usage.CacheCreationInputTokens {
		usage.cacheWriteSplit, usage.cacheWrite1h = true, *u.write1h
	}
	usage.partial = !u.final
	return u.model, usage, true
}

// complete reports whether the answer was whole as far as the reader can tell: a gzip body valid to its end, and
// a stream it could read ending with a message_stop event. Where it cannot tell, it says yes. Call it after result.
func (u *usageReader) complete() bool {
	return !u.broken && (u.kind != usageStream || u.sse.stop)
}

// judges reports whether complete can find an answer unfinished: an event stream it follows, or a gzip body.
func (u *usageReader) judges() bool { return u.kind == usageStream || u.gz != nil }

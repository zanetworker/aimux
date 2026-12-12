package modelproxy

import (
	"encoding/json"
	"net/http/httptrace"
	"sync"
	"time"
)

// blockKind is the part of a content block that says what it is, and for a tool result how many images it
// returned. Decoding into it skips every image's data, so counting the images of a request copies none of them.
type blockKind struct {
	Type    string       `json:"type"`
	Content resultImages `json:"content"`
}

// resultImages is how many images a tool result's content holds: its own blocks only, since the API nests
// nothing deeper. Content that is a string, or not a list of blocks, holds none.
type resultImages int

func (n *resultImages) UnmarshalJSON(raw []byte) error {
	var blocks []struct {
		Type string `json:"type"`
	}
	if len(raw) == 0 || raw[0] != '[' || json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	for _, block := range blocks {
		if block.Type == "image" {
			*n++
		}
	}
	return nil
}

// imagesIn counts the images a request carries: in a message's content and inside its tool results, where a
// screenshot a tool returned sits.
func imagesIn(request messageRequest) int {
	n := 0
	for _, message := range request.Messages {
		var blocks []blockKind
		if len(message.Content) == 0 || message.Content[0] != '[' || json.Unmarshal(message.Content, &blocks) != nil {
			continue
		}
		for _, block := range blocks {
			switch block.Type {
			case "image":
				n++
			case "tool_result":
				n += int(block.Content)
			}
		}
	}
	return n
}

// uploadClock times a request going out: from the connection being ready (a reused one, or a new one once its
// handshake is done) to the request's last byte written. Its hooks may run on the transport's goroutines.
type uploadClock struct {
	mu       sync.Mutex
	ready    time.Time
	written  time.Time
	writeErr bool
}

func (c *uploadClock) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		// A connection starts an attempt; a request the transport sends again is a new one, whose finish is its own.
		GotConn: func(httptrace.GotConnInfo) {
			c.mu.Lock()
			c.ready, c.written, c.writeErr = time.Now(), time.Time{}, false
			c.mu.Unlock()
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			c.mu.Lock()
			c.written, c.writeErr = time.Now(), info.Err != nil
			c.mu.Unlock()
		},
	}
}

// took is how long the upload took, and whether it finished: an upstream may answer before reading it all.
func (c *uploadClock) took() (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.written.IsZero() || c.writeErr {
		return 0, false
	}
	return c.written.Sub(c.ready), true
}

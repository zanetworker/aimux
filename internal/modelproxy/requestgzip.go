package modelproxy

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"slices"
	"strings"
	"time"
)

// WithRequestGzip says whether the engines that send requests over HTTP (Anthropic, Vertex, named upstreams)
// compress a large one on the way (on unless this says off). The Codex engine's own process sends its requests.
func WithRequestGzip(on bool) HandlerOption {
	return func(c *handlerConfig) { c.gzipOff = !on }
}

// gzipFrom is the smallest request worth compressing: below it the time saved on the wire is less than the
// time spent compressing, and a request this size carries no screenshots.
const gzipFrom = 1 << 20

// How a request of gzipFrom bytes or more went out, as the ledger line and the model call's result say it.
const (
	CompressionCompressed   = "compressed"    // gzipped
	CompressionRetriedPlain = "retried_plain" // gzipped, refused with 400, 415 or 422, and sent again as it came
	CompressionOff          = "off"           // compression is turned off (request_gzip: false)
	CompressionRefused      = "refused"       // this upstream refused a compressed request earlier
	CompressionClient       = "client"        // the client compressed it already, or asked for no-transform
	CompressionNoGain       = "no_gain"       // gzip would not have made it smaller
)

// compress is body as it is sent to this upstream, and why: gzipped at the fastest level when it is large enough,
// the engine has not been told not to, the upstream has not refused it, the client neither compressed it already
// nor asked that it not be transformed, and gzip makes it smaller. The upstream decodes it to the same bytes, so
// nothing of the request changes. why is empty for a request under gzipFrom, which is never compressed.
func (e *anthropicEngine) compress(body []byte, from http.Header) (payload []byte, why string) {
	switch {
	case len(body) < gzipFrom:
		return body, ""
	case from.Get("Content-Encoding") != "" || noTransform(from):
		return body, CompressionClient // first: it would go as it came whatever else holds
	case e.gzipOff:
		return body, CompressionOff
	case e.gzipRefusedAt.Load() != 0:
		return body, CompressionRefused
	}
	var b bytes.Buffer
	z, err := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	if err != nil {
		return body, CompressionNoGain
	}
	if _, err := z.Write(body); err != nil {
		return body, CompressionNoGain
	}
	if err := z.Close(); err != nil || b.Len() >= len(body) {
		return body, CompressionNoGain // what does not shrink goes as it came
	}
	return b.Bytes(), CompressionCompressed
}

// mayRefuseCompression is whether status is one an upstream that cannot read a compressed body answers with:
// 415, or 400 and 422, which a JSON-only upstream gives a body it cannot parse. A refused login, a rate limit or a
// server error is not about the encoding.
func mayRefuseCompression(status int) bool {
	return status == http.StatusBadRequest || status == http.StatusUnsupportedMediaType || status == http.StatusUnprocessableEntity
}

// noTransform is whether the client's Cache-Control asks that its request reach the upstream as it was sent.
func noTransform(from http.Header) bool {
	for _, value := range from.Values("Cache-Control") {
		for _, directive := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(directive), "no-transform") {
				return true
			}
		}
	}
	return false
}

// compressionHealth is each HTTP engine's compression as health reports it: Anthropic first, then the named
// upstreams by name.
func compressionHealth(config *handlerConfig) []CompressionHealth {
	var out []CompressionHealth
	add := func(name string, e *anthropicEngine) {
		h := CompressionHealth{Engine: name, Off: e.gzipOff}
		if at := e.gzipRefusedAt.Load(); at != 0 {
			h.RefusedAt = time.UnixMilli(at).UTC()
		}
		out = append(out, h)
	}
	if config.anthropic != nil {
		add(engineAnthropic, config.anthropic)
	}
	names := make([]string, 0, len(config.upstreams))
	for name := range config.upstreams {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		add(name, config.upstreams[name].engine)
	}
	return out
}

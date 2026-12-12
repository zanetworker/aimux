package modelproxy

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strings"
)

// WithRequestGzip says whether the engines that send requests over HTTP (Anthropic, Vertex, named upstreams)
// compress a large one on the way (on unless this says off). The Codex engine's own process sends its requests.
func WithRequestGzip(on bool) HandlerOption {
	return func(c *handlerConfig) { c.gzipOff = !on }
}

// gzipFrom is the smallest request worth compressing: below it the time saved on the wire is less than the
// time spent compressing, and a request this size carries no screenshots.
const gzipFrom = 1 << 20

// compress is body as it is sent to this upstream: gzipped at the fastest level when it is large enough, the
// engine has not been told not to and the upstream has not refused it, and the client did not compress it
// already, nor asked that its request not be transformed. The upstream decodes it to the same bytes, so nothing of the request changes. compressed says which.
func (e *anthropicEngine) compress(body []byte, from http.Header) (payload []byte, compressed bool) {
	if e.gzipOff || e.gzipRefused.Load() || len(body) < gzipFrom || from.Get("Content-Encoding") != "" || noTransform(from) {
		return body, false
	}
	var b bytes.Buffer
	z, err := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	if err != nil {
		return body, false
	}
	if _, err := z.Write(body); err != nil {
		return body, false
	}
	if err := z.Close(); err != nil || b.Len() >= len(body) {
		return body, false // what does not shrink goes as it came
	}
	return b.Bytes(), true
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

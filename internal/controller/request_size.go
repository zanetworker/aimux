package controller

import (
	"fmt"
	"strings"
	"time"
)

// RequestSize is what the ledger knows of a model call's request: its size, its size as it went over the wire
// compressed (zero when it went as it came), its images, and how long it took to go out (nil: not timed).
type RequestSize struct {
	Bytes, Sent int64
	Images      int
	UploadMs    *int64
}

// RequestLine is what a model call sent, in words, the same on every screen: its size, what went over the wire
// when that was less, its images and how long it took to go out ("request 50.1 MB (36.6 MB sent compressed), 178
// images, uploaded in 20.0s"). An upload not timed is left out; empty when nothing of the request was recorded.
func RequestLine(r RequestSize) string {
	if r.Bytes <= 0 {
		return ""
	}
	size := "request " + byteSize(r.Bytes)
	if r.Sent > 0 {
		size += " (" + byteSize(r.Sent) + " sent compressed)"
	}
	parts := []string{size}
	if r.Images > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", r.Images, pluralWord(r.Images, "image", "images")))
	}
	if r.UploadMs != nil {
		parts = append(parts, "uploaded in "+uploadTook(*r.UploadMs))
	}
	return strings.Join(parts, ", ")
}

// byteSize is n in decimal units, as network speeds are given.
func byteSize(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1f KB", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func uploadTook(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", (time.Duration(ms) * time.Millisecond).Seconds())
}

// slowUploadSeconds is how long a request may take to go out before doctor names it: a turn of ten calls each
// this slow spends most of a minute uploading.
const slowUploadSeconds = 5

// UploadCall is one model call's request: whose it was, its size and images, and how long it took to go out.
type UploadCall struct {
	Session  string
	Bytes    int64
	Sent     int64 // its size compressed, when it went so
	Images   int
	UploadMs int64
}

// UploadReport is how long requests took to go out over a span of time: Timed is the calls the proxy timed, Slow
// those that took slowUpload or more, Slowest the one that took longest.
type UploadReport struct {
	Timed   int
	Slow    int
	Slowest UploadCall
}

// SlowUploads reads, from the ledger in dir, how long the requests made since since took to go out. A ledger with
// no index yet gives an empty report.
func SlowUploads(dir string, since time.Time) (UploadReport, error) {
	var report UploadReport
	ix, ok, err := openLedgerIndex(dir)
	if err != nil || !ok {
		return report, err
	}
	defer func() { _ = ix.Close() }()
	err = each(ix.DB(), `SELECT session, request_bytes, sent_bytes, images, upload_ms FROM model_calls
		WHERE at >= ? AND upload_ms IS NOT NULL ORDER BY at, writer, seq`, []any{since.UnixMilli()}, func(scan func(...any) error) error {
		var c UploadCall
		if err := scan(&c.Session, &c.Bytes, &c.Sent, &c.Images, &c.UploadMs); err != nil {
			return err
		}
		report.Timed++
		if time.Duration(c.UploadMs)*time.Millisecond >= slowUploadSeconds*time.Second {
			report.Slow++
		}
		if c.UploadMs > report.Slowest.UploadMs || report.Timed == 1 {
			report.Slowest = c
		}
		return nil
	})
	return report, err
}

// uploadFinding is the diagnosis's line about how long requests took to go out; none when nothing was timed.
// Only images name a remedy: without them, what made a request slow is not known from the ledger.
func uploadFinding(f ProxyFacts) []ProxyFinding {
	if f.UploadsError != "" {
		return []ProxyFinding{{ID: "uploads", Level: FindingWarn, Detail: "how long requests took to go out could not be checked: " + f.UploadsError}}
	}
	r := f.Uploads
	if r == nil || r.Timed == 0 {
		return nil
	}
	s := r.Slowest
	if r.Slow == 0 {
		return []ProxyFinding{{ID: "uploads", Level: FindingOK,
			Detail: fmt.Sprintf("requests go out quickly: the slowest of %d in the last hour took %s", r.Timed, uploadTook(s.UploadMs))}}
	}
	whose := "a call with no session"
	if s.Session != "" {
		whose = "session " + shortSession(s.Session)
	}
	finding := ProxyFinding{ID: "uploads", Level: FindingWarn,
		Detail: fmt.Sprintf("%d of %d requests in the last hour took %ds or more to send; the slowest, %s: %s",
			r.Slow, r.Timed, slowUploadSeconds, whose, RequestLine(RequestSize{Bytes: s.Bytes, Sent: s.Sent, Images: s.Images, UploadMs: &s.UploadMs}))}
	if s.Images > 0 {
		finding.Fix = "images are sent again with every call of a conversation: /compact that session, or paste smaller screenshots"
	}
	return []ProxyFinding{finding}
}

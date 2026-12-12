package controller

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// CompressionReport is how the model proxy sent requests of 1 MB or more over a span of time: Large of them,
// Compressed of those gzipped, Bytes and Sent the sizes before and after of the compressed ones that got there, and
// Plain how many went as they came,
// by the ledger's reason (retried_plain, refused, off, client, no_gain).
type CompressionReport struct {
	Large, Compressed int
	Bytes, Sent       int64
	Plain             map[string]int
}

// CompressionState is one engine's compression as the running proxy reports it: turned off, or refused by its
// upstream at RefusedAt (zero: never) and so off until the proxy restarts.
type CompressionState struct {
	Engine    string
	Off       bool
	RefusedAt time.Time
}

// CompressionSince reads, from the ledger in dir, how the requests of 1 MB or more made since since went out. A
// ledger with no index yet gives an empty report.
func CompressionSince(dir string, since time.Time) (CompressionReport, error) {
	var report CompressionReport
	ix, ok, err := openLedgerIndex(dir)
	if err != nil || !ok {
		return report, err
	}
	defer func() { _ = ix.Close() }()
	// The sizes are of the compressed requests that got there: one an upstream answered before it was all sent has
	// no compressed size, and would pull the ratio towards nothing.
	err = each(ix.DB(), `SELECT compression, count(*), coalesce(sum(CASE WHEN sent_bytes > 0 THEN request_bytes END), 0), sum(sent_bytes) FROM model_calls
		WHERE at >= ? AND compression != '' GROUP BY compression`, []any{since.UnixMilli()}, func(scan func(...any) error) error {
		var how string
		var n int
		var bytes, sent int64
		if err := scan(&how, &n, &bytes, &sent); err != nil {
			return err
		}
		report.Large += n
		if how == "compressed" {
			report.Compressed, report.Bytes, report.Sent = n, bytes, sent
			return nil
		}
		if report.Plain == nil {
			report.Plain = map[string]int{}
		}
		report.Plain[how] = n
		return nil
	})
	return report, err
}

// compressionFinding is the diagnosis's line about request compression. An upstream that refused it is a
// warning, since its requests go uncompressed until a restart; otherwise the line says how much went compressed.
// None when nothing was read or no large request was made.
func compressionFinding(f ProxyFacts) []ProxyFinding {
	r := f.Compression
	var refused []string
	for _, s := range f.CompressionStates {
		if !s.RefusedAt.IsZero() {
			refused = append(refused, fmt.Sprintf("%s refused a compressed request at %s UTC and gets requests as they came until the proxy restarts",
				s.Engine, s.RefusedAt.UTC().Format("15:04")))
		}
	}
	if len(refused) > 0 {
		detail := strings.Join(refused, "; ")
		if f.CompressionError != "" {
			detail += "; how requests were compressed in the last hour could not be checked: " + f.CompressionError
		} else if r != nil {
			var since []string
			if n := r.Plain["retried_plain"]; n > 0 {
				since = append(since, fmt.Sprintf("%d %s refused compressed and retried as %s came", n,
					pluralWord(n, "request was", "requests were"), pluralWord(n, "it", "they")))
			}
			if n := r.Plain["refused"]; n > 0 {
				since = append(since, fmt.Sprintf("%d went uncompressed because of the refusal", n))
			}
			if len(since) > 0 {
				detail += "; in the last hour " + strings.Join(since, " and ")
			}
			if r.Large > 0 {
				detail += "; " + compressionSummary(r)
			}
		}
		return []ProxyFinding{{ID: "compression", Level: FindingWarn, Detail: detail,
			Fix: "if that upstream should take compressed requests, restart the model proxy; if it never will, set request_gzip: false under inference-proxy"}}
	}
	if f.CompressionError != "" {
		return []ProxyFinding{{ID: "compression", Level: FindingWarn, Detail: "how requests were compressed could not be checked: " + f.CompressionError}}
	}
	if r == nil || r.Large == 0 {
		return nil
	}
	// "Turned off" is said only when the running proxy says it is off now; the ledger's hour alone is history.
	offNow := slices.ContainsFunc(f.CompressionStates, func(s CompressionState) bool { return s.Off })
	if r.Plain["off"] == r.Large && offNow {
		return []ProxyFinding{{ID: "compression", Level: FindingOK, Detail: fmt.Sprintf(
			"compression is turned off (request_gzip: false): %d %s of 1 MB or more in the last hour went as they came", r.Large, pluralWord(r.Large, "request", "requests"))}}
	}
	return []ProxyFinding{{ID: "compression", Level: FindingOK, Detail: compressionSummary(r)}}
}

// compressionSummary is the last hour's large requests in words: how many went compressed, to what share of their
// size, and why the rest went as they came.
func compressionSummary(r *CompressionReport) string {
	detail := fmt.Sprintf("requests of 1 MB or more in the last hour: %d of %d went compressed", r.Compressed, r.Large)
	if r.Bytes > 0 { // set only by compressed requests
		detail += fmt.Sprintf(", to %d%% of their size", (r.Sent*100+r.Bytes/2)/r.Bytes)
	}
	if len(r.Plain) > 0 {
		reasons := make([]string, 0, len(r.Plain))
		for how, n := range r.Plain {
			reasons = append(reasons, fmt.Sprintf("%s %d", how, n))
		}
		slices.Sort(reasons)
		detail += "; the rest as they came (" + strings.Join(reasons, ", ") + ")"
	}
	return detail
}

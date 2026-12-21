package sessioncontext

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/zanetworker/aimux/internal/mcpproxy"
	"github.com/zanetworker/aimux/internal/secretref"
)

// Scanner finds high-confidence credentials in text about to leave the
// Mac. It reuses the existing scrubbers: mcpproxy's token shapes and a
// secretref.Scrubber holding the secrets this process's environment
// carries, plus a few shapes neither covers. Long mixed runs alone (commit
// hashes, ids) are not a hit: a block must be confident.
type Scanner struct {
	known *secretref.Scrubber
}

// minKnownLen is the shortest environment secret looked for: shorter
// values (modes, flags) are ordinary words.
const minKnownLen = 12

// NewScanner returns a scanner that also looks for the secret values in
// environ (KEY=VALUE lines, mcpproxy.SecretEnvValues), skipping short ones
// and paths.
func NewScanner(environ []string) *Scanner {
	sc := &Scanner{known: secretref.NewScrubber()}
	for _, v := range mcpproxy.SecretEnvValues(environ) {
		v = strings.TrimSpace(v)
		// An Authorization value ("Bearer <token>", "Basic <b64>") is
		// added whole: the scrubber registers its credential (and Basic's
		// decoded user:password) too.
		if authScheme.MatchString(v) || len(v) >= minKnownLen && !strings.HasPrefix(v, "/") && !strings.ContainsAny(v, " \t\n") {
			sc.known.Add(v)
		}
	}
	return sc
}

var extraShapes = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"an AWS access key", regexp.MustCompile(`\b(AKIA|ASIA)[A-Z0-9]{16}\b`)},
	{"a private key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
	{"a Slack token", regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	// An explicit Authorization header: any long bearer value counts.
	{"a bearer token in an Authorization header", regexp.MustCompile(`(?i)authorization["']?\s*[:=]\s*["']?bearer\s+[A-Za-z0-9._~+/=-]{16,}`)},
	// Prose may say "bearer <word>": a value counts only if it looks like one (tokenLike).
	{"a bearer token", regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)},
	{"a URL with a password", regexp.MustCompile(`\b[a-z][a-z0-9+.-]*://[^\s/:@]+:[^\s/@]+@`)},
}

// minBearerLen is the shortest bearer value counted (prose says "bearer token").
const minBearerLen = 16

// authScheme is an environment value that is an Authorization header value.
var authScheme = regexp.MustCompile(`(?i)^(bearer|basic|token)\s+\S{8,}$`)

// tokenLike reports whether a bearer value looks like a credential and not
// a word: long enough, and not a run of lowercase letters ("authentication").
func tokenLike(v string) bool {
	if len(v) < minBearerLen {
		return false
	}
	return strings.ContainsFunc(v, func(r rune) bool { return r < 'a' || r > 'z' })
}

// Scan returns why text may not leave ("" when it may), naming the kind of
// credential but never its value. A scanner fault is an error, which
// callers treat as a block.
func (sc *Scanner) Scan(text string) (reason string, err error) {
	defer func() {
		if r := recover(); r != nil {
			reason, err = "", fmt.Errorf("secret scan failed")
		}
	}()
	if text == "" {
		return "", nil
	}
	if mcpproxy.ContainsTokenShape(text) {
		return "an API key or access token", nil
	}
	if sc != nil && sc.known != nil && sc.known.Scrub(text) != text {
		return "a secret from this Mac's environment", nil
	}
	for _, s := range extraShapes {
		for _, m := range s.re.FindAllString(text, -1) {
			if s.kind == "a bearer token" {
				if f := strings.Fields(m); len(f) < 2 || !tokenLike(f[1]) {
					continue
				}
			}
			return s.kind, nil
		}
	}
	return "", nil
}

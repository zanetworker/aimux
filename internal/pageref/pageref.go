// Package pageref turns a page URL into a factual reference to the resource
// it shows: today a GitHub repository, pull request or issue. It is strict:
// a URL that is not exactly one of those canonical forms on
// https://github.com is no reference at all, so a lookalike host, an encoded
// path or an unusual route never yields an owner, repo or number.
package pageref

import (
	"fmt"
	"net/url"
	"strings"
)

// Ref is the resource a page URL names. Number is set for pull requests and
// issues only.
type Ref struct {
	Site   string // "github"
	Kind   string // "repo", "pull" or "issue"
	Owner  string
	Repo   string
	Number int
}

const (
	maxURLLen   = 2048
	maxOwnerLen = 39  // GitHub's limit for user and organization names
	maxRepoLen  = 100 // GitHub's limit for repository names
	maxNumber   = 1_000_000_000
)

// reserved are github.com's own top-level routes: a path starting with one
// is a GitHub page, not an owner's repository. Compared in lower case.
var reserved = map[string]bool{
	"about": true, "account": true, "apps": true, "blog": true, "codespaces": true, "collections": true,
	"contact": true, "copilot": true, "customer-stories": true, "dashboard": true, "discussions": true,
	"enterprise": true, "enterprises": true, "events": true, "explore": true, "features": true,
	"gist": true, "home": true, "issues": true, "join": true, "login": true, "logout": true,
	"marketplace": true, "models": true, "new": true, "notifications": true, "organizations": true,
	"orgs": true, "pricing": true, "pulls": true, "readme": true, "repositories": true, "search": true,
	"security": true, "sessions": true, "settings": true, "signup": true, "site": true, "solutions": true,
	"sponsors": true, "stars": true, "team": true, "teams": true, "topics": true, "trending": true,
	"users": true, "watching": true,
}

// Parse returns the resource rawURL names, or false when rawURL is not a
// canonical https://github.com URL of a repository (any path under it),
// /owner/repo/pull/N or /owner/repo/issues/N. The query and fragment are
// ignored.
func Parse(rawURL string) (Ref, bool) {
	if rawURL == "" || len(rawURL) > maxURLLen {
		return Ref{}, false
	}
	u, err := url.Parse(rawURL)
	// Host keeps any port, so "github.com:443" fails the comparison too.
	if err != nil || u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Host, "github.com") {
		return Ref{}, false
	}
	p := u.EscapedPath()
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "%\\") {
		return Ref{}, false // an encoded byte (a slash, a dot) could hide a segment
	}
	segs := strings.Split(p[1:], "/")
	if n := len(segs); segs[n-1] == "" {
		segs = segs[:n-1] // one trailing slash
	}
	if len(segs) < 2 {
		return Ref{}, false
	}
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return Ref{}, false
		}
	}
	owner, repo := segs[0], segs[1]
	if !validOwner(owner) || reserved[strings.ToLower(owner)] || !validRepo(repo) {
		return Ref{}, false
	}
	ref := Ref{Site: "github", Kind: "repo", Owner: owner, Repo: repo}
	if len(segs) == 2 {
		return ref, true
	}
	switch segs[2] {
	case "pull", "issues":
		if segs[2] == "issues" && len(segs) == 3 {
			return ref, true // the issue list
		}
		if len(segs) < 4 {
			return Ref{}, false
		}
		n, ok := number(segs[3])
		if !ok {
			return Ref{}, false
		}
		ref.Kind, ref.Number = "pull", n
		if segs[2] == "issues" {
			ref.Kind = "issue"
		}
		return ref, true
	case "pulls":
		if len(segs) == 3 {
			return ref, true // the pull request list
		}
		return Ref{}, false // /pulls/N is not a pull request's canonical form
	case "issue":
		return Ref{}, false // not a GitHub route: ambiguous
	}
	return ref, true
}

// Describe is r as a phrase, such as "GitHub pull request 123 in
// owner/repo"; "" for a Ref Parse would not return.
func (r Ref) Describe() string {
	if r.Site != "github" {
		return ""
	}
	switch r.Kind {
	case "pull":
		return fmt.Sprintf("GitHub pull request %d in %s/%s", r.Number, r.Owner, r.Repo)
	case "issue":
		return fmt.Sprintf("GitHub issue %d in %s/%s", r.Number, r.Owner, r.Repo)
	case "repo":
		return "GitHub repository " + r.Owner + "/" + r.Repo
	}
	return ""
}

// validOwner is GitHub's rule for user and organization names: ASCII
// letters, digits and single hyphens, neither first nor last, at most 39.
func validOwner(s string) bool {
	if s == "" || len(s) > maxOwnerLen || s[0] == '-' || s[len(s)-1] == '-' || strings.Contains(s, "--") {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !alnum(s[i]) && s[i] != '-' {
			return false
		}
	}
	return true
}

// validRepo is GitHub's rule for repository names: ASCII letters, digits,
// ".", "_" and "-", at most 100, not "." or "..". A name ending in ".git" is
// refused: GitHub redirects it, so it is not canonical.
func validRepo(s string) bool {
	if s == "" || len(s) > maxRepoLen || s == "." || s == ".." || strings.HasSuffix(strings.ToLower(s), ".git") {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !alnum(s[i]) && s[i] != '.' && s[i] != '_' && s[i] != '-' {
			return false
		}
	}
	return true
}

// number is s as a pull request or issue number: ASCII digits, no leading
// zero, 1 to maxNumber.
func number(s string) (int, bool) {
	if s == "" || len(s) > 10 || s[0] == '0' {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, n <= maxNumber
}

func alnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

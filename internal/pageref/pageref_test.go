package pageref

import (
	"strings"
	"testing"
)

func TestParse_Supported(t *testing.T) {
	cases := []struct {
		url  string
		want Ref
	}{
		{"https://github.com/acme/widgets", Ref{Site: "github", Kind: "repo", Owner: "acme", Repo: "widgets"}},
		{"https://github.com/acme/widgets/", Ref{Site: "github", Kind: "repo", Owner: "acme", Repo: "widgets"}},
		{"https://github.com/acme/widgets/tree/main/docs", Ref{Site: "github", Kind: "repo", Owner: "acme", Repo: "widgets"}},
		{"https://github.com/acme/widgets/blob/main/README.md", Ref{Site: "github", Kind: "repo", Owner: "acme", Repo: "widgets"}},
		{"https://github.com/acme/widgets/pulls", Ref{Site: "github", Kind: "repo", Owner: "acme", Repo: "widgets"}},
		{"https://github.com/acme/widgets/issues", Ref{Site: "github", Kind: "repo", Owner: "acme", Repo: "widgets"}},
		{"https://github.com/acme/widgets/pull/123", Ref{Site: "github", Kind: "pull", Owner: "acme", Repo: "widgets", Number: 123}},
		{"https://github.com/acme/widgets/pull/123/files", Ref{Site: "github", Kind: "pull", Owner: "acme", Repo: "widgets", Number: 123}},
		{"https://github.com/acme/widgets/pull/123?w=1#discussion_r9", Ref{Site: "github", Kind: "pull", Owner: "acme", Repo: "widgets", Number: 123}},
		{"https://github.com/acme/widgets/issues/45", Ref{Site: "github", Kind: "issue", Owner: "acme", Repo: "widgets", Number: 45}},
		{"https://github.com/acme/widgets/issues/45#issuecomment-1", Ref{Site: "github", Kind: "issue", Owner: "acme", Repo: "widgets", Number: 45}},
		{"HTTPS://GitHub.com/Acme-Co/my.repo_name-2/pull/7", Ref{Site: "github", Kind: "pull", Owner: "Acme-Co", Repo: "my.repo_name-2", Number: 7}},
		{"https://github.com/a/b/pull/1000000000", Ref{Site: "github", Kind: "pull", Owner: "a", Repo: "b", Number: 1000000000}},
		{"https://github.com/" + strings.Repeat("a", 39) + "/r", Ref{Site: "github", Kind: "repo", Owner: strings.Repeat("a", 39), Repo: "r"}},
		{"https://github.com/o/" + strings.Repeat("r", 100), Ref{Site: "github", Kind: "repo", Owner: "o", Repo: strings.Repeat("r", 100)}},
	}
	for _, c := range cases {
		got, ok := Parse(c.url)
		if !ok || got != c.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v, true", c.url, got, ok, c.want)
		}
	}
}

// A valid owner and repo always name the repository, even when what follows
// is not a pull request or issue number (creation pages, malformed numbers):
// dropping the reference would leave the repo's name unprotected.
func TestParse_RepoPagesWithoutANumber(t *testing.T) {
	want := Ref{Site: "github", Kind: "repo", Owner: "acme", Repo: "widgets"}
	for _, u := range []string{
		"https://github.com/acme/widgets/issues/new",
		"https://github.com/acme/widgets/issues/new/choose",
		"https://github.com/acme/widgets/pull/new/feature-branch",
		"https://github.com/acme/widgets/pull/0",
		"https://github.com/acme/widgets/pull/-1",
		"https://github.com/acme/widgets/pull/0123",
		"https://github.com/acme/widgets/pull/1000000001",
		"https://github.com/acme/widgets/issues/99999999999999999999999",
		"https://github.com/acme/widgets/pull/abc",
		"https://github.com/acme/widgets/pull/123abc",
		"https://github.com/acme/widgets/pull/+123",
		"https://github.com/acme/widgets/issues/1e3",
		"https://github.com/acme/widgets/pull",
		"https://github.com/acme/widgets/pull/",
		"https://github.com/acme/widgets/pulls/123",
		"https://github.com/acme/widgets/issue/45",
	} {
		got, ok := Parse(u)
		if !ok || got != want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v, true", u, got, ok, want)
		}
	}
}

func TestParse_Rejected(t *testing.T) {
	cases := map[string]string{ //nolint:gosec // G101: hostile URLs on purpose (userinfo with a fake password); none is a real credential
		// scheme
		"http":       "http://github.com/acme/widgets/pull/1",
		"no scheme":  "github.com/acme/widgets",
		"ftp":        "ftp://github.com/acme/widgets",
		"opaque":     "https:github.com/acme/widgets",
		"javascript": "javascript:alert(1)//github.com/acme/widgets",
		"empty":      "",
		"not a url":  "%%%",
		// lookalike and other hosts
		"suffix host":         "https://github.com.evil.io/acme/widgets",
		"prefix host":         "https://evilgithub.com/acme/widgets",
		"subdomain":           "https://www.github.com/acme/widgets",
		"gist":                "https://gist.github.com/acme/abc123",
		"api":                 "https://api.github.com/repos/acme/widgets",
		"githubusercontent":   "https://raw.githubusercontent.com/acme/widgets/main/x",
		"github.io":           "https://acme.github.io/widgets",
		"punycode":            "https://xn--github-1ta.com/acme/widgets",
		"unicode lookalike":   "https://gіthub.com/acme/widgets",
		"trailing dot":        "https://github.com./acme/widgets",
		"port":                "https://github.com:8443/acme/widgets",
		"default port":        "https://github.com:443/acme/widgets",
		"userinfo host trick": "https://github.com@evil.io/acme/widgets",
		"userinfo on github":  "https://user:pw@github.com/acme/widgets",
		"user only":           "https://user@github.com/acme/widgets",
		"ip":                  "https://140.82.112.3/acme/widgets",
		"unicode digits":      "https://github.com/acme/widgets/pull/١٢٣", // non-ASCII path
		// reserved top-level routes and too-short paths
		"root":          "https://github.com/",
		"owner only":    "https://github.com/acme",
		"settings":      "https://github.com/settings/profile",
		"orgs":          "https://github.com/orgs/acme/people",
		"marketplace":   "https://github.com/marketplace/actions",
		"login":         "https://github.com/login/oauth",
		"notifications": "https://github.com/notifications/beta",
		"explore":       "https://github.com/explore/repos",
		"topics":        "https://github.com/topics/go",
		"sponsors":      "https://github.com/sponsors/acme",
		"features":      "https://github.com/features/actions",
		"enterprise":    "https://github.com/enterprise/x",
		"pulls":         "https://github.com/pulls/review-requested",
		"issues":        "https://github.com/issues/assigned",
		"new":           "https://github.com/new/import",
		"search":        "https://github.com/search/advanced",
		"reserved case": "https://github.com/Settings/profile",
		// name rules
		"owner leading hyphen":  "https://github.com/-acme/widgets",
		"owner trailing hyphen": "https://github.com/acme-/widgets",
		"owner double hyphen":   "https://github.com/ac--me/widgets",
		"owner underscore":      "https://github.com/ac_me/widgets",
		"owner dot":             "https://github.com/ac.me/widgets",
		"owner too long":        "https://github.com/" + strings.Repeat("a", 40) + "/widgets",
		"repo too long":         "https://github.com/acme/" + strings.Repeat("r", 101),
		"repo bad char":         "https://github.com/acme/wid$gets",
		"repo unicode":          "https://github.com/acme/wídgets",
		"repo dot":              "https://github.com/acme/./pull/1",
		"repo dotdot":           "https://github.com/acme/../pull/1",
		"repo .git":             "https://github.com/acme/widgets.git",
		// encoding and path tricks
		"encoded slash":       "https://github.com/acme%2Fwidgets/pull/1",
		"encoded slash lower": "https://github.com/acme/widgets%2fpull/1",
		"encoded letter":      "https://github.com/acm%65/widgets",
		"encoded dot segment": "https://github.com/acme/widgets/%2e%2e/other/pull/1",
		"encoded deep slash":  "https://github.com/acme/widgets/tree/a%2Fb",
		"dot segment":         "https://github.com/acme/widgets/../other/pull/1",
		"single dot segment":  "https://github.com/acme/widgets/./pull/1",
		"empty segment":       "https://github.com//acme/widgets",
		"empty inner segment": "https://github.com/acme//widgets",
		"backslash":           "https://github.com/acme\\widgets",
		"space":               "https://github.com/acme/wid gets",
		// numbers
		// size
		"too long": "https://github.com/acme/widgets/tree/" + strings.Repeat("x", 4096),
	}
	for name, u := range cases {
		if got, ok := Parse(u); ok {
			t.Errorf("%s: Parse(%q) = %+v, true; want rejected", name, u, got)
		}
	}
}

// The exact limits: URL length, the largest number, name lengths, and the
// ends of each allowed character range.
func TestParse_Boundaries(t *testing.T) {
	pad := func(n int) string { // a repo URL exactly n bytes long
		base := "https://github.com/acme/widgets/tree/"
		return base + strings.Repeat("x", n-len(base))
	}
	accepted := []string{
		pad(2048),
		"https://github.com/acme/widgets/pull/1000000000",
		"https://github.com/acme/widgets/pull/9",
		"https://github.com/acme/widgets/pull/10",
		"https://github.com/acme/widgets/issues/1909",
		"https://github.com/" + strings.Repeat("z", 39) + "/" + strings.Repeat("Z", 100),
		"https://github.com/aAzZ09-zZ/aAzZ09._-",
		"https://github.com/acme/widgets/",
	}
	for _, u := range accepted {
		if _, ok := Parse(u); !ok {
			t.Errorf("Parse(%q) rejected, want accepted", u)
		}
	}
	rejected := []string{
		pad(2049),
		"https://github.com/" + strings.Repeat("z", 40) + "/r",
		"https://github.com/o/" + strings.Repeat("Z", 101),
		"https://github.com/ac@me/widgets", // '@' sits just below 'A'
		"https://github.com/ac[me/widgets", // '[' just above 'Z'
		"https://github.com/ac`me/widgets", // '`' just below 'a'
		"https://github.com/ac{me/widgets", // '{' just above 'z'
		"https://github.com/ac:me/widgets", // ':' just above '9'
		"https://github.com/acme/wid@gets",
		"https://github.com/acme/wid{gets",
		"https://github.com/acme/",
		"https://github.com/acme//",
	}
	for _, u := range rejected {
		if r, ok := Parse(u); ok {
			t.Errorf("Parse(%q) = %+v, want rejected", u, r)
		}
	}
	// Past the number limit, or a digit run with a character just above '9':
	// no pull request, but still the repository.
	for _, u := range []string{
		"https://github.com/acme/widgets/pull/1000000001",
		"https://github.com/acme/widgets/pull/12:",
	} {
		if r, ok := Parse(u); !ok || r.Kind != "repo" || r.Number != 0 {
			t.Errorf("Parse(%q) = %+v, %v; want the repository without a number", u, r, ok)
		}
	}
	if r, _ := Parse("https://github.com/acme/widgets/issues/1909"); r.Number != 1909 {
		t.Errorf("number = %d, want 1909", r.Number)
	}
}

func TestDescribe(t *testing.T) {
	cases := []struct {
		ref  Ref
		want string
	}{
		{Ref{Site: "github", Kind: "pull", Owner: "acme", Repo: "widgets", Number: 123}, "GitHub pull request 123 in acme/widgets"},
		{Ref{Site: "github", Kind: "issue", Owner: "acme", Repo: "widgets", Number: 45}, "GitHub issue 45 in acme/widgets"},
		{Ref{Site: "github", Kind: "repo", Owner: "acme", Repo: "widgets"}, "GitHub repository acme/widgets"},
		{Ref{}, ""},
		{Ref{Site: "gitlab", Kind: "repo", Owner: "a", Repo: "b"}, ""},
	}
	for _, c := range cases {
		if got := c.ref.Describe(); got != c.want {
			t.Errorf("%+v.Describe() = %q, want %q", c.ref, got, c.want)
		}
	}
}

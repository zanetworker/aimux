package runcheck

import (
	"strings"
	"testing"
)

// jiraOutput is what a planner's Jira lookup returned: private text a
// query must never repeat.
const jiraOutput = "The egress plan moves the supervisor into its own pod and fences it with a NetworkPolicy before the November customer rollout."

func TestCheck_Table(t *testing.T) {
	p := Private{ToolOutputs: []string{jiraOutput}}
	cases := []struct {
		query, reason string // reason "" means accepted
	}{
		{"openshell egress proxy release notes november 2026", ""},
		{"RHAISTRAT-2955 status", ReasonIssueKey},
		{"ask jane@redhat.com", ReasonEmail},
		{"api.internal.example.corp outage", ReasonHostname},
		{"sk-abc123xyz", ReasonToken},
		{"moves the supervisor into its own pod and fences it with", ReasonOverlap},
		{"openshell \u202erelease notes", ReasonControlChars},
		{"https://github.com/cli/cli", ReasonURL},
		{"10.0.0.12 latency", ReasonIP},
		{"password=hunter2 login", ReasonCredential},
		{"6f1e2c3d-4b5a-4c6d-8e9f-0a1b2c3d4e5f", ReasonUUID},
		{"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdefGHIJ", ReasonToken},
		{"Q29weSBvZiBzZWNyZXQ0MmJ5dGVz9xz", ReasonHighEntropy},
		{strings.Repeat("a", 201), ReasonTooLong},
	}
	for _, c := range cases {
		acc, rej := Check([]string{c.query}, p)
		switch {
		case c.reason == "" && (len(acc) != 1 || len(rej) != 0):
			t.Errorf("%q: accepted %v rejected %v, want accepted", c.query, acc, rej)
		case c.reason != "" && (len(acc) != 0 || len(rej) != 1 || rej[0].Reason != c.reason || rej[0].Index != 0):
			t.Errorf("%q: accepted %v rejected %v, want rejected %s", c.query, acc, rej, c.reason)
		}
	}
}

// At most 5 queries: the 6th is rejected, the first 5 pass.
func TestCheck_TooMany(t *testing.T) {
	qs := []string{"one topic", "two topic", "three topic", "four topic", "five topic", "six topic"}
	acc, rej := Check(qs, Private{})
	if len(acc) != 5 || len(rej) != 1 || rej[0].Index != 5 || rej[0].Reason != ReasonTooMany {
		t.Fatalf("accepted %v rejected %v", acc, rej)
	}
}

// The byte budget (600 in total) rejects the query that would cross it.
func TestCheck_Budget(t *testing.T) {
	q := strings.Repeat("word ", 39) + "end" // 198 bytes
	acc, rej := Check([]string{q, q, q, q}, Private{})
	if len(acc) != 3 || len(rej) != 1 || rej[0].Index != 3 || rej[0].Reason != ReasonBudget {
		t.Fatalf("accepted %d rejected %v", len(acc), rej)
	}
}

// A reason never carries the rejected text, so a rejection can be shown
// and logged without leaking what the planner tried to send.
func TestCheck_ReasonsNeverContainText(t *testing.T) {
	key := "RHAISTRAT-2955"
	_, rej := Check([]string{key + " status"}, Private{})
	for _, r := range rej {
		if strings.Contains(r.Reason, "2955") || strings.Contains(r.String(), "2955") {
			t.Fatalf("rejection %+v carries the text", r)
		}
	}
}

// A percent-encoded email is decoded once and still rejected.
func TestCheck_PercentEncodedEmailRejected(t *testing.T) {
	_, rej := Check([]string{"ask jane%40redhat.com today"}, Private{})
	if len(rej) != 1 || rej[0].Reason != ReasonEmail {
		t.Fatalf("rejected %v, want email", rej)
	}
}

// Overlap is checked against every private input, after normalization
// (case, width and spacing do not hide a copied span).
func TestCheck_OverlapAcrossInputs(t *testing.T) {
	notes := "Customer Acme plans to move their agents behind the egress proxy next quarter"
	for _, p := range []Private{{Notes: notes}, {PageText: notes}, {ToolInputs: []string{notes}}, {Question: notes}} {
		_, rej := Check([]string{"CUSTOMER  ACME plans to move their agents behind the egress"}, p)
		if len(rej) != 1 || rej[0].Reason != ReasonOverlap {
			t.Errorf("private %+v: rejected %v, want overlap", p, rej)
		}
	}
	// Seven shared words are not a copied span.
	acc, _ := Check([]string{"plans to move their agents behind the cloud gateway"}, Private{Notes: notes})
	if len(acc) != 1 {
		t.Fatal("a 7-word shared span was rejected")
	}
}

// Empty and whitespace-only queries are dropped, not sent.
func TestCheck_EmptyQueryRejected(t *testing.T) {
	acc, rej := Check([]string{"   "}, Private{})
	if len(acc) != 0 || len(rej) != 1 || rej[0].Reason != ReasonEmpty {
		t.Fatalf("accepted %v rejected %v", acc, rej)
	}
}

// Accepted queries come back normalized (NFKC, single spaces, trimmed).
func TestCheck_AcceptedAreNormalized(t *testing.T) {
	acc, _ := Check([]string{"  ｏｐｅｎｓｈｅｌｌ   release\tnotes "}, Private{})
	if len(acc) != 1 || acc[0] != "openshell release notes" {
		t.Fatalf("accepted %q", acc)
	}
}

// The page's own resource (pageref: the owner, repo and number of the
// GitHub item a run started on) is private: a query naming the owner or
// repo, or repeating the number, is refused, even in lower case where the
// name rules would not see a name.
func TestCheck_ResourceIsPrivate(t *testing.T) {
	p := Private{Resource: []string{"acme", "secret-widgets"}, ResourceNumber: 123}
	cases := []struct {
		query, reason string
	}{
		{"acme widgets roadmap", ReasonPrivateName},
		{"ACME release cadence", ReasonPrivateName},
		{"secret-widgets design", ReasonPrivateName},
		{"secret widgets design", ReasonPrivateName},
		{"acme/secret-widgets readme", ReasonPrivateName},
		{"pull request 123 review", ReasonIssueKey},
		{"fix in #123", ReasonIssueKey},
		{"123", ReasonIssueKey},
		{"what changed in 123.", ReasonIssueKey},
		{"release 123.4 notes", ""},
		// not the resource
		{"secret sharing in go", ""},
		{"widgets in gtk", ""},
		{"acmeco pricing", ""},
		{"go 1.123 release notes", ""},
		{"top 1234 libraries", ""},
		{"kubernetes pod eviction", ""},
	}
	for _, c := range cases {
		acc, rej := Check([]string{c.query}, p)
		got := ""
		if len(rej) == 1 {
			got = rej[0].Reason
		}
		if got != c.reason || (c.reason == "" && len(acc) != 1) {
			t.Errorf("Check(%q) reason %q accepted %q, want %q", c.query, got, acc, c.reason)
		}
	}
	// A resource name the owner listed as public passes, as other names do.
	p.PublicNames = []string{"acme"}
	if acc, _ := Check([]string{"acme release cadence"}, p); len(acc) != 1 {
		t.Errorf("a public owner name was refused")
	}
	// A public phrase clears a resource name only when one occurrence of it
	// spans the whole name: partial phrases, even several, never do.
	p = Private{Resource: []string{"acme", "secret-widgets"}}
	cover := []struct {
		public []string
		query  string
		ok     bool
	}{
		{[]string{"secret", "widgets"}, "secret widgets design", false},
		{[]string{"secret"}, "secret widgets design", false},
		{[]string{"big secret"}, "big secret widgets", false},
		{[]string{"widgets plus"}, "secret widgets plus", false},
		{[]string{"secret widgets"}, "secret widgets design", true},
		{[]string{"acme widgets"}, "acme widgets roadmap", true},
		{[]string{"big acme"}, "roadmap big acme", true},
		{[]string{"acme"}, "release cadence acme", true},
		{[]string{"acme corp"}, "acme corp pricing", true},
		{[]string{"acme corp"}, "acme pricing", false},
		{nil, "roadmap for acme", false},
		// Ten words fill the word slice to its capacity, so a scan that
		// runs past the last word fails instead of reading empty words.
		{nil, "one two three four five six seven eight nine ten", true},
		{[]string{"acme corp"}, "one two three four five six seven eight nine acme", false},
	}
	for _, c := range cover {
		p.PublicNames = c.public
		if acc, _ := Check([]string{c.query}, p); (len(acc) == 1) != c.ok {
			t.Errorf("public %q: Check(%q) accepted %v, want %v", c.public, c.query, acc, c.ok)
		}
	}
	// No resource: nothing changes.
	if acc, _ := Check([]string{"acme widgets 123 step 0"}, Private{}); len(acc) != 1 {
		t.Errorf("a query was refused without a resource")
	}
}

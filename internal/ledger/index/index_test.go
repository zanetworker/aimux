package index

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

var day = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

func yes() *bool { v := true; return &v }

// sample is a small ledger with every case the index has to settle: a session and its subagent, model calls that
// ask for tools, the proxy's record of each tool, what the harness reported about two of them (one with a record,
// one without), a witness from the MCP proxy that knows no session, and a call with no session at all.
func sample() []ledger.Line {
	at := func(s int) time.Time { return day.Add(time.Duration(s) * time.Second) }
	proxy := func(seq uint64, l ledger.Line) ledger.Line {
		l.Schema, l.Writer, l.Seq, l.Learned = ledger.Schema, "model-proxy", seq, ledger.LearnedSeen
		return l
	}
	other := func(writer string, seq uint64, l ledger.Line) ledger.Line {
		l.Schema, l.Writer, l.Seq = ledger.Schema, writer, seq
		return l
	}
	return []ledger.Line{
		proxy(1, ledger.Line{At: at(0), Kind: ledger.KindSession, Session: "s1", Harness: "claude-code", HarnessVersion: "2.1.332", Place: ledger.PlaceHost}),
		proxy(2, ledger.Line{At: at(1), Kind: ledger.KindModelCall, Session: "s1", Agent: ledger.AgentRoot, Turn: "1", Call: "m1", Engine: "anthropic", RequestModel: "claude-sonnet-5-5", ResponseModel: "claude-sonnet-5-5", InputTokens: 100, CacheRead: 60, OutputTokens: 10, DurationMs: 900, Outcome: ledger.OutcomeOK, Asks: []string{"t1", "t2", "t9"}, Reasoned: yes(), Request: "req_1"}),
		proxy(3, ledger.Line{At: at(5), Kind: ledger.KindToolCall, Session: "s1", Agent: ledger.AgentRoot, Turn: "1", Call: "t1", EventID: "t1:returned", ToolName: "Bash", Outcome: ledger.OutcomeOK}),
		proxy(4, ledger.Line{At: at(5), Kind: ledger.KindToolCall, Session: "s1", Agent: ledger.AgentRoot, Turn: "1", Call: "t2", EventID: "t2:returned", ToolName: "search", ToolServer: "slack", Outcome: ledger.OutcomeError}),
		proxy(5, ledger.Line{At: at(6), Kind: ledger.KindModelCall, Session: "s1", Agent: ledger.AgentRoot, Turn: "1", Call: "m2", Engine: "anthropic", RequestModel: "claude-sonnet-5-5", InputTokens: 200, OutputTokens: 20, DurationMs: 700, Outcome: ledger.OutcomeOK, Asks: []string{"t3"}}),
		proxy(6, ledger.Line{At: at(7), Kind: ledger.KindAgent, Session: "s1", Agent: "a1", AgentParent: ledger.AgentRoot}),
		proxy(7, ledger.Line{At: at(8), Kind: ledger.KindModelCall, Session: "s1", Agent: "a1", Side: true, Turn: "1", Call: "m3", Engine: "codex", RequestModel: "codex:gpt-6.2-sol", InputTokens: 50, OutputTokens: 5, Outcome: ledger.OutcomeOK, Asks: []string{"t4"}}),
		proxy(8, ledger.Line{At: at(9), Kind: ledger.KindToolCall, Session: "s1", Agent: "a1", Turn: "1", Call: "t4", EventID: "t4:returned", ToolName: "Read", Outcome: ledger.OutcomeOK}),
		proxy(9, ledger.Line{At: at(10), Kind: ledger.KindToolCall, Session: "s1", Agent: ledger.AgentRoot, Turn: "1", Call: "t3", EventID: "t3:returned", ToolName: "Agent", Outcome: ledger.OutcomeOK}),
		// A model call with no session: counted nowhere, reported as such.
		proxy(10, ledger.Line{At: at(11), Kind: ledger.KindModelCall, Call: "m4", Engine: "anthropic", InputTokens: 7, Outcome: ledger.OutcomeOK}),
		// What the harness reported: a duration for t1, the subagent's kind, and a call nothing recorded.
		other("collector", 1, ledger.Line{At: at(5), Kind: ledger.KindToolCall, Secondary: true, Learned: ledger.LearnedReported, Session: "s1", Call: "t1", DurationMs: 4200, PromptID: "p-1"}),
		other("collector", 2, ledger.Line{At: at(7), Kind: ledger.KindAgent, Learned: ledger.LearnedReported, Session: "s1", Agent: "a1", AgentType: "general-purpose"}),
		other("collector", 3, ledger.Line{At: at(12), Kind: ledger.KindToolCall, Secondary: true, Learned: ledger.LearnedReported, Session: "s1", Call: "t-orphan", ToolName: "Bash", DurationMs: 5}),
		// The MCP proxy saw t2 pass and one call no harness line names; it knows no session.
		other("mcp-proxy", 1, ledger.Line{At: at(5), Kind: ledger.KindToolCall, Secondary: true, Call: "t2", ToolName: "search", ToolServer: "slack", DurationMs: 310}),
		other("mcp-proxy", 2, ledger.Line{At: at(13), Kind: ledger.KindToolCall, Secondary: true, Call: "t-witness", ToolName: "search", ToolServer: "slack", DurationMs: 12}),
		other("mcp-proxy", 3, ledger.Line{At: at(14), Kind: ledger.KindToolCall, Secondary: true, ToolName: "search"}), // no call id: unmatched
	}
}

func appendLines(t testing.TB, dir string, lines ...ledger.Line) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]*os.File{}
	for _, l := range lines {
		f := files[l.Writer]
		if f == nil {
			var err error
			f, err = os.OpenFile(filepath.Join(dir, l.Writer+".jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // G304: the test's temp folder
			if err != nil {
				t.Fatal(err)
			}
			files[l.Writer] = f
			defer func() { _ = f.Close() }()
		}
		raw, _ := json.Marshal(l)
		if _, err := f.Write(append(raw, '\n')); err != nil {
			t.Fatal(err)
		}
	}
}

func open(t testing.TB, dir string) *Index {
	t.Helper()
	ix, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	return ix
}

// dump is every row of every table and view a reader uses, as text, in a fixed order.
func dump(t testing.TB, ix *Index) string {
	t.Helper()
	var out strings.Builder
	for _, q := range []string{
		"SELECT * FROM sessions ORDER BY id",
		"SELECT * FROM agents ORDER BY session, agent",
		"SELECT * FROM facts ORDER BY writer, seq",
		"SELECT * FROM model_calls ORDER BY writer, seq",
		"SELECT * FROM tool_calls ORDER BY session, k",
		"SELECT * FROM tool_reports ORDER BY session, k",
	} {
		rows, err := ix.DB().Query(q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		cols, _ := rows.Columns()
		fmt.Fprintf(&out, "-- %s\n", q)
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for i, c := range cols {
				fmt.Fprintf(&out, "%s=%v ", c, vals[i])
			}
			out.WriteString("\n")
		}
		_ = rows.Close()
	}
	return out.String()
}

func one[T any](t testing.TB, ix *Index, q string, args ...any) T {
	t.Helper()
	var v T
	if err := ix.DB().QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

func TestIndex_HoldsWhatCountHolds(t *testing.T) {
	dir := t.TempDir()
	appendLines(t, dir, sample()...)
	ix := open(t, dir)
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	counted := ledger.Count(sample())
	var wantTools, wantModels []string
	lent := map[string]int64{}
	for _, l := range counted.Lines {
		switch l.Kind {
		case ledger.KindToolCall:
			wantTools = append(wantTools, l.Session+"/"+l.Call)
			lent[l.Session+"/"+l.Call] = l.DurationMs
		case ledger.KindModelCall:
			wantModels = append(wantModels, l.Call)
		}
	}
	slices.Sort(wantTools)
	slices.Sort(wantModels)

	var gotTools, gotModels []string
	rows, err := ix.DB().Query("SELECT session, call, duration_ms FROM tool_calls ORDER BY session, call")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s, c string
		var d int64
		_ = rows.Scan(&s, &c, &d)
		gotTools = append(gotTools, s+"/"+c)
		if d != lent[s+"/"+c] {
			t.Errorf("tool %s/%s: duration %d, Count says %d", s, c, d, lent[s+"/"+c])
		}
	}
	_ = rows.Close()
	rows, _ = ix.DB().Query("SELECT call FROM model_calls WHERE session != '' ORDER BY call")
	for rows.Next() {
		var c string
		_ = rows.Scan(&c)
		gotModels = append(gotModels, c)
	}
	_ = rows.Close()
	if !slices.Equal(gotTools, wantTools) || !slices.Equal(gotModels, wantModels) {
		t.Fatalf("tools %v, Count says %v\nmodels %v, Count says %v", gotTools, wantTools, gotModels, wantModels)
	}

	// The facts a reader asks for, each one query.
	if got := one[string](t, ix, "SELECT asked_by FROM tool_calls WHERE call='t4'"); got != "m3" {
		t.Errorf("t4 asked by %q, want m3", got)
	}
	if got := one[string](t, ix, "SELECT harness||' '||harness_version||' '||place FROM sessions WHERE id='s1'"); got != "claude-code 2.1.332 host" {
		t.Errorf("session: %q", got)
	}
	if got := one[string](t, ix, "SELECT parent||' '||type FROM agents WHERE session='s1' AND agent='a1'"); got != "root general-purpose" {
		t.Errorf("agent: %q, want what the proxy saw and the harness reported together", got)
	}
	if got := one[string](t, ix, "SELECT group_concat(call) FROM tool_reports"); got != "t-orphan" {
		t.Errorf("reports with no record: %q", got)
	}
	// Asked for and never returned: in a model call's asks, with no tool call of its own.
	if got := one[string](t, ix, "SELECT group_concat(call) FROM asks a WHERE NOT EXISTS (SELECT 1 FROM tool_calls t WHERE t.session=a.session AND t.call=a.call)"); got != "t9" {
		t.Errorf("not returned: %q, want t9", got)
	}
	if got := one[int](t, ix, "SELECT reasoned FROM model_calls WHERE call='m1'"); got != 1 {
		t.Errorf("m1 reasoned = %d", got)
	}
	if got := one[sql.NullInt64](t, ix, "SELECT reasoned FROM model_calls WHERE call='m2'"); got.Valid {
		t.Errorf("m2 reasoned = %v, want unknown", got)
	}
	if st := ix.Stats(); st.Unmatched != 1 || st.Torn != 0 || st.Files != 3 {
		t.Errorf("stats %+v, want one line with no call id set apart", st)
	}
}

// An index that followed the files as they grew, in any order of arrival, equals one built from the finished
// files; and the database can be deleted at any time.
func TestIndex_GrownEqualsRebuilt(t *testing.T) {
	lines := sample()
	whole := t.TempDir()
	appendLines(t, whole, lines...)
	ix := open(t, whole)
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	want := dump(t, ix)

	// Line by line; then with each writer's lines arriving in the other order (the collector first).
	for name, order := range map[string][]ledger.Line{"as written": lines, "reports first": append(slices.Clone(lines[10:]), lines[:10]...)} {
		dir := t.TempDir()
		grown := open(t, dir)
		for _, l := range order {
			appendLines(t, dir, l)
			if err := grown.Refresh(); err != nil {
				t.Fatal(err)
			}
		}
		if got := dump(t, grown); got != want {
			t.Errorf("%s: grown differs from rebuilt\n--- grown\n%s--- rebuilt\n%s", name, got, want)
		}
	}

	// A second refresh adds nothing; deleting the database loses nothing.
	if err := ix.Refresh(); err != nil || dump(t, ix) != want {
		t.Fatalf("a second refresh changed the index (err %v)", err)
	}
	// The index stays open here, as another process would have it, and a line the files do not hold is put in:
	// a rebuild empties it under its lock and leaves exactly what the files say.
	if _, err := ix.DB().Exec("INSERT INTO asks (session, call, model_call, at) VALUES ('s1', 'stray', 'm0', 0)"); err != nil {
		t.Fatal(err)
	}
	if err := Rebuild(whole); err != nil {
		t.Fatal(err)
	}
	if got := dump(t, ix); got != want || one[int](t, ix, "SELECT count(*) FROM asks WHERE call='stray'") != 0 {
		t.Errorf("the handle that stayed open sees, after a rebuild:\n%s\nwant\n%s", got, want)
	}
	again := open(t, whole)
	if got := dump(t, again); got != want {
		t.Errorf("after a rebuild:\n%s\nwant\n%s", got, want)
	}
}

func TestIndex_FactsThatChange(t *testing.T) {
	dir := t.TempDir()
	base := ledger.Line{Schema: ledger.Schema, Writer: "model-proxy", Kind: ledger.KindSession, Session: "s1", Harness: "claude-code"}
	v1, v2 := base, base
	v1.Seq, v1.At, v1.HarnessVersion = 1, day, "2.1.332"
	v2.Seq, v2.At, v2.HarnessVersion = 2, day.Add(time.Hour), "2.1.340"
	// The newer fact arrives first: the row still ends at the newer value, and keeps when the session was first seen.
	appendLines(t, dir, v2)
	ix := open(t, dir)
	_ = ix.Refresh()
	appendLines(t, dir, v1)
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got := one[string](t, ix, "SELECT harness_version FROM sessions WHERE id='s1'"); got != "2.1.340" {
		t.Errorf("version %q, want the later fact", got)
	}
	// What was true at the time of a call is still there to ask: the last fact said before it.
	asOf := "SELECT harness_version FROM facts WHERE session='s1' AND kind='session' AND at <= ? ORDER BY at DESC LIMIT 1"
	if got := one[string](t, ix, asOf, day.Add(time.Minute).UnixMilli()); got != "2.1.332" {
		t.Errorf("version a minute in: %q, want the first", got)
	}
	if first, last := one[int64](t, ix, "SELECT first_at FROM sessions"), one[int64](t, ix, "SELECT last_at FROM sessions"); first != day.UnixMilli() || last != day.Add(time.Hour).UnixMilli() {
		t.Errorf("first %d last %d", first, last)
	}
}

func TestIndex_TornLinesAndReplacedFiles(t *testing.T) {
	dir := t.TempDir()
	lines := sample()
	appendLines(t, dir, lines[:3]...)
	path := filepath.Join(dir, "model-proxy.jsonl")
	whole, _ := json.Marshal(lines[3])
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // G304: the test's temp folder
	_, _ = f.Write(whole[:len(whole)/2])                      // half a line, as a reader may find it mid-write
	ix := open(t, dir)
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if n := one[int](t, ix, "SELECT count(*) FROM tool_calls"); n != 1 {
		t.Fatalf("%d tool calls with a line half written, want 1", n)
	}
	_, _ = f.Write(append(whole[len(whole)/2:], '\n'))
	_ = f.Close()
	_ = ix.Refresh()
	if n := one[int](t, ix, "SELECT count(*) FROM tool_calls"); n != 2 || ix.Stats().Torn != 0 {
		t.Fatalf("%d tool calls once the line was whole (torn %d), want 2 and none torn", n, ix.Stats().Torn)
	}
	// A whole line that is not JSON, and one of another schema, are counted and skipped.
	f, _ = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // G304: the test's temp folder
	_, _ = f.WriteString("{not json\n{\"schema\":\"aimux.ledger/99\"}\n")
	_ = f.Close()
	_ = ix.Refresh()
	if st := ix.Stats(); st.Torn != 1 || st.Skipped != 1 {
		t.Errorf("stats %+v, want one torn and one skipped", st)
	}

	// The file is replaced by a shorter one: its old rows go.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	appendLines(t, dir, lines[0])
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if n := one[int](t, ix, "SELECT count(*) FROM tool_calls") + one[int](t, ix, "SELECT count(*) FROM model_calls"); n != 0 {
		t.Errorf("%d call rows after the file was replaced by one holding a session line only", n)
	}
	// Replaced by one of the same length or longer with other content: also noticed.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	appendLines(t, dir, lines[1], lines[2])
	_ = ix.Refresh()
	if n := one[int](t, ix, "SELECT count(*) FROM sessions WHERE harness_version != ''"); n != 0 {
		t.Errorf("the replaced file's session facts are still in the index")
	}
}

func TestIndex_TwoProcessesRefreshAtOnce(t *testing.T) {
	dir := t.TempDir()
	var lines []ledger.Line
	for i := range 400 {
		lines = append(lines, ledger.Line{Schema: ledger.Schema, Writer: "model-proxy", Seq: uint64(i + 1), At: day.Add(time.Duration(i) * time.Second), Kind: ledger.KindModelCall, Session: "s1", Call: fmt.Sprint("m", i), InputTokens: 1})
	}
	appendLines(t, dir, lines[:200]...)
	// Separate handles, as separate processes have.
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ix, err := Open(dir)
			if err != nil {
				errs <- err
				return
			}
			defer func() { _ = ix.Close() }()
			for range 5 {
				if err := ix.Refresh(); err != nil {
					errs <- err
				}
			}
		}()
	}
	appendLines(t, dir, lines[200:]...)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	ix := open(t, dir)
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if n, sum := one[int](t, ix, "SELECT count(*) FROM model_calls"), one[int](t, ix, "SELECT sum(input_tokens) FROM model_calls"); n != 400 || sum != 400 {
		t.Fatalf("%d rows, %d tokens; want 400 of each", n, sum)
	}
	if st := ix.Stats(); st.Missing != 0 {
		t.Errorf("missing %d", st.Missing)
	}
}

func TestIndex_OldSchemaIsRebuilt(t *testing.T) {
	dir := t.TempDir()
	appendLines(t, dir, sample()...)
	ix := open(t, dir)
	_ = ix.Refresh()
	want := dump(t, ix)
	if _, err := ix.DB().Exec("UPDATE meta SET value='0' WHERE key='schema'"); err != nil {
		t.Fatal(err)
	}
	_ = ix.Close()
	again := open(t, dir)
	if err := again.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got := dump(t, again); got != want {
		t.Errorf("an index of another version was not rebuilt")
	}
	// No ledger folder yet: an index that holds nothing, and no error.
	empty := open(t, filepath.Join(t.TempDir(), "none"))
	if err := empty.Refresh(); err != nil || empty.Stats().Files != 0 {
		t.Errorf("no folder: err %v, stats %+v", err, empty.Stats())
	}
}

// A year of one busy owner: two million lines. Run with AIMUX_INDEX_YEAR=1; the figures are in the plan's record.
func TestIndex_AYear(t *testing.T) {
	if os.Getenv("AIMUX_INDEX_YEAR") == "" {
		t.Skip("set AIMUX_INDEX_YEAR=1 to run (writes about 600 MB and takes minutes)")
	}
	dir := t.TempDir()
	const total = 2_000_000
	f, err := os.Create(filepath.Join(dir, "model-proxy.jsonl")) //nolint:gosec // G304: the test's temp folder
	if err != nil {
		t.Fatal(err)
	}
	start := day.AddDate(-1, 0, 0)
	step := 365 * 24 * time.Hour / total
	var seq uint64
	write := func(l ledger.Line) {
		seq++
		l.Schema, l.Writer, l.Seq, l.Learned, l.At = ledger.Schema, "model-proxy", seq, ledger.LearnedSeen, start.Add(time.Duration(seq)*step) //nolint:gosec // G115: at most two million
		raw, _ := json.Marshal(l)
		_, _ = f.Write(append(raw, '\n'))
	}
	for seq < total {
		s := fmt.Sprintf("session-%06d", seq/400)
		c := fmt.Sprintf("toolu_%09d", seq)
		write(ledger.Line{Kind: ledger.KindModelCall, Session: s, Agent: ledger.AgentRoot, Turn: "1", Call: "call_" + c, Engine: "anthropic", RequestModel: "claude-sonnet-5-5", InputTokens: 90000, CacheRead: 80000, OutputTokens: 400, DurationMs: 3000, Outcome: ledger.OutcomeOK, Asks: []string{c}})
		write(ledger.Line{Kind: ledger.KindToolCall, Session: s, Agent: ledger.AgentRoot, Turn: "1", Call: c, EventID: c + ":returned", ToolName: "Bash", Outcome: ledger.OutcomeOK})
	}
	_ = f.Close()
	ix := open(t, dir)
	began := time.Now()
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	t.Logf("full build of %d lines: %s", total, time.Since(began).Round(time.Millisecond))

	appendLines(t, dir, ledger.Line{Schema: ledger.Schema, Writer: "model-proxy", Seq: seq + 1, At: day, Kind: ledger.KindModelCall, Session: "s-new", Call: "m-new", InputTokens: 1})
	began = time.Now()
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	refresh := time.Since(began)
	began = time.Now()
	n := one[int](t, ix, "SELECT count(*) FROM tool_calls WHERE at >= ?", day.Add(-24*time.Hour).UnixMilli())
	sum := one[int](t, ix, "SELECT sum(input_tokens) FROM model_calls WHERE at >= ?", day.Add(-24*time.Hour).UnixMilli())
	query := time.Since(began)
	t.Logf("refresh after one line: %s; the last day (%d tool calls, %d tokens): %s", refresh, n, sum, query)
	if refresh > 50*time.Millisecond || query > 50*time.Millisecond {
		t.Errorf("over the 50 ms budget: refresh %s, query %s", refresh, query)
	}
}

// The index keeps a call's one-hour cache writes apart from an unknown mix (NULL), and whether its usage is partial.
func TestIndex_CacheWriteLifetimeAndPartial(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger")
	zero, nine := int64(0), int64(900)
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	base := ledger.Line{Schema: ledger.Schema, Writer: "model-proxy", Kind: ledger.KindModelCall, Session: "s", At: at, CacheWrite: 1000, Outcome: ledger.OutcomeOK}
	split, five, unknown := base, base, base
	split.Seq, split.Call, split.CacheWrite1h = 1, "a", &nine
	five.Seq, five.Call, five.CacheWrite1h = 2, "b", &zero
	unknown.Seq, unknown.Call, unknown.Partial = 3, "c", true
	appendLines(t, dir, split, five, unknown)
	ix := open(t, dir)
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	rows, err := ix.DB().Query(`SELECT call, cache_write_1h_tokens, partial FROM model_calls ORDER BY call`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var call string
		var oneHour sql.NullInt64
		var partial bool
		if err := rows.Scan(&call, &oneHour, &partial); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%s:%v:%d:%v", call, oneHour.Valid, oneHour.Int64, partial))
	}
	if want := []string{"a:true:900:false", "b:true:0:false", "c:false:0:true"}; !slices.Equal(got, want) {
		t.Fatalf("rows %v; want %v", got, want)
	}
}

// The index keeps a call's request size, its images and its upload time, NULL when the upload was not measured.
func TestIndex_RequestSizeAndUpload(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger")
	upload := int64(19000)
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	base := ledger.Line{Schema: ledger.Schema, Writer: "model-proxy", Kind: ledger.KindModelCall, Session: "s", At: at, Outcome: ledger.OutcomeOK}
	timed, untimed, small := base, base, base
	timed.Seq, timed.Call, timed.RequestBytes, timed.RequestSentBytes, timed.Images, timed.UploadMillis = 1, "a", 50_000_000, 36_000_000, 178, &upload
	untimed.Seq, untimed.Call, untimed.RequestBytes, untimed.Images = 2, "b", 40_000, 1
	small.Seq, small.Call = 3, "c"
	appendLines(t, dir, timed, untimed, small)
	ix := open(t, dir)
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	rows, err := ix.DB().Query(`SELECT call, request_bytes, sent_bytes, images, upload_ms FROM model_calls ORDER BY call`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var call string
		var size, sent, images int64
		var ms sql.NullInt64
		if err := rows.Scan(&call, &size, &sent, &images, &ms); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%s:%d:%d:%d:%v:%d", call, size, sent, images, ms.Valid, ms.Int64))
	}
	if want := []string{"a:50000000:36000000:178:true:19000", "b:40000:0:1:false:0", "c:0:0:0:false:0"}; !slices.Equal(got, want) {
		t.Fatalf("rows %v; want %v", got, want)
	}
}

// The index keeps how a large request went out; empty for one with nothing to say.
func TestIndex_Compression(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger")
	at := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	base := ledger.Line{Schema: ledger.Schema, Writer: "model-proxy", Kind: ledger.KindModelCall, Session: "s", At: at, Outcome: ledger.OutcomeOK}
	a, b, c := base, base, base
	a.Seq, a.Call, a.Compression = 1, "a", "compressed"
	b.Seq, b.Call, b.Compression = 2, "b", "retried_plain"
	c.Seq, c.Call = 3, "c"
	appendLines(t, dir, a, b, c)
	ix := open(t, dir)
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	rows, err := ix.DB().Query(`SELECT call, compression FROM model_calls ORDER BY call`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var call, compression string
		if err := rows.Scan(&call, &compression); err != nil {
			t.Fatal(err)
		}
		got = append(got, call+":"+compression)
	}
	if want := []string{"a:compressed", "b:retried_plain", "c:"}; !slices.Equal(got, want) {
		t.Fatalf("rows %v; want %v", got, want)
	}
}

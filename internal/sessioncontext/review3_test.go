package sessioncontext

import (
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/history"
)

// No recap is attached, whatever its source or freshness: generated and
// written summaries can carry code or a secret cut in half. Only the
// exchanges go.
func TestExtract_NeverAttachesARecap(t *testing.T) {
	tr := newTranscript(t)
	tr.user("q").reply("a", "")
	path, at := tr.write(), tr.at
	for name, s := range map[string]history.Session{
		"owner":        {ID: "s1", FilePath: path, LastActive: at, Description: "RECAP-MARKER", DescriptionBy: "owner"},
		"model":        {ID: "s1", FilePath: path, LastActive: at, Description: "RECAP-MARKER", DescriptionBy: "model", DescribedAt: at.Format(time.RFC3339)},
		"away summary": {ID: "s1", FilePath: path, LastActive: at, AwaySummary: "RECAP-MARKER", AwaySummaryAt: at},
	} {
		got, err := extractOf(t, s)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(got, "RECAP-MARKER") || strings.Contains(got, "Recap") {
			t.Errorf("%s: recap attached:\n%s", name, got)
		}
	}
}

package cmd

import (
	"strings"
	"testing"
)

// --vertex is name=project/location, once per name, never a name a Messages upstream already has.
func TestParseVertexEngines(t *testing.T) {
	got, err := parseVertexEngines([]string{"corp=my-corp-ai-123/global", "eu-corp=my-corp-ai-123/eu"}, nil)
	if err != nil || len(got) != 2 || got[0] != (vertexEngine{"corp", "my-corp-ai-123", "global"}) || got[1].location != "eu" {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, bad := range [][]string{{"corp"}, {"corp=my-corp-ai-123"}, {"=p/global"}, {"corp=/global"}, {"corp=p/"},
		{"corp=my-corp-ai-123/global", "corp=other-project-1/us"}} {
		if _, err := parseVertexEngines(bad, nil); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
	if _, err := parseVertexEngines([]string{"enmaas=my-corp-ai-123/global"}, []messagesUpstream{{name: "enmaas"}}); err == nil {
		t.Error("a name a Messages upstream has was taken")
	}
}

// A starting proxy says where each Vertex engine's calls go, as it does for the others.
func TestServeEngineLines_Vertex(t *testing.T) {
	lines := strings.Join(serveEngineLines(true, nil, []vertexEngine{{"corp", "my-corp-ai-123", "global"}}), "\n")
	if !strings.Contains(lines, "corp") || !strings.Contains(lines, "Google Vertex AI, project my-corp-ai-123, global") || !strings.Contains(lines, "Google login") {
		t.Errorf("lines:\n%s", lines)
	}
}

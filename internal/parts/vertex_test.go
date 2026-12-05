package parts

import (
	"slices"
	"strings"
	"testing"
)

// parseProxy reads an inference-proxy section with the given engines block.
func parseProxy(t *testing.T, engines string) (Settings, PartSettings) {
	t.Helper()
	s, err := Parse([]byte("parts:\n  inference-proxy:\n    enabled: true\n    engines:\n" + engines))
	if err != nil {
		t.Fatal(err)
	}
	return s, s.Parts["inference-proxy"]
}

// A Vertex engine names the Google Cloud project and location that pay for it, and nothing that a Messages
// engine has: the proxy builds every request to Google itself, with the Mac's Google login.
func TestVertexEngine(t *testing.T) {
	s, p := parseProxy(t, "      corp:\n        type: vertex\n        project: my-corp-ai-123\n        location: global\n")
	if probs := s.Validate(); len(probs) != 0 {
		t.Fatalf("problems: %+v", probs)
	}
	v := p.Engine("corp")
	if v.Type != TypeVertex || v.Auth != AuthGoogle || v.Project != "my-corp-ai-123" || v.Location != "global" || !v.On || v.Key != nil || v.KeyItem != "" {
		t.Errorf("view %+v", v)
	}
	// It reaches the proxy as --vertex name=project/location, never as a Messages upstream.
	if args := p.ProxyArgs(); !slices.Contains(args, "corp=my-corp-ai-123/global") || slices.Contains(args, "--messages-upstream") {
		t.Errorf("args %q", args)
	}
	for _, loc := range []string{"us", "eu", "us-east5", "europe-west1"} {
		s, _ := parseProxy(t, "      corp:\n        type: vertex\n        project: my-corp-ai-123\n        location: "+loc+"\n")
		if probs := s.Validate(); len(probs) != 0 {
			t.Errorf("location %s: %+v", loc, probs)
		}
	}
}

// What a Vertex engine cannot be is said at the line, never repeating a value.
func TestVertexEngine_Problems(t *testing.T) {
	for name, c := range map[string]struct{ engine, path string }{
		"no project":    {"        type: vertex\n        location: global\n", "parts.inference-proxy.engines.corp.project"},
		"bad project":   {"        type: vertex\n        project: My_Project\n        location: global\n", "parts.inference-proxy.engines.corp.project"},
		"no location":   {"        type: vertex\n        project: my-corp-ai-123\n", "parts.inference-proxy.engines.corp.location"},
		"bad location":  {"        type: vertex\n        project: my-corp-ai-123\n        location: Global!\n", "parts.inference-proxy.engines.corp.location"},
		"a url":         {"        type: vertex\n        project: my-corp-ai-123\n        location: global\n        url: https://x.example\n", "parts.inference-proxy.engines.corp.url"},
		"a key":         {"        type: vertex\n        project: my-corp-ai-123\n        location: global\n        key: {env: {name: K}}\n", "parts.inference-proxy.engines.corp.key"},
		"another auth":  {"        type: vertex\n        project: my-corp-ai-123\n        location: global\n        auth: key\n", "parts.inference-proxy.engines.corp.auth"},
		"messages+proj": {"        type: messages\n        url: https://x.example\n        project: my-corp-ai-123\n", "parts.inference-proxy.engines.corp.project"},
	} {
		s, _ := parseProxy(t, "      corp:\n"+c.engine)
		probs := s.Validate()
		at := slices.IndexFunc(probs, func(p Problem) bool { return p.Path == c.path })
		if at < 0 {
			t.Errorf("%s: no problem at %s: %+v", name, c.path, probs)
			continue
		}
		if strings.Contains(probs[at].Message, "My_Project") || strings.Contains(probs[at].Message, "Global!") {
			t.Errorf("%s: the message repeats a value: %s", name, probs[at].Message)
		}
	}
}

// A Messages engine that happens to be named vertex stays what it is.
func TestVertexEngine_NameIsNotType(t *testing.T) {
	s, p := parseProxy(t, "      vertex:\n        type: messages\n        url: https://gateway.example\n")
	if probs := s.Validate(); len(probs) != 0 {
		t.Fatalf("problems: %+v", probs)
	}
	if v := p.Engine("vertex"); v.Type != TypeMessages || v.URL != "https://gateway.example" || !slices.Contains(p.ProxyArgs(), "vertex=https://gateway.example") {
		t.Errorf("view %+v, args %q", v, p.ProxyArgs())
	}
}

// The job gains the engine's flag from the settings, keeps it in a fixed order, and loses it when the settings
// no longer list the engine; an argument written another way is the same argument.
func TestVertexEngine_JobArgs(t *testing.T) {
	service := MustService("model-proxy")
	job := append(append([]string{"/x/aimux"}, service.Serve...), "--anthropic")
	_, p := parseProxy(t, "      anthropic: {}\n      corp:\n        type: vertex\n        project: my-corp-ai-123\n        location: global\n")
	wanted, err := WantedArgs(service, job, p)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(wanted, "--vertex"); i < 0 || wanted[i+1] != "corp=my-corp-ai-123/global" {
		t.Fatalf("wanted %q", wanted)
	}
	joined := append(append([]string{"/x/aimux"}, service.Serve...), "--vertex=corp=my-corp-ai-123/global", "--anthropic")
	if !SameArgs(service, wanted, joined) {
		t.Errorf("%q and %q differ", wanted, joined)
	}
	_, without := parseProxy(t, "      anthropic: {}\n")
	if dropped, _ := WantedArgs(service, wanted, without); slices.Contains(dropped, "--vertex") {
		t.Errorf("after the engine left the file: %q", dropped)
	}
	if _, err := WantedArgs(service, append(slices.Clone(job), "--vertex", "corp"), p); err == nil {
		t.Error("a --vertex that is not name=project/location was taken")
	}
	_ = strings.Join
}

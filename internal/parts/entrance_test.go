package parts

import (
	"slices"
	"strings"
	"testing"
)

const entranceOn = "parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n    sandbox_entrance: true\n"

// sandbox_entrance: true starts the proxy with its sandbox entrance, which needs the Anthropic engine.
func TestSettings_SandboxEntrance(t *testing.T) {
	s, err := Parse([]byte(entranceOn))
	if err != nil || len(s.Validate()) != 0 {
		t.Fatalf("%v %v", err, s.Validate())
	}
	p := s.Parts["inference-proxy"]
	if p.SandboxEntrance == nil || !*p.SandboxEntrance {
		t.Fatalf("sandbox_entrance = %v", p.SandboxEntrance)
	}
	if args := p.ProxyArgs(); !slices.Contains(args, "--sandbox-entrance") || !slices.Contains(args, "--anthropic") {
		t.Errorf("args %q", args)
	}
	off, _ := Parse([]byte(strings.Replace(entranceOn, "sandbox_entrance: true", "sandbox_entrance: false", 1)))
	if args := off.Parts["inference-proxy"].ProxyArgs(); slices.Contains(args, "--sandbox-entrance") {
		t.Errorf("off: args %q", args)
	}
}

// A value that is not true or false, the entrance without the Anthropic engine, and the setting on another part
// are problems that name the line.
func TestSettings_SandboxEntranceProblems(t *testing.T) {
	for name, c := range map[string]struct{ yaml, where, says string }{
		"not a boolean":     {strings.Replace(entranceOn, "sandbox_entrance: true", "sandbox_entrance: yes please", 1), "parts.inference-proxy.sandbox_entrance", "true or false"},
		"without anthropic": {"parts:\n  inference-proxy:\n    enabled: true\n    sandbox_entrance: true\n", "parts.inference-proxy.sandbox_entrance", "anthropic"},
		"on another part":   {"parts:\n  collector:\n    enabled: true\n    sandbox_entrance: true\n", "parts.collector.sandbox_entrance", "not a setting of this part"},
	} {
		s, err := Parse([]byte(c.yaml))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		problems := s.Validate()
		if len(problems) != 1 || !strings.Contains(problems[0].String(), c.where) || !strings.Contains(problems[0].String(), c.says) {
			t.Errorf("%s: problems %v", name, problems)
		}
	}
}

// The job follows the setting: stated true adds the flag, stated false takes it away, left out keeps what the
// job has.
func TestWantedArgs_SandboxEntrance(t *testing.T) {
	proxy := MustService("model-proxy")
	base := []string{"/p/aimux", "model", "proxy", "serve", "--anthropic"}
	with := append(slices.Clone(base), "--sandbox-entrance")
	engines := "parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      anthropic: {}\n"
	for name, c := range map[string]struct {
		current []string
		yaml    string
		want    []string
	}{
		"turned on":       {base, engines + "    sandbox_entrance: true\n", with},
		"turned off":      {with, engines + "    sandbox_entrance: false\n", base},
		"left out: kept":  {with, engines, with},
		"left out: none":  {base, engines, base},
		"--x=true parsed": {append(slices.Clone(base), "--sandbox-entrance=true"), engines, with},
	} {
		got, err := WantedArgs(proxy, c.current, proxySettings(t, c.yaml))
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s:\ngot  %q, %v\nwant %q", name, got, err, c.want)
		}
	}
}

// SandboxEntranceOn is the one rule for whether profile sandboxes use the entrance: an enabled inference proxy
// that states it, in a file with no problem.
func TestSandboxEntranceOn(t *testing.T) {
	for name, c := range map[string]struct {
		yaml string
		want bool
	}{
		"on":             {entranceOn, true},
		"stated off":     {strings.Replace(entranceOn, "sandbox_entrance: true", "sandbox_entrance: false", 1), false},
		"not stated":     {"parts:\n  inference-proxy:\n    enabled: true\n", false},
		"proxy part off": {strings.Replace(entranceOn, "enabled: true", "enabled: false", 1), false},
		"a problem":      {"parts:\n  inference-proxy:\n    enabled: true\n    sandbox_entrance: true\n", false},
	} {
		s, err := Parse([]byte(c.yaml))
		if err != nil {
			t.Fatal(err)
		}
		if got := SandboxEntranceOn(s); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// sandbox_entrance with no value is an unfinished edit, not false.
func TestSettings_SandboxEntranceEmpty(t *testing.T) {
	for _, value := range []string{"", ` "off"`, " off", " yes", ` "true"`} {
		s, err := Parse([]byte(strings.Replace(entranceOn, "sandbox_entrance: true", "sandbox_entrance:"+value, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if problems := s.Validate(); len(problems) != 1 || !strings.Contains(problems[0].String(), "sandbox_entrance") {
			t.Errorf("sandbox_entrance:%s: problems %v", value, problems)
		}
	}
}

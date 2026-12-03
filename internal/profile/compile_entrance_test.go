package profile

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// With the sandbox entrance on, a profile's model egress is the entrance alone, with Claude Code's own login
// (provider aimux-claude-login) bound to it; the provider that reaches Anthropic directly is not attached.
func TestCompile_ModelThroughTheEntrance(t *testing.T) {
	gw := testGW
	gw.EntrancePort = 7387
	c, err := Compile(workReadonly(t), testSets(), gw)
	if err != nil {
		t.Fatal(err)
	}
	if c.Provider != EntranceProvider || !slices.Equal(c.Providers, []string{EntranceProvider}) {
		t.Errorf("providers %q %v, want only %s", c.Provider, c.Providers, EntranceProvider)
	}
	var p policyFile
	if err := yaml.Unmarshal(c.PolicyYAML, &p); err != nil {
		t.Fatal(err)
	}
	np, ok := p.NetworkPolicies["aimux_model_entrance"]
	if !ok || len(np.Endpoints) != 1 {
		t.Fatalf("no entrance policy: %s", c.PolicyYAML)
	}
	ep := np.Endpoints[0]
	if ep.Host != defaultGatewayHost || ep.Port != 7387 || ep.CredentialBinding == nil || ep.CredentialBinding.Provider != EntranceProvider ||
		!slices.Equal(ep.AllowedIPs, []string{defaultGatewayIP}) || ep.Protocol != "rest" || ep.Access != "read-write" {
		t.Errorf("entrance endpoint %+v", ep)
	}
	if !slices.Contains(binaryPaths(np.Binaries), "/usr/lib/node_modules/@anthropic-ai/claude-code/bin/claude.exe") {
		t.Errorf("binaries %v", np.Binaries)
	}
	// The tool gateway's endpoints are as they were.
	if _, ok := p.NetworkPolicies["aimux_tool_gateway"]; !ok {
		t.Error("the tool gateway's policy went missing")
	}
	if strings.Contains(string(c.PolicyYAML), "api.anthropic.com") {
		t.Error("the policy still names api.anthropic.com")
	}
}

// With the entrance off nothing changes: the same policy, byte for byte, and wingman-claude.
func TestCompile_EntranceOffIsUnchanged(t *testing.T) {
	off, err := Compile(workReadonly(t), testSets(), testGW)
	if err != nil {
		t.Fatal(err)
	}
	gw := testGW
	gw.EntrancePort = 0
	again, err := Compile(workReadonly(t), testSets(), gw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(off.PolicyYAML, again.PolicyYAML) || off.Provider != SandboxProvider || bytes.Contains(off.PolicyYAML, []byte("aimux_model_entrance")) {
		t.Errorf("entrance off changed the policy or provider: %q", off.Provider)
	}
	on := testGW
	on.EntrancePort = 7387
	c, _ := Compile(workReadonly(t), testSets(), on)
	if c.PolicyDigest == off.PolicyDigest {
		t.Error("turning the entrance on did not change the policy digest, so a sandbox would keep its old policy")
	}
}

func binaryPaths(bs []binary) []string {
	var out []string
	for _, b := range bs {
		out = append(out, b.Path)
	}
	return out
}

// A port outside 1 to 65535 (0 is off) is a mistake, not a silent fallback to direct egress.
func TestCompile_EntrancePortOutOfRange(t *testing.T) {
	for _, port := range []int{-1, 65536} {
		gw := testGW
		gw.EntrancePort = port
		if _, err := Compile(workReadonly(t), testSets(), gw); err == nil {
			t.Errorf("port %d compiled", port)
		}
	}
}

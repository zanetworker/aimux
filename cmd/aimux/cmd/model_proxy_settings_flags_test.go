package cmd

import (
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/parts"
)

// Every flag the settings can put in the proxy's job is one serve defines: a misspelt one would only show when
// launchd fails to start it.
func TestModelProxyServe_DefinesEverySettingsFlag(t *testing.T) {
	no, yes := false, true
	settings := parts.PartSettings{
		Engines:         map[string]parts.Engine{"anthropic": {}},
		OnLimit:         parts.OnLimitReport,
		SandboxEntrance: &yes,
		RequestGzip:     &no,
	}
	serve := newModelProxyServeCmd()
	args := settings.ProxyArgs()
	if !strings.Contains(strings.Join(args, " "), "--no-request-gzip") {
		t.Fatalf("the settings gave no --no-request-gzip: %q", args)
	}
	for _, arg := range args {
		if name, ok := strings.CutPrefix(arg, "--"); ok {
			name, _, _ = strings.Cut(name, "=")
			if serve.Flags().Lookup(name) == nil {
				t.Errorf("serve has no --%s, which the settings write into its job", name)
			}
		}
	}
}

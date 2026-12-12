package parts

import (
	"slices"
	"strings"
	"testing"
)

const gzipOff = "parts:\n  inference-proxy:\n    enabled: true\n    request_gzip: false\n"

// request_gzip: false starts the proxy with --no-request-gzip; true, or left out, does not.
func TestSettings_RequestGzip(t *testing.T) {
	s, err := Parse([]byte(gzipOff))
	if err != nil || len(s.Validate()) != 0 {
		t.Fatalf("%v %v", err, s.Validate())
	}
	p := s.Parts["inference-proxy"]
	if p.RequestGzip == nil || *p.RequestGzip {
		t.Fatalf("request_gzip = %v", p.RequestGzip)
	}
	if args := p.ProxyArgs(); !slices.Contains(args, "--no-request-gzip") {
		t.Errorf("off: args %q", args)
	}
	for _, yaml := range []string{strings.Replace(gzipOff, "request_gzip: false", "request_gzip: true", 1), "parts:\n  inference-proxy:\n    enabled: true\n"} {
		s, _ := Parse([]byte(yaml))
		if args := s.Parts["inference-proxy"].ProxyArgs(); slices.Contains(args, "--no-request-gzip") {
			t.Errorf("%q: args %q", yaml, args)
		}
	}
}

// A value that is not true or false, an empty one, and the setting on another part are problems that name the line.
func TestSettings_RequestGzipProblems(t *testing.T) {
	for name, c := range map[string]struct{ yaml, where, says string }{
		"not a boolean":   {strings.Replace(gzipOff, "request_gzip: false", "request_gzip: off", 1), "parts.inference-proxy.request_gzip", "true or false"},
		"empty":           {strings.Replace(gzipOff, "request_gzip: false", "request_gzip:", 1), "parts.inference-proxy.request_gzip", "true or false"},
		"on another part": {"parts:\n  collector:\n    enabled: true\n    request_gzip: false\n", "parts.collector.request_gzip", "not a setting of this part"},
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

// The job follows the setting: stated false adds the flag, stated true takes it away, left out keeps what the job has.
func TestWantedArgs_RequestGzip(t *testing.T) {
	proxy := MustService("model-proxy")
	base := []string{"/p/aimux", "model", "proxy", "serve"}
	off := append(slices.Clone(base), "--no-request-gzip")
	enabled := "parts:\n  inference-proxy:\n    enabled: true\n"
	for name, c := range map[string]struct {
		current []string
		yaml    string
		want    []string
	}{
		"turned off":      {base, enabled + "    request_gzip: false\n", off},
		"turned on":       {off, enabled + "    request_gzip: true\n", base},
		"left out: kept":  {off, enabled, off},
		"left out: none":  {base, enabled, base},
		"--x=true parsed": {append(slices.Clone(base), "--no-request-gzip=true"), enabled, off},
	} {
		got, err := WantedArgs(proxy, c.current, proxySettings(t, c.yaml))
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s:\ngot  %q, %v\nwant %q", name, got, err, c.want)
		}
	}
}

// A name no part knows is said as such, not taken for a setting of another part.
func TestSettings_UnknownName(t *testing.T) {
	s, err := Parse([]byte("parts:\n  inference-proxy:\n    enabled: true\n    request_gzipp: false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if problems := s.Validate(); len(problems) != 1 || !strings.Contains(problems[0].String(), `"request_gzipp" is not a setting of a part`) {
		t.Errorf("problems %v", problems)
	}
}

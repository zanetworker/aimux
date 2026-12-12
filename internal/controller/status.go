package controller

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type ServiceState string

const (
	ServiceOK           ServiceState = "ok"
	ServiceDegraded     ServiceState = "degraded"
	ServiceDown         ServiceState = "down"
	ServiceNotInstalled ServiceState = "not installed"
)

type Attention struct {
	Problem string `json:"problem"`
	Fix     string `json:"fix"`
	// Kind says what sort of problem it is when an action can be offered for it (AttentionOlderBuild,
	// AttentionFormerLabel); empty otherwise.
	Kind string `json:"kind,omitempty"`
	// Service is the ID of the service it is about, and ID the problem's (AttentionID), both set when the
	// overview's attention list is flattened.
	Service string `json:"service,omitempty"`
	ID      string `json:"id,omitempty"`
}

// The kinds of attention an action can be offered for.
const (
	AttentionOlderBuild  = "older-build"  // the service runs an older build than the CLI
	AttentionFormerLabel = "former-label" // the service's launchd job is still under a name it had before
	// AttentionSandboxError is a sandbox in Error (a sandboxes finding row); its item's Row is the sandbox.
	AttentionSandboxError = "sandbox-error"
)

// AttentionID is the ID of the problem an attention item names: service:<service>:<kind>, or for a problem
// with no kind service:<service>:<its words> (lower case, runs of other characters a hyphen), so two problems of
// one service never share an ID. The overview, the services finding and the actions all use it, so one problem
// is one item wherever it was seen.
func AttentionID(service, kind, problem string) string {
	if kind != "" {
		return "service:" + service + ":" + kind
	}
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(problem) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
	}
	return "service:" + service + ":" + b.String()
}

type ServiceStatus struct {
	ID           string       `json:"id,omitempty"` // the service's ID in the parts registry
	Name         string       `json:"name"`
	State        ServiceState `json:"state"`
	Reason       string       `json:"reason,omitempty"`
	Build        string       `json:"build,omitempty"`
	BuildNote    string       `json:"build_note,omitempty"`
	StartedAt    *time.Time   `json:"started_at,omitempty"`
	Address      string       `json:"address,omitempty"`
	LastActivity *time.Time   `json:"last_activity,omitempty"`
	ActivityNote string       `json:"activity_note,omitempty"`
	RestartFix   string       `json:"-"`
	// RestartCaveat is what can keep RestartFix from taking effect; it is said in every problem RestartFix fixes,
	// so the fix stays a command that runs as pasted.
	RestartCaveat string      `json:"-"`
	Attention     []Attention `json:"attention,omitempty"`
}

type StatusProbe struct {
	ID   string // the service's ID in the parts registry; the row carries it
	Name string
	// Address and RestartFix fill the row when the probe gives no answer in time.
	Address       string
	RestartFix    string
	RestartCaveat string
	Run           func(ctx context.Context) ServiceStatus
}

type StatusOverview struct {
	CLIBuild string          `json:"cli_build"`
	Services []ServiceStatus `json:"services"`
}

// ServicesOverview runs the probes concurrently and returns rows in probe order.
func ServicesOverview(ctx context.Context, cliBuild string, probes []StatusProbe, limit time.Duration) StatusOverview {
	overview := StatusOverview{CLIBuild: cliBuild, Services: make([]ServiceStatus, len(probes))}
	var probesDone sync.WaitGroup
	for i, probe := range probes {
		probesDone.Go(func() {
			overview.Services[i] = runStatusProbe(ctx, probe, limit)
		})
	}
	probesDone.Wait()

	for i := range overview.Services {
		service := &overview.Services[i]
		addReasonItem(service)
		if problem, older := olderBuild(service, cliBuild); older {
			service.Attention = append(slices.Clone(service.Attention), Attention{Problem: withCaveat(problem, service.RestartCaveat), Fix: service.RestartFix, Kind: AttentionOlderBuild})
		}
	}
	return overview
}

// addReasonItem puts a down or degraded row's reason first in its attention list, so every front shows why the
// service is unhealthy next to its other problems. A row that already lists that problem keeps its own fix.
func addReasonItem(service *ServiceStatus) {
	if service.State != ServiceDown && service.State != ServiceDegraded {
		return
	}
	problem := service.Reason
	if problem == "" {
		if len(service.Attention) > 0 {
			return
		}
		// An unhealthy row is never silent, even when its probe gave no reason.
		problem = string(service.State)
	}
	if slices.ContainsFunc(service.Attention, func(item Attention) bool { return item.Problem == problem }) {
		return
	}
	service.Attention = append([]Attention{{Problem: withCaveat(problem, service.RestartCaveat), Fix: service.RestartFix}}, service.Attention...)
}

// attentionID is the ID of one of the service's items, from its problem before withCaveat added the restart caveat:
// the caveat's words (a job's path) may change while the problem stays the same one, and the needs-you watcher
// keys its notifications on the ID.
func (s ServiceStatus) attentionID(item Attention) string {
	key := s.ID
	if key == "" {
		key = s.Name
	}
	problem := item.Problem
	if s.RestartCaveat != "" {
		problem = strings.TrimSuffix(problem, "; "+s.RestartCaveat)
	}
	return AttentionID(key, item.Kind, problem)
}

// withCaveat is a problem the restart fixes, with what can keep that restart from taking effect.
func withCaveat(problem, caveat string) string {
	if caveat == "" {
		return problem
	}
	return problem + "; " + caveat
}

// olderBuild reports whether the service runs an older build than the CLI. Two git describe builds of the same tag
// compare by commit count. Otherwise both must be release versions, vMAJOR.MINOR.PATCH with or without the v (as
// GoReleaser sets them), optionally with git describe's -N-gSHA after: older is a lower version, or the same one
// with fewer commits. A version neither form reads (a -dirty build, a bare commit, a pre-release, empty) is never
// called older: there is nothing sound to compare it by.
func olderBuild(service *ServiceStatus, cliBuild string) (string, bool) {
	if service.BuildNote != "" {
		return "", false
	}
	cliTag, cliCount, cliOK := describeParts(cliBuild)
	tag, count, ok := describeParts(service.Build)
	if cliOK && ok && tag == cliTag {
		if count >= cliCount {
			return "", false
		}
		return fmt.Sprintf("build %d is older than the CLI (%d)", count, cliCount), true
	}
	// A CLI version that does not read gives nil, which no version is lower than.
	cli, _ := releaseParts(cliBuild)
	svc, ok := releaseParts(service.Build)
	if !ok || slices.Compare(svc, cli) >= 0 {
		return "", false
	}
	return fmt.Sprintf("build %s is older than the CLI (%s)", shortRelease(service.Build), shortRelease(cliBuild)), true
}

var releaseVersion = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([0-9]+)-g[0-9a-f]+)?$`)

// releaseParts reads a release version as major, minor, patch and the commits after it (0 for the release itself).
func releaseParts(version string) ([]uint64, bool) {
	match := releaseVersion.FindStringSubmatch(version)
	if match == nil {
		return nil, false
	}
	parts := make([]uint64, 4)
	for i, field := range match[1:] {
		if field == "" {
			continue
		}
		n, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return nil, false
		}
		parts[i] = n
	}
	return parts, true
}

// shortRelease is a release version without its commit hash: v0.14.0-700-gdef becomes v0.14.0-700.
func shortRelease(version string) string {
	if m := buildNumberSuffix.FindStringSubmatch(version); m != nil {
		return m[1] + "-" + m[2]
	}
	return version
}

// describeParts splits a git describe version into its tag and commit count.
func describeParts(version string) (string, uint64, bool) {
	match := buildNumberSuffix.FindStringSubmatch(version)
	if match == nil {
		return "", 0, false
	}
	count, err := strconv.ParseUint(match[2], 10, 64)
	return match[1], count, err == nil
}

func runStatusProbe(ctx context.Context, probe StatusProbe, limit time.Duration) ServiceStatus {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	result := make(chan ServiceStatus, 1)
	go func() {
		row := probe.Run(ctx)
		if row.ID == "" {
			row.ID = probe.ID
		}
		// A probe unblocked by cancellation must not win the race with the timeout.
		if ctx.Err() == nil {
			result <- row
		}
	}()

	select {
	case row := <-result:
		return row
	case <-ctx.Done():
		// A timely result may already be buffered when the deadline becomes ready.
		select {
		case row := <-result:
			return row
		default:
			return ServiceStatus{
				ID: probe.ID, Name: probe.Name, State: ServiceDown, Reason: fmt.Sprintf("no answer in %s", limit),
				Address: probe.Address, RestartFix: probe.RestartFix, RestartCaveat: probe.RestartCaveat,
			}
		}
	}
}

// Attention lists every issue in service order, with its service name prefixed.
func (o StatusOverview) Attention() []Attention {
	var items []Attention
	for _, service := range o.Services {
		for _, item := range service.Attention {
			item.ID = service.attentionID(item)
			item.Problem = service.Name + ": " + item.Problem
			item.Service = service.ID
			items = append(items, item)
		}
	}
	return items
}

var buildNumberSuffix = regexp.MustCompile(`^(.+)-([0-9]+)-g[0-9a-f]+$`)

// BuildNumber returns the commit count from a git describe version.
func BuildNumber(version string) string {
	if match := buildNumberSuffix.FindStringSubmatch(version); match != nil {
		return match[2]
	}
	return version
}

package controller

import (
	"fmt"
	"github.com/zanetworker/aimux/internal/evals"
	"strings"
	"time"
)

// The pages of the System screen behind its overview, in the order their keys (1 to 6) give them.
const (
	PageFindings = "findings" // what is worth a look, and what to do
	PageServices = "services" // the background services
	PageProxy    = "proxy"    // the model proxy's diagnosis and the plan's allowance
	PageEngines  = "engines"  // engines, roles and what each subagent runs on
	PageCalls    = "calls"    // model calls by role
	PageMachine  = "machine"  // the harnesses installed and the sandboxes
	PageEvals    = "evals"    // the corrections detection recorded
)

// OverviewPage is one page of the System screen, as its overview line says it.
type OverviewPage struct {
	ID     string `json:"id"`
	Key    string `json:"key"`  // "1" to "7": the key that opens it
	Name   string `json:"name"` // what the page is called
	Line   string `json:"line"` // what it says, in one line
	Level  string `json:"level"`
	Window string `json:"window"` // what its figures cover: "now", "last 24h", "last 7 days"
}

// NeedsYou is one thing that needs the owner, with where its details are and what to do.
type NeedsYou struct {
	// ID names the problem, not where it was seen: service:<service>[:<kind>] (AttentionID),
	// proxy:<check> for the model proxy's diagnosis, <finding> or <finding>:<row> for a finding. One problem
	// seen by several sources is one item; the others are its Evidence.
	ID      string `json:"id"`
	Text    string `json:"text"`
	Level   string `json:"level"` // FindingWarn or FindingFail
	Page    string `json:"page"`  // the page that holds its details
	Session string `json:"session,omitempty"`
	Fix     string `json:"fix,omitempty"`
	Kind    string `json:"kind,omitempty"`    // what sort of problem, when an action can be offered (Attention kinds)
	Service string `json:"service,omitempty"` // the service it is about
	Row     string `json:"row,omitempty"`     // the finding row it is about (a sandbox's name)
	// Evidence is what other sources said of the same problem, in the order they said it.
	Evidence []string `json:"evidence,omitempty"`
}

// Overview is the System screen on one screen: a verdict, what needs the owner, and a line per page.
type Overview struct {
	Verdict  []string       `json:"verdict"`
	Level    string         `json:"level"` // the worst of NeedsYou; FindingOK when nothing needs the owner
	NeedsYou []NeedsYou     `json:"needs_you"`
	Pages    []OverviewPage `json:"pages"`
}

// SystemOverview is what a frontend shows before any detail: the answer to "does anything need me", from the same
// snapshot the pages are drawn from, so the overview and the pages never disagree. It reads only the snapshot.
func SystemOverview(s SystemSnapshot) Overview {
	o := Overview{Level: FindingOK, NeedsYou: []NeedsYou{}}
	// Items in the order they were first seen; a later source naming the same problem adds its words as
	// evidence, and the worse level wins. Services are read first, so a service's problem is owned by it.
	var items []NeedsYou
	seen := map[string]int{}
	add := func(n NeedsYou) {
		if i, ok := seen[n.ID]; ok {
			items[i].Evidence = append(items[i].Evidence, n.Text)
			items[i].Level = worse(items[i].Level, n.Level)
			return
		}
		seen[n.ID] = len(items)
		items = append(items, n)
	}

	// Services.
	ok, down := 0, 0
	for _, svc := range s.Services.Services {
		switch svc.State {
		case ServiceOK:
			ok++
		case ServiceDown:
			down++
		}
		for _, a := range svc.Attention {
			level := FindingWarn
			if svc.State == ServiceDown {
				level = FindingFail
			}
			add(NeedsYou{ID: svc.attentionID(a), Text: svc.Name + ": " + a.Problem, Level: level, Page: PageServices,
				Fix: a.Fix, Kind: a.Kind, Service: svc.ID})
		}
	}
	// A service that is not installed is no service to watch: count the installed ones, as aimux status does.
	total := 0
	for _, svc := range s.Services.Services {
		if svc.State != ServiceNotInstalled {
			total++
		}
	}
	servicesLine, servicesLevel := fmt.Sprintf("%d ok", ok), FindingOK
	switch {
	case total == 0:
		servicesLine = "none found"
	case down > 0:
		servicesLine, servicesLevel = fmt.Sprintf("%d of %d down", down, total), FindingFail
	case ok < total:
		servicesLine, servicesLevel = fmt.Sprintf("%d ok, %d need a look", ok, total-ok), FindingWarn
	}
	if build := BuildNumber(s.Services.CLIBuild); build != "" && total > 0 {
		servicesLine += " · this aimux is build " + build
	}

	// The model proxy's diagnosis. What it calls ok, history included, is not the owner's to act on.
	proxyLevel, proxyLine := FindingOK, ProxyHeadline(s.Doctor.Findings)
	if s.DoctorErr != "" {
		proxyLevel, proxyLine = FindingWarn, "could not be read: "+s.DoctorErr
	}
	for _, f := range s.Doctor.Findings {
		if f.Level == FindingFail || f.Level == FindingWarn {
			n := NeedsYou{ID: "proxy:" + f.ID, Text: "model proxy: " + f.Detail, Level: f.Level, Page: PageProxy, Fix: f.Fix}
			if f.ID == "build" { // the proxy's build is the service's older-build problem
				n.ID, n.Kind, n.Service = AttentionID("model-proxy", AttentionOlderBuild, ""), AttentionOlderBuild, "model-proxy"
			}
			add(n)
			proxyLevel = worse(proxyLevel, f.Level)
		}
	}
	allowance := ""
	if len(s.Doctor.Allowance) > 0 {
		allowance = s.Doctor.Allowance[0]
		if i := strings.Index(allowance, " (seen "); i > 0 {
			allowance = allowance[:i]
		}
	}

	// Findings: the warnings need the owner, the notes are on their page.
	findingsLevel, findingsLine := FindingOK, "nothing worth a look"
	notes := 0
	for _, f := range s.Findings.Findings {
		if f.Level == FindingWarn {
			addFinding(add, f)
			findingsLevel = FindingWarn
		} else {
			notes++
		}
	}
	if warned := len(s.Findings.Findings) - notes; warned > 0 || notes > 0 {
		findingsLine = fmt.Sprintf("%d %s, %d %s", warned, pluralWord(warned, "needs you", "need you"), notes, pluralWord(notes, "note", "notes"))
	}
	if s.FindingsErr != "" {
		findingsLevel, findingsLine = FindingWarn, "could not be read: "+s.FindingsErr
	}

	// Engines and roles.
	enginesLevel, enginesLine := FindingOK, "none in the file"
	var on []string
	differ := false
	for _, e := range s.Engines {
		if e.On {
			on = append(on, e.Name)
		}
		if _, _, d := e.Words(); d {
			differ = true
		}
	}
	if len(on) > 0 {
		enginesLine = strings.Join(on, ", ") + " on"
	}
	if len(s.Subagents) > 0 {
		own := 0
		for _, a := range s.Subagents {
			if a.RunsOn == "" {
				own++
			}
		}
		enginesLine += fmt.Sprintf(" · %d of %d subagents on the session's model", own, len(s.Subagents))
	}
	if differ {
		enginesLevel, enginesLine = FindingWarn, enginesLine+" · the running proxy and the file differ"
	}
	if s.EnginesErr != "" {
		enginesLevel, enginesLine = FindingWarn, "could not be read: "+s.EnginesErr
	}
	// Budgets: a mention on the Engines line, and once past its warning an item that needs the owner (red at the
	// limit). A budget only warns; it never stops a call.
	for _, b := range s.Budgets {
		floor := ""
		if b.Floor {
			floor = "≥"
		}
		enginesLine += fmt.Sprintf(" · %s %s%.0f%% of its budget", b.Engine, floor, b.Share*100)
		level := ""
		switch b.State {
		case BudgetWarn:
			level = FindingWarn
		case BudgetReached:
			level = FindingFail
		}
		if level != "" {
			add(NeedsYou{ID: "budget:" + b.Engine, Text: BudgetLine(b), Level: level, Page: PageEngines,
				// Not a bare `aimux engine budget` command: that would reset the budget's period, currency and share.
				Fix: "move sessions to another engine (/model), or raise its limit in ~/.aimux/config.yaml at parts.inference-proxy.engines." + b.Engine + ".budget"})
			enginesLevel = worse(enginesLevel, level)
		}
	}

	// Model calls.
	callsLine, callsLevel := "none", FindingOK
	switch {
	case s.MeterErr != "":
		callsLine, callsLevel = "could not be read: "+s.MeterErr, FindingWarn
	case s.Meter.Files == 0:
		callsLine = "no ledger has been written here yet"
	case len(s.Meter.Rows) > 0:
		requests, failed := 0, 0
		var roles []string
		for _, r := range s.Meter.Rows {
			requests, failed = requests+r.Requests, failed+r.Failed
			roles = append(roles, fmt.Sprintf("%s %d", dash0(r.Key), r.Requests))
		}
		callsLine = fmt.Sprintf("%d calls, %d failed · %s", requests, failed, strings.Join(roles, " · "))
	}

	// The machine: the sandboxes' state is a finding; the harnesses are on the page.
	machineLine, machineLevel := "harnesses installed and the sandboxes", FindingOK
	for _, f := range s.Findings.Findings {
		if f.ID == "sandboxes" {
			machineLine, machineLevel = f.Title, f.Level
		}
	}

	// Failures first, then warnings, each in the order first seen.
	for _, level := range []string{FindingFail, FindingWarn} {
		for _, n := range items {
			if n.Level == level {
				o.NeedsYou = append(o.NeedsYou, n)
			}
		}
	}
	for _, n := range o.NeedsYou {
		o.Level = worse(o.Level, n.Level)
	}
	switch {
	case total == 0:
	case down > 0:
		o.Verdict = append(o.Verdict, fmt.Sprintf("%d of %d services down", down, total))
	default:
		o.Verdict = append(o.Verdict, fmt.Sprintf("%d %s ok", ok, pluralWord(ok, "service", "services")))
	}
	if n := len(o.NeedsYou); n > 0 {
		o.Verdict = append(o.Verdict, fmt.Sprintf("%d %s", n, pluralWord(n, "needs you", "need you")))
	} else {
		o.Verdict = append(o.Verdict, "nothing needs you")
	}
	if allowance != "" {
		o.Verdict = append(o.Verdict, allowance)
	}
	for _, b := range s.Budgets {
		o.Verdict = append(o.Verdict, BudgetHead(b))
	}
	if s.BudgetsErr != "" {
		o.Verdict = append(o.Verdict, "budgets could not be read: "+s.BudgetsErr)
	}

	o.Pages = []OverviewPage{
		{ID: PageFindings, Name: "Worth a look", Line: findingsLine, Level: findingsLevel, Window: window(s.At, s.Findings.Since, "last 7 days")},
		{ID: PageServices, Name: "Services", Line: servicesLine, Level: servicesLevel, Window: "now"},
		{ID: PageProxy, Name: "Model proxy", Line: proxyLine, Level: proxyLevel, Window: "now"},
		{ID: PageEngines, Name: "Engines", Line: enginesLine, Level: enginesLevel, Window: "now"},
		{ID: PageCalls, Name: "Model calls", Line: callsLine, Level: callsLevel, Window: window(s.At, s.MeterSince, "last 24h")},
		{ID: PageMachine, Name: "Machine", Line: machineLine, Level: machineLevel, Window: "now"},
		evalsPage(s),
	}
	for i := range o.Pages {
		o.Pages[i].Key = fmt.Sprintf("%d", i+1)
	}
	return o
}

// evalsPage is the overview's line for the corrections detection recorded in the last week.
func evalsPage(s SystemSnapshot) OverviewPage {
	p := OverviewPage{ID: PageEvals, Name: "Evals", Window: "last 7 days", Level: FindingOK}
	items := s.Corrections.Items
	switch {
	case s.CorrectionsErr != "":
		p.Line, p.Level = "corrections could not be read: "+s.CorrectionsErr, FindingWarn
	case len(items) == 0:
		p.Line = "No corrections recorded (aimux evals detect reads finished sessions)"
	default:
		noun := "corrections"
		if len(items) == 1 {
			noun = "correction"
		}
		newest := items[0]
		what := "preference"
		if newest.Kind == evals.KindError {
			what = "error"
			if newest.FailureType != nil {
				what = *newest.FailureType
			}
		}
		p.Line, p.Level = fmt.Sprintf("%d %s · newest: %s, %s", len(items), noun, newest.Project, what), FindingNote
	}
	waiting, oldest := 0, time.Time{}
	for _, c := range s.EvalsQueue.Items {
		if s.At.Sub(c.CapturedAt) > 7*24*time.Hour {
			waiting++
			if oldest.IsZero() || c.CapturedAt.Before(oldest) {
				oldest = c.CapturedAt
			}
		}
	}
	if waiting > 0 {
		p.Line += fmt.Sprintf(" · %d corrections waiting since %s (E to review)", waiting, oldest.Local().Format("Jan 02"))
	}
	if n := s.Corrections.Unreadable; n > 0 && s.CorrectionsErr == "" {
		lines := "lines"
		if n == 1 {
			lines = "line"
		}
		unread := fmt.Sprintf("%d %s could not be read (aimux evals corrections)", n, lines)
		if len(items) == 0 {
			p.Line = unread
		} else {
			p.Line += " · " + unread
		}
		p.Level = FindingWarn
	}
	return p
}

// worse is the more serious of two levels.
func worse(a, b string) string {
	rank := map[string]int{FindingOK: 0, FindingNote: 0, FindingWarn: 1, FindingFail: 2}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// window says what span a page's figures cover, from when the snapshot was taken back to since; fallback when
// either is not known.
func window(at, since time.Time, fallback string) string {
	if at.IsZero() || since.IsZero() || !since.Before(at) {
		return fallback
	}
	d := at.Sub(since).Round(time.Hour)
	if d >= 48*time.Hour && d%(24*time.Hour) == 0 {
		return fmt.Sprintf("last %d days", int(d/(24*time.Hour)))
	}
	return fmt.Sprintf("last %dh", int(d/time.Hour))
}

func dash0(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// addFinding adds a warning finding's items. A row another source owns (a services row is a service's
// attention) joins that item as evidence; a sandbox in Error is an item of its own, since each has its own
// action; any other finding is one item.
func addFinding(add func(NeedsYou), f UsageFinding) {
	switch f.ID {
	case "services":
		for _, r := range f.Rows {
			id := r.Ref
			if id == "" {
				id = f.ID + ":" + r.Name
			}
			add(NeedsYou{ID: id, Text: r.Name, Level: FindingWarn, Page: PageServices, Fix: r.Value})
		}
	case "sandboxes":
		for _, r := range f.Rows {
			add(NeedsYou{ID: f.ID + ":" + r.Name, Text: "sandbox " + r.Name + " is " + r.Value, Level: FindingWarn,
				Page: PageMachine, Row: r.Name, Kind: AttentionSandboxError, Fix: strings.ReplaceAll(f.Fix, "<name>", r.Name)})
		}
	default:
		add(NeedsYou{ID: f.ID, Text: f.Title, Level: FindingWarn, Page: PageFindings, Session: f.Session, Fix: f.Fix})
	}
}

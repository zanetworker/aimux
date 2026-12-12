package controller

import (
	"strings"
	"context"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestServicesOverview_KeepsProbeOrderAndRunsInParallel(t *testing.T) {
	names := []string{"model proxy", "mcp proxy", "tool gateway", "collector"}
	var probes []StatusProbe
	var want []ServiceStatus
	for _, name := range names {
		row := ServiceStatus{Name: name, State: ServiceOK}
		want = append(want, row)
		probes = append(probes, StatusProbe{Name: name, Run: func(context.Context) ServiceStatus {
			time.Sleep(300 * time.Millisecond)
			return row
		}})
	}

	start := time.Now()
	got := ServicesOverview(t.Context(), "dev", probes, 2*time.Second)
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Errorf("overview took %s, want less than 1s", elapsed)
	}
	if got.CLIBuild != "dev" || !reflect.DeepEqual(got.Services, want) {
		t.Errorf("overview = %+v, want CLI build dev and services %+v", got, want)
	}
}

func TestServicesOverview_SlowProbeIsDown(t *testing.T) {
	for _, waitForContext := range []bool{true, false} {
		name := "ignores cancellation"
		if waitForContext {
			name = "returns on cancellation"
		}
		t.Run(name, func(t *testing.T) {
			release := make(chan struct{})
			defer close(release)
			model := ServiceStatus{Name: "model proxy", State: ServiceOK, ActivityNote: "turn"}
			gateway := ServiceStatus{Name: "tool gateway", State: ServiceDegraded, Reason: "backend down"}
			collector := ServiceStatus{Name: "collector", State: ServiceNotInstalled}
			probes := []StatusProbe{
				{Name: model.Name, Run: func(context.Context) ServiceStatus { return model }},
				{Name: "mcp proxy", Address: "127.0.0.1:7381", RestartFix: "aimux mcp proxy restart", Run: func(ctx context.Context) ServiceStatus {
					if waitForContext {
						<-ctx.Done()
					} else {
						<-release
					}
					return ServiceStatus{Name: "mcp proxy", State: ServiceOK}
				}},
				{Name: gateway.Name, Run: func(context.Context) ServiceStatus { return gateway }},
				{Name: collector.Name, Run: func(context.Context) ServiceStatus { return collector }},
			}
			gatewayWant := gateway
			gatewayWant.Attention = []Attention{{Problem: "backend down"}}
			want := []ServiceStatus{
				model,
				{
					Name: "mcp proxy", State: ServiceDown, Reason: "no answer in 100ms",
					Address: "127.0.0.1:7381", RestartFix: "aimux mcp proxy restart",
					Attention: []Attention{{Problem: "no answer in 100ms", Fix: "aimux mcp proxy restart"}},
				},
				gatewayWant,
				collector,
			}

			result := make(chan StatusOverview, 1)
			go func() {
				result <- ServicesOverview(t.Context(), "dev", probes, 100*time.Millisecond)
			}()
			select {
			case got := <-result:
				if !reflect.DeepEqual(got.Services, want) {
					t.Errorf("services = %+v, want %+v", got.Services, want)
				}
			case <-time.After(time.Second):
				t.Fatal("overview took more than 1s with a 100ms probe limit")
			}
		})
	}
}

func TestServicesOverview_FlagsOlderBuild(t *testing.T) {
	const cliBuild = "v0.14.0-184-g398934a7"
	for _, tt := range []struct {
		build string
		want  []Attention
	}{
		{"v0.14.0-128-gd7cf3658", []Attention{{
			Problem: "build 128 is older than the CLI (184)", Kind: AttentionOlderBuild,
			Fix:     "aimux mcp proxy restart",
		}}},
		{"v0.14.0-184-gd7cf3658", nil},
		{"v0.14.0-1000-gd7cf3658", nil},
	} {
		t.Run(tt.build, func(t *testing.T) {
			probes := []StatusProbe{{Name: "mcp proxy", Run: func(context.Context) ServiceStatus {
				return ServiceStatus{Name: "mcp proxy", State: ServiceOK, Build: tt.build, RestartFix: "aimux mcp proxy restart"}
			}}}
			got := ServicesOverview(t.Context(), cliBuild, probes, time.Second)
			if len(got.Services) != 1 {
				t.Fatalf("services = %+v, want one row", got.Services)
			}
			row := got.Services[0]
			if row.State != ServiceOK || !slices.Equal(row.Attention, tt.want) {
				t.Errorf("state = %q, attention = %+v, want %q and %+v", row.State, row.Attention, ServiceOK, tt.want)
			}
		})
	}
}

func TestServicesOverview_NoDriftLineWhenNoted(t *testing.T) {
	for _, note := range []string{"pinned", "restart pending"} {
		t.Run(note, func(t *testing.T) {
			probes := []StatusProbe{{Name: "mcp proxy", Run: func(context.Context) ServiceStatus {
				return ServiceStatus{
					Name: "mcp proxy", State: ServiceOK, Build: "v0.14.0-128-gd7cf3658",
					BuildNote: note, RestartFix: "aimux mcp proxy restart",
				}
			}}}
			got := ServicesOverview(t.Context(), "v0.14.0-184-g398934a7", probes, time.Second)
			if len(got.Services) != 1 || got.Services[0].BuildNote != note || len(got.Services[0].Attention) != 0 {
				t.Errorf("services = %+v, want one row with build note %q and no attention", got.Services, note)
			}
		})
	}
}

func TestServicesOverview_NoDriftWithoutCount(t *testing.T) {
	for _, tt := range []struct{ cli, service string }{
		{"dev", "v0.14.0-128-gd7cf3658"},
		{"v0.14.0-184-g398934a7", "dev"},
		{"v0.14.0-184-g398934a7", "v0.15.0"},
	} {
		t.Run(tt.cli+"/"+tt.service, func(t *testing.T) {
			probes := []StatusProbe{{Name: "mcp proxy", Run: func(context.Context) ServiceStatus {
				return ServiceStatus{Name: "mcp proxy", State: ServiceOK, Build: tt.service, RestartFix: "aimux mcp proxy restart"}
			}}}
			got := ServicesOverview(t.Context(), tt.cli, probes, time.Second)
			if len(got.Services) != 1 || got.Services[0].Build != tt.service || len(got.Services[0].Attention) != 0 {
				t.Errorf("services = %+v, want one row with build %q and no attention", got.Services, tt.service)
			}
		})
	}
}

func TestBuildNumber(t *testing.T) {
	for _, tt := range []struct{ version, want string }{
		{"v0.14.0-184-g398934a7", "184"},
		{"dev", "dev"},
		{"v0.15.0", "v0.15.0"},
	} {
		if got := BuildNumber(tt.version); got != tt.want {
			t.Errorf("BuildNumber(%q) = %q, want %q", tt.version, got, tt.want)
		}
	}
}

func TestStatusOverview_AttentionPrefixesName(t *testing.T) {
	issue := Attention{Problem: "1 of 5 backends down (slack)", Fix: "aimux mcp proxy status"}
	overview := StatusOverview{Services: []ServiceStatus{
		{Name: "tool gateway", Attention: []Attention{issue, {Problem: "no leases"}}},
		{Name: "collector"},
		{Name: "mcp proxy", Attention: []Attention{{Problem: "no answer"}}},
	}}
	want := []Attention{
		{Problem: "tool gateway: 1 of 5 backends down (slack)", Fix: "aimux mcp proxy status", ID: "service:tool gateway:1-of-5-backends-down-slack"},
		{Problem: "tool gateway: no leases", ID: "service:tool gateway:no-leases"},
		{Problem: "mcp proxy: no answer", ID: "service:mcp proxy:no-answer"},
	}
	if got := overview.Attention(); !slices.Equal(got, want) {
		t.Errorf("attention = %+v, want %+v", got, want)
	}
	if got := overview.Services[0].Attention[0]; got != issue {
		t.Errorf("service attention changed to %+v, want %+v", got, issue)
	}
}

func TestServicesOverview_UnhealthyReasonIsAnAttentionItem(t *testing.T) {
	const cliBuild = "v0.14.0-184-g398934a7"
	const fix = "aimux mcp proxy restart"
	older := Attention{Problem: "build 128 is older than the CLI (184)", Fix: fix, Kind: AttentionOlderBuild}
	backends := Attention{Problem: "1 of 5 backends down (slack)", Fix: "aimux mcp proxy status"}
	for _, tt := range []struct {
		name string
		row  ServiceStatus
		want []Attention
	}{
		{"down with a reason", ServiceStatus{State: ServiceDown, Reason: "not running"},
			[]Attention{{Problem: "not running", Fix: fix}}},
		{"degraded and older: reason first", ServiceStatus{State: ServiceDegraded, Reason: "no health answer", Build: "v0.14.0-128-gd7cf3658"},
			[]Attention{{Problem: "no health answer", Fix: fix}, older}},
		{"reason added before the probe's own item", ServiceStatus{State: ServiceDegraded, Reason: "slow", Attention: []Attention{backends}},
			[]Attention{{Problem: "slow", Fix: fix}, backends}},
		{"same problem text is not repeated", ServiceStatus{State: ServiceDegraded, Reason: "degraded",
			Attention: []Attention{{Problem: "degraded", Fix: "aimux model proxy status"}}},
			[]Attention{{Problem: "degraded", Fix: "aimux model proxy status"}}},
		{"ok row gets no reason item", ServiceStatus{State: ServiceOK, Reason: "ignored"}, nil},
		{"not installed gets no item", ServiceStatus{State: ServiceNotInstalled}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := tt.row
			row.Name, row.RestartFix = "mcp proxy", fix
			probes := []StatusProbe{{Name: row.Name, Run: func(context.Context) ServiceStatus { return row }}}
			got := ServicesOverview(t.Context(), cliBuild, probes, time.Second)
			if !slices.Equal(got.Services[0].Attention, tt.want) {
				t.Errorf("attention = %+v, want %+v", got.Services[0].Attention, tt.want)
			}
		})
	}
}

func TestServicesOverview_UnhealthyItemDoesNotChangeTheProbeSlice(t *testing.T) {
	// Spare capacity would let an in-place insert write into the probe's backing array.
	own := append(make([]Attention, 0, 2), Attention{Problem: "1 of 5 backends down (slack)"})
	row := ServiceStatus{Name: "tool gateway", State: ServiceDegraded, Reason: "slow", Attention: own}
	probes := []StatusProbe{{Name: row.Name, Run: func(context.Context) ServiceStatus { return row }}}
	_ = ServicesOverview(t.Context(), "dev", probes, time.Second)
	if backing := own[:2]; backing[0].Problem != "1 of 5 backends down (slack)" || backing[1] != (Attention{}) {
		t.Errorf("the probe's attention array was changed: %+v", backing)
	}
}

func TestServicesOverview_ComparesCountsOnlyUnderTheSameTag(t *testing.T) {
	for _, tt := range []struct {
		cli, service string
		flagged      bool
	}{
		// A newer tag restarts the count: 2 commits after v0.15.0 is newer than 184 after v0.14.0.
		{"v0.14.0-184-g398934a7", "v0.15.0-2-gabc1234", false},
		// And an older tag is older whatever its count: the versions decide (TestOlderBuild_Versions).
		{"v0.15.0-2-gabc1234", "v0.14.0-184-g398934a7", true},
		{"v0.15.0-184-g398934a7", "v0.15.0-2-gabc1234", true},
		{"v0.15.0-2-gabc1234", "v0.15.0-184-g398934a7", false},
	} {
		t.Run(tt.cli+"/"+tt.service, func(t *testing.T) {
			probes := []StatusProbe{{Name: "mcp proxy", Run: func(context.Context) ServiceStatus {
				return ServiceStatus{Name: "mcp proxy", State: ServiceOK, Build: tt.service, RestartFix: "aimux mcp proxy restart"}
			}}}
			got := ServicesOverview(t.Context(), tt.cli, probes, time.Second)
			if flagged := len(got.Services[0].Attention) > 0; flagged != tt.flagged {
				t.Errorf("flagged = %v (attention %+v), want %v", flagged, got.Services[0].Attention, tt.flagged)
			}
		})
	}
}

// A service's row carries its registry ID, also when its probe timed out, and an older build is
// marked as such so an action can be offered for it.
func TestServicesOverview_IDAndOlderBuildKind(t *testing.T) {
	probes := []StatusProbe{
		{ID: "model-proxy", Name: "model proxy", RestartFix: "aimux upgrade model-proxy", Run: func(context.Context) ServiceStatus {
			return ServiceStatus{ID: "model-proxy", Name: "model proxy", State: ServiceOK, Build: "v0.14.0-450-gdef", RestartFix: "aimux upgrade model-proxy"}
		}},
		{ID: "collector", Name: "collector", Run: func(ctx context.Context) ServiceStatus {
			<-ctx.Done()
			time.Sleep(50 * time.Millisecond)
			return ServiceStatus{}
		}},
	}
	o := ServicesOverview(context.Background(), "v0.14.0-457-gabc", probes, 20*time.Millisecond)
	if o.Services[0].ID != "model-proxy" || o.Services[1].ID != "collector" {
		t.Fatalf("IDs = %q, %q", o.Services[0].ID, o.Services[1].ID)
	}
	var kinds []string
	for _, a := range o.Services[0].Attention {
		kinds = append(kinds, a.Kind)
	}
	if strings.Join(kinds, ",") != AttentionOlderBuild {
		t.Errorf("model proxy attention kinds = %v, want [%s]", kinds, AttentionOlderBuild)
	}
	items := o.Attention()
	if len(items) == 0 || items[0].Service != "model-proxy" {
		t.Errorf("flattened attention = %+v, want each naming its service", items)
	}
}

// A row that does not name its service gets the probe's ID; one that does keeps its own.
func TestServicesOverview_RowIDFromProbe(t *testing.T) {
	probes := []StatusProbe{
		{ID: "mcp-proxy", Name: "mcp proxy", Run: func(context.Context) ServiceStatus { return ServiceStatus{Name: "mcp proxy", State: ServiceOK} }},
		{ID: "probe-id", Name: "x", Run: func(context.Context) ServiceStatus { return ServiceStatus{ID: "own-id", Name: "x", State: ServiceOK} }},
	}
	o := ServicesOverview(context.Background(), "", probes, time.Second)
	if o.Services[0].ID != "mcp-proxy" || o.Services[1].ID != "own-id" {
		t.Errorf("IDs = %q, %q; want mcp-proxy, own-id", o.Services[0].ID, o.Services[1].ID)
	}
}

// Every flattened attention item names its problem: by kind when it has one, else by its own words, so two
// problems of one service never share an ID; a service with no registry ID is named by its name.
func TestStatusOverview_AttentionIDs(t *testing.T) {
	o := StatusOverview{Services: []ServiceStatus{
		{ID: "model-proxy", Name: "model proxy", Attention: []Attention{
			{Problem: "degraded"}, {Problem: "the ledger is off"}, {Problem: "build 1 is older than the CLI (2)", Kind: AttentionOlderBuild}}},
		{Name: "tool gateway", Attention: []Attention{{Problem: "not running"}}},
	}}
	var ids []string
	for _, a := range o.Attention() {
		ids = append(ids, a.ID)
	}
	want := []string{"service:model-proxy:degraded", "service:model-proxy:the-ledger-is-off", "service:model-proxy:older-build", "service:tool gateway:not-running"}
	if strings.Join(ids, " | ") != strings.Join(want, " | ") {
		t.Errorf("attention IDs:\n got  %v\n want %v", ids, want)
	}
}

func TestAttentionID_LeadingPunctuationMakesNoLeadingDash(t *testing.T) {
	if got := AttentionID("x", "", "(2) servers down"); got != "service:x:2-servers-down" {
		t.Errorf("got %q", got)
	}
}

// olderBuild compares release versions (GoReleaser's 0.15.0 or v0.15.0) as well as git describe builds of one tag;
// a version it cannot read is never called older.
func TestOlderBuild_Versions(t *testing.T) {
	cases := []struct {
		service, cli string
		want         string // "" when not older
	}{
		{"0.14.0", "0.15.0", "build 0.14.0 is older than the CLI (0.15.0)"},
		{"v0.14.0", "0.14.1", "build v0.14.0 is older than the CLI (0.14.1)"},
		{"v0.14.9", "v1.0.0", "build v0.14.9 is older than the CLI (v1.0.0)"},
		{"v0.14.0-695-gabc", "v0.14.0-700-gdef", "build 695 is older than the CLI (700)"},
		{"v0.14.0-699-gabc", "v0.14.0-700-gdef", "build 699 is older than the CLI (700)"},
		{"v0.14.0-700-gdef", "v0.15.0", "build v0.14.0-700 is older than the CLI (v0.15.0)"},
		{"v0.15.0", "v0.15.0-3-gdef", "build v0.15.0 is older than the CLI (v0.15.0-3)"},
		{"v0.15.0", "v0.14.0-700-gdef", ""},
		{"v0.14.0-700-gdef", "v0.14.0-700-gdef", ""},
		{"v0.15.0", "0.15.0", ""},
		{"v0.14.0-701-gabc", "v0.14.0-700-gdef", ""},
		{"v1.0.0", "v0.99.99", ""},
		{"v0.15.0", "v0.15.1-rc1", ""},
		{"v0.14.0-700-gdef-dirty", "v0.15.0", ""},
		{"v0.14.0", "v0.15.0-2-gabc-dirty", ""},
		{"398934a7", "v0.15.0", ""},
		{"v0.14.0", "398934a7", ""},
		{"", "v0.15.0", ""},
		{"v0.14.0", "", ""},
		{"dev", "v0.15.0", ""},
	}
	for _, tc := range cases {
		got, older := olderBuild(&ServiceStatus{Build: tc.service}, tc.cli)
		if got != tc.want || older != (tc.want != "") {
			t.Errorf("olderBuild(%q, CLI %q) = %q, %v; want %q", tc.service, tc.cli, got, older, tc.want)
		}
	}
	// A build note (restart pending) already says it; no second item.
	if _, older := olderBuild(&ServiceStatus{Build: "0.14.0", BuildNote: "restart pending"}, "0.15.0"); older {
		t.Error("a row with a build note was called older")
	}
}

// A probe's RestartCaveat (what can keep its restart from taking effect) is said in every problem its restart fixes:
// the unhealthy reason, the older build and a probe that gave no answer in time. The fix stays the bare command; a
// problem with another fix, and a row with no caveat, are left as they are.
func TestServicesOverview_RestartCaveatIsInTheProblemsTheRestartFixes(t *testing.T) {
	const cliBuild = "v0.14.0-184-g398934a7"
	const fix, caveat = "launchctl kickstart -k gui/$(id -u)/com.aimux.remote-serve", "the job runs /old/aimux"
	own := Attention{Problem: "1 of 5 backends down (slack)", Fix: "aimux mcp proxy status"}
	for _, tt := range []struct {
		name   string
		row    ServiceStatus
		caveat string
		want   []Attention
	}{
		{"no health answer", ServiceStatus{State: ServiceDegraded, Reason: "no health answer"}, caveat,
			[]Attention{{Problem: "no health answer; " + caveat, Fix: fix}}},
		{"older build", ServiceStatus{State: ServiceOK, Build: "v0.14.0-128-gd7cf3658"}, caveat,
			[]Attention{{Problem: "build 128 is older than the CLI (184); " + caveat, Fix: fix, Kind: AttentionOlderBuild}}},
		{"own item keeps its words", ServiceStatus{State: ServiceDegraded, Reason: "slow", Attention: []Attention{own}}, caveat,
			[]Attention{{Problem: "slow; " + caveat, Fix: fix}, own}},
		{"no caveat", ServiceStatus{State: ServiceDegraded, Reason: "no health answer", Build: "v0.14.0-128-gd7cf3658"}, "",
			[]Attention{{Problem: "no health answer", Fix: fix}, {Problem: "build 128 is older than the CLI (184)", Fix: fix, Kind: AttentionOlderBuild}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := tt.row
			row.Name, row.RestartFix, row.RestartCaveat = "remote serve", fix, tt.caveat
			probes := []StatusProbe{{Name: row.Name, Run: func(context.Context) ServiceStatus { return row }}}
			got := ServicesOverview(t.Context(), cliBuild, probes, time.Second)
			if !slices.Equal(got.Services[0].Attention, tt.want) {
				t.Errorf("attention = %+v, want %+v", got.Services[0].Attention, tt.want)
			}
		})
	}
	// A probe that gives no answer in time: the row it is given carries the probe's caveat too.
	probes := []StatusProbe{{Name: "remote serve", RestartFix: fix, RestartCaveat: caveat, Run: func(ctx context.Context) ServiceStatus {
		<-ctx.Done()
		return ServiceStatus{}
	}}}
	got := ServicesOverview(t.Context(), cliBuild, probes, 50*time.Millisecond)
	if want := []Attention{{Problem: "no answer in 50ms; " + caveat, Fix: fix}}; !slices.Equal(got.Services[0].Attention, want) {
		t.Errorf("timed-out attention = %+v, want %+v", got.Services[0].Attention, want)
	}
}

// An item's ID is built from its problem before the restart caveat is added, so the needs-you watcher, which keys
// on it, does not notify again when only the caveat's words change: the overview's list and the
// System overview's items give the same ID with no caveat, with one, and with another job path.
func TestServicesOverview_RestartCaveatLeavesTheIDAlone(t *testing.T) {
	const fix = "launchctl kickstart -k gui/$(id -u)/com.aimux.remote-serve"
	wingman := "if Wingman's fallback holds the socket, the restarted serve refuses"
	for _, caveat := range []string{"", wingman,
		"one more fact, /a/aimux; " + wingman,
		"one more fact, /c/aimux; " + wingman} {
		row := ServiceStatus{ID: "remote-serve", Name: "remote serve", State: ServiceDegraded, Reason: "no health answer",
			Build: "v0.14.0-128-gd7cf3658", RestartFix: fix, RestartCaveat: caveat}
		probes := []StatusProbe{{ID: row.ID, Name: row.Name, Run: func(context.Context) ServiceStatus { return row }}}
		o := ServicesOverview(t.Context(), "v0.14.0-184-g398934a7", probes, time.Second)
		var ids []string
		for _, item := range o.Attention() {
			ids = append(ids, item.ID)
		}
		for _, n := range SystemOverview(SystemSnapshot{At: time.Now(), Services: o}).NeedsYou {
			if n.Service == "remote-serve" {
				ids = append(ids, n.ID)
			}
		}
		want := []string{"service:remote-serve:no-health-answer", "service:remote-serve:older-build",
			"service:remote-serve:no-health-answer", "service:remote-serve:older-build"}
		if !slices.Equal(ids, want) {
			t.Errorf("caveat %q: IDs %q, want %q", caveat, ids, want)
		}
	}
}

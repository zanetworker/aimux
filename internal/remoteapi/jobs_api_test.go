package remoteapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/jobs"
	"github.com/zanetworker/aimux/internal/remoteapi/devicelogin"
)

// withJobs gives api two jobs: one failed, with a log, and one without.
func withJobs(api *API) (asked *[]int) {
	asked = &[]int{}
	api.Jobs = func(context.Context) (jobs.Listing, error) {
		return jobs.Listing{Warning: "the health command failed: exit status 1: /Users/me/private/health.py: token abc", Jobs: []jobs.Job{
			{Name: "site-map", Label: "com.me.site-map", State: jobs.Failed, Schedule: "daily 07:30", LastRun: "2026-12-30 07:30",
				Problem: "exit code 1", Description: "Draws the map.", LogPath: "/Users/me/private/map.log"},
			{Name: "backup", Label: "com.me.backup", State: jobs.OK, Running: true, Schedule: "always on"},
		}}, nil
	}
	api.JobLog = func(_ context.Context, name string, lines int) (jobs.Log, error) {
		*asked = append(*asked, lines)
		switch name {
		case "com.me.site-map":
			return jobs.Log{Job: "site-map", Path: "/Users/me/private/map.log", Lines: []string{"start", "it broke"}}, nil
		case "com.me.backup":
			return jobs.Log{}, jobs.ErrNoLog
		case "com.me.torn":
			return jobs.Log{}, errors.New("read /Users/me/private/torn.log: input/output error")
		}
		return jobs.Log{}, jobs.ErrNoJob
	}
	api.JobActs = func(name, _ string) bool { return name == "site-map" }
	api.JobAct = func(_ context.Context, job, action string) (string, error) {
		switch job {
		case "com.me.site-map":
			return "site-map: " + action, nil
		case "com.me.busy":
			return "", fmt.Errorf("busy: %w", jobs.ErrRunning)
		case "com.me.old":
			return "", fmt.Errorf("old: %w", jobs.ErrOff)
		case "com.me.torn":
			return "", errors.New("launchctl bootout: /Users/me/private: exit status 5")
		case "com.me.backup":
			return "", jobs.ErrNotRemote
		}
		return "", jobs.ErrNoJob
	}
	return asked
}

func jobsRig(t *testing.T) (*loginRig, *API, *[]int) {
	t.Helper()
	var api *API
	var asked *[]int
	r := newLoginAPIWith(t, &fakeBackend{}, func(a *API) { api = a; asked = withJobs(a) })
	return r, api, asked
}

func TestJobs_APairedDeviceReadsTheListAndALog(t *testing.T) {
	r, _, asked := jobsRig(t)
	token := r.pair("iphone")
	status, body := r.do("GET", "/v1/jobs", "", token)
	if status != 200 || body["warning"] != healthDownOnPhone {
		t.Fatalf("%d %v", status, body)
	}
	list := body["jobs"].([]any)
	first, second := list[0].(map[string]any), list[1].(map[string]any)
	if first["label"] != "com.me.site-map" || first["state"] != "failed" || first["problem"] != "exit code 1" || first["hasLog"] != true ||
		!strings.HasSuffix(first["lastRun"].(string), "Z") {
		t.Errorf("first = %v", first)
	}
	if first["canAct"] != true || second["canAct"] != nil {
		t.Errorf("canAct: %v, %v; want only the listed job", first["canAct"], second["canAct"])
	}
	if second["running"] != true || second["hasLog"] != false || second["lastRun"] != nil {
		t.Errorf("second = %v", second)
	}
	status, body = r.do("GET", "/v1/jobs/com.me.site-map/log", "", token)
	if status != 200 || body["job"] != "site-map" || len(body["lines"].([]any)) != 2 {
		t.Errorf("log: %d %v", status, body)
	}
	if status, _ = r.do("GET", "/v1/jobs/com.me.site-map/log?lines=7", "", token); status != 200 || !slices.Equal(*asked, []int{200, 7}) {
		t.Errorf("lines asked for: %v, status %d", *asked, status)
	}
}

// remote serve's own log can be a job's log, which the phone reads: the health command's words stay out of it too.
func TestJobs_TheServersLogHoldsNoHealthOutput(t *testing.T) {
	r, api, _ := jobsRig(t)
	buf := &syncBuffer{}
	api.Log = buf
	token := r.pair("iphone")
	r.do("GET", "/v1/jobs", "", token)
	r.do("GET", "/v1/jobs/com.me.torn/log", "", token)
	if log := buf.String(); !strings.Contains(log, "com.me.torn") || !strings.Contains(log, "health command failed") || strings.Contains(log, "token abc") || strings.Contains(log, "/Users/") {
		t.Errorf("log = %q, want that the health command failed and none of its output", log)
	}
}

func TestJobs_NothingIsCached(t *testing.T) {
	r, _, _ := jobsRig(t)
	token := r.pair("iphone")
	for _, p := range []string{"/v1/jobs", "/v1/jobs/com.me.site-map/log"} {
		resp, err := http.DefaultClient.Do(r.req("GET", p, "", token))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control %q, want no-store", p, got)
		}
	}
}

func TestJobs_LogRefusals(t *testing.T) {
	r, _, asked := jobsRig(t)
	token := r.pair("iphone")
	for path, want := range map[string]struct {
		status int
		code   string
	}{
		"/v1/jobs/nope/log":                    {404, "not_found"},
		"/v1/jobs/com.me.backup/log":           {404, "not_found"},
		"/v1/jobs/com.me.torn/log":             {500, "internal"},
		"/v1/jobs/com.me.site-map/log?lines=0": {400, "bad_request"},
		"/v1/jobs/com.me.site-map/log?lines=x": {400, "bad_request"},
	} {
		status, body := r.do("GET", path, "", token)
		if status != want.status || body["code"] != want.code || strings.Contains(body["error"].(string), "/Users/") {
			t.Errorf("%s: %d %v, want %d %s and no path of the Mac", path, status, body, want.status, want.code)
		}
	}
	*asked = nil
	if status, _ := r.do("GET", "/v1/jobs/com.me.site-map/log?lines=999999", "", token); status != 200 || !slices.Equal(*asked, []int{2000}) {
		t.Errorf("a huge count: status %d, asked for %v, want 2000", status, *asked)
	}
}

// A log can hold anything a job printed: only a paired device reads it.
func TestJobs_OnlyForPairedDevices(t *testing.T) {
	r, api, asked := jobsRig(t)
	paths := []string{"/v1/jobs", "/v1/jobs/com.me.site-map/log"}
	for _, p := range paths {
		if status, body := r.do("GET", p, "", ""); status != 401 || body["code"] != "login_required" {
			t.Errorf("without a session %s: %d %v", p, status, body)
		}
		for _, client := range []string{"cli", "wingman", "", "device"} {
			if rec, body := localDo(t, api.LocalHandler(client), "GET", p, "", nil); rec.Code != 403 || body["code"] != "forbidden_for_client" {
				t.Errorf("%s over its socket %s: %d %v", client, p, rec.Code, body)
			}
		}
	}
	api.DeviceLogin = nil // the tailnet check alone
	h := api.Handler([]string{testLogin}, []string{"127.0.0.1"})
	c := newContract(t, h)
	for _, p := range paths {
		if status, body := c.call("GET", p, "", testLogin); status != 403 || body["code"] != "disabled" {
			t.Errorf("without device login %s: %d %v", p, status, body)
		}
	}
	if len(*asked) != 0 {
		t.Errorf("a refused request read a log")
	}
}

func TestJobs_OfferedOnlyWhereTheyWork(t *testing.T) {
	has := func(h http.Handler) bool {
		_, body := newContract(t, h).call("GET", "/v1/health", "", testLogin)
		return slices.Contains(body["capabilities"].([]any), any(CapJobs))
	}
	dl, err := devicelogin.NewServer(devicelogin.Options{Store: devicelogin.Open(t.TempDir()), Login: func(req *http.Request) string { return LoginFrom(req.Context()) }})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ login, jobs, want bool }{
		"login and jobs": {true, true, true}, "no login": {false, true, false}, "no jobs": {true, false, false},
	} {
		api := &API{Broker: NewBroker(BrokerDeps{}, BrokerOptions{})}
		if tc.login {
			api.DeviceLogin = dl
		}
		if tc.jobs {
			withJobs(api)
		}
		if got := has(api.Handler([]string{testLogin}, []string{"127.0.0.1"})); got != tc.want {
			t.Errorf("%s: offered = %v, want %v", name, got, tc.want)
		}
	}
}

func TestJobs_APairedDeviceActsOnAJob(t *testing.T) {
	r, api, _ := jobsRig(t)
	token := r.pair("iphone")
	for path, want := range map[string]struct {
		status int
		code   string
	}{
		"com.me.site-map/run": {200, ""}, "com.me.site-map/pause": {200, ""}, "com.me.site-map/resume": {200, ""},
		"nope/run": {404, "not_found"}, "com.me.backup/run": {403, "job_not_allowed"}, "com.me.busy/pause": {409, "job_running"},
		"com.me.old/run": {409, "job_off"}, "com.me.torn/pause": {500, "internal"},
	} {
		status, body := r.do("POST", "/v1/jobs/"+path, "", token)
		code, _ := body["code"].(string)
		if text := fmt.Sprint(body); status != want.status || code != want.code || strings.Contains(text, "/Users/") {
			t.Errorf("%s: %d %v, want %d %s and no path of the Mac", path, status, body, want.status, want.code)
		}
		if _, action, _ := strings.Cut(path, "/"); status == 200 && body["message"] != "site-map: "+action {
			t.Errorf("%s did %v", path, body["message"])
		}
	}
	found := 0
	for _, l := range auditLines(t, r.audit.String()) {
		if l["job"] == "com.me.site-map" && l["result"] == "ok" || l["job"] == "com.me.backup" && l["action"] == "job_run" && l["result"] == "http_403" {
			found++
		}
	}
	if found != 4 {
		t.Errorf("%d of the 4 audit lines in:\n%s", found, r.audit.String())
	}
	api.JobAct = nil
	if status, body := r.do("POST", "/v1/jobs/com.me.site-map/run", "", token); status != 403 || body["code"] != "job_not_allowed" {
		t.Errorf("a server that acts on none: %d %v", status, body)
	}
}

func TestJobs_ActingNeedsAPairedDevice(t *testing.T) {
	r, api, _ := jobsRig(t)
	acted := false
	api.JobAct = func(context.Context, string, string) (string, error) { acted = true; return "", nil }
	for _, action := range []string{"run", "pause", "resume"} {
		p := "/v1/jobs/com.me.site-map/" + action
		if status, _ := r.do("POST", p, "", ""); status != 401 {
			t.Errorf("without a session %s: %d", p, status)
		}
		for _, client := range []string{"cli", "wingman", "", "device"} {
			if rec, _ := localDo(t, api.LocalHandler(client), "POST", p, "", nil); rec.Code != 403 {
				t.Errorf("%s over its socket %s: %d", client, p, rec.Code)
			}
		}
	}
	if acted {
		t.Error("a refused request acted")
	}
}

package remoteapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/zanetworker/aimux/internal/jobs"
	"github.com/zanetworker/aimux/internal/remoteapi/devicelogin"
)

// JobsList is GET /v1/jobs: the launchd jobs on the Mac, what to look at first on top.
type JobsList struct {
	Jobs []JobInfo `json:"jobs"`
	// Warning says that the owner's health command failed; the reason stays on the Mac.
	Warning string `json:"warning,omitempty"`
}

// JobInfo is one job. Its log's path stays on the Mac.
type JobInfo struct {
	Label       string     `json:"label"`
	Name        string     `json:"name"`
	State       jobs.State `json:"state"`
	Running     bool       `json:"running"`
	Schedule    string     `json:"schedule,omitempty"`
	LastRun     *time.Time `json:"lastRun,omitempty"`
	Problem     string     `json:"problem,omitempty"`
	Description string     `json:"description,omitempty"`
	HasLog      bool       `json:"hasLog"`
}

// JobLogText is GET /v1/jobs/{job}/log.
type JobLogText struct {
	Job   string   `json:"job"`
	Lines []string `json:"lines"`
}

var (
	errJobsNeedLogin = errors.New("jobs need device login: a job's log can hold anything the job printed")
	errJobLogUnread  = errors.New("the log could not be read on the Mac")
	errJobsUnread    = errors.New("the jobs could not be read on the Mac")
)

// jobsOn reports whether this server offers the jobs: only with device login on.
func (a *API) jobsOn() bool { return a.Jobs != nil && a.JobLog != nil && a.DeviceLogin != nil }

// healthDownOnPhone stands for why the health command failed: its own words can hold paths and secrets.
const healthDownOnPhone = "Your health command failed on the Mac, so a run that ended with exit code 0 shows as unknown. aimux jobs says why."

// jobsAllowed answers a request that may not see the jobs. Only one that DeviceLogin's middleware admitted with a
// session may: a local socket never passes it, whatever its client is called.
func (a *API) jobsAllowed(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store") // nothing of it outlives the login
	_, paired := devicelogin.SessionFrom(r.Context())
	_, local := r.Context().Value(localClientKey{}).(string)
	switch {
	case local || a.clientOf(r) != clientDevice:
		writeError(w, http.StatusForbidden, "forbidden_for_client", errForbiddenForClient)
	case a.Jobs == nil || a.JobLog == nil:
		writeError(w, http.StatusNotFound, "not_supported", errors.New("this server does not list jobs"))
	case !a.jobsOn():
		writeError(w, http.StatusForbidden, "disabled", errJobsNeedLogin)
	case !paired:
		writeError(w, http.StatusUnauthorized, "login_required", errJobsNeedLogin)
	default:
		return true
	}
	return false
}

func (a *API) listJobs(w http.ResponseWriter, r *http.Request) {
	if !a.jobsAllowed(w, r) {
		return
	}
	l, err := a.Jobs(r.Context())
	if err != nil {
		a.logf("jobs: %v", err)
		writeError(w, http.StatusInternalServerError, "internal", errJobsUnread)
		return
	}
	out := JobsList{Jobs: make([]JobInfo, len(l.Jobs))}
	if l.Warning != "" {
		a.logf("jobs: the health command failed; aimux jobs says why") // no output of it: this log can be a job's, which the phone reads
		out.Warning = healthDownOnPhone
	}
	for i, j := range l.Jobs {
		out.Jobs[i] = JobInfo{Label: j.Label, Name: j.Name, State: j.State, Running: j.Running, Schedule: j.Schedule,
			Problem: j.Problem, Description: j.Description, HasLog: j.LogPath != ""}
		if at, err := time.ParseInLocation("2006-01-02 15:04", j.LastRun, time.Local); err == nil {
			at = at.UTC() // the phone can be in another time zone
			out.Jobs[i].LastRun = &at
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) jobLog(w http.ResponseWriter, r *http.Request) {
	if !a.jobsAllowed(w, r) {
		return
	}
	lines, err := intParam(r, "lines", 200, 2000)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	log, err := a.JobLog(r.Context(), r.PathValue("job"), lines)
	switch {
	case errors.Is(err, jobs.ErrNoJob):
		writeError(w, http.StatusNotFound, "not_found", jobs.ErrNoJob)
	case errors.Is(err, jobs.ErrNoLog):
		writeError(w, http.StatusNotFound, "not_found", jobs.ErrNoLog)
	case err != nil:
		a.logf("log of job %s: it could not be read; aimux jobs logs says why", r.PathValue("job")) // no path, as above
		writeError(w, http.StatusInternalServerError, "internal", errJobLogUnread)
	default:
		writeJSON(w, http.StatusOK, JobLogText{Job: log.Job, Lines: append([]string{}, log.Lines...)})
	}
}

# Jobs: see and run recurring work, on this Mac or in OpenShell

Status: approved. Steps 1 to 3 are built in the CLI, the TUI and the web client. OpenShell on Kubernetes is next; the iPhone app comes last. Roadmap: 8a (schedule and trigger runs), 8b (run work beyond the local machine).

## Summary

aimux gets a Jobs view: every recurring job, when it last ran, whether it worked, and its log. The owner can run or pause a job, from the terminal or the phone. A job runs in one of two places: on this Mac through launchd, or in an OpenShell sandbox. Where that sandbox lives (Podman on the Mac, or a Kubernetes cluster) is the OpenShell gateway's setting, not aimux's. AWS and other clouds are out of scope.

## Why

People who run agents on a schedule collect launchd jobs, dozens of them. Two problems follow:

- A Mac on battery sleeps after a minute or so. Jobs then run in short wake-ups: one that takes an hour can take six.
- Seeing what failed, and why, means finding and reading logs by hand on the Mac.

## Words

- **Job:** a command with a schedule and a place to run. It repeats.
- **Run:** one execution of a job: start, end, exit code, log.
- **Task** keeps its meaning from the Tasks spec: something to get done once. A job may add tasks later; a job is not a task.

## Decisions

1. **launchd keeps the time.** aimux does not run a scheduler. If aimux is broken, local jobs still run.
2. **Two providers: `launchd` and `openshell`.** One OpenShell provider covers Podman and Kubernetes; the job names a gateway.
3. **An OpenShell run is one detached sandbox**, `openshell sandbox create --detach --label aimux.job=<name> -- <command>`. OpenShell runs the command to its end and keeps the exit code. Create returning 0 means "submitted", never "the job worked".
4. **A small run journal on the Mac.** OpenShell is the authority on how a run went; the journal records what OpenShell cannot know: that a run was claimed, which sandbox it got, and whether its results were collected and published. It is one `run.json` per run, and a file lock makes one process at a time the owner of a job.
5. **The Mac starts OpenShell jobs, and may sleep afterwards.** `aimux jobs apply` makes each one a launchd job that starts `aimux jobs exec <name>`, which submits the run, waits for its end and collects. So the list, logs, run, pause and the phone work on it with no code of their own. A remote gateway finishes the run without the Mac; the waiting goes on at the next wake. A local gateway (Podman) sleeps with the Mac. If the Mac is asleep at the scheduled time, the job starts at the next wake. A clock in the cluster is a later step, only if late starts turn out to matter.
6. **No GitHub credentials in the sandbox**, as in the Tasks spec. A run leaves its results in the sandbox; aimux collects them on the Mac and publishes them the way local jobs do.
7. **Existing jobs are not rewritten.** The launchd provider reads what is there.

## Interface

No provider interface: an OpenShell job is a launchd job, so there is one kind of job to list, read, run and pause.

Job: name, label, state, running, schedule, last run, paused, problem, log.
State: `failed`, `overdue`, `waiting` (for power or a turn), `unknown`, `ok`, `off`; running now is separate, so it never hides a failure.

## The two providers

**launchd.** Works with no setup: lists the job files in `~/Library/LaunchAgents`, reads each schedule from its file and asks `launchctl print` whether it runs, how it last exited and where it logs. An exit code misses a script that fails and exits 0, so an optional health command that prints JSON overrides it; while that command itself fails, exit code 0 shows as `unknown`. Step 2 runs with `launchctl kickstart`, pauses with `launchctl disable` plus `bootout`, resumes with `enable` plus `bootstrap` without starting the job. `bootout` can stop a run in progress, so pausing a running job is refused. The launchctl code is shared with the existing one (`cmd/aimux/cmd/setup_parts.go`), except its restart path, which starts the job at once.

**openshell.** Reads job definitions from the config. The schedule is a launchd plist aimux writes, whose command is `aimux jobs exec <name>`. State comes from that command's exit code, as for any launchd job. A run goes through these steps:

1. **Claim.** Write a unique run name to the journal, atomically. A second run is refused while one is claimed, being created or running.
2. **Submit.** Create the sandbox under that name; record gateway, workspace and sandbox id. The gateway keeps creating after its client disconnects, so after a crash aimux looks the name up before it tries again.
3. **Collect.** The job writes its results and its log to files in the sandbox, because `openshell logs` leaves out the command's own output. aimux copies them after the run ends, or at the next wake.
4. **Publish**, recorded separately, so a failed push is retried without running the job again.

**Ownership.** Labels are for finding sandboxes, not for proving they are ours: any client can set the same label. aimux checks the recorded id before it collects or deletes. OpenShell deletes by name, with no way to require an id, so automatic cleanup runs only on the local gateway; on a shared one aimux lists what can be deleted. A run whose results are not collected is never deleted.

`sandboxlaunch.Ensure` is not reused: it replaces finished sandboxes and starts `sleep infinity`. Nor is its `Download`, which runs `cat` inside a live sandbox.

```yaml
# ~/.aimux/config.yaml
jobs:
  launchd:
    label_prefixes: [com.me.]          # optional; none lists every job
    health_command: [python3, ~/scripts/job_health.py]   # optional
  remote_run: [nightly-report]         # jobs the phone may start or pause; empty by default
  openshell:
    - name: web-research
      gateway: my-cluster              # an `openshell gateway list` name
      image: ghcr.io/example/jobs:1.0
      schedule: "Sun,Wed 01:00"
      command: [/jobs/web-research]
      policy: policies/competitive.yaml
      providers: [claude]
```

## What the owner sees

- `aimux jobs` lists jobs, failed first; `aimux jobs logs|run|pause|resume <name>`.
- A Jobs view in the TUI and the web dashboard with the same rows.
- On the phone: list and logs. Run and pause only for jobs in `remote_run`, checked on the server and written to the audit log. Logs, run and pause always need a paired device: today, without device login, requests are neither checked nor audited (`internal/remoteapi/api.go`), so these routes are off in that mode.

## Steps

1. **See (Mac).** List and logs in the CLI and TUI, then the phone. Done when it works with no setup, and agrees with a configured health command on all jobs.
2. **Act (Mac).** Run, pause, resume, with the phone allowlist.
3. **OpenShell on Podman.** One small job, end to end. Done when results arrive after the Mac was disconnected mid-run, and killing aimux during create leads to one run, not two.
4. **OpenShell on Kubernetes.** The same job, only the gateway changed. Done when a run finishes while the Mac sleeps.
5. **Move real jobs**, one at a time, starting with `web-research`.

## What the OpenShell trial showed

On the local gateway (Podman, OpenShell 0.1.7), with small detached sandboxes:

- **The run and its exit code are kept.** After the command ends, `sandbox get -o json` gives phase `Completed` with `exit_code` 0, or phase `Error` with the command's own code. Phase `Error` alone does not say that the sandbox broke.
- **Results can be collected after the end.** `sandbox download` works on a finished sandbox, and leaves its state as it was. The image must have `tar`.
- **The command's output is not in `openshell logs`**, so the run writes its output to a file next to its results.
- **A lost client does not lose the run.** With the client killed 3 seconds into create, the sandbox was still created and ran once.
- **A name is used once.** A second create under the same name is refused, which backs up the journal's claim.
- **`sandbox start` runs the command again.** aimux never calls it on a finished run.
- **A sandbox name has at most 19 characters**, so it is the start of the job's name and ten random characters; the label holds the whole name.
- **A sandbox is a run's own** by the gateway's id. While that is not known yet (the client was cut off during create), by a random label only that run has.
- **`OPENSHELL_GATEWAY_ENDPOINT` wins over `-g`**, so aimux takes the gateway and workspace variables out of the environment it gives openshell.
- **A Podman machine's clock stops while the Mac sleeps.** Until it is set right, every new sandbox ends at once with "Container exited with code 1".
- **Create takes 25 to 70 seconds** the first time an image is used, a few after that, and an image that cannot be pulled fails in create and leaves no sandbox.

Still open: the same on Kubernetes, and which provider keeps an unattended `claude -p` logged in.

## Not now

AWS, a scheduler in the cluster, chains of jobs, editing schedules in aimux, moving all jobs.

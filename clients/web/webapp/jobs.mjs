import { dot, dotRow, el, errorBanner, relativeTime, section, sectionLabel } from './rows.mjs';

// The Jobs tab: the launchd jobs on the Mac (`aimux jobs`), what went wrong on top, and a job's log.
// It reads only. Job names, reasons and log lines are shown as text, never parsed as HTML.

const LOG_LINES = 500;

// The list in a reply; a reply cut off halfway has none.
function whole(list) {
  if (!Array.isArray(list)) throw new Error('The reply from your Mac was cut off.');
  return list;
}

// The jobs as last read, and the open log. A failed read keeps the jobs read before.
export class JobsModel {
  constructor({ api, now = Date.now }) {
    this.api = api;
    this.now = now;
    this.jobs = [];
    this.warning = '';
    this.loaded = false;
    this.error = null;
    this.log = null; // {label, lines, error}: lines is null until it is read
  }

  async refresh() {
    try {
      const r = await this.api('GET', '/v1/jobs');
      this.jobs = whole(r.jobs);
      this.warning = r.warning || '';
      this.loaded = true;
      this.error = null;
    } catch (e) {
      this.error = e;
    }
  }

  // Reads a job's log; one opened after it, or closed, wins over a slow answer.
  async openLog(label) {
    const log = { label, lines: null, error: null };
    this.log = log;
    try {
      const r = await this.api('GET', '/v1/jobs/' + encodeURIComponent(label) + '/log?lines=' + LOG_LINES);
      log.lines = whole(r.lines);
    } catch (e) {
      log.error = e;
    }
  }

  closeLog() { this.log = null; }

  job(label) { return this.jobs.find((j) => j.label === label); }
}

const needsALook = (job) => job.state === 'failed' || job.state === 'overdue';
const STATE_WORD = { failed: 'Failed', overdue: 'Overdue', waiting: 'Waiting', unknown: 'Unknown', ok: 'OK', off: 'Off' };
const STATE_NOTE = { overdue: 'Overdue', waiting: 'Waiting', off: 'Not loaded, so it will not start' };

// Whether it runs now, in words; after a run that went wrong it runs again.
const runningNote = (job) => (!job.running ? '' : needsALook(job) ? 'Running again' : 'Running');

// Red for what went wrong, green while it runs, grey otherwise; the words are for a screen reader.
function jobDot(job) {
  const d = dot(needsALook(job) ? 'failed' : job.running ? 'working' : 'idle');
  const word = STATE_WORD[job.state] || job.state;
  d.setAttribute('aria-label', !job.running ? word : needsALook(job) ? word + ', running again' : 'Running');
  return d;
}

function jobRow(job, ui, now) {
  const detail = el('span', 'detail stack');
  if (job.problem) detail.append(el('span', needsALook(job) ? 'snippet job-reason' : 'snippet', job.problem));
  const quiet = [job.schedule, job.state === 'unknown' && !job.problem && 'Not known if it worked', STATE_NOTE[job.state], runningNote(job)].filter(Boolean).join(' · ');
  if (quiet) detail.append(el('span', 'detail place', quiet));
  const row = dotRow({
    status: 'idle', title: job.name, detail,
    time: job.running ? now : job.lastRun ? Date.parse(job.lastRun) : undefined, now,
    onClick: job.hasLog ? () => ui.open(job.label) : undefined,
    tag: job.hasLog ? 'button' : 'div',
  });
  row.children[0].remove();
  row.insertBefore(jobDot(job), row.children[0]);
  row.dataset.focus = 'job:' + job.label;
  return row;
}

// The list: {summary, body}.
export function renderJobs(model, ui) {
  const bad = model.jobs.filter(needsALook), rest = model.jobs.filter((j) => !needsALook(j));
  const n = model.jobs.length;
  const count = n === 1 ? '1 job' : n + ' jobs';
  const summary = el('p', 'summary', !model.loaded ? '' : bad.length ? count + ' · ' + bad.length + (bad.length === 1 ? ' needs' : ' need') + ' a look' : count);
  const body = [];
  if (model.error) body.push(errorBanner('Could not read the jobs', model.error.message, () => ui.refresh()));
  if (model.warning) body.push(el('p', 'job-warning', model.warning));
  const now = model.now();
  const rows = (jobs) => jobs.map((j) => jobRow(j, ui, now));
  if (bad.length) body.push(section(sectionLabel('Needs a look'), ...rows(bad)));
  if (rest.length) body.push(section(bad.length ? sectionLabel('Other jobs') : null, ...rows(rest)));
  if (!n && !model.error) body.push(el('p', 'empty', model.loaded ? 'No launchd jobs on your Mac.' : 'Loading jobs…'));
  return { summary, body };
}

// An open log: {title, summary, body}.
export function renderJobLog(model, ui) {
  const { label, lines, error } = model.log;
  const job = model.job(label);
  const summary = el('div', 'job-about');
  if (job?.problem) summary.append(el('p', 'job-problem', job.problem));
  if (job?.description) summary.append(el('p', 'summary', job.description));
  const ran = !job ? '' : runningNote(job) || (job.lastRun ? 'Last run ' + relativeTime(Date.parse(job.lastRun), model.now()) : '');
  const quiet = [job?.schedule, ran].filter(Boolean).join(' · ');
  if (quiet) summary.append(el('p', 'summary', quiet));
  let body;
  if (error) body = errorBanner('Could not read the log', error.message, () => ui.open(label));
  else if (lines === null) body = el('p', 'empty', 'Loading the log…');
  else if (!lines.length) body = el('p', 'empty', 'The log is empty.');
  else {
    body = el('pre', 'card job-log', lines.join('\n'));
    body.tabIndex = 0; // it scrolls: a keyboard must reach it
    body.setAttribute('aria-label', 'Log');
  }
  return { title: job?.name || label, summary, body: [body] };
}

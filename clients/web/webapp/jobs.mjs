import { dot, dotRow, el, errorBanner, relativeTime, section, sectionLabel } from './rows.mjs';

// The Jobs tab: the launchd jobs on the Mac (`aimux jobs`), what went wrong on top, and a job's log.
// It runs, pauses and resumes the jobs the owner lists for the phone (canAct). Job names, reasons and log lines are shown as text, never parsed as HTML.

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
    this.asked = 0; // readings asked for, and the newest that came back: an older one that comes late does not count
    this.came = 0;
    this.warning = '';
    this.loaded = false;
    this.error = null;
    this.log = null; // {label, lines, error}: lines is null until it is read
    this.doing = null; // {label, asked, busy, said, error}: what is asked of the open job, and what came of it
  }

  async refresh() {
    const nth = ++this.asked;
    const newest = () => nth > this.came && !!(this.came = nth);
    try {
      const r = await this.api('GET', '/v1/jobs');
      const jobs = whole(r.jobs);
      if (!newest()) return;
      this.jobs = jobs;
      this.warning = r.warning || '';
      this.loaded = true;
      this.error = null;
    } catch (e) {
      if (newest()) this.error = e;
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

  closeLog() { this.log = null; this.doing = null; }

  // Run starts work, so it asks first; the second call with 'run' does it.
  async act(label, action) {
    if (this.doing?.busy) return;
    if (action === 'run' && !(this.doing?.label === label && this.doing.asked)) {
      this.doing = { label, asked: true };
      return;
    }
    const doing = { label, busy: true };
    this.doing = doing;
    try {
      const r = await this.api('POST', '/v1/jobs/' + encodeURIComponent(label) + '/' + action);
      doing.said = r.message || 'Done.';
      doing.ran = action === 'run';
    } catch (e) {
      doing.error = e;
    }
    await this.refresh(); // also after an error: the job may stand differently than it looked
    doing.busy = false;
  }

  // How the open log's job stands, to notice when that changed.
  standing() {
    const j = this.log && this.job(this.log.label);
    return j ? JSON.stringify([j.state, j.running, j.paused, j.canAct, j.lastRun, j.problem]) : '';
  }

  // Whether the open log's job was started from here and still runs.
  following() { return !!(this.log && this.doing?.label === this.log.label && this.doing.ran && this.job(this.log.label)?.running); }

  // Whether the run started from here has ended, once. act() reads the jobs before it is done, so while it is busy, or
  // when that reading failed, nothing is known yet.
  runEnded() {
    const doing = this.doing;
    if (!this.log || doing?.label !== this.log.label || !doing.ran || doing.busy || this.error || this.job(doing.label)?.running) return false;
    doing.ran = false;
    return true;
  }

  job(label) { return this.jobs.find((j) => j.label === label); }
}

const needsALook = (job) => job.state === 'failed' || job.state === 'overdue';
const STATE_WORD = { failed: 'Failed', overdue: 'Overdue', waiting: 'Waiting', unknown: 'Unknown', ok: 'OK', off: 'Off' };
const STATE_NOTE = { overdue: 'Overdue', waiting: 'Waiting', off: 'Not loaded, so it will not start' };
const stateNote = (job) => (job.paused ? 'Paused' : STATE_NOTE[job.state]);

// Whether it runs now, in words; after a run that went wrong it runs again.
const runningNote = (job) => (!job.running ? '' : needsALook(job) ? 'Running again' : 'Running');

// Red for what went wrong, green while it runs, grey otherwise; the words are for a screen reader.
function jobDot(job) {
  const d = dot(needsALook(job) ? 'failed' : job.running ? 'working' : 'idle');
  const word = job.paused ? 'Paused' : STATE_WORD[job.state] || job.state;
  d.setAttribute('aria-label', !job.running ? word : needsALook(job) ? word + ', running again' : 'Running');
  return d;
}

function jobRow(job, ui, now) {
  const detail = el('span', 'detail stack');
  if (job.problem) detail.append(el('span', needsALook(job) ? 'snippet job-reason' : 'snippet', job.problem));
  const quiet = [job.schedule, job.state === 'unknown' && !job.problem && 'Not known if it worked', stateNote(job), runningNote(job)].filter(Boolean).join(' · ');
  if (quiet) detail.append(el('span', 'detail place', quiet));
  const opens = job.hasLog || job.canAct;
  const row = dotRow({
    status: 'idle', title: job.name, detail,
    time: job.running ? now : job.lastRun ? Date.parse(job.lastRun) : undefined, now,
    onClick: opens ? () => ui.open(job.label) : undefined,
    tag: opens ? 'button' : 'div',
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

// The buttons of a job the phone may act on, and what came of the last one.
function jobActions(job, model, ui) {
  const doing = model.doing?.label === job.label ? model.doing : {};
  const box = el('div', 'job-actions');
  const button = (text, action, primary) => {
    const b = el('button', primary ? 'job-action primary' : 'job-action', text);
    b.type = 'button';
    b.disabled = !!doing.busy;
    b.dataset.focus = 'jobs:' + action;
    b.addEventListener('click', () => ui.act(job.label, action));
    return b;
  };
  if (doing.asked) box.append(button('Run it now', 'run', true), button('Cancel', 'cancel'));
  else if (job.paused || job.state === 'off') box.append(button('Resume', 'resume', true));
  else if (!job.running) box.append(button('Run now…', 'run'), button('Pause', 'pause'));
  const said = el('p', 'summary', doing.busy ? 'Working on it…' : doing.error ? doing.error.message : doing.said || '');
  said.setAttribute('role', 'status');
  return [box, said];
}

// An open log: {title, summary, body}.
export function renderJobLog(model, ui) {
  const { label, lines, error } = model.log;
  const job = model.job(label);
  const summary = el('div', 'job-about');
  if (job?.problem) summary.append(el('p', 'job-problem', job.problem));
  if (job?.description) summary.append(el('p', 'summary', job.description));
  const ran = !job ? '' : (job.paused && 'Paused') || runningNote(job) || (job.lastRun ? 'Last run ' + relativeTime(Date.parse(job.lastRun), model.now()) : '');
  const quiet = [job?.schedule, ran].filter(Boolean).join(' · ');
  if (quiet) summary.append(el('p', 'summary', quiet));
  const actions = job?.canAct ? jobActions(job, model, ui) : [];
  let body;
  if (job && !job.hasLog && !lines?.length && (!error || error.status === 404)) body = el('p', 'empty', 'It has written no log yet.');
  else if (error) body = errorBanner('Could not read the log', error.message, () => ui.open(label));
  else if (lines === null) body = el('p', 'empty', 'Loading the log…');
  else if (!lines.length) body = el('p', 'empty', 'The log is empty.');
  else {
    body = el('pre', 'card job-log', lines.join('\n'));
    body.tabIndex = 0; // it scrolls: a keyboard must reach it
    body.setAttribute('aria-label', 'Log');
  }
  return { title: job?.name || label, summary, body: [...actions, body] };
}

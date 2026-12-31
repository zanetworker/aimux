import { test } from 'node:test';
import assert from 'node:assert/strict';
import { fakeDocument, all, one, cls, fire } from './fakeDocument.test.mjs';
import { JobsModel, renderJobLog, renderJobs } from './jobs.mjs';

const NOW = new Date(2026, 11, 31, 12, 0).getTime(); // local noon: rows say Yesterday by the local day
const ago = (h) => new Date(NOW - h * 3600000).toISOString();
const LIST = {
  jobs: [
    { label: 'com.me.site-map', name: 'site-map', state: 'failed', running: false, schedule: 'daily 07:30', lastRun: ago(3), problem: 'the cluster asks for a login', hasLog: true },
    { label: 'com.me.sync', name: 'sync', state: 'failed', running: true, schedule: 'every 5 min', problem: 'exit code 3', hasLog: true },
    { label: 'com.me.backup', name: 'backup', state: 'ok', running: true, schedule: 'always on', hasLog: true },
    { label: 'com.me.old', name: 'old', state: 'off', running: false, hasLog: false },
  ],
};
const ui = () => ({ opened: [], open(label) { this.opened.push(label); }, refresh() { this.refreshed = true; }, back() {} });
function draw(nodes) {
  const root = document.createElement('div');
  root.append(...nodes);
  return root;
}
async function loaded(answer) {
  globalThis.document = fakeDocument();
  const model = new JobsModel({ api: async () => { if (answer instanceof Error) throw answer; return answer; }, now: () => NOW });
  await model.refresh();
  return model;
}

test('failed jobs come first under their own label, with the reason', async () => {
  const model = await loaded(LIST);
  const out = renderJobs(model, ui());
  assert.equal(out.summary.textContent, '4 jobs · 2 need a look');
  const [first, second] = all(draw(out.body), cls('group'));
  assert.match(first.textContent, /^Needs a look/);
  assert.match(first.textContent, /site-map.*the cluster asks for a login.*daily 07:30.*3 h/);
  assert.match(first.textContent, /sync.*exit code 3.*every 5 min · Running again.*now/);
  assert.match(second.textContent, /^Other jobs.*backup.*always on · Running.*now.*old.*Not loaded/);
});

test('a dot says the state in words, not only in colour', async () => {
  const model = await loaded(LIST);
  const dots = all(draw(renderJobs(model, ui()).body), cls('dot'));
  assert.deepEqual(dots.map((d) => [d.className, d.getAttribute('aria-label')]), [
    ['dot failed', 'Failed'], ['dot failed', 'Failed, running again'], ['dot working', 'Running'], ['dot idle', 'Off'],
  ]);
});

test('a tap opens the log; a job without one is not a button', async () => {
  const model = await loaded(LIST);
  const u = ui();
  const root = draw(renderJobs(model, u).body);
  const buttons = all(root, (n) => n.tagName === 'BUTTON');
  assert.equal(buttons.length, 3);
  fire(buttons[0], 'click');
  assert.deepEqual(u.opened, ['com.me.site-map']);
});

test('nothing wrong: one plain list and no count of problems', async () => {
  const model = await loaded({ jobs: [LIST.jobs[2]] });
  const out = renderJobs(model, ui());
  assert.equal(out.summary.textContent, '1 job');
  assert.equal(all(draw(out.body), cls('label')).length, 0);
});

test('no jobs, loading, a warning and a failed read each say so', async () => {
  assert.match(draw(renderJobs(await loaded({ jobs: [] }), ui()).body).textContent, /No launchd jobs on your Mac/);
  assert.match(draw(renderJobs(new JobsModel({ api: async () => {} }), ui()).body).textContent, /Loading jobs/);
  assert.match(draw(renderJobs(await loaded({ jobs: LIST.jobs, warning: 'the health command failed' }), ui()).body).textContent, /the health command failed/);
  const failed = await loaded(new Error('offline'));
  const u = ui();
  const root = draw(renderJobs(failed, u).body);
  assert.match(root.textContent, /Could not read the jobs.*offline/);
  fire(one(root, cls('pill')), 'click');
  assert.equal(u.refreshed, true);
});

test('a failed read keeps the jobs read before', async () => {
  let fail = false;
  globalThis.document = fakeDocument();
  const model = new JobsModel({ api: async () => { if (fail) throw new Error('offline'); return LIST; }, now: () => NOW });
  await model.refresh();
  fail = true;
  await model.refresh();
  assert.equal(model.jobs.length, 4);
  assert.equal(model.error.message, 'offline');
});

test('a log is asked for by its label and shown as text', async () => {
  const asked = [];
  globalThis.document = fakeDocument();
  const model = new JobsModel({ api: async (method, path) => { asked.push(path); return path.endsWith('/log') || path.includes('/log?') ? { job: 'x', lines: ['<b>start</b>', 'it broke'] } : LIST; }, now: () => NOW });
  await model.refresh();
  await model.openLog('com.me.site map/1');
  assert.equal(asked.at(-1), '/v1/jobs/com.me.site%20map%2F1/log?lines=500');
  assert.equal(one(draw(renderJobLog(model, ui()).body), cls('job-log')).textContent, '<b>start</b>\nit broke');
});

test('a log screen names the job and why it failed, before and after the log loads', async () => {
  const model = await loaded(LIST);
  model.api = async () => ({ job: 'site-map', lines: [] });
  const loading = model.openLog('com.me.site-map');
  let out = renderJobLog(model, ui());
  assert.equal(out.title, 'site-map');
  assert.match(out.summary.textContent, /the cluster asks for a login/);
  assert.match(draw(out.body).textContent, /Loading the log/);
  await loading;
  assert.match(draw(renderJobLog(model, ui()).body).textContent, /The log is empty/);
});

test('a log that cannot be read says why, with Try again', async () => {
  const model = await loaded(LIST);
  model.api = async () => { throw new Error('it has written no log that aimux can find'); };
  await model.openLog('com.me.backup');
  const root = draw(renderJobLog(model, ui()).body);
  assert.match(root.textContent, /Could not read the log.*no log that aimux can find/);
  assert.ok(one(root, cls('pill')));
});

test('a slow log never replaces the one opened after it', async () => {
  const model = await loaded(LIST);
  const waiting = {};
  model.api = (method, path) => new Promise((resolve) => { waiting[path.includes('site-map') ? 'a' : 'b'] = resolve; });
  const a = model.openLog('com.me.site-map');
  const b = model.openLog('com.me.backup');
  waiting.b({ lines: ['new'] });
  await b;
  waiting.a({ lines: ['old'] });
  await a;
  assert.deepEqual(model.log.lines, ['new']);
  model.closeLog();
  assert.equal(model.log, null);
});

test('overdue says so in words: its dot is as red as a failed one', async () => {
  const model = await loaded({ jobs: [{ label: 'a', name: 'a', state: 'overdue', running: false, schedule: 'daily 07:30', problem: 'it has not run when it should have', hasLog: false }] });
  assert.match(draw(renderJobs(model, ui()).body).textContent, /daily 07:30 · Overdue/);
});

test('the reason of a job that needs a look is in the main text colour, a quiet note is not', async () => {
  const model = await loaded({ jobs: [LIST.jobs[0], { label: 'm', name: 'm', state: 'unknown', running: false, problem: 'it has not run since you logged in', hasLog: false }] });
  const reasons = all(draw(renderJobs(model, ui()).body), cls('snippet'));
  assert.deepEqual(reasons.map((n) => n.className), ['snippet job-reason', 'snippet']);
});

test('a log screen says when the job last ran, or that it runs now', async () => {
  const model = await loaded(LIST);
  model.api = async () => ({ lines: ['x'] });
  await model.openLog('com.me.site-map');
  assert.match(renderJobLog(model, ui()).summary.textContent, /daily 07:30 · Last run 3 h/);
  await model.openLog('com.me.backup');
  assert.match(renderJobLog(model, ui()).summary.textContent, /always on · Running/);
});

test('a job of unknown outcome says so: its dot is as grey as a good one', async () => {
  const model = await loaded({ jobs: [{ label: 'a', name: 'a', state: 'unknown', running: false, schedule: 'daily 07:30', hasLog: false }, LIST.jobs[2]] });
  assert.match(draw(renderJobs(model, ui()).body).textContent, /daily 07:30 · Not known if it worked/);
});

test('a reply cut off halfway is an error with Try again, and keeps the jobs read before', async () => {
  const model = await loaded(LIST);
  model.api = async () => ({});
  await model.refresh();
  assert.equal(model.jobs.length, 4);
  assert.match(draw(renderJobs(model, ui()).body).textContent, /Could not read the jobs/);
  await model.openLog('com.me.site-map');
  assert.match(draw(renderJobLog(model, ui()).body).textContent, /Could not read the log/);
});

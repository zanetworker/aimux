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

const LISTED = { ...LIST.jobs[0], canAct: true };
const buttonsOf = (model, u) => all(draw(renderJobLog(model, u).body), (n) => n.tagName === 'BUTTON').map((b) => b.textContent);
async function openJob(job, act) {
  const calls = [];
  const model = await loaded({ jobs: [job], lines: ['x'] });
  model.api = async (method, path) => {
    calls.push(method + ' ' + path);
    if (method === 'POST') return act();
    return { jobs: [job], lines: ['x'] };
  };
  await model.openLog(job.label);
  return { model, calls };
}

test('only a job the owner listed has buttons, and they fit how it stands', async () => {
  const u = ui();
  for (const [job, want] of [
    [LIST.jobs[0], []],
    [LISTED, ['Run now…', 'Pause']],
    [{ ...LISTED, state: 'off', paused: true }, ['Resume']],
    [{ ...LISTED, running: true }, []],
    [{ ...LISTED, state: 'off' }, ['Resume']],
  ]) {
    const { model } = await openJob(job);
    assert.deepEqual(buttonsOf(model, u), want);
  }
});

test('run asks first; the second tap runs it and says what happened', async () => {
  const { model, calls } = await openJob(LISTED, () => ({ message: 'site-map started.' }));
  await model.act('com.me.site-map', 'run');
  assert.deepEqual(buttonsOf(model, ui()), ['Run it now', 'Cancel']);
  assert.ok(!calls.some((c) => c.startsWith('POST')));
  await model.act('com.me.site-map', 'run');
  assert.ok(calls.includes('POST /v1/jobs/com.me.site-map/run'));
  assert.match(draw(renderJobLog(model, ui()).body).textContent, /site-map started\./);
});

test('two quick taps act once, and a refusal is shown', async () => {
  let release;
  const { model, calls } = await openJob(LISTED, () => new Promise((_, no) => { release = () => no(new Error('it is running now')); }));
  const first = model.act('com.me.site-map', 'pause');
  await model.act('com.me.site-map', 'pause');
  release();
  await first;
  assert.equal(calls.filter((c) => c.startsWith('POST')).length, 1);
  assert.match(draw(renderJobLog(model, ui()).body).textContent, /it is running now/);
});

test('a paused job says so, and one without a log still opens when the phone may act on it', async () => {
  const model = await loaded({ jobs: [{ ...LIST.jobs[3], paused: true, canAct: true }] });
  const u = ui();
  const root = draw(renderJobs(model, u).body);
  assert.match(root.textContent, /Paused/);
  assert.doesNotMatch(root.textContent, /Not loaded/);
  fire(one(root, (n) => n.tagName === 'BUTTON'), 'click');
  assert.deepEqual(u.opened, ['com.me.old']);
});

test('lines that arrived win over a list that knew of no log', async () => {
  const model = await loaded({ jobs: [{ ...LISTED, hasLog: false }], lines: ['first line'] });
  await model.openLog(LISTED.label);
  assert.match(draw(renderJobLog(model, ui()).body).textContent, /first line/);
  model.log.lines = [];
  assert.match(draw(renderJobLog(model, ui()).body).textContent, /written no log yet/);
});

test('an open log knows when its job stands differently, and follows one it started', async () => {
  let job = { ...LISTED };
  const { model } = await openJob(job, () => { job = { ...job, running: true }; return { message: 'started.' }; });
  const api = model.api;
  model.api = async (method, path) => (method === 'GET' && path === '/v1/jobs' ? { jobs: [job] } : api(method, path));
  const before = model.standing();
  await model.refresh();
  assert.equal(model.standing(), before);
  assert.equal(model.following(), false);
  await model.act(LISTED.label, 'run');
  await model.act(LISTED.label, 'run');
  assert.notEqual(model.standing(), before);
  assert.equal(model.following(), true);
  job = { ...job, running: false };
  await model.refresh();
  assert.equal(model.following(), false);
});

test('a run started here is over only by a reading that came after it', async () => {
  const replies = [];
  const model = new JobsModel({ api: async (method) => (method === 'POST' ? { message: 'started.' } : new Promise((yes, no) => { replies.push({ yes, no }); })) });
  const list = (running) => ({ jobs: [{ ...LISTED, running }] });
  const settle = () => new Promise((r) => { setTimeout(r, 0); });
  model.log = { label: LISTED.label, lines: [], error: null };
  await model.act(LISTED.label, 'run');
  const poll = model.refresh(); // asked before the run
  const acting = model.act(LISTED.label, 'run');
  await settle();
  replies[0].yes(list(false));
  await poll;
  assert.equal(model.runEnded(), false, 'an answer from before the run says nothing about it');
  replies[1].no(new Error('offline'));
  await acting;
  assert.equal(model.runEnded(), false, 'a failed reading says nothing either');
  const late = model.refresh(), newest = model.refresh();
  replies[3].yes(list(true));
  await newest;
  replies[2].yes(list(false));
  await late;
  assert.equal(model.following(), true, 'an older answer that comes late does not count');
  const last = model.refresh();
  replies[4].yes(list(false));
  await last;
  assert.equal(model.runEnded(), true);
  assert.equal(model.runEnded(), false, 'it ends once');
});

test('a job that is not loaded can be resumed, and a failed read is not called an empty log', async () => {
  const { model } = await openJob({ ...LISTED, state: 'off', paused: false, hasLog: false });
  assert.deepEqual(buttonsOf(model, ui()), ['Resume']);
  model.log.lines = null;
  model.log.error = new Error('offline');
  assert.match(draw(renderJobLog(model, ui()).body).textContent, /offline/);
  model.log.error = Object.assign(new Error('no such log'), { status: 404 });
  assert.match(draw(renderJobLog(model, ui()).body).textContent, /written no log yet/);
});

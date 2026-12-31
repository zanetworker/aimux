import { allSections } from './all.mjs';
import { folderTree } from './folders.mjs';
import { NowModel } from './nowModel.mjs';
import { announce } from './sessionInfo.mjs';
import { renderNow } from './nowView.mjs';
import { JobsModel, renderJobLog, renderJobs } from './jobs.mjs';
import { conversationSearch, isWaitingForPermission, queryWords, searchSessions } from './search.mjs';
import {
  displayTitle, dotRow, el, errorBanner, folderKey, foldLine, icon, isOpenChoice, rowPlace, rowState, saveChoice,
  screenHeader, searchBox, section, sectionLabel, sessionLine,
} from './rows.mjs';

export { folderKey, isOpenChoice, saveChoice, tabKey } from './rows.mjs';

// The Now, All and Jobs screens and the tab bar under them, like RootTabs in the iPhone app. One session
// list feeds both; Now adds each candidate's activity. Each screen has the one search box.

const POLL_MS = 15000;
const JOBS_FOLLOW_MS = 5000; // while a run started here goes on
const JOBS_POLL_MS = 60000; // jobs run on schedules, and a reading asks launchd about each
const MODE_KEY = 'allMode';
const FOLDERS_KEY = 'openFolders';

function storage() {
  try { return window.localStorage; } catch { return { getItem: () => null, setItem: () => {} }; }
}

// All's Recent or Folders, remembered on the device; Recent the first time.
export function readAllMode(store) {
  try { return store.getItem(MODE_KEY) === 'folders' ? 'folders' : 'recent'; } catch { return 'recent'; }
}

export function saveAllMode(store, mode) {
  try { store.setItem(MODE_KEY, mode); } catch { /* private mode: for this visit only */ }
}

// Polls `every` ms (or every() ms, asked after each poll) while the tab is shown and the page
// visible, one poll at a time. A failed load or render is reported to onError and never stops the
// next poll. schedule() waits one pause before the next poll instead of polling now.
export function poller({ load, render, isActive, isVisible, every, setTimer = setTimeout, clearTimer = clearTimeout, onError = console.error }) {
  let timer = null;
  let ticking = false;
  let again = false;
  let running = null;
  async function poll() {
    clearTimer(timer);
    if (!isActive() || ticking || !isVisible()) return;
    ticking = true;
    try {
      try {
        await load();
      } catch (e) {
        onError(e);
      }
      if (isActive()) render();
    } catch (e) {
      onError(e);
    } finally {
      ticking = false;
    }
    if (again) {
      again = false;
      return poll();
    }
    later();
  }
  function tick() {
    if (ticking) return Promise.resolve();
    running = poll();
    return running;
  }
  // later sets the one timer for the next poll; a poll that is running sets it when it ends.
  function later() {
    clearTimer(timer);
    timer = null;
    if (isActive() && isVisible()) timer = setTimer(tick, typeof every === 'function' ? every() : every);
  }
  // now polls at once or, while a poll runs, right after it: what is wanted may have changed. It ends with that poll.
  function now() {
    if (!ticking) return tick();
    again = true;
    return running;
  }
  return { tick, now, schedule: () => { if (!ticking) later(); }, stop: () => clearTimer(timer) };
}

// api: the page's /v1 helper (method, path, body, opts); opts.interaction marks what the person
// asked for. Rows open a session at #/s/<id>; the compose button opens #/new. headerButtons()
// gives extra buttons for Now's header (the Lock).
export function createTabs(api, { headerButtons = () => [] } = {}) {
  // userAsked: the load running now is one the person asked for (a tab opened, Retry), not a poll.
  let userAsked = false;
  const store = storage();
  // Only a GET the person caused is marked; a POST or PATCH counts as use on the server by itself.
  const call = (method, path, body) => api(method, path, body, userAsked && method === 'GET' ? { interaction: true } : undefined);
  const model = new NowModel({ api: call, storage: store });
  const jobs = new JobsModel({ api: call });
  const $ = (id) => document.getElementById(id);
  const screens = { now: $('now'), all: $('all'), jobs: $('jobs') };
  let tab = 'now';
  let active = false;
  let allMode = readAllMode(store);
  let allQuery = '';
  const ui = {
    openCards: new Set(),
    menuFor: null, // the session whose row menu is open
    focus: null, // data-focus of the control to focus after the next render
    rendering: false, // a render is replacing Now's rows (focus moves are not the person's)
    pointerDown: false,
    storage: store,
    announce: (text) => announce($('now-status'), text),
    open(session) { location.hash = '#/s/' + encodeURIComponent(session.id); },
    rerender: () => render(),
    refresh: () => userTick(),
    conversations: (shown) => conversations(nowSearch.state, shown),
  };

  // Each screen's header is built once and kept, so the search box keeps its focus and text while
  // what is around it is drawn again.
  function shell(screen, title, onInput) {
    const trailing = el('span', 'header-buttons');
    const summary = el('div', 'summary-slot');
    const box = searchBox({ placeholder: 'Search all sessions', onInput });
    const extra = el('div', 'header-extra');
    const below = el('div', 'header-below');
    below.append(summary, box.node, extra);
    const body = el('div', 'screen-body');
    screen.replaceChildren(screenHeader(title, trailing, below), body);
    return { trailing, summary, extra, body };
  }

  const nowSearch = conversationSearch({ api, onChange: () => { if (active && tab === 'now') render(); } });
  const allSearch = conversationSearch({ api, onChange: () => { if (active && tab === 'all') render(); } });
  const nowShell = shell(screens.now, 'Now', (text) => {
    model.setQuery(text);
    nowSearch.typed(text);
    render();
  });
  const allShell = shell(screens.all, 'All', (text) => {
    allQuery = text;
    allSearch.typed(text);
    render();
  });

  function roundButton(name, label, onClick) {
    const b = el('button', 'round');
    b.type = 'button';
    b.setAttribute('aria-label', label);
    b.append(icon(name));
    b.addEventListener('click', onClick);
    return b;
  }

  let jobsOffered = true; // until the server says otherwise
  let jobsTop = 0; // how far down the list was when a log opened
  const jobsUI = {
    open: (label) => {
      if (!jobs.log) jobsTop = screens.jobs.scrollTop;
      const hash = '#/jobs/' + encodeURIComponent(label);
      if (location.hash === hash) openJobLog(label); else location.hash = hash; // Try again stays here
    },
    refresh: () => userTick(),
    act: async (label, action) => {
      if (action === 'cancel') jobs.doing = null;
      const acting = action === 'cancel' ? null : jobs.act(label, action);
      if (jobs.log?.label === label) renderOpenLog();
      await acting;
      if (active && tab === 'jobs' && jobs.log?.label === label) {
        if (jobs.runEnded()) openJobLog(label, false); // a short run is over by now
        else renderOpenLog();
        polling.schedule();
      }
    },
  };

  // Draws an open log again and leaves the reader where they are in it.
  let jobStanding = '';
  function renderOpenLog() {
    const at = screens.jobs.querySelector('.job-log')?.scrollTop;
    render();
    const text = screens.jobs.querySelector('.job-log');
    if (text && at !== undefined) text.scrollTop = at;
  }

  async function openJobLog(label, asked = true) {
    userAsked = asked; // else it is the poll, which does not keep the login alive
    const reading = jobs.openLog(label);
    userAsked = false;
    const { log } = jobs;
    render();
    await reading;
    if (!jobs.loaded) await jobs.refresh(); // opened by its address: the job's name and reason
    if (!active || tab !== 'jobs' || jobs.log !== log) return;
    render();
    const text = screens.jobs.querySelector('.job-log');
    if (text) text.scrollTop = text.scrollHeight; // the end of a log is what went wrong
  }

  // Jobs has no search box, and its header changes between the list and a log.
  function renderJobsScreen() {
    const out = jobs.log ? renderJobLog(jobs, jobsUI) : renderJobs(jobs, jobsUI);
    const label = jobs.log?.label;
    const again = jobs.log ? roundButton('refresh', 'Read the log again', () => openJobLog(label))
      : roundButton('refresh', 'Read the jobs again', () => userTick());
    again.dataset.focus = 'jobs:again';
    const header = screenHeader(out.title || 'Jobs', again, out.summary);
    if (jobs.log) header.querySelector('.screen-title-row').prepend(roundButton('back', 'All jobs', () => { location.hash = '#/jobs'; }));
    const body = el('div', 'screen-body');
    body.append(...out.body);
    screens.jobs.classList.toggle('log-open', jobs.log !== null); // the log scrolls, its header stays
    screens.jobs.replaceChildren(header, body);
    jobStanding = jobs.standing();
  }

  function composeButton() {
    const b = el('button', 'round');
    b.type = 'button';
    b.setAttribute('aria-label', 'New session');
    b.append(icon('compose'));
    b.addEventListener('click', () => { location.hash = '#/new'; });
    return b;
  }

  function render() {
    // A render replaces the rows: the focused control (a row menu, a fold, the chip) gets focus back.
    const screen = screens[tab];
    const had = document.activeElement?.dataset?.focus;
    const want = ui.focus ?? (screen.contains(document.activeElement) ? had : null);
    ui.focus = null;
    ui.rendering = true;
    try {
      if (tab === 'jobs') {
        renderJobsScreen();
      } else if (tab === 'now') {
        const out = renderNow(model, ui);
        nowShell.trailing.replaceChildren(...headerButtons(), composeButton());
        nowShell.summary.replaceChildren(out.summary);
        nowShell.extra.replaceChildren(...(out.chip ? [out.chip] : []));
        nowShell.body.replaceChildren(...out.body);
      } else {
        allShell.trailing.replaceChildren(composeButton());
        allShell.summary.replaceChildren(allSummary());
        allShell.extra.replaceChildren(...(queryWords(allQuery).length ? [] : [modeSwitch()]));
        allShell.body.replaceChildren(...renderAll());
      }
      if (want) screen.querySelector(`[data-focus="${CSS.escape(want)}"]`)?.focus();
    } finally {
      ui.rendering = false;
    }
  }

  // Polls every 15 s while the page is visible, one refresh at a time.
  const polling = poller({
    load: () => (tab === 'jobs' ? jobs.refresh() : tab === 'now' ? model.refresh() : model.refreshList()),
    render: () => {
      if (!jobs.log) return render();
      const ended = jobs.runEnded();
      if (!ended && jobs.standing() === jobStanding) return undefined; // an open log stays as it is while it is read
      return ended ? openJobLog(jobs.log.label, false) : renderOpenLog(); // the log of a run started here is read to its end
    },
    isActive: () => active, // also with a log open: the poll is what notices that the login ended
    isVisible: () => document.visibilityState === 'visible',
    every: () => (tab !== 'jobs' ? POLL_MS : jobs.following() ? JOBS_FOLLOW_MS : JOBS_POLL_MS),
  });
  const tick = () => polling.tick();
  async function userTick() {
    userAsked = true;
    try { await polling.now(); } finally { userAsked = false; }
  }

  // Whether a pointer is pressed, for the row menu closing when focus leaves it (nowView.mjs).
  document.addEventListener('pointerdown', () => { ui.pointerDown = true; }, true);
  for (const type of ['pointerup', 'pointercancel']) document.addEventListener(type, () => { ui.pointerDown = false; }, true);

  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') tick();
    else polling.stop();
  });

  // All

  function allSummary() {
    const n = model.sessions.length;
    return el('p', 'summary', n === 1 ? '1 session' : n + ' sessions');
  }

  // Recent | Folders: two buttons drawn as one segmented control.
  function modeSwitch() {
    const box = el('div', 'segmented');
    box.setAttribute('role', 'group');
    box.setAttribute('aria-label', 'Show');
    for (const [mode, label] of [['recent', 'Recent'], ['folders', 'Folders']]) {
      const b = el('button', 'segment' + (allMode === mode ? ' selected' : ''), label);
      b.type = 'button';
      b.dataset.focus = 'mode:' + mode;
      b.setAttribute('aria-pressed', String(allMode === mode));
      b.addEventListener('click', () => {
        allMode = mode;
        saveAllMode(store, mode);
        render();
      });
      box.append(b);
    }
    return box;
  }

  // A row in All: no state line, so the time shows, except "Waiting for permission" for a session at a
  // permission prompt; the place with its tab when open on the Mac.
  function allRow(session, place = rowPlace(session, true)) {
    const activity = model.activity[session.id];
    const state = isWaitingForPermission(session) ? rowState(session, activity) : null;
    const row = sessionLine({ session, activity, state, place, onClick: () => ui.open(session) });
    row.dataset.focus = 'all-row:' + session.id;
    return row;
  }

  function renderAll() {
    const out = [];
    if (model.loadError) out.push(errorBanner('Could not reach your Mac', model.loadError.message, () => userTick()));
    const now = Date.now();
    if (queryWords(allQuery).length) {
      const found = searchSessions(model.sessions, allQuery, model.activity, now);
      if (found.open.length) out.push(section(sectionLabel('Open'), ...found.open.map((s) => allRow(s))));
      if (found.other.length) out.push(section(sectionLabel('Other sessions'), ...found.other.map((s) => allRow(s))));
      out.push(...conversations(allSearch.state, new Set([...found.open, ...found.other].map((s) => s.id))));
      return out;
    }
    if (allMode === 'folders') {
      const repos = folderTree(model.sessions, now);
      if (repos.length) out.push(section(null, ...repos.flatMap(repoRows)));
    } else {
      const sections = allSections({ sessions: model.sessions, project: null, now, timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone });
      for (const s of sections) out.push(section(sectionLabel(dayTitle(s.day)), ...s.sessions.map((x) => allRow(x))));
    }
    if (!model.sessions.length && !model.loadError) {
      out.push(el('p', 'empty', model.loaded ? 'No sessions yet. Sessions from Claude Code on your Mac show up here.' : 'Loading sessions…'));
    }
    return out;
  }

  // "38 · 2 working", "12".
  const counts = (count, working) => (working ? count + ' · ' + working + ' working' : String(count));

  // Inside a folder its name is already above: only the subfolder and the Mac place, if any.
  function folderPlace(session) {
    const parts = [];
    if (session.folder?.sub) parts.push(session.folder.sub);
    if (session.mac) parts.push('tab ' + session.mac.tab.index, 'pane ' + session.mac.pane);
    return parts.join(' · ');
  }

  function fold(key, name, count, working, startsOpen) {
    const open = isOpenChoice(store, FOLDERS_KEY, key, startsOpen);
    const line = foldLine({
      name, counts: counts(count, working), open, focusKey: 'fold:' + key,
      onToggle: () => { saveChoice(store, FOLDERS_KEY, key, !open); render(); },
    });
    return { open, line };
  }

  // A repo: its fold line, then the main checkout's sessions and its worktrees (each a fold of its
  // own) under a guide line.
  function repoRows(repo) {
    const { open, line } = fold(folderKey(repo.repoPath), repo.name, repo.count, repo.working, repo.open);
    if (!open) return [line];
    const items = el('div', 'folder-items');
    for (const s of repo.sessions) items.append(allRow(s, folderPlace(s)));
    for (const w of repo.worktrees) {
      const sub = fold(folderKey(repo.repoPath, w.name), w.name, w.count, w.working, w.open);
      items.append(sub.line);
      if (sub.open) {
        const inner = el('div', 'folder-items');
        for (const s of w.sessions) inner.append(allRow(s, folderPlace(s)));
        items.append(inner);
      }
    }
    return [line, items];
  }

  // "Today", "Yesterday", "Mon, Oct 20".
  function dayTitle(day) {
    if (day === 'today') return 'Today';
    if (day === 'yesterday') return 'Yesterday';
    const [y, m, d] = day.split('-').map(Number);
    const date = new Date(y, m - 1, d);
    if (isNaN(date)) return day;
    return y === new Date().getFullYear()
      ? date.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' })
      : date.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' });
  }

  // In conversations: the server's hits for the query (after 400 ms), without the sessions the
  // screen already shows; nothing without a query or when the server cannot search.
  function conversations(state, shown) {
    if (!state.query || state.supported === false) return [];
    const rows = state.hits.filter((h) => !shown.has(h.id)).map(hitRow);
    if (!rows.length) {
      const note = state.searching ? 'Searching your Mac…'
        : state.error ? 'Search failed: ' + state.error.message : 'No other matches in conversations';
      rows.push(el('p', 'row static note', note));
    }
    return [section(sectionLabel('In conversations'), ...rows)];
  }

  function hitRow(hit) {
    // The same place line as a session row: the folder label, then tab and pane when open on the Mac.
    const detail = el('span', 'detail stack');
    detail.append(el('span', 'detail place', rowPlace(hit, true)), snippet(hit.snippet));
    return dotRow({
      status: hit.state === 'busy' ? 'working' : 'idle', title: displayTitle(hit.title, hit.id), detail, time: hit.lastActive,
      locked: hit.state === 'open_in_terminal', onClick: () => ui.open(hit),
    });
  }

  // The server's [bracketed] matches in bold.
  function snippet(text) {
    const s = el('span', 'snippet');
    s.dir = 'auto';
    const re = /\[([^\]\n]{1,80})\]/g;
    let last = 0, m;
    while ((m = re.exec(text || ''))) {
      s.append(text.slice(last, m.index), el('b', '', m[1]));
      last = re.lastIndex;
    }
    s.append((text || '').slice(last));
    return s;
  }

  // The tab bar

  for (const b of document.querySelectorAll('[data-tab]')) {
    b.addEventListener('click', () => { location.hash = b.dataset.tab === 'now' ? '#/' : '#/' + b.dataset.tab; });
  }

  return {
    // The Now state; the chat reads it for its Next bar and refreshes it while open.
    model,
    // Offers the Jobs tab, when the server has jobs for this device.
    offerJobs(on) {
      jobsOffered = on;
      document.querySelector('[data-tab="jobs"]').hidden = !on;
      if (!on && active && tab === 'jobs') location.hash = '#/now'; // an old link to them
    },
    // Shows a tab ('now', 'all' or 'jobs'), and polls while it is shown; jobLog opens that job's log.
    show(name, { jobLog = '' } = {}) {
      if (name === 'jobs' && !jobsOffered) [name, jobLog] = ['now', ''];
      const changed = !active || tab !== name || jobs.log !== null;
      tab = name;
      active = true;
      for (const [key, node] of Object.entries(screens)) node.hidden = key !== name;
      for (const b of document.querySelectorAll('[data-tab]')) {
        b.classList.toggle('selected', b.dataset.tab === name);
        if (b.dataset.tab === name) b.setAttribute('aria-current', 'page'); else b.removeAttribute('aria-current');
      }
      const from = tab === 'jobs' && jobs.log?.label; // back from a log: to its row, where the list was
      jobs.closeLog();
      if (from && !jobLog) ui.focus = 'job:' + from;
      if (jobLog) openJobLog(jobLog); else render();
      screens.jobs.scrollTop = from && !jobLog ? jobsTop : 0;
      if (jobLog) polling.schedule(); // the log itself was just asked for
      else if (changed) userTick();
    },
    hide() {
      active = false;
      polling.stop();
    },
    refresh: () => tick(),
    // Draws the shown tab again from what it has (no request).
    rerender: () => { if (active) render(); },
  };
}

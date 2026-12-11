'use strict';

// ---------- small helpers ----------

const $ = (id) => document.getElementById(id);
const show = (el, on = true) => { el.hidden = !on; };

const CHECK_BATCH = 500;      // server limit per /api/check call
const PARALLEL_UPLOADS = 2;   // the SD card and Wi-Fi are slow; more does not help
const LIST_CAP = 200;         // rows rendered in any problem/failed list

// Files that operating systems scatter around and nobody wants on the card.
const JUNK = new Set(['.ds_store', 'thumbs.db', 'desktop.ini', '.spotlight-v100', '.trashes',
  '.fseventsd', '.temporaryitems', '$recycle.bin', 'system volume information']);
const isJunk = (path) => path.split('/').some((c) => JUNK.has(c.toLowerCase()) || c.startsWith('._'));

const REASONS = {
  'bad-name': 'Name not allowed on the SD card',
  'too-big': 'Larger than 4 GB',
  'conflict': 'A file and a folder share this name',
  'collision': 'Same name as another file (the card ignores upper/lower case)',
};

function fmtBytes(n) {
  if (n < 1024) return `${n} B`;
  const units = ['KB', 'MB', 'GB', 'TB'];
  let v = n / 1024, i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${v >= 100 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`;
}

function fmtDuration(sec) {
  if (!isFinite(sec) || sec < 0) return '';
  if (sec < 60) return `${Math.max(1, Math.round(sec))} s`;
  if (sec < 3600) return `${Math.round(sec / 60)} min`;
  return `${Math.floor(sec / 3600)} h ${Math.round((sec % 3600) / 60)} min`;
}

const plural = (n, one, many) => `${n.toLocaleString()} ${n === 1 ? one : (many || one + 's')}`;
const joinPath = (dir, name) => (dir === '/' ? '' : dir) + '/' + name;

// Mirrors the server's rule; the server stays the authority.
function validName(name) {
  if (!name || name === '.' || name === '..') return false;
  if (/[\\/:*?"<>|\u0000-\u001f\u007f]/.test(name)) return false;
  return !/[. ]$/.test(name) && name.length <= 255;
}

class ApiError extends Error {
  constructor(status, data) {
    super((data && data.message) || `Request failed (${status})`);
    this.status = status;
    this.data = data || {};
  }
}

async function api(method, path, body) {
  const opt = { method, credentials: 'same-origin', headers: {} };
  if (body !== undefined) {
    opt.headers['Content-Type'] = 'application/json';
    opt.body = JSON.stringify(body);
  }
  const res = await fetch(path, opt);
  let data = null;
  if (res.status !== 204) {
    try { data = await res.json(); } catch { /* no body */ }
  }
  if (!res.ok) {
    if (res.status === 401 && path !== '/api/login') showLogin();
    throw new ApiError(res.status, data);
  }
  return data;
}

// ---------- state ----------

const state = {
  dest: '/',
  free: null,        // free bytes on the device, when known
  source: null,      // { name, files: [{path, file, size, status}], emptyDirs: [], junk, checked }
  checkToken: 0,
  run: null,
};

// ---------- login ----------

let lockTimer = null;

function showLogin() {
  if (state.run) stopRun('The session ended. Enter the PIN again.');
  show($('view-loading'), false);
  show($('view-main'), false);
  show($('view-login'));
  $('pin').value = '';
  $('pin').focus();
}

function showMain() {
  if (state.run && state.run.finished) {
    // Signed in again after the session ended mid-run: start over cleanly.
    state.run = null;
    resetSend();
  }
  show($('view-loading'), false);
  show($('view-login'), false);
  show($('view-main'));
  loadDir(state.dest);
}

function lockLogin(seconds) {
  clearInterval(lockTimer);
  const until = Date.now() + seconds * 1000;
  const tick = () => {
    const left = Math.ceil((until - Date.now()) / 1000);
    if (left <= 0) {
      clearInterval(lockTimer);
      $('login-btn').disabled = false;
      $('pin').disabled = false;
      show($('login-error'), false);
      $('pin').focus();
      return;
    }
    $('login-btn').disabled = true;
    $('pin').disabled = true;
    $('login-error').textContent = `Too many wrong PINs. Try again in ${fmtDuration(left)}.`;
    show($('login-error'));
  };
  tick();
  lockTimer = setInterval(tick, 1000);
}

$('login-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  show($('login-error'), false);
  try {
    await api('POST', '/api/login', { pin: $('pin').value.trim() });
    showMain();
  } catch (err) {
    if (err.status === 429) {
      lockLogin(err.data.retryAfter || 30);
    } else {
      $('login-error').textContent = err.status === 401 ? 'Wrong PIN.' : `Cannot connect: ${err.message}`;
      show($('login-error'));
      $('pin').select();
    }
  }
});

// ---------- destination browser ----------

async function loadDir(path) {
  show($('dest-error'), false);
  let l;
  try {
    l = await api('GET', '/api/dirs?path=' + encodeURIComponent(path));
  } catch (err) {
    if (err.status === 401) return;
    if (err.status === 404 && path !== '/') return loadDir('/');
    $('dest-error').textContent = err.message;
    show($('dest-error'));
    return;
  }
  state.dest = l.path;
  state.free = l.freeBytes;
  renderCrumbs(l.path);
  renderEntries(l);
  $('free').textContent = l.freeBytes == null ? '' : `${fmtBytes(l.freeBytes)} free`;
  recheck();
}

function renderCrumbs(path) {
  const nav = $('crumbs');
  nav.textContent = '';
  const parts = path.split('/').filter(Boolean);
  const add = (label, target, current) => {
    const b = document.createElement('button');
    b.type = 'button';
    b.textContent = label;
    if (current) b.setAttribute('aria-current', 'location');
    else b.addEventListener('click', () => loadDir(target));
    nav.append(b);
  };
  add('SD card', '/', parts.length === 0);
  let acc = '';
  parts.forEach((p, i) => {
    acc += '/' + p;
    const sep = document.createElement('span');
    sep.className = 'sep';
    sep.textContent = '/';
    nav.append(sep);
    add(p, acc, i === parts.length - 1);
  });
}

function renderEntries(l) {
  const ul = $('entries');
  ul.textContent = '';
  const dirs = l.entries.filter((e) => e.dir);
  const files = l.entries.filter((e) => !e.dir);
  const li = (child) => { const x = document.createElement('li'); x.append(child); ul.append(x); };

  for (const d of dirs) {
    const b = document.createElement('button');
    b.type = 'button';
    b.textContent = d.name;
    b.addEventListener('click', () => loadDir(joinPath(l.path, d.name)));
    li(b);
  }
  for (const f of files.slice(0, 50)) {
    const s = document.createElement('span');
    s.className = 'file';
    s.textContent = f.name;
    li(s);
  }
  const more = files.length - 50;
  if (more > 0 || l.truncated) {
    const s = document.createElement('span');
    s.className = 'empty';
    s.textContent = l.truncated ? 'More items not shown' : `and ${plural(more, 'more file')}`;
    li(s);
  }
  if (l.entries.length === 0) {
    const s = document.createElement('span');
    s.className = 'empty';
    s.textContent = 'Empty folder';
    li(s);
  }
}

$('newfolder-btn').addEventListener('click', () => {
  show($('newfolder-form'));
  show($('newfolder-btn'), false);
  $('newfolder-name').value = '';
  $('newfolder-name').focus();
});
$('newfolder-cancel').addEventListener('click', closeNewFolder);
function closeNewFolder() {
  show($('newfolder-form'), false);
  show($('newfolder-btn'));
}
$('newfolder-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const name = $('newfolder-name').value.trim().normalize('NFC');
  show($('dest-error'), false);
  if (!validName(name)) {
    $('dest-error').textContent = 'That name is not allowed on the SD card. Avoid \\ / : * ? " < > | and a trailing dot or space.';
    show($('dest-error'));
    return;
  }
  const target = joinPath(state.dest, name);
  try {
    await api('POST', '/api/dirs?path=' + encodeURIComponent(target));
    closeNewFolder();
    loadDir(target);
  } catch (err) {
    if (err.status === 401) return;
    $('dest-error').textContent = err.status === 409 ? 'A file with that name already exists.' : err.message;
    show($('dest-error'));
  }
});

// ---------- choosing the source folder ----------

const drop = $('drop');
$('pick-btn').addEventListener('click', () => $('pick').click());
$('pick').addEventListener('change', () => {
  const files = Array.from($('pick').files).map((f) => ({ path: f.webkitRelativePath || f.name, file: f }));
  $('pick').value = '';
  if (files.length) setSource(files, []);
});

['dragenter', 'dragover'].forEach((t) => drop.addEventListener(t, (e) => {
  e.preventDefault();
  drop.classList.add('over');
}));
['dragleave', 'drop'].forEach((t) => drop.addEventListener(t, (e) => {
  e.preventDefault();
  drop.classList.remove('over');
}));
// Keep a stray drop outside the zone from navigating away from the page.
['dragover', 'drop'].forEach((t) => window.addEventListener(t, (e) => e.preventDefault()));

drop.addEventListener('drop', async (e) => {
  if (state.run) return;
  const dt = e.dataTransfer;
  // The entries must be taken synchronously: the DataTransfer is emptied as
  // soon as this handler yields.
  const entries = [];
  if (dt.items && dt.items.length && dt.items[0].webkitGetAsEntry) {
    for (const item of dt.items) {
      const entry = item.kind === 'file' ? item.webkitGetAsEntry() : null;
      if (entry) entries.push(entry);
    }
  }
  if (!entries.length) {
    const flat = Array.from(dt.files).map((f) => ({ path: f.name, file: f }));
    if (flat.length) setSource(flat, []);
    return;
  }

  const files = [], dirs = [];
  const note = drop.querySelector('strong');
  const original = note.textContent;
  try {
    for (const entry of entries) {
      await walk(entry, files, dirs, () => { note.textContent = `Reading… ${plural(files.length, 'file')}`; });
    }
  } catch (err) {
    note.textContent = original;
    alert(`Could not read the dropped folder: ${err.message || err}`);
    return;
  }
  note.textContent = original;
  setSource(files, dirs);
});

const readBatch = (reader) => new Promise((res, rej) => reader.readEntries(res, rej));
const entryFile = (entry) => new Promise((res, rej) => entry.file(res, rej));

async function walk(entry, files, dirs, progress) {
  const path = entry.fullPath.replace(/^\/+/, '');
  if (entry.isFile) {
    files.push({ path, file: await entryFile(entry) });
    if (files.length % 100 === 0) progress();
    return;
  }
  if (!entry.isDirectory) return;
  dirs.push(path);
  const reader = entry.createReader();
  // readEntries hands back at most ~100 entries per call; keep asking until
  // it returns none.
  for (;;) {
    const batch = await readBatch(reader);
    if (!batch.length) break;
    for (const child of batch) await walk(child, files, dirs, progress);
  }
}

function setSource(rawFiles, rawDirs) {
  const seen = new Map();
  const files = [];
  let junk = 0;
  for (const f of rawFiles) {
    const path = f.path.normalize('NFC');
    if (isJunk(path)) { junk++; continue; }
    const item = { path, file: f.file, size: f.file.size, status: null };
    const key = path.toLowerCase();
    if (seen.has(key)) item.status = 'collision';
    else seen.set(key, item);
    files.push(item);
  }
  files.sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));

  // Folders with files in them are created by the uploads themselves; only
  // folders that would otherwise vanish need creating explicitly.
  const withFiles = new Set();
  for (const f of files) {
    const parts = f.path.split('/');
    for (let i = 1; i < parts.length; i++) withFiles.add(parts.slice(0, i).join('/'));
  }
  const emptyDirs = rawDirs
    .map((d) => d.normalize('NFC'))
    .filter((d) => d && !isJunk(d) && !withFiles.has(d))
    .map((path) => ({ path, status: null }));

  const tops = new Set(files.concat(emptyDirs).map((x) => x.path.split('/')[0]));
  const name = tops.size === 1 ? [...tops][0] : plural(tops.size, 'item');
  state.source = { name, files, emptyDirs, junk, checked: false };
  resetSend();
  renderSource();
  recheck();
}

$('source-clear').addEventListener('click', () => {
  state.source = null;
  resetSend();
  renderSource();
});

// ---------- pre-flight check ----------

// Every decision that could make an upload fail is settled here, before any
// bytes move: an upload the server rejects without reading its body shows up
// in the browser as a bare network error, not a readable status.
async function recheck() {
  const src = state.source;
  const token = ++state.checkToken;
  if (!src || state.run) { renderSource(); return; }
  src.checked = false;
  renderSource();

  const entries = src.files.filter((f) => f.status !== 'collision')
    .map((f) => ({ item: f, req: { path: f.path, size: f.size } }))
    .concat(src.emptyDirs.map((d) => ({ item: d, req: { path: d.path, size: 0, dir: true } })));

  try {
    for (let i = 0; i < entries.length; i += CHECK_BATCH) {
      const batch = entries.slice(i, i + CHECK_BATCH);
      const res = await api('POST', '/api/check', { dest: state.dest, entries: batch.map((b) => b.req) });
      if (token !== state.checkToken) return;
      batch.forEach((b, j) => { b.item.status = res.results[j]; });
      if (res.freeBytes != null) state.free = res.freeBytes;
    }
  } catch (err) {
    if (token !== state.checkToken || err.status === 401) return;
    $('send-warning').textContent = `Could not check the folder: ${err.message}`;
    show($('send-warning'));
    return;
  }
  if (token !== state.checkToken) return;
  src.checked = true;
  renderSource();
}

const mode = () => document.querySelector('input[name="mode"]:checked').value;
document.querySelectorAll('input[name="mode"]').forEach((r) => r.addEventListener('change', renderSource));

// plan sorts the checked files into what will happen to each.
function plan() {
  const src = state.source;
  const overwrite = mode() === 'overwrite';
  const send = [], skip = [], blocked = [];
  for (const f of src.files) {
    if (f.status === 'ok') send.push(f);
    else if (f.status === 'exists') (overwrite ? send : skip).push(f);
    else blocked.push(f);
  }
  const dirs = src.emptyDirs.filter((d) => d.status === 'ok');
  const bytes = send.reduce((n, f) => n + f.size, 0);
  return { send, skip, blocked, dirs, bytes, overwrite };
}

function renderSource() {
  const src = state.source;
  show(drop, !src);
  show($('source-summary'), !!src);
  show($('send-warning'), false);
  $('send-btn').disabled = true;
  if (!src) {
    $('send-plan').textContent = 'Choose a destination and a folder first.';
    return;
  }

  const total = src.files.reduce((n, f) => n + f.size, 0);
  $('source-name').textContent = src.name;
  $('source-stats').textContent = `${plural(src.files.length, 'file')}, ${fmtBytes(total)}`;

  const notes = $('source-notes');
  notes.textContent = '';
  const note = (text, warn) => {
    const li = document.createElement('li');
    li.textContent = text;
    if (warn) li.className = 'warn';
    notes.append(li);
  };
  if (src.junk) note(`${plural(src.junk, 'system file')} ignored (.DS_Store, Thumbs.db and the like).`);
  show($('problems'), false);

  if (!src.checked) {
    $('send-plan').textContent = 'Checking against the device…';
    return;
  }

  const p = plan();
  const existing = src.files.filter((f) => f.status === 'exists').length;
  if (existing) note(`${plural(existing, 'file')} already on the device.`);
  if (src.emptyDirs.length) note(`${plural(src.emptyDirs.length, 'empty folder')} will be created.`);
  if (p.blocked.length) {
    note(`${plural(p.blocked.length, 'file')} cannot be sent and will be left out.`, true);
    $('problems-summary').textContent = 'Show files that cannot be sent';
    fillList($('problems-list'), p.blocked.map((f) => ({ path: f.path, why: REASONS[f.status] || f.status })));
    show($('problems'));
  }

  const parts = [];
  if (p.send.length) parts.push(`${plural(p.send.length, 'file')} (${fmtBytes(p.bytes)}) will be sent to ${state.dest}`);
  if (p.skip.length) parts.push(`${plural(p.skip.length, 'file')} skipped`);
  $('send-plan').textContent = parts.length ? parts.join(', ') + '.' : 'Nothing to send.';

  if (state.free != null && p.bytes > state.free) {
    $('send-warning').textContent =
      `Not enough free space on the device: ${fmtBytes(p.bytes)} needed, ${fmtBytes(state.free)} free.`;
    show($('send-warning'));
    return;
  }
  $('send-btn').disabled = p.send.length === 0 && p.dirs.length === 0;
}

function fillList(ul, rows) {
  ul.textContent = '';
  for (const r of rows.slice(0, LIST_CAP)) {
    const li = document.createElement('li');
    li.append(r.path);
    if (r.why) {
      const why = document.createElement('div');
      why.className = 'why';
      why.textContent = r.why;
      li.append(why);
    }
    ul.append(li);
  }
  if (rows.length > LIST_CAP) {
    const li = document.createElement('li');
    li.className = 'why';
    li.textContent = `and ${plural(rows.length - LIST_CAP, 'more file')}`;
    ul.append(li);
  }
}

// ---------- sending ----------

function resetSend() {
  show($('send-setup'));
  show($('send-progress'), false);
  show($('send-result'), false);
}

$('send-btn').addEventListener('click', () => {
  const p = plan();
  startRun(state.dest, p.send, p.dirs, p.skip.length, p.overwrite);
});
$('cancel-btn').addEventListener('click', () => stopRun('Cancelled.'));
$('retry-btn').addEventListener('click', () => {
  const run = state.run;
  startRun(run.dest, run.retry, [], 0, run.overwrite);
});
$('again-btn').addEventListener('click', () => {
  state.run = null;
  state.source = null;
  resetSend();
  renderSource();
  loadDir(state.dest);
});

window.addEventListener('beforeunload', (e) => {
  if (state.run && !state.run.finished) e.preventDefault();
});

async function startRun(dest, files, dirs, skipped, overwrite) {
  const run = {
    dest,
    overwrite,
    queue: files.slice(),
    total: files.length,
    totalBytes: files.reduce((n, f) => n + f.size, 0),
    doneBytes: 0,
    sent: 0,
    skipped,
    failed: [],
    retry: [],           // what "Retry" would send, set when the run ends
    active: new Map(),   // item -> { xhr, loaded }
    netFailures: 0,
    stopped: null,       // reason text once the run is being stopped
    finished: false,
    samples: [],
    timer: null,
  };
  state.run = run;
  show($('send-setup'), false);
  show($('send-result'), false);
  show($('send-progress'));
  $('cancel-btn').disabled = false;
  renderProgress();
  run.timer = setInterval(renderProgress, 250);

  for (const d of dirs) {
    if (run.stopped) break;
    try {
      await api('POST', '/api/dirs?path=' + encodeURIComponent(joinPath(run.dest, d.path)));
    } catch (err) {
      if (err.status === 401) return;
      run.failed.push({ item: d, why: err.message, retry: false });
    }
  }

  const workers = [];
  for (let i = 0; i < PARALLEL_UPLOADS; i++) workers.push(worker(run));
  await Promise.all(workers);
  finishRun(run);
}

async function worker(run) {
  while (!run.stopped && run.queue.length) {
    const item = run.queue.shift();
    await uploadOne(run, item);
  }
}

function uploadOne(run, item) {
  return new Promise((resolve) => {
    const xhr = new XMLHttpRequest();
    const slot = { xhr, loaded: 0 };
    run.active.set(item, slot);
    const done = (bytes) => {
      run.active.delete(item);
      run.doneBytes += bytes;
      resolve();
    };
    const fail = (why) => {
      run.failed.push({ item, why, retry: true });
      done(item.size); // counted as handled so the bar can still reach the end
    };

    const url = '/api/files?path=' + encodeURIComponent(joinPath(run.dest, item.path)) +
      '&overwrite=' + (run.overwrite ? '1' : '0');
    xhr.open('PUT', url);
    xhr.setRequestHeader('X-Mtime', String(item.file.lastModified || 0));
    xhr.upload.onprogress = (e) => { slot.loaded = e.loaded; };

    xhr.onload = () => {
      run.netFailures = 0;
      if (xhr.status === 201) {
        run.sent++;
        return done(item.size);
      }
      let data = {};
      try { data = JSON.parse(xhr.responseText); } catch { /* not JSON */ }
      if (xhr.status === 401) {
        run.queue.unshift(item);
        run.active.delete(item);
        resolve();
        return showLogin();
      }
      if (xhr.status === 409 && data.error === 'exists' && !run.overwrite) {
        run.skipped++;
        return done(item.size);
      }
      fail(REASONS[data.error] || data.message || `Error ${xhr.status}`);
    };

    // Cancelled: put it back so it is reported as not sent.
    xhr.onabort = () => { run.active.delete(item); run.queue.unshift(item); resolve(); };

    // A network error says nothing about the cause. Ask the server: if it
    // answers, only this file failed; if not, the device is gone.
    xhr.onerror = async () => {
      let alive = false;
      try {
        const res = await fetch('/api/session', { credentials: 'same-origin' });
        if (res.status === 401) {
          run.active.delete(item);
          resolve();
          return showLogin();
        }
        alive = res.ok;
      } catch { /* unreachable */ }
      if (alive) {
        fail('The upload was interrupted');
      } else {
        fail('The device could not be reached');
        if (++run.netFailures >= 2 && !run.stopped) {
          stopRun('Lost the connection to the device. Is the app still open on it?');
        }
      }
    };

    xhr.send(item.file);
  });
}

function stopRun(reason) {
  const run = state.run;
  if (!run || run.stopped || run.finished) return;
  run.stopped = reason;
  $('cancel-btn').disabled = true;
  for (const slot of run.active.values()) slot.xhr.abort();
}

function renderProgress() {
  const run = state.run;
  if (!run) return;
  let bytes = run.doneBytes;
  const names = [];
  for (const [item, slot] of run.active) {
    bytes += Math.min(slot.loaded, item.size);
    names.push(item.path);
  }
  const now = performance.now();
  run.samples.push({ t: now, bytes });
  while (run.samples.length > 2 && now - run.samples[0].t > 5000) run.samples.shift();
  const first = run.samples[0];
  const speed = now > first.t ? (bytes - first.bytes) / ((now - first.t) / 1000) : 0;

  $('bar').value = run.totalBytes ? bytes / run.totalBytes : (run.total ? (run.sent + run.failed.length) / run.total : 1);
  const handled = run.total - run.queue.length - run.active.size;
  const parts = [`${handled.toLocaleString()} of ${plural(run.total, 'file')}`,
    `${fmtBytes(bytes)} of ${fmtBytes(run.totalBytes)}`];
  if (speed > 0) {
    parts.push(`${fmtBytes(speed)}/s`);
    const left = fmtDuration((run.totalBytes - bytes) / speed);
    if (left && bytes < run.totalBytes) parts.push(`about ${left} left`);
  }
  $('progress-text').textContent = run.stopped ? 'Stopping…' : parts.join(' · ');
  $('progress-current').textContent = names.join(', ');
}

async function finishRun(run) {
  clearInterval(run.timer);
  $('cancel-btn').disabled = true;
  $('progress-text').textContent = 'Finishing: writing everything to the SD card…';
  $('progress-current').textContent = '';

  let synced = true;
  try { await api('POST', '/api/sync'); } catch { synced = false; }
  run.finished = true;
  if (!$('view-login').hidden) return; // the session ended; the login screen has taken over

  const left = run.queue.length;
  const title = run.stopped ? run.stopped : (run.failed.length ? 'Finished with problems' : 'Done');
  const parts = [`${plural(run.sent, 'file')} sent`];
  if (run.skipped) parts.push(`${run.skipped.toLocaleString()} skipped`);
  if (run.failed.length) parts.push(`${run.failed.length.toLocaleString()} failed`);
  if (left) parts.push(`${left.toLocaleString()} not sent`);
  $('result-title').textContent = title;
  $('result-text').textContent = parts.join(', ') + '. ' + (synced
    ? 'Everything received is saved; you can close the app on the device.'
    : 'The device did not confirm saving; check it before removing the SD card.');

  // Failed uploads and anything never started can be tried again. If the
  // app was restarted on the device, the retry leads to the PIN screen.
  run.retry = run.failed.filter((f) => f.retry).map((f) => f.item).concat(run.queue);
  show($('failed'), run.failed.length > 0);
  if (run.failed.length) {
    $('failed-summary').textContent = `Show ${plural(run.failed.length, 'failed item')}`;
    fillList($('failed-list'), run.failed.map((f) => ({ path: f.item.path, why: f.why })));
  }
  show($('retry-btn'), run.retry.length > 0);

  show($('send-progress'), false);
  show($('send-result'));
  loadDirQuiet();
}

// Refresh the listing behind the result without re-running the check.
async function loadDirQuiet() {
  try {
    const l = await api('GET', '/api/dirs?path=' + encodeURIComponent(state.dest));
    state.free = l.freeBytes;
    renderEntries(l);
    $('free').textContent = l.freeBytes == null ? '' : `${fmtBytes(l.freeBytes)} free`;
  } catch { /* the result panel already says what happened */ }
}

// ---------- start ----------

$('host').textContent = location.host;
(async () => {
  try {
    await api('GET', '/api/session');
    showMain();
  } catch (err) {
    if (err.status !== 401) {
      show($('view-loading'), false);
      show($('view-login'));
      $('login-error').textContent = `Cannot reach the device: ${err.message}`;
      show($('login-error'));
    }
  }
})();

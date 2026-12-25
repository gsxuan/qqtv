'use strict';
// Run: node tools/frontend-test.cjs (no browser or third-party dependencies).
const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.resolve(__dirname, '..');
const sources = Object.fromEntries(['app.js', 'features.js', 'sw.js', 'index.html', 'styles.css'].map((name) => [name, fs.readFileSync(path.join(root, 'web', name), 'utf8')]));

function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}
async function flush() { for (let i = 0; i < 40; i++) await Promise.resolve(); }
function clock() {
  let now = 0, next = 0;
  const jobs = new Map();
  return {
    setTimeout(fn, ms) { const id = ++next; jobs.set(id, { fn, at: now + ms }); return id; },
    setInterval(fn, ms) { const id = ++next; jobs.set(id, { fn, at: now + ms, interval: ms }); return id; },
    clearTimeout(id) { jobs.delete(id); },
    jump(ms) { now += ms; }, // Simulate a suspended browser without executing jobs.
    advance(ms) {
      const end = now + ms;
      for (;;) {
        const due = [...jobs].filter(([, job]) => job.at <= end).sort((a, b) => a[1].at - b[1].at)[0];
        if (!due) break;
        now = Math.max(now, due[1].at);
        if (due[1].interval) due[1].at = now + due[1].interval;
        else jobs.delete(due[0]);
        due[1].fn();
      }
      now = end;
    },
    get now() { return now; },
    get pending() { return jobs.size; },
  };
}
function json(data, status = 200) {
  return { ok: status >= 200 && status < 300, status, json: async () => data };
}
function abortError() { return new DOMException('Canceled', 'AbortError'); }
function blockedFetch(_url, opts) {
  return new Promise((resolve, reject) => {
    if (opts.signal.aborted) reject(abortError());
    else opts.signal.addEventListener('abort', () => reject(abortError()), { once: true });
  });
}
function element() {
  return {
    id: '', innerHTML: '', textContent: '', value: '', disabled: false,
    style: { setProperty(k, v) { this[k] = String(v); }, removeProperty(k) { delete this[k]; } },
    dataset: {},
    classList: { add() {}, remove() {}, toggle() {} },
    querySelector() { return null; }, querySelectorAll() { return []; },
    addEventListener() {}, removeEventListener() {}, focus() {}, setAttribute() {},
  };
}
function eventTarget() {
  const listeners = new Map();
  return {
    listeners,
    addEventListener(name, fn, opts = {}) {
      if (!listeners.has(name)) listeners.set(name, []);
      listeners.get(name).push({ fn, opts });
    },
    removeEventListener(name, fn) {
      listeners.set(name, (listeners.get(name) || []).filter((entry) => entry.fn !== fn));
    },
    dispatch(name, event = {}) {
      for (const entry of [...(listeners.get(name) || [])]) {
        if (entry.opts.signal && entry.opts.signal.aborted) continue;
        entry.fn({ type: name, ...event });
        if (entry.opts.once) this.removeEventListener(name, entry.fn);
      }
    },
  };
}
function frontend() {
  const time = clock(), handlers = new Map(), elements = new Map(), storage = new Map();
  const app = element(); elements.set('app', app); elements.set('player-root', element());
  const document = {
    visibilityState: 'visible',
    documentElement: element(),
    getElementById: (id) => elements.get(id) || null,
    querySelector: () => null, querySelectorAll: () => [], ...eventTarget(),
    createElement() {
      const el = element();
      const fields = new Map(['fx-auth-form', 'fx-auth-err', 'fx-auth-submit', 'fx-auth-user', 'fx-auth-pass', 'fx-auth-pass2'].map((id) => [id, element()]));
      fields.get('fx-auth-user').value = 'admin';
      fields.get('fx-auth-pass').value = fields.get('fx-auth-pass2').value = 'abcd';
      el.isConnected = false;
      el.querySelector = (selector) => fields.get(selector.replace(/^#/, '')) || null;
      el.remove = () => { el.isConnected = false; elements.delete(el.id); };
      return el;
    },
    body: { appendChild(el) { el.isConnected = true; elements.set(el.id, el); } },
  };
  const ctx = vm.createContext({
    document, console, AbortController, DOMException, TextDecoder, TextEncoder, URL, URLSearchParams,
    Blob, Response, ReadableStream, btoa,
    location: { pathname: '/', hash: '#/search/A' }, navigator: { userAgent: 'test', platform: 'test' },
    localStorage: { getItem(key) { return storage.get(key) || null; }, setItem(key, value) { storage.set(key, String(value)); } },
    Date: class extends Date { static now() { return time.now; } },
    performance: { now: () => time.now }, setTimeout: time.setTimeout, clearTimeout: time.clearTimeout,
    setInterval: time.setInterval, clearInterval: time.clearTimeout,
    fetch: async () => { throw new Error('Unexpected fetch'); },
    addEventListener(name, fn) { if (!handlers.has(name)) handlers.set(name, []); handlers.get(name).push(fn); },
    scrollTo() {}, confirm() { return true; },
  });
  ctx.window = ctx;
  // Execute real classic-script globals and override installation, but no page
  // boot/network calls. All tested functions come from the production files.
  vm.runInContext(sources['app.js'].replace(/\nroute\(\);\s*$/, '\n'), ctx, { filename: 'app.js' });
  vm.runInContext(sources['features.js'].split("window.addEventListener('hashchange', fxAfterRoute);")[0], ctx, { filename: 'features.js' });
  const state = vm.runInContext('({ S, P, FX, SUG, SEARCH_RUN, SEARCH_TASKS, FX_ORIG, API_TIMEOUT_MS, FX_SEARCH_TOTAL_MS, FX_SEARCH_IDLE_MS })', ctx);
  const renders = [], notices = [];
  ctx.renderSearchPage = () => renders.push(state.S.search);
  ctx.renderSearchHistory = () => {};
  ctx.toast = (msg) => notices.push(msg);
  return { ctx, time, state, renders, notices, elements, app, emit(name, event = {}) { for (const fn of handlers.get(name) || []) fn(event); } };
}
function stream(signal, honorAbort = true) {
  let controller, canceled = false;
  const body = new ReadableStream({
    start(c) { controller = c; },
    cancel() { canceled = true; },
  });
  if (honorAbort) signal.addEventListener('abort', () => { try { controller.error(abortError()); } catch (_) {} }, { once: true });
  return {
    response: new Response(body, { headers: { 'Content-Type': 'text/event-stream' } }),
    send(text) { controller.enqueue(new TextEncoder().encode(text)); },
    frame(event, payload, newline = '\n') { this.send(`event: ${event}${newline}data: ${JSON.stringify(payload)}${newline}${newline}`); },
    close() { controller.close(); },
    get canceled() { return canceled; },
  };
}
function result(query, extra = {}) { return { query, groups: [], ...extra }; }
function group(title) { return { title, sources: [{ siteKey: 'site', vodId: 'id' }], sourceCount: 1 }; }

test('api: default deadline, caller cancellation, pre-abort and cleanup', async () => {
  const f = frontend(); let calls = 0, options;
  f.ctx.fetch = (url, opts) => { calls++; options = opts; return blockedFetch(url, opts); };
  const caller = new AbortController();
  const pending = f.ctx.apiRetryNet('/api/test', { signal: caller.signal, body: { x: 1 }, method: 'POST' });
  assert.notEqual(options.signal, caller.signal);
  assert.equal(options.body, '{"x":1}');
  assert.equal(options.headers['Content-Type'], 'application/json');
  caller.abort();
  assert.equal((await pending).aborted, true);
  f.time.advance(700);
  assert.equal(calls, 1);
  assert.equal(f.time.pending, 0);
  await f.ctx.api('/api/test', { signal: caller.signal });
  assert.equal(calls, 1);
  const timeout = f.ctx.apiRetryNet('/api/test');
  f.time.advance(f.state.API_TIMEOUT_MS);
  const expired = await timeout;
  assert.equal(expired.aborted, true); assert.equal(expired.timedOut, true);
  assert.equal(calls, 2); assert.equal(f.time.pending, 0);
});

test('api: deadline includes response-body parsing and leaves caller signal intact', async () => {
  const f = frontend(), caller = new AbortController();
  f.ctx.fetch = async (_url, opts) => ({ ok: true, status: 200, json: () => new Promise((resolve, reject) => {
    opts.signal.addEventListener('abort', () => reject(abortError()), { once: true });
  }) });
  const pending = f.ctx.api('/api/test', { signal: caller.signal, timeoutMs: 100 });
  await flush(); f.time.advance(100);
  assert.equal((await pending).timedOut, true);
  assert.equal(caller.signal.aborted, false); assert.equal(f.time.pending, 0);
});

test('apiRetryNet: retries transport errors once, not HTTP or AbortError', async () => {
  const f = frontend(); let calls = 0;
  f.ctx.fetch = async () => { if (++calls === 1) throw new TypeError('Offline'); return json({ ok: true }); };
  const pending = f.ctx.apiRetryNet('/api/test');
  await flush(); f.time.advance(700);
  assert.equal((await pending).ok, true); assert.equal(calls, 2);
  f.ctx.fetch = async () => { calls++; return json({ error: 'HTTP failure' }, 500); };
  await f.ctx.apiRetryNet('/api/test'); assert.equal(calls, 3);
  f.ctx.fetch = async () => { calls++; throw abortError(); };
  assert.equal((await f.ctx.apiRetryNet('/api/test')).aborted, true); assert.equal(calls, 4);
  assert.equal(f.time.pending, 0);
});

test('apiRetryNet: cancellation during backoff prevents the second fetch', async () => {
  const f = frontend(), caller = new AbortController(); let calls = 0;
  f.ctx.fetch = async () => { calls++; throw new TypeError('Offline'); };
  const pending = f.ctx.apiRetryNet('/api/test', { signal: caller.signal });
  await flush(); caller.abort();
  assert.equal((await pending).aborted, true); assert.equal(calls, 1); assert.equal(f.time.pending, 0);
});

test('base and feature JSON search share one sequence, including same-query ABA', async () => {
  const f = frontend(), requests = [];
  f.state.FX.features = { searchStream: false };
  f.ctx.fetch = (url, opts) => { const d = deferred(); requests.push({ ...d, url, opts }); return d.promise; };
  const first = f.state.FX_ORIG.runSearch('A', { auto: true });
  f.ctx.location.hash = '#/search/B'; const second = f.ctx.runSearch('B');
  f.ctx.location.hash = '#/search/A'; const third = f.ctx.runSearch('A');
  assert.equal(requests[0].opts.signal.aborted, true); assert.equal(requests[1].opts.signal.aborted, true);
  requests[2].resolve(json(result('wrong-server-query', { marker: 'latest' }))); await third;
  requests[0].resolve(json(result('A', { marker: 'old' }))); requests[1].resolve(json(result('B')));
  await Promise.all([first, second]);
  assert.equal(f.state.S.search.query, 'A'); assert.equal(f.state.S.search.marker, 'latest');
  assert.equal(f.state.S.search.loaded, true); assert.equal(requests.length, 3);
  assert.equal(f.notices.length, 0); assert.equal(f.time.pending, 0);
});

test('SSE: stale progress/final cannot apply or trigger fallback/automatic opening', async () => {
  const f = frontend(), requests = [];
  f.ctx.fetch = async (url, opts) => { const s = stream(opts.signal, false); requests.push({ s, url, opts }); return s.response; };
  const first = f.ctx.runSearch('A', { auto: true }); await flush();
  requests[0].s.frame('progress', result('A', { partial: true, groups: [group('Old')] })); await flush();
  f.ctx.location.hash = '#/search/B'; const second = f.ctx.runSearch('B'); await flush();
  requests[1].s.frame('done', result('B', { partial: false, marker: 'new' })); await second;
  requests[0].s.frame('done', result('A', { partial: false, groups: [group('Old')] })); await first;
  assert.equal(f.state.S.search.query, 'B'); assert.equal(f.state.S.search.marker, 'new');
  assert.equal(requests.length, 2); assert.equal(f.notices.length, 0); assert.equal(f.time.pending, 0);
});

test('SSE EOF with only progress falls back; old fallback cannot overwrite a new run', async () => {
  const f = frontend(), requests = []; let oldStream;
  f.ctx.fetch = (url, opts) => {
    if (url.includes('/stream')) {
      if (!oldStream) { oldStream = stream(opts.signal); return Promise.resolve(oldStream.response); }
      const s = stream(opts.signal); requests.push({ s, url }); return Promise.resolve(s.response);
    }
    const d = deferred(); requests.push({ ...d, url, opts }); return d.promise;
  };
  const first = f.ctx.runSearch('A', { auto: true }); await flush();
  oldStream.frame('progress', result('A', { partial: true })); oldStream.close(); await flush();
  const fallback = requests[0]; assert.match(fallback.url, /\/api\/search\?q=A/);
  f.ctx.location.hash = '#/search/B'; const second = f.ctx.runSearch('B'); await flush();
  assert.equal(fallback.opts.signal.aborted, true);
  requests[1].s.frame('done', result('B', { partial: false, marker: 'new' })); await second;
  fallback.resolve(json(result('A', { groups: [group('Old')] }))); await first;
  assert.equal(f.state.S.search.query, 'B'); assert.equal(f.state.S.search.marker, 'new');
  assert.equal(f.notices.length, 0); assert.equal(f.time.pending, 0);
});

test('SSE: split CRLF, malformed frames and done event finalize once without waiting for EOF', async () => {
  const f = frontend(); let s, calls = 0;
  f.ctx.fetch = async (_url, opts) => { calls++; s = stream(opts.signal); return s.response; };
  const pending = f.ctx.runSearch('A'); await flush();
  s.send(': heartbeat\r\n\r\nevent: progress\r\ndata: not-json\r\n\r\n');
  const frame = 'event: done\r\ndata: ' + JSON.stringify(result('server-query', { marker: 'final' })) + '\r\n\r\n';
  const split = frame.indexOf('\r') + 1;
  s.send(frame.slice(0, split)); await flush(); s.send(frame.slice(split)); await pending;
  assert.equal(f.state.S.search.query, 'A'); assert.equal(f.state.S.search.loaded, true);
  assert.equal(f.state.S.search.loading, false); assert.equal(f.state.S.search.marker, 'final');
  assert.equal(calls, 1); assert.equal(f.time.pending, 0);
});

test('SSE: independent 20s idle deadline falls back without canceling the run', async () => {
  const f = frontend(); let s, fallbackSignal, calls = 0;
  f.ctx.fetch = async (url, opts) => {
    calls++;
    if (url.includes('/stream')) { s = stream(opts.signal); return s.response; }
    fallbackSignal = opts.signal; return json(result('A', { marker: 'fallback' }));
  };
  const pending = f.ctx.runSearch('A'); await flush();
  f.time.advance(f.state.FX_SEARCH_IDLE_MS); await pending;
  assert.equal(f.state.S.search.marker, 'fallback'); assert.equal(fallbackSignal.aborted, false);
  assert.equal(f.state.SEARCH_RUN.current.controller.signal.aborted, false);
  assert.equal(calls, 2); assert.equal(f.time.pending, 0);
});

test('SSE: heartbeat activity cannot extend the 60s total deadline', async () => {
  const f = frontend(); let s, calls = 0;
  assert.ok(f.state.FX_SEARCH_TOTAL_MS >= 55000);
  f.ctx.fetch = async (url, opts) => {
    calls++;
    if (url.includes('/stream')) { s = stream(opts.signal); return s.response; }
    return json(result('A', { marker: 'deadline-fallback' }));
  };
  const pending = f.ctx.runSearch('A'); await flush();
  for (let i = 0; i < 3; i++) { f.time.advance(15000); s.send(': heartbeat\n\n'); await flush(); }
  f.time.advance(14999); await flush(); assert.equal(calls, 1);
  f.time.advance(1); await pending;
  assert.equal(calls, 2); assert.equal(f.state.S.search.marker, 'deadline-fallback'); assert.equal(f.time.pending, 0);
});

test('route/pagehide cancel searches and suggestions and invalidate partial reuse', async () => {
  for (const event of ['hashchange', 'pagehide']) {
    const f = frontend(); let calls = 0;
    f.ctx.fetch = (url, opts) => { calls++; return blockedFetch(url, opts); };
    const pending = f.ctx.runSearch('A');
    const controller = f.state.SEARCH_RUN.current.controller;
    f.state.SUG.controller = new AbortController(); const suggestion = f.state.SUG.controller;
    f.ctx.showHistory = () => {};
    if (event === 'hashchange') f.ctx.location.hash = '#/history';
    f.emit(event); await pending;
    assert.equal(controller.signal.aborted, true); assert.equal(suggestion.signal.aborted, true);
    assert.equal(f.state.S.search.loaded, false); assert.equal(calls, 1); assert.equal(f.time.pending, 0);
  }
});

test('automatic candidate parsing cannot navigate after a newer search starts', async () => {
  const f = frontend(), opened = deferred(); let openSignal;
  f.state.FX.features = { searchStream: false };
  f.ctx.fetch = async (url, opts) => {
    if (url === '/api/search/open') { openSignal = opts.signal; return opened.promise; }
    const q = new URL(url, 'http://qqtv.test').searchParams.get('q');
    return json(result(q, { groups: q === 'A' ? [group('A')] : [] }));
  };
  const first = f.ctx.runSearch('A', { auto: true }); await flush(); assert.ok(openSignal);
  f.ctx.location.hash = '#/search/B'; await f.ctx.runSearch('B');
  opened.resolve(json({ titleId: 'old-title', title: 'A', sourceCount: 1 })); await first;
  assert.equal(openSignal.aborted, true); assert.equal(f.ctx.location.hash, '#/search/B');
  assert.equal(f.state.S._autoPlayFor, '');
  await f.ctx.autoOpenSearchTop('A'); assert.equal(f.ctx.location.hash, '#/search/B');
});

test('automatic opening is one-shot for a current successful search', async () => {
  const f = frontend(); f.state.S.search = { ...result('A', { groups: [group('A')] }), loaded: true, loading: false };
  let opens = 0;
  f.ctx.openSearchCandidates = async () => { opens++; };
  await f.ctx.autoOpenSearchTop('A'); await f.ctx.autoOpenSearchTop('A');
  assert.equal(opens, 1);
});

test('old track parsing cannot write into the next search track map', async () => {
  const f = frontend(), tracks = deferred(); let signal;
  f.state.FX.features = { searchStream: false };
  f.state.S.search = { ...result('A', { groups: [group('A')] }), loaded: true };
  f.ctx.fetch = async (url, opts) => {
    if (url === '/api/search/tracks') { signal = opts.signal; return tracks.promise; }
    return json(result('B'));
  };
  f.ctx.bindSearchEvents();
  const tk = { dataset: { tracks: '0-0' } };
  const click = f.app.onclick({ target: { closest: (selector) => selector === '[data-tracks]' ? tk : null } });
  f.ctx.location.hash = '#/search/B'; await f.ctx.runSearch('B');
  tracks.resolve(json({ groups: ['old'] })); await click;
  assert.equal(signal.aborted, true); assert.equal(Object.keys(f.state.S.searchTracks).length, 0);
});

test('progressive search stop button cancels streaming and preserves partial results', async () => {
  const f = frontend(); let s;
  f.ctx.fetch = async (_url, opts) => { s = stream(opts.signal); return s.response; };
  const pending = f.ctx.runSearch('A'); await flush();
  s.frame('progress', result('A', { partial: true, groups: [group('A1'), group('A2')], done: 2, total: 5, percent: 40 })); await flush();
  assert.equal(f.state.S.search.loading, true);
  const run = f.state.SEARCH_RUN.current;
  const box = element(), meta = element(), tasks = element(), stop = element();
  const map = { '#search-results': box, '#sr-meta': meta, '#sr-tasks': tasks, '#sr-stop': stop };
  f.ctx.$ = (sel) => map[sel] || null;
  f.ctx.fxRenderSearchPage();
  assert.match(box.innerHTML, /data-sr-stop="all"/);
  assert.match(box.innerHTML, /停止搜索/);
  assert.equal(stop.hidden, false);
  assert.equal(stop.textContent, '停止');
  const didStop = f.ctx.stopSearchRun();
  assert.equal(didStop, true);
  assert.equal(run.controller.signal.aborted, true);
  assert.equal(f.state.S.search.loading, false);
  assert.equal(f.state.S.search.loaded, true);
  assert.equal(f.state.S.search.stopped, true);
  assert.equal(f.state.S.search.groups.length, 2);
  await pending;
  assert.equal(f.state.S.search.stopped, true);
  assert.equal(f.state.S.search.loading, false);
  assert.equal(f.notices.at(-1), '已停止搜索，已保留当前结果');
  f.ctx.fxRenderSearchPage();
  assert.match(box.innerHTML, /已停止搜索/);
  assert.match(box.innerHTML, /已保留 2 组结果/);
  assert.match(box.innerHTML, /data-sr-retry/);
  assert.ok(!box.innerHTML.includes('data-sr-stop="all"'));
  assert.equal(stop.hidden, true);
  assert.equal(f.time.pending, 0);
});

test('long track parsing exposes stop and cancellation keeps the current search', async () => {
  const f = frontend(); let signal;
  f.state.FX.features = { searchStream: false };
  f.state.S.search = { ...result('A', { groups: [group('A')] }), loaded: true, loading: false };
  f.ctx.fetch = (url, opts) => { if (url === '/api/search/tracks') { signal = opts.signal; return blockedFetch(url, opts); } return json(result('A')); };
  f.ctx.bindSearchEvents();
  const tk = { dataset: { tracks: '0-0' } };
  const click = f.app.onclick({ target: { closest: (sel) => sel === '[data-tracks]' ? tk : null } });
  await flush();
  assert.ok(signal);
  assert.equal(f.state.SEARCH_TASKS.size, 1);
  assert.equal(f.state.S.searchTracks['0-0'].loading, true);
  assert.match(f.ctx.searchTaskBarHTML(), /解析线路：/);
  assert.match(f.ctx.searchTaskBarHTML(), /data-sr-stop-task="task-/);
  const key = [...f.state.SEARCH_TASKS.keys()][0];
  const g = group('A'); g.sources[0].siteType = 3;
  const tracksHtml = f.ctx.searchGroupHTML(g, 0);
  assert.match(tracksHtml, /sr-tracks-loading/);
  assert.match(tracksHtml, /data-sr-stop-task="task-1"/);
  const stopBtn = { dataset: { srStopTask: key } };
  await f.app.onclick({ target: { closest: (sel) => sel === '[data-sr-stop-task]' ? stopBtn : null } });
  assert.equal(signal.aborted, true);
  assert.equal(f.state.S.searchTracks['0-0'].stopped, true);
  assert.equal(f.state.SEARCH_TASKS.size, 0);
  await click;
  assert.equal(f.state.SEARCH_RUN.current.controller.signal.aborted, false);
  assert.equal(f.state.S.search.query, 'A');
});

test('candidate parsing turns the action into stop and cancellation prevents navigation', async () => {
  const f = frontend(); let signal;
  f.state.FX.features = { searchStream: false };
  f.state.S.search = { ...result('A', { groups: [group('A')] }), loaded: true, loading: false };
  f.ctx.location.hash = '#/search/A';
  f.ctx.fetch = (url, opts) => { signal = opts.signal; return blockedFetch(url, opts); };
  const btn = { textContent: '打开对比', disabled: false, dataset: {}, classList: { add() {}, remove() {} } };
  const pending = f.ctx.openSearchCandidates(group('A'), null, btn, { autoPlay: true });
  await flush();
  assert.ok(signal);
  assert.equal(btn.textContent, '停止解析');
  assert.ok(btn.dataset.srStopTask);
  assert.equal(f.state.SEARCH_TASKS.size, 1);
  assert.match(f.ctx.searchTaskBarHTML(), /解析候选源：A/);
  const key = [...f.state.SEARCH_TASKS.keys()][0];
  f.ctx.cancelSearchTask(key);
  assert.equal(signal.aborted, true);
  await pending;
  assert.equal(btn.textContent, '打开对比');
  assert.equal(btn.disabled, false);
  assert.equal(btn.dataset.srStopTask, undefined);
  assert.equal(f.state.S._autoPlayFor, '');
  assert.equal(f.ctx.location.hash, '#/search/A');
  assert.equal(f.state.SEARCH_TASKS.size, 0);
  assert.match(f.notices.at(-1), /已停止解析候选源/);
});

test('suggestion requests use cancellation and same-query sequence guards', async () => {
  const f = frontend(), requests = [];
  f.ctx.fetch = (url, opts) => { const d = deferred(); requests.push({ ...d, opts }); return d.promise; };
  f.state.SUG.query = 'AA'; const first = f.ctx.fetchRemoteSug('AA');
  f.ctx.hideSug(); f.state.SUG.query = 'AA'; const second = f.ctx.fetchRemoteSug('AA');
  requests[1].resolve(json({ groups: [{ title: 'New' }] })); await second;
  requests[0].resolve(json({ groups: [{ title: 'Old' }] })); await first;
  assert.equal(requests[0].opts.signal.aborted, true); assert.equal(f.state.SUG.remote[0].title, 'New');
});

test('fresh auth status opens setup UI even when enabled=false/authenticated=true', async () => {
  const f = frontend(), calls = []; let setup = false, routed = 0;
  f.ctx.fetch = async (url, opts) => {
    calls.push(url);
    if (url === '/api/auth/setup') { setup = true; assert.equal(JSON.parse(opts.body).password, 'abcd'); return json({ ok: true }); }
    assert.equal(url, '/api/auth/status');
    return json(setup ? { enabled: true, authenticated: true, hasPassword: true, syncDeviceId: 'account' }
      : { enabled: false, authenticated: true, hasPassword: false });
  };
  f.ctx.route = () => { routed++; }; f.ctx.fxLoadFeatures = async () => {}; f.ctx.fxAfterRoute = () => {};
  await f.ctx.fxBootAuth();
  const overlay = f.elements.get('fx-auth-overlay'); assert.ok(overlay);
  assert.match(overlay.innerHTML, /设置并登录/); assert.match(overlay.innerHTML, /fx-auth-pass2/);
  await overlay.querySelector('#fx-auth-form').onsubmit({ preventDefault() {} });
  assert.ok(calls.includes('/api/auth/setup')); assert.ok(!calls.includes('/api/auth/login'));
  assert.equal(f.elements.has('fx-auth-overlay'), false); assert.equal(f.state.S.deviceId, 'account'); assert.equal(routed, 1);
});

test('password-protected initial APIs can open setup, and missing cookies do not cause a route/login loop', async () => {
  const f = frontend(), calls = [];
  f.ctx.fetch = async (url) => {
    calls.push(url);
    if (url === '/api/protected') return json({ authRequired: true, error: 'Setup required' }, 401);
    if (url === '/api/auth/setup') return json({ ok: true });
    return json({ enabled: true, authenticated: false, hasPassword: calls.includes('/api/auth/setup') });
  };
  let routed = 0; f.ctx.route = () => { routed++; };
  await f.ctx.api('/api/protected'); await flush();
  const overlay = f.elements.get('fx-auth-overlay'); assert.ok(overlay);
  assert.match(overlay.innerHTML, /设置并登录/);
  await overlay.querySelector('#fx-auth-form').onsubmit({ preventDefault() {} });
  assert.equal(routed, 0); assert.equal(f.elements.has('fx-auth-overlay'), true);
  assert.match(overlay.querySelector('#fx-auth-err').textContent, /Cookie/);
  assert.ok(!calls.includes('/api/auth/login'));
});

test('auth status failures never guess a login/setup form', async () => {
  const f = frontend(); f.ctx.fetch = async () => json({ error: 'Unavailable' }, 503);
  await f.ctx.showLoginOverlay(); assert.equal(f.elements.has('fx-auth-overlay'), false);
  assert.equal(f.notices[0], 'Unavailable');
});

test('base management panel resolver is reused with compatible global entry points', () => {
  const f = frontend();
  const panelNames = ['overview', 'xptx', 'skills', 'ai', 'tasks', 'playback'];
  for (const name of panelNames) f.ctx[name + 'PanelHTML'] = () => 'panel-' + name;
  f.ctx.aiUsagePanelHTML = () => 'usage-';
  for (const name of panelNames) assert.equal(f.ctx.baseAdminPanelHTML(name), 'panel-' + name);
  assert.equal(f.ctx.baseAdminPanelHTML('usage'), 'usage-'); assert.equal(f.ctx.baseAdminPanelHTML('unknown'), '');
  assert.equal(f.ctx.runSearch, f.ctx.fxRunSearch); assert.equal(f.ctx.renderAdmin, f.ctx.fxRenderAdmin);
  f.ctx.baseAdminPanelHTML = (tab) => 'shared-' + tab; f.ctx.bindAdmin = () => {};
  f.state.S.adminTab = 'overview'; f.ctx.renderAdmin(); assert.match(f.app.innerHTML, /shared-overview/);
  assert.match(f.app.innerHTML, /class="admin-mobile-nav"/);
  assert.match(f.app.innerHTML, /id="admin-tab-select"/);
  assert.match(f.app.innerHTML, /<option value="overview" selected>概览<\/option>/);
  assert.match(f.ctx.adminMobileNavHTML('security', { label: '安全与访问', desc: '登录' }), /<option value="security" selected>安全与访问<\/option>/);
  f.state.FX_ORIG.renderAdmin(); assert.match(f.app.innerHTML, /shared-overview/);
});

test('SSE: stale 401 does not open authentication or overwrite the current search', async () => {
  const f = frontend(), old = deferred(); let calls = 0, overlays = 0;
  f.ctx.showLoginOverlay = async () => { overlays++; };
  f.ctx.fetch = async (_url, opts) => {
    calls++;
    if (calls === 1) return old.promise;
    const s = stream(opts.signal); s.frame('done', result('B', { partial: false })); return s.response;
  };
  const first = f.ctx.runSearch('A');
  f.ctx.location.hash = '#/search/B'; await f.ctx.runSearch('B');
  old.resolve(json({ authRequired: true, error: 'Old 401' }, 401)); await first;
  assert.equal(overlays, 0); assert.equal(f.state.S.search.query, 'B'); assert.equal(calls, 2);
});

test('SSE idle deadline also covers waiting for response headers', async () => {
  const f = frontend(); let calls = 0;
  f.ctx.fetch = (url, opts) => {
    calls++;
    return url.includes('/stream') ? blockedFetch(url, opts) : Promise.resolve(json(result('A', { marker: 'headers-fallback' })));
  };
  const pending = f.ctx.runSearch('A'); f.time.advance(f.state.FX_SEARCH_IDLE_MS); await pending;
  assert.equal(f.state.S.search.marker, 'headers-fallback'); assert.equal(calls, 2); assert.equal(f.time.pending, 0);
});

test('leaving the intended search route clears pending automatic-opening intent', () => {
  const f = frontend(); f.state.S.autoOpenQuery = 'A'; f.ctx.showHistory = () => {};
  f.ctx.location.hash = '#/history'; f.emit('hashchange'); assert.equal(f.state.S.autoOpenQuery, '');
  f.state.S.autoOpenQuery = 'A'; f.emit('pagehide'); assert.equal(f.state.S.autoOpenQuery, '');
});

test('existing-password authentication keeps the ordinary login entry compatible', async () => {
  const f = frontend(), calls = []; let loggedIn = false;
  f.ctx.fetch = async (url) => {
    calls.push(url);
    if (url === '/api/auth/login') { loggedIn = true; return json({ ok: true }); }
    return json({ hasPassword: true, enabled: true, authenticated: loggedIn });
  };
  f.ctx.route = () => {}; f.ctx.fxLoadFeatures = async () => {}; f.ctx.fxAfterRoute = () => {};
  await f.ctx.showLoginOverlay(); const overlay = f.elements.get('fx-auth-overlay');
  assert.match(overlay.innerHTML, /登录后继续/); assert.match(overlay.innerHTML, /永久有效/); assert.ok(!overlay.innerHTML.includes('fx-auth-pass2'));
  await overlay.querySelector('#fx-auth-form').onsubmit({ preventDefault() {} });
  assert.ok(calls.includes('/api/auth/login')); assert.ok(!calls.includes('/api/auth/setup'));
  assert.equal(f.elements.has('fx-auth-overlay'), false);
});

test('login screen renders only after auth lock, never prefills admin and requires a username', async () => {
  const f = frontend(), calls = [];
  f.ctx.fetch = async (url) => { calls.push(url); return json({ hasPassword: true, enabled: true, authenticated: false, username: 'root' }); };
  f.app.innerHTML = '<header>should be hidden</header>';
  await f.ctx.showLoginOverlay();
  const overlay = f.elements.get('fx-auth-overlay');
  assert.ok(overlay);
  assert.match(overlay.className, /fx-auth-screen/);
  assert.ok(!/value="(?:admin|root)"/.test(overlay.innerHTML), 'login username must not be prefilled with admin or last username');
  assert.match(overlay.innerHTML, /登录后继续/);
  assert.equal(f.app.innerHTML, '');
  assert.equal(f.ctx.fxAuthBlocked, true);
  const user = overlay.querySelector('#fx-auth-user');
  user.value = '';
  await overlay.querySelector('#fx-auth-form').onsubmit({ preventDefault() {} });
  assert.match(overlay.querySelector('#fx-auth-err').textContent, /请输入用户名/);
  assert.equal(calls.includes('/api/auth/login'), false);
  assert.equal(f.elements.has('fx-auth-overlay'), true);
});

test('boot leaves the app blank while unauthenticated and unlocks only after auth', async () => {
  const f = frontend(), calls = [];
  f.ctx.route = () => { calls.push('route'); };
  f.ctx.fxLoadFeatures = async () => {};
  f.ctx.fxAfterRoute = () => {};
  let authed = false;
  f.ctx.fetch = async (url) => {
    assert.equal(url, '/api/auth/status');
    return json(authed
      ? { hasPassword: true, enabled: true, authenticated: true, username: 'alice', role: 'user', isAdmin: false, syncDeviceId: 'acct-alice' }
      : { hasPassword: true, enabled: true, authenticated: false });
  };
  await f.ctx.fxBootAuth('boot');
  assert.equal(f.app.innerHTML, '');
  assert.equal(f.ctx.fxAuthBlocked, true);
  assert.ok(f.elements.get('fx-auth-overlay'));
  assert.equal(calls.length, 0);
  authed = true;
  await f.ctx.fxBootAuth('boot');
  assert.equal(f.ctx.fxAuthBlocked, false);
  assert.equal(calls.filter((x) => x === 'route').length, 1);
  assert.equal(f.state.S.deviceId, 'acct-alice');
});

test('normal users lose admin/monitor navigation and admin routes while admins keep them', () => {
  const f = frontend();
  f.ctx.fxAuthBlocked = false;
  f.state.FX.auth = { authenticated: true, hasPassword: true, enabled: true, username: 'alice', role: 'user', isAdmin: false, syncDeviceId: 'acct-alice' };
  const userHead = f.ctx.headerHTML('home');
  assert.ok(!userHead.includes('href="/#/monitor"'));
  assert.ok(!userHead.includes('href="/admin"'));
  assert.match(userHead, /id="fx-account-btn"/);
  assert.match(userHead, /alice/);
  assert.match(userHead, /普通用户/);
  let homeShown = 0, adminShown = 0;
  f.ctx.showHome = () => { homeShown++; };
  f.ctx.showAdmin = () => { adminShown++; };
  f.ctx.showMonitor = () => { adminShown++; };
  f.ctx.location.pathname = '/admin'; f.ctx.location.hash = '';
  f.ctx.route();
  assert.equal(adminShown, 0); assert.equal(homeShown, 1);
  assert.match(f.notices.at(-1), /需要管理员权限/);
  f.ctx.location.pathname = '/'; f.ctx.location.hash = '#/monitor';
  f.ctx.route();
  assert.equal(adminShown, 0); assert.equal(homeShown, 2);
  f.state.FX.auth = { authenticated: true, hasPassword: true, enabled: true, username: 'root', role: 'admin', isAdmin: true, syncDeviceId: 'acct-root' };
  const adminHead = f.ctx.headerHTML('admin');
  assert.match(adminHead, /href="\/#\/monitor"/);
  assert.match(adminHead, /href="\/admin"/);
  assert.match(adminHead, /管理员/);
  f.ctx.location.pathname = '/'; f.ctx.location.hash = '#/monitor';
  f.ctx.route();
  assert.equal(adminShown, 1);
});

test('account menu, admin user panel and security panel reflect multi-user roles', () => {
  const f = frontend();
  const userModal = f.ctx.fxAccountModalHTML({ username: 'alice', isAdmin: false });
  assert.match(userModal, /普通用户/);
  assert.match(userModal, /修改我的密码/);
  assert.match(userModal, /id="fx-account-logout"/);
  const adminModal = f.ctx.fxAccountModalHTML({ username: 'root', isAdmin: true });
  assert.match(adminModal, /管理员/);
  f.state.FX.auth = { username: 'root', isAdmin: true };
  const users = f.ctx.fxUsersPanelHTML({
    items: [
      { username: 'root', role: 'admin', isAdmin: true, disabled: false },
      { username: 'alice', role: 'user', isAdmin: false, disabled: false, updatedAt: '2026-12-22T12:00:00Z' },
      { username: 'bob', role: 'user', isAdmin: false, disabled: true },
    ],
  });
  assert.match(users, /data-fx-admin="user-create"/);
  assert.match(users, /id="fx-user-new-name"/);
  assert.match(users, /id="fx-user-new-role"/);
  assert.match(users, /alice/);
  assert.match(users, /普通用户/);
  assert.match(users, /已停用/);
  assert.match(users, /当前账号/);
  assert.match(users, /data-fx-admin="user-toggle-role" data-user="root"[^>]*disabled/);
  assert.match(users, /data-fx-admin="user-delete" data-user="root"[^>]*disabled/);
  assert.match(users, /data-fx-admin="user-reset-pw" data-user="alice"/);
  const pwModal = f.ctx.fxUserPasswordModalHTML('alice');
  assert.match(pwModal, /alice/);
  assert.match(pwModal, /id="fx-user-pw-form"/);
  const sec = f.ctx.fxSecurityPanelHTML({
    sec: {
      hasPassword: true, enabled: true, username: 'root', allowPrivateUpstream: false, trustProxy: true,
      allowedOrigins: [], maxStreams: 64, loginMaxFails: 2, loginBanDays: 365,
      loginBans: [{ ip: '203.0.113.9', remainingDays: 365, bannedUntil: '2027-12-22T00:00:00Z' }],
    },
    status: { authenticated: true, username: 'root', role: 'admin', syncDeviceId: 'acct-root' },
  });
  assert.match(sec, /多用户登录已启用/);
  assert.match(sec, /用户管理/);
  assert.match(sec, /修改我的密码/);
  assert.match(sec, /登录失败封禁/);
  assert.match(sec, /id="fx-sec-login-max" type="number" min="1" max="20" value="2"/);
  assert.match(sec, /id="fx-sec-login-days" type="number" min="1" max="3650" value="365"/);
  assert.match(sec, /203\.0\.113\.9/);
  assert.match(sec, /data-fx-admin="sec-unban-ip" data-ip="203\.0\.113\.9"/);
  assert.match(sec, /data-fx-admin="sec-clear-bans"/);
  assert.match(sec, /默认错误 2 次封禁 365 天/);
  assert.ok(!sec.includes('fx-sec-enabled'));
  assert.ok(!sec.includes('fx-sec-user'));
  assert.ok(!sec.includes('关闭后无需登录'));
});

test('browser local data is scoped per account and legacy admin data migrates only for admin', () => {
  const f = frontend();
  f.ctx.localStorage.setItem('qqtv_search_history', '["legacy"]');
  f.ctx.setStateScope = (scope) => f.ctx.setQQTVStorageScope(scope);
  f.ctx.setQQTVStorageScope('acct-a');
  f.ctx.pushSearchHistory('A');
  f.ctx.setPref('fontSize', 20);
  assert.deepEqual([...f.ctx.getSearchHistory()], ['A']);
  assert.equal(f.ctx.getPrefs().fontSize, 20);
  f.ctx.setQQTVStorageScope('acct-b');
  assert.deepEqual([...f.ctx.getSearchHistory()], []);
  assert.equal(f.ctx.getPrefs().fontSize, 16);
  f.ctx.fxMigrateAdminLocalScope('acct-admin');
  f.ctx.setQQTVStorageScope('acct-admin');
  assert.deepEqual([...f.ctx.getSearchHistory()], ['legacy']);
  assert.equal(f.ctx.qqtvStorageGet('qqtv_scope_migrated::acct-admin'), null);
  assert.equal(f.ctx.localStorage.getItem('qqtv_scope_migrated::acct-admin'), '1');
});

test('normal users do not see cache or auto-cache controls; logout blanks personal UI', async () => {
  const f = frontend();
  f.state.FX.auth = { authenticated: true, hasPassword: true, enabled: true, username: 'alice', isAdmin: false, syncDeviceId: 'acct-alice' };
  assert.equal(f.ctx.fxAutoCacheControlHTML({ autoCache: true }), '');
  const row = f.ctx.fxFollowRowHTML({ titleId: 't1', title: '测试', currentEpisodeCount: 2, autoCache: true });
  assert.ok(!row.includes('data-fx-follow-cache'));
  f.state.FX.auth = { authenticated: true, hasPassword: true, enabled: true, username: 'root', isAdmin: true, syncDeviceId: 'acct-root' };
  assert.match(f.ctx.fxAutoCacheControlHTML({ autoCache: true }), /fx-btn-autocache/);
  assert.match(f.ctx.fxFollowRowHTML({ titleId: 't1', title: '测试', currentEpisodeCount: 2, autoCache: true }), /data-fx-follow-cache/);
  f.app.innerHTML = '<main>旧账号内容</main>';
  f.state.S.history = [{ titleId: 'secret' }];
  f.ctx.fetch = async () => json({ hasPassword: true, enabled: true, authenticated: false });
  await f.ctx.fxLogoutToAuth();
  assert.equal(f.app.innerHTML, '');
  assert.equal(f.ctx.fxAuthBlocked, true);
  assert.equal(f.state.S.history.length, 0);
  assert.ok(f.elements.get('fx-auth-overlay'));
});

test('short drama tab renders browse cards, watch progress, detail episodes and pagination', () => {
  const f = frontend();
  f.ctx.setQQTVStorageScope('acct-test');
  f.ctx.fxSaveDramaWatch({
    dramaId: 'hongguo:safe-drama-101', title: '安全短剧', cover: 'https://video.hongguo.net/p.jpg',
    episodeIndex: 1, episodeId: '1002', episodeName: '第2集', episodeCount: 3, positionSec: 60, durationSec: 120,
  });
  const st = f.ctx.fxDramaState();
  st.source = 'hongguo';
  st.sources = [
    { id: 'fedi', name: '开放剧库', description: '公版 / CC 授权 · 完整公开剧集' },
    { id: 'hongguo', name: '红果短剧', description: '官方剧库' },
  ];
  st.categories = [{ id: 'suspense', name: '悬疑', count: 30 }];
  st.category = 'suspense'; st.defaultCategory = 'suspense';
  st.items = [{
    id: 'hongguo:safe-drama-101', title: '安全<短剧>', cover: 'https://video.hongguo.net/a.jpg',
    episodes: 3, category: '悬疑', tags: ['悬疑', '反转'], score: '8.5', statusLabel: '已完结',
  }];
  st.total = 30; st.hasMore = true; st.loading = false;
  const browse = f.ctx.fxDramaBrowseHTML();
  assert.match(browse, /href="#\/drama\/hongguo%3Asafe-drama-101"/);
  assert.match(browse, /安全&lt;短剧&gt;/);
  assert.match(browse, /class="fx-drama-cat active"/);
  assert.match(browse, /继续观看/);
  assert.match(browse, /data-drama-continue="hongguo:safe-drama-101"/);
  assert.match(browse, /已看 50%/);
  assert.match(browse, /data-drama-more/);
  assert.match(browse, /data-drama-refresh/);
  assert.equal(f.ctx.fxDramaCardHTML({ id: 'x', title: '片', cover: '' }).includes('fx-drama-poster-fb'), true);

  st.detail = {
    drama: {
      id: 'hongguo:safe-drama-101', sourceId: 'safe-drama-101', sourceName: '红果短剧', title: '安全短剧',
      description: '简介<安全>', category: '悬疑', statusLabel: '已完结', score: '8.5', episodes: 60,
    },
    episodes: Array.from({ length: 60 }, (_, i) => ({ id: String(1001 + i), no: i + 1, title: '第' + (i + 1) + '集', playable: true })),
    totalEpisodes: 60, playableEpisodes: 60,
  };
  st.detailPage = 0;
  const detail = f.ctx.fxDramaDetailHTML();
  assert.match(detail, /data-drama-play-ep="1"/);
  assert.match(detail, /继续播放 第2集/);
  assert.match(detail, /data-drama-resume="1"/);
  assert.match(detail, /简介&lt;安全&gt;/);
  assert.match(detail, /data-drama-ep-page="0"[^>]*>1-50</);
  assert.match(detail, /data-drama-ep-page="1"[^>]*>51-60</);
  assert.match(detail, /data-drama-play-ep="49"/);
  assert.ok(!detail.includes('data-drama-play-ep="50"'));
  st.detailPage = 1;
  const detail2 = f.ctx.fxDramaDetailHTML();
  assert.match(detail2, /data-drama-play-ep="50"/);
  assert.match(detail2, /class="fx-drama-ep-page active"[^>]*>51-60</);
  st.detail.episodes[0].playable = false;
  st.detail.episodes[0].id = '';
  st.detailPage = 0;
  const locked = f.ctx.fxDramaDetailHTML();
  assert.match(locked, /class="fx-drama-ep locked"[^>]*data-drama-locked="1"/);
  assert.match(locked, /可直接播放 59 集完整正片/);
  assert.match(locked, /需在红果短剧 App 登录观看/);
  st.detail.episodes[0].playable = true;
  st.detail.episodes[0].id = '1001';
  st.detail.previewOnly = true;
  st.detail.previewNote = '公开源试看说明';
  st.detail.totalEpisodes = 84;
  const preview = f.ctx.fxDramaDetailHTML();
  assert.match(preview, /继续试看 第2集/);
  assert.match(preview, /公开源试看说明/);
  assert.match(preview, /提供 60 集试看片段/);
  assert.match(preview, /共 84 集，其中提供 60 集官方试看片段/);
  f.ctx.setQQTVStorageScope('');
});

test('short drama watch storage is account scoped and resumable', () => {
  const f = frontend();
  f.ctx.setQQTVStorageScope('acct-a');
  f.ctx.fxSaveDramaWatch({ dramaId: 'hongguo:x-1', title: '剧A', episodeIndex: 0, episodeId: '11', positionSec: 15, durationSec: 100 });
  assert.equal(f.ctx.fxDramaWatchList().length, 1);
  assert.match(f.ctx.fxDramaWatchLabel(f.ctx.fxDramaWatchRecord('hongguo:x-1')), /看到 第 1 集 · 已看 15%/);
  f.ctx.setQQTVStorageScope('acct-b');
  assert.equal(f.ctx.fxDramaWatchList().length, 0);
  f.ctx.setQQTVStorageScope('acct-a');
  f.ctx.fxRemoveDramaWatch('hongguo:x-1');
  assert.equal(f.ctx.fxDramaWatchList().length, 0);
  f.ctx.setQQTVStorageScope('');
});

test('short drama open library source switches, shows auto quality and attribution and renders all episodes', async () => {
  const f = frontend();
  f.ctx.setQQTVStorageScope('acct-test');
  f.ctx.location.hash = '#/drama';
  const st = f.ctx.fxDramaState();
  assert.equal(st.source, 'fedi');
  st.sources = [
    { id: 'fedi', name: '开放剧库', description: '公版 / CC 授权 · 完整公开剧集' },
    { id: 'hongguo', name: '红果短剧', description: '官方剧库' },
  ];
  st.categories = [{ id: 'featured', name: '精选' }];
  st.category = 'featured'; st.defaultCategory = 'featured';
  st.items = [{
    id: 'fedi:11111111-1111-4111-8111-111111111111', title: '公版经典', sourceName: '开放剧库', cover: '', license: '公共领域',
    credit: 'Fedi.Video on PeerTube', year: '1940', statusLabel: '完整正片', tags: ['喜剧'],
  }];
  st.total = 1; st.hasMore = false; st.loading = false;
  const browse = f.ctx.fxDramaBrowseHTML();
  assert.match(browse, /data-drama-source="fedi"/);
  assert.match(browse, /data-drama-source="hongguo"/);
  assert.match(browse, /class="fx-drama-source-chip active"[^>]*data-drama-source="fedi"/);
  assert.match(browse, /播放时自动优先最高画质/);

  st.detail = {
    drama: {
      id: 'fedi:11111111-1111-4111-8111-111111111111', sourceId: '11111111-1111-4111-8111-111111111111', sourceName: '开放剧库', title: '公版经典',
      description: '简介', license: '公共领域', credit: 'Fedi.Video on PeerTube', sourceUrl: 'https://fedi.video/videos/watch/11111111-1111-4111-8111-111111111111',
      year: '1940', statusLabel: '完整正片', episodes: 1,
    },
    episodes: [{ id: 'full', no: 1, title: '完整正片', playable: true, quality: '1080p', kind: 'hls' }],
    totalEpisodes: 1, playableEpisodes: 1,
  };
  const detail = f.ctx.fxDramaDetailHTML();
  assert.match(detail, /data-drama-play-ep="0"/);
  assert.match(detail, /画质 1080p/);
  assert.match(detail, /Fedi\.Video on PeerTube/);
  assert.match(detail, /授权：公共领域/);
  assert.match(detail, /查看原始条目与授权/);
  assert.match(detail, /已自动选择最高画质视频源/);
  assert.ok(!detail.includes('红果短剧 App'));

  const calls = [];
  f.ctx.fetch = async (url) => {
    calls.push(String(url));
    if (String(url).indexOf('/api/drama/categories') === 0) {
      return json({
        ok: true, source: 'hongguo',
        sources: [{ id: 'fedi', name: '开放剧库' }, { id: 'hongguo', name: '红果短剧' }],
        categories: [{ id: 'real-drama', name: '真人剧' }], defaultCategory: 'real-drama',
      });
    }
    return json({ ok: true, source: 'hongguo', page: 1, pageSize: 24, total: 0, hasMore: false, items: [] });
  };
  await f.ctx.fxDramaSetSource('hongguo');
  assert.equal(st.source, 'hongguo');
  assert.equal(st.category, 'real-drama');
  assert.ok(calls.some((u) => u.indexOf('/api/drama/categories?source=hongguo') === 0));
  assert.ok(calls.some((u) => u.indexOf('/api/drama/list?source=hongguo') === 0));
  f.ctx.setQQTVStorageScope('');
});

test('short drama session creation uses the drama play API and routes support detail hashes', async () => {
  const f = frontend(), calls = [];
  f.ctx.fetch = async (url, opts) => {
    calls.push({ url, body: opts.body ? JSON.parse(opts.body) : null });
    return json({ ok: true, playUrl: '/g/tok/start', probeUrl: '/g/tok/probe', kind: 'hls', episodeName: '第2集' });
  };
  const res = await f.ctx.createSessionFor({
    id: 'drama:hongguo:x-1', dramaId: 'hongguo:x-1',
    episodes: [{ name: '第1集', episodeId: '1001' }, { name: '第2集', episodeId: '1002' }],
  }, { index: 1 });
  assert.equal(res.playUrl, '/g/tok/start');
  assert.equal(res.episodeIndex, 1);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/api/drama/play');
  assert.deepEqual(calls[0].body, { dramaId: 'hongguo:x-1', episodeId: '1002' });
  assert.ok(!calls.some((c) => c.url === '/api/sessions'));

  let seen = null;
  f.ctx.showDrama = (id) => { seen = id; };
  f.ctx.location.hash = '#/drama/hongguo%3Asafe-drama-101';
  f.ctx.route();
  assert.equal(seen, 'hongguo:safe-drama-101');
  f.ctx.location.hash = '#/drama';
  f.ctx.route();
  assert.equal(seen, '');
  const head = f.ctx.headerHTML('drama');
  assert.match(head, /href="\/#\/drama" class="nav-link active" aria-current="page"/);
  assert.match(head, /短剧/);
  assert.match(sources['features.js'], /window\.showDrama = fxDramaShow/);
  assert.match(sources['features.js'], /\/api\/drama\/detail/);
  assert.match(sources['app.js'], /\/api\/drama\/play/);
  assert.match(sources['styles.css'], /\.fx-drama-grid \{[^}]*grid-template-columns/);
  assert.match(sources['styles.css'], /\.fx-drama-grid \{ grid-template-columns: repeat\(auto-fill, minmax\(102px, 1fr\)\)/);
  assert.match(sources['app.js'], /h === 'drama'/);
});

function playerFrontend({ native = '', supported = true, library = true } = {}) {
  const f = frontend(), listeners = new Map(), instances = [], sends = [];
  let markup = '', ids = [], playerEl;
  const playerRoot = f.elements.get('player-root');
  Object.defineProperty(playerRoot, 'innerHTML', {
    get() { return markup; },
    set(value) {
      markup = value;
      for (const id of ids) f.elements.delete(id);
      ids = [...value.matchAll(/\bid="([^"]+)"/g)].map((match) => match[1]);
      for (const id of ids) {
        const tag = value.match(new RegExp('<([a-z]+)[^>]*\\bid="' + id + '"[^>]*>'));
        const el = { ...element(), tagName: tag ? tag[1].toUpperCase() : 'DIV', hidden: !!tag && /\shidden(?:\s|>)/.test(tag[0]), disabled: !!tag && /\sdisabled(?:\s|>)/.test(tag[0]) };
        el.closest = (selector) => selector.split(',').some((part) => part.trim() === el.tagName.toLowerCase()) ? el : null;
        f.elements.set(id, el);
      }
      playerEl = { ...element(), firstChild: null,
        _listeners: new Map(),
        getBoundingClientRect() { return { left: 0, top: 0, width: 400, height: 700, right: 400, bottom: 700 }; },
        addEventListener(name, fn, opts = {}) {
          if (!this._listeners.has(name)) this._listeners.set(name, []);
          this._listeners.get(name).push({ fn, opts });
        },
        insertBefore(v) { v.parentNode = this; }, removeChild(v) { v.parentNode = null; },
        requestFullscreen() { f.ctx.document.fullscreenElement = this; return Promise.resolve(); },
        appendChild(el) { f.elements.set(el.id, el); el.parentNode = this; } };
      playerRoot.firstElementChild = value ? playerEl : null;
    },
  });
  playerRoot.querySelector = (selector) => selector === '.player' ? playerEl : null;
  const video = {
    ...element(), src: '', parentNode: null, paused: true, ended: false, seeking: false,
    duration: 100, currentTime: 0, readyState: 0, buffered: { length: 0 },
    volume: 1, muted: false, controls: true, seekable: { length: 0 },
    playbackRate: 1, loads: 0, plays: 0, pauses: 0, typeChecks: [], playImpl: null,
    canPlayType(type) { this.typeChecks.push(type); return native; },
    pause() { this.pauses++; this.paused = true; },
    load() { this.loads++; },
    play() { this.plays++; if (this.playImpl) return this.playImpl(); this.paused = false; return Promise.resolve(); },
    removeAttribute(name) { if (name === 'src') this.src = ''; },
    addEventListener(name, fn, opts = {}) {
      if (!listeners.has(name)) listeners.set(name, []);
      listeners.get(name).push({ fn, opts });
    },
    emit(name) {
      for (const listener of [...(listeners.get(name) || [])]) {
        if (listener.opts.signal && listener.opts.signal.aborted) continue;
        listener.fn({ type: name });
        if (listener.opts.once) listeners.get(name).splice(listeners.get(name).indexOf(listener), 1);
      }
    },
  };
  class FakeHls {
    static Events = { MEDIA_ATTACHED: 'attached', MANIFEST_PARSED: 'manifest', LEVEL_SWITCHED: 'level', ERROR: 'error' };
    static supportChecks = 0;
    static isSupported() { this.supportChecks++; return supported; }
    constructor(config = {}) { this.config = config; this.handlers = new Map(); this.urls = []; this.levels = []; this.currentLevel = -1; this.destroyed = 0; instances.push(this); }
    on(name, fn) { if (!this.handlers.has(name)) this.handlers.set(name, []); this.handlers.get(name).push(fn); }
    emit(name, data) { for (const fn of this.handlers.get(name) || []) fn(name, data); }
    attachMedia(v) { this.video = v; }
    loadSource(url) { this.urls.push(url); }
    destroy() { this.destroyed++; this.emit(FakeHls.Events.MEDIA_ATTACHED); }
  }
  if (library) f.ctx.Hls = FakeHls;
  f.ctx.getSharedVideo = () => video;
  f.ctx.refreshSkipPlaybackCfg = async () => {};
  f.ctx.fxEnsurePlaybackCfg = async () => ({});
  const readPrefs = f.ctx.getPrefs;
  f.ctx.getPrefs = () => Object.assign(readPrefs(), { autoFs: false, autoNext: false, skipIntro: false, skipOutro: false });
  f.ctx.sendJSON = (...args) => sends.push(args);
  f.ctx.route = () => {};
  playerRoot.contains = (el) => el === playerRoot || el === playerEl || el === video || [...f.elements.values()].includes(el) && el !== f.app;
  f.ctx.document.exitFullscreen = () => { f.ctx.document.fullscreenElement = null; return Promise.resolve(); };
  const open = (kind = 'hls', url = '/g/live/channel/index.m3u8', extra = {}) => f.ctx.openPlayer({
    titleName: '频道', source: { id: url, label: '直播', kind, episodes: [], url: 'https://upstream.test/direct.m3u8' },
    playUrl: url, ...extra,
  });
  return { ...f, video, instances, FakeHls, sends, open, mediaListeners: listeners,
    get(id) { return f.elements.get(id); },
    touch(name, event = {}) {
      const target = playerEl;
      for (const entry of [...((target && target._listeners && target._listeners.get(name)) || [])]) {
        if (entry.opts.signal && entry.opts.signal.aborted) continue;
        entry.fn(event);
      }
    },
    click(event = {}) {
      const target = playerEl;
      for (const entry of [...((target && target._listeners && target._listeners.get('click')) || [])]) {
        if (entry.opts.signal && entry.opts.signal.aborted) continue;
        entry.fn({ target: video, preventDefault() {}, stopPropagation() {}, ...event });
      }
    },
    key(key, extra = {}) {
      const event = { key, target: playerEl, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, ...extra };
      // Keep the original event object so assertions observe preventDefault().
      for (const entry of f.ctx.document.listeners.get('keydown') || []) {
        if (!entry.opts.signal || !entry.opts.signal.aborted) entry.fn(event);
      }
      return event;
    },
    sleep(minutes) { const select = f.elements.get('p-sleep'); select.value = String(minutes); select.onchange(); },
  };
}

test('HLS vendor: pinned official browser build, license and load order', () => {
  const file = path.join(root, 'web/vendor/hls-1.6.13.min.js');
  const Hls = require(file);
  assert.equal(Hls.version, '1.6.13');
  assert.equal(typeof Hls.isSupported, 'function');
  assert.equal(typeof Hls.prototype.attachMedia, 'function');
  assert.equal(typeof Hls.prototype.destroy, 'function');
  const license = fs.readFileSync(path.join(root, 'web/vendor/hls-1.6.13.LICENSE.txt'), 'utf8');
  assert.match(license, /Apache License[\s\S]*Version 2\.0/);
  assert.ok(license.includes('https://github.com/video-dev/hls.js/tree/v1.6.13'));
  assert.ok(license.includes('https://registry.npmjs.org/hls.js/-/hls.js-1.6.13.tgz'));
  assert.ok(license.includes(require('node:crypto').createHash('sha256').update(fs.readFileSync(file)).digest('hex')));
  const vendor = '/vendor/hls-1.6.13.min.js?v=83';
  assert.ok(sources['index.html'].indexOf('src="' + vendor + '"') < sources['index.html'].indexOf('src="/app.js?v=83"'));
  assert.ok(!sources['index.html'].includes('https://'));
});

test('HLS auto prefers MSE when available and falls back to native with gateway resume/tap playback', async () => {
  const preferred = playerFrontend({ native: 'maybe', supported: true });
  preferred.open();
  assert.equal(preferred.instances.length, 1); assert.equal(preferred.state.P.engine, 'hls.js');
  assert.equal(preferred.video.src, ''); preferred.ctx.closePlayer();

  const f = playerFrontend({ native: 'maybe', supported: false });
  f.video.playImpl = () => Promise.reject(new DOMException('Gesture needed', 'NotAllowedError'));
  f.open('hls', '/g/live/native/index.m3u8', { startSec: 12 });
  assert.equal(f.video.src, '/g/live/native/index.m3u8'); assert.equal(f.video.loads, 1);
  assert.equal(f.instances.length, 0); assert.equal(f.FakeHls.supportChecks, 1);
  f.video.emit('loadedmetadata'); await flush();
  assert.equal(f.video.currentTime, 12); assert.equal(f.get('p-tap').hidden, false);
  f.video.playImpl = null;
  f.get('p-tap-btn').onclick({ stopPropagation() {} }); await flush();
  assert.equal(f.get('p-tap').hidden, true); assert.equal(f.video.plays, 2);
  f.ctx.closePlayer(); assert.equal(f.state.P.open, false); assert.equal(f.video.src, '');
  assert.equal(f.time.pending, 0);
});

test('HLS MSE attaches before loading the unchanged gateway URL and supports tap resume', async () => {
  const f = playerFrontend();
  f.video.playImpl = () => Promise.reject(new DOMException('Gesture needed', 'NotAllowedError'));
  f.open(); const hls = f.instances[0];
  assert.equal(f.state.P.hls, hls); assert.equal(hls.video, f.video);
  assert.equal(f.video.src, ''); assert.equal(f.video.loads, 0); assert.equal(f.video.plays, 0);
  assert.deepEqual(hls.urls, []);
  hls.emit(f.FakeHls.Events.MEDIA_ATTACHED);
  assert.deepEqual(hls.urls, ['/g/live/channel/index.m3u8']);
  hls.emit(f.FakeHls.Events.MANIFEST_PARSED); await flush();
  assert.equal(f.video.plays, 1); assert.equal(f.get('p-tap').hidden, false);
  f.video.playImpl = null; f.get('p-tap').onclick({ stopPropagation() {} }); await flush();
  assert.equal(f.video.plays, 2); assert.equal(f.get('p-tap').hidden, true);
  f.video.emit('playing'); assert.notEqual(f.state.P.qoe.firstFrameMs, null);
  f.ctx.closePlayer(); assert.equal(hls.destroyed, 1); assert.equal(f.state.P.hls, null);
  assert.equal(f.time.pending, 0);
});

test('HLS unavailable is visible and never assigns an unsupported direct stream or retries', async () => {
  for (const options of [{ supported: false }, { library: false }]) {
    const f = playerFrontend(options); f.open();
    assert.match(f.get('p-hud').textContent, /不支持 HLS/);
    assert.match(f.notices[0], /不支持 HLS/);
    assert.equal(f.instances.length, 0); assert.equal(f.video.src, '');
    assert.equal(f.video.plays, 0); assert.equal(f.get('p-tap').hidden, true);
    f.video.emit('loadedmetadata'); f.time.advance(60000); await flush();
    assert.equal(f.video.plays, 0); assert.match(f.get('p-hud').textContent, /不支持 HLS/);
    f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
  }
});

test('HLS fatal errors destroy once, stay visible and do not enter VOD retry/switch loops', async () => {
  for (const type of ['networkError', 'mediaError']) {
    const f = playerFrontend(); let retries = 0, switches = 0;
    f.ctx.createSessionFor = async () => { retries++; return { playUrl: '/g/retry' }; };
    f.ctx.autoSwitch = async () => { switches++; };
    f.open(); const hls = f.instances[0]; hls.emit(f.FakeHls.Events.MEDIA_ATTACHED);
    hls.emit(f.FakeHls.Events.MANIFEST_PARSED); await flush();
    hls.emit(f.FakeHls.Events.ERROR, { type, details: 'manifestLoadError', fatal: true });
    assert.equal(hls.destroyed, 1); assert.equal(f.state.P.hls, null);
    assert.match(f.get('p-hud').textContent, /manifestLoadError/);
    assert.equal(f.video.paused, true); assert.equal(f.get('p-tap').hidden, true);
    hls.emit(f.FakeHls.Events.ERROR, { fatal: true }); hls.emit(f.FakeHls.Events.MANIFEST_PARSED);
    f.video.emit('error'); f.video.emit('loadedmetadata');
    f.get('p-tap-btn').onclick({ stopPropagation() {} });
    f.time.advance(60000); await flush();
    assert.equal(f.video.plays, 1); assert.equal(hls.destroyed, 1); assert.equal(f.notices.length, 1);
    assert.equal(retries, 0); assert.equal(switches, 0); assert.equal(f.instances.length, 1);
    assert.deepEqual(hls.urls, ['/g/live/channel/index.m3u8']);
    assert.match(f.get('p-hud').textContent, /manifestLoadError/);
    f.ctx.closePlayer(); assert.equal(hls.destroyed, 1); assert.equal(f.time.pending, 0);
  }
});

test('HLS native media errors and initialization failures remain visible without retry', () => {
  const native = playerFrontend({ native: 'probably', supported: false }); native.open(); native.video.emit('error');
  assert.match(native.get('p-hud').textContent, /HLS 播放出错/);
  assert.equal(native.video.loads, 1); native.ctx.closePlayer();
  const f = playerFrontend();
  f.FakeHls.prototype.attachMedia = () => { throw new Error('MSE failure'); };
  f.open(); assert.match(f.get('p-hud').textContent, /HLS 初始化失败/);
  assert.equal(f.instances[0].destroyed, 1); assert.equal(f.state.P.hls, null);
  f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
});

test('HLS nonfatal reports once without destroying or creating another player', () => {
  const f = playerFrontend(); f.open(); const hls = f.instances[0];
  const error = { fatal: false, details: 'fragLoadError' };
  hls.emit(f.FakeHls.Events.ERROR, error); hls.emit(f.FakeHls.Events.ERROR, error);
  assert.equal(f.notices.length, 1); assert.match(f.notices[0], /fragLoadError/);
  assert.equal(hls.destroyed, 0); assert.equal(f.state.P.hls, hls);
  f.ctx.closePlayer(); assert.equal(hls.destroyed, 1);
});

test('HLS close/switch abort old callbacks and pending play promises on the reused video', async () => {
  for (const settle of ['resolve', 'reject']) {
    const f = playerFrontend(), play = deferred(); f.video.playImpl = () => play.promise;
    f.open(); const old = f.instances[0], oldTap = f.get('p-tap'), oldSignal = f.state.P._abort.signal;
    old.emit(f.FakeHls.Events.MEDIA_ATTACHED); old.emit(f.FakeHls.Events.MANIFEST_PARSED);
    f.ctx.closePlayer(); assert.equal(old.destroyed, 1); assert.equal(oldSignal.aborted, true);
    f.video.playImpl = null; f.open('hls', '/g/live/new/index.m3u8');
    const current = f.instances[1], tap = f.get('p-tap'), hud = f.get('p-hud');
    oldTap.hidden = false; tap.hidden = false;
    old.emit(f.FakeHls.Events.MEDIA_ATTACHED); old.emit(f.FakeHls.Events.MANIFEST_PARSED);
    old.emit(f.FakeHls.Events.ERROR, { fatal: true, details: 'stale' });
    if (settle === 'resolve') play.resolve(); else play.reject(new Error('Old autoplay rejection'));
    await flush();
    assert.equal(oldTap.hidden, false); assert.equal(tap.hidden, false); assert.ok(!hud.textContent.includes('stale'));
    assert.equal(f.video.plays, 1); assert.equal(f.state.P.hls, current); assert.equal(current.destroyed, 0);
    assert.deepEqual(old.urls, ['/g/live/channel/index.m3u8']); assert.deepEqual(current.urls, []);
    current.emit(f.FakeHls.Events.MEDIA_ATTACHED); assert.deepEqual(current.urls, ['/g/live/new/index.m3u8']);
    f.open('mp4', '/g/movie.mp4'); assert.equal(current.destroyed, 1);
    assert.equal(f.state.P.hls, null); assert.equal(f.video.src, '/g/movie.mp4');
    current.emit(f.FakeHls.Events.MEDIA_ATTACHED); current.emit(f.FakeHls.Events.ERROR, { fatal: true });
    assert.equal(f.video.src, '/g/movie.mp4'); assert.equal(f.state.P.mediaError, '');
    f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
  }
});

test('MP4/local preserve direct media loading and existing one-shot retry after HLS switch', async () => {
  for (const kind of ['mp4', 'local']) {
    const f = playerFrontend(); f.open(); const old = f.instances[0];
    f.open(kind, '/g/movie.mp4', { startSec: 9 });
    assert.equal(old.destroyed, 1); assert.equal(f.video.src, '/g/movie.mp4');
    assert.equal(f.state.P.hls, null); assert.equal(f.instances.length, 1);
    f.video.emit('loadedmetadata'); await flush(); assert.equal(f.video.currentTime, 9);
    f.ctx.createSessionFor = async () => ({ playUrl: '/g/movie-retry.mp4' });
    f.video.emit('error'); await flush();
    assert.equal(f.video.src, '/g/movie-retry.mp4'); assert.equal(f.state.P.qoe.retried, true);
    f.video.emit('loadedmetadata'); await flush(); assert.equal(f.video.plays, 2);
    f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
  }
});

test('a pending MP4 retry cannot overwrite a newer HLS player on the shared video', async () => {
  const f = playerFrontend(), retry = deferred();
  f.open('mp4', '/g/movie.mp4'); f.ctx.createSessionFor = () => retry.promise;
  f.video.emit('error'); f.open(); const hls = f.instances[0];
  retry.resolve({ playUrl: '/g/stale-retry.mp4' }); await flush();
  assert.equal(f.state.P.hls, hls); assert.equal(f.video.src, '');
  hls.emit(f.FakeHls.Events.MEDIA_ATTACHED); assert.deepEqual(hls.urls, ['/g/live/channel/index.m3u8']);
  f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
});

test('player keyboard toggles playback, clamps finite seeks/volume, mutes and uses existing fullscreen', async () => {
  const f = playerFrontend(); f.open('mp4', '/g/movie.mp4');
  assert.equal(f.key(' ').defaultPrevented, true); assert.equal(f.video.paused, false);
  f.key('k', { repeat: true }); assert.equal(f.video.paused, false);
  f.key('K'); assert.equal(f.video.paused, true);
  f.video.currentTime = 98; f.key('ArrowRight'); assert.equal(f.video.currentTime, 100);
  f.video.currentTime = 2; f.key('ArrowLeft'); assert.equal(f.video.currentTime, 0);
  f.video.currentTime = 20; f.key('ArrowRight'); assert.equal(f.video.currentTime, 25);
  f.video.volume = 0.95; f.key('ArrowUp'); assert.equal(f.video.volume, 1);
  f.video.volume = 0.05; f.key('ArrowDown'); assert.equal(f.video.volume, 0);
  f.key('ArrowUp'); assert.equal(f.video.volume, 0.1);
  f.key('m'); assert.equal(f.video.muted, true);
  f.key('m', { repeat: true }); assert.equal(f.video.muted, true);
  f.key('f'); assert.ok(f.ctx.document.fullscreenElement);
  assert.equal(f.key('Escape').defaultPrevented, false); assert.equal(f.state.P.open, true);
  f.key('f'); assert.equal(f.ctx.document.fullscreenElement, null);
  f.video.webkitDisplayingFullscreen = true; f.key('Escape'); assert.equal(f.state.P.open, true);
  f.video.webkitDisplayingFullscreen = false;
  f.key('Escape'); assert.equal(f.state.P.open, false); assert.equal(f.time.pending, 0);
  await flush();
});

test('player keyboard ignores controls, forms, editable ancestors, modals, outside focus and modifiers', () => {
  const f = playerFrontend(); f.open('mp4', '/g/movie.mp4');
  const ignored = ['input', 'textarea', 'select', 'button', 'form'];
  for (const tag of ignored) {
    const target = { closest: (selector) => selector.split(',').some((s) => s.trim() === tag) ? target : null };
    assert.equal(f.key(' ', { target }).defaultPrevented, false, tag);
  }
  const editable = { isContentEditable: true };
  f.key(' ', { target: editable }); assert.equal(f.video.plays, 0);
  f.ctx.document.activeElement = editable;
  assert.equal(f.key('k').defaultPrevented, false); f.ctx.document.activeElement = null;
  f.ctx.document.querySelector = () => ({ className: 'fx-overlay' });
  assert.equal(f.key('k').defaultPrevented, false); f.ctx.document.querySelector = () => null;
  for (const extra of [{ ctrlKey: true }, { metaKey: true }, { shiftKey: true }, { altKey: true }, { isComposing: true }, { defaultPrevented: true }, { target: element() }]) {
    f.key(' ', extra); assert.equal(f.video.plays, 0);
  }
  assert.equal(f.get('p-sleep').tagName, 'SELECT');
  assert.equal(f.key(' ', { target: f.get('p-sleep') }).defaultPrevented, false);
  // Custom bottom controls replace native controls; video focus still accepts shortcuts.
  assert.equal(f.video.controls, false);
  f.ctx.document.activeElement = f.video;
  const seekEvt = f.key('ArrowRight');
  assert.equal(seekEvt.defaultPrevented, true);
  assert.equal(f.video.currentTime, 5);
  f.ctx.document.activeElement = null;
  f.key('k', { target: f.video }); assert.equal(f.video.plays, 1);
  f.ctx.closePlayer();
});

test('player keyboard seeks only into finite or live seekable ranges and survives no-range media', () => {
  const f = playerFrontend(); f.open();
  f.video.duration = Infinity; f.video.currentTime = 99;
  f.video.seekable = { length: 2, start: (i) => [100, 120][i], end: (i) => [110, 150][i] };
  f.key('ArrowLeft'); assert.equal(f.video.currentTime, 100);
  f.video.currentTime = 148; f.key('ArrowRight'); assert.equal(f.video.currentTime, 150);
  f.video.currentTime = 108; f.key('ArrowRight'); assert.equal(f.video.currentTime, 110);
  f.video.currentTime = 122; f.key('ArrowLeft'); assert.equal(f.video.currentTime, 120);
  f.video.seekable = { length: 0 }; f.video.currentTime = 20; f.key('ArrowRight'); assert.equal(f.video.currentTime, 20);
  f.video.duration = NaN; f.key('ArrowLeft'); assert.equal(f.video.currentTime, 20);
  f.video.seekable = { length: 1, start() { throw new Error('Not ready'); } };
  assert.doesNotThrow(() => f.key('ArrowRight'));
  f.ctx.closePlayer();
});

test('player shortcut help is visible on demand and aborted listeners cannot control a new generation', () => {
  const f = playerFrontend(); f.open('mp4', '/g/movie.mp4');
  assert.match(f.elements.get('player-root').innerHTML, /Alt \+ ← \/ →/);
  assert.equal(f.get('p-help-panel').hidden, true);
  f.get('p-help').onclick(); assert.equal(f.get('p-help-panel').hidden, false);
  f.get('p-help-close').onclick(); assert.equal(f.get('p-help-panel').hidden, true);
  const old = f.ctx.document.listeners.get('keydown').at(-1), signal = f.state.P._abort.signal;
  f.ctx.closePlayer(); assert.equal(signal.aborted, true);
  assert.equal(f.key(' ').defaultPrevented, false); assert.equal(f.video.plays, 0);
  f.open('mp4', '/g/new.mp4');
  old.fn({ key: ' ', target: f.ctx.document.body, preventDefault() { throw new Error('Stale shortcut'); } });
  f.key(' ', { target: f.ctx.document.body }); assert.equal(f.video.plays, 1);
  f.key('Escape'); assert.equal(f.state.P.open, false); assert.equal(f.time.pending, 0);
});

test('Alt episode navigation is bounded, ignores repeats, and real episode switches retain sleep deadlines', async () => {
  const f = playerFrontend(), source = { id: 'series', label: 'Series', kind: 'mp4', episodes: [{ name: '1' }, { name: '2' }, { name: '3' }] };
  f.open('mp4', '/g/1.mp4', { source, episodeIndex: 0 }); f.sleep(30);
  const deadline = f.state.P.sleepDeadline, requests = [];
  f.ctx.createSessionFor = async (_src, sel) => { requests.push(sel.index); return { playUrl: '/g/' + sel.index + '.mp4', episodeIndex: sel.index }; };
  assert.equal(f.key('ArrowLeft', { altKey: true }).defaultPrevented, false);
  f.key('ArrowRight', { altKey: true, repeat: true }); assert.deepEqual(requests, []);
  f.time.advance(5000); f.key('ArrowRight', { altKey: true }); await flush();
  assert.deepEqual(requests, [1]); assert.equal(f.state.P.episodeIndex, 1);
  assert.equal(f.state.P.sleepDeadline, deadline); assert.equal(f.get('p-sleep').value, '30');
  f.key('ArrowRight', { altKey: true }); await flush(); assert.equal(f.state.P.episodeIndex, 2);
  f.key('ArrowRight', { altKey: true }); await flush(); assert.deepEqual(requests, [1, 2]);
  f.key('ArrowLeft', { altKey: true }); await flush(); assert.equal(f.state.P.episodeIndex, 1);
  f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
});

test('pending episode requests cannot reopen after close, replacement or a newer episode request', async () => {
  const f = playerFrontend(), source = { id: 'series', label: 'Series', kind: 'mp4', episodes: [{ name: '1' }, { name: '2' }, { name: '3' }] };
  f.open('mp4', '/g/1.mp4', { source, episodeIndex: 0 });
  const first = deferred(), second = deferred(); let requests = 0;
  f.ctx.createSessionFor = () => ++requests === 1 ? first.promise : second.promise;
  const one = f.ctx.playEpisodeAt(1), two = f.ctx.playEpisodeAt(2);
  second.resolve({ playUrl: '/g/3.mp4', episodeIndex: 2 }); await two;
  first.resolve({ playUrl: '/g/stale.mp4', episodeIndex: 1 }); await one;
  assert.equal(f.video.src, '/g/3.mp4');
  const pending = deferred(); f.ctx.createSessionFor = () => pending.promise;
  const three = f.ctx.playEpisodeAt(1); f.ctx.closePlayer();
  pending.resolve({ playUrl: '/g/stale.mp4' }); await three; assert.equal(f.state.P.open, false);
  f.open('mp4', '/g/new.mp4', { source, episodeIndex: 0 });
  assert.equal(f.video.src, '/g/new.mp4'); f.ctx.closePlayer();
});

test('sleep timer options expire by wall-clock deadline and stop playback without NAS requests', () => {
  for (const minutes of [15, 30, 60, 90]) {
    const f = playerFrontend(); f.open('mp4', '/g/movie.mp4');
    const markup = f.elements.get('player-root').innerHTML;
    for (const value of [0, 15, 30, 60, 90]) assert.ok(markup.includes('value="' + value + '"'));
    f.sleep(minutes); assert.equal(f.state.P.sleepDeadline, minutes * 60000);
    f.time.advance(minutes * 60000 - 1); assert.equal(f.state.P.open, true);
    f.time.advance(1); assert.equal(f.state.P.open, false); assert.equal(f.video.paused, true);
    assert.equal(f.state.P.sleepDeadline, 0); assert.equal(f.time.pending, 0);
    assert.match(f.notices.at(-1), /睡眠定时/);
    assert.ok(f.sends.every(([url]) => url === '/api/history' || url === '/api/telemetry'));
  }
});

test('sleep timer cancels on Off/manual close and ignores stale selection and expiry callbacks', () => {
  const f = playerFrontend(); f.open('mp4', '/g/movie.mp4'); f.sleep(15); f.sleep(0);
  assert.equal(f.state.P.sleepDeadline, 0); f.time.advance(900000); assert.equal(f.state.P.open, true);
  f.sleep(90); f.sleep(12); assert.equal(f.get('p-sleep').value, '0');
  f.sleep(15); const oldSelect = f.get('p-sleep'), oldCheck = f.ctx.document.listeners.get('visibilitychange').at(-1);
  f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
  f.open('mp4', '/g/new.mp4'); oldSelect.value = '30'; oldSelect.onchange(); oldCheck.fn();
  assert.equal(f.state.P.sleepDeadline, 0); f.time.advance(900001); assert.equal(f.state.P.open, true);
  f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
});

test('sleep deadline survives only explicit keepSleepTimer and background suspension never extends it', () => {
  const f = playerFrontend(); f.open(); f.sleep(15); const deadline = f.state.P.sleepDeadline;
  f.time.advance(60000); f.open('hls', '/g/live/failover/index.m3u8', { live: true, keepSleepTimer: true });
  assert.equal(f.state.P.sleepDeadline, deadline); assert.equal(f.get('p-sleep').value, '15');
  f.time.jump(900000); f.ctx.document.dispatch('visibilitychange');
  assert.equal(f.state.P.open, false); assert.equal(f.time.pending, 0);
  f.open(); f.sleep(30); f.open('mp4', '/g/new.mp4'); assert.equal(f.state.P.sleepDeadline, 0);
  f.sleep(15); f.ctx.closePlayer(); f.open('mp4', '/g/new.mp4', { keepSleepTimer: true });
  assert.equal(f.state.P.sleepDeadline, 0); f.ctx.closePlayer();
});

test('HLS quality is derived from levels, clamps indices, reports switches and preserves Auto', async () => {
  const f = playerFrontend(); f.open(); const hls = f.instances[0], quality = f.get('p-quality');
  assert.equal(quality.disabled, true);
  hls.emit(f.FakeHls.Events.MANIFEST_PARSED); assert.equal(quality.disabled, true);
  hls.levels = [{ height: 720, bitrate: 2000000 }, { height: 1080, bitrate: 4500000 }, { name: '<unsafe>' }];
  hls.emit(f.FakeHls.Events.MANIFEST_PARSED); await flush();
  assert.equal(quality.disabled, false); assert.equal(quality.value, 'pref:max'); assert.equal(hls.currentLevel, -1); assert.equal(hls.nextAutoLevel, 1);
  assert.match(quality.innerHTML, /720p · 2.0 Mbps/); assert.match(quality.innerHTML, /1080p/);
  assert.ok(quality.innerHTML.includes('&lt;unsafe&gt;')); assert.ok(!quality.innerHTML.includes('<unsafe>'));
  quality.value = '99'; quality.onchange(); assert.equal(hls.currentLevel, 2); assert.equal(quality.value, '2');
  quality.value = '1'; quality.onchange(); hls.emit(f.FakeHls.Events.LEVEL_SWITCHED, { level: 1 });
  assert.equal(quality.value, '1'); assert.match(quality.title, /1080p/);
  quality.value = '-99'; quality.onchange(); assert.equal(hls.currentLevel, -1);
  hls.emit(f.FakeHls.Events.LEVEL_SWITCHED, { level: 0 }); assert.equal(quality.value, '-1'); assert.match(quality.title, /720p/);
  quality.value = 'invalid'; quality.onchange(); assert.equal(hls.currentLevel, -1);
  quality.value = '2'; quality.onchange(); hls.levels = [{ height: 480 }];
  hls.emit(f.FakeHls.Events.MANIFEST_PARSED); assert.equal(hls.currentLevel, -1);
  f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
});

test('quality preference persists across episodes/sources with bounded HLS ABR and manual override', () => {
  const f = playerFrontend(); f.ctx.setPref('qualityPreference', '1080');
  f.open(); const hls = f.instances[0];
  hls.levels = [{ height: 720, bitrate: 2000000 }, { height: 1080, bitrate: 5000000 }, { height: 2160, bitrate: 16000000 }];
  hls.bandwidthEstimate = 7000000; hls.emit(f.FakeHls.Events.MANIFEST_PARSED);
  assert.equal(hls.currentLevel, -1); assert.equal(hls.autoLevelCapping, 1); assert.equal(hls.nextAutoLevel, 1);
  assert.equal(hls.startLevel, 0); assert.equal(hls.config.startFragPrefetch, true);
  assert.equal(hls.config.maxBufferLength, 60); assert.equal(hls.config.maxMaxBufferLength, 120);
  assert.equal(f.get('p-quality').value, 'pref:1080');
  f.get('p-quality').value = '0'; f.get('p-quality').onchange();
  assert.equal(hls.currentLevel, 0); assert.equal(f.ctx.qualityPreference(), '720');
  f.open('hls', '/g/next/index.m3u8'); const next = f.instances[1]; next.levels = hls.levels;
  next.emit(f.FakeHls.Events.MANIFEST_PARSED);
  assert.equal(next.currentLevel, -1); assert.equal(next.autoLevelCapping, 0); assert.equal(f.get('p-quality').value, 'pref:720');
  f.get('p-quality').value = 'pref:max'; f.get('p-quality').onchange();
  assert.equal(next.autoLevelCapping, -1); assert.equal(f.ctx.qualityPreference(), 'max');
  next.bandwidthEstimate = 4000000; next.emit(f.FakeHls.Events.MANIFEST_PARSED);
  assert.equal(next.nextAutoLevel, 0); assert.equal(next.currentLevel, -1);
  f.get('p-quality').value = '-1'; f.get('p-quality').onchange(); assert.equal(f.ctx.qualityPreference(), 'auto');
  f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
});

test('comparison pins the same episode and sends persisted strategy without inventing candidate metadata', async () => {
  const f = frontend(), calls = [];
  f.ctx.setPref('sourceStrategy', 'quality'); f.ctx.setPref('qualityPreference', '1080');
  f.ctx.probeFetch = async () => ({ ok: true, kbps: 12000, bytes: 320000 });
  f.ctx.api = async (url, opts) => { calls.push({ url, body: opts.body });
    if (url === '/api/sessions') return { sessions: [{ sourceId: 'one', playUrl: '/g/one/start', probeUrl: '/g/one/probe' }] };
    return { ranking: [], bestSourceId: 'one' };
  };
  await f.ctx.compareSources('title', { sources: [{ id: 'one', enabled: true, episodes: [{ name: '第01集' }, { name: '第02集' }] },
    { id: 'two', enabled: true, episodes: [{ name: 'EP01' }] }] });
  assert.equal(calls[0].body.items.length, 2);
  for (const item of calls[0].body.items) { assert.equal(item.episodeName, '第02集'); assert.equal(item.strictEpisode, true); assert.equal(item.episodeIndex, undefined); }
  assert.equal(calls[1].body.strategy, 'quality'); assert.equal(calls[1].body.qualityPreference, '1080');
});

test('comparison skips strict episode matching for sources without episode lists', async () => {
  const f = frontend(), calls = [];
  f.ctx.probeFetch = async () => ({ ok: true, kbps: 12000, bytes: 320000 });
  f.ctx.api = async (url, opts) => {
    calls.push({ url, body: opts && opts.body });
    if (url === '/api/sessions') return { sessions: [
      { sourceId: 'movie', playUrl: '/g/movie/start', probeUrl: '/g/movie/probe' },
      { sourceId: 'series', playUrl: '/g/series/start', probeUrl: '/g/series/probe' },
    ] };
    return { ranking: [], bestSourceId: 'movie' };
  };
  await f.ctx.compareSources('title', { sources: [
    { id: 'movie', enabled: true, url: 'https://example.com/movie.mp4' },
    { id: 'series', enabled: true, episodes: [{ name: '第01集' }, { name: '第02集' }] },
  ] });
  const items = calls[0].body.items;
  const movie = items.find((it) => it.sourceId === 'movie');
  const series = items.find((it) => it.sourceId === 'series');
  assert.equal(movie.episodeName, undefined); assert.equal(movie.strictEpisode, undefined);
  assert.equal(series.episodeName, '第02集'); assert.equal(series.strictEpisode, true);
});

test('comparison retries per-source sessions when strict same-episode matching yields none', async () => {
  const f = frontend(), sessionCalls = [];
  f.ctx.probeFetch = async () => ({ ok: true, kbps: 8000, bytes: 320000 });
  f.ctx.api = async (url, opts) => {
    if (url === '/api/sessions') {
      const items = opts.body.items;
      sessionCalls.push(items);
      if (items.length > 1) return { sessions: items.map((it) => ({ sourceId: it.sourceId, error: '未找到同一集：第02集' })) };
      const it = items[0];
      if (it.sourceId === 'one') return { sessions: [{ sourceId: 'one', playUrl: '/g/one/start', probeUrl: '/g/one/probe', episodeIndex: 1, episodeName: '第02集' }] };
      return { sessions: [{ sourceId: 'two', playUrl: '/g/two/start', probeUrl: '/g/two/probe', episodeIndex: 0, episodeName: '第01集' }] };
    }
    if (url === '/api/probe/compare') return { ranking: [{ sourceId: 'one', score: 90 }, { sourceId: 'two', score: 60 }], bestSourceId: 'one', summary: 'ok' };
    return {};
  };
  const res = await f.ctx.compareSources('title', { sources: [
    { id: 'one', enabled: true, episodes: [{ name: '第01集' }, { name: '第02集' }] },
    { id: 'two', enabled: true, episodes: [{ name: '第01集' }] },
  ] });
  assert.equal(res.sessions.one.playUrl, '/g/one/start');
  assert.equal(res.sessions.two.playUrl, '/g/two/start');
  assert.equal(res.bestSourceId, 'one');
  assert.equal(sessionCalls.length, 3);
  const fbOne = sessionCalls.find((items) => items.length === 1 && items[0].sourceId === 'one')[0];
  const fbTwo = sessionCalls.find((items) => items.length === 1 && items[0].sourceId === 'two')[0];
  assert.equal(fbOne.episodeName, '第02集'); assert.equal(fbOne.strictEpisode, true);
  assert.equal(fbTwo.episodeName, undefined); assert.equal(fbTwo.strictEpisode, undefined); assert.equal(fbTwo.episodeIndex, 0);
});

test('comparison surfaces the underlying session error when fallback also fails', async () => {
  const f = frontend();
  f.ctx.api = async (url, opts) => {
    if (url === '/api/sessions') return { sessions: (opts.body.items || []).map((it) => ({ sourceId: it.sourceId, error: '播放地址解析失败' })) };
    return {};
  };
  await assert.rejects(
    () => f.ctx.compareSources('title', { sources: [{ id: 'one', enabled: true, episodes: [{ name: '第01集' }] }] }),
    /无法创建播放会话：播放地址解析失败/,
  );
});

test('card clicks enable one-shot autoplay and detail auto-compare plays the best source', async () => {
  const f = frontend(), opened = [];
  f.ctx.location.hash = '#/';
  f.state.S._autoPlayFor = ''; f.state.S._autoCompareDone = '';
  f.ctx.openTitleFromCard('t1');
  assert.equal(f.ctx.location.hash, '#/t/t1');
  assert.equal(f.state.S._autoPlayFor, 't1');
  assert.ok(f.state.S._autoPlayAt >= 0);
  f.ctx.renderDetail = () => {};
  f.ctx.openPlayer = (opts) => opened.push(opts);
  f.ctx.compareSources = async () => ({
    ranking: [{ sourceId: 'best', score: 95 }, { sourceId: 'other', score: 50 }],
    bestSourceId: 'best', summary: '', aiSummary: '',
    sessions: {
      best: { playUrl: '/g/best/start', episodeIndex: 2, episodeName: '第03集', episodeCount: 5 },
      other: { playUrl: '/g/other/start' },
    },
    sources: [],
  });
  f.ctx.api = async (url) => {
    if (url.indexOf('/api/titles/t1') === 0) return {
      title: { id: 't1', title: '测试影片', dynamic: false },
      sources: [
        { id: 'best', enabled: true, label: '最优源', episodes: [{ name: '第03集' }] },
        { id: 'other', enabled: true, label: '备选源', episodes: [{ name: '第03集' }] },
      ],
      progress: { positionSec: 42, durationSec: 1000, completed: false },
      aiConfigured: false,
    };
    return {};
  };
  await f.ctx.loadDetail('t1', {});
  assert.equal(f.state.S._autoPlayFor, 't1');
  f.time.advance(40); await flush();
  assert.equal(f.state.S._autoPlayFor, '');
  assert.equal(opened.length, 1);
  assert.equal(opened[0].titleId, 't1');
  assert.equal(opened[0].playUrl, '/g/best/start');
  assert.equal(opened[0].startSec, 42);
  assert.equal(opened[0].episodeName, '第03集');

  f.ctx.bindSearchEvents();
  const card = { dataset: { open: 't9' } };
  f.app.onclick({ target: { closest: (sel) => sel === '[data-open]' ? card : null } });
  assert.equal(f.ctx.location.hash, '#/t/t9');
  assert.equal(f.state.S._autoPlayFor, 't9');
  let groupOpen = null;
  f.ctx.openSearchCandidates = async (g, idx, btn, opts) => { groupOpen = { g, idx, opts }; };
  f.state.S.search = { groups: [{ title: 'X', sources: [] }], query: 'X', loaded: true };
  const groupBtn = { dataset: { openGroup: '0' } };
  await f.app.onclick({ target: { closest: (sel) => sel === '[data-open-group]' ? groupBtn : null } });
  assert.equal(groupOpen.opts.autoPlay, true);
  assert.ok(sources['features.js'].includes('openTitleFromCard('));
});

test('single-source card click plays directly without running source comparison', async () => {
  const f = frontend(), opened = [];
  let compareCalled = 0;
  f.ctx.location.hash = '#/';
  f.state.S._autoPlayFor = ''; f.state.S._autoCompareDone = '';
  f.ctx.openTitleFromCard('solo');
  f.ctx.renderDetail = () => {};
  f.ctx.openPlayer = (opts) => opened.push(opts);
  f.ctx.compareSources = async () => { compareCalled++; return {}; };
  f.ctx.api = async (url) => {
    if (url.indexOf('/api/titles/solo') === 0) return {
      title: { id: 'solo', title: '单片', dynamic: false },
      sources: [{ id: 'only', enabled: true, label: '唯一源', episodes: [{ name: '第01集' }] }],
      progress: { positionSec: 12, durationSec: 100, completed: false },
      aiConfigured: false,
    };
    if (url === '/api/sessions') return { sessions: [{ sourceId: 'only', playUrl: '/g/only/start', episodeIndex: 0, episodeName: '第01集' }] };
    return {};
  };
  await f.ctx.loadDetail('solo', {});
  f.time.advance(40); await flush();
  assert.equal(compareCalled, 0);
  assert.equal(opened.length, 1);
  assert.equal(opened[0].playUrl, '/g/only/start');
  assert.equal(opened[0].startSec, 12);
});

test('series detail uses compact episode buttons, reverse order and relative update time', () => {
  const f = frontend();
  const localIso = (daysAgo) => {
    const n = new Date();
    return new Date(n.getFullYear(), n.getMonth(), n.getDate() - daysAgo, 12, 30).toISOString();
  };
  assert.match(f.ctx.fmtUpdateTime(localIso(0)), /^今天 /);
  assert.match(f.ctx.fmtUpdateTime(localIso(1)), /^昨天 /);
  assert.match(f.ctx.fmtUpdateTime(localIso(2)), /^前天 /);
  const oldText = f.ctx.fmtUpdateTime('2020-01-02T03:04:00Z');
  assert.ok(oldText.length > 0 && !/今天|昨天|前天/.test(oldText));
  const base = {
    title: { id: 't1', title: '测试剧', poster: 'https://image.tmdb.org/t/p/w500/p.jpg' },
    meta: { poster: 'https://image.tmdb.org/t/p/w500/p.jpg', backdrop: 'https://image.tmdb.org/t/p/w780/b.jpg' },
    episodeUpdatedAt: localIso(0),
    sources: [{ id: 's1', enabled: true, label: '主线', episodes: [{ name: '第01集' }, { name: '第02集' }, { name: '第03集' }] }],
  };
  f.state.S.detailSel = null;
  f.state.S.title = Object.assign({}, base, { progress: { sourceId: 's1', episodeName: '第02集', episodeIndex: 1, episodeCount: 3, positionSec: 45, durationSec: 100, completed: false } });
  let st = f.ctx.detailEpisodeState(f.state.S.title);
  assert.equal(st.index, 1); assert.equal(st.name, '第02集'); assert.equal(st.fromProgress, true);
  f.ctx.setPref('epOrder', 'desc');
  let html = f.ctx.detailEpisodesHTML(f.state.S.title, st);
  assert.match(html, /class="detail-ep-item/);
  assert.match(html, /data-detail-ep-select="1"/);
  assert.ok(!html.includes('detail-ep-card'));
  assert.ok(!html.includes('detail-ep-thumb'));
  assert.ok(!html.includes('detail-ep-img'));
  assert.ok(!html.includes('class="detail-ep-play'));
  assert.ok(!html.includes('data-detail-ep-play'));
  assert.ok(!html.includes('<img'));
  assert.match(html, /倒序<span class="ico-arrow down"/);
  assert.match(html, /默认选中上次看到：第02集/);
  assert.match(html, /更新于 今天 /);
  assert.equal((html.match(/更新于/g) || []).length, 1);
  assert.ok(html.indexOf('data-detail-ep-select="2"') < html.indexOf('data-detail-ep-select="0"'));
  assert.match(html, /id="detail-ep-info"/);
  assert.match(html, /上次看到：<b>第02集<\/b>/);
  assert.match(html, /最新一集：<b>第03集<\/b>/);
  const buttons = html.match(/<button type="button" class="detail-ep-item[\s\S]*?<\/button>/g) || [];
  assert.equal(buttons.length, 3);
  for (const b of buttons) {
    assert.match(b, /class="detail-ep-name"/);
    assert.match(b, /aria-label="播放第/);
    assert.ok(!/更新于|最新|上次看到|已选/.test(b));
  }
  f.ctx.setPref('epOrder', 'asc');
  html = f.ctx.detailEpisodesHTML(f.state.S.title, st);
  assert.match(html, /正序<span class="ico-arrow up"/);
  assert.ok(html.indexOf('data-detail-ep-select="0"') < html.indexOf('data-detail-ep-select="2"'));
  const yesterday = Object.assign({}, base, { episodeUpdatedAt: localIso(1), progress: null });
  f.state.S.detailSel = null;
  st = f.ctx.detailEpisodeState(yesterday);
  assert.equal(st.index, 2); assert.equal(st.fromProgress, false);
  assert.match(f.ctx.detailEpisodesHTML(yesterday, st), /更新于 昨天 /);
  const dayBefore = Object.assign({}, base, { episodeUpdatedAt: localIso(2), progress: null });
  assert.match(f.ctx.detailEpisodesHTML(dayBefore, f.ctx.detailEpisodeState(dayBefore)), /更新于 前天 /);
  f.state.S.detailSel = { titleId: 't1', sourceId: 's1', name: '第01集', index: 0 };
  assert.equal(f.ctx.detailEpisodeState(f.state.S.title).index, 0);
  f.state.S.detailSel = { titleId: 't1', sourceId: 's1', name: '第02集', index: 1 };
  assert.equal(f.ctx.detailEpisodeState(f.state.S.title).fromProgress, false);
  assert.equal(f.ctx.detailStartSec(f.state.S.title, 's1', 1, '第02集'), 45);
  assert.equal(f.ctx.detailStartSec(f.state.S.title, 's1', 0, '第01集'), 0);
  assert.equal(f.ctx.detailPosterSrc(base.title, base.meta), 'https://image.tmdb.org/t/p/original/p.jpg');
  assert.equal(f.ctx.detailBackdropSrc(base.meta), 'https://image.tmdb.org/t/p/w1280/b.jpg');
  const xss = f.ctx.detailEpisodesHTML({
    title: { id: 'x', title: '<剧>' }, meta: null,
    sources: [{ id: 's', enabled: true, episodes: [{ name: '<第1集>' }, { name: '<第2集>' }] }],
  }, { source: { id: 's' }, episodes: [{ name: '<第1集>' }, { name: '<第2集>' }], index: 0, fromProgress: false });
  assert.ok(!xss.includes('<第1集>')); assert.match(xss, /&lt;第1集&gt;/);
  const css = sources['styles.css'];
  assert.match(css, /\.detail-episodes \{/);
  assert.match(css, /\.detail-ep-item \{/);
  assert.match(css, /\.detail-cover-play \{/);
  assert.ok(!css.includes('.detail-ep-card'));
  assert.ok(!css.includes('.detail-ep-play'));
  assert.ok(!css.includes('.detail-ep-thumb'));
  assert.ok(!css.includes('.detail-ep-tag'));
  assert.match(css, /\.detail-ep-info \{/);
  assert.match(css, /\.detail-ep-item \{[^}]*height:\s*48px/);
  assert.match(css, /@media \(hover: hover\) and \(pointer: fine\) \{\s*\.detail-cover:hover \.detail-cover-play/);
});

test('series detail paginates in labeled ranges and keeps resume episode page visible', () => {
  const f = frontend();
  const eps = Array.from({ length: 95 }, (_, i) => ({ name: '第' + String(i + 1).padStart(3, '0') + '集' }));
  const base = {
    title: { id: 'big', title: '长篇剧', poster: '' },
    meta: {},
    episodeUpdatedAt: new Date().toISOString(),
    sources: [{ id: 's1', enabled: true, label: '主线', episodes: eps }],
  };
  const d = Object.assign({}, base, { progress: { sourceId: 's1', episodeName: '第020集', episodeIndex: 19, episodeCount: 95, positionSec: 10, durationSec: 100, completed: false } });
  const names = (h) => Array.from(h.matchAll(/<span class="detail-ep-name">([^<]+)<\/span>/g), (m) => m[1]);
  f.state.S.detailSel = null;
  f.state.S.detailEpPage = null;
  f.state.S.title = d;
  f.ctx.setPref('epOrder', 'desc');
  const st = f.ctx.detailEpisodeState(d);
  assert.equal(st.index, 19);
  let html = f.ctx.detailEpisodesHTML(d, st);
  assert.match(html, /第 1 \/ 3 页/);
  assert.equal((html.match(/class="detail-ep-item/g) || []).length, 40);
  let list = names(html);
  assert.equal(list[0], '第040集');
  assert.equal(list[39], '第001集');
  assert.match(html, /class="detail-ep-item active"/);
  assert.match(html, /<span class="detail-ep-name">第020集<\/span>/);
  assert.match(html, /data-detail-ep-page="0"[^>]*>1-40</);
  assert.match(html, /data-detail-ep-page="1"[^>]*>41-80</);
  assert.match(html, /data-detail-ep-page="2"[^>]*>81-95</);
  assert.match(html, /最新一集：<b>第095集<\/b>/);
  assert.match(html, /上次看到：<b>第020集<\/b>/);
  assert.match(html, /更新于 今天 /);
  assert.match(html, /data-detail-ep-page="-1"[^>]*disabled/);
  f.ctx.detailEpGoPage(2);
  assert.equal(f.state.S.detailEpPage.page, 2);
  html = f.ctx.detailEpisodesHTML(d, st);
  assert.match(html, /第 3 \/ 3 页/);
  list = names(html);
  assert.equal(list.length, 15);
  assert.equal(list[0], '第095集');
  assert.equal(list[14], '第081集');
  assert.match(html, /data-detail-ep-page="3"[^>]*disabled/);
  f.ctx.detailEpGoPage(1);
  assert.equal(f.state.S.detailEpPage.page, 1);
  html = f.ctx.detailEpisodesHTML(d, st);
  assert.match(html, /第 2 \/ 3 页/);
  list = names(html);
  assert.equal(list[0], '第080集');
  assert.equal(list[39], '第041集');
  f.ctx.detailToggleEpOrder();
  assert.equal(f.ctx.getPrefs().epOrder, 'asc');
  assert.equal(f.state.S.detailEpPage.page, 0);
  html = f.ctx.detailEpisodesHTML(d, st);
  assert.match(html, /第 1 \/ 3 页/);
  list = names(html);
  assert.equal(list[0], '第001集');
  assert.equal(list[39], '第040集');
  const small = Object.assign({}, base, { title: { id: 'small', title: '短剧' }, progress: null, sources: [{ id: 's', enabled: true, episodes: eps.slice(0, 40) }] });
  f.state.S.detailEpPage = null;
  const shortHtml = f.ctx.detailEpisodesHTML(small, f.ctx.detailEpisodeState(small));
  assert.ok(!shortHtml.includes('detail-ep-pager'));
  assert.equal((shortHtml.match(/class="detail-ep-item/g) || []).length, 40);
  assert.deepEqual(Array.from(f.ctx.detailEpPageNumbers(5, 12)), [0, null, 4, 5, 6, null, 11]);
  f.state.S.detailSel = null;
  f.state.S.detailEpPage = null;
  f.ctx.setPref('epOrder', 'desc');
  f.ctx.renderDetail();
  let pageClickPrevented = false;
  f.app.onclick({ preventDefault() { pageClickPrevented = true; }, target: { closest: (sel) => sel === '[data-detail-ep-page]' ? { dataset: { detailEpPage: '2' }, disabled: false } : null } });
  assert.equal(pageClickPrevented, true);
  assert.equal(f.state.S.detailEpPage.page, 2);
  const css = sources['styles.css'];
  assert.match(css, /\.detail-ep-pager \{/);
  assert.match(css, /\.detail-ep-page-btn\.active \{/);
  assert.match(css, /\.detail-ep-info \{/);
});

test('detail render shows compact episode buttons, cover play overlay and relative update time', () => {
  const f = frontend();
  const n = new Date();
  const today = new Date(n.getFullYear(), n.getMonth(), n.getDate(), 12, 30).toISOString();
  f.state.S.detailSel = null;
  f.state.S.compare = null;
  f.state.S.title = {
    title: { id: 't1', title: '测试剧', poster: 'https://image.tmdb.org/t/p/w500/p.jpg' },
    meta: { poster: 'https://image.tmdb.org/t/p/w500/p.jpg', backdrop: 'https://image.tmdb.org/t/p/w780/b.jpg' },
    episodeUpdatedAt: today,
    sources: [{ id: 's1', enabled: true, label: '主线', pageUrl: 'https://source.example/detail/1', episodes: [{ name: '第01集' }, { name: '第02集' }] }],
    progress: { sourceId: 's1', episodeName: '第02集', episodeIndex: 1, episodeCount: 2, positionSec: 20, durationSec: 100, completed: false },
  };
  f.ctx.setPref('epOrder', 'desc');
  f.ctx.renderDetail();
  const html = f.app.innerHTML;
  assert.match(html, /id="detail-episodes"/);
  assert.match(html, /id="detail-cover-play"/);
  assert.match(html, /href="https:\/\/source\.example\/detail\/1"[^>]*target="_blank" rel="noopener noreferrer"[^>]*>查看页面<\/a>/);
  assert.match(html, /class="detail-ep-item/);
  assert.ok(!html.includes('detail-ep-card'));
  assert.ok(!html.includes('class="detail-ep-play'));
  assert.ok(!html.includes('detail-ep-img'));
  assert.match(html, /image\.tmdb\.org\/t\/p\/original\/p\.jpg/);
  assert.match(html, /更新于 今天 /);
  assert.match(html, /倒序<span class="ico-arrow down"/);
});

test('clicking an episode button selects it and starts playback immediately', async () => {
  const f = frontend();
  const opened = [];
  f.ctx.playSource = async (src, startSec, opts) => { opened.push({ src, startSec, opts }); };
  f.state.S.detailSel = null;
  f.state.S.compare = null;
  f.state.S.title = {
    title: { id: 't1', title: '测试剧', poster: '' },
    meta: {}, episodeUpdatedAt: new Date().toISOString(),
    sources: [{ id: 's1', enabled: true, label: '主线', episodes: [{ name: '第01集' }, { name: '第02集' }, { name: '第03集' }] }],
    progress: { sourceId: 's1', episodeName: '第01集', episodeIndex: 0, episodeCount: 3, positionSec: 35, durationSec: 100, completed: false },
  };
  f.ctx.setPref('epOrder', 'asc');
  f.ctx.renderDetail();
  let prevented = false;
  await f.app.onclick({
    preventDefault() { prevented = true; },
    target: { closest: (sel) => sel === '[data-detail-ep-select]' ? { dataset: { detailEpSelect: '2' } } : null },
  });
  assert.equal(prevented, true);
  assert.equal(opened.length, 1);
  assert.equal(opened[0].src.id, 's1');
  assert.equal(opened[0].opts.titleId, 't1');
  assert.equal(opened[0].opts.episode.index, 2);
  assert.equal(opened[0].opts.episode.name, '第03集');
  assert.equal(opened[0].startSec, 0);
  assert.equal(f.state.S.detailSel.index, 2);
  await f.app.onclick({
    preventDefault() {},
    target: { closest: (sel) => sel === '[data-detail-ep-select]' ? { dataset: { detailEpSelect: '0' } } : null },
  });
  assert.equal(opened.length, 2);
  assert.equal(opened[1].startSec, 35);
});

test('ambiguous same-name works never automatically open and an explicit year selects the matching edition', async () => {
  const f = frontend(), opened = [];
  f.ctx.openSearchCandidates = async (g) => opened.push(g.year);
  f.ctx.location.hash = '#/search/' + encodeURIComponent('同名');
  f.state.S.search = { query: '同名', loaded: true, groups: [{ title: '同名', year: '2020', typeName: '电影', sourceCount: 20 }, { title: '同名', year: '2024', typeName: '电视剧', sourceCount: 1 }] };
  await f.ctx.autoOpenSearchTop('同名'); assert.equal(opened.length, 0); assert.match(f.notices[0], /同名作品/);
  assert.equal(f.ctx.pickBestGroup(f.state.S.search.groups, '同名 2024').g.year, '2024');
  f.state.S.history = [{ title: '同名', episodeName: '错误进度', completed: false }];
  assert.equal(f.ctx.findProgressByTitle('同名', '2024', '电视剧'), null);
});

test('manual resource selection uses same-episode sessions, keeps position and rejects stale responses', async () => {
  for (const mode of ['ok', 'missing', 'stale']) {
    const f = playerFrontend(), session = deferred(), requests = [], opened = [];
    const first = { id: 'first', enabled: true, kind: 'hls', label: '当前', episodes: [{ name: '第02集' }] };
    const next = { id: 'next', enabled: true, kind: 'hls', label: '<另一资源>', quality: '1080p', episodes: [{ name: 'EP01' }, { name: 'EP02' }] };
    f.open('hls', '/g/first', { titleId: 'work', titleName: '同名 · 2024', source: first, episodeIndex: 0, episodeName: '第02集' });
    f.video.currentTime = 123; f.state.S.title = { title: { id: 'work' }, sources: [first, next] };
    f.ctx.createSessionFor = async (source, sel) => { requests.push([source, sel]); return session.promise; };
    await f.ctx.openSourcePanel(); const panel = f.get('p-source-panel'); assert.ok(panel);
    assert.match(panel.innerHTML, /&lt;另一资源&gt;/); assert.match(panel.innerHTML, /1080p/);
    const button = { disabled: false, dataset: { sourceId: 'next' } };
    const pending = panel.onclick({ stopPropagation() {}, target: { closest: (selector) => selector === '[data-source-id]' ? button : null } });
    assert.equal(requests[0][1].name, '第02集'); assert.equal(requests[0][1].strict, true);
    f.ctx.openPlayer = (opts) => opened.push(opts);
    if (mode === 'stale') f.state.P.generation++;
    session.resolve(mode === 'missing' ? { error: '未找到同一集' } : { playUrl: '/g/next', episodeIndex: 1, episodeName: 'EP02' });
    await pending;
    assert.equal(opened.length, mode === 'ok' ? 1 : 0);
    if (mode === 'ok') { assert.equal(opened[0].startSec, 123); assert.equal(opened[0].keepSleepTimer, true); assert.equal(opened[0].episodeIndex, 1); }
    if (mode === 'missing') { assert.equal(button.disabled, false); assert.match(f.notices[0], /同一集/); }
    f.ctx.closePlayer();
  }
});

test('VOD HLS fatal failure triggers bounded same-title recovery while live remains caller-owned', () => {
  const f = playerFrontend(), reasons = [];
  f.ctx.autoSwitch = (reason) => reasons.push(reason);
  f.open('hls', '/g/vod/start', { titleId: 'same-work' });
  f.instances[0].emit(f.FakeHls.Events.ERROR, { fatal: true, details: 'fragLoadError' });
  f.instances[0].emit(f.FakeHls.Events.ERROR, { fatal: true });
  assert.deepEqual(reasons, ['播放出错']); f.ctx.closePlayer();
});

test('native HLS quality is disabled Automatic; MP4/local never expose a quality selector', () => {
  const f = playerFrontend({ native: 'probably', supported: false }); f.open();
  assert.equal(f.get('p-quality').disabled, true); assert.equal(f.get('p-quality').value, '-1');
  assert.match(f.get('p-quality').innerHTML, /原生 HLS/); assert.match(f.get('p-quality').title, /浏览器自动/);
  for (const kind of ['mp4', 'local']) { f.open(kind, '/g/movie.mp4'); assert.equal(f.get('p-quality'), undefined); }
  f.ctx.closePlayer();
});

test('stale HLS quality events/controls cannot mutate old UI or the current generation', () => {
  const f = playerFrontend(); f.open(); const old = f.instances[0]; old.levels = [{ height: 720 }];
  old.emit(f.FakeHls.Events.MANIFEST_PARSED); const oldQuality = f.get('p-quality'), markup = oldQuality.innerHTML;
  f.open('hls', '/g/live/new/index.m3u8'); const current = f.instances[1], quality = f.get('p-quality');
  old.levels = [{ name: 'stale' }]; old.emit(f.FakeHls.Events.MANIFEST_PARSED); old.emit(f.FakeHls.Events.LEVEL_SWITCHED, { level: 0 });
  oldQuality.value = '0'; oldQuality.onchange();
  assert.equal(oldQuality.innerHTML, markup); assert.equal(current.currentLevel, -1);
  assert.ok(!quality.innerHTML.includes('stale')); assert.equal(f.state.P.hls, current);
  f.ctx.closePlayer();
});

test('onPlaying fires once on real playing, not metadata/play promises, and rejects stale callbacks', async () => {
  const f = playerFrontend(); let oldCalls = 0, calls = 0;
  f.open('hls', '/g/live/old/index.m3u8', { onPlaying() { oldCalls++; } });
  const oldPlaying = f.mediaListeners.get('playing').at(-1).fn;
  f.instances[0].emit(f.FakeHls.Events.MANIFEST_PARSED); await flush(); assert.equal(oldCalls, 0);
  f.video.emit('playing'); f.video.emit('playing'); assert.equal(oldCalls, 1);
  f.open('hls', '/g/live/new/index.m3u8', { onPlaying() { calls++; } }); oldPlaying(); assert.equal(calls, 0);
  f.video.emit('playing'); assert.equal(calls, 0); // Paused media is not really playing.
  f.instances[1].emit(f.FakeHls.Events.MANIFEST_PARSED); await flush();
  f.video.emit('playing'); f.video.emit('playing'); assert.equal(calls, 1);
  f.ctx.closePlayer(); oldPlaying(); assert.equal(oldCalls, 1); assert.equal(f.time.pending, 0);
});

test('fatal/native errors invoke onError once after pause/destruction, suppressing toast only for true', async () => {
  for (const native of ['', 'probably']) for (const handled of [true, false, undefined]) {
    const f = playerFrontend({ native }); let calls = 0;
    f.open('hls', '/g/live/channel/index.m3u8', { live: true, onError(message) {
      calls++; assert.match(message, /HLS 播放出错/); assert.equal(f.state.P.hls, null); assert.equal(f.video.paused, true);
      if (!native) assert.equal(f.instances[0].destroyed, 1);
      return handled;
    } });
    if (native) f.video.emit('error');
    else f.instances[0].emit(f.FakeHls.Events.ERROR, { fatal: true, details: 'fatal' });
    f.video.emit('error'); if (!native) f.instances[0].emit(f.FakeHls.Events.ERROR, { fatal: true });
    f.time.advance(60000); await flush(); assert.equal(calls, 1);
    assert.equal(f.notices.length, handled === true ? 0 : 1); assert.equal(f.get('p-quality').disabled, true);
    f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
  }
});

test('live fatal callback can replace the player synchronously while retaining sleep and ignoring stale errors', () => {
  const f = playerFrontend(); let failures = 0, staleCalls = 0;
  f.open('hls', '/g/live/old/index.m3u8', { live: true, onError() {
    failures++; f.open('hls', '/g/live/new/index.m3u8', { live: true, keepSleepTimer: true, onError() { staleCalls++; return true; } }); return true;
  } }); f.sleep(30);
  const deadline = f.state.P.sleepDeadline, old = f.instances[0], oldError = f.mediaListeners.get('error').at(-1).fn;
  old.emit(f.FakeHls.Events.ERROR, { fatal: true, details: 'old failure' });
  assert.equal(failures, 1); assert.equal(f.state.P.hls, f.instances[1]); assert.equal(f.state.P.sleepDeadline, deadline);
  old.emit(f.FakeHls.Events.ERROR, { fatal: true }); oldError(); assert.equal(staleCalls, 0);
  assert.equal(f.notices.length, 0); assert.equal(f.instances[1].destroyed, 0);
  f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
});

test('live startup and sustained stalls fail once after 12s actual lack of progress, never VOD autoSwitch', async () => {
  for (const mode of ['manifest', 'native-startup', 'stall', 'direct-live']) {
    const f = playerFrontend({ native: mode === 'native-startup' ? 'probably' : '', supported: mode !== 'native-startup' }); let failures = 0, switches = 0;
    f.ctx.autoSwitch = () => { switches++; };
    f.open(mode === 'direct-live' ? 'mp4' : 'hls', '/g/live/start', { live: true, onError(message) { failures++; assert.match(message, /12 秒/); return true; } });
    if (mode === 'manifest') f.instances[0].emit(f.FakeHls.Events.MEDIA_ATTACHED);
    if (mode === 'stall' || mode === 'direct-live') {
      f.video.paused = false; f.video.readyState = 4; f.video.emit('playing'); // Even buffered media can be stuck.
    }
    f.time.advance(12000); assert.equal(failures, 0);
    f.time.advance(1000); assert.equal(failures, 1); assert.equal(f.video.paused, true);
    f.time.advance(60000); await flush(); assert.equal(failures, 1); assert.equal(switches, 0); assert.equal(f.notices.length, 0);
    f.ctx.closePlayer(); assert.equal(f.time.pending, 0);
  }
});

test('live progress, deliberate pause and autoplay rejection do not trigger failover', async () => {
  const f = playerFrontend(); let failures = 0;
  f.open('hls', '/g/live/start', { live: true, onError() { failures++; return true; } });
  const hls = f.instances[0]; hls.emit(f.FakeHls.Events.MEDIA_ATTACHED); hls.emit(f.FakeHls.Events.MANIFEST_PARSED); await flush();
  f.video.emit('playing');
  for (let i = 0; i < 5; i++) { f.video.currentTime += 8; f.time.advance(8000); }
  assert.equal(failures, 0);
  f.video.pause(); f.video.emit('pause'); f.time.advance(60000); assert.equal(failures, 0);
  f.video.play(); f.video.emit('play'); f.time.advance(12000); assert.equal(failures, 0);
  f.video.currentTime++; f.time.advance(1000); assert.equal(failures, 0);
  f.ctx.closePlayer();
  const blocked = playerFrontend({ native: 'probably', supported: false }); let blockedErrors = 0;
  blocked.video.playImpl = () => Promise.reject(new DOMException('Gesture required', 'NotAllowedError'));
  blocked.open('hls', '/g/live/blocked', { live: true, onError() { blockedErrors++; return true; } });
  blocked.video.emit('loadedmetadata'); await flush(); blocked.time.advance(60000);
  assert.equal(blockedErrors, 0); assert.equal(blocked.get('p-tap').hidden, false); blocked.ctx.closePlayer();
});

test('pausing while buffering records pause intent and waits until explicit resume', async () => {
  const f = playerFrontend();
  f.open('hls', '/g/live/channel/index.m3u8');
  const hls = f.instances[0];
  assert.equal(f.get('p-play').textContent, '暂停');
  assert.equal(f.get('p-wait-pause'), undefined);
  f.get('p-play').onclick({ stopPropagation() {} });
  assert.equal(f.state.P.userPaused, true);
  assert.equal(f.get('p-play').textContent, '继续');
  assert.match(f.get('p-hud').textContent, /已暂停/);
  assert.match(f.get('p-hud').textContent, /等待缓冲/);
  hls.emit(f.FakeHls.Events.MEDIA_ATTACHED);
  hls.emit(f.FakeHls.Events.MANIFEST_PARSED);
  f.video.emit('loadedmetadata');
  await flush();
  assert.equal(f.video.plays, 0);
  assert.equal(f.video.paused, true);
  assert.match(f.get('p-hud').textContent, /已暂停/);
  assert.match(f.get('p-hud').textContent, /等待缓冲/);
  f.video.readyState = 4;
  f.video.emit('canplay');
  assert.match(f.get('p-hud').textContent, /缓冲已就绪/);
  assert.equal(f.video.plays, 0);
  assert.equal(f.get('p-wait-resume'), undefined);
  f.get('p-play').onclick({ stopPropagation() {} });
  await flush();
  assert.equal(f.video.plays, 1);
  assert.equal(f.video.paused, false);
  assert.equal(f.state.P.userPaused, false);
  assert.equal(f.get('p-play').textContent, '暂停');
  f.ctx.closePlayer();
  assert.equal(f.time.pending, 0);
});

test('buffering pause suppresses VOD stalls and live failover until resumed', async () => {
  const f = playerFrontend(); let switches = 0;
  f.ctx.autoSwitch = () => { switches++; };
  f.open('hls', '/g/live/channel/index.m3u8');
  const hls = f.instances[0];
  hls.emit(f.FakeHls.Events.MEDIA_ATTACHED);
  hls.emit(f.FakeHls.Events.MANIFEST_PARSED);
  await flush();
  f.video.readyState = 4; f.video.paused = false; f.video.currentTime = 10; f.video.emit('playing');
  f.video.readyState = 1; f.video.emit('waiting');
  f.video.pause(); f.video.emit('pause');
  assert.equal(f.state.P.userPaused, true);
  assert.equal(f.state.P.pausedWhileBuffering, true);
  assert.equal(f.get('p-wait-pause'), undefined);
  f.time.advance(30000);
  assert.equal(switches, 0);
  assert.equal(f.state.P.open, true);
  assert.equal(f.video.paused, true);
  f.key(' ');
  await flush();
  assert.equal(f.state.P.userPaused, false);
  assert.equal(f.video.paused, false);
  f.time.advance(7000);
  assert.equal(switches, 1);
  f.ctx.closePlayer();
  assert.equal(f.time.pending, 0);

  const live = playerFrontend(); let failures = 0;
  live.open('hls', '/g/live/start', { live: true, onError() { failures++; return true; } });
  const lh = live.instances[0];
  lh.emit(live.FakeHls.Events.MEDIA_ATTACHED);
  lh.emit(live.FakeHls.Events.MANIFEST_PARSED);
  await flush();
  live.video.readyState = 1;
  live.video.emit('waiting');
  live.get('p-play').onclick({ stopPropagation() {} });
  live.time.advance(30000);
  assert.equal(failures, 0);
  assert.equal(live.state.P.userPaused, true);
  assert.equal(live.state.P.open, true);
  assert.equal(live.video.paused, true);
  assert.equal(live.video.plays, 1);
  live.ctx.closePlayer();
  assert.equal(live.time.pending, 0);

  const css = sources['styles.css'];
  assert.doesNotMatch(css, /\.player-wait-pause/);
  assert.doesNotMatch(css, /\.pwp-card/);
  assert.doesNotMatch(sources['app.js'], /p-wait-pause|缓冲完成也不会自动播放/);
});

function worker() {
  const origin = 'https://qqtv.test', handlers = new Map(), stores = new Map();
  let puts = 0, skipWaiting = 0, claims = 0, navigations = 0;
  const key = (request) => new URL(typeof request === 'string' ? request : request.url, origin).href;
  const caches = {
    async open(name) {
      if (!stores.has(name)) stores.set(name, new Map()); const store = stores.get(name);
      return {
        async match(request) { const response = store.get(key(request)); return response && response.clone(); },
        async put(request, response) { puts++; store.set(key(request), response.clone()); },
      };
    },
    async keys() { return [...stores.keys()]; }, async delete(name) { return stores.delete(name); },
  };
  const ctx = vm.createContext({ console, URL, Response, caches, fetch: async () => { throw new Error('Offline'); } });
  ctx.self = {
    location: { origin },
    addEventListener: (name, fn) => handlers.set(name, fn),
    skipWaiting() { skipWaiting++; },
    clients: {
      claim() { claims++; },
      async matchAll() { return [{ url: origin + '/', navigate() { navigations++; return new Promise(() => {}); } }]; },
    },
  };
  vm.runInContext(sources['sw.js'], ctx, { filename: 'sw.js' });
  const state = vm.runInContext('({ CACHE, RELEASE, SHELL })', ctx);
  return {
    ctx, caches, stores, state, origin, key,
    get puts() { return puts; }, get skipWaiting() { return skipWaiting; }, get claims() { return claims; }, get navigations() { return navigations; },
    dispatch(name, request) {
      const lifetimes = []; let response;
      handlers.get(name)({ request, waitUntil(p) { lifetimes.push(p); }, respondWith(p) { response = p; } });
      return { response, lifetimes, done: Promise.all(lifetimes) };
    },
    request(url = '/', mode = 'navigate', method = 'GET') { return { url: new URL(url, origin).href, method, mode }; },
  };
}
function html(version = '83', suffix = '') {
  return new Response(sources['index.html'].replace('name="qqtv-shell" content="83"', 'name="qqtv-shell" content="' + version + '"') + suffix,
    { headers: { 'Content-Type': 'text/html; charset=utf-8' } });
}
function asset(url, body = 'asset') {
  const pathname = new URL(typeof url === 'string' ? url : url.url, 'https://qqtv.test').pathname;
  const type = pathname.endsWith('.js') ? 'text/javascript' : pathname.endsWith('.css') ? 'text/css' : pathname.endsWith('.png') ? 'image/png' : pathname.endsWith('.ico') ? 'image/x-icon' : 'application/manifest+json';
  return new Response(body, { headers: { 'Content-Type': type } });
}
async function install(w) {
  w.ctx.fetch = async (url) => url === '/' ? html() : asset(url);
  await w.dispatch('install').done;
}

test('HLS engine preference supports auto, forced MSE, forced native and honest fallbacks', () => {
  const mse = playerFrontend({ native: 'maybe', supported: true });
  mse.ctx.setPref('hlsEngine', 'mse'); mse.open();
  assert.equal(mse.instances.length, 1); assert.equal(mse.state.P.engine, 'hls.js');
  assert.equal(mse.video.src, ''); assert.equal(mse.video.loads, 0);
  assert.equal(mse.video.typeChecks.length, 1);
  mse.ctx.closePlayer(); assert.equal(mse.state.P.engine, '');

  const fallback = playerFrontend({ native: 'maybe', supported: false });
  fallback.ctx.setPref('hlsEngine', 'mse'); fallback.open();
  assert.equal(fallback.instances.length, 0); assert.equal(fallback.state.P.engine, 'native');
  assert.equal(fallback.video.src, '/g/live/channel/index.m3u8'); assert.match(fallback.notices[0], /回退为原生/);
  fallback.ctx.closePlayer();

  const none = playerFrontend({ native: '', supported: false });
  none.ctx.setPref('hlsEngine', 'mse'); none.open();
  assert.equal(none.instances.length, 0); assert.equal(none.video.src, '');
  assert.match(none.get('p-hud').textContent, /不支持 HLS/); assert.equal(none.state.P.engine, '');
  none.ctx.closePlayer();

  const forcedNativeFail = playerFrontend({ native: '', supported: true });
  forcedNativeFail.ctx.setPref('hlsEngine', 'native'); forcedNativeFail.open();
  assert.equal(forcedNativeFail.instances.length, 0); assert.equal(forcedNativeFail.video.src, '');
  assert.equal(forcedNativeFail.FakeHls.supportChecks, 0);
  assert.match(forcedNativeFail.get('p-hud').textContent, /强制原生/);
  assert.equal(forcedNativeFail.state.P.engine, ''); forcedNativeFail.ctx.closePlayer();

  const forcedNativeOk = playerFrontend({ native: 'maybe', supported: true });
  forcedNativeOk.ctx.setPref('hlsEngine', 'native'); forcedNativeOk.open();
  assert.equal(forcedNativeOk.instances.length, 0); assert.equal(forcedNativeOk.FakeHls.supportChecks, 0);
  assert.equal(forcedNativeOk.state.P.engine, 'native'); assert.equal(forcedNativeOk.video.src, '/g/live/channel/index.m3u8');
  forcedNativeOk.ctx.closePlayer();

  const invalid = playerFrontend({ native: 'maybe' });
  invalid.ctx.setPref('hlsEngine', 'bogus'); invalid.open();
  assert.equal(invalid.state.P.engine, 'hls.js'); assert.equal(invalid.FakeHls.supportChecks, 1);
  invalid.ctx.closePlayer();
});

test('player info panel shows real metrics, honest placeholders and escapes source text', async () => {
  const f = playerFrontend(); f.open(); const hls = f.instances[0];
  const panel = f.get('p-info-panel'), body = f.get('p-info-body');
  assert.equal(panel.hidden, true);
  hls.levels = [{ height: 720, bitrate: 2000000 }, { height: 1080, bitrate: 4500000 }];
  hls.emit(f.FakeHls.Events.MANIFEST_PARSED); await flush();
  f.get('p-info').onclick({ stopPropagation() {} });
  assert.equal(panel.hidden, false);
  let html = body.innerHTML;
  assert.match(html, /hls\.js \(MSE\)/);
  assert.match(html, /<span>分辨率<\/span><b>—<\/b>/);
  assert.match(html, /<span>丢帧 \/ 解码<\/span><b>—<\/b>/);
  assert.match(html, /<span>HLS 当前档位<\/span><b>自动<\/b>/);
  assert.match(html, /<span>带宽估计<\/span><b>—<\/b>/);
  assert.match(html, /<span>资源<\/span><b>直播 · HLS<\/b>/);

  Object.assign(f.video, {
    videoWidth: 1920, videoHeight: 1080, readyState: 4, currentTime: 30, duration: 100,
    buffered: { length: 1, start: () => 0, end: () => 42 },
    getVideoPlaybackQuality: () => ({ droppedVideoFrames: 2, totalVideoFrames: 100 }),
  });
  hls.currentLevel = 1; hls.bandwidthEstimate = 5000000;
  f.state.P.qoe.firstFrameMs = 350; f.state.P.qoe.stalls = 1; f.state.P.qoe.rebufferSec = 1.4;
  f.state.P.source.label = '<bad>';
  f.ctx.updatePlayerInfo();
  html = body.innerHTML;
  assert.match(html, /1920 × 1080/);
  assert.match(html, /信息充足 \(4\)/);
  assert.match(html, /12\.0s/);
  assert.match(html, /2 \/ 100/);
  assert.match(html, /固定 · 1080p · 4\.5 Mbps/);
  assert.match(html, /5\.00 Mbps/);
  assert.match(html, /350 ms/);
  assert.match(html, /1 次 \/ 1\.4s/);
  assert.match(html, /0:30 \/ 1:40/);
  assert.match(html, /&lt;bad&gt;/); assert.ok(!html.includes('<bad>'));

  f.get('p-info-close').onclick(); assert.equal(panel.hidden, true);
  f.get('p-info').onclick({ stopPropagation() {} }); assert.equal(panel.hidden, false);
  f.get('p-help').onclick({ stopPropagation() {} });
  assert.equal(panel.hidden, true);
  f.ctx.closePlayer(); assert.doesNotThrow(() => f.ctx.updatePlayerInfo()); assert.equal(f.time.pending, 0);

  const native = playerFrontend({ native: 'maybe', supported: false }); native.open();
  native.get('p-info').onclick({ stopPropagation() {} });
  const nhtml = native.get('p-info-body').innerHTML;
  assert.match(nhtml, /原生 HLS/);
  assert.match(nhtml, /<span>HLS 当前档位<\/span><b>—<\/b>/);
  assert.match(nhtml, /<span>带宽估计<\/span><b>—<\/b>/);
  native.ctx.closePlayer();
});

test('online hot cards show cross-site aggregation instead of watch-history views', () => {
  const f = frontend();
  const html = f.ctx.hotCardHTML({ id: 'hot-1', title: '<热剧>', year: 2026, siteCount: 4, sourceCount: 6, reason: '网络热播', episodeCount: 3, latestEpisode: '第3集' });
  assert.match(html, /&lt;热剧&gt;/);
  assert.ok(!html.includes('<热剧>'));
  assert.match(html, /4 站/);
  assert.match(html, /4 站聚合/);
  assert.match(html, /6 个源/);
  assert.match(html, /<span class="badge ep-badge">更新至 第3集<\/span>/);
  assert.match(html, /更新至 第3集/);
  assert.ok(!html.includes('人看过'));
  assert.ok(!html.includes('根据观看热度'));
  const movie = f.ctx.hotCardHTML({ id: 'hot-movie', title: '电影', siteCount: 1, sourceCount: 1, reason: '在线新片', episodeCount: 1, latestEpisode: '正片' });
  assert.ok(!movie.includes('ep-badge'));
  const withProgress = f.ctx.hotCardHTML({ id: 'hot-1', title: 'A', siteCount: 2, sourceCount: 2, reason: '网络热播', episodeCount: 4, latestEpisode: '第4集', progress: { positionSec: 50, durationSec: 100, episodeName: '第1集', episodeCount: 4 } });
  assert.match(withProgress, /继续第1集/);
  assert.match(withProgress, /已看 50%/);
  assert.match(withProgress, /<span class="badge ep-badge">更新至 第4集<\/span>/);
});

test('home loads online hot list independently from catalog/history and polls while refreshing', async () => {
  const f = frontend();
  const els = {};
  f.ctx.$ = (sel) => { if (!els[sel]) els[sel] = element(); return els[sel]; };
  f.ctx.location.hash = '#/';
  const hotRequests = [], hotUrls = [];
  f.ctx.api = (url) => {
    if (url.startsWith('/api/catalog')) return Promise.resolve({ titles: [{ id: 'cat1', title: '片库剧' }] });
    if (url.startsWith('/api/history')) return Promise.resolve({ items: [{ titleId: 'h1', title: '历史剧', positionSec: 30, durationSec: 100, episodeName: '第1集', episodeCount: 2 }] });
    if (url.startsWith('/api/hot')) { hotUrls.push(url); const d = deferred(); hotRequests.push(d); return d.promise; }
    if (url.startsWith('/api/follows')) return Promise.resolve({ items: [] });
    throw new Error('Unexpected API: ' + url);
  };
  await f.ctx.showHome('');
  await flush();
  assert.equal(hotRequests.length, 1);
  assert.match(hotUrls[0], /\/api\/hot\?deviceId=.*&limit=240$/);
  assert.ok(!f.app.innerHTML.includes('home-catalog'));
  assert.ok(!f.app.innerHTML.includes('片库'));
  assert.equal(els['#home-catalog'], undefined);
  assert.match(els['#home-cont'].innerHTML, /继续观看/);
  assert.match(els['#home-cont'].innerHTML, /历史剧/);
  assert.match(els['#home-hot'].innerHTML, /正在从在线源站获取热播/);

  hotRequests[0].resolve({ items: [], refreshing: true });
  await flush();
  assert.equal(hotRequests.length, 1);
  assert.match(els['#home-hot'].innerHTML, /正在从在线源站获取热播/);
  assert.ok(f.time.pending >= 1);
  f.time.advance(1400);
  await flush();
  assert.equal(hotRequests.length, 2);
  hotRequests[1].resolve({
    items: [{ id: 'hot-1', title: '网络热剧', year: 2026, siteCount: 3, sourceCount: 4, reason: '网络热播', episodeCount: 8, latestEpisode: '第8集' }],
    refreshing: false, updatedAt: '2026-12-18T12:00:00+08:00',
  });
  await flush();
  assert.match(els['#home-hot'].innerHTML, /最近热播/);
  assert.match(els['#home-hot'].innerHTML, /来自在线源站最新聚合/);
  assert.match(els['#home-hot'].innerHTML, /网络热剧/);
  assert.match(els['#home-hot'].innerHTML, /3 站/);
  assert.ok(!els['#home-hot'].innerHTML.includes('人看过'));

  f.ctx.api = () => Promise.resolve({ error: '在线源站暂时不可用' });
  f.ctx.loadHomeHot(0);
  await flush();
  assert.match(els['#home-hot'].innerHTML, /在线源站暂无可用热播/);
  assert.ok(!els['#home-hot'].innerHTML.includes('网络热剧'));
  assert.ok(!sources['app.js'].includes('根据观看热度与最新聚合更新'));
  assert.ok(!sources['app.js'].includes('人看过'));
});

test('home hot expands every category below with paging and configurable order', async () => {
  const f = frontend();
  const els = {};
  f.ctx.$ = (sel) => { if (!els[sel]) els[sel] = element(); return els[sel]; };
  f.state.FX.features = { follows: false };
  const mk = (id, title, typeName, i) => ({
    id, title, typeName, year: 2026, siteCount: 3, sourceCount: 4, reason: '网络热播',
    episodeCount: 8 + i, latestEpisode: '第' + (8 + i) + '集',
  });
  const hot = [];
  for (let i = 0; i < 12; i++) hot.push(mk('top-' + i, '头部剧' + i, '国产剧', i));
  hot.push(mk('tv-1', '分类电视剧', '国产剧', 1));
  hot.push(mk('movie-1', '分类电影', '科幻片', 2));
  hot.push(mk('variety-1', '分类综艺', '大陆综艺', 3));
  hot.push(mk('anime-1', '分类动漫', '日韩动漫', 4));
  hot.push(mk('guoman-1', '分类国漫', '国产动漫', 5));
  hot.push(mk('doc-1', '分类纪录片', '纪录片', 6));
  f.state.S.hot = hot;
  f.state.S.hotCategoryOrder = null;
  f.ctx.renderHomeExtras();
  let html = els['#home-hot'].innerHTML;
  assert.match(html, /最近热播/);
  assert.match(html, /12 部 · 来自在线源站最新聚合/);
  assert.equal((html.match(/class="card hot-card"/g) || []).length, 30);
  assert.match(html, /data-hot-row-track="main"/);
  assert.match(html, /data-hot-row-pager="main"/);
  for (const cat of ['电视剧', '电影', '综艺', '动漫', '国漫', '纪录片']) {
    assert.match(html, new RegExp(`data-hot-cat="${cat}"`));
    assert.match(html, new RegExp(`data-hot-row-pager="${cat}"`));
    assert.match(html, new RegExp(`data-hot-row-prev="${cat}"`));
    assert.match(html, new RegExp(`data-hot-row-next="${cat}"`));
  }
  assert.match(html, /分类综艺/);
  assert.match(html, /分类动漫/);
  assert.match(html, /分类国漫/);
  assert.match(html, /分类纪录片/);
  assert.ok(!html.includes('data-hot-cat-tab'));
  assert.ok(!html.includes('hot-cat-tabs'));
  const defaultOrder = ['电视剧', '电影', '综艺', '动漫', '国漫', '纪录片'];
  const positions = defaultOrder.map((cat) => html.indexOf(`data-hot-cat="${cat}"`));
  assert.ok(positions.every((pos, i) => pos > 0 && (i === 0 || pos > positions[i - 1])), JSON.stringify(positions));
  f.state.S.hotCategoryOrder = ['国漫', '不存在', '动漫', '电影', '电视剧', '综艺', '纪录片', '国漫'];
  assert.deepEqual(Array.from(f.ctx.hotCategoryOrder()), ['国漫', '动漫', '电影', '电视剧', '综艺', '纪录片']);
  f.ctx.renderHomeExtras();
  html = els['#home-hot'].innerHTML;
  assert.ok(html.indexOf('data-hot-cat="国漫"') < html.indexOf('data-hot-cat="动漫"'));
  assert.ok(html.indexOf('data-hot-cat="动漫"') < html.indexOf('data-hot-cat="电影"'));
  f.state.S.hotCategoryOrder = ['电影', '电视剧', '综艺', '动漫', '国漫', '纪录片'];
  const adminHTML = f.ctx.homePanelHTML();
  assert.match(adminHTML, /首页分类/);
  assert.ok(adminHTML.indexOf('data-home-order-row="电影"') < adminHTML.indexOf('data-home-order-row="电视剧"'));
  assert.match(adminHTML, /data-home-order-up="电影"[^>]*disabled/);
  assert.match(adminHTML, /data-home-order-down="纪录片"[^>]*disabled/);
  assert.match(adminHTML, /id="home-order-save"/);
  assert.match(adminHTML, /id="home-order-reset"/);
  f.state.S.hotCategoryOrder = null;
  f.state.S._homeCfgLoaded = false;
  f.ctx.api = async (url) => { assert.equal(url, '/api/home/config'); return { categories: ['动漫', '电影', '电视剧', '综艺', '国漫', '纪录片'] }; };
  await f.ctx.loadHomeCategoryOrder();
  assert.deepEqual(Array.from(f.ctx.hotCategoryOrder()), ['动漫', '电影', '电视剧', '综艺', '国漫', '纪录片']);
  assert.equal(f.state.S._homeCfgLoaded, true);
  assert.equal(f.ctx.hotCategoryOf({ typeName: '国产动漫' }), '国漫');
  assert.equal(f.ctx.hotCategoryOf({ typeName: '国产动画' }), '国漫');
  assert.equal(f.ctx.hotCategoryOf({ typeName: '日韩动漫' }), '动漫');
  assert.equal(f.ctx.hotCategoryOf({ typeName: '欧美剧' }), '电视剧');
  assert.equal(f.ctx.hotCategoryOf({ typeName: '动作片' }), '电影');
  assert.equal(f.ctx.hotCategoryOf({ typeName: '大陆综艺' }), '综艺');
  assert.equal(f.ctx.hotCategoryOf({ typeName: '纪录片' }), '纪录片');
  assert.equal(f.ctx.hotCategoryOf({ genres: ['动漫'] }), '动漫');
  const css = sources['styles.css'];
  assert.match(css, /\.wrap\.home-wrap \{ padding-top:/);
  assert.match(css, /\.hot-row-pager \{/);
  assert.match(css, /\.hot-row-nav-btn \{/);
  assert.match(css, /\.hot-row-page \{/);
  assert.match(css, /\.home-order-list \{/);
  assert.match(css, /\.home-order-row \{/);
  assert.match(css, /--wrap-top:\s*clamp\(5px, 0\.65vw, 10px\)/);
  assert.match(css, /\.topbar-inner \{ padding: 6px var\(--pad-x\); \}/);
  assert.match(css, /\.searchbar \{ padding: 4px 4px 4px 43px;/);
  assert.match(sources['app.js'], /\/api\/home\/config/);
});

test('hot category paging follows visible card columns and syncs with swipe scrolling', () => {
  const f = frontend();
  const indicator = { textContent: '' }, prev = { disabled: true }, next = { disabled: true };
  const pager = { querySelector: (sel) => sel === '[data-hot-row-indicator]' ? indicator : sel === '[data-hot-row-prev]' ? prev : sel === '[data-hot-row-next]' ? next : null };
  const section = { querySelector: (sel) => sel === '.hot-row-pager' ? pager : null };
  const cards = Array.from({ length: 13 }, (_, i) => ({ offsetLeft: 4 + i * 210, offsetWidth: 200 }));
  const track = {
    dataset: { hotRowTrack: '电视剧' },
    querySelectorAll: (sel) => sel === '.card' ? cards : [],
    scrollWidth: 2728, clientWidth: 1258, scrollLeft: 0,
    closest: (sel) => sel === '.hot-cat-row' ? section : null,
  };
  const root = { querySelectorAll: (sel) => sel === '[data-hot-row-track]' ? [track] : [] };
  f.ctx.document.querySelector = (sel) => sel === '#home-hot' ? root : null;
  f.ctx.bindHotRowTracks(root);
  assert.equal(indicator.textContent, '1 / 3');
  assert.equal(prev.disabled, true);
  assert.equal(next.disabled, false);
  f.ctx.hotRowStep('电视剧', 1);
  assert.equal(track.scrollLeft, 1260);
  assert.equal(indicator.textContent, '2 / 3');
  assert.equal(prev.disabled, false);
  assert.equal(next.disabled, false);
  f.ctx.hotRowStep('电视剧', 1);
  assert.equal(track.scrollLeft, 1470);
  assert.equal(indicator.textContent, '3 / 3');
  assert.equal(next.disabled, true);
  f.ctx.hotRowStep('电视剧', 1);
  assert.equal(track.scrollLeft, 1470);
  track.scrollLeft = 0; track.onscroll();
  assert.equal(indicator.textContent, '1 / 3');
  track.scrollLeft = 1470; track.onscroll();
  assert.equal(indicator.textContent, '3 / 3');
  assert.equal(f.state.S.hotRowScroll['电视剧'], 1470);
  f.ctx.hotRowStep('电视剧', -1);
  assert.equal(track.scrollLeft, 1260);
  assert.equal(indicator.textContent, '2 / 3');
  const single = f.ctx.hotRowTrackInfo({ querySelectorAll: () => [{ offsetLeft: 4, offsetWidth: 200 }], scrollWidth: 208, clientWidth: 1258, scrollLeft: 0 });
  assert.equal(single.pages, 1);
  assert.equal(single.starts[0], 0);
  const many = f.ctx.hotRowTrackInfo({ querySelectorAll: () => cards.slice(0, 7), scrollWidth: 4 + 7 * 210, clientWidth: 1258, scrollLeft: 0 });
  assert.equal(many.pages, 2);
  assert.deepEqual(Array.from(many.starts), [0, 216]);
});

test('search source rows expose safe source page links', () => {
  const f = frontend();
  const html = f.ctx.searchGroupHTML({
    key: 'g1', title: '测试剧', year: '2026', typeName: '剧集',
    sources: [{ siteKey: 's1', siteName: '源<A>', pageUrl: 'https://source.example/', year: '2026', typeName: '剧集', lineCount: 1, episodeCount: 2 }],
  }, 0);
  assert.match(html, /源&lt;A&gt;/);
  assert.match(html, /href="https:\/\/source\.example\/"[^>]*target="_blank" rel="noopener noreferrer"[^>]*>查看页面<\/a>/);
  assert.match(html, /data-open-one="0-0"/);
});

test('monitor page renders resource health and task status compactly', () => {
  const f = frontend();
  const data = {
    version: '1.5.69', serverTime: '2026-12-20T22:00:00+08:00', uptimeSec: 3661,
    cache: { segmentCache: { bytes: 4096, files: 8, limitMB: 128, enabled: true }, downloads: { total: 3, active: 1, done: 2, diskBytes: 2048 } },
    resources: {
      titles: 10, hotTitles: 20, sources: 30, enabledSources: 25, activeSources: 20, skills: 7,
      xptx: { healthySites: 5, enabledSites: 6, searchableSites: 5, attentionSites: 1, cmsSites: 4, jsSites: 2, nodeRuntime: true },
      live: { channels: 66, lines: 170, epgPrograms: 100 },
      streams: { active: 1, limit: 64 }, downloads: { total: 3, active: 1, byStatus: { done: 2 } }, ai: { calls: 2, tokens: 300 },
    },
    sites: {
      total: 6, enabled: 6, searchable: 5, attentionCount: 1,
      attention: [{ key: 'k1', name: '站点<1>', skillName: 'skill', type: 1, pageUrl: 'https://example.com/', fails: 2, totalOk: 1, totalFail: 2, skipped: true, skipRemainSec: 300, lastFail: '2026-12-20T21:59:00+08:00' }],
    },
    tasks: {
      enabled: true, running: ['r1'],
      items: [
        { id: 'r1', name: '检查追更', description: '检查追更更新', enabled: true, intervalMin: 60, lastRunAt: '2026-12-20T21:55:00+08:00', lastOk: true, lastMessage: '完成', runs: 2, running: true, nextRunAt: '2026-12-20T22:00:00+08:00' },
        { id: 'r2', name: '自动备份', enabled: false, intervalMin: 1440 },
      ],
    },
    recentDownloads: [{ id: 'd1', titleName: '影片', episodeName: '第1集', status: 'running', kind: 'hls', progress: 50, auto: true }],
  };
  const html = f.ctx.fxMonitorBodyHTML(data);
  assert.match(html, /XPTX 源站/);
  assert.match(html, /5\/6/);
  assert.match(html, /站点&lt;1&gt;/);
  assert.ok(!html.includes('<1>'));
  assert.match(html, /href="https:\/\/example\.com\/"[^>]*target="_blank" rel="noopener noreferrer">查看页面<\/a>/);
  assert.match(html, /data-monitor-task-run="r1"[^>]*disabled/);
  assert.match(html, /检查追更/);
  assert.match(html, /运行中/);
  assert.match(html, /已停用/);
  assert.match(html, /缓存管理/);
  assert.match(html, /data-monitor-clear-cache="segments"/);
  assert.match(html, /data-monitor-clear-cache="downloads"/);
  assert.match(html, /缓存与下载任务/);
  assert.match(html, /自动缓存/);
  assert.match(html, /4\.0 KB/);
  assert.equal(f.ctx.fxMonitorInterval(60), '1 小时');
  assert.equal(f.ctx.fxMonitorInterval(90), '90 分钟');
  assert.equal(f.ctx.fxMonitorInterval(1440), '1 天');
  assert.match(f.ctx.fxMonitorUptime(3661), /1 小时 1 分/);
  const head = f.ctx.headerHTML('monitor');
  assert.match(head, /href="\/#\/monitor" class="nav-link active" aria-current="page"/);
  assert.match(head, /监控/);
  assert.equal(f.ctx.showMonitor !== undefined, true);
  const css = sources['styles.css'];
  assert.match(css, /\.monitor-stat-grid \{/);
  assert.match(css, /\.monitor-stat \{/);
  assert.match(css, /\.monitor-site-row, \.monitor-task-row, \.monitor-dl-row \{/);
  assert.match(css, /\.monitor-dot\.ok \{/);
  assert.match(sources['app.js'], /if \(h === 'monitor' && typeof showMonitor === 'function'\)/);
});

test('cache UI helpers render episode states, summary and management actions', () => {
  const f = frontend();
  const episodes = [{ name: '第01集' }, { name: '第02集' }, { name: '第03集' }, { name: '第04集' }];
  const tasks = [
    { id: 'd1', sourceId: 's1', episodeIndex: 0, status: 'done', updatedAt: '2026-12-20T10:00:00Z' },
    { id: 'd2', sourceId: 's1', episodeIndex: 1, status: 'running', doneSegments: 1, totalSegments: 4, updatedAt: '2026-12-20T10:01:00Z' },
    { id: 'd3', sourceId: 's1', episodeIndex: 2, status: 'error', error: '解析失败<bad>', updatedAt: '2026-12-20T10:02:00Z' },
  ];
  const rows = f.ctx.fxCacheEpisodesHTML(episodes, tasks, 's1', 3);
  assert.match(rows, /value="0"[^>]*disabled/);
  assert.match(rows, /第01集[\s\S]*?已缓存/);
  assert.match(rows, /value="1"[^>]*disabled/);
  assert.match(rows, /缓存中 25%/);
  assert.match(rows, /失败/);
  assert.match(rows, /title="解析失败&lt;bad&gt;"/);
  assert.ok(!/value="2"[^>]*disabled/.test(rows));
  assert.match(rows, /value="3" checked/);
  const emptyRows = f.ctx.fxCacheEpisodesHTML([], [], 's1', 0);
  assert.match(emptyRows, /正片/);
  const sum = f.ctx.fxCacheSummaryHTML({ segmentCache: { bytes: 1024, limitMB: 128, enabled: true }, downloads: { done: 2, active: 1, diskBytes: 2048 } });
  assert.match(sum, /已缓存视频 <b>2<\/b> 集 · 2\.0 KB/);
  assert.match(sum, /进行中 <b>1<\/b> 个任务/);
  assert.match(sum, /边播分片缓存 <b>1\.0 KB \/ 128 MB<\/b>/);
  const off = f.ctx.fxCacheSummaryHTML({ segmentCache: { bytes: 0, limitMB: 0, enabled: false }, downloads: {} });
  assert.match(off, /边播分片缓存 <b>已关闭<\/b>/);
  const ops = f.ctx.fxOpsPanelHTML({ logs: { lines: [] }, downloads: { items: [], maxConcurrent: 2 }, cache: { segmentCache: { bytes: 0, limitMB: 128, enabled: true }, downloads: { done: 1, active: 0, diskBytes: 1024 } } });
  assert.match(ops, /缓存与下载任务/);
  assert.match(ops, /data-fx-admin="cache-clear-segments"/);
  assert.match(ops, /data-fx-admin="cache-clear-downloads"/);
  assert.match(ops, /已缓存视频 <b>1<\/b> 集/);
  const css = sources['styles.css'];
  assert.match(css, /\.fx-cache-ep-list \{/);
  assert.match(css, /\.fx-cache-ep\.locked \{/);
  assert.match(css, /\.monitor-cache-actions \{/);
  assert.match(sources['features.js'], /episodeIndexes: chosen/);
  assert.match(sources['features.js'], /id="fx-p-dl"[^>]*>缓存<\/button>/);
  assert.match(sources['features.js'], /id="fx-btn-dl"[^>]*>缓存<\/button>/);
});

test('AI 找片 entry and chat modal are removed from the frontend', () => {
  const f = frontend();
  assert.equal(f.ctx.fxOpenAIChat, undefined);
  assert.ok(!sources['features.js'].includes('AI 找片'));
  assert.ok(!sources['features.js'].includes('/api/ai/ask'));
  assert.ok(!sources['app.js'].includes('AI 找片'));
  assert.ok(!sources['features.js'].includes('fx-ai-bar'));
});

test('playlist navigation, pages and home library section are fully removed from the UI', () => {
  const f = frontend();
  const html = f.ctx.headerHTML('home');
  assert.ok(!html.includes('/#/playlists'));
  assert.ok(!html.includes('片单'));
  assert.match(html, /href="\/#\/favorites"/);
  assert.match(html, /href="\/#\/live"/);
  assert.ok(!sources['app.js'].includes('片单'));
  assert.ok(!sources['features.js'].includes('片单'));
  assert.ok(!sources['features.js'].includes('/api/playlists'));
  assert.ok(!sources['styles.css'].includes('.fx-pl-'));
  assert.equal(f.ctx.showPlaylists, undefined);
  assert.equal(f.ctx.fxOpenPlaylistPicker, undefined);
  // Legacy playlist hashes fall back to home instead of exposing a removed page.
  f.ctx.location.hash = '#/playlists';
  let homeShown = 0;
  f.ctx.showHome = () => { homeShown++; };
  f.ctx.route();
  assert.equal(homeShown, 1);
});

test('admin feature switches hide the removed playlist module', () => {
  const f = frontend();
  const panel = f.ctx.fxFeaturesPanelHTML({
    features: { ai: true, favorites: true, playlists: true },
    defs: [
      { key: 'favorites', group: 'content', label: '收藏', desc: '收藏', default: true },
      { key: 'playlists', group: 'content', label: '自建片单', desc: '片单', default: true },
      { key: 'follows', group: 'content', label: '追更', desc: '追更', default: true },
    ],
    groups: [{ id: 'content', label: '内容与播放' }],
  });
  assert.match(panel, /data-fx-feature="favorites"/);
  assert.ok(!panel.includes('自建片单'));
  assert.ok(!panel.includes('data-fx-feature="playlists"'));
});

test('top bar is centered with icon tabs, aria-current and feature hiding', () => {
  const f = frontend();
  const html = f.ctx.headerHTML('live');
  assert.match(html, /class="topbar-core"/);
  assert.match(html, /aria-label="主导航"/);
  assert.match(html, /<a href="\/#\/live" class="nav-link active" aria-current="page">/);
  assert.match(html, /class="nav-ico"/);
  assert.match(html, /<span class="nav-label">直播<\/span>/);
  assert.match(html, /<span class="brand-text">QQTV<\/span>/);
  const css = sources['styles.css'];
  const core = css.match(/\.topbar-core \{[^}]*\}/);
  assert.ok(core, 'missing centered topbar core');
  assert.match(core[0], /justify-content:\s*center/);
  assert.match(core[0], /margin:\s*0 auto/);
  assert.match(core[0], /max-width:\s*1180px/);
  assert.match(css, /\.nav-ico \{/);
  assert.match(css, /@media \(max-width: 720px\) \{[\s\S]*?\.topbar-core \{ flex-wrap: wrap; justify-content: center;/);
  assert.match(sources['app.js'], /role="tablist"/);
  f.state.FX.features = { live: false };
  const off = f.ctx.headerHTML('home');
  assert.ok(!off.includes('href="/#/live"'));
  assert.match(off, /aria-current="page"/);
});

test('history page exposes filters and search controls without losing row helpers', async () => {
  const f = frontend();
  f.ctx.location.hash = '#/history';
  f.state.S.histFilter = 'continue';
  f.ctx.api = async (url) => url.startsWith('/api/history') ? { items: [{ titleId: 'a', title: '三体', episodeName: '第 2 集', completed: false, positionSec: 30, durationSec: 100, updatedAt: new Date().toISOString() }] } : {};
  await f.ctx.showHistory();
  assert.match(f.app.innerHTML, /class="fx-controlbar"/);
  assert.match(f.app.innerHTML, /role="tablist" aria-label="历史筛选"/);
  assert.match(f.app.innerHTML, /data-hist-filter="continue"/);
  assert.match(f.app.innerHTML, /aria-selected="true"[^>]*data-hist-filter="continue"/);
  assert.match(f.app.innerHTML, /id="hist-q"/);
  assert.equal(f.ctx.historyMatchesQuery({ title: '三体', episodeName: '第 2 集' }, '三体'), true);
  assert.equal(f.ctx.historyMatchesQuery({ title: '三体', episodeName: '第 2 集' }, '第 2'), true);
  assert.equal(f.ctx.historyMatchesQuery({ title: '三体' }, '流浪'), false);
});

test('SW install atomically validates versioned shell and index references', async () => {
  const w = worker(); await install(w);
  assert.equal(w.stores.get(w.state.CACHE).size, w.state.SHELL.length);
  for (const item of w.state.SHELL.slice(1)) assert.ok(sources['index.html'].includes('"' + item + '"'), item);
  assert.equal(w.state.CACHE, 'qqtv-shell-v83'); assert.equal(w.skipWaiting, 1); assert.equal(w.claims, 0);
  assert.ok(w.state.SHELL.includes('/vendor/hls-1.6.13.min.js?v=83'));
  for (const match of sources['index.html'].matchAll(/(?:src|href)="([^"]+)"/g)) assert.ok(match[1].endsWith('?v=83'), match[1]);
  for (const invalid of ['http', 'version', 'script', 'vendor']) {
    const bad = worker();
    bad.ctx.fetch = async (url) => {
      if (url === '/') return invalid === 'http' ? new Response('error', { status: 500 }) : html(invalid === 'version' ? '16' : undefined);
      return (invalid === 'script' && url.startsWith('/app.js') || invalid === 'vendor' && url.startsWith('/vendor/')) ? html() : asset(url);
    };
    await assert.rejects(bad.dispatch('install').done, /Invalid QQTV shell/);
    assert.equal(bad.puts, 0);
    assert.equal(bad.skipWaiting, 0);
  }
});

test('SW navigation: cache only successful matching HTML, never error or other-release pages', async () => {
  const w = worker(); await install(w);
  const before = w.puts;
  for (const response of [new Response('error', { status: 500 }), html('16'),
    new Response('<html>error</html>', { headers: { 'Content-Type': 'text/html' } }),
    new Response('not-html', { headers: { 'Content-Type': 'application/json' } })]) {
    w.ctx.fetch = async () => response;
    const event = w.dispatch('fetch', w.request('/admin')); assert.equal(event.lifetimes.length, 1);
    assert.match(await (await event.response).text(), /qqtv-shell/); await event.done;
  }
  assert.equal(w.puts, before);
  w.ctx.fetch = async () => html('83', 'updated');
  const event = w.dispatch('fetch', w.request('/admin'));
  assert.match(await (await event.response).text(), /updated/); await event.done;
  const cached = await (await w.caches.open(w.state.CACHE)).match('/'); assert.match(await cached.text(), /updated/);
  assert.equal(w.puts, before + 1);
});

test('SW offline navigation/assets stay available and cached scripts are never background-replaced', async () => {
  const w = worker(); await install(w); let network = 0;
  w.ctx.fetch = async () => { network++; throw new Error('Offline'); };
  const nav = w.dispatch('fetch', w.request('/admin')); assert.equal((await nav.response).status, 200); await nav.done;
  const script = w.dispatch('fetch', w.request('/app.js?v=83', 'cors'));
  assert.equal(await (await script.response).text(), 'asset'); await script.done; assert.equal(network, 1);
  w.ctx.fetch = async () => { network++; return asset('/app.js', 'new-script'); };
  const again = w.dispatch('fetch', w.request('/app.js?v=83', 'cors'));
  assert.equal(await (await again.response).text(), 'asset'); await again.done; assert.equal(network, 1);
  const vendor = w.dispatch('fetch', w.request('/vendor/hls-1.6.13.min.js?v=83', 'cors'));
  assert.equal(await (await vendor.response).text(), 'asset'); await vendor.done; assert.equal(network, 1);
  const empty = worker(); const miss = empty.dispatch('fetch', empty.request());
  assert.equal((await miss.response).status, 503); await miss.done;
});

test('SW cache misses reject error/script-HTML responses and protect asynchronous writes', async () => {
  const w = worker();
  for (const url of ['/features.js?v=83', '/vendor/hls-1.6.13.min.js?v=83']) {
    for (const response of [new Response('error', { status: 404 }), html()]) {
      w.ctx.fetch = async () => response;
      const event = w.dispatch('fetch', w.request(url, 'cors'));
      assert.ok((await event.response).status >= 400); await event.done; assert.equal(w.puts, 0);
    }
  }
  w.ctx.fetch = async () => asset('/features.js', 'safe');
  const event = w.dispatch('fetch', w.request('/features.js?v=83', 'cors'));
  assert.equal(event.lifetimes.length, 1); assert.equal(await (await event.response).text(), 'safe'); await event.done;
  assert.equal(w.puts, 1);
});

test('Live startup waits for auth and installs feature handlers before routing', () => {
  assert.ok(!sources['app.js'].trimEnd().endsWith('route();'));
  const featureBoot = sources['features.js'].slice(sources['features.js'].indexOf('window.showLive = showLive;'));
  assert.ok(featureBoot.indexOf("fxSetAuthBlocked(true);") >= 0);
  assert.ok(featureBoot.indexOf("fxBootAuth('boot');") > featureBoot.indexOf("window.showLive = showLive;"));
  assert.ok(!/\nroute\(\);\s*\nfxPwaInit/.test(featureBoot));
  assert.ok(sources['app.js'].includes("window.fxAuthBlocked === true"));
});

test('Live loading ignores responses after leaving or replacing the page', async () => {
  const f = frontend(), pending = deferred(), body = element();
  body.isConnected = true;
  f.elements.set('fx-live-body', body);
  f.ctx.$ = (selector) => f.elements.get(selector.replace(/^#/, '')) || null;
  f.ctx.api = () => pending.promise;
  const run = f.ctx.fxLoadLive();
  body.isConnected = false;
  f.elements.set('fx-live-body', element());
  pending.resolve({ total: 12, groups: [] });
  await run;
  assert.equal(f.state.FX.live, null);
});

test('Live play ignores superseded clicks and navigation away', async () => {
  const f = frontend(), pending = [], opened = [], body = element();
  body.isConnected = true;
  f.elements.set('fx-live-body', body);
  f.ctx.$ = (selector) => f.elements.get(selector.replace(/^#/, '')) || null;
  f.ctx.api = () => { const p = deferred(); pending.push(p); return p.promise; };
  f.ctx.openPlayer = (opts) => opened.push(opts.titleName);
  const one = f.ctx.fxPlayLive({ id: 'one', name: 'first' });
  const two = f.ctx.fxPlayLive({ id: 'two', name: 'second' });
  pending[1].resolve({ playUrl: '/g/two/start', kind: 'hls' }); await two;
  pending[0].resolve({ playUrl: '/g/one/start', kind: 'hls' }); await one;
  assert.deepEqual(opened, ['second']);
  const three = f.ctx.fxPlayLive({ id: 'three', name: 'third' });
  body.isConnected = false;
  pending[2].resolve({ playUrl: '/g/three/start', kind: 'hls' }); await three;
  assert.deepEqual(opened, ['second']);
});

test('Live refresh reloads source files before fetching channels and reports errors', async () => {
  const f = frontend(), refresh = element(), body = element(), calls = [];
  refresh.isConnected = true; body.isConnected = true;
  f.elements.set('fx-live-refresh', refresh); f.elements.set('fx-live-body', body);
  f.ctx.$ = (selector) => f.elements.get(selector.replace(/^#/, '')) || null;
  f.ctx.headerHTML = () => ''; f.ctx.closePlayerIfOpen = () => {}; f.ctx.fxRenderLive = () => {};
  f.ctx.api = async (url, opts) => { calls.push([url, opts]); return url.endsWith('reload') ? { ok: true } : { total: 12, groups: [] }; };
  await f.ctx.showLive(); calls.length = 0;
  await refresh.onclick();
  assert.deepEqual(calls.map(([url]) => url), ['/api/skills/reload', '/api/live/channels']);
  assert.equal(calls[0][1].method, 'POST'); assert.equal(refresh.disabled, false);
  f.ctx.api = async () => ({ error: 'upstream unavailable' });
  await refresh.onclick(); assert.match(f.notices[0], /刷新失败/); assert.equal(refresh.disabled, false);
});

test('SW leaves APIs, upstream media, other origins and non-GET requests alone', () => {
  const w = worker();
  for (const request of [w.request('/api/search'), w.request('/g/media'), w.request('https://other.test/app.js?v=83', 'cors'),
    w.request('/', 'navigate', 'POST'), w.request('/unversioned.js', 'cors')]) {
    const event = w.dispatch('fetch', request); assert.equal(event.response, undefined); assert.equal(event.lifetimes.length, 0);
  }
});

test('SW activation cleans obsolete QQTV shells, claims clients and reloads outdated pages', async () => {
  const w = worker();
  await w.caches.open('qqtv-shell-v12'); await w.caches.open(w.state.CACHE); await w.caches.open('another-app');
  await w.dispatch('activate').done;
  assert.equal(w.stores.has('qqtv-shell-v12'), false); assert.equal(w.stores.has('another-app'), true);
  assert.equal(w.stores.has(w.state.CACHE), true); assert.equal(w.claims, 1); assert.equal(w.navigations, 1);
  const fresh = worker();
  await fresh.caches.open(fresh.state.CACHE);
  await fresh.dispatch('activate').done;
  assert.equal(fresh.claims, 1); assert.equal(fresh.navigations, 0);
});

test('Responsive layout fills the viewport across desktop, iPad and phone widths', () => {
  const css = sources['styles.css'];
  assert.match(css, /--pad-x:\s*max\(clamp\(14px, 2\.5vw \+ 4px, 48px\), env\(safe-area-inset-left, 0px\), env\(safe-area-inset-right, 0px\)\)/);
  for (const selector of ['.topbar-inner', '.wrap']) {
    const block = css.match(new RegExp('\\n' + selector.replace('.', '\\.') + ' \\{[^}]+\\}'));
    assert.ok(block, selector);
    assert.match(block[0], /width:\s*100%/);
    assert.match(block[0], /padding[^;]*var\(--pad-x\)/);
    assert.doesNotMatch(block[0], /max-width:\s*1320px|margin:\s*0 auto/);
  }
  assert.ok(!css.includes('max-width: 1320px') && !css.includes('max-width: 940px'));
  assert.match(css, /\.hero h1 \{[^}]*font-size:\s*clamp\(/);
  assert.match(css, /\.grid \{[^}]*grid-template-columns:\s*repeat\(auto-fill, minmax\(min\(100%, clamp\(150px, 15\.5vw, 264px\)\), 1fr\)\)/);
  assert.match(css, /\.row-scroll \.card \{[^}]*flex:\s*0 0 calc\(\(100% - \(var\(--row-cols\) - 1\) \* var\(--row-gap\)\) \/ var\(--row-cols\)\)/);
  for (const cols of ['@media (min-width: 1700px)', '@media (min-width: 2950px)', '@media (max-width: 1180px)', '@media (max-width: 900px)', '@media (max-width: 678px)', '@media (max-width: 505px)', '@media (max-width: 360px)']) {
    assert.ok(css.includes(cols), cols);
  }
  assert.ok(!/\.row-scroll \.card[^{]*\{[^}]*flex-basis:\s*\d+px/.test(css));
  assert.match(css, /\.detail-hero \{[^}]*grid-template-columns:\s*clamp\(180px, 18vw, 300px\) minmax\(0, 1fr\)/);
  assert.match(css, /\.src-list \{[^}]*grid-template-columns:\s*repeat\(auto-fill, minmax\(min\(100%, 520px\), 1fr\)\)/);
  assert.match(css, /\.hist-cards \{[^}]*minmax\(min\(100%, 430px\), 1fr\)/);
  assert.match(css, /\.hist-card \{[^}]*min-width:\s*0/);
  assert.match(css, /\.admin-layout \{[^}]*clamp\(210px, 18vw, 264px\) minmax\(0, 1fr\)/);
  assert.match(css, /\.admin-layout \{ grid-template-columns: minmax\(0, 1fr\); gap: 14px; \}/);
  assert.match(css, /\.admin-mobile-nav \{ display: none; \}/);
  assert.match(css, /\.admin-nav \{ display: none; \}/);
  assert.match(css, /\.admin-mobile-nav \{[^}]*flex-direction: column/);
  assert.match(css, /\.admin-mobile-nav \{[^}]*display: flex/);
  assert.match(css, /\.fx-live-grid \{[^}]*minmax\(min\(100%, clamp\(248px, 19vw, 318px\)\), 1fr\)/);
  assert.match(css, /\.fx-card-grid \{[^}]*minmax\(min\(100%, clamp\(150px, 13vw, 205px\)\), 1fr\)/);
});

test('Mobile and iPad layout keeps safe areas, dynamic viewport and 16px form controls', () => {
  const css = sources['styles.css'];
  const tail = css.slice(css.indexOf('full-screen responsive refinement'));
  assert.ok(tail.length > 0);
  assert.match(tail, /@media \(max-width: 720px\)/);
  assert.match(tail, /\.input, textarea\.input, select,[\s\S]*?font-size:\s*16px;/);
  assert.match(tail, /\.fx-sub-line \.fx-sub-input \{ flex-basis: 100%; \}/);
  assert.match(css, /\.player \{[^}]*height:\s*100vh;\s*height:\s*100dvh;/);
  assert.match(css, /\.fx-modal \{[^}]*max-height:\s*calc\(100dvh - 36px\)/);
  assert.match(css, /\.fx-overlay \{[^}]*env\(safe-area-inset-top/);
  assert.match(tail, /\.ep-panel \{[^}]*env\(safe-area-inset-left/);
  assert.match(tail, /\.player-top \{[^}]*env\(safe-area-inset-left/);
  assert.match(css, /@media \(max-width: 700px\) \{\s*\.fx-tv-tips \{ grid-template-columns: 1fr; \}/);
});

test('CSP-safe images use delegated error fallback once and hide failed channel logos', () => {
  const f = frontend();
  const html = f.ctx.coverImgHTML('https://bad.example/poster.jpg');
  assert.match(html, /data-fb="/);
  assert.ok(!/\sonerror\s*=/i.test(html));
  assert.ok(!/\sonerror\s*=\s*["']/i.test(sources['app.js']));
  assert.ok(!/\sonerror\s*=\s*["']/i.test(sources['features.js']));
  assert.ok(sources['features.js'].includes('data-hide-on-error="1"'));
  const listener = (f.ctx.document.listeners.get('error') || []).find((entry) => entry.opts === true || (entry.opts && entry.opts.capture));
  assert.ok(listener, 'delegated capture error listener must be registered');
  const img = { tagName: 'IMG', dataset: { fb: 'data:image/png;base64,fallback' }, style: {}, src: 'https://bad.example/poster.jpg' };
  listener.fn({ target: img });
  assert.equal(img.src, 'data:image/png;base64,fallback');
  assert.equal(img.dataset.fbApplied, '1');
  listener.fn({ target: img });
  assert.equal(img.src, 'data:image/png;base64,fallback');
  const logo = { tagName: 'IMG', dataset: { hideOnError: '1' }, style: {}, src: 'https://bad.example/logo.png' };
  listener.fn({ target: logo });
  assert.equal(logo.style.display, 'none');
  const other = { tagName: 'DIV', dataset: { fb: 'x' }, style: {} };
  listener.fn({ target: other });
  assert.equal(other.style.display, undefined);
});

test('stale detail, history and admin loads cannot overwrite the current route', async () => {
  const f = frontend();
  f.ctx.location.hash = '#/t/t1';
  f.state.S.title = null;
  let detailRenders = 0;
  f.ctx.renderDetail = () => { detailRenders++; f.app.innerHTML = 'LATE-DETAIL'; };
  const pending = deferred();
  let apiCalls = 0;
  f.ctx.api = () => { apiCalls++; return pending.promise; };
  const load = f.ctx.loadDetail('t1', {});
  f.ctx.location.hash = '#/history';
  f.app.innerHTML = 'CURRENT';
  pending.resolve({ title: { id: 't1', title: 'T1', dynamic: false }, sources: [] });
  await load;
  await flush();
  assert.equal(detailRenders, 0);
  assert.equal(f.state.S.title, null);
  assert.equal(f.app.innerHTML, 'CURRENT');

  const f2 = frontend();
  f2.ctx.location.hash = '#/history';
  let histRenders = 0;
  f2.state.S.history = [];
  const pendingHist = deferred();
  f2.ctx.api = () => pendingHist.promise;
  const hist = f2.ctx.showHistory();
  f2.app.innerHTML = 'LEFT-HISTORY';
  f2.ctx.location.hash = '#/t/other';
  pendingHist.resolve({ items: [{ titleId: 'x', title: 'X' }] });
  await hist;
  await flush();
  assert.equal(f2.app.innerHTML, 'LEFT-HISTORY');
  assert.deepEqual(f2.state.S.history, []);
  assert.equal(histRenders, 0);

  const f3 = frontend();
  f3.ctx.location.pathname = '/admin';
  f3.ctx.location.hash = '';
  let adminRenders = 0;
  f3.ctx.renderAdmin = () => { adminRenders++; f3.app.innerHTML = 'LATE-ADMIN'; };
  const pendingAdmin = deferred();
  f3.ctx.api = () => pendingAdmin.promise;
  const admin = f3.ctx.showAdmin();
  f3.app.innerHTML = 'LEFT-ADMIN';
  f3.ctx.location.pathname = '/';
  f3.ctx.location.hash = '#/';
  pendingAdmin.resolve({});
  await admin;
  await flush();
  assert.equal(adminRenders, 0);
  assert.equal(f3.app.innerHTML, 'LEFT-ADMIN');
});

test('admin renders immediately and fills slow XPTX status asynchronously', async () => {
  const f = frontend(), xp = deferred(), calls = [];
  let renders = 0;
  f.ctx.location.pathname = '/admin';
  f.ctx.location.hash = '';
  f.ctx.renderAdmin = () => { renders++; f.app.innerHTML = 'ADMIN ' + (f.state.S.xptx ? 'with-xptx' : 'loading'); };
  f.ctx.api = async (url) => {
    calls.push(url);
    if (url === '/api/xptx/status') return xp.promise;
    if (url === '/api/ai/config') return { configured: false };
    if (url === '/api/skills') return { skills: [] };
    if (url === '/api/health') return { ok: true };
    return {};
  };
  const p = f.ctx.showAdmin();
  await flush();
  assert.equal(renders, 1);
  assert.equal(f.state.S.xptxLoading, true);
  assert.match(f.app.innerHTML, /ADMIN loading/);
  assert.ok(calls.includes('/api/xptx/status'));
  xp.resolve({ jsRuntime: true, activeSites: 5, skills: [] });
  await p;
  await flush();
  assert.equal(renders, 2);
  assert.equal(f.state.S.xptxLoading, false);
  assert.equal(f.state.S.xptx.activeSites, 5);
  assert.match(f.app.innerHTML, /ADMIN with-xptx/);
  f.state.S.xptx = null; f.state.S.xptxLoading = true;
  assert.match(f.ctx.xptxPanelHTML(), /正在检测 JS 运行时与源站状态/);
});

test('stale detail refresh and auto-compare timers stop after navigating away', async () => {
  const f = frontend();
  f.ctx.location.hash = '#/t/t2';
  let detailCalls = 0, renders = 0, compares = 0;
  let pendingRefresh = null;
  f.ctx.renderDetail = () => { renders++; };
  f.ctx.autoCompareTitle = () => { compares++; };
  f.ctx.api = () => {
    detailCalls++;
    if (detailCalls === 1) return Promise.resolve({ title: { id: 't2', title: 'T2', dynamic: true }, sources: [], refreshPending: true });
    pendingRefresh = deferred();
    return pendingRefresh.promise;
  };
  await f.ctx.loadDetail('t2', {});
  await flush();
  assert.equal(renders, 1);
  f.ctx.location.hash = '#/search/other';
  f.app.innerHTML = 'NAVIGATED';
  f.time.advance(2600);
  await flush();
  assert.equal(detailCalls, 1);
  assert.equal(compares, 0);
  assert.equal(renders, 1);
  assert.equal(f.app.innerHTML, 'NAVIGATED');
  assert.equal(pendingRefresh, null);
});

test('fxModal traps Tab, closes on Escape, restores focus and removes its listener', () => {
  const f = frontend();
  let focused = 0, closed = 0;
  const previous = { isConnected: true, focus() { focused++; } };
  f.ctx.document.activeElement = previous;
  const wrap = f.ctx.fxModal('test-modal', '<button>确定</button>', () => { closed++; });
  assert.equal(wrap.isConnected, true);
  assert.match(wrap.innerHTML, /role="dialog"/);
  assert.match(wrap.innerHTML, /aria-modal="true"/);
  assert.match(wrap.innerHTML, /tabindex="-1"/);
  const listeners = (f.ctx.document.listeners.get('keydown') || []).filter((entry) => entry.opts === true || (entry.opts && entry.opts.capture));
  assert.equal(listeners.length, 1);
  let tabPrevented = false;
  listeners[0].fn({ key: 'Tab', shiftKey: false, preventDefault() { tabPrevented = true; } });
  assert.equal(tabPrevented, true);
  let prevented = false, stopped = false, immediate = false;
  listeners[0].fn({ key: 'Escape', preventDefault() { prevented = true; }, stopPropagation() { stopped = true; }, stopImmediatePropagation() { immediate = true; } });
  assert.equal(prevented, true);
  assert.equal(stopped, true);
  assert.equal(immediate, true);
  assert.equal(closed, 1);
  assert.equal(focused, 1);
  assert.equal(wrap.isConnected, false);
  assert.equal(f.elements.has('test-modal'), false);
  const remaining = (f.ctx.document.listeners.get('keydown') || []).filter((entry) => entry.fn === listeners[0].fn);
  assert.equal(remaining.length, 0);
});

test('PWA manifest, shortcuts and index links are release-versioned', () => {
  const manifest = JSON.parse(fs.readFileSync(path.join(root, 'web', 'manifest.webmanifest'), 'utf8'));
  assert.equal(manifest.id, '/');
  assert.equal(manifest.lang, 'zh-CN');
  assert.equal(manifest.dir, 'ltr');
  assert.equal(manifest.start_url, '/');
  assert.equal(manifest.scope, '/');
  assert.equal(manifest.display, 'standalone');
  assert.ok(Array.isArray(manifest.display_override) && manifest.display_override.includes('standalone'));
  assert.equal(manifest.icons.length, 4);
  for (const icon of manifest.icons) assert.match(icon.src, /^\/icons\/(?:icon-(?:192|512)|icon-maskable-(?:192|512))\.png\?v=83$/);
  assert.equal(manifest.icons.filter((icon) => icon.purpose === 'maskable').length, 2);
  assert.ok(manifest.icons.some((icon) => icon.purpose === 'any' && icon.sizes === '192x192'));
  assert.ok(manifest.icons.some((icon) => icon.purpose === 'any' && icon.sizes === '512x512'));
  assert.equal(manifest.shortcuts.length, 3);
  for (const shortcut of manifest.shortcuts) {
    assert.ok(shortcut.url === '/#/' || shortcut.url === '/#/history' || shortcut.url === '/admin', shortcut.url);
    assert.ok(Array.isArray(shortcut.icons) && shortcut.icons.length === 1);
    assert.match(shortcut.icons[0].src, /^\/icons\/icon-192\.png\?v=83$/);
  }
  assert.match(sources['index.html'], /name="application-name" content="QQTV"/);
  assert.match(sources['index.html'], /href="\/favicon\.ico\?v=83"/);
  assert.match(sources['index.html'], /href="\/icons\/icon-32\.png\?v=83"/);
  assert.match(sources['index.html'], /href="\/icons\/icon-180\.png\?v=83"/);
  assert.match(sources['index.html'], /href="\/icons\/icon-192\.png\?v=83"/);
  assert.match(sources['index.html'], /href="\/manifest\.webmanifest\?v=83"/);
  assert.match(sources['features.js'], /fx-sec-trustproxy/);
  assert.match(sources['features.js'], /trustProxy:\s*!!/);
});

test('PWA install helpers detect platform, standalone mode and secure context', () => {
  const f = frontend();
  const nav = f.ctx.navigator;
  const setUA = (ua, extra = {}) => {
    for (const key of ['standalone', 'serviceWorker', 'platform', 'maxTouchPoints']) delete nav[key];
    Object.assign(nav, { userAgent: ua, platform: 'test' }, extra);
  };
  f.ctx.isSecureContext = false;
  setUA('Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Version/17.0 Mobile/15E148 Safari/604.1');
  assert.equal(f.ctx.fxPwaPlatform(), 'ios');
  assert.equal(f.ctx.fxPwaStandalone(), false);
  assert.equal(f.ctx.fxPwaSecure(), false);
  let steps = f.ctx.fxPwaSteps();
  assert.ok(steps.some((s) => s.includes('添加到主屏幕')));
  assert.ok(steps.some((s) => s.includes('HTTP') && s.includes('离线缓存')));
  f.ctx.isSecureContext = true;
  steps = f.ctx.fxPwaSteps();
  assert.ok(!steps.some((s) => s.includes('HTTP')));
  assert.ok(f.ctx.fxPwaHelpText().includes('添加到主屏幕'));

  f.ctx.isSecureContext = false;
  setUA('Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 Chrome/126.0 Mobile Safari/537.36');
  assert.equal(f.ctx.fxPwaPlatform(), 'android');
  steps = f.ctx.fxPwaSteps();
  assert.ok(steps.some((s) => s.includes('Chrome 或 Edge')));
  assert.ok(steps.some((s) => s.includes('HTTPS')));
  f.state.FX.pwaPrompt = { prompt() {} };
  steps = f.ctx.fxPwaSteps();
  assert.ok(steps.some((s) => s.includes('点击下方或页面顶部的「安装 QQTV」')));
  f.state.FX.pwaPrompt = null;

  setUA('Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 MicroMessenger/8.0.40 Mobile Safari/537.36');
  assert.equal(f.ctx.fxPwaPlatform(), 'inapp');
  steps = f.ctx.fxPwaSteps();
  assert.ok(steps.some((s) => s.includes('在浏览器中打开')));
  assert.match(f.ctx.fxPwaHelpHTML(), /应用内浏览器/);

  setUA('Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/126.0 Safari/537.36', { platform: 'Win32' });
  assert.equal(f.ctx.fxPwaPlatform(), 'desktop');
  steps = f.ctx.fxPwaSteps();
  assert.ok(steps.some((s) => s.includes('地址栏右侧的安装图标')));
  assert.ok(steps.some((s) => s.includes('配置 HTTPS')));
  f.state.FX.pwaPrompt = { prompt() {} };
  assert.ok(f.ctx.fxPwaSteps().some((s) => s.includes('立即安装')));
  f.state.FX.pwaPrompt = null;
  assert.equal(f.ctx.fxPwaPlatformLabel('desktop'), '电脑浏览器');

  setUA('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Version/17.0 Safari/605.1.15', { platform: 'MacIntel', maxTouchPoints: 5 });
  assert.equal(f.ctx.fxPwaPlatform(), 'ios');

  setUA('Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/126.0');
  nav.standalone = true;
  assert.equal(f.ctx.fxPwaStandalone(), true);
  delete nav.standalone;
  f.ctx.matchMedia = (query) => ({ matches: query.includes('standalone'), addEventListener() {} });
  assert.equal(f.ctx.fxPwaStandalone(), true);
  delete f.ctx.matchMedia;
  f.ctx.document.referrer = 'android-app://com.example.qqtv';
  assert.equal(f.ctx.fxPwaStandalone(), true);
  f.ctx.document.referrer = '';
  assert.equal(f.ctx.fxPwaStandalone(), false);

  f.ctx.isSecureContext = undefined;
  f.ctx.location.protocol = 'https:';
  assert.equal(f.ctx.fxPwaSecure(), true);
  f.ctx.location.protocol = 'http:';
  f.ctx.location.hostname = 'localhost';
  assert.equal(f.ctx.fxPwaSecure(), true);
});

test('PWA install flow captures beforeinstallprompt, prompts install and opens safe help modal', async () => {
  const f = frontend();
  const nav = f.ctx.navigator;
  nav.userAgent = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/126.0';
  f.ctx.fxPwaInit();
  assert.equal(f.state.FX.pwaInit, true);
  let prevented = 0;
  const first = { preventDefault() { prevented++; }, prompt() {}, userChoice: Promise.resolve({ outcome: 'accepted' }) };
  f.emit('beforeinstallprompt', first);
  assert.equal(prevented, 1);
  assert.equal(f.state.FX.pwaPrompt, first);
  let prompted = 0;
  first.prompt = () => { prompted++; };
  assert.equal(await f.ctx.fxPwaInstallClick(), 'accepted');
  assert.equal(prompted, 1);
  assert.equal(f.state.FX.pwaPrompt, null);
  assert.match(f.notices[f.notices.length - 1], /正在安装/);

  f.emit('beforeinstallprompt', { preventDefault() {}, prompt() {}, userChoice: Promise.resolve({ outcome: 'dismissed' }) });
  assert.equal(await f.ctx.fxPwaInstallClick(), 'dismissed');
  assert.match(f.notices[f.notices.length - 1], /已取消安装/);

  f.emit('beforeinstallprompt', { preventDefault() {}, prompt() { throw new Error('blocked'); } });
  assert.equal(await f.ctx.fxPwaInstallClick(), 'error');
  assert.match(f.notices[f.notices.length - 1], /无法调起安装窗口/);

  assert.equal(f.state.FX.pwaPrompt, null);
  assert.equal(await f.ctx.fxPwaInstallClick(), 'help');
  const modal = f.elements.get('fx-pwa-modal');
  assert.ok(modal, 'help modal must open');
  assert.match(modal.innerHTML, /role="dialog"/);
  assert.match(modal.innerHTML, /aria-modal="true"/);
  assert.match(modal.innerHTML, /安装 QQTV 到设备/);
  assert.match(modal.innerHTML, /class="pwa-steps"/);
  assert.match(modal.innerHTML, /data-pwa-close/);
  assert.ok(!/\son\w+\s*=/i.test(modal.innerHTML));
  assert.ok(!/javascript:/i.test(modal.innerHTML));
  let preventedClose = 0;
  f.ctx.document.dispatch('click', {
    target: { closest: (sel) => sel === '[data-pwa-close]' ? {} : null },
    preventDefault() { preventedClose++; },
  });
  assert.equal(preventedClose, 1);
  assert.equal(f.elements.has('fx-pwa-modal'), false);

  nav.standalone = true;
  assert.equal(await f.ctx.fxPwaInstallClick(), 'standalone');
  assert.match(f.notices[f.notices.length - 1], /已作为 App 运行/);
  delete nav.standalone;

  f.emit('appinstalled', {});
  assert.equal(f.state.FX.pwaInstalled, true);
  assert.match(f.notices[f.notices.length - 1], /已安装到设备/);
});

test('PWA header entry, settings panel and live status stay synchronized', () => {
  const f = frontend();
  const nav = f.ctx.navigator;
  nav.userAgent = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/126.0';
  let header = f.ctx.fxHeaderHTMLWrap('home');
  assert.match(header, /data-pwa-install/);
  assert.match(header, /class="btn small pwa-install-btn"/);
  assert.match(header, /安装<span class="pwa-long"> App<\/span>/);
  assert.ok(!/\sonclick\s*=/i.test(header));
  nav.standalone = true;
  header = f.ctx.fxHeaderHTMLWrap('home');
  assert.ok(!header.includes('data-pwa-install'));
  delete nav.standalone;

  const overview = f.ctx.overviewPanelHTML();
  assert.match(overview, /id="pwa-panel"/);
  assert.match(overview, /data-pwa-mode/);
  assert.match(overview, /data-pwa-platform/);
  assert.match(overview, /data-pwa-secure/);
  assert.match(overview, /data-pwa-offline/);
  assert.match(overview, /data-pwa-help/);
  assert.match(overview, /data-pwa-install/);
  assert.ok(!/\son\w+\s*=/i.test(overview));

  const make = () => ({ textContent: '', hidden: false, removed: 0, remove() { this.removed++; } });
  const els = {
    '[data-pwa-mode]': make(), '[data-pwa-platform]': make(), '[data-pwa-secure]': make(),
    '[data-pwa-offline]': make(), '[data-pwa-help]': make(), '[data-pwa-action-label]': make(),
    '[data-pwa-panel-btn]': make(), '.pwa-install-btn': make(),
  };
  f.ctx.document.querySelectorAll = (sel) => els[sel] ? [els[sel]] : [];
  f.ctx.isSecureContext = true;
  nav.serviceWorker = { controller: {} };
  f.state.FX.pwaPrompt = { prompt() {} };
  f.ctx.fxPwaSyncUI();
  assert.equal(els['[data-pwa-mode]'].textContent, '浏览器标签页');
  assert.equal(els['[data-pwa-platform]'].textContent, '电脑浏览器');
  assert.equal(els['[data-pwa-secure]'].textContent, 'HTTPS / 本机安全上下文');
  assert.equal(els['[data-pwa-offline]'].textContent, '已缓存界面外壳');
  assert.equal(els['[data-pwa-action-label]'].textContent, '立即安装 QQTV');
  assert.equal(els['[data-pwa-panel-btn]'].hidden, false);
  assert.equal(els['.pwa-install-btn'].removed, 0);
  assert.match(els['[data-pwa-help]'].textContent, /浏览器已准备就绪/);

  nav.standalone = true;
  f.ctx.fxPwaSyncUI();
  assert.equal(els['[data-pwa-mode]'].textContent, '独立 App 窗口');
  assert.equal(els['[data-pwa-action-label]'].textContent, '已安装');
  assert.equal(els['[data-pwa-panel-btn]'].hidden, true);
  assert.equal(els['.pwa-install-btn'].removed, 1);
  assert.match(els['[data-pwa-help]'].textContent, /无需重复安装/);

  const css = sources['styles.css'];
  assert.match(css, /\.pwa-install-btn \{[^}]*flex:\s*none/);
  assert.match(css, /\.pwa-status-list \{[^}]*display:\s*flex/);
  assert.match(css, /\.pwa-steps li \{[^}]*line-height:\s*1\.65/);
  assert.match(css, /@media \(max-width: 720px\) \{\s*\.pwa-install-btn \{[^}]*\}\s*\.pwa-install-btn \.pwa-long \{ display: none; \}/);
});

test('icon controls use geometrically centered shapes instead of offset glyphs', () => {
  const css = sources['styles.css'];
  assert.match(css, /\.ico-x \{[^}]*position:\s*relative/);
  assert.match(css, /\.ico-x::before, \.ico-x::after \{[^}]*left:\s*50%;[^}]*top:\s*50%;[^}]*translate\(-50%, -50%\)/);
  assert.match(css, /\.ico-play \{[^}]*margin:\s*0/);
  assert.match(css, /\.ico-stop \{[^}]*width:\s*9px;[^}]*height:\s*9px/);
  assert.match(css, /\.ico-arrow\.up \{/);
  assert.match(css, /\.ico-arrow\.down \{/);
  assert.match(css, /background-position:\s*50% 50%/);
  assert.ok(!/\.brand-mark::after \{[^}]*margin-left:\s*[1-9]/.test(css));
  assert.ok(!/\.detail-cover-play svg \{[^}]*margin-left:\s*[1-9]/.test(css));
  assert.ok(!/\.fx-live-cw-play::before \{[^}]*margin-left:\s*[1-9]/.test(css));
  assert.ok(!/\.fx-fav-live-play::before \{[^}]*margin-left:\s*[1-9]/.test(css));
  assert.match(css, /\.icon-btn svg, \.icon-btn \.ico-chevron \{[^}]*display:\s*block/);
  assert.match(css, /\.back-link \.ico-svg \{[^}]*display:\s*block/);
  assert.match(css, /\.fx-off-ico i \{[^}]*width:\s*8px;[^}]*height:\s*28px/);
  assert.ok(!sources['app.js'].includes('>▶ 播放选中集<'));
  assert.ok(!sources['features.js'].includes('>×</button>'));
  assert.ok(!sources['features.js'].includes('■ 停止搜索'));
  assert.match(sources['app.js'], /<span class="ico-play" aria-hidden="true"><\/span>播放选中集/);
  assert.match(sources['app.js'], /<span class="ico-x" aria-hidden="true"><\/span><\/button>/);
  assert.match(sources['app.js'], /M151 81l18 15-18 15z/);
  assert.match(sources['app.js'], /M6\.8 5\.4v13\.2L17\.2 12z/);
  assert.match(sources['features.js'], /play: '<path d="M6\.8 5\.4v13\.2L17\.2 12z"\/>'/);
});

test('large cards show a translucent play button overlay on hover', () => {
  const css = sources['styles.css'];
  assert.match(css, /\.cover::before,\s*\.fx-pcard-cover::before,\s*\.fx-ch-stage::before \{/);
  assert.match(css, /\.cover::before,\s*\.fx-pcard-cover::before,\s*\.fx-ch-stage::before \{[^}]*background-color:\s*transparent/);
  assert.ok(!/\.cover::before,\s*\.fx-pcard-cover::before,\s*\.fx-ch-stage::before \{[^}]*background-color:\s*rgba\(15, 23, 42/.test(css));
  assert.match(css, /background-image:\s*url\("data:image\/svg\+xml,/);
  assert.match(css, /filter:\s*drop-shadow\(/);
  assert.match(css, /pointer-events:\s*none/);
  assert.match(css, /@media \(hover: hover\) and \(pointer: fine\) \{\s*\.card:hover \.cover::before,\s*\.fx-pcard:not\(\.missing\):hover \.fx-pcard-cover::before,\s*\.fx-ch-card:hover \.fx-ch-stage::before \{\s*opacity:\s*1;/);
  assert.match(css, /\.badge \{[^}]*background:\s*transparent/);
  assert.match(css, /\.badge\.ep-badge \{[^}]*background:\s*transparent/);
  assert.match(css, /\.sr-ep-badge \{[^}]*background:\s*transparent/);
  assert.match(css, /\.detail-cover-play \{[^}]*background:\s*transparent/);
});

test('performance CSS disables backdrop blur and reduces scroll paint cost', () => {
  const css = sources['styles.css'];
  assert.match(css, /body \{ background-attachment: scroll; \}/);
  assert.match(css, /\*\s*\{\s*-webkit-backdrop-filter:\s*none !important;\s*backdrop-filter:\s*none !important;\s*\}/);
  assert.match(css, /\.card \{ will-change: auto; \}/);
  assert.match(css, /\.card, \.fx-pcard, \.fx-ch-card, \.sr-group, \.fx-live-group \{ contain: layout paint style; \}/);
  assert.ok(!/content-visibility:\s*auto/.test(css));
  assert.match(css, /\.detail-hero::before \{ filter:\s*none;/);
  assert.match(css, /body \{ background: #f1f3f8; \}/);
  assert.match(css, /\.topbar \{ box-shadow: 0 1px 0 rgba\(60, 60, 67, 0\.08\); \}/);
  assert.match(css, /\.card:hover \{ transform: translateY\(-3px\); \}/);
  assert.match(css, /\.card:hover \.cover-img \{ transform: none; \}/);
});

test('reading font family and size preferences are validated, clamped and applied to the root', () => {
  const f = frontend();
  const root = f.ctx.document.documentElement;
  assert.equal(root.dataset.uiFont, 'default');
  assert.equal(root.style['--reader-size'], '16px');
  assert.equal(root.style['--type-scale'], '1');
  assert.equal(root.style['fontSize'], undefined);

  f.ctx.setPref('fontFamily', 'serif'); f.ctx.setPref('fontSize', 20); f.ctx.applyReadingPrefs();
  assert.equal(root.dataset.uiFont, 'serif');
  assert.equal(root.style['--reader-size'], '20px');
  assert.equal(root.style['--type-scale'], '1.25');
  assert.equal(f.ctx.fontFamily(), 'serif'); assert.equal(f.ctx.fontSize(), 20);
  assert.equal(f.ctx.fontFamilyLabel('serif'), '宋体 / 衬线');

  f.ctx.setPref('fontFamily', 'evil; background:url(x)'); f.ctx.setPref('fontSize', 99); f.ctx.applyReadingPrefs();
  assert.equal(root.dataset.uiFont, 'default'); assert.equal(f.ctx.fontFamily(), 'default');
  assert.equal(root.style['--reader-size'], '24px'); assert.equal(root.style['--type-scale'], '1.5');
  f.ctx.setPref('fontSize', 2); assert.equal(f.ctx.fontSize(), 14);
  f.ctx.setPref('fontSize', 'bad'); assert.equal(f.ctx.fontSize(), 16);
  f.ctx.setPref('fontSize', '19'); assert.equal(f.ctx.fontSize(), 19);
  f.ctx.setPref('fontSize', 0); assert.equal(f.ctx.fontSize(), 16);

  const options = f.ctx.fontFamilyOptions('kai');
  assert.deepEqual([...options.matchAll(/value="([^"]+)"/g)].map((match) => match[1]), ['default', 'sans', 'serif', 'kai', 'rounded']);
  assert.match(options, /value="kai" selected/);
  assert.ok(!/\son\w+\s*=/i.test(options));
});

test('reading settings panel renders safe controls and updates preview live', () => {
  const f = frontend();
  const root = f.ctx.document.documentElement;
  const panel = f.ctx.readingPanelHTML();
  assert.equal(f.ctx.baseAdminPanelHTML('reading'), panel);
  assert.match(panel, /<h3>字体与阅读<\/h3>/);
  assert.match(panel, /<select id="pref-font-family"[^>]*>[\s\S]*value="serif"\s*>宋体 \/ 衬线（书籍感）<\/option>/);
  assert.match(panel, /<input type="range" id="pref-font-size" min="14" max="24" step="1" value="16"/);
  assert.match(panel, /<output id="pref-font-size-val" for="pref-font-size">16px<\/output>/);
  assert.match(panel, /id="pref-font-dec"/);
  assert.match(panel, /id="pref-font-inc"/);
  assert.match(panel, /id="pref-reading-reset"/);
  for (const px of [14, 16, 18, 20, 22, 24]) assert.ok(panel.includes('data-font-size-preset="' + px + '"'), String(px));
  assert.match(panel, /class="reader-preview"/);
  assert.ok(!/\son(?:click|change|input)\s*=/i.test(panel));
  assert.ok(!/<style/i.test(panel) && !/javascript:/i.test(panel));

  const controls = {};
  for (const id of ['pref-font-family', 'pref-font-size', 'pref-font-size-val', 'pref-reading-current', 'pref-font-dec', 'pref-font-inc', 'pref-reading-reset']) {
    const el = element(); el.id = id; controls[id] = el; f.elements.set(id, el);
  }
  f.ctx.$ = (sel) => sel.startsWith('#') ? f.elements.get(sel.slice(1)) || null : null;
  f.state.S.adminTab = 'reading';
  f.ctx.renderAdmin();
  assert.match(f.app.innerHTML, /字体与阅读/);
  assert.equal(controls['pref-font-family'].value, 'default');
  assert.equal(controls['pref-font-size'].value, '16');
  assert.equal(controls['pref-font-size-val'].textContent, '16px');
  assert.match(controls['pref-reading-current'].textContent, /系统默认 · 16px/);

  controls['pref-font-family'].value = 'serif'; controls['pref-font-family'].onchange();
  assert.equal(root.dataset.uiFont, 'serif'); assert.equal(f.ctx.fontFamily(), 'serif');
  assert.match(controls['pref-reading-current'].textContent, /宋体 \/ 衬线 · 16px/);
  assert.match(f.notices[f.notices.length - 1], /宋体 \/ 衬线/);

  controls['pref-font-size'].value = '20'; controls['pref-font-size'].oninput();
  assert.equal(root.style['--reader-size'], '20px'); assert.equal(root.style['--type-scale'], '1.25');
  assert.equal(controls['pref-font-size-val'].textContent, '20px');
  assert.equal(f.ctx.fontSize(), 20);
  controls['pref-font-inc'].onclick(); assert.equal(f.ctx.fontSize(), 21); assert.equal(root.style['--reader-size'], '21px');
  controls['pref-font-dec'].onclick(); assert.equal(f.ctx.fontSize(), 20);
  controls['pref-font-size'].value = '99'; controls['pref-font-size'].oninput();
  assert.equal(f.ctx.fontSize(), 24); assert.equal(root.style['--reader-size'], '24px');

  controls['pref-reading-reset'].onclick();
  assert.equal(f.ctx.fontFamily(), 'default'); assert.equal(f.ctx.fontSize(), 16);
  assert.equal(root.dataset.uiFont, 'default'); assert.equal(root.style['--reader-size'], '16px');
  assert.equal(f.notices[f.notices.length - 1], '已恢复默认字体与字号');
});

test('reading typography uses local font stacks, scales text tokens and adds iPad reading layout', () => {
  const css = sources['styles.css'];
  assert.match(css, /--font-default:[^;]*"PingFang SC"[^;]*"Microsoft YaHei"/);
  assert.match(css, /--font-serif:[^;]*"Songti SC"[^;]*"Noto Serif SC"[^;]*serif/);
  assert.match(css, /--font-kai:[^;]*"Kaiti SC"[^;]*"KaiTi"[^;]*serif/);
  assert.match(css, /--font-rounded:[^;]*"Yuanti SC"[^;]*"YouYuan"/);
  assert.match(css, /--reader-size:\s*16px;/);
  assert.match(css, /--type-scale:\s*1;/);
  for (const key of ['sans', 'serif', 'kai', 'rounded']) assert.ok(css.includes('html[data-ui-font="' + key + '"]'), key);
  assert.match(css, /html, body \{[^}]*font-size:\s*var\(--reader-size\)/);
  assert.ok(!/@import\s+url|fonts\.googleapis|fonts\.gstatic/.test(css));
  const tail = css.slice(css.indexOf('阅读字体与字号'));
  assert.ok(tail.length > 0);
  assert.match(tail, /\.desc \{[^}]*font-size:\s*calc\(16px \* var\(--type-scale\)\)/);
  assert.match(tail, /\.desc \{[^}]*max-width:\s*42em/);
  assert.match(tail, /\.fx-ai-insight-text \{[^}]*font-size:\s*calc\(14px \* var\(--type-scale\)\)/);
  assert.match(tail, /\.reader-size-row/);
  assert.match(tail, /\.reader-presets \.btn\.active/);
  assert.match(tail, /\.reader-preview/);
  assert.match(tail, /@media \(min-width: 721px\) and \(max-width: 1366px\)/);
  assert.match(tail, /@media \(min-width: 721px\) and \(max-width: 960px\)/);
  assert.match(tail, /\.detail-hero \{[^}]*align-items:\s*start/);
  assert.match(tail, /\.hist-name \{[^}]*-webkit-line-clamp:\s*2/);
  assert.match(tail, /\.admin-nav-item \{[^}]*padding:\s*12px 14px/);
  assert.match(tail, /\.reader-size-row input\[type="range"\] \{[^}]*height:\s*44px/);
});

test('mobile player gestures adjust brightness, volume and long-press 2x speed', () => {
  const f = playerFrontend(); f.open('mp4', '/g/movie.mp4');
  const evt = (x, y, id = 1, phase = 'move') => {
    const t = { identifier: id, clientX: x, clientY: y };
    return { touches: phase === 'end' ? [] : [t], changedTouches: [t], target: f.video, cancelable: true, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } };
  };
  // Left half vertical swipe adjusts brightness upward.
  f.touch('touchstart', evt(80, 300, 1, 'start'));
  const bMove = evt(80, 150, 1, 'move');
  f.touch('touchmove', bMove);
  assert.equal(bMove.defaultPrevented, true);
  assert.match(f.video.style.filter, /^brightness\(1\.\d+\)$/);
  assert.equal(f.get('p-gesture-hud').hidden, false);
  assert.equal(f.get('p-gesture-title').textContent, '亮度');
  assert.match(f.get('p-gesture-value').textContent, /^\d+%$/);
  f.touch('touchend', evt(80, 150, 1, 'end'));
  assert.ok(f.ctx.getPrefs().playerBrightness > 1);
  assert.equal(f.get('p-gesture-hud').hidden, true);

  // Right half vertical swipe adjusts volume downward.
  f.touch('touchstart', evt(320, 400, 2, 'start'));
  const vMove = evt(320, 500, 2, 'move');
  f.touch('touchmove', vMove);
  assert.equal(vMove.defaultPrevented, true);
  assert.ok(f.video.volume < 1 && f.video.volume >= 0);
  assert.equal(f.get('p-gesture-title').textContent, '音量');
  assert.match(f.get('p-gesture-value').textContent, /^\d+%$/);
  f.touch('touchend', evt(320, 500, 2, 'end'));

  // Long press temporarily doubles speed, release restores it.
  f.video.playbackRate = 1.25;
  f.touch('touchstart', evt(300, 300, 3, 'start'));
  f.time.advance(430);
  assert.equal(f.video.playbackRate, 2);
  assert.equal(f.get('p-gesture-hud').hidden, false);
  assert.equal(f.get('p-gesture-title').textContent, '倍速播放');
  assert.match(f.get('p-gesture-value').textContent, /2\.0x/);
  const holdMove = evt(300, 304, 3, 'move');
  f.touch('touchmove', holdMove);
  assert.equal(holdMove.defaultPrevented, true);
  f.touch('touchend', evt(300, 304, 3, 'end'));
  assert.equal(f.video.playbackRate, 1.25);
  assert.equal(f.get('p-gesture-hud').hidden, true);

  // Touches near native controls/top toolbar are ignored.
  const beforeVol = f.video.volume;
  f.touch('touchstart', evt(320, 680, 4, 'start'));
  f.touch('touchmove', evt(320, 420, 4, 'move'));
  f.touch('touchend', evt(320, 420, 4, 'end'));
  assert.equal(f.video.volume, beforeVol);

  const css = sources['styles.css'];
  assert.match(css, /\.player-gesture-hud \{/);
  assert.match(css, /\.player-gesture-hud\[hidden\] \{ display: none !important; \}/);
  assert.match(sources['app.js'], /长按画面 2 倍速、松开恢复/);
});

test('pinyin suggestions and resolved query hints are rendered', async () => {
  const f = frontend();
  f.ctx.document.querySelector = (sel) => f.elements.get(String(sel || '').replace(/^#/, '')) || null;
  f.elements.set('sr-sug', element());
  assert.equal(f.ctx.isPinyinLikeQuery('santi'), true);
  assert.equal(f.ctx.isPinyinLikeQuery('st'), true);
  assert.equal(f.ctx.isPinyinLikeQuery('三体'), false);
  assert.equal(f.ctx.isPinyinLikeQuery('a'), false);
  f.state.SUG.query = 'santi';
  f.ctx.api = async (url) => {
    if (url.startsWith('/api/search/suggest')) {
      return { query: 'santi', resolved: '三体', items: [{ title: '三体', year: 2023, typeName: '国产剧', sourceCount: 2, match: 'pinyin', score: 98 }] };
    }
    return {};
  };
  await f.ctx.fetchFuzzySug('santi');
  assert.equal(f.state.SUG.fuzzy.length, 1);
  assert.match(f.elements.get('sr-sug').innerHTML, /拼音 \/ 模糊匹配/);
  assert.match(f.elements.get('sr-sug').innerHTML, /三体/);
  assert.match(f.elements.get('sr-sug').innerHTML, />拼音</);
  assert.ok(f.state.SUG.items.some((x) => x.kind === 'kw' && x.q === '三体'));

  const meta = element(), box = element(), tasks = element();
  f.elements.set('sr-meta', meta); f.elements.set('search-results', box); f.elements.set('sr-tasks', tasks);
  f.state.S.search = { query: 'santi', resolvedQuery: '三体', groups: [], resultsTotal: 0, sitesQueried: 0, tookMs: 1, loaded: true, partial: false };
  f.ctx.fxRenderSearchPage();
  assert.match(meta.innerHTML, /已匹配“三体”/);
  assert.match(meta.innerHTML, /关键词“santi”/);
  assert.match(sources['app.js'], /placeholder="输入片名、拼音或首字母/);
});

test('sites admin marks ad resources and offers one-click toggles', () => {
  const f = frontend();
  const html = f.ctx.fxSitesPanelHTML({
    sites: [
      { key: 'a', skillName: 'S', skillId: 's', name: '普通源', enabled: true, type: 1, weight: 0, health: {} },
      { key: 'b', skillName: 'S', skillId: 's', name: '广告<站>', enabled: true, type: 1, ads: true, weight: 0, health: {} },
    ],
    skills: { s: 2 },
  });
  assert.match(html, /站点总数/);
  assert.match(html, /含广告 1 个（已启用 1）/);
  assert.match(html, /data-fx-admin="sites-ads-off"/);
  assert.match(html, /data-fx-admin="sites-ads-on"/);
  assert.match(html, /title="该资源可能包含广告，可一键关闭全部含广告资源">含广告<\/span>/);
  assert.match(html, /广告&lt;站&gt;/);
  assert.match(sources['features.js'], /\/api\/sites\/ads-toggle/);
  const sg = f.ctx.searchGroupHTML({
    key: 'g', title: '测试片', sources: [{ siteKey: 'k', siteName: '广告源', siteType: 1, siteAds: true, skillName: 'S' }],
  }, 0);
  assert.match(sg, /广告源 <span class="tag rec" title="该来源可能包含广告">含广告<\/span>/);
});

test('DNS admin page shows status, records, upstreams and wires config/test APIs', async () => {
  const f = frontend();
  const html = f.ctx.fxDNSPanelHTML({
    listenAddress: '192.168.1.5', listenPort: 53, tcpPort: 15353, running: true, applied: false,
    config: { records: [{ domain: 'nas.<bad>.lan', ip: '192.168.1.5' }, { domain: '*.qqtv.local', ip: '192.168.1.8' }], upstreams: ['127.0.0.1:53', '223.5.5.5:53'], ttl: 90 },
    status: { updatedAt: new Date().toISOString(), stats: { queries: 12, localHits: 4 } },
  });
  assert.match(html, /10\.0\.1\.5:53/);
  assert.match(html, /等待自动重载/);
  assert.match(html, /data-fx-admin="dns-add-row"/);
  assert.match(html, /data-fx-admin="dns-save"/);
  assert.match(html, /data-fx-admin="dns-test"/);
  assert.match(html, /data-dns-domain/);
  assert.doesNotMatch(html, /data-dns-domain[^>]*value="[^"]*<bad>/);
  assert.match(html, /nas\.&lt;bad&gt;\.lan/);
  assert.match(html, /127\.0\.0\.1:53/);
  assert.match(html, /累计查询 \/ 命中<\/span><b>12 \/ 4<\/b>/);
  const idle = f.ctx.fxDNSPanelHTML({ config: { records: [], upstreams: ['127.0.0.1:53'], ttl: 60 }, running: false });
  assert.match(idle, /未检测到 DNS 助手心跳/);
  assert.match(idle, /暂无自定义记录/);
  assert.match(f.ctx.fxDNSPanelHTML({ error: '读取失败' }), /读取失败/);

  const calls = [];
  f.ctx.api = async (url, opts) => { calls.push({ url, opts }); return { ok: true, running: true, applied: true, config: { records: [], upstreams: ['127.0.0.1:53'], ttl: 60 } }; };
  f.state.S.adminTab = 'overview';
  const loading = f.ctx.fxLoadAdminTab('dns');
  f.time.advance(0);
  await loading;
  assert.equal(calls.length, 1);
  assert.match(calls[0].url, /^\/api\/dns\/config\?ts=/);
  assert.equal(f.state.FX.adminData.dns.running, true);
  assert.match(sources['features.js'], /\/api\/dns\/config/);
  assert.match(sources['features.js'], /\/api\/dns\/test/);
  assert.match(sources['features.js'], /id: 'dns'/);
  assert.match(sources['features.js'], /id="fx-dns-rows"/);
  assert.match(sources['features.js'], /id="fx-dns-upstreams"/);
  assert.match(sources['styles.css'], /\.fx-dns-row \{/);
});

test('Quark page renders login, search, share transfer, files and playback controls', () => {
  const f = frontend();
  const Q = f.ctx.fxQuarkStore();
  const login = f.ctx.fxQuarkLoginHTML();
  assert.match(login, /data-fx-quark="qr-start"/);
  assert.match(login, /data-fx-quark="cookie-login"/);
  assert.match(login, /id="fx-quark-cookie"/);
  Q.qr = { sessionId: 's1', qrImage: 'data:image/png;base64,AAA' };
  Q.qrStatus = '等待扫码确认…';
  assert.match(f.ctx.fxQuarkLoginHTML(), /data:image\/png;base64,AAA/);
  const acct = f.ctx.fxQuarkAccountHTML({ loggedIn: true, user: { nickname: '用户<bad>', useCapacity: 1024, totalCapacity: 2048, memberType: 'VIP' }, verifiedAt: new Date().toISOString() });
  assert.match(acct, /用户&lt;bad&gt;/);
  assert.doesNotMatch(acct, /用户<bad>/);
  assert.match(acct, /50\.0%/);
  assert.match(acct, /data-fx-quark="logout"/);
  const res = f.ctx.fxQuarkResourceHTML({ url: 'https://pan.quark.cn/s/abc', password: 'p<bad>', note: '资源<bad>', source: 'tg:test' }, 0);
  assert.match(res, /资源&lt;bad&gt;/);
  assert.match(res, /data-fx-quark="resolve"/);
  assert.match(res, /data-fx-quark="copy-res"/);
  assert.match(f.ctx.fxQuarkSearchHTML(), /data-fx-quark="resolve-link"/);
  assert.match(f.ctx.fxQuarkSearchHTML(), /id="fx-quark-direct-url"/);
  assert.match(f.ctx.fxQuarkSearchHTML(), /id="fx-quark-direct-pwd"/);
  Q.share = { pwdId: 'abc', stoken: 'st', files: [{ fid: 'f1', fidToken: 't1', name: '第1集.mp4', folder: false, size: 100, playable: true }], total: 1 };
  const share = f.ctx.fxQuarkShareHTML();
  assert.match(share, /data-fx-quark="share-save"/);
  assert.match(share, /第1集\.mp4/);
  assert.match(share, /fx-quark-save-folder/);
  Q.files = { dir: '0', path: [{ fid: '0', name: '我的网盘' }], items: [{ fid: 'd1', name: '目录<bad>', folder: true }, { fid: 'f1', name: '电影.mp4', folder: false, size: 2048, playable: true }], total: 2, query: '', loading: false, error: '' };
  const files = f.ctx.fxQuarkFilesHTML();
  assert.match(files, /目录&lt;bad&gt;/);
  assert.match(files, /data-fx-quark="open-dir"/);
  assert.match(files, /data-fx-quark="play"/);
  assert.match(f.ctx.headerHTML('quark'), /href="\/#\/quark"/);
  assert.match(sources['features.js'], /\/api\/quark\/qr\/start/);
  assert.match(sources['features.js'], /\/api\/quark\/share\/resolve/);
  assert.match(sources['features.js'], /\/api\/quark\/share\/save/);
  assert.match(sources['features.js'], /\/api\/quark\/play/);
  assert.match(sources['features.js'], /window\.showQuark = showQuark/);
  assert.match(sources['app.js'], /h === 'quark'/);
  assert.match(sources['styles.css'], /\.fx-quark-res \{/);
});

test('clicking the video surface toggles play/pause without hijacking gestures or controls', async () => {
  const f = playerFrontend(); f.open('mp4', '/g/movie.mp4');
  f.video.readyState = 4; f.video.paused = false; f.video.emit('playing');
  assert.equal(f.state.P.userPaused, false);
  const pausesBefore = f.video.pauses;
  f.click();
  f.time.advance(260);
  assert.equal(f.video.paused, true); assert.equal(f.video.pauses, pausesBefore + 1); assert.equal(f.state.P.userPaused, true);
  f.click();
  f.time.advance(260);
  await flush();
  assert.equal(f.video.paused, false); assert.equal(f.state.P.userPaused, false); assert.equal(f.video.plays, 1);
  const blockedTarget = { closest: (selector) => selector.includes('.player-bottom') ? {} : null };
  f.click({ target: blockedTarget });
  f.time.advance(260);
  assert.equal(f.video.paused, false); assert.equal(f.state.P.userPaused, false);
  // A brightness/volume swipe or long-press must not turn into a click toggle on release.
  f.touch('touchstart', { target: f.video, touches: [{ identifier: 7, clientX: 300, clientY: 300 }], cancelable: true, preventDefault() {} });
  f.touch('touchmove', { target: f.video, touches: [{ identifier: 7, clientX: 310, clientY: 350 }], cancelable: true, preventDefault() {} });
  f.touch('touchend', { target: f.video, changedTouches: [{ identifier: 7, clientX: 310, clientY: 350 }] });
  f.click();
  f.time.advance(260);
  assert.equal(f.video.paused, false); assert.equal(f.state.P.userPaused, false);
  f.ctx.closePlayer();
});

test('double-clicking the video surface toggles fullscreen without toggling playback', async () => {
  const f = playerFrontend(); f.open('mp4', '/g/movie.mp4');
  f.video.readyState = 4; f.video.paused = false; f.video.emit('playing');
  const pauses = f.video.pauses, plays = f.video.plays;
  f.ctx.document.fullscreenElement = f.ctx.document.body;
  let exits = 0;
  f.ctx.document.exitFullscreen = () => { exits++; f.ctx.document.fullscreenElement = null; return Promise.resolve(); };
  f.click(); f.click();
  await flush();
  assert.equal(exits, 1);
  assert.equal(f.ctx.document.fullscreenElement, null);
  assert.equal(f.video.paused, false);
  assert.equal(f.video.plays, plays);
  f.time.advance(300);
  assert.equal(f.video.pauses, pauses);
  assert.equal(f.state.P.userPaused, false);
  // Not fullscreen: a double-click enters fullscreen instead.
  f.click(); f.click();
  await flush();
  assert.ok(f.ctx.document.fullscreenElement);
  assert.equal(f.video.paused, false);
  assert.equal(f.video.pauses, pauses);
  assert.match(sources['app.js'], /双击（连点两下）画面进入\/退出全屏/);
  f.ctx.closePlayer();
});

test('player fuses light buffer progress into the bottom timeline for VOD and live', async () => {
  const f = playerFrontend();
  f.open('hls', '/g/live/channel/index.m3u8');
  const hls = f.instances[0];
  hls.emit(f.FakeHls.Events.MEDIA_ATTACHED);
  hls.emit(f.FakeHls.Events.MANIFEST_PARSED);
  await flush();
  f.video.duration = 100;
  f.video.currentTime = 25;
  f.video.buffered = { length: 1, start: () => 0, end: () => 50 };
  f.ctx.updateHUD();
  assert.equal(f.video.controls, false);
  assert.equal(!!f.get('p-bottom'), true);
  assert.equal(f.get('p-buffer-fill').style.width, '50%');
  assert.equal(f.get('p-buffer-played').style.width, '25%');
  assert.equal(f.get('p-buffer-label').hidden, false);
  assert.equal(f.get('p-buffer-label').textContent, '已缓冲 50%');
  assert.equal(f.get('p-time-main').textContent, '0:25 / 1:40');
  assert.equal(f.get('p-progress-knob').style.display, 'block');
  assert.equal(f.get('p-progress-knob').style.left, '25%');

  // Pausing while buffering keeps pause intent without any popup.
  f.video.duration = 100;
  f.video.currentTime = 0;
  f.video.buffered = { length: 1, start: () => 0, end: () => 4 };
  f.video.readyState = 1;
  f.video.emit('waiting');
  const playsBeforePause = f.video.plays;
  f.get('p-play').onclick({ stopPropagation() {} });
  assert.equal(f.state.P.userPaused, true);
  assert.equal(f.state.P.pausedWhileBuffering, true);
  assert.equal(f.get('p-wait-pause'), undefined);
  assert.equal(f.get('p-buffer-fill').style.width, '4%');
  assert.equal(f.get('p-buffer-label').textContent, '已缓冲 4%');
  assert.equal(f.get('p-b-play').textContent, '播放');
  assert.match(f.get('p-hud').textContent, /已暂停 · 等待缓冲/);
  f.video.readyState = 4;
  f.video.buffered = { length: 1, start: () => 0, end: () => 100 };
  f.video.emit('canplay');
  assert.match(f.get('p-hud').textContent, /缓冲已就绪/);
  assert.equal(f.get('p-buffer-label').textContent, '已缓冲 100%');
  assert.equal(f.video.plays, playsBeforePause);
  f.get('p-b-play').onclick({ stopPropagation() {} });
  await flush();
  assert.equal(f.video.plays, playsBeforePause + 1);
  assert.equal(f.state.P.userPaused, false);
  assert.equal(f.get('p-b-play').textContent, '暂停');
  f.ctx.closePlayer();
  assert.equal(f.time.pending, 0);

  // Live streams use the buffered-ahead ratio inside the same timeline and label.
  const live = playerFrontend();
  live.open('hls', '/g/live/start', { live: true });
  const lh = live.instances[0];
  lh.emit(live.FakeHls.Events.MEDIA_ATTACHED);
  lh.emit(live.FakeHls.Events.MANIFEST_PARSED);
  await flush();
  live.video.duration = Infinity;
  live.video.currentTime = 100;
  live.video.buffered = { length: 1, start: () => 95, end: () => 130 };
  live.ctx.updateHUD();
  assert.equal(live.get('p-buffer-fill').style.width, '50%');
  assert.equal(live.get('p-buffer-played').style.width, '0%');
  assert.equal(live.get('p-buffer-label').hidden, false);
  assert.equal(live.get('p-buffer-label').textContent, '直播缓冲 50%');
  assert.equal(live.get('p-time-main').textContent, '直播');
  assert.equal(live.get('p-progress-knob').style.display, 'none');
  assert.match(live.get('p-hud').textContent, /直播缓冲 50%/);
  live.video.buffered = { length: 0 };
  live.ctx.updateHUD();
  assert.equal(live.get('p-buffer-fill').style.width, '0%');
  assert.equal(live.get('p-buffer-label').textContent, '直播缓冲 0%');
  assert.match(live.get('p-hud').textContent, /直播缓冲 0%/);
  // A live stream that falsely reports a finite duration must still use live buffering, never VOD "100%".
  live.video.duration = 100;
  live.video.currentTime = 40;
  live.video.buffered = { length: 1, start: () => 35, end: () => 55 };
  live.ctx.updateHUD();
  assert.equal(live.get('p-buffer-label').textContent, '直播缓冲 25%');
  assert.equal(live.get('p-buffer-fill').style.width, '25%');
  assert.equal(live.get('p-time-main').textContent, '直播');
  assert.doesNotMatch(live.get('p-buffer-label').textContent, /已缓冲/);
  live.ctx.closePlayer();

  const movie = playerFrontend();
  movie.open('mp4', '/g/movie.mp4');
  movie.video.duration = Infinity;
  movie.ctx.updateHUD();
  assert.equal(movie.get('p-buffer-label').hidden, true);
  assert.equal(movie.get('p-buffer-fill').style.width, '0%');
  assert.equal(movie.get('p-buffer-played').style.width, '0%');
  assert.equal(movie.get('p-progress-knob').style.display, 'none');
  movie.ctx.closePlayer();

  const css = sources['styles.css'];
  assert.match(css, /\.player-bottom \{/);
  assert.match(css, /\.player-progress \{[^}]*height: 8px;/s);
  assert.match(css, /\.player-progress-buffer \{[^}]*rgba\(150, 216, 255, 0\.52\)/s);
  assert.match(css, /\.player-progress-played \{[^}]*background: linear-gradient\(90deg, #1f8fff, #46b5ff\)/s);
  assert.match(css, /\.player-progress-knob \{[^}]*border: 2px solid #46b5ff;/s);
  assert.match(css, /\.player-time \.player-buffer-label \{/);
  assert.match(css, /\.player-buffer-label\[hidden\] \{ display: none !important; \}/);
  assert.match(css, /\.player-progress\.indeterminate \.player-progress-buffer \{/);
  assert.match(css, /@keyframes player-buffer-slide/);
  assert.doesNotMatch(css, /\.player-wait-pause|\.pwp-|\.player-buffer-strip|\.player-progress \.player-buffer-label/);
  assert.match(sources['app.js'], /id="p-progress"/);
  assert.match(sources['app.js'], /id="p-bottom"/);
  assert.match(sources['app.js'], /id="p-time-main"/);
  assert.match(sources['app.js'], /id="p-buffer-label"/);
  assert.match(sources['app.js'], /id="p-time"[\s\S]*?id="p-buffer-label"/);
  assert.match(sources['app.js'], /function updatePlayerBufferBar/);
  assert.match(sources['app.js'], /function playerLiveBufferInfo/);
  assert.match(sources['app.js'], /直播缓冲 '/);
  assert.match(sources['app.js'], /v\.controls = false/);
  assert.doesNotMatch(sources['app.js'], /p-wait-pause|pwp-|updatePlayerWaitBuffer|p-buffer-strip/);
});

test('episode selection, mute/volume, danmaku and manual quality are remembered', () => {
  const f = frontend();
  const base = {
    title: { id: 't1', title: '记忆测试剧' },
    sources: [{ id: 's1', enabled: true, label: '主线', episodes: [{ name: '第01集' }, { name: '第02集' }, { name: '第03集' }] }],
    progress: { sourceId: 's1', episodeName: '第02集', episodeIndex: 1, episodeCount: 3, positionSec: 30, durationSec: 100, completed: false, updatedAt: '2000-01-01T00:00:00Z' },
  };
  f.state.S.title = base;
  f.state.S.detailSel = null;
  f.time.advance(1000000000000);
  f.ctx.saveLastEpisode('t1', 's1', 0, '第01集');
  let st = f.ctx.detailEpisodeState(base);
  assert.equal(st.index, 0);
  assert.equal(st.name, '第01集');
  assert.equal(st.manual, true);
  const newerProgress = Object.assign({}, base, {
    progress: Object.assign({}, base.progress, { episodeName: '第03集', episodeIndex: 2, updatedAt: '2030-01-01T00:00:00Z' }),
  });
  f.state.S.detailSel = null;
  assert.equal(f.ctx.detailEpisodeState(newerProgress).index, 2);
  f.ctx.forgetRememberedEpisode('t1');
  assert.equal(f.ctx.rememberedEpisodeFor('t1'), null);

  // Arbitrary manual quality heights survive validation and episode changes.
  f.ctx.setPref('qualityPreference', '540');
  assert.equal(f.ctx.qualityPreference(), '540');
  assert.equal(f.ctx.getPrefs().qualityPreference, '540');

  const p = playerFrontend();
  p.open('mp4', '/g/movie.mp4');
  p.get('p-b-mute').onclick({ stopPropagation() {} });
  assert.equal(p.video.muted, true);
  assert.equal(p.ctx.getPrefs().playerMuted, true);
  p.key('ArrowDown');
  assert.equal(p.video.volume, 0.9);
  assert.equal(p.ctx.getPrefs().playerVolume, 0.9);
  p.ctx.closePlayer();
  p.open('mp4', '/g/movie.mp4');
  assert.equal(p.video.muted, true);
  assert.equal(p.video.volume, 0.9);
  p.ctx.closePlayer();

  const ep = playerFrontend();
  ep.open('mp4', '/g/movie.mp4', {
    titleId: 't1', episodeIndex: 1, episodeName: '第02集',
    source: { id: 's1', label: '主线', kind: 'mp4', episodes: [{ name: '第01集' }, { name: '第02集' }, { name: '第03集' }] },
  });
  assert.equal(ep.ctx.rememberedEpisodeFor('t1').index, 1);
  assert.equal(ep.ctx.rememberedEpisodeFor('t1').name, '第02集');
  ep.ctx.closePlayer();

  assert.match(sources['features.js'], /getPrefs\(\)\.danmakuOn === true/);
  assert.match(sources['features.js'], /setPref\('danmakuOn', dm\.on\)/);
  assert.match(sources['features.js'], /setPref\('playerMuted'/);
  assert.match(sources['app.js'], /function saveLastEpisode/);
  assert.match(sources['app.js'], /rememberCurrentEpisodeSelection\(\)/);
});

test('player detail page follows the video detail layout with episodes, resources and quality', () => {
  const f = frontend();
  const eps = Array.from({ length: 95 }, (_, i) => ({ name: '第' + String(i + 1).padStart(2, '0') + '集' }));
  const current = { id: 's1', enabled: true, kind: 'hls', label: '主线源', quality: '1080P', bitrateKbps: 4200, episodes: eps, lastProbe: { ok: true, ttfbMs: 120, kbps: 3200 } };
  const alt = { id: 's2', enabled: true, kind: 'mp4', label: '<备选源>', quality: '720p', episodes: [{ name: 'EP01' }, { name: 'EP02' }], pageUrl: 'https://src.example/p' };
  const detail = {
    title: { id: 'work', title: '热播<剧>', year: 2024, license: '国产剧', description: '剧情简介内容', tags: ['悬疑', '犯罪'], poster: '' },
    meta: null,
    sources: [current, alt, { id: 's3', enabled: false, label: '已停用源', episodes: [] }],
  };
  const html = f.ctx.playerDetailHTML({
    detail, titleId: 'work', titleName: '热播<剧>', source: current, episodes: eps, episodeIndex: 94, episodeName: '第95集',
    page: 2, asc: false, isHls: true,
    compare: { titleId: 'work', bestSourceId: 's2', ranking: [{ sourceId: 's2', score: 88 }] },
  });
  assert.match(html, /detail-hero player-detail-hero/);
  assert.match(html, /热播&lt;剧&gt;/);
  assert.ok(!html.includes('热播<剧>'));
  assert.match(html, /剧情简介内容/);
  assert.match(html, /正在播放 · 第95集 · 95\/95/);
  assert.match(html, /共 95 集/);
  assert.match(html, /id="p-detail-toggle"/);
  assert.match(html, /id="p-detail-close"/);
  // 选集：40 集一页、默认倒序、当前集高亮，并带排序切换。
  assert.match(html, /id="p-detail-eps"/);
  assert.match(html, /class="detail-ep-item active" data-p-detail-ep="94"/);
  assert.match(html, /data-p-detail-ep-page="1"/);
  assert.match(html, /第 3 \/ 3 页/);
  assert.match(html, /共 95 集 · 当前 第95集 · 第 3\/3 页/);
  assert.match(html, /data-p-detail-ep-order/);
  // 可用资源：画质 / 集数 / 当前资源 / 推荐分 / 切换动作。
  assert.match(html, /id="p-detail-quality"/);
  assert.match(html, /当前播放/);
  assert.match(html, /1080P/);
  assert.match(html, /≈ 4\.2 Mbps/);
  assert.match(html, /95 集/);
  assert.match(html, /2 集/);
  assert.match(html, /720p/);
  assert.match(html, /&lt;备选源&gt;/);
  assert.match(html, /data-p-detail-src="s2"/);
  assert.match(html, /推荐/);
  assert.match(html, /88<small> 分<\/small>/);
  assert.ok(!html.includes('已停用源'));
  assert.match(html, /正在读取播放清单中的画质档位/);
  assert.match(html, /src-card current/);
  const mp4 = f.ctx.playerDetailHTML({ detail, titleId: 'work', titleName: '热播<剧>', source: alt, episodes: [], episodeIndex: -1, episodeName: '', page: 0, asc: false, isHls: false });
  assert.match(mp4, /当前资源标注画质：<b>720p<\/b>/);
  assert.match(mp4, /非 HLS 资源的实际画质由源站文件决定/);
  assert.ok(!mp4.includes('detail-episodes'));
  const asc = f.ctx.playerDetailHTML({ detail, titleId: 'work', titleName: '热播<剧>', source: current, episodes: eps, episodeIndex: 0, episodeName: '第01集', page: 0, asc: true, isHls: true });
  assert.match(asc, /class="detail-ep-item active" data-p-detail-ep="0"/);
  assert.match(asc, /正序<span class="ico-arrow up"/);
});

test('player recommendations prioritize same series, multi-season and similar genres', async () => {
  const f = frontend();
  const current = { id: 'cur', title: '庆余年', tags: ['古装', '权谋'], genres: ['古装'], typeName: '国产剧', episodeCount: 46 };
  const pool = [
    { id: 's2', title: '庆余年 第二季', tags: ['古装', '权谋'], typeName: '国产剧', episodeCount: 36, year: 2024, siteCount: 2 },
    { id: 'dup', title: '庆余年', tags: ['古装'], typeName: '国产剧' },
    { id: 'other', title: '琅琊榜 第二季', tags: ['古装', '权谋'], typeName: '国产剧', episodeCount: 40 },
    { id: 'movie', title: '随机电影', typeName: '动作片', episodeCount: 1 },
  ];
  const recs = f.ctx.playerRecommendationList(current, pool);
  assert.equal(recs[0].item.id, 's2');
  assert.equal(recs[0].tag, '同系列新季');
  assert.ok(recs.some((r) => r.item.id === 'other'));
  assert.ok(!recs.some((r) => r.item.id === 'dup' || r.item.id === 'cur'));
  const card = f.ctx.playerRecCardHTML(recs[0]);
  assert.match(card, /data-p-rec-open="s2"/);
  assert.match(card, /同系列新季/);
  assert.match(card, /庆余年 第二季/);
  assert.ok(!card.includes('data-open='));
  assert.match(sources['app.js'], /playerRecSeasonBase/);
  assert.match(sources['app.js'], /data-p-rec-open/);

  const pf = playerFrontend();
  pf.state.S.hot = [current, ...pool];
  pf.ctx.fetch = async () => json({ items: [] });
  pf.open('hls', '/g/work/1.m3u8', {
    titleId: 'cur', titleName: '庆余年',
    source: { id: 's1', enabled: true, kind: 'hls', label: '主线', quality: '1080P', episodes: [{ name: '第1集' }] },
    episodeIndex: 0, episodeName: '第1集',
  });
  await flush();
  const recEl = pf.get('p-detail-recs');
  assert.ok(recEl);
  assert.match(recEl.innerHTML, /类似剧集推荐/);
  assert.match(recEl.innerHTML, /data-p-rec-open="s2"/);
  assert.match(recEl.innerHTML, /同系列 \/ 多季优先/);
  pf.ctx.closePlayer();

  const sidePf = playerFrontend();
  sidePf.state.S.hot = [current, ...pool];
  sidePf.ctx.fetch = async () => json({ items: [] });
  sidePf.open('hls', '/g/work/1.m3u8', {
    titleId: 'cur', titleName: '庆余年',
    source: { id: 's1', enabled: true, kind: 'hls', label: '主线', quality: '1080P', episodes: Array.from({ length: 12 }, (_, i) => ({ name: '第' + (i + 1) + '集' })) },
    episodeIndex: 0, episodeName: '第1集',
  });
  await flush();
  const sideRecEl = sidePf.get('p-detail-side-recs');
  assert.ok(sideRecEl);
  assert.match(sideRecEl.innerHTML, /推荐剧集/);
  assert.match(sideRecEl.innerHTML, /class="p-side-rec" data-p-rec-open="s2"/);
  assert.match(sources['app.js'], /playerSideRecCardHTML/);
  sidePf.ctx.closePlayer();
});

test('exiting fullscreen returns to the detail-style player page and HLS quality chips sync', async () => {
  const f = playerFrontend();
  const eps = [{ name: '第01集' }, { name: '第02集' }, { name: '第03集' }];
  const source = { id: 's1', enabled: true, kind: 'hls', label: '主线', quality: '1080P', episodes: eps };
  f.state.S.title = {
    title: { id: 'work', title: '测试剧', year: 2024, description: '简介', tags: ['剧情'], poster: '' },
    meta: {},
    sources: [source, { id: 's2', enabled: true, kind: 'hls', label: '备选', quality: '720P', episodes: eps }],
  };
  f.open('hls', '/g/work/1.m3u8', { titleId: 'work', titleName: '测试剧', source, episodeIndex: 1, episodeName: '第02集' });
  const markup = f.elements.get('player-root').innerHTML;
  assert.match(markup, /class="player has-detail"/);
  assert.match(markup, /class="player-layout">\s*<div class="player-stage"/);
  assert.match(markup, /<div class="player-side-cell"><aside class="player-side[^"]*" id="p-detail-side">\s*<div id="p-detail-eps">/);
  assert.match(markup, /<div class="player-detail-main" id="p-detail-body">/);
  assert.match(markup, /<div class="player-detail" id="p-detail">/);
  assert.match(markup, /id="p-detail-recs"/);
  assert.match(markup, /id="p-detail-close"/);
  assert.match(markup, /data-p-detail-src="s2"/);
  assert.match(markup, /data-p-detail-ep="1"/);
  assert.equal(f.get('p-detail-toggle').textContent, '暂停播放');
  f.get('p-play').onclick({ stopPropagation() {} });
  assert.equal(f.get('p-detail-toggle').textContent, '继续播放');
  f.get('p-play').onclick({ stopPropagation() {} });
  await flush();
  assert.equal(f.get('p-detail-toggle').textContent, '暂停播放');

  const hls = f.instances[0];
  hls.levels = [{ height: 1080, bitrate: 5000000 }, { height: 720, bitrate: 2500000 }];
  hls.emit(f.FakeHls.Events.MEDIA_ATTACHED);
  hls.emit(f.FakeHls.Events.MANIFEST_PARSED);
  await flush();
  let chips = f.get('p-detail-quality').innerHTML;
  assert.match(chips, /data-p-detail-quality="-1"/);
  assert.match(chips, /data-p-detail-quality="pref:max"/);
  assert.match(chips, /data-p-detail-quality="0"/);
  assert.match(chips, /data-p-detail-quality="1"/);
  assert.match(chips, /1080p/);
  assert.match(chips, /720p/);
  assert.match(chips, /p-detail-q-chip active" data-p-detail-quality="pref:max"/);
  f.get('p-quality').value = '0';
  f.get('p-quality').onchange();
  assert.equal(hls.currentLevel, 0);
  chips = f.get('p-detail-quality').innerHTML;
  assert.match(chips, /p-detail-q-chip active" data-p-detail-quality="0"/);
  assert.match(chips, /手动固定档位/);
  f.ctx.closePlayer();

  // 直播与无标题播放保持全屏舞台，不渲染点播详情页。
  const live = playerFrontend();
  live.open('hls', '/g/live/start', { live: true });
  const liveMarkup = live.elements.get('player-root').innerHTML;
  assert.match(liveMarkup, /class="player no-detail"/);
  assert.ok(!liveMarkup.includes('id="p-detail"'));
  live.ctx.closePlayer();

  const css = sources['styles.css'];
  assert.match(css, /\.player-layout \{[^}]*grid-template-areas: "stage side" "main side"/);
  assert.match(css, /\.player-side-cell \{[^}]*position: sticky;/);
  assert.match(css, /\.player-side \{[^}]*height: 100%;/);
  assert.match(css, /\.player-side \.detail-ep-grid \{[^}]*grid-template-columns: repeat\(3, minmax\(0, 1fr\)\);[^}]*grid-auto-rows: 38px;/);
  assert.match(css, /\.player-side-rec-list \{[^}]*overflow-y: auto;/);
  assert.match(css, /\.player-detail-inner \{[^}]*max-width: none;/);
  assert.match(css, /\.player-detail-recs \.row-scroll/);
  assert.match(css, /\.player\.is-fs \.player-detail,\s*\.player:fullscreen \.player-detail \{\s*display: block !important;/);
  assert.match(css, /\.player\.is-fs \.player-side,\s*\.player:fullscreen \.player-side,\s*\.player\.is-fs \.player-side-cell,\s*\.player:fullscreen \.player-side-cell,\s*\.player\.is-fs \.player-detail-main,\s*\.player:fullscreen \.player-detail-main \{ display: none !important; \}/);
  assert.match(css, /\.player\.no-detail \.player-stage,\s*\.player\.is-fs \.player-stage,\s*\.player:fullscreen \.player-stage/);
  assert.match(css, /\.player-detail \{[^}]*--text: #1c1c1e;/);
  assert.match(css, /\.p-detail-q-chip\.active \{[^}]*background: var\(--accent\)/);
  assert.match(sources['app.js'], /playerEl\.classList\.toggle\('is-fs'/);
  assert.match(sources['app.js'], /playerRoot\.querySelector\('\.player-stage'\)/);
  assert.match(sources['features.js'], /playerEl\.querySelector\('\.player-stage'\)/);
});

test('VIP page searches shows, compares line speed and embeds the best player', () => {
  const f = frontend();
  assert.equal(f.ctx.fxVipNormalizeUrl('v.qq.com/x/1.html'), 'https://v.qq.com/x/1.html');
  assert.equal(f.ctx.fxVipNormalizeUrl('javascript:alert(1)'), '');
  assert.equal(f.ctx.fxVipNormalizeUrl('ftp://x.example/1'), '');
  assert.equal(f.ctx.fxVipHost('https://www.iqiyi.com/v_1.html'), 'iqiyi.com');
  assert.equal(f.ctx.fxVipSafeHttpUrl('javascript:alert(1)'), '');
  assert.equal(f.ctx.fxVipSafeHttpUrl(' https://im1907.top/?jx= '), 'https://im1907.top/?jx=');
  assert.equal(f.ctx.fxVipPlatformName('youku'), '优酷');

  const st = f.ctx.fxVipState();
  st.cat = 'all';
  st.manualUrl = 'https://v.qq.com/x/cover/abc.html';
  f.ctx.fxVipApplyConfig({
    categories: [{ id: 'all', name: 'All' }, { id: 'video', name: '视频' }, { id: 'music', name: '音乐' }],
    platforms: [
      { name: '腾讯<视频>', url: 'https://v.qq.com/', category: 'video', canvip: 1 },
      { name: '网易云音乐', url: 'https://music.163.com/', category: 'music' },
      { name: '<img onerror=1>', url: 'javascript:alert(1)', category: 'video' },
    ],
    lines: [
      { name: '纯净1', url: 'https://im1907.top/?jx=' },
      { name: '臻享解析<1>', url: 'https://aibox.eu.org/?url=' },
    ],
  });
  const html = f.ctx.fxVipPageHTML();
  assert.match(html, /VIP 解析 · 站点导航/);
  assert.match(html, /id="fx-vip-search-form"/);
  assert.match(html, /id="fx-vip-q"[^>]*aria-label="搜索剧集"/);
  assert.match(html, /data-fx-vip-platform="all"/);
  assert.match(html, /data-fx-vip-platform="tencent"/);
  assert.match(html, /data-fx-vip-platform="iqiyi"/);
  assert.match(html, /data-fx-vip-platform="youku"/);
  assert.match(html, /id="fx-vip-search-results"/);
  assert.match(html, /id="fx-vip-url"[^>]*value="https:\/\/v\.qq\.com\/x\/cover\/abc\.html"/);
  assert.match(html, /data-fx-vip-manual-go/);
  assert.match(html, /id="fx-vip-compare"/);
  assert.doesNotMatch(html, /id="fx-vip-line"/);
  assert.match(html, /data-fx-vip-cat="video"/);
  assert.match(html, /data-fx-vip-cat="all"/);
  assert.match(html, /href="https:\/\/v\.qq\.com\/"/);
  assert.match(html, /class="tag rec">VIP<\/span>/);
  assert.match(html, /class="fx-vip-site"/);
  assert.match(html, /data-vip-line-row="1"/);
  assert.match(html, /data-vip-line-name/);
  assert.match(html, /data-vip-line-url/);
  assert.match(html, /data-fx-vip-save/);
  assert.match(html, /data-fx-vip-reset/);
  assert.match(html, /data-fx-vip-add-line/);
  assert.match(html, /https:\/\/github\.com\/iodefog\/VipVideo/);
  assert.match(html, /默认线路已移除「原地址」与失效线路/);
  assert.ok(!html.includes('<img onerror=1>'));
  assert.ok(!html.includes('javascript:alert(1)'));

  // 搜索结果渲染：转义标题、平台标签、年份/类型/集数、过滤非 http 海报。
  st.searched = true;
  st.query = '三体';
  st.searchLoading = false;
  st.searchError = '';
  st.searchItems = [
    { title: '三体<em>剧版</em>', url: 'https://v.qq.com/x/cover/abc.html', platform: 'tencent', platformName: '腾讯视频', poster: 'javascript:alert(1)', year: '2023', type: '电视剧', episodes: 30 },
    { title: '狂飙', url: 'https://www.iqiyi.com/a_1.html', platform: 'iqiyi', platformName: '爱奇艺', poster: 'https://pic.test/a.jpg', year: '2023', type: '电视剧', episodes: 39 },
  ];
  st.searchErrors = { youku: '搜索超时' };
  const sr = f.ctx.fxVipSearchResultsHTML();
  assert.match(sr, /data-fx-vip-result="0"/);
  assert.match(sr, /data-fx-vip-result="1"/);
  assert.match(sr, /三体&lt;em&gt;剧版&lt;\/em&gt;/);
  assert.match(sr, /2023 · 电视剧 · 共 30 集/);
  assert.match(sr, /腾讯视频/);
  assert.match(sr, /爱奇艺/);
  assert.match(sr, /优酷：搜索超时/);
  assert.match(sr, /src="https:\/\/pic\.test\/a\.jpg"/);
  assert.ok(!sr.includes('src="javascript:'));
  st.searchItems = [];
  const noRes = f.ctx.fxVipSearchResultsHTML();
  assert.match(noRes, /没有找到与“三体”相关的剧集/);
  st.searchLoading = true;
  assert.match(f.ctx.fxVipSearchResultsHTML(), /正在搜索 腾讯视频 \/ 爱奇艺 \/ 优酷/);
  st.searchLoading = false;
  st.searchError = '搜索失败';
  assert.match(f.ctx.fxVipSearchResultsHTML(), /status-box bad">搜索失败/);

  // 线路对比渲染：画质与速度、最优标记、直连/内嵌模式、失败原因。
  st.compare = {
    target: { url: 'https://v.qq.com/x/cover/abc.html', title: '三体' },
    loading: false,
    bestLineIndex: 1,
    results: [
      { lineIndex: 1, name: '臻享解析<1>', ok: true, mode: 'stream', kind: 'hls', qualityHeight: 1080, qualityLabel: '1080P', bandwidthKbps: 5000, ttfbMs: 60, ms: 180, totalMs: 220, kbps: 3200, playUrl: '/g/tok/start', parseUrl: 'https://aibox.eu.org/?url=x' },
      { lineIndex: 0, name: '纯净1', ok: true, mode: 'embed', ttfbMs: 120, ms: 340, totalMs: 360, parseUrl: 'https://im1907.top/?jx=x' },
      { lineIndex: 2, name: '失效线路', ok: false, error: '解析页不可用（可能已失效或被拦截）', ms: 90 },
    ],
  };
  const cmp = f.ctx.fxVipCompareHTML();
  assert.match(cmp, /线路画质与速度对比/);
  assert.match(cmp, /三体 · v\.qq\.com/);
  assert.match(cmp, /臻享解析&lt;1&gt; <span class="tag">1080P<\/span> <span class="tag ok">直连 HLS<\/span> <span class="tag rec">最优 · 自动播放<\/span>/);
  assert.match(cmp, /纯净1 <span class="tag ok">内嵌播放<\/span>/);
  assert.match(cmp, /画质 1080P · 响应 60 ms · 总计 220 ms · 3200 kbps · 档位 5000 kbps/);
  assert.match(cmp, /180 ms/);
  assert.match(cmp, /解析页不可用（可能已失效或被拦截）/);
  assert.match(cmp, /data-fx-vip-cmp-line="0"/);
  assert.match(cmp, /按画质与速度综合排序/);
  st.compare = { target: { url: 'https://v.qq.com/x/cover/abc.html', title: '三体' }, loading: true, results: [] };
  assert.match(f.ctx.fxVipCompareHTML(), /正在并行测试各条解析线路的画质、速度与可用性/);

  // 内嵌播放层：自动优选最优线路、可手动切线路/返回/全屏/外部打开。
  f.ctx.fxVipOpenEmbed({
    title: '三体', parseUrl: 'https://im1907.top/?jx=https://v.qq.com/x/cover/abc.html', lineName: '纯净1', lineIndex: 0,
    results: [
      { lineIndex: 0, name: '纯净1', ok: true, mode: 'embed', ms: 340, parseUrl: 'https://im1907.top/?jx=https://v.qq.com/x/cover/abc.html' },
      { lineIndex: 1, name: '臻享解析', ok: true, mode: 'embed', ms: 420, parseUrl: 'https://aibox.eu.org/?url=https://v.qq.com/x/cover/abc.html' },
    ],
    targetUrl: 'https://v.qq.com/x/cover/abc.html',
  });
  const embed = f.elements.get('fx-vip-embed');
  assert.ok(embed, 'expected embed overlay element');
  assert.match(embed.innerHTML, /id="fx-vip-embed-frame" src="https:\/\/im1907\.top\/\?jx=https:\/\/v\.qq\.com\/x\/cover\/abc\.html"/);
  assert.match(embed.innerHTML, /allow="autoplay; fullscreen; encrypted-media; picture-in-picture"/);
  assert.match(embed.innerHTML, /data-fx-vip-embed-close/);
  assert.match(embed.innerHTML, /data-fx-vip-embed-line="0"[^>]*aria-pressed="true"/);
  assert.match(embed.innerHTML, /data-fx-vip-embed-line="1"/);
  assert.match(embed.innerHTML, /已自动优选最高画质最快线路/);
  assert.match(embed.innerHTML, /data-fx-vip-embed-ext/);
  assert.match(embed.innerHTML, /data-fx-vip-embed-fs/);
  assert.ok(f.state.FX.vip.embed && f.state.FX.vip.embed.lineName === '纯净1');
  f.ctx.fxVipSwitchEmbed({ lineIndex: 1, name: '臻享解析', parseUrl: 'https://aibox.eu.org/?url=https://v.qq.com/x/cover/abc.html' });
  assert.equal(f.state.FX.vip.embed.lineIndex, 1);
  assert.equal(f.state.FX.vip.embed.parseUrl, 'https://aibox.eu.org/?url=https://v.qq.com/x/cover/abc.html');
  f.ctx.fxVipCloseEmbed();
  assert.equal(f.state.FX.vip.embed, null);
  assert.equal(f.elements.has('fx-vip-embed'), false);

  f.state.FX.features = { vip: true };
  const head = f.ctx.headerHTML('vip');
  assert.match(head, /href="\/#\/vip"[^>]*aria-current="page"/);
  assert.match(head, /nav-label">VIP</);
  f.state.FX.features = { vip: false };
  assert.ok(!f.ctx.headerHTML('home').includes('href="/#/vip"'));

  assert.match(sources['app.js'], /h === 'vip' && typeof showVip === 'function'/);
  assert.match(sources['app.js'], /src\.vipTarget/);
  assert.match(sources['app.js'], /\/api\/vip\/compare/);
  assert.match(sources['features.js'], /FX_FEATURE_NAV = \[.*'\/#\/vip', 'vip'/);
  assert.match(sources['features.js'], /\/api\/vip\/config/);
  assert.match(sources['features.js'], /\/api\/vip\/config\/reset/);
  assert.match(sources['features.js'], /\/api\/vip\/search/);
  assert.match(sources['features.js'], /\/api\/vip\/compare/);
  assert.match(sources['features.js'], /window\.showVip = fxVipShow/);
  assert.match(sources['features.js'], /fxVipOpenEmbed/);
  assert.match(sources['features.js'], /data-fx-vip-save/);
  assert.match(sources['features.js'], /解析地址前缀会与影片链接直接拼接/);
  assert.match(sources['styles.css'], /\.fx-vip-page \{/);
  assert.match(sources['styles.css'], /\.fx-vip-sites \{/);
  assert.match(sources['styles.css'], /\.fx-vip-line-item \{/);
  assert.match(sources['styles.css'], /\.fx-vip-result \{/);
  assert.match(sources['styles.css'], /\.fx-vip-cmp-row \{/);
  assert.match(sources['styles.css'], /\.fx-vip-embed \{/);
});

test('fullscreen controls auto-hide, next/prev episode shortcuts and volume slider work', async () => {
  const f = playerFrontend();
  const eps = [{ name: '第01集' }, { name: '第02集' }, { name: '第03集' }];
  const source = { id: 's1', enabled: true, kind: 'mp4', label: '主线', episodes: eps };
  f.open('mp4', '/g/movie.mp4', { titleId: 'tv', titleName: '测试剧', source, episodeIndex: 0, episodeName: '第01集' });
  assert.ok(f.get('p-prev'));
  assert.ok(f.get('p-next'));
  assert.ok(f.get('p-b-next'));
  assert.match(f.elements.get('player-root').innerHTML, /id="p-prev"[^>]*disabled>上一集/);
  assert.match(f.elements.get('player-root').innerHTML, /id="p-next"[^>]*>下一集/);
  assert.match(f.elements.get('player-root').innerHTML, /id="p-b-next"[^>]*>下一集/);
  assert.ok(f.get('p-volume'));

  // 下一集快捷按钮：首集可前进，末集禁用并提示。
  const opened = [];
  f.ctx.createSessionFor = async (src, sel) => ({ playUrl: '/g/next', episodeIndex: sel.index, episodeName: eps[sel.index].name });
  f.ctx.openPlayer = (opts) => opened.push(opts);
  f.get('p-next').onclick({ stopPropagation() {} });
  await flush();
  assert.equal(opened.length, 1);
  assert.equal(opened[0].episodeIndex, 1);
  assert.equal(opened[0].episodeName, '第02集');
  opened.length = 0;
  f.get('p-b-next').onclick({ stopPropagation() {} });
  await flush();
  assert.equal(opened.length, 1);
  assert.equal(opened[0].episodeIndex, 1);
  opened.length = 0;
  f.get('p-prev').onclick({ stopPropagation() {} });
  await flush();
  assert.equal(opened.length, 0);
  assert.ok(f.notices.some((n) => /已经是第一集/.test(n)));

  // 末集状态：下一集按钮渲染为 disabled。
  const last = playerFrontend();
  last.open('mp4', '/g/movie.mp4', { titleId: 'tv', titleName: '测试剧', source, episodeIndex: 2, episodeName: '第03集' });
  const lastMarkup = last.elements.get('player-root').innerHTML;
  assert.match(lastMarkup, /id="p-next"[^>]*disabled>下一集/);
  assert.match(lastMarkup, /id="p-b-next"[^>]*disabled>下一集/);
  assert.match(lastMarkup, /id="p-prev"[^>]*>上一集/);
  assert.equal(last.get('p-next').disabled, true);

  // 音量滑条与静音联动、偏好持久化。
  const vf = playerFrontend();
  vf.open('mp4', '/g/movie.mp4');
  const vol = vf.get('p-volume');
  vol.value = '0.35';
  vol.oninput();
  assert.ok(Math.abs(vf.video.volume - 0.35) < 0.001);
  assert.equal(vf.video.muted, false);
  assert.equal(vf.ctx.getPrefs().playerVolume, 0.35);
  vol.value = '0';
  vol.onchange();
  assert.equal(vf.video.muted, true);
  assert.equal(vf.ctx.getPrefs().playerMuted, true);
  vol.value = '0.8';
  vol.oninput();
  assert.equal(vf.video.muted, false);
  assert.equal(vf.ctx.getPrefs().playerMuted, false);
  assert.equal(vf.ctx.getPrefs().playerVolume, 0.8);

  // 全屏控制栏：3 秒无操作自动隐藏；触摸/点击画面唤回且不误触发暂停；暂停时常显；隐藏时双击仍退出全屏。
  const p = playerFrontend();
  p.open('mp4', '/g/movie.mp4');
  p.video.readyState = 4; p.video.paused = false; p.video.emit('playing');
  let exits = 0;
  p.ctx.document.exitFullscreen = () => { exits++; p.ctx.document.fullscreenElement = null; return Promise.resolve(); };
  p.ctx.document.fullscreenElement = p.ctx.document.body;
  p.ctx.document.dispatch('fullscreenchange');
  assert.equal(p.state.P.controlsHidden, false);
  p.time.advance(2900);
  assert.equal(p.state.P.controlsHidden, false);
  p.time.advance(200);
  assert.equal(p.state.P.controlsHidden, true);
  // touch activity reveals and restarts timer.
  p.touch('touchstart', { target: p.video, touches: [], cancelable: true, preventDefault() {} });
  assert.equal(p.state.P.controlsHidden, false);
  p.time.advance(3100);
  assert.equal(p.state.P.controlsHidden, true);
  // Clicking surface while hidden only reveals controls, never toggles playback.
  const pauses = p.video.pauses;
  p.click();
  p.time.advance(400);
  assert.equal(p.state.P.controlsHidden, false);
  assert.equal(p.video.paused, false);
  assert.equal(p.video.pauses, pauses);
  assert.equal(p.state.P.userPaused, false);
  p.time.advance(3100);
  assert.equal(p.state.P.controlsHidden, true);
  // Mouse movement also reveals.
  p.touch('pointermove', { target: p.video });
  assert.equal(p.state.P.controlsHidden, false);
  p.time.advance(3100);
  assert.equal(p.state.P.controlsHidden, true);
  // Double click while hidden still exits fullscreen.
  p.click(); p.click();
  await flush();
  assert.equal(exits, 1);
  assert.equal(p.ctx.document.fullscreenElement, null);
  assert.equal(p.state.P.controlsHidden, false);
  assert.equal(p.video.paused, false);
  // Paused playback keeps controls visible and does not start the idle timer.
  p.ctx.document.fullscreenElement = p.ctx.document.body;
  p.ctx.document.dispatch('fullscreenchange');
  p.get('p-b-play').onclick({ stopPropagation() {} });
  assert.equal(p.video.paused, true);
  assert.equal(p.state.P.controlsHidden, false);
  p.time.advance(6000);
  assert.equal(p.state.P.controlsHidden, false);
  // Leaving fullscreen always clears hidden state.
  p.ctx.document.fullscreenElement = null;
  p.ctx.document.dispatch('fullscreenchange');
  assert.equal(p.state.P.controlsHidden, false);

  const css = sources['styles.css'];
  assert.match(css, /\.player\.is-fs\.is-idle \.player-top, \.player:fullscreen\.is-idle \.player-top \{ opacity: 0; pointer-events: none;/);
  assert.match(css, /\.player\.is-fs\.is-idle \.player-bottom/);
  assert.match(css, /\.player\.is-fs\.is-idle \.fx-player-tools/);
  assert.match(css, /\.player-volume \{/);
  assert.match(sources['app.js'], /const CONTROLS_IDLE_MS = 3000;/);
  assert.match(sources['app.js'], /const noteControlsActivity = \(\) =>/);
  assert.match(sources['app.js'], /id="p-prev"/);
  assert.match(sources['app.js'], /id="p-next"/);
  assert.match(sources['app.js'], /id="p-b-next"/);
  assert.match(sources['app.js'], /id="p-volume"/);
  assert.match(sources['app.js'], /全屏时控制栏 3 秒无操作自动隐藏/);
  assert.match(sources['features.js'], /label: '下一集'/);
  assert.match(sources['features.js'], /label: '上一集'/);
});

test('VIP page keeps search/play history, recommends history and hot shows, and auto-compares best resource', async () => {
  const f = frontend();
  f.ctx.location.hash = '#/vip';
  f.elements.set('fx-vip-body', element());
  f.state.FX.features = { vip: true };
  const st = f.ctx.fxVipState();

  // 搜索历史：去重、置顶、删除与清空，持久化到本地存储。
  f.ctx.fxVipAddSearchHist('三体');
  f.ctx.fxVipAddSearchHist('狂飙');
  f.ctx.fxVipAddSearchHist('三体');
  assert.equal(JSON.stringify(st.searchHist), JSON.stringify(['三体', '狂飙']));
  assert.match(f.ctx.localStorage.getItem('qqtv_vip_search_history') || '', /三体/);
  f.ctx.fxVipRemoveSearchHist('狂飙');
  assert.equal(JSON.stringify(st.searchHist), JSON.stringify(['三体']));
  f.ctx.fxVipAddSearchHist('狂飙');
  f.ctx.fxVipClearSearchHist();
  assert.equal(st.searchHist.length, 0);
  f.ctx.fxVipAddSearchHist('三体');
  f.ctx.fxVipAddSearchHist('狂飙');

  // 播放历史：同地址去重置顶，字段完整并可单条删除/清空。
  f.ctx.fxVipRecordPlay({ targetUrl: 'https://v.qq.com/x/cover/a.html', title: '三体', poster: 'http://img/a.jpg', platform: 'tencent', platformName: '腾讯视频', type: '电视剧', year: '2023', episodes: 30, lineName: '纯净1', lineIndex: 0 });
  f.ctx.fxVipRecordPlay({ targetUrl: 'https://www.iqiyi.com/a_b.html', title: '狂飙', lineName: '臻享解析', lineIndex: 1 });
  f.ctx.fxVipRecordPlay({ targetUrl: 'https://v.qq.com/x/cover/a.html', title: '三体', poster: 'http://img/a.jpg', platform: 'tencent', platformName: '腾讯视频', lineName: '臻享解析', lineIndex: 1 });
  assert.equal(st.playHist.length, 2);
  assert.equal(st.playHist[0].targetUrl, 'https://v.qq.com/x/cover/a.html');
  assert.equal(st.playHist[0].lineName, '臻享解析');
  assert.equal(st.playHist[0].platformName, '腾讯视频');
  assert.match(f.ctx.localStorage.getItem('qqtv_vip_play_history') || '', /狂飙/);
  assert.equal(f.ctx.fxVipPickBestResult([{ title: '三体番外', url: 'u1', episodes: 1 }, { title: '《三体》', url: 'u2', episodes: 30, year: '2023' }, { title: '三体2', url: 'u3' }], '三体').url, 'u2');
  assert.equal(f.ctx.fxVipPickBestResult([{ title: '狂飙', url: 'u1' }], '三体'), null);
  assert.equal(f.ctx.fxVipPickBestResult([], '三体'), null);

  // 页面渲染：搜索历史标签、观看历史优选、最近播放与推荐热播。
  st.config = {
    categories: [{ id: 'all', name: 'All' }, { id: 'video', name: '视频' }],
    platforms: [{ name: '腾讯视频', url: 'https://v.qq.com/', category: 'video', canvip: 1 }],
    lines: [{ name: '纯净1', url: 'https://im1907.top/?jx=' }],
    custom: false,
  };
  st.draft = [{ name: '纯净1', url: 'https://im1907.top/?jx=' }];
  st.cat = 'all'; st.query = ''; st.searched = false; st.searchLoading = false; st.searchError = ''; st.searchItems = []; st.searchErrors = null; st.compare = null;
  st.historyItems = [{ title: '三体<历史>', poster: 'http://img/a.jpg', episodeName: '第2集', year: '2023' }];
  st.hotItems = [{ title: '狂飙', poster: 'http://img/b.jpg', year: '2023', latestEpisode: '更新至 39 集' }];
  st.historyLoading = false; st.hotLoading = false;
  const page = f.ctx.fxVipPageHTML();
  assert.match(page, /搜索历史/);
  assert.match(page, /data-fx-vip-shist-q="三体"/);
  assert.match(page, /data-fx-vip-shist-del="狂飙"/);
  assert.match(page, /data-fx-vip-shist-clear/);
  assert.match(page, /根据观看历史优选/);
  assert.match(page, /data-fx-vip-auto-title="三体&lt;历史&gt;"/);
  assert.match(page, /自动播放最近观看/);
  assert.match(page, /最近播放/);
  assert.match(page, /data-fx-vip-replay="0"/);
  assert.match(page, /data-fx-vip-play-del="0"/);
  assert.match(page, /data-fx-vip-play-clear/);
  assert.match(page, /推荐热播/);
  assert.match(page, /data-fx-vip-auto-title="狂飙"/);
  assert.match(page, /第2集/);
  assert.match(page, /更新至 39 集/);
  assert.match(page, /腾讯视频/);
  assert.ok(!page.includes('三体<历史>'));

  // 热播/观看历史接口加载后填充推荐区。
  st.historyItems = []; st.hotItems = [];
  f.ctx.api = async (u) => {
    if (u.startsWith('/api/history')) return { items: [{ title: '三体', poster: 'http://p/x.jpg', episodeName: '第1集' }] };
    if (u.startsWith('/api/hot')) return { items: [{ title: '狂飙', poster: 'http://p/y.jpg', year: '2023' }] };
    return {};
  };
  await f.ctx.fxVipLoadRecs();
  assert.equal(st.historyItems.length, 1);
  assert.equal(st.hotItems.length, 1);
  assert.match(f.elements.get('fx-vip-body').innerHTML, /根据观看历史优选/);
  assert.match(f.elements.get('fx-vip-body').innerHTML, /推荐热播/);

  // 根据标题自动搜索、自动挑选最佳匹配结果、自动对比并播放最优资源，同时记录搜索与播放历史。
  st.searchHist = []; st.playHist = []; st.searchItems = []; st.searched = false; st.compare = null; st.autoBusy = ''; st.query = '';
  const calls = [], opened = [];
  f.ctx.openPlayer = (opts) => opened.push(opts);
  f.ctx.api = async (u, opts) => {
    calls.push({ u, opts });
    if (u.indexOf('/api/vip/search') === 0) {
      return {
        ok: true, results: [
          { title: '三体温情版', url: 'https://v.qq.com/x/page/other.html', platform: 'tencent', platformName: '腾讯视频', poster: 'http://img/o.jpg', year: '2024', type: '电视剧', episodes: 1 },
          { title: '三体', url: 'https://v.qq.com/x/cover/abc.html', platform: 'tencent', platformName: '腾讯视频', poster: 'http://img/a.jpg', year: '2023', type: '电视剧', episodes: 30 },
          { title: '三体', url: 'https://www.iqiyi.com/a_b.html', platform: 'iqiyi', platformName: '爱奇艺', poster: 'http://img/b.jpg', year: '2023', type: '电视剧', episodes: 30 },
        ],
      };
    }
    if (u === '/api/vip/compare') {
      return {
        ok: true, targetUrl: 'https://v.qq.com/x/cover/abc.html', title: '三体', bestLineIndex: 0,
        results: [
          { lineIndex: 0, name: '纯净1', ok: true, mode: 'stream', kind: 'hls', qualityHeight: 1080, qualityLabel: '1080P', ttfbMs: 80, ms: 180, kbps: 3200, playUrl: '/g/tok/start', parseUrl: 'https://im1907.top/?jx=x' },
          { lineIndex: 1, name: '臻享解析', ok: true, mode: 'embed', ttfbMs: 140, ms: 320, parseUrl: 'https://aibox.eu.org/?url=x' },
        ],
      };
    }
    return {};
  };
  await f.ctx.fxVipAutoPlayByTitle('三体');
  assert.ok(calls.some((c) => /^\/api\/vip\/search\?q=/.test(c.u) && /platform=all/.test(c.u)));
  const cmpCall = calls.find((c) => c.u === '/api/vip/compare');
  assert.ok(cmpCall, 'expected compare request');
  assert.equal(cmpCall.opts.method, 'POST');
  assert.equal(cmpCall.opts.body.url, 'https://v.qq.com/x/cover/abc.html');
  assert.equal(opened.length, 1);
  assert.equal(opened[0].titleName, '三体');
  assert.equal(opened[0].playUrl, '/g/tok/start');
  assert.equal(opened[0].source.vipTarget, 'https://v.qq.com/x/cover/abc.html');
  assert.equal(st.searchHist[0], '三体');
  assert.equal(st.playHist.length, 1);
  assert.equal(st.playHist[0].title, '三体');
  assert.equal(st.playHist[0].lineName, '纯净1');
  assert.equal(st.playHist[0].poster, 'http://img/a.jpg');
  assert.equal(st.playHist[0].platformName, '腾讯视频');
  assert.equal(st.autoBusy, '');
  st.playHist = [];
  f.ctx.fxVipDeletePlayHist(0);
  assert.equal(st.playHist.length, 0);
  f.ctx.fxVipRecordPlay({ targetUrl: 'https://v.qq.com/x/cover/a.html', title: '三体', lineName: '纯净1', lineIndex: 0 });
  f.ctx.fxVipClearPlayHist();
  assert.equal(st.playHist.length, 0);

  assert.match(sources['features.js'], /VIP_SEARCH_HIST_KEY = 'qqtv_vip_search_history'/);
  assert.match(sources['features.js'], /VIP_PLAY_HIST_KEY = 'qqtv_vip_play_history'/);
  assert.match(sources['features.js'], /\/api\/hot\?deviceId=/);
  assert.match(sources['features.js'], /\/api\/history\?deviceId=/);
  assert.match(sources['features.js'], /根据观看历史优选/);
  assert.match(sources['features.js'], /推荐热播/);
  assert.match(sources['features.js'], /最近播放/);
  assert.match(sources['features.js'], /fxVipAutoPlayByTitle/);
  assert.match(sources['styles.css'], /\.fx-vip-mini \{/);
  assert.match(sources['styles.css'], /\.fx-vip-mini-row \{/);
  assert.match(sources['styles.css'], /\.fx-vip-shist \{/);
  assert.ok(!sources['features.js'].includes('>×</button>'));
});

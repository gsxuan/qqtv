'use strict';
// Dependency-free runtime tests: execute the production classic script, not copies.
const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const source = fs.readFileSync(path.resolve(__dirname, '../web/features.js'), 'utf8');
const decode = (s) => String(s).replace(/&quot;/g, '"').replace(/&#39;|&#x27;/g, "'").replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&amp;/g, '&');
const escape = (s) => String(s ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;');
const plain = (v) => JSON.parse(JSON.stringify(v));
function deferred() { let resolve, reject; const promise = new Promise((a, b) => { resolve = a; reject = b; }); return { promise, resolve, reject }; }
async function flush() { for (let i = 0; i < 40; i++) await Promise.resolve(); }
function harness() {
  const elements = new Map(), notices = [], calls = [], opened = [], timers = new Map();
  let timer = 0;
  class Element {
    constructor(tag = 'div') { this.tagName = tag.toUpperCase(); this.children = []; this.dataset = {}; this.attributes = {}; this.style = {}; this.disabled = false; this.isConnected = false; this.value = ''; this.textContent = ''; this.classList = { add() {}, remove() {}, toggle() {} }; }
    set innerHTML(html) {
      for (const child of this.children) child.remove();
      this.children = []; this.html = html;
      for (const match of String(html).matchAll(/<(button|input|div|link|span|section|select)\b([^>]*)>/g)) {
        const child = new Element(match[1]);
        for (const attr of match[2].matchAll(/([\w-]+)="([^"]*)"/g)) child.setAttribute(attr[1], decode(attr[2]));
        if (/\sdisabled(?:\s|$)/.test(match[2])) child.disabled = true;
        child.isConnected = this.isConnected;
        child.parent = this;
        this.children.push(child);
        if (child.id) elements.set(child.id, child);
      }
    }
    get innerHTML() { return this.html || ''; }
    setAttribute(name, value) { this.attributes[name] = String(value); if (name === 'id') this.id = value; if (name === 'class') this.className = value; if (name === 'value') this.value = value; if (name.startsWith('data-')) this.dataset[name.slice(5).replace(/-([a-z])/g, (_, x) => x.toUpperCase())] = value; }
    matches(selector) { if (selector[0] === '#') return this.id === selector.slice(1); if (selector[0] === '.') return (this.className || '').split(' ').includes(selector.slice(1)); const m = selector.match(/^\[([^\]]+)\]$/); return m ? Object.hasOwn(this.attributes, m[1]) : false; }
    querySelectorAll(selector) { return this.children.flatMap((c) => [...(c.matches(selector) ? [c] : []), ...c.querySelectorAll(selector)]); }
    querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
    addEventListener() {}
    focus() { this.focused = true; }
    setSelectionRange() {}
    appendChild(child) { child.isConnected = true; for (const c of child.children) c.isConnected = true; child.parent = this; this.children.push(child); if (child.id) elements.set(child.id, child); }
    remove() { this.isConnected = false; for (const c of this.children) c.remove(); if (this.id && elements.get(this.id) === this) elements.delete(this.id); }
  }
  const node = (id) => { const el = new Element(); el.id = id; el.isConnected = true; elements.set(id, el); return el; };
  const app = node('app'), body = node('fx-live-body'), playerRoot = node('player-root');
  for (const id of ['fx-live-tabs', 'fx-live-groups', 'fx-live-sub', 'fx-live-probe', 'fx-live-rank', 'fx-live-clear', 'fx-live-pref-status', 'fx-live-probe-status', 'fx-live-epg-status']) node(id);
  const document = { head: new Element('head'), body: new Element('body'), getElementById: (id) => elements.get(id) || null, createElement: (tag) => new Element(tag), querySelectorAll: () => [] };
  document.head.isConnected = document.body.isConnected = true;
  const P = { generation: 0, open: false, video: null };
  const base = (opts) => { opened.push(opts); P.open = true; P.generation++; P.video = {}; const button = node('p-switch'); button.onclick = () => notices.push('VOD switch'); };
  const ctx = vm.createContext({ document, console, location: { hash: '#/live', pathname: '/' }, S: { deviceId: 'device /<&' }, P, appEl: app, playerRoot,
    esc: escape, headerHTML: () => '', openPlayer: base, closePlayerIfOpen: () => { P.open = false; P.generation++; }, toast: (m) => notices.push(m),
    $: (selector) => elements.get(selector.replace(/^#/, '')) || null, api: async (url, opts) => { calls.push({ url, opts }); throw new Error('Unexpected API: ' + url); },
    setTimeout(fn) { const id = ++timer; timers.set(id, fn); return id; }, clearTimeout(id) { timers.delete(id); },
    setInterval() { return 0; }, clearInterval() {}, scrollTo() {}, confirm: () => true, localStorage: { getItem: () => null, setItem() {} },
  });
  ctx.window = ctx;
  vm.runInContext(source.split("window.addEventListener('hashchange', fxAfterRoute);")[0], ctx, { filename: 'web/features.js' });
  const { FX, FX_ORIG } = vm.runInContext('({ FX, FX_ORIG })', ctx);
  ctx.fxEnhancePlayer = () => {};
  const channels = [{ id: 'a', name: 'Alpha', group: 'News', lines: [{ id: 'a1', label: '主线', kind: 'hls' }, { id: 'a2', label: '备用', kind: 'hls' }, { id: 'a3', label: '备用 2', kind: 'hls' }] }, { id: 'b', name: 'Beta', group: 'Sport', lines: [{ id: 'b1', label: '线路', kind: 'hls' }] }];
  FX.live = { total: 2, groups: [{ name: 'News', channels: [channels[0]] }, { name: 'Sport', channels: [channels[1]] }] };
  function api(fn) { ctx.api = async (url, opts) => { calls.push({ url, opts }); return fn(url, opts); }; }
  function close() { P.open = false; P.video = null; P.generation++; }
  return { ctx, FX, FX_ORIG, P, elements, body, app, node, channels, opened, calls, notices, api, close, timers };
}

test('preferences and favorite add/remove use the agreed device API', async () => {
  const f = harness(); let favorite = false;
  f.api((url, opts) => {
    if (url.startsWith('/api/live/preferences?')) return { favorites: favorite ? [{ channelId: 'a', at: 1 }] : [], recent: [{ channelId: 'b', at: 2 }] };
    assert.equal(url.split('?')[0], '/api/live/favorites'); favorite = opts.method === 'POST'; return { ok: true };
  });
  await f.ctx.fxLoadLivePreferences();
  assert.equal(f.FX.livePrefs.recent[0].channelId, 'b');
  const button = f.node('favorite-button');
  await f.ctx.fxChangeLivePreference('favorites', 'a', button);
  const add = f.calls.find((c) => c.opts?.method === 'POST');
  assert.equal(add.url, '/api/live/favorites'); assert.deepEqual(plain(add.opts.body), { deviceId: f.ctx.S.deviceId, channelId: 'a' });
  assert.equal(f.FX.livePrefs.favorites.length, 1); assert.equal(button.disabled, false);
  await f.ctx.fxChangeLivePreference('favorites', 'a', button);
  const remove = f.calls.find((c) => c.opts?.method === 'DELETE');
  assert.equal(remove.url, '/api/live/favorites?deviceId=device%20%2F%3C%26&channelId=a');
  assert.equal(f.FX.livePrefs.favorites.length, 0);
});

test('recent delete one/clear all, mutation error and preferences errors restore controls', async () => {
  const f = harness(), button = f.node('recent-button');
  f.FX.livePrefs.recent = [{ channelId: 'a', at: 2 }, { channelId: 'b', at: 1 }];
  f.api((url) => url.startsWith('/api/live/preferences') ? { favorites: [], recent: f.FX.livePrefs.recent } : { ok: true });
  await f.ctx.fxChangeLivePreference('recent', 'a', button);
  assert.deepEqual(plain(f.FX.livePrefs.recent), [{ channelId: 'b', at: 1 }]);
  await f.ctx.fxChangeLivePreference('recent', '', button);
  assert.equal(f.FX.livePrefs.recent.length, 0);
  assert.deepEqual(f.calls.filter((c) => c.opts?.method === 'DELETE').map((c) => c.url), ['/api/live/history?deviceId=device%20%2F%3C%26&channelId=a', '/api/live/history?deviceId=device%20%2F%3C%26']);
  f.api(() => { throw new Error('<network>'); });
  await f.ctx.fxChangeLivePreference('recent', 'b', button);
  assert.equal(button.disabled, false); assert.match(f.notices[0], /操作失败/);
  await f.ctx.fxLoadLivePreferences();
  assert.equal(f.FX.livePrefsError, '<network>');
  assert.match(f.elements.get('fx-live-pref-status').innerHTML, /&lt;network&gt;/);
});

test('group/name/favorite/recent filtering and health ranking are stable and escaped', () => {
  const f = harness();
  f.FX.livePrefs = { favorites: [{ channelId: 'b', at: new Date().toISOString() }], recent: [{ channelId: 'a', at: new Date(Date.now() - 2000).toISOString() }, { channelId: 'b', at: new Date().toISOString() }] };
  f.FX.liveTab = 'favorites'; assert.deepEqual(f.ctx.fxVisibleLiveChannels().map((x) => x.id).join(','), 'b');
  f.FX.liveTab = 'recent'; assert.equal(f.ctx.fxVisibleLiveChannels().map((x) => x.id).join(','), 'b,a');
  f.FX.liveGroup = 'News'; assert.equal(f.ctx.fxVisibleLiveChannels().length, 1);
  f.FX.liveGroup = ''; f.FX.liveQuery = ' ALP '; assert.equal(f.ctx.fxVisibleLiveChannels()[0].id, 'a');
  f.FX.liveQuery = ''; f.FX.liveRank = true;
  f.FX.liveHealth = [{ channelId: 'a', lineId: 'a1', ok: true, ttfbMs: 10, at: new Date(Date.now() - 2000).toISOString() }, { channelId: 'a', lineId: 'a1', ok: false, error: '<failed>', at: new Date().toISOString() }, { channelId: 'b', lineId: 'b1', ok: true, ttfbMs: 20, at: new Date().toISOString() }];
  assert.equal(f.ctx.fxVisibleLiveChannels().map((x) => x.id).join(','), 'b,a');
  const html = f.ctx.fxLiveChannelHTML({ ...f.channels[0], id: '"<id>', name: '<script>bad</script>', lines: [{ id: '"<line>', label: '<img onerror=x>' }], now: { start: 1, stop: 2, title: '<title>' } });
  assert.ok(!html.includes('<script>')); assert.match(html, /&lt;script&gt;/); assert.match(html, /&quot;&lt;line&gt;/); assert.match(html, /type="button"/); assert.ok(!html.includes('<div class="fx-ch-card" data-fx-live-play'));
  assert.match(html, /<button type="button" class="fx-ch-stage" data-fx-live-play="&quot;&lt;id&gt;"/);
  assert.match(f.ctx.fxLiveIssuesHTML([{ name: '<source>', error: '<fail>' }]), /&lt;fail&gt;/);
});

test('live cards render in bounded chunks and load more on demand', () => {
  const f = harness();
  const channels = Array.from({ length: 130 }, (_, i) => ({ id: 'ch' + i, name: '频道 ' + i, group: 'G', lines: [{ id: 'l' + i, label: '线路', kind: 'hls' }] }));
  f.FX.live = { total: 130, groups: [{ name: 'G', channels }] };
  f.FX.liveLimit = 48;
  f.ctx.fxRenderLive();
  assert.equal((f.body.innerHTML.match(/class="fx-ch-stage"/g) || []).length, 48);
  assert.match(f.body.innerHTML, /data-fx-live-more/);
  assert.match(f.body.innerHTML, /剩余 82 个/);
  assert.equal(typeof f.body.onclick, 'function');
  const more = { closest: (sel) => sel === '[data-fx-live-more]' ? more : null };
  f.body.onclick({ target: more });
  assert.equal((f.body.innerHTML.match(/class="fx-ch-stage"/g) || []).length, 96);
  f.body.onclick({ target: more });
  assert.equal((f.body.innerHTML.match(/class="fx-ch-stage"/g) || []).length, 130);
  assert.ok(!f.body.innerHTML.includes('data-fx-live-more'));
});

test('health parses real Go timestamps, ignores stale measurements and uses the latest sample', () => {
  const f = harness(), at = new Date().toISOString();
  f.FX.liveHealth = [{ channelId: 'a', lineId: 'a1', ok: true, ttfbMs: 1, at: new Date(Date.now() - 360000).toISOString() }, { channelId: 'b', lineId: 'b1', ok: true, ttfbMs: 20, at }];
  assert.equal(f.ctx.fxBestLiveHealth('a'), null);
  assert.equal(f.ctx.fxBestLiveHealth('b').at, at);
  assert.ok(!f.ctx.fxLiveHealthLabel(f.FX.liveHealth[1]).includes('Invalid Date'));
  assert.match(f.ctx.fxLiveHealthLabel(f.FX.liveHealth[1]), /采样/);
});

test('probe caps channel IDs at 20 and declares server bounds without upstream fetches', async () => {
  const f = harness(), pending = deferred();
  f.FX.live.groups = [{ name: 'News', channels: Array.from({ length: 25 }, (_, i) => ({ id: 'c' + i, name: 'Channel ' + i, lines: [] })) }];
  f.api(() => pending.promise);
  const button = f.elements.get('fx-live-probe'), run = f.ctx.fxProbeLive(button);
  assert.equal(button.disabled, true); await f.ctx.fxProbeLive(button); assert.equal(f.calls.length, 1);
  assert.equal(f.calls[0].url, '/api/live/probe'); assert.equal(f.calls[0].opts.body.channelIds.length, 20); assert.equal(f.calls[0].opts.timeoutMs, 95000);
  assert.match(f.FX.liveProbeStatus, /60.*8.*70/); assert.match(f.FX.liveProbeStatus, /仅前 20/);
  pending.resolve({ results: [{ channelId: 'c0', lineId: 'l', ok: true, ttfbMs: 12, at: 1 }, { channelId: 'not-requested', ok: true }] }); await run;
  assert.equal(f.FX.liveHealth.length, 1); assert.equal(button.disabled, false); assert.match(f.FX.liveProbeStatus, /20 \/ 25/);
});

test('probe and channel load failures are visible; stale replies cannot update a replaced page', async () => {
  const f = harness(); f.api(() => { throw new Error('<offline>'); });
  await f.ctx.fxProbeLive(f.elements.get('fx-live-probe'));
  assert.equal(f.FX.liveProbeBusy, false); assert.equal(f.elements.get('fx-live-probe').disabled, false); assert.match(f.FX.liveProbeStatus, /检测失败/);
  await f.ctx.fxLoadLive(); assert.match(f.body.innerHTML, /&lt;offline&gt;/);
  const pending = deferred(); f.api(() => pending.promise); const old = f.FX.live;
  const load = f.ctx.fxLoadLive(); f.body.remove(); f.node('fx-live-body'); pending.resolve({ total: 99, groups: [] }); await load;
  assert.equal(f.FX.live, old);
});

test('history is sent once only after real onPlaying, including a failover', async () => {
  const f = harness();
  f.api((url, opts) => {
    if (url === '/api/live/session') return { playUrl: '/g/live/test', lineId: opts.body.lineId || 'a1', lines: f.channels[0].lines, kind: 'hls' };
    if (url === '/api/live/history') return { ok: true };
    if (url.startsWith('/api/live/preferences')) return { favorites: [], recent: [{ channelId: 'a', at: 1 }] };
    throw new Error(url);
  });
  await f.ctx.fxPlayLive(f.channels[0]);
  assert.equal(f.calls.length, 1); assert.equal(f.opened[0].live, true);
  f.opened[0].onPlaying(); f.opened[0].onPlaying(); await flush();
  assert.equal(f.calls.filter((c) => c.url === '/api/live/history').length, 1);
  assert.deepEqual(plain(f.calls.find((c) => c.url === '/api/live/history').opts.body), { deviceId: f.ctx.S.deviceId, channelId: 'a' });
  assert.equal(f.opened[0].onError('fatal'), true); await flush();
  f.opened[1].onPlaying(); await flush();
  assert.equal(f.calls.filter((c) => c.url === '/api/live/history').length, 1);
  assert.equal(f.FX.livePrefs.recent[0].channelId, 'a');
});

test('fatal/stall failover visits every line at most once and retains catchup range and timer', async () => {
  const f = harness();
  f.api((_url, opts) => ({ playUrl: '/g/live/' + (opts.body.lineId || 'a2'), lineId: opts.body.lineId || 'a2', lines: f.channels[0].lines }));
  await f.ctx.fxPlayLive(f.channels[0], 100, 200);
  assert.equal(f.opened[0].onError('HLS fatal'), true); await flush();
  assert.equal(f.opened[0].onError('late error'), false);
  assert.equal(f.opened[1].onError('stall'), true); await flush();
  assert.equal(f.opened[2].onError('fatal'), false);
  assert.deepEqual(f.calls.map((c) => c.opts.body.lineId || 'server'), ['server', 'a1', 'a3']);
  assert.ok(f.calls.every((c) => c.url === '/api/live/session' && c.opts.body.channelId === 'a' && c.opts.body.start === 100 && c.opts.body.stop === 200));
  assert.equal(f.opened[1].keepSleepTimer, true); assert.equal(f.opened[2].keepSleepTimer, true);
});

test('session errors are bounded; manual close, navigation, superseded playback reject late sessions', async () => {
  const f = harness(); f.api(() => ({ error: 'bad line' }));
  await f.ctx.fxPlayLive(f.channels[0], 0, 0, 'a1');
  assert.deepEqual(f.calls.map((c) => c.opts.body.lineId), ['a1', 'a2', 'a3']); assert.equal(f.opened.length, 0); assert.match(f.notices[0], /无法播放直播/);
  const requests = []; f.calls.length = 0; f.api(() => { const d = deferred(); requests.push(d); return d.promise; });
  const first = f.ctx.fxPlayLive(f.channels[0]), second = f.ctx.fxPlayLive(f.channels[1]);
  requests[1].resolve({ playUrl: '/g/b', lineId: 'b1' }); await second;
  requests[0].resolve({ playUrl: '/g/a', lineId: 'a1' }); await first; assert.equal(f.opened.length, 1);
  const next = f.ctx.fxPlayLive(f.channels[0]); f.close(); requests[2].resolve({ playUrl: '/g/a', lineId: 'a1' }); await next; assert.equal(f.opened.length, 1);
  const nav = f.ctx.fxPlayLive(f.channels[0]); f.ctx.location.hash = '#/'; requests[3].resolve({ playUrl: '/g/a', lineId: 'a1' }); await nav; assert.equal(f.opened.length, 1);
});

test('unidentified default session errors stop safely and descriptors limit total attempts to eight', async () => {
  const f = harness(); f.api(() => ({ error: 'unidentified line' }));
  await f.ctx.fxPlayLive(f.channels[0]); assert.equal(f.calls.length, 1); assert.equal(f.opened.length, 0);
  const lines = Array.from({ length: 12 }, (_, i) => ({ id: 'line' + i, label: 'Line ' + i }));
  f.calls.length = 0;
  f.api((_url, opts) => ({ playUrl: '/g/a', lineId: opts.body.lineId || 'line0', lines }));
  await f.ctx.fxPlayLive({ ...f.channels[0], lines });
  for (let i = 0; i < 7; i++) { assert.equal(f.opened.at(-1).onError('fatal'), true); await flush(); }
  assert.equal(f.opened.at(-1).onError('fatal'), false);
  assert.equal(f.calls.length, 8); assert.equal(new Set(f.calls.map((c) => c.opts.body.lineId || 'line0')).size, 8);
});

test('play action disables while busy and restores on session errors', async () => {
  const f = harness(), pending = deferred(), button = f.node('play-button'); f.api(() => pending.promise);
  const run = f.ctx.fxLivePlayButton(button, f.channels[0]);
  assert.equal(button.disabled, true); await f.ctx.fxLivePlayButton(button, f.channels[0]); assert.equal(f.calls.length, 1);
  pending.resolve({ error: 'offline' }); await run;
  assert.equal(button.disabled, false); assert.match(f.notices[0], /无法播放直播/);
});

test('pending failover does not reopen after manual close and ignores repeated errors', async () => {
  const f = harness(), pending = deferred(); let count = 0;
  f.api(() => ++count === 1 ? { playUrl: '/g/a', lineId: 'a1', lines: f.channels[0].lines } : pending.promise);
  await f.ctx.fxPlayLive(f.channels[0]); const opts = f.opened[0];
  assert.equal(opts.onError('fatal'), true); assert.equal(opts.onError('stall'), true); assert.equal(count, 2);
  f.close(); pending.resolve({ playUrl: '/g/a2', lineId: 'a2' }); await flush();
  assert.equal(f.opened.length, 1); opts.onPlaying(); assert.equal(f.calls.length, 2); assert.equal(opts.onError('late'), false);
});

test('live switch wrapper preserves VOD action and manual panel uses server sessions', async () => {
  const f = harness(); let switched = 0;
  f.ctx.openPlayer({ live: false, source: { id: 'vod' } }); f.elements.get('p-switch').onclick(); assert.equal(f.notices[0], 'VOD switch');
  f.ctx.openPlayer({ live: true, source: { id: 'live:a' }, onSwitch: () => switched++ });
  f.elements.get('p-switch').onclick({ stopPropagation() {} }); assert.equal(switched, 1);
  f.api((_url, opts) => ({ playUrl: '/g/a', lineId: opts.body.lineId || 'a1', lines: f.channels[0].lines }));
  await f.ctx.fxPlayLive(f.channels[0], 100, 200);
  const player = f.node('player'); player.className = 'player'; f.ctx.playerRoot.appendChild(player);
  f.opened.at(-1).onSwitch();
  const panel = f.elements.get('fx-live-line-modal'); assert.equal(panel.attributes.role, 'dialog');
  const buttons = panel.querySelectorAll('[data-fx-player-line]'); assert.equal(buttons.length, 3); assert.equal(buttons[0].focused, true);
  buttons[1].onclick(); await flush();
  assert.deepEqual(plain(f.calls.at(-1).opts.body), { channelId: 'a', start: 100, stop: 200, lineId: 'a2' });
  assert.equal(f.opened.at(-1).keepSleepTimer, true);
});

test('standalone EPG refresh reports source issues/zero configuration without Skills reload', async () => {
  const f = harness(), button = f.node('fx-live-epg-refresh');
  f.api((url) => url === '/api/live/epg/refresh' ? { ok: true, refreshed: 0, issues: [{ name: '<epg>', error: '<broken>' }] } : f.FX.live);
  await f.ctx.fxRefreshLiveEpg(button);
  assert.deepEqual(f.calls.map((c) => c.url), ['/api/live/epg/refresh', '/api/live/channels']);
  assert.match(f.FX.liveEpgStatus, /最后刷新/); assert.match(f.FX.liveEpgStatus, /未配置 EPG/); assert.match(f.FX.liveEpgStatus, /<broken>/); assert.equal(button.disabled, false);
  f.api(() => { throw new Error('offline'); }); await f.ctx.fxRefreshLiveEpg(button);
  assert.equal(button.disabled, false); assert.equal(button.textContent, '刷新节目单'); assert.match(f.FX.liveEpgStatus, /刷新失败/);
});

test('day guide renders escaped current/empty states, paginates, and checks catchup validity', async () => {
  const f = harness(); f.FX.liveTab = 'guide'; f.FX.liveGuideDate = '2026-12-01';
  const ch = { id: 'a', name: '<News>', group: '<Group>', catchup: true, catchupDays: 1, programs: [{ start: 90, stop: 110, title: '<Current>', desc: '<desc>' }, { start: 10, stop: 20, title: 'Past' }, { start: 120, stop: 130, title: 'Future' }] };
  f.api((url) => ({ date: '2026-12-01', total: 2, channels: url.includes('offset=0') ? [ch] : [{ id: 'b', name: 'Empty', programs: [] }], now: 100 }));
  await f.ctx.fxLoadLiveGuide();
  assert.match(f.body.innerHTML, /&lt;Current&gt;/); assert.match(f.body.innerHTML, /&lt;desc&gt;/); assert.match(f.body.innerHTML, /直播中/); assert.match(f.body.innerHTML, /fx-live-guide-more/);
  assert.equal(f.calls[0].url, '/api/live/guide?date=2026-12-01&offset=0&limit=40');
  const played = [], detailed = []; f.ctx.fxPlayLive = (...args) => played.push(args); f.ctx.fxLiveProgramDetail = (...args) => detailed.push(args);
  const buttons = f.body.querySelectorAll('[data-fx-guide-program]'); buttons[0].onclick(); buttons[1].onclick(); buttons[2].onclick();
  assert.equal(played.length, 2); assert.equal(played[0][1], undefined); assert.equal(played[0][2], undefined); assert.deepEqual(played[1].slice(1, 3), [10, 20]); assert.equal(detailed.length, 1);
  await f.ctx.fxLoadLiveGuide(true); assert.match(f.calls[1].url, /offset=1&limit=40/); assert.equal(f.FX.liveGuide.channels.length, 2); assert.match(f.body.innerHTML, /暂无节目数据/);
  for (const p of [{ start: 30, stop: 20 }, { start: -1, stop: 20 }, { start: 10, stop: 200 }, { start: -90000, stop: -89900 }]) assert.equal(f.ctx.fxCanLiveCatchup(ch, p, 100), false);
  assert.equal(f.ctx.fxCanLiveCatchup({ ...ch, catchupDays: 0 }, ch.programs[1], 100), false);
});

test('guide failures/retry, new dates and navigation reject old responses; EPG modal error is escaped', async () => {
  const f = harness(); f.FX.liveTab = 'guide'; f.api(() => { throw new Error('<guide failed>'); });
  await f.ctx.fxLoadLiveGuide(); assert.equal(f.FX.liveGuide.loading, false); assert.match(f.body.innerHTML, /&lt;guide failed&gt;/); assert.equal(f.body.querySelector('#fx-live-guide-load').disabled, false);
  const requests = []; f.api(() => { const d = deferred(); requests.push(d); return d.promise; });
  f.FX.liveGuideDate = '2026-12-01'; const old = f.ctx.fxLoadLiveGuide(); f.FX.liveGuideDate = '2026-12-02'; const latest = f.ctx.fxLoadLiveGuide();
  requests[1].resolve({ total: 0, channels: [], now: 100 }); await latest; requests[0].resolve({ total: 99, channels: [] }); await old;
  assert.equal(f.FX.liveGuide.date, '2026-12-02'); assert.equal(f.FX.liveGuide.total, 0);
  const nav = f.ctx.fxLoadLiveGuide(); f.body.remove(); requests[2].resolve({ total: 99, channels: [] }); await nav; assert.equal(f.FX.liveGuide.total, 0);
  f.node('fx-live-body'); f.FX.liveTab = 'all'; f.api(() => ({ error: '<epg failed>' })); await f.ctx.fxOpenEpgModal(f.channels[0]);
  const modal = f.elements.get('fx-epg-modal'); assert.match(modal.querySelector('#fx-epg-body').innerHTML, /&lt;epg failed&gt;/); assert.match(modal.innerHTML, /<button type="button"[^>]*id="fx-epg-play"/);
});

test('load sequence and page cleanup preserve source issues and honest empty setup', async () => {
  const f = harness(), requests = []; f.api(() => { const d = deferred(); requests.push(d); return d.promise; });
  const old = f.ctx.fxLoadLive(), latest = f.ctx.fxLoadLive(); requests[1].resolve({ total: 0, groups: [], issues: [{ name: 'Source', error: '<bad>' }] }); await latest;
  requests[0].resolve({ total: 100, groups: [] }); await old;
  assert.equal(f.FX.live.total, 0); assert.match(f.body.innerHTML, /&lt;bad&gt;/); assert.match(f.body.innerHTML, /添加直播源/); assert.ok(!f.body.innerHTML.includes('https://example.com/epg'));
  const modal = f.node('fx-epg-modal'); f.ctx.location.hash = '#/'; f.ctx.fxAfterRoute(); assert.equal(modal.isConnected, false); assert.equal(f.FX.livePlayback, null);
  assert.ok(!source.includes('/features.css'));
  const styles = fs.readFileSync(path.resolve(__dirname, '../web/styles.css'), 'utf8');
  assert.match(styles, /\.fx-live-toolbar/);
  assert.match(styles, /--player-toolbar-bottom/);
  assert.match(styles, /--player-tools-bottom/);
});

test('live cards expose quality, line chips and compare entry without unsafe markup', () => {
  const f = harness();
  const ch = { id: 'q', name: 'CCTV-1 综合', group: '央视频道', logo: 'https://example.com/logo.png?a=1&b=2', lines: [
    { id: 'l1', label: '高速云播', quality: '1080p' },
    { id: 'l2', label: '官方 4K', quality: '4k' },
    { id: 'l3', label: '标清备用', quality: 'sd' },
  ] };
  const html = f.ctx.fxLiveChannelHTML(ch);
  assert.match(html, /class="fx-ch-quality q-4k">4K</);
  assert.match(html, /class="fx-ch-mono" aria-hidden="true">C1</);
  assert.match(html, /class="fx-ch-logo" src="https:\/\/example\.com\/logo\.png\?a=1&amp;b=2"/);
  assert.match(html, /data-fx-live-compare="q"/);
  assert.match(html, /<i class="q-1080p">1080P<\/i><span>高速云播<\/span>/);
  assert.match(html, /<i class="q-4k">4K<\/i><span>官方 4K<\/span>/);
  assert.match(html, /尚未测速/);
  assert.equal(f.ctx.fxLiveQualityLabel('hd'), '高清');
  assert.equal(f.ctx.fxLiveQualityLabel('sd'), '标清');
  assert.ok(f.ctx.fxLiveQualityRank('4k') > f.ctx.fxLiveQualityRank('1080p'));
  assert.ok(f.ctx.fxLiveQualityRank('1080p') > f.ctx.fxLiveQualityRank('hd'));
  f.FX.live = { total: 1, groups: [{ name: '央视频道', channels: [ch] }] };
  const now = new Date().toISOString();
  f.FX.liveHealth = [
    { channelId: 'q', lineId: 'l1', ok: true, quality: '1080p', ttfbMs: 20, kbps: 8000, at: now },
    { channelId: 'q', lineId: 'l2', ok: true, quality: '4k', ttfbMs: 200, kbps: 3000, at: now },
    { channelId: 'q', lineId: 'l3', ok: true, quality: 'sd', ttfbMs: 5, kbps: 9000, at: now },
  ];
  assert.equal(f.ctx.fxPickBestLiveLine(ch).id, 'l2');
  assert.equal(f.ctx.fxBestLiveHealth('q').quality, '4k');
  assert.ok(f.ctx.fxCompareLiveHealth(f.FX.liveHealth[1], f.FX.liveHealth[0]) < 0);
  const healthy = f.ctx.fxLiveChannelHTML(ch, { favorites: new Set(), healthMap: f.ctx.fxLiveHealthMap() });
  assert.match(healthy, /fx-live-pill ok">可用/);
  assert.match(healthy, /fx-live-pill q-4k">4K/);
  assert.match(healthy, /fx-health-kv lat-mid">首包 <b>200<\/b><small>ms/);
  assert.match(healthy, /采样 <b>3\.0 Mbps<\/b>/);
  assert.match(healthy, /fx-live-health ok/);
});

test('live compare modal sorts by quality, probes, rerenders and plays selected or auto line', async () => {
  const f = harness(), ch = {
    id: 'a', name: 'Alpha', group: 'News', lines: [
      { id: 'a1', label: '高速云播', quality: '1080p', kind: 'hls' },
      { id: 'a2', label: '官方 4K', quality: '4k', kind: 'hls' },
      { id: 'a3', label: '标清', quality: 'sd', kind: 'hls' },
    ],
  };
  f.FX.live = { total: 2, groups: [{ name: 'News', channels: [ch] }, { name: 'Sport', channels: [f.channels[1]] }] };
  const now = new Date().toISOString();
  f.FX.liveHealth = [
    { channelId: 'a', lineId: 'a1', ok: true, quality: '1080p', ttfbMs: 18, kbps: 5000, at: now },
    { channelId: 'a', lineId: 'a2', ok: true, quality: '4k', ttfbMs: 120, kbps: 3000, at: now },
    { channelId: 'a', lineId: 'a3', ok: false, error: '<down>', at: now },
  ];
  f.ctx.fxOpenLiveCompareModal(ch);
  let wrap = f.elements.get('fx-live-compare-modal');
  assert.ok(wrap);
  let box = wrap.querySelector('#fx-live-compare-content');
  assert.match(box.innerHTML, /Alpha · 线路对比/);
  const rowIds = (html) => [...html.matchAll(/data-fx-compare-play="([^"]+)"/g)].map((m) => m[1]);
  assert.deepEqual(rowIds(box.innerHTML), ['a2', 'a1', 'a3']);
  assert.match(box.innerHTML, /智能优选/);
  assert.match(box.innerHTML, /&lt;down&gt;/);
  f.api((url, opts) => {
    assert.equal(url, '/api/live/probe');
    assert.deepEqual(plain(opts.body), { channelIds: ['a'] });
    assert.equal(opts.timeoutMs, 95000);
    return { results: [
      { channelId: 'a', lineId: 'a1', ok: true, ttfbMs: 12, kbps: 9000, quality: '1080p', at: now },
      { channelId: 'a', lineId: 'a2', ok: false, error: '<blocked>', at: now },
      { channelId: 'a', lineId: 'a3', ok: true, ttfbMs: 40, kbps: 2000, quality: 'sd', at: now },
    ] };
  });
  await box.querySelector('#fx-live-compare-probe').onclick();
  box = wrap.querySelector('#fx-live-compare-content');
  assert.match(box.innerHTML, /检测完成：2 \/ 3/);
  assert.match(box.innerHTML, /&lt;blocked&gt;/);
  assert.equal(f.ctx.fxPickBestLiveLine(ch).id, 'a1');
  assert.match(box.innerHTML, /q-1080p">1080P<\/span><span>高速云播<\/span><span class="fx-cmp-best">智能优选/);
  assert.equal(f.ctx.fxLiveLatestHealth('a', 'a2').ok, false);
  f.api((url, opts) => {
    if (url === '/api/live/session') return { playUrl: '/g/a', lineId: opts.body.lineId || 'a1', lines: ch.lines, kind: 'hls' };
    if (url === '/api/live/notify') return { ok: true };
    if (url === '/api/live/history') return { ok: true };
    if (url.startsWith('/api/live/preferences')) return { favorites: [], recent: [{ channelId: 'a', at: 1 }] };
    throw new Error(url);
  });
  const playBtn = box.querySelectorAll('[data-fx-compare-play]').find((b) => b.dataset.fxComparePlay === 'a1');
  assert.ok(playBtn);
  playBtn.onclick();
  await flush();
  assert.equal(f.calls.at(-1).url, '/api/live/session');
  assert.equal(f.calls.at(-1).opts.body.lineId, 'a1');
  assert.equal(f.opened.at(-1).live, true);
  assert.equal(f.elements.get('fx-live-compare-modal'), undefined);

  f.ctx.fxOpenLiveCompareModal(ch);
  wrap = f.elements.get('fx-live-compare-modal');
  f.api((url, opts) => {
    if (url === '/api/live/session') return { playUrl: '/g/a', lineId: opts.body.lineId || 'a1', lines: ch.lines, kind: 'hls' };
    if (url.startsWith('/api/live/preferences')) return { favorites: [], recent: [{ channelId: 'a', at: 1 }] };
    throw new Error(url);
  });
  wrap.querySelector('#fx-live-compare-auto').onclick();
  await flush();
  assert.equal(f.calls.at(-1).url, '/api/live/session');
  assert.equal(f.calls.at(-1).opts.body.lineId, undefined);
  assert.equal(f.elements.get('fx-live-compare-modal'), undefined);
});

test('live route cleanup closes compare modal too', () => {
  const f = harness();
  f.ctx.fxOpenLiveCompareModal(f.channels[0]);
  assert.ok(f.elements.get('fx-live-compare-modal'));
  f.ctx.location.hash = '#/';
  f.ctx.fxAfterRoute();
  assert.equal(f.elements.get('fx-live-compare-modal'), undefined);
  assert.equal(f.FX.livePlayback, null);
});

test('favorites page filters, sorts and clears search without reloading the list', async () => {
  const f = harness();
  Object.assign(f.ctx, { coverStyle: () => '', coverImgHTML: () => '', epContinueText: () => '', pct: () => 25, fmtRel: () => '刚刚', openTitleFromCard: () => {} });
  f.api((url) => {
    if (url.startsWith('/api/favorites?')) return { items: [
      { titleId: 'a', title: 'Alpha', rating: 6, at: '2026-01-01T00:00:00Z' },
      { titleId: 'b', title: 'Beta', rating: 9, at: '2026-02-01T00:00:00Z' },
    ] };
    if (url.startsWith('/api/live/preferences?')) return { favorites: [], recent: [] };
    throw new Error(url);
  });
  await f.ctx.showFavorites();
  const body = f.elements.get('fx-fav-body'), sub = f.elements.get('fx-fav-sub');
  const q = f.elements.get('fx-fav-q'), sort = f.elements.get('fx-fav-sort'), clear = f.elements.get('fx-fav-q-clear');
  assert.match(body.innerHTML, /Alpha/); assert.match(body.innerHTML, /Beta/);
  assert.match(sub.textContent, /共 2 部影片/);
  assert.equal(typeof body.onclick, 'function');
  q.value = 'bet'; q.oninput();
  assert.match(sub.textContent, /匹配 1 项/); assert.match(body.innerHTML, /Beta/); assert.ok(!body.innerHTML.includes('Alpha'));
  assert.equal(clear.hidden, false);
  q.value = 'zzz'; q.oninput();
  assert.match(body.innerHTML, /没有匹配/); assert.match(body.innerHTML, /data-fx-fav-reset/);
  clear.onclick();
  assert.equal(q.value, ''); assert.match(body.innerHTML, /Alpha/); assert.match(body.innerHTML, /Beta/);
  sort.value = 'rating'; sort.onchange();
  assert.ok(body.innerHTML.indexOf('Beta') < body.innerHTML.indexOf('Alpha'));
  sort.value = 'title'; sort.onchange();
  assert.ok(body.innerHTML.indexOf('Alpha') < body.innerHTML.indexOf('Beta'));
});

test('favorites page combines live channel favorites with search, play and remove', async () => {
  const f = harness();
  Object.assign(f.ctx, { coverStyle: () => '', coverImgHTML: () => '', epContinueText: () => '', pct: () => 25, fmtRel: () => '5 分钟前', openTitleFromCard: () => {} });
  const chA = { id: 'live-a', name: '央视一套', group: '央视', now: { title: '新闻联播' }, lines: [{ id: 'l1', label: '高清', quality: '1080p' }] };
  const chB = { id: 'live-b', name: '湖南卫视', group: '卫视', lines: [{ id: 'l2', label: '高清', quality: '720p' }] };
  let liveFavs = [
    { channelId: 'live-a', at: '2026-01-03T00:00:00Z' },
    { channelId: 'live-b', at: '2026-01-02T00:00:00Z' },
    { channelId: 'missing', at: '2026-01-01T00:00:00Z' },
  ];
  f.api((url, opts = {}) => {
    if (url.startsWith('/api/favorites?')) return { items: [{ titleId: 'm1', title: '影片一', at: '2026-01-01T00:00:00Z' }] };
    if (url.startsWith('/api/live/preferences?')) return { favorites: liveFavs.slice(), recent: [] };
    if (url === '/api/live/channels') return { total: 2, groups: [{ name: '央视', channels: [chA] }, { name: '卫视', channels: [chB] }] };
    if (url.startsWith('/api/live/favorites?')) {
      const u = new URL('http://local' + url);
      if (opts.method === 'DELETE') {
        const cid = u.searchParams.get('channelId');
        liveFavs = liveFavs.filter((x) => x.channelId !== cid);
        return { ok: true };
      }
      return { ok: true };
    }
    throw new Error('Unexpected API: ' + url);
  });
  await f.ctx.showFavorites();
  const body = f.elements.get('fx-fav-body'), sub = f.elements.get('fx-fav-sub');
  assert.match(sub.textContent, /共 1 部影片 · 2 个直播频道/);
  assert.match(body.innerHTML, /影片收藏/);
  assert.match(body.innerHTML, /直播收藏/);
  assert.match(body.innerHTML, /央视一套/);
  assert.match(body.innerHTML, /湖南卫视/);
  assert.match(body.innerHTML, /新闻联播/);
  assert.match(body.innerHTML, /data-fx-fav-live-play="live-a"/);
  assert.match(body.innerHTML, /data-fx-fav-live-del="live-b"/);
  assert.ok(!body.innerHTML.includes('missing'));
  assert.ok(body.innerHTML.indexOf('央视一套') < body.innerHTML.indexOf('湖南卫视'));
  const favBody = f.elements.get('fx-fav-body');
  assert.equal(f.ctx.fxLivePageCurrent(favBody), true);
  const q = f.elements.get('fx-fav-q'), clear = f.elements.get('fx-fav-q-clear');
  q.value = '湖南'; q.oninput();
  assert.match(sub.textContent, /匹配 1 项/);
  assert.match(body.innerHTML, /湖南卫视/);
  assert.ok(!body.innerHTML.includes('央视一套'));
  assert.ok(!body.innerHTML.includes('影片一'));
  clear.onclick();
  assert.match(body.innerHTML, /央视一套/);
  assert.match(body.innerHTML, /影片一/);
  const played = [];
  f.ctx.fxLivePlayButton = (btn, ch) => played.push(ch.id);
  await f.ctx.$('#fx-fav-body').onclick({ target: { closest: (sel) => sel === '[data-fx-fav-live-play]' ? { dataset: { fxFavLivePlay: 'live-a' } } : null }, stopPropagation() {} });
  assert.deepEqual(played, ['live-a']);
  const delBtn = { dataset: { fxFavLiveDel: 'live-b' }, disabled: false };
  await f.ctx.$('#fx-fav-body').onclick({ target: { closest: (sel) => sel === '[data-fx-fav-live-del]' ? delBtn : null }, stopPropagation() {} });
  await flush();
  assert.ok(f.calls.some((c) => c.url.startsWith('/api/live/favorites?') && c.url.includes('channelId=live-b') && c.opts && c.opts.method === 'DELETE'));
  assert.ok(!f.elements.get('fx-fav-body').innerHTML.includes('湖南卫视'));
  const css = fs.readFileSync(path.resolve(__dirname, '../web/styles.css'), 'utf8');
  assert.match(css, /\.fx-fav-live-grid \{/);
  assert.match(css, /\.fx-fav-live-card \{/);
});

test('follows page filters updates/missing rows and offers per-row mark read', () => {
  const f = harness();
  Object.assign(f.ctx, { coverImgHTML: () => '', coverStyle: () => '', fmtRel: () => '刚刚', fxRefreshFollowBadge: () => {} });
  f.node('fx-follows-body'); f.node('fx-follows-count'); const filters = f.node('fx-follow-filters');
  f.FX.followItems = [
    { titleId: 'u', title: '有更新剧', unread: 2, currentEpisodeCount: 5, sourceCount: 2 },
    { titleId: 'm', title: '已下线剧', missing: true, unread: 0 },
  ];
  f.ctx.fxRenderFollowsView();
  const body = f.elements.get('fx-follows-body'), cnt = f.elements.get('fx-follows-count');
  assert.match(cnt.textContent, /2 部追更中/); assert.match(cnt.textContent, /2 条未读更新/); assert.match(cnt.textContent, /1 部已下线/);
  assert.match(body.innerHTML, /class="fx-follow-list" role="list"/);
  assert.match(body.innerHTML, /class="fx-follow-row [^"]*" role="listitem"/);
  assert.match(body.innerHTML, /class="fx-follow-meta"/);
  assert.match(body.innerHTML, /class="fx-follow-name"/);
  assert.ok(!body.innerHTML.includes('fx-follow-sub'));
  assert.match(body.innerHTML, /data-fx-follow-read="u"/);
  const cssText = fs.readFileSync(path.resolve(__dirname, '../web/styles.css'), 'utf8');
  assert.match(cssText, /\.fx-follow-list \{ gap: 0;[^}]*border-radius: 14px/);
  assert.match(cssText, /\.fx-follow-row \{[^}]*min-height: 54px;[^}]*padding: 5px 10px/);
  assert.match(cssText, /\.fx-follow-poster \{[^}]*flex: 0 0 32px/);
  assert.match(cssText, /\.fx-follow-meta \{[^}]*font-size: 11\.5px/);
  assert.match(cssText, /\.fx-follow-actions \.btn \{[^}]*min-height: 28px/);
  const tabs = filters.querySelectorAll('[data-fx-follow-filter]');
  assert.equal(tabs.length, 3);
  assert.match(tabs[0].attributes.role, /tab/);
  tabs.find((b) => b.dataset.fxFollowFilter === 'unread').onclick();
  assert.match(body.innerHTML, /有更新剧/); assert.ok(!body.innerHTML.includes('已下线剧'));
  filters.querySelectorAll('[data-fx-follow-filter]').find((b) => b.dataset.fxFollowFilter === 'missing').onclick();
  assert.match(body.innerHTML, /已下线剧/); assert.ok(!body.innerHTML.includes('有更新剧'));
});

test('playlist UI, state and API hooks are fully removed from the frontend', () => {
  assert.ok(!source.includes('片单'));
  assert.ok(!source.includes('/api/playlists'));
  assert.ok(!source.includes('fx-pl-'));
  const f = harness();
  assert.equal(f.ctx.showPlaylists, undefined);
  assert.equal(f.ctx.fxOpenPlaylistPicker, undefined);
  assert.equal(f.ctx.fxCtxPlaylistMenu, undefined);
  assert.equal(f.FX.playlists, undefined);
  assert.equal(f.FX.playlistLoadToken, undefined);
});

test('detail auto-cache toggle and follows page expose auto-cache controls', () => {
  const f = harness();
  f.FX.features = { follows: true };
  const on = f.ctx.fxAutoCacheControlHTML({ autoCache: true });
  assert.match(on, /id="fx-btn-autocache"/);
  assert.match(on, /checked/);
  assert.match(on, /自动缓存更新/);
  assert.ok(!f.ctx.fxAutoCacheControlHTML({}).includes('checked'));
  f.FX.features = { follows: false };
  assert.equal(f.ctx.fxAutoCacheControlHTML({ autoCache: true }), '');
  f.FX.features = { follows: true };
  Object.assign(f.ctx, { coverImgHTML: () => '', coverStyle: () => '', fmtRel: () => '刚刚' });
  const row = f.ctx.fxFollowRowHTML({ titleId: 'x', title: '剧', autoCache: true, autoSubscribed: true, currentEpisodeCount: 3, sourceCount: 1 });
  assert.match(row, /自动缓存/);
  assert.match(row, /观看自动订阅/);
  assert.match(row, /data-fx-follow-cache="x"/);
  assert.match(row, /自动缓存：开/);
  const row2 = f.ctx.fxFollowRowHTML({ titleId: 'y', title: '剧2', autoCache: false, currentEpisodeCount: 2, sourceCount: 1, lastUpdateAt: '0001-01-01T00:00:00Z' });
  assert.match(row2, /自动缓存：关/);
  assert.ok(!row2.includes('1/1/1'));
  const css = fs.readFileSync(path.resolve(__dirname, '../web/styles.css'), 'utf8');
  assert.match(css, /\.fx-auto-cache/);
  assert.match(css, /\.detail-episodes/);
});

test('live tabs expose tab semantics and reset filter control exists', () => {
  const f = harness();
  f.FX.livePrefs = { favorites: [{ channelId: 'a', at: 1 }], recent: [] };
  f.ctx.fxRenderLiveControls();
  const tabs = f.elements.get('fx-live-tabs');
  assert.equal(tabs.attributes.role, 'tablist');
  assert.match(tabs.innerHTML, /role="tab"[^>]*aria-selected="true"[^>]*data-fx-live-tab="all"/);
  assert.match(tabs.innerHTML, /直播收藏（1）/);
  const rank = f.elements.get('fx-live-rank');
  f.FX.liveRank = true; f.ctx.fxRenderLiveControls();
  assert.equal(rank.textContent, '已按画质/速度排序');
  assert.equal(rank.attributes['aria-pressed'], 'true');
});

test('live cards render quality trends and compare metrics', () => {
  const f = harness();
  const channelA = { id: 'a', name: '科技频道', group: '测试', lines: [{ id: 'a1', label: '高速 1080P', quality: '1080p' }] };
  const channelB = { id: 'b', name: '电影频道', group: '测试', lines: [{ id: 'b1', label: '官方 4K', quality: '4k' }] };
  f.FX.live = { total: 2, groups: [{ name: '测试', channels: [channelA, channelB] }] };
  const now = Date.now();
  f.FX.liveHealth = [
    { channelId: 'a', lineId: 'a1', ok: true, ttfbMs: 80, kbps: 3100, quality: '1080p', at: new Date(now - 2000).toISOString(), history: [
      { at: new Date(now - 20000).toISOString(), ok: true, ttfbMs: 120, kbps: 2800 },
      { at: new Date(now - 2000).toISOString(), ok: true, ttfbMs: 80, kbps: 3100 },
    ] },
    { channelId: 'b', lineId: 'b1', ok: true, ttfbMs: 420, kbps: 1800, quality: '4k', at: new Date(now - 1000).toISOString(), history: [
      { at: new Date(now - 1000).toISOString(), ok: true, ttfbMs: 420, kbps: 1800 },
    ] },
  ];
  const card = f.ctx.fxLiveChannelHTML(channelA);
  assert.match(card, /data-quality="1080p"/);
  assert.match(card, /class="fx-ch-trend"/);
  assert.match(card, /fx-spark-line/);
  assert.match(card, /fx-health-kv lat-fast">首包 <b>80<\/b>/);
  assert.match(card, /fx-live-pill ok">可用/);
  f.ctx.fxOpenLiveCompareModal(channelA);
  const box = f.elements.get('fx-live-compare-modal').querySelector('#fx-live-compare-content');
  assert.match(box.innerHTML, /fx-cmp-summary/);
  assert.match(box.innerHTML, /fx-cmp-meter/);
  assert.match(box.innerHTML, /fx-cmp-spark/);
  assert.match(box.innerHTML, /fx-live-pill ok">可用/);
  assert.match(box.innerHTML, /class="fx-cmp-row best"/);
  f.ctx.fxCloseModal('fx-live-compare-modal');
  f.FX.liveHealth = [];
  const css = fs.readFileSync(path.resolve(__dirname, '../web/styles.css'), 'utf8');
  assert.match(css, /@keyframes fxTrendDraw/);
  assert.match(css, /prefers-reduced-motion: reduce/);
});

test('live continue watching renders recent channels with play, remove and jump actions', async () => {
  const f = harness();
  Object.assign(f.ctx, { fmtRel: () => '1 分钟前' });
  const channelA = { id: 'a', name: '科技频道', group: '测试', now: { title: '新闻联播' }, lines: [{ id: 'a1', label: '主线', quality: '1080p' }] };
  const channelB = { id: 'b', name: '电影频道', group: '测试', lines: [{ id: 'b1', label: '官方', quality: '4k' }] };
  f.FX.live = { total: 2, groups: [{ name: '测试', channels: [channelA, channelB] }] };
  f.FX.liveTab = 'all';
  f.FX.livePrefs.recent = [
    { channelId: 'b', at: new Date(Date.now() - 60000).toISOString() },
    { channelId: 'a', at: new Date(Date.now() - 3600000).toISOString() },
    { channelId: 'missing', at: new Date().toISOString() },
  ];
  const html = f.ctx.fxLiveContinueHTML(8);
  assert.match(html, /继续观看/);
  assert.match(html, /data-fx-live-play="b"/);
  assert.match(html, /data-fx-live-delete="a"/);
  assert.match(html, /新闻联播/);
  assert.match(html, /查看全部（3）/);
  assert.ok(!html.includes('missing'));
  assert.ok(html.indexOf('电影频道') < html.indexOf('科技频道'));
  f.FX.liveTab = 'recent'; assert.equal(f.ctx.fxLiveContinueHTML(8), '');
  f.FX.liveTab = 'guide'; assert.equal(f.ctx.fxLiveContinueHTML(8), '');
  f.FX.liveTab = 'all';
  const el = f.node('fx-live-continue');
  f.ctx.fxRenderLiveContinue();
  assert.equal(el.hidden, false);
  assert.match(el.innerHTML, /继续观看/);
  assert.equal(typeof el.onclick, 'function');
  const played = [], deleted = [];
  f.ctx.fxLivePlayButton = (btn, ch) => played.push(ch.id);
  f.ctx.fxChangeLivePreference = (kind, id) => deleted.push([kind, id]);
  await f.ctx.fxLiveBodyClick({ target: { closest: (sel) => sel === '[data-fx-live-play]' ? { dataset: { fxLivePlay: 'b' } } : null } });
  assert.deepEqual(played, ['b']);
  await f.ctx.fxLiveBodyClick({ target: { closest: (sel) => sel === '[data-fx-live-delete]' ? { dataset: { fxLiveDelete: 'a' } } : null } });
  assert.deepEqual(deleted, [['recent', 'a']]);
  await f.ctx.fxLiveBodyClick({ target: { closest: (sel) => sel === '[data-fx-live-jump]' ? { dataset: { fxLiveJump: 'recent' } } : null } });
  assert.equal(f.FX.liveTab, 'recent');
  assert.match(f.elements.get('fx-live-tabs').innerHTML, /active[^>]*data-fx-live-tab="recent"|data-fx-live-tab="recent"[^>]*active/);
});

test('live signal dashboard is fully removed from DOM, code and styles', () => {
  assert.ok(!source.includes('直播信号看板'));
  assert.ok(!source.includes('fx-live-dashboard'));
  assert.ok(!source.includes('fxLiveDashboardHTML'));
  assert.ok(!source.includes('fxLiveTrendChartHTML'));
  assert.ok(!source.includes('fxLiveGlobalSamples'));
  assert.ok(source.includes('id="fx-live-continue"'));
  const f = harness();
  assert.equal(f.ctx.fxLiveDashboardHTML, undefined);
  assert.equal(f.ctx.fxRenderLiveDashboard, undefined);
  const css = fs.readFileSync(path.resolve(__dirname, '../web/styles.css'), 'utf8');
  assert.ok(!css.includes('.fx-live-dash'));
  assert.ok(!css.includes('.fx-dash-metrics'));
  assert.ok(!css.includes('.fx-qbars'));
  assert.ok(!css.includes('.fx-trend-wrap'));
  assert.match(css, /\.fx-live-continue \{/);
  assert.match(css, /\.fx-live-cw-card \{/);
  assert.match(css, /@keyframes fxTrendDraw/);
});

test('context menus build safe VOD and live actions with colors and working handlers', async () => {
  const f = harness();
  Object.assign(f.ctx, {
    openTitleFromCard: (...a) => f.calls.push({ url: 'open-title', opts: a }),
    fxLivePlayButton: (...a) => f.calls.push({ url: 'live-play', opts: a }),
    fxOpenLiveCompareModal: (...a) => f.calls.push({ url: 'live-compare', opts: a }),
    fxOpenEpgModal: (...a) => f.calls.push({ url: 'live-epg', opts: a }),
    fxChangeLivePreference: (...a) => f.calls.push({ url: 'live-pref', opts: a }),
    deleteHistoryEntry: (...a) => f.calls.push({ url: 'delete-history', opts: a }),
    fxRefreshFollowBadge: () => {},
  });
  f.FX.features = { favorites: true, follows: true };
  f.FX.live = { total: 1, groups: [{ name: '央视', channels: [{ id: 'ch1', name: '<b>测试台</b>', group: '央视', lines: [
    { id: 'l1', label: '官方<script>', quality: '1080p' },
    { id: 'l2', label: '备用 4K', quality: '4k' },
  ] }] }] };
  f.FX.livePrefs = { favorites: [{ channelId: 'ch1', at: 1 }], recent: [{ channelId: 'ch1', at: 2 }] };
  f.FX.liveHealth = [{ channelId: 'ch1', lineId: 'l1', ok: true, ttfbMs: 80, kbps: 3000, quality: '1080p', at: new Date().toISOString() }];
  f.ctx.S.history = [{ titleId: 't1', title: '<影片>' }];
  const vod = f.ctx.fxCtxVodMenu({ id: 't1', name: '<影片>', hasHistoryMarker: true });
  assert.equal(vod.title, '<影片>');
  const vodHtml = f.ctx.fxCtxMenuHTML(vod);
  assert.ok(!vodHtml.includes('<影片>'));
  assert.match(vodHtml, /&lt;影片&gt;/);
  assert.match(vodHtml, /fx-ctx-item primary/);
  assert.ok(!vodHtml.includes('片单'));
  assert.match(vodHtml, /删除观看记录/);
  assert.match(vodHtml, /复制片名/);
  const playItem = vod.items.find((i) => i.label === '播放');
  playItem.run();
  assert.equal(f.calls.at(-1).url, 'open-title');
  assert.equal(f.calls.at(-1).opts[0], 't1');
  const delItem = vod.items.find((i) => i.label === '删除观看记录');
  delItem.run();
  assert.equal(f.calls.at(-1).url, 'delete-history');
  const live = f.ctx.fxCtxLiveMenu(f.FX.live.groups[0].channels[0], { lineId: 'l2' });
  assert.equal(live.title, '<b>测试台</b>');
  assert.ok(live.items.some((i) => i.type === 'heading' && i.label.indexOf('播放线路') >= 0));
  const lineItems = live.items.filter((i) => i.icon === 'signal');
  assert.equal(lineItems.length, 2);
  assert.equal(lineItems.find((i) => i.active).label, '备用 4K');
  const liveHtml = f.ctx.fxCtxMenuHTML(live);
  assert.ok(!liveHtml.includes('<b>测试台</b>'));
  assert.match(liveHtml, /&lt;b&gt;测试台&lt;\/b&gt;/);
  assert.match(liveHtml, /官方&lt;script&gt;/);
  assert.match(liveHtml, /fx-ctx-badge q-4k/);
  assert.match(liveHtml, /从最近观看移除/);
  assert.match(liveHtml, /线路对比与测速/);
  lineItems[1].run();
  assert.equal(f.calls.at(-1).url, 'live-play');
  assert.equal(f.calls.at(-1).opts[4], 'l2');
  live.items.find((i) => i.label === '取消收藏频道').run();
  assert.equal(f.calls.at(-1).url, 'live-pref');
  assert.equal(f.calls.at(-1).opts[0], 'favorites');

  const favItem = vod.items.find((i) => i.label === '收藏');
  assert.ok(favItem);
  f.api((url) => url === '/api/favorites' ? { ok: true } : { ok: true });
  await favItem.run();
  assert.equal(f.calls.at(-1).url, '/api/favorites');
  assert.equal(f.calls.at(-1).opts.method, 'POST');

  const css = fs.readFileSync(path.resolve(__dirname, '../web/styles.css'), 'utf8');
  assert.match(css, /\.fx-ctx-menu \{/);
  assert.match(css, /\.fx-ctx-item\.primary/);
  assert.match(css, /\.fx-ctx-item\.danger/);
  assert.match(sourcesCssMediaCheck(css), /max-width: 600px/);
});
function sourcesCssMediaCheck(css) {
  const i = css.lastIndexOf('@media (max-width: 600px)');
  return css.slice(i);
}

test('player context menu adapts to VOD and live playback', () => {
  const f = harness();
  f.node('fx-p-speed'); f.node('p-fs'); f.node('p-close');
  for (const id of ['p-fs', 'p-close']) {
    const b = f.elements.get(id);
    b.click = () => f.calls.push({ url: 'click-' + id, opts: [] });
  }
  Object.assign(f.ctx, { setPref: () => {}, fxFindLiveChannel: (id) => id === 'ch1' ? f.FX.live.groups[0].channels[0] : null, fxOpenLiveCompareModal: (...a) => f.calls.push({ url: 'live-compare', opts: a }) });
  f.P.open = true; f.P.titleId = 't1'; f.P.titleName = '测试影片'; f.P.episodeName = '第 1 集'; f.P.sourceId = 'vod-src'; f.P.episodes = [{ name: '第 1 集' }, { name: '第 2 集' }];
  const v = { paused: false, muted: false, playbackRate: 1, currentTime: 20, duration: 100, play() { this.paused = false; }, pause() { this.paused = true; } };
  f.P.video = v;
  const vod = f.ctx.fxCtxPlayerMenu();
  assert.equal(vod.title, '测试影片');
  assert.ok(vod.items.some((i) => i.label === '暂停'));
  assert.ok(vod.items.some((i) => i.label === '后退 10 秒'));
  assert.ok(vod.items.some((i) => i.label === '前进 10 秒'));
  assert.ok(vod.items.some((i) => i.type === 'heading' && i.label === '播放倍速'));
  assert.ok(vod.items.some((i) => i.label === '复制标题'));
  assert.ok(vod.items.some((i) => i.label === '关闭播放器'));
  vod.items.find((i) => i.label === '暂停').run(); assert.equal(v.paused, true);
  vod.items.find((i) => i.label === '后退 10 秒').run(); assert.equal(v.currentTime, 10);
  vod.items.find((i) => i.label === '前进 10 秒').run(); assert.equal(v.currentTime, 20);
  vod.items.find((i) => i.label === '1.5x').run(); assert.equal(v.playbackRate, 1.5);
  vod.items.find((i) => i.label === '静音').run(); assert.equal(v.muted, true);
  vod.items.find((i) => i.label === '关闭播放器').run(); assert.equal(f.calls.at(-1).url, 'click-p-close');
  const menuHtml = f.ctx.fxCtxMenuHTML(vod);
  assert.match(menuHtml, /fx-ctx-item primary/);
  assert.match(menuHtml, /播放倍速/);

  f.FX.live = { total: 1, groups: [{ name: '测试', channels: [{ id: 'ch1', name: '直播台', lines: [{ id: 'l1', label: '主线', quality: '1080p' }] }] }] };
  f.FX.livePlayback = { ch: f.FX.live.groups[0].channels[0] };
  f.P.titleId = ''; f.P.titleName = '直播台'; f.P.episodeName = '直播'; f.P.sourceId = 'live:ch1';
  const live = f.ctx.fxCtxPlayerMenu();
  assert.match(live.sub, /直播/);
  assert.ok(!live.items.some((i) => i.label === '后退 10 秒'));
  assert.ok(live.items.some((i) => i.label === '线路对比与测速'));
  live.items.find((i) => i.label === '线路对比与测速').run();
  assert.equal(f.calls.at(-1).url, 'live-compare');
  assert.match(f.ctx.fxCtxMenuHTML(f.ctx.fxCtxVodMenu({ id: 'x', name: 'A&B' })), /A&amp;B/);
});

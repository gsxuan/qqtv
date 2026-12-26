'use strict';

const appEl = document.getElementById('app');
const playerRoot = document.getElementById('player-root');

// ---------------- helpers ----------------
function esc(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}
function $(sel, root) { return (root || document).querySelector(sel); }
function fmtTime(sec) {
  sec = Math.max(0, Math.floor(Number(sec) || 0));
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60), s = sec % 60;
  return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}` : `${m}:${String(s).padStart(2, '0')}`;
}
function fmtRate(kbps) { return kbps > 0 ? (kbps / 8000).toFixed(2) + ' MB/s' : '—'; }
function fmtNum(n) { return Number(n || 0).toLocaleString('en-US'); }
function pct(p) {
  if (!p || !p.durationSec || p.durationSec <= 0) return 0;
  return Math.max(0, Math.min(100, Math.round((p.positionSec / p.durationSec) * 100)));
}
function kindLabel(kind) { return kind === 'local' ? 'NAS 本地' : kind === 'hls' ? 'HLS' : kind === 'mp4' ? 'MP4' : (kind || '源'); }

// Per-account browser data scope. Server data is isolated by authenticated
// account; this keeps local search history, prefs and episode memory isolated too.
let QQTV_STORAGE_SCOPE = '';
function qqtvStorageKey(key) { return QQTV_STORAGE_SCOPE ? key + '::' + QQTV_STORAGE_SCOPE : key; }
function setQQTVStorageScope(scope) { QQTV_STORAGE_SCOPE = String(scope || ''); }
function qqtvStorageGet(key) {
  try { return localStorage.getItem(qqtvStorageKey(key)); } catch (e) { return null; }
}
function qqtvStorageSet(key, value) {
  try { localStorage.setItem(qqtvStorageKey(key), String(value)); } catch (e) {}
}
function qqtvStorageRemove(key) {
  try { localStorage.removeItem(qqtvStorageKey(key)); } catch (e) {}
}

// ---------------- 播放偏好 / 剧集进度 ----------------
const PREFS_KEY = 'qqtv_prefs';
const PREFS_DEFAULTS = { autoFs: true, autoNext: true, skipIntro: true, skipOutro: true, epOrder: 'desc', sourceStrategy: 'quality', qualityPreference: 'max', hlsEngine: 'auto', fontFamily: 'default', fontSize: 16, playbackRate: 1, danmakuOn: false, playerMuted: false, playerVolume: 1 };
const FONT_FAMILIES = [
  ['default', '系统默认', '跟随设备'],
  ['sans', '苹方 / 黑体', '无衬线'],
  ['serif', '宋体 / 衬线', '书籍感'],
  ['kai', '楷体', '手写书卷'],
  ['rounded', '圆体', '圆润易读'],
];
const FONT_SIZE_MIN = 14, FONT_SIZE_MAX = 24, FONT_SIZE_DEFAULT = 16;
function getPrefs() {
  try { return Object.assign({}, PREFS_DEFAULTS, JSON.parse(qqtvStorageGet(PREFS_KEY) || '{}')); }
  catch (e) { return Object.assign({}, PREFS_DEFAULTS); }
}
function setPref(k, v) {
  const p = getPrefs();
  p[k] = v;
  qqtvStorageSet(PREFS_KEY, JSON.stringify(p));
}
function fontFamily() {
  const value = String(getPrefs().fontFamily || 'default');
  return FONT_FAMILIES.some(([key]) => key === value) ? value : 'default';
}
function fontFamilyLabel(key) {
  const hit = FONT_FAMILIES.find(([k]) => k === key);
  return (hit && hit[1]) || '系统默认';
}
function fontSize() {
  const raw = Number(getPrefs().fontSize);
  if (!Number.isFinite(raw) || raw <= 0) return FONT_SIZE_DEFAULT;
  return Math.max(FONT_SIZE_MIN, Math.min(FONT_SIZE_MAX, Math.round(raw)));
}
function fontFamilyOptions(value) {
  return FONT_FAMILIES.map(([key, label, hint]) => `<option value="${key}" ${key === value ? 'selected' : ''}>${label}（${hint}）</option>`).join('');
}
function applyReadingPrefs() {
  if (typeof document === 'undefined' || !document.documentElement) return;
  const root = document.documentElement;
  const family = fontFamily(), size = fontSize();
  if (root.dataset) root.dataset.uiFont = family;
  else if (root.setAttribute) root.setAttribute('data-ui-font', family);
  if (root.style && typeof root.style.setProperty === 'function') {
    root.style.setProperty('--reader-size', size + 'px');
    root.style.setProperty('--type-scale', String(Math.round((size / 16) * 10000) / 10000));
  }
}
applyReadingPrefs();
window.addEventListener('storage', (e) => { if (!e || e.key === qqtvStorageKey(PREFS_KEY)) applyReadingPrefs(); });

const QUALITY_PREFERENCES = [['max', '最高画质优先'], ['auto', '自适应'], ['2160', '2160p / 4K'], ['1440', '1440p'], ['1080', '1080p'], ['720', '720p'], ['480', '480p']];
function qualityPreference() {
  const value = String(getPrefs().qualityPreference);
  if (value === 'max' || value === 'auto') return value;
  if (/^\d{3,4}$/.test(value)) return value;
  return QUALITY_PREFERENCES.some(([key]) => key === value) ? value : 'max';
}
function sourceStrategy() { return getPrefs().sourceStrategy === 'smooth' ? 'smooth' : 'quality'; }
function qualityPreferenceOptions(value) {
  const list = QUALITY_PREFERENCES.slice();
  if (value && !list.some(([key]) => key === value)) list.push([value, value + 'p 优先']);
  return list.map(([key, label]) => `<option value="${key}" ${key === value ? 'selected' : ''}>${label}</option>`).join('');
}
const HLS_ENGINES = [['auto', '自动（优先 hls.js / MSE）'], ['mse', 'MSE（hls.js）'], ['native', '强制原生 HLS']];
function hlsEngine() {
  const value = String(getPrefs().hlsEngine);
  return HLS_ENGINES.some(([key]) => key === value) ? value : 'auto';
}
function hlsEngineOptions(value) {
  return HLS_ENGINES.map(([key, label]) => `<option value="${key}" ${key === value ? 'selected' : ''}>${label}</option>`).join('');
}
function sourceSelectionControls() {
  return `<label>自动选源 <select id="source-strategy" aria-label="自动选源策略"><option value="quality" ${sourceStrategy() === 'quality' ? 'selected' : ''}>画质优先</option><option value="smooth" ${sourceStrategy() === 'smooth' ? 'selected' : ''}>流畅优先</option></select></label>
    <label>画质偏好 <select id="source-quality" aria-label="画质偏好">${qualityPreferenceOptions(qualityPreference())}</select></label>`;
}
function bindSourceSelectionControls() {
  const strategy = $('#source-strategy'), quality = $('#source-quality');
  if (strategy) strategy.onchange = () => { setPref('sourceStrategy', strategy.value); S.compare = null; renderDetail(); };
  if (quality) quality.onchange = () => { setPref('qualityPreference', quality.value); S.compare = null; renderDetail(); };
}
function normEpName(s) {
  return String(s || '').toLowerCase().replace(/\s+/g, ' ').trim()
    .replace(/(\d+)/g, (m) => String(parseInt(m, 10)))
    .replace(/[\s\p{P}\p{S}]+/gu, '');
}
function findEpisodeIndexByName(eps, name) {
  const key = normEpName(name);
  if (!key) return -1;
  for (let i = 0; i < (eps || []).length; i++) {
    if (normEpName(eps[i].name) === key) return i;
  }
  return -1;
}
// Pick the episode of `src` to play given a stored/live progress record:
// match by normalized episode name first, then by index; with no episode
// history always start from the latest episode.
function episodeInfoFor(src, prog) {
  const eps = (src && Array.isArray(src.episodes)) ? src.episodes : [];
  if (!eps.length) return { index: -1, name: '', count: 0 };
  let idx = -1;
  if (prog) {
    if (prog.episodeName) idx = findEpisodeIndexByName(eps, prog.episodeName);
    if (idx < 0 && prog.episodeCount > 0 && typeof prog.episodeIndex === 'number' && prog.episodeIndex >= 0 && prog.episodeIndex < eps.length) idx = prog.episodeIndex;
  }
  if (idx < 0) idx = eps.length - 1;
  return { index: idx, name: eps[idx].name || '', count: eps.length };
}
function epShortText(prog) {
  if (!prog) return '';
  const count = prog.episodeCount || 0;
  const name = String(prog.episodeName || '').trim();
  if (name) return count > 1 ? `${name} · 共 ${count} 集` : name;
  if (count > 1) return `第 ${(prog.episodeIndex || 0) + 1} 集 · 共 ${count} 集`;
  return '';
}
function normEpisodeNumber(n) {
  const t = String(n == null ? '' : n).replace(/^0+/, '');
  return t || '0';
}
function normalizedEpisodeKey(name) {
  let s = String(name == null ? '' : name).replace(/\s+/g, '').replace(/[０-９]/g, (c) => String.fromCharCode(c.charCodeAt(0) - 0xFEE0)).toLowerCase();
  if (!s) return '';
  let m = s.match(/^(?:s([0-9]+)[._:-]?e([0-9]+)|season([0-9]+)[._:-]?episode([0-9]+)|第([0-9]+)季第?([0-9]+)(?:集|话|期))$/);
  if (m) {
    const season = m[1] || m[3] || m[5];
    const ep = m[2] || m[4] || m[6];
    return 'season:' + normEpisodeNumber(season) + ':episode:' + normEpisodeNumber(ep);
  }
  m = s.match(/^(?:第([0-9]+)(?:集|话|期)|(?:ep|episode|e)[._:-]?([0-9]+)|([0-9]+))$/);
  if (m) return 'episode:' + normEpisodeNumber(m[1] || m[2] || m[3]);
  return 'label:' + s;
}
function uniqueEpisodeIndex(eps, name) {
  const key = normalizedEpisodeKey(name);
  if (!key) return -1;
  let found = -1;
  for (let i = 0; i < (eps || []).length; i++) {
    if (normalizedEpisodeKey(eps[i] && eps[i].name) !== key) continue;
    if (found >= 0) return -1;
    found = i;
  }
  return found;
}
function fallbackEpisodeSelection(src, referenceName, progress) {
  const eps = Array.isArray(src && src.episodes) ? src.episodes : [];
  if (!eps.length) return null;
  let matched = referenceName ? uniqueEpisodeIndex(eps, referenceName) : -1;
  if (matched >= 0) return { name: eps[matched].name || referenceName, strict: true };
  let idx = -1;
  // 换源不断档：即使换到不同的 source，也沿用已记录剧集（按名称优先，其次索引），
  // 而不是回退到最后一集。referenceName 优先（切换时的锚点），progress 兜底。
  if (progress) {
    if (progress.episodeName) idx = uniqueEpisodeIndex(eps, progress.episodeName);
    if (idx < 0 && typeof progress.episodeIndex === 'number' && progress.episodeIndex >= 0 && progress.episodeIndex < eps.length) idx = progress.episodeIndex;
  }
  if (idx < 0) idx = eps.length - 1;
  return { index: idx, carriedFromSource: !!(progress && progress.sourceId && progress.sourceId !== src.id && idx >= 0) };
}
function fmtRel(iso) {
  try {
    const t = new Date(iso).getTime();
    if (!isFinite(t)) return '';
    const d = Date.now() - t;
    if (d < 0) return fmtDate(iso);
    if (d < 60000) return '刚刚';
    if (d < 3600000) return Math.floor(d / 60000) + ' 分钟前';
    if (d < 86400000) return Math.floor(d / 3600000) + ' 小时前';
    if (d < 2 * 86400000) return '昨天 ' + new Date(t).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' });
    return fmtDate(iso);
  } catch (e) { return ''; }
}
async function createSessionFor(src, sel) {
  if (src && src.dramaId) {
    const eps = Array.isArray(src.episodes) ? src.episodes : [];
    const idx = sel && typeof sel.index === 'number' && sel.index >= 0 && sel.index < eps.length ? sel.index : 0;
    const ep = eps[idx] || {};
    if (!ep.episodeId) return { error: '短剧分集信息缺失，请刷新详情' };
    const res = await api('/api/drama/play', { method: 'POST', body: { dramaId: src.dramaId, episodeId: ep.episodeId } });
    if (!res || res.error || !res.playUrl) return { error: (res && res.error) || '无法解析短剧播放地址' };
    return { sourceId: src.id, kind: res.kind || 'mp4', playUrl: res.playUrl, probeUrl: res.probeUrl || '', episodeIndex: idx, episodeName: ep.name || res.episodeName || '' };
  }
  if (src && src.vipTarget) {
    const res = await api('/api/vip/compare', { method: 'POST', body: { url: src.vipTarget, title: src.vipTitle || '' }, timeoutMs: 25000 });
    const best = res && !res.error
      ? ((res.results || []).find((r) => r && r.ok && Number(r.lineIndex) === Number(src.vipLineIndex) && r.mode === 'stream' && r.playUrl)
        || (res.results || []).find((r) => r && r.ok && r.mode === 'stream' && r.playUrl))
      : null;
    if (!best) return { error: '该解析线路需要在网页内嵌播放器中播放，请返回 VIP 页面重新选择线路' };
    return { sourceId: src.id, kind: best.kind || 'hls', playUrl: best.playUrl, probeUrl: '', episodeIndex: -1, episodeName: '' };
  }
  const item = { sourceId: src.id };
  if (sel) {
    if (sel.name) item.episodeName = sel.name;
    if (typeof sel.index === 'number' && sel.index >= 0) item.episodeIndex = sel.index;
    if (sel.strict) item.strictEpisode = true;
  }
  const res = await api('/api/sessions', { method: 'POST', body: { items: [item] } });
  return (res && res.sessions && res.sessions[0]) || { error: (res && res.error) || '无法创建播放会话' };
}
function getDeviceId() {
  let d = '';
  try { d = localStorage.getItem('qqtv_device') || ''; } catch (e) {}
  if (!d) {
    d = 'd' + Math.random().toString(36).slice(2, 10) + Math.random().toString(36).slice(2, 6);
    try { localStorage.setItem('qqtv_device', d); } catch (e) {}
  }
  return d;
}
function coverStyle(id) {
  let h = 2166136261;
  for (let i = 0; i < id.length; i++) { h ^= id.charCodeAt(i); h = Math.imul(h, 16777619); }
  const h1 = (h >>> 0) % 360;
  const h2 = (h1 + 42 + ((h >>> 9) % 70)) % 360;
  const sat = 32 + ((h >>> 5) % 16);
  return `background: linear-gradient(150deg, hsl(${h1} ${sat}% 24%), hsl(${h2} ${sat}% 9%) 78%)`;
}

const S = {
  deviceId: getDeviceId(),
  catalog: [],
  history: [],
  aiConfigured: false,
  ask: null,
  title: null,
  compare: null,
  skills: [],
  xptx: null,
  xptxLoading: false,
  search: null,
  searchTracks: {},
  aiCfg: null,
  aiUsage: null,
  health: {},
  hot: [],
  hotCategoryOrder: null,
  _homeCfgLoaded: false,
  tasks: null,
  adminTab: 'overview',
  _detailLoading: false,
  _autoCompareDone: '',
  detailSel: null,
  detailEpPage: null,
  _autoPlayFor: '',
  _autoPlayAt: 0,
  autoOpenQuery: '',
};

const API_TIMEOUT_MS = 30000;
const SEARCH_REQUEST_TIMEOUT_MS = 60000; // Server-side search has a 45s budget.

// Compose the caller's cancellation with a deadline without changing its signal.
function requestScope(signal, timeoutMs) {
  const controller = new AbortController();
  let timedOut = false;
  const abort = () => controller.abort();
  if (signal) {
    if (signal.aborted) abort();
    else signal.addEventListener('abort', abort, { once: true });
  }
  const timer = setTimeout(() => { timedOut = true; abort(); }, timeoutMs);
  return {
    controller,
    get timedOut() { return timedOut; },
    cleanup() {
      clearTimeout(timer);
      if (signal) signal.removeEventListener('abort', abort);
    },
  };
}

async function api(path, opts) {
  const o = Object.assign({}, opts || {});
  const timeoutMs = Number(o.timeoutMs) > 0 ? Number(o.timeoutMs) : API_TIMEOUT_MS;
  delete o.timeoutMs;
  const scope = requestScope(o.signal, timeoutMs);
  o.signal = scope.controller.signal;
  const abortedResult = () => scope.timedOut
    ? { error: '请求超时，请稍后重试', timedOut: true, aborted: true }
    : { error: '请求已取消', aborted: true };
  try {
    if (o.signal.aborted) return abortedResult();
    if (o.body && typeof o.body !== 'string') o.body = JSON.stringify(o.body);
    if (o.body) o.headers = Object.assign({ 'Content-Type': 'application/json' }, o.headers || {});
    const res = await fetch(path, o);
    let data = {};
    try { data = await res.json(); } catch (e) { if (o.signal.aborted) throw e; }
    if (o.signal.aborted) return abortedResult();
    if (!data || typeof data !== 'object') data = {};
    if (res.status === 401 && data.authRequired && typeof showLoginOverlay === 'function') {
      showLoginOverlay();
    }
    if (!res.ok && !data.error) data.error = 'HTTP ' + res.status;
    return data;
  } catch (e) {
    if (o.signal.aborted || (e && e.name === 'AbortError')) return abortedResult();
    return { error: '网络错误：' + ((e && e.message) || e), networkError: true };
  } finally {
    scope.cleanup();
  }
}

// Only retry transport failures, never caller cancellation or a deadline.
async function apiRetryNet(path, opts) {
  const signal = opts && opts.signal;
  let res = await api(path, opts);
  if (res && res.networkError && !res.aborted && !(signal && signal.aborted)) {
    const retry = await new Promise((resolve) => {
      const finish = (ok) => {
        clearTimeout(timer);
        if (signal) signal.removeEventListener('abort', cancel);
        resolve(ok);
      };
      const cancel = () => finish(false);
      const timer = setTimeout(() => finish(true), 700);
      if (signal) {
        if (signal.aborted) cancel();
        else signal.addEventListener('abort', cancel, { once: true });
      }
    });
    if (!retry || (signal && signal.aborted)) return { error: '请求已取消', aborted: true };
    res = await api(path, opts);
  }
  return res;
}

function sendJSON(path, payload, beacon) {
  const body = JSON.stringify(payload);
  try {
    if (beacon && navigator.sendBeacon) {
      if (navigator.sendBeacon(path, new Blob([body], { type: 'application/json' }))) return;
    }
  } catch (e) {}
  fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body, keepalive: true }).catch(() => {});
}

let toastTimer = null;
function toast(msg, ms) {
  const el = document.getElementById('toast');
  if (!el) return;
  el.textContent = msg;
  el.classList.add('show');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => el.classList.remove('show'), ms || 2600);
}

// ---------------- 搜索历史（本地） ----------------
const SEARCH_HISTORY_KEY = 'qqtv_search_history';
const SEARCH_HISTORY_MAX = 20;
function getSearchHistory() {
  try {
    const arr = JSON.parse(qqtvStorageGet(SEARCH_HISTORY_KEY) || '[]');
    return Array.isArray(arr) ? arr.filter((x) => typeof x === 'string' && x.trim()).slice(0, SEARCH_HISTORY_MAX) : [];
  } catch (e) { return []; }
}
function saveSearchHistory(list) {
  qqtvStorageSet(SEARCH_HISTORY_KEY, JSON.stringify((list || []).slice(0, SEARCH_HISTORY_MAX)));
}
function pushSearchHistory(q) {
  q = String(q || '').trim();
  if (!q) return;
  const list = getSearchHistory().filter((x) => x !== q);
  list.unshift(q);
  saveSearchHistory(list);
}
function removeSearchHistory(q) {
  saveSearchHistory(getSearchHistory().filter((x) => x !== q));
}
function clearSearchHistory() {
  saveSearchHistory([]);
}

// ---------------- 搜索实时提示（本地即时 + 全网防抖补全） ----------------
const SUG = {
  items: [],
  active: -1,
  query: '',
  remote: [],
  remoteQuery: '',
  remoteLoading: false,
  remoteDone: false,
  timer: null,
  seq: 0,
  controller: null,
  cache: new Map(),
  fuzzy: [],
  fuzzyQuery: '',
  fuzzyLoading: false,
  fuzzyDone: false,
  fuzzyTimer: null,
  fuzzyController: null,
};
const SUG_ICON_SEARCH = '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><circle cx="11" cy="11" r="6.5"/><path d="M20 20l-4.3-4.3"/></svg>';
const SUG_ICON_CLOCK = '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><circle cx="12" cy="12" r="8"/><path d="M12 8v4.2l2.8 1.8"/></svg>';

function cancelRemoteSug() {
  SUG.seq++;
  if (SUG.controller) SUG.controller.abort();
  SUG.controller = null;
}
function cancelFuzzySug() {
  if (SUG.fuzzyTimer) { clearTimeout(SUG.fuzzyTimer); SUG.fuzzyTimer = null; }
  if (SUG.fuzzyController) SUG.fuzzyController.abort();
  SUG.fuzzyController = null;
}
function isPinyinLikeQuery(q) {
  const s = String(q || '').trim();
  return s.length >= 2 && s.length <= 40 && /^[a-zA-Z0-9' -]+$/.test(s) && /[a-zA-Z]{2}/.test(s);
}

function hideSug() {
  cancelRemoteSug();
  cancelFuzzySug();
  if (SUG.timer) { clearTimeout(SUG.timer); SUG.timer = null; }
  SUG.items = [];
  SUG.active = -1;
  SUG.query = '';
  SUG.remote = [];
  SUG.remoteQuery = '';
  SUG.remoteLoading = false;
  SUG.remoteDone = false;
  SUG.fuzzy = [];
  SUG.fuzzyQuery = '';
  SUG.fuzzyLoading = false;
  SUG.fuzzyDone = false;
  const box = $('#sr-sug');
  if (box) { box.classList.remove('show'); box.innerHTML = ''; }
}

function sugMatchScore(title, q) {
  const t = String(title || '').toLowerCase().trim();
  const ql = String(q || '').toLowerCase().trim();
  if (!t || !ql) return -1;
  if (t === ql) return 100;
  const tn = canonName(title), qn = canonName(q);
  if (tn && qn && tn === qn) return 95;
  if (t.indexOf(ql) === 0) return 80 - Math.min(20, t.length - ql.length);
  if (t.indexOf(ql) > 0) return 62 - Math.min(20, t.length - ql.length);
  if (qn && tn.indexOf(qn) >= 0) return 55 - Math.min(15, tn.length - qn.length);
  return -1;
}

function buildLocalSug(q) {
  const out = [];
  const seen = new Set();
  const addTitle = (t, label, id, bonus) => {
    const title = String((t && (t.title || t.name)) || '').trim();
    const key = canonName(title);
    if (!title || !key || seen.has(key)) return;
    const sc = sugMatchScore(title, q);
    if (sc < 0) return;
    seen.add(key);
    let epLine = '';
    if (t.progress) epLine = t.progress.completed ? '已看完' : epContinueText(t.progress);
    else if (t.completed || t.durationSec) epLine = t.completed ? '已看完' : epContinueText(t);
    else if ((t.episodeCount || 0) > 1) epLine = epUpdateText(t);
    const subBits = [];
    if (t.year) subBits.push(t.year);
    if (t.typeName) subBits.push(t.typeName);
    if (t.siteCount) subBits.push(t.siteCount + ' 站');
    if (t.sourceCount) subBits.push(t.sourceCount + ' 个源');
    if (epLine) subBits.push(epLine);
    out.push({
      kind: 'title', title, q: title, id: id || t.id || '', poster: t.poster || '',
      sub: subBits.join(' · '), label: label || '影片',
      score: sc + Math.min(12, (t.sourceCount || 0)) + (epLine.indexOf('继续') === 0 ? 6 : 0) + (bonus || 0),
    });
  };
  (S.hot || []).forEach((t) => addTitle(t, '热播', t.id, 1));
  (S.history || []).forEach((h) => addTitle(h, '观看记录', h.titleId, 2));
  getSearchHistory().forEach((k, i) => {
    if (String(k).toLowerCase() === String(q).toLowerCase()) return;
    const sc = sugMatchScore(k, q);
    if (sc < 0) return;
    out.push({ kind: 'kw', title: k, q: k, sub: '最近搜索', label: '历史', score: sc - 12 - i * 0.01 });
  });
  out.sort((a, b) => b.score - a.score);
  return out.slice(0, 8);
}

function sugRemoteFromGroups(groups) {
  return (groups || []).map((g) => {
    const bits = [];
    if (g.year) bits.push(g.year);
    if (g.typeName) bits.push(g.typeName);
    bits.push((g.sourceCount || 0) + ' 个来源站');
    if (g.maxLineCount) bits.push('最多 ' + g.maxLineCount + ' 条线路');
    return {
      kind: 'remote', title: g.title, q: g.title, poster: g.pic || '',
      sub: bits.join(' · '), label: '全网',
      siteCount: (g.sourceCount || 0) * 3 + (g.maxLineCount || 0),
    };
  }).sort((a, b) => b.siteCount - a.siteCount).slice(0, 8);
}

function sugRowHTML(it, i) {
  const on = i === SUG.active ? ' active' : '';
  if (it.kind === 'go') {
    return `<button type="button" class="sug-row sug-row-go${on}" data-sug-idx="${i}">
      <span class="sug-ico">${SUG_ICON_SEARCH}</span>
      <span class="sug-main"><span class="sug-name">搜索“${esc(it.q)}”</span><span class="sug-sub">同时检索所有已启用的资源站并归并来源</span></span>
      <span class="sug-tag">Enter</span>
    </button>`;
  }
  if (it.kind === 'kw') {
    return `<button type="button" class="sug-row${on}" data-sug-idx="${i}">
      <span class="sug-ico">${SUG_ICON_CLOCK}</span>
      <span class="sug-main"><span class="sug-name">${esc(it.title)}</span><span class="sug-sub">${esc(it.sub || '')}</span></span>
      <span class="sug-tag">${esc(it.label || '')}</span>
    </button>`;
  }
  return `<button type="button" class="sug-row${on}" data-sug-idx="${i}">
    <span class="sug-thumb">${coverImgHTML(it.poster)}</span>
    <span class="sug-main">
      <span class="sug-name">${esc(it.title)}</span>
      <span class="sug-sub">${esc(it.sub || '')}</span>
    </span>
    <span class="sug-tag">${esc(it.label || '')}</span>
  </button>`;
}

function renderSug(local, q) {
  const box = $('#sr-sug');
  if (!box) return;
  q = String(q || '').trim();
  if (!q) { hideSug(); return; }
  const seen = new Set(local.filter((x) => x.kind === 'title').map((x) => canonName(x.title)));
  const fuzzyRows = (SUG.fuzzyQuery === q ? SUG.fuzzy : []).filter((x) => {
    const k = canonName(x.title);
    if (!k || seen.has(k)) return false;
    seen.add(k);
    return true;
  }).slice(0, 6);
  const remoteRows = (SUG.remoteQuery === q ? SUG.remote : []).filter((x) => {
    const k = canonName(x.title);
    if (!k || seen.has(k)) return false;
    seen.add(k);
    return true;
  }).slice(0, 6);
  const goItem = { kind: 'go', q };
  const all = local.concat(fuzzyRows, remoteRows, [goItem]);
  SUG.items = all;
  if (SUG.active >= all.length) SUG.active = -1;

  let html = '<div class="sug-head"><span>搜索建议</span><span class="sug-keys">↑↓ 选择 · Enter 确认 · Esc 关闭</span></div>';
  if (local.length) local.forEach((it, i) => { html += sugRowHTML(it, i); });
  else html += '<div class="sug-empty">本地暂未收录该片名，看看下方拼音 / 全网匹配</div>';
  if (SUG.fuzzyLoading && SUG.fuzzyQuery === q) {
    html += '<div class="sug-head sug-head-fuzzy"><span>拼音 / 模糊匹配</span><span class="sug-keys"><span class="spinner"></span> 正在匹配片库…</span></div>';
  } else if (fuzzyRows.length) {
    html += `<div class="sug-head sug-head-fuzzy"><span>拼音 / 模糊匹配</span><span class="sug-keys">${fuzzyRows.length} 部</span></div>`;
    fuzzyRows.forEach((it, j) => { html += sugRowHTML(it, local.length + j); });
  }
  if (q.length >= 2) {
    if (SUG.remoteLoading && SUG.remoteQuery === q) {
      html += '<div class="sug-head sug-head-remote"><span>全网匹配</span><span class="sug-keys"><span class="spinner"></span> 正在实时检索资源站…</span></div>';
    } else if (remoteRows.length) {
      html += `<div class="sug-head sug-head-remote"><span>全网匹配</span><span class="sug-keys">${remoteRows.length} 部</span></div>`;
      remoteRows.forEach((it, j) => { html += sugRowHTML(it, local.length + fuzzyRows.length + j); });
    } else if (SUG.remoteDone && SUG.remoteQuery === q) {
      html += '<div class="sug-head sug-head-remote"><span>全网匹配</span><span class="sug-keys">没有找到更多匹配</span></div>';
    }
  }
  html += sugRowHTML(goItem, all.length - 1);
  box.innerHTML = html;
  box.classList.add('show');
}

function onSearchInput() {
  cancelRemoteSug();
  cancelFuzzySug();
  const inp = $('#sq');
  if (!inp) return;
  const q = inp.value.trim();
  SUG.query = q;
  SUG.active = -1;
  if (SUG.timer) { clearTimeout(SUG.timer); SUG.timer = null; }
  if (!q) { hideSug(); return; }
  const local = buildLocalSug(q);
  const localTitles = local.filter((x) => x.kind === 'title');
  let remote = [], loading = false, done = false, rq = '';
  if (SUG.cache.has(q)) {
    remote = SUG.cache.get(q); done = true; rq = q;
  } else if (S.search && S.search.loaded && !S.search.loading && S.search.query === q && S.search.groups) {
    remote = sugRemoteFromGroups(S.search.groups);
    SUG.cache.set(q, remote);
    done = true; rq = q;
  }
  const canRemote = q.length >= 2 && localTitles.length === 0 && !done;
  if (canRemote) { loading = true; rq = q; }
  SUG.remote = remote; SUG.remoteQuery = rq; SUG.remoteLoading = loading; SUG.remoteDone = done;
  SUG.fuzzy = []; SUG.fuzzyQuery = ''; SUG.fuzzyLoading = false; SUG.fuzzyDone = false;
  const pinyinLike = isPinyinLikeQuery(q);
  if (pinyinLike) {
    SUG.fuzzyQuery = q; SUG.fuzzyLoading = true;
    SUG.fuzzyTimer = setTimeout(() => { SUG.fuzzyTimer = null; fetchFuzzySug(q); }, 180);
  }
  renderSug(local, q);
  if (canRemote) {
    SUG.timer = setTimeout(() => { SUG.timer = null; fetchRemoteSug(q); }, 650);
  }
}

async function fetchFuzzySug(q) {
  if (SUG.query !== q || q.length < 2) return;
  if (SUG.fuzzyController) SUG.fuzzyController.abort();
  const seq = SUG.seq;
  const routeKey = searchRouteKey();
  const controller = new AbortController();
  SUG.fuzzyController = controller;
  const res = await api('/api/search/suggest?q=' + encodeURIComponent(q), { signal: controller.signal, timeoutMs: 10000 });
  if (seq !== SUG.seq || controller.signal.aborted || SUG.query !== q || searchRouteKey() !== routeKey) return;
  SUG.fuzzyController = null;
  const raw = (res && Array.isArray(res.items)) ? res.items : [];
  SUG.fuzzy = raw.map((it) => {
    const bits = [];
    if (it.year) bits.push(it.year);
    if (it.typeName) bits.push(it.typeName);
    if (it.sourceCount) bits.push(it.sourceCount + ' 个源');
    return {
      kind: 'kw', title: it.title, q: it.title, sub: bits.join(' · '),
      label: it.match === 'pinyin' ? '拼音' : '模糊', score: it.score,
    };
  });
  SUG.fuzzyQuery = q; SUG.fuzzyLoading = false; SUG.fuzzyDone = true;
  renderSug(buildLocalSug(q), q);
}

async function fetchRemoteSug(q) {
  if (SUG.query !== q || q.length < 2) return;
  if (SUG.controller) SUG.controller.abort();
  SUG.controller = null;
  const seq = SUG.seq;
  const routeKey = searchRouteKey();
  const controller = new AbortController();
  SUG.controller = controller;
  SUG.remoteLoading = true; SUG.remoteQuery = q; SUG.remoteDone = false; SUG.remote = [];
  renderSug(buildLocalSug(q), q);
  const res = await api('/api/search?q=' + encodeURIComponent(q), { signal: controller.signal, timeoutMs: SEARCH_REQUEST_TIMEOUT_MS });
  if (seq !== SUG.seq || controller.signal.aborted || SUG.query !== q || searchRouteKey() !== routeKey) return;
  SUG.controller = null;
  let list = [];
  if (res && !res.error) {
    list = sugRemoteFromGroups(res.groups || []);
    SUG.cache.set(q, list);
    if (SUG.cache.size > 40) SUG.cache.delete(SUG.cache.keys().next().value);
  }
  SUG.remote = list; SUG.remoteLoading = false; SUG.remoteDone = true; SUG.remoteQuery = q;
  renderSug(buildLocalSug(q), q);
}

function runSugItem(it) {
  if (!it) return;
  if (it.kind === 'title' && it.id) {
    hideSug();
    openTitleFromCard(it.id);
    return;
  }
  const q = String(it.q || it.title || '').trim();
  if (!q) return;
  const inp = $('#sq');
  if (inp) inp.value = q;
  goSearch(q);
}

function moveSug(delta) {
  if (!SUG.items.length) return;
  const n = SUG.items.length;
  SUG.active = (SUG.active + delta + n) % n;
  const inp = $('#sq');
  const q = inp ? inp.value.trim() : '';
  if (!q) return;
  renderSug(buildLocalSug(q), q);
  const box = $('#sr-sug');
  const activeEl = box && box.querySelector('.sug-row.active');
  if (activeEl && activeEl.scrollIntoView) activeEl.scrollIntoView({ block: 'nearest' });
}

// ---------------- 长按 / 右键删除 ----------------
let lpSuppressUntil = 0;
function suppressNextClick() {
  lpSuppressUntil = Date.now() + 800;
  const stop = (e) => { e.stopPropagation(); e.preventDefault(); };
  document.addEventListener('click', stop, true);
  setTimeout(() => document.removeEventListener('click', stop, true), 800);
}
const LP_ITEM_SEL = '[data-lp-delsearch],[data-lp-delhist]';

function handleItemLongPress(item) {
  if (!item) return;
  if (item.hasAttribute('data-lp-delsearch')) {
    const q = item.getAttribute('data-lp-delsearch') || '';
    if (!confirm('删除搜索历史「' + q + '」？')) return;
    removeSearchHistory(q);
    renderSearchHistory();
    toast('已删除搜索历史');
    return;
  }
  if (item.hasAttribute('data-lp-delhist')) {
    const id = item.getAttribute('data-lp-delhist') || '';
    const rec = (S.history || []).find((h) => h.titleId === id);
    const cat = (S.catalog || []).find((t) => t.id === id);
    const cur = S.title && S.title.title && S.title.title.id === id ? S.title.title : null;
    const name = (rec && rec.title) || (cat && cat.title) || (cur && cur.title) || id;
    if (!confirm('删除「' + name + '」的观看记录？\n（同时会从「继续观看」中移除）')) return;
    deleteHistoryEntry(id, name);
  }
}

async function deleteHistoryEntry(titleId, name) {
  const res = await api('/api/history/' + encodeURIComponent(titleId) + '?deviceId=' + encodeURIComponent(S.deviceId), { method: 'DELETE' });
  if (res && res.error) { toast('删除失败：' + res.error); return false; }
  S.history = (S.history || []).filter((h) => h.titleId !== titleId);
  let shown = name || '';
  (S.catalog || []).forEach((t) => {
    if (t.id === titleId) { shown = shown || t.title; delete t.progress; }
  });
  if (S.title && S.title.title && S.title.title.id === titleId) S.title.progress = null;
  forgetRememberedEpisode(titleId);
  toast('已删除' + (shown ? '「' + shown + '」' : '') + '的观看记录');
  const h = location.hash.replace(/^#\/?/, '');
  if (h === 'history') renderHistory();
  else if (h === '' || h === '/' || h.indexOf('search') === 0) renderHomeExtras();
  return true;
}

function initLongPressDeletion() {
  let timer = null, sx = 0, sy = 0, lastFire = 0, fired = false;
  const clear = () => { if (timer) { clearTimeout(timer); timer = null; } };
  const fire = (item) => {
    const now = Date.now();
    if (now - lastFire < 400) return;
    lastFire = now;
    clear();
    fired = true;
    suppressNextClick();
    try { if (navigator.vibrate) navigator.vibrate(18); } catch (e) {}
    if (typeof window.fxOpenContextMenuFor === 'function') {
      window.fxOpenContextMenuFor(item, { clientX: sx, clientY: sy, longPress: true });
      return;
    }
    handleItemLongPress(item);
  };
  document.addEventListener('pointerdown', (e) => {
    if (e.pointerType === 'mouse' && e.button !== 0) { fired = false; return; }
    const item = e.target && e.target.closest && e.target.closest(LP_ITEM_SEL);
    fired = false;
    if (!item) return;
    clear();
    sx = e.clientX; sy = e.clientY;
    timer = setTimeout(() => { timer = null; fire(item); }, 520);
  }, { passive: true });
  document.addEventListener('pointermove', (e) => {
    if (!timer) return;
    if (Math.abs(e.clientX - sx) > 10 || Math.abs(e.clientY - sy) > 10) clear();
  }, { passive: true });
  document.addEventListener('pointerup', () => {
    if (fired) { fired = false; suppressNextClick(); }
    clear();
  }, { passive: true });
  document.addEventListener('pointercancel', () => { fired = false; clear(); }, { passive: true });
  document.addEventListener('scroll', clear, true);
  document.addEventListener('contextmenu', (e) => {
    if (typeof window.fxOpenContextMenuFor === 'function') return;
    const item = e.target && e.target.closest && e.target.closest(LP_ITEM_SEL);
    if (!item) return;
    e.preventDefault();
    fire(item);
  });
}

const NAV_ICONS = {
  home: '<path d="M3 10.8 12 3l9 7.8"/><path d="M5.5 9.5V21h13V9.5"/><path d="M10 21v-6h4v6"/>',
  live: '<rect x="3" y="6" width="18" height="13" rx="2.5"/><path d="m10 9.5 5 3-5 3z"/>',
  quark: '<path d="M7 18a5 5 0 0 1-.7-9.95A6 6 0 0 1 18 9a4.5 4.5 0 0 1 .5 9H7Z"/>',
  drama: '<rect x="3" y="5" width="18" height="14" rx="2.5"/><path d="M8 5v14M16 5v14M3 9.5h5M3 14.5h5M16 9.5h5M16 14.5h5"/>',
  vip: '<path d="M4 8.5 8.5 12 12 5.5 15.5 12 20 8.5 18.2 19H5.8z"/><path d="M6 16h12"/>',
  favorites: '<path d="M12 20.5s-7.5-4.6-7.5-10.2A4.3 4.3 0 0 1 12 7.4a4.3 4.3 0 0 1 7.5 2.9C19.5 15.9 12 20.5 12 20.5Z"/>',
  follows: '<path d="M18 9a6 6 0 0 0-12 0c0 6-2.2 7-2.2 7h16.4S18 15 18 9Z"/><path d="M10 20a2.2 2.2 0 0 0 4 0"/>',
  history: '<circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3 1.8"/>',
  monitor: '<path d="M3 12h4l2.5-7 5 14 2.5-7H21"/>',
  admin: '<path d="M4 7h10M18 7h2M4 17h2M10 17h10"/><circle cx="16" cy="7" r="2"/><circle cx="8" cy="17" r="2"/>',
};
function navIcon(key) {
  return `<svg class="nav-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">${NAV_ICONS[key] || ''}</svg>`;
}
function headerHTML(active) {
  const link = (href, key, label, on, extra = '') => `<a href="${href}" class="nav-link${on ? ' active' : ''}"${on ? ' aria-current="page"' : ''}>${navIcon(key)}<span class="nav-label">${label}</span>${extra}</a>`;
  const current = active === 'home' || active === 'search' ? 'home' : active;
  return `<header class="topbar"><div class="topbar-inner"><div class="topbar-core">
    <a class="brand" href="/#/" aria-label="QQTV 首页"><span class="brand-mark" aria-hidden="true"></span><span class="brand-text">QQTV</span></a>
    <nav class="nav nav-ext" aria-label="主导航">
      ${link('/#/', 'home', '首页', current === 'home')}
      ${link('/#/drama', 'drama', '短剧', current === 'drama')}
      ${link('/#/vip', 'vip', 'VIP', current === 'vip')}
      ${link('/#/live', 'live', '直播', current === 'live')}
      ${link('/#/quark', 'quark', '夸克', current === 'quark')}
      ${link('/#/favorites', 'favorites', '收藏', current === 'favorites')}
      ${link('/#/follows', 'follows', '追更', current === 'follows', '<span id="nav-follow-badge" class="nav-badge" hidden></span>')}
      ${link('/#/history', 'history', '历史', current === 'history')}
      ${link('/#/monitor', 'monitor', '监控', current === 'monitor')}
      ${link('/admin', 'admin', '设置', current === 'admin')}
    </nav>
  </div></div></header>`;
}

// ---------------- router ----------------
function scrollActiveNavToCenter() {
  try {
    const nav = document.querySelector('.topbar .nav');
    const active = nav && nav.querySelector('a.active');
    if (!nav || !active || nav.scrollWidth <= nav.clientWidth + 1) return;
    const left = Math.max(0, Math.min(nav.scrollWidth - nav.clientWidth, active.offsetLeft - (nav.clientWidth - active.offsetWidth) / 2));
    if (typeof nav.scrollTo === 'function') nav.scrollTo({ left, behavior: 'auto' });
    else nav.scrollLeft = left;
  } catch (e) {}
}
function isDetailRoute(id) {
  return location.hash === '#/t/' + encodeURIComponent(id);
}
function isHistoryRoute() {
  return location.hash === '#/history';
}
function isAdminRoute() {
  const path = location.pathname.replace(/\/+$/, '') || '/';
  return path === '/admin' && (location.hash === '' || location.hash === '#');
}
function route() {
  if (typeof window !== 'undefined' && window.fxAuthBlocked === true) return;
  cancelSearch();
  hideSug();
  if (S.autoOpenQuery && !isSearchRouteFor(S.autoOpenQuery)) S.autoOpenQuery = '';
  const path = location.pathname.replace(/\/+$/, '') || '/';
  const hash = location.hash;
  const canAdmin = typeof window.fxIsAdminUser !== 'function' || window.fxIsAdminUser();
  if (path === '/admin' && (hash === '' || hash === '#')) {
    if (!canAdmin) { toast('需要管理员权限', 2600); try { history.replaceState(null, '', '/#/'); } catch (e) { location.hash = '#/'; } showHome(''); return; }
    showAdmin(); return;
  }
  const h = hash.replace(/^#\/?/, '');
  if (h.indexOf('t/') === 0) { showDetail(decodeURIComponent(h.slice(2))); return; }
  if (h === 'search' || h.indexOf('search/') === 0) { showHome(h.length > 7 ? decodeURIComponent(h.slice(7)) : ''); return; }
  if (h === 'history') { showHistory(); return; }
  if (h === 'monitor' && typeof showMonitor === 'function') {
    if (!canAdmin) { toast('需要管理员权限', 2600); try { history.replaceState(null, '', '/#/'); } catch (e) { location.hash = '#/'; } showHome(''); return; }
    showMonitor(); return;
  }
  if (h === 'drama' && typeof showDrama === 'function') { showDrama(''); return; }
  if (h.indexOf('drama/') === 0 && typeof showDrama === 'function') { showDrama(decodeURIComponent(h.slice(6))); return; }
  if (h === 'vip' && typeof showVip === 'function') { showVip(); return; }
  if (h === 'live' && typeof showLive === 'function') { showLive(); return; }
  if (h === 'quark' && typeof showQuark === 'function') { showQuark(); return; }
  if (h === 'favorites' && typeof showFavorites === 'function') { showFavorites(); return; }
  if (h === 'playlists') {
    try { if (typeof history !== 'undefined' && history.replaceState) history.replaceState(null, '', '/#/'); } catch (e) {}
    showHome(''); return;
  }
  if (h === 'follows' && typeof showFollows === 'function') { showFollows(); return; }
  if (h === 'tv' && typeof showTV === 'function') { showTV(); return; }
  showHome('');
}

// ================= HOME (搜片对比 + 继续观看) =================
function autoPipeOn() {
  return qqtvStorageGet('qqtv_auto_pipe') !== '0';
}

function goSearch(v) {
  v = String(v || '').trim();
  if (!v) { const inp = $('#sq'); if (inp) inp.focus(); return; }
  hideSug();
  unlockVideoForPlayback();
  const auto = autoPipeOn();
  const target = '#/search/' + encodeURIComponent(v);
  if (location.hash === target) runSearch(v, { auto });
  else {
    S.autoOpenQuery = auto ? v : '';
    location.hash = target;
  }
}

async function showHome(q) {
  closePlayerIfOpen();
  hideSug();
  const query = (q || '').trim();
  const autoFlag = !!(S.autoOpenQuery && S.autoOpenQuery === query);
  S.autoOpenQuery = '';
  S.compare = null;
  S._autoPlayFor = '';
  appEl.innerHTML = headerHTML('home') + `<main class="wrap home-wrap">
    <section class="home-top">
      <div class="search-wrap">
        <div class="searchbar">
          <input id="sq" type="search" placeholder="输入片名、拼音或首字母，例如：三体 / santi / st" autocomplete="off" enterkeyhint="search" value="${esc(query)}">
          <button type="button" class="search-clear" id="sq-clear" aria-label="清空搜索内容" ${query ? '' : 'hidden'}><span class="ico-x" aria-hidden="true"></span></button>
          <button class="btn primary" id="btn-search">搜索播放</button>
          <button type="button" class="btn small danger" id="sr-stop" hidden>停止</button>
        </div>
        <div id="sr-sug" class="sug-panel" role="listbox"></div>
      </div>
      <label class="auto-pipe"><input type="checkbox" id="auto-pipe" ${autoPipeOn() ? 'checked' : ''}> 搜到后自动打开最佳匹配、对比并播放</label>
      <div id="sr-hist"></div>
      <div id="sr-meta" class="sr-meta"></div>
    </section>
    <div id="sr-tasks" class="sr-tasks"></div>
    <div id="search-results"></div>
    <div id="home-cont"></div>
    <div id="home-hot"></div>
  </main>`;
  renderSearchHistory();
  bindHomeEvents();
  S.hot = [];
  S.hotLoading = true;
  S.hotError = '';
  loadHomeHot(0);
  loadHomeCategoryOrder();

  // Catalog & watch history load independently from the online trending list.
  Promise.all([
    api('/api/catalog?deviceId=' + encodeURIComponent(S.deviceId)),
    api('/api/history?deviceId=' + encodeURIComponent(S.deviceId)),
  ]).then(([cat, hist]) => {
    S.catalog = (cat && cat.titles) || [];
    S.history = (hist && hist.items) || [];
    S.aiConfigured = !!(cat && cat.aiConfigured);
    if (!$('#home-cont')) return;
    renderHomeExtras();
    if (S.search && S.search.loaded && !S.search.loading && S.search.query) renderSearchPage();
  });

  if (query) {
    const same = S.search && !S.search.loading && S.search.query === query && S.search.loaded;
    if (same) {
      renderSearchPage();
      if (autoFlag) autoOpenSearchTop(query);
    } else {
      await runSearch(query, { auto: autoFlag });
    }
  } else {
    cancelSearch();
    S.search = null;
    renderSearchIdle();
  }
}

function loadHomeHot(attempt) {
  const seq = (S._hotSeq = (S._hotSeq || 0) + 1);
  api('/api/hot?deviceId=' + encodeURIComponent(S.deviceId) + '&limit=240').then((hot) => {
    if (seq !== S._hotSeq) return;
    const items = (hot && hot.items) || [];
    S.hot = items;
    S.hotError = (hot && hot.error) || '';
    S.hotRefreshing = !!(hot && hot.refreshing);
    if (items.length) {
      S.hotLoading = false;
      renderHomeExtras();
      if (S.hotRefreshing && (attempt || 0) < 25) {
        setTimeout(() => {
          if (seq === S._hotSeq && $('#home-hot')) loadHomeHot((attempt || 0) + 1);
        }, 1800);
      }
      return;
    }
    if (S.hotRefreshing && (attempt || 0) < 29) {
      S.hotLoading = true;
      renderHomeExtras();
      setTimeout(() => {
        if (seq === S._hotSeq && $('#home-hot')) loadHomeHot((attempt || 0) + 1);
      }, 1400);
      return;
    }
    S.hotLoading = false;
    renderHomeExtras();
  }).catch((e) => {
    if (seq !== S._hotSeq) return;
    S.hotLoading = false;
    S.hotError = String((e && e.message) || e);
    renderHomeExtras();
  });
}

const HOT_CATEGORY_DEFAULT_ORDER = ['电视剧', '电影', '综艺', '动漫', '国漫', '纪录片'];

function hotCategoryOrder() {
  const raw = Array.isArray(S.hotCategoryOrder) ? S.hotCategoryOrder : HOT_CATEGORY_DEFAULT_ORDER;
  const out = [];
  raw.forEach((v) => {
    const cat = String(v || '').trim();
    if (HOT_CATEGORY_DEFAULT_ORDER.includes(cat) && !out.includes(cat)) out.push(cat);
  });
  HOT_CATEGORY_DEFAULT_ORDER.forEach((cat) => { if (!out.includes(cat)) out.push(cat); });
  return out;
}

async function loadHomeCategoryOrder() {
  if (S._homeCfgLoaded) return;
  try {
    const res = await api('/api/home/config');
    if (res && !res.error && Array.isArray(res.categories) && res.categories.length) {
      S.hotCategoryOrder = res.categories;
      S._homeCfgLoaded = true;
      if ($('#home-hot')) renderHomeExtras();
    }
  } catch (e) {}
}

function hotCategoryOf(t) {
  const raw = String((t && (t.typeName || (t.genres && t.genres[0]))) || '').trim();
  if (!raw) return '';
  const s = raw.toLowerCase();
  if (/国漫|国产动[漫画]|大陆动[漫画]|内地动[漫画]|中国动[漫画]/.test(s)) return '国漫';
  if (/动漫|动画|anime|animation|cartoon/.test(s)) return '动漫';
  if (/综艺|真人秀|脱口秀|variety|reality/.test(s)) return '综艺';
  if (/纪录|记录片|documentary/.test(s)) return '纪录片';
  if (/电影|动作片|喜剧片|爱情片|科幻片|恐怖片|惊悚片|剧情片|战争片|犯罪片|悬疑片|冒险片|奇幻片|武侠片|古装片|伦理片|movie|film/.test(s)) return '电影';
  if (/电视剧|剧集|连续剧|短剧|国产剧|大陆剧|内地剧|港台剧|港剧|台剧|欧美剧|美剧|英剧|日韩剧|日剧|韩剧|日本剧|韩国剧|泰剧|海外剧|电视连续|tvseries|televisionseries|series/.test(s)) return '电视剧';
  if (/剧/.test(raw)) return '电视剧';
  if (/片/.test(raw)) return '电影';
  return '';
}

function hotCategoryItems(hot, cat, limit) {
  const all = (hot || []).filter((t) => hotCategoryOf(t) === cat);
  return (limit && limit > 0) ? all.slice(0, limit) : all;
}

function hotCategoryCounts(hot) {
  const out = {};
  (hot || []).forEach((t) => {
    const cat = hotCategoryOf(t);
    if (cat) out[cat] = (out[cat] || 0) + 1;
  });
  return out;
}

function hotRowPagerHTML(key) {
  const k = esc(key);
  return `<div class="hot-row-pager" data-hot-row-pager="${k}">
    <button type="button" class="hot-row-nav-btn" data-hot-row-prev="${k}" aria-label="上一页" title="上一页" disabled><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14.5 6.5 9.5 12l5 5.5"/></svg></button>
    <span class="hot-row-page" data-hot-row-indicator="${k}" aria-live="polite">1 / 1</span>
    <button type="button" class="hot-row-nav-btn" data-hot-row-next="${k}" aria-label="下一页" title="下一页" disabled><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9.5 6.5 14.5 12l-5 5.5"/></svg></button>
  </div>`;
}

function hotRowTrackHTML(key, items, extraClass) {
  return `<div class="row-scroll hot-row hot-row-track${extraClass ? ' ' + extraClass : ''}" data-hot-row-track="${esc(key)}">${items.map(hotCardHTML).join('')}</div>`;
}

function hotRowTrackInfo(track) {
  const cards = track && typeof track.querySelectorAll === 'function' ? track.querySelectorAll('.card') : [];
  const count = cards.length;
  if (!count) return { pages: 1, page: 0, starts: [0], maxScroll: 0 };
  const maxScroll = Math.max(0, (Number(track.scrollWidth) || 0) - (Number(track.clientWidth) || 0));
  let stride = 0;
  if (count > 1 && cards[0] && cards[1]) stride = Math.abs((Number(cards[1].offsetLeft) || 0) - (Number(cards[0].offsetLeft) || 0));
  if (!stride && cards[0]) stride = Number(cards[0].offsetWidth) || Number(track.clientWidth) || 1;
  stride = Math.max(1, stride);
  const width = Number(track.clientWidth) || stride;
  const visible = Math.max(1, Math.min(count, Math.round(width / stride) || 1));
  const pages = Math.max(1, Math.ceil(count / visible));
  const step = stride * visible;
  const starts = [];
  for (let p = 0; p < pages; p++) starts.push(Math.min(maxScroll, p * step));
  return { pages, page: 0, starts, maxScroll };
}

function applyHotRowPager(track, page, pages) {
  const section = track && typeof track.closest === 'function' ? track.closest('.hot-cat-row') : null;
  const pager = section && typeof section.querySelector === 'function' ? section.querySelector('.hot-row-pager') : null;
  if (!pager) return;
  const ind = pager.querySelector('[data-hot-row-indicator]');
  if (ind) ind.textContent = `${page + 1} / ${pages}`;
  const prev = pager.querySelector('[data-hot-row-prev]');
  if (prev) prev.disabled = page <= 0;
  const next = pager.querySelector('[data-hot-row-next]');
  if (next) next.disabled = page >= pages - 1;
}

function updateHotRowPager(track, recompute) {
  if (!track) return;
  const info = recompute ? hotRowTrackInfo(track) : (track._hotRowInfo || (track._hotRowInfo = hotRowTrackInfo(track)));
  if (recompute) track._hotRowInfo = info;
  const sl = Number(track.scrollLeft) || 0;
  let page = 0;
  if (info.maxScroll > 1 && info.starts && info.starts.length > 1) {
    let best = Infinity;
    info.starts.forEach((start, idx) => {
      const d = Math.abs(sl - start);
      if (d < best) { best = d; page = idx; }
    });
  }
  track._hotRowPage = page;
  applyHotRowPager(track, page, info.pages);
}

function hotRowStep(key, dir) {
  const root = typeof document !== 'undefined' ? document.querySelector('#home-hot') : null;
  if (!root) return;
  let track = null;
  root.querySelectorAll('[data-hot-row-track]').forEach((el) => {
    if (el.dataset && el.dataset.hotRowTrack === key) track = el;
  });
  if (!track) return;
  const info = track._hotRowInfo || (track._hotRowInfo = hotRowTrackInfo(track));
  const sl = Number(track.scrollLeft) || 0;
  let current = 0;
  let best = Infinity;
  info.starts.forEach((start, idx) => {
    const d = Math.abs(sl - start);
    if (d < best) { best = d; current = idx; }
  });
  const nextPage = Math.max(0, Math.min(info.pages - 1, current + dir));
  const target = info.starts[nextPage] || 0;
  try { track.scrollLeft = target; } catch (e) {}
  updateHotRowPager(track, false);
}

function captureHotRowScroll(root) {
  if (!root || typeof root.querySelectorAll !== 'function') return;
  const st = S.hotRowScroll && typeof S.hotRowScroll === 'object' ? S.hotRowScroll : (S.hotRowScroll = {});
  root.querySelectorAll('[data-hot-row-track]').forEach((track) => {
    const key = String(track.dataset && track.dataset.hotRowTrack || '');
    if (key) st[key] = Number(track.scrollLeft) || 0;
  });
}

function bindHotRowTracks(root) {
  if (!root || typeof root.querySelectorAll !== 'function') return;
  const st = S.hotRowScroll && typeof S.hotRowScroll === 'object' ? S.hotRowScroll : (S.hotRowScroll = {});
  root.querySelectorAll('[data-hot-row-track]').forEach((track) => {
    const key = String(track.dataset && track.dataset.hotRowTrack || '');
    if (key && Number(st[key]) > 0) {
      try { track.scrollLeft = Number(st[key]) || 0; } catch (e) {}
    }
    track.onscroll = () => {
      if (key) st[key] = Number(track.scrollLeft) || 0;
      updateHotRowPager(track, false);
    };
    updateHotRowPager(track, true);
  });
}

function syncHotRowPagers(root) {
  if (!root || typeof root.querySelectorAll !== 'function') return;
  root.querySelectorAll('[data-hot-row-track]').forEach((track) => updateHotRowPager(track, true));
}

function hotCategoryRowHTML(cat, items, counts) {
  const n = counts ? (counts[cat] || 0) : items.length;
  const body = items.length
    ? hotRowTrackHTML(cat, items)
    : '<div class="hot-cat-empty">该分类暂无热播内容</div>';
  return `<section class="hot-cat-row" data-hot-cat="${esc(cat)}" data-hot-row-key="${esc(cat)}">
    <div class="section-head hot-cat-head"><h2>${esc(cat)}</h2><span class="sub">${n} 部</span>${items.length ? hotRowPagerHTML(cat) : ''}</div>
    ${body}
  </section>`;
}

function renderHomeExtras() {
  const hotEl = $('#home-hot');
  if (hotEl) {
    const hot = S.hot || [];
    if (hot.length) {
      const first = hot.slice(0, 12);
      const counts = hotCategoryCounts(hot);
      captureHotRowScroll(hotEl);
      const categoriesHTML = hotCategoryOrder().map((cat) => hotCategoryRowHTML(cat, hotCategoryItems(hot, cat), counts)).join('');
      hotEl.innerHTML = `<section class="hot-cat-row hot-main-row-sec" data-hot-row-key="main">
  <div class="section-head hot-section-head"><h2>最近热播</h2><span class="sub">${first.length} 部 · 来自在线源站最新聚合</span>${hotRowPagerHTML('main')}</div>
  ${hotRowTrackHTML('main', first, 'hot-main-row')}
</section>${categoriesHTML}`;
      bindHotRowTracks(hotEl);
    } else if (S.hotLoading) {
      hotEl.innerHTML = `<div class="section-head"><h2>最近热播</h2><span class="sub">正在从在线源站获取热播…</span></div>
      <div class="hot-skeleton">${'<div class="hot-skeleton-card"><div class="hot-skeleton-cover"></div><div class="hot-skeleton-line"></div><div class="hot-skeleton-line short"></div></div>'.repeat(10)}</div>`;
    } else if (S.hotError) {
      hotEl.innerHTML = `<div class="section-head"><h2>最近热播</h2><span class="sub">在线源站暂无可用热播，稍后自动重试</span></div>`;
    } else {
      hotEl.innerHTML = '';
    }
  }
  const contEl = $('#home-cont');
  if (contEl) {
    const cont = (S.history || []).filter((h) => !h.completed && h.durationSec > 0 && h.positionSec / h.durationSec > 0.02 && h.positionSec / h.durationSec < 0.97).slice(0, 10);
    contEl.innerHTML = cont.length
      ? `<div class="section-head"><h2>继续观看</h2><span class="sub">${cont.length} 部 · 长按或右键可删除</span></div><div class="row-scroll">${cont.map(cwCardHTML).join('')}</div>`
      : '';
  }
}

const COVER_FALLBACK = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 200"><defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#9dc0ff"/><stop offset="0.55" stop-color="#b0a1f4"/><stop offset="1" stop-color="#e6acd8"/></linearGradient></defs><rect width="320" height="200" fill="url(#g)"/><circle cx="262" cy="30" r="72" fill="#ffffff" fill-opacity="0.18"/><circle cx="36" cy="176" r="58" fill="#ffffff" fill-opacity="0.12"/><circle cx="160" cy="96" r="32" fill="#ffffff" fill-opacity="0.94"/><path d="M151 81l18 15-18 15z" fill="#6d7fe6"/></svg>');

function posterSrc(poster) {
  let src = String(poster || '').trim();
  if (src.indexOf('//') === 0) src = 'https:' + src;
  return /^https?:\/\//i.test(src) ? src : '';
}

function coverImgHTML(poster) {
  const src = posterSrc(poster) || COVER_FALLBACK;
  return `<img class="cover-img" src="${esc(src)}" data-fb="${esc(COVER_FALLBACK)}" alt="" loading="lazy" decoding="async" fetchpriority="low" referrerpolicy="no-referrer">`;
}

// CSP disallows inline event attributes, so image fallbacks are handled here.
if (document.addEventListener) {
  document.addEventListener('error', (e) => {
    const img = e.target;
    if (!img || img.tagName !== 'IMG' || !img.dataset) return;
    if (img.dataset.fb && img.dataset.fbApplied !== '1') {
      img.dataset.fbApplied = '1';
      img.src = img.dataset.fb;
      return;
    }
    if (img.dataset.hideOnError === '1') img.style.display = 'none';
  }, true);
}

function latestEpisodeBadge(t) {
  const count = (t && t.episodeCount) || 0;
  if (count <= 1) return '';
  const latest = String((t && t.latestEpisode) || '').trim();
  return `更新至 ${latest || ('第 ' + count + ' 集')}`;
}

function hotCardHTML(t) {
  const p = t.progress && !t.progress.completed ? pct(t.progress) : 0;
  const bits = [];
  if (t.siteCount) bits.push(t.siteCount + ' 站聚合');
  if (t.sourceCount) bits.push((t.sourceCount || 0) + ' 个源');
  const progEp = epContinueText(t.progress);
  const updEp = epUpdateText(t);
  const epLine = progEp ? `${progEp}${p ? ' · 已看 ' + p + '%' : ''}` : updEp;
  const epBadge = latestEpisodeBadge(t);
  const reach = t.siteCount ? `${t.siteCount} 站` : `${t.sourceCount || 0} 源`;
  return `<div class="card hot-card" data-open="${esc(t.id)}">
    <div class="cover" style="${coverStyle(t.id)}">
      ${coverImgHTML(t.poster)}
      <span class="badge">${esc(t.reason || '热播')}</span>
      ${epBadge ? `<span class="badge ep-badge">${esc(epBadge)}</span>` : ''}
      <span class="badge right">${t.year ? esc(t.year) + ' · ' : ''}${esc(reach)}</span>
      <div class="cover-title">${esc(t.title)}</div>
      ${p ? `<div class="progress-line"><i style="width:${p}%"></i></div>` : ''}
    </div>
    <div class="card-body">
      <div class="card-name">${esc(t.title)}</div>
      ${epLine ? `<div class="card-ep">${esc(epLine)}</div>` : ''}
      <div class="card-sub">${esc(bits.join(' · '))}</div>
    </div>
  </div>`;
}

function bindHomeEvents() {
  const inp = $('#sq');
  const doGo = () => {
    const v = (inp && inp.value || '').trim();
    if (!v) { if (inp) inp.focus(); return; }
    goSearch(v);
  };
  const btn = $('#btn-search');
  if (btn) btn.onclick = doGo;
  const stopBtn = $('#sr-stop');
  if (stopBtn) stopBtn.onclick = () => stopSearchRun();
  const clearBtn = $('#sq-clear');
  const syncClear = () => { if (clearBtn) clearBtn.hidden = !(inp && inp.value.trim()); };
  if (clearBtn) clearBtn.onclick = () => {
    if (inp) { inp.value = ''; }
    if (typeof cancelSearch === 'function' && S.search && !S.search.loading) cancelSearch();
    hideSug(); syncClear(); if (inp) inp.focus();
  };
  syncClear();
  const pipe = $('#auto-pipe');
  if (pipe) pipe.onchange = () => {
    qqtvStorageSet('qqtv_auto_pipe', pipe.checked ? '1' : '0');
  };
  if (inp) {
    inp.addEventListener('input', () => { syncClear(); onSearchInput(); });
    inp.addEventListener('focus', () => { if (inp.value.trim()) onSearchInput(); });
    inp.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') { hideSug(); return; }
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        if (!SUG.items.length) return;
        e.preventDefault();
        moveSug(e.key === 'ArrowDown' ? 1 : -1);
        return;
      }
      if (e.key === 'Enter') {
        e.preventDefault();
        if (SUG.items.length && SUG.active >= 0 && SUG.items[SUG.active]) {
          runSugItem(SUG.items[SUG.active]);
          return;
        }
        doGo();
      }
    });
  }
  bindSearchEvents();
}

// 继续集数文案：优先显示看到的具体集名，其次按集序号生成
function epShortContinue(prog) {
  if (!prog) return '';
  if (prog.completed) return '已看完';
  const name = String(prog.episodeName || '').trim();
  const idx = typeof prog.episodeIndex === 'number' && prog.episodeIndex >= 0 ? prog.episodeIndex : -1;
  if (name) return /^第/.test(name) ? `继续${name}` : `继续 ${name}`;
  if (idx >= 0) return `继续第 ${idx + 1} 集`;
  return (prog.episodeCount || 0) > 1 ? '继续第 1 集' : '继续播放';
}
function epContinueText(prog) {
  if (!prog) return '';
  const count = prog.episodeCount || 0;
  if (prog.completed) return count > 1 ? `已看完 · 共 ${count} 集` : '已看完';
  const label = epShortContinue(prog);
  return count > 1 ? `${label} · 共 ${count} 集` : label;
}
function epUpdateText(t) {
  const count = (t && t.episodeCount) || 0;
  if (count <= 1) return '';
  const latest = String((t && t.latestEpisode) || '').trim();
  return `更新至 ${latest || ('第 ' + count + ' 集')} · 共 ${count} 集`;
}

function cardHTML(t) {
  const p = t.progress && !t.progress.completed ? pct(t.progress) : 0;
  const sub = [t.license || '', (t.tags || []).slice(0, 2).join(' / ')].filter(Boolean).map(esc).join(' · ');
  const progEp = epContinueText(t.progress);
  const updEp = epUpdateText(t);
  const epLine = progEp ? `${progEp}${p ? ' · 已看 ' + p + '%' : ''}` : updEp;
  return `<div class="card" data-open="${esc(t.id)}"${t.progress ? ` data-lp-delhist="${esc(t.id)}"` : ''}>
    <div class="cover" style="${coverStyle(t.id)}">
      ${coverImgHTML(t.poster)}
      ${t.year ? `<span class="badge">${t.year}</span>` : ''}
      <span class="badge right">${t.sourceCount} 个源</span>
      <div class="cover-title">${esc(t.title)}</div>
      ${p ? `<div class="progress-line"><i style="width:${p}%"></i></div>` : ''}
    </div>
    <div class="card-body">
      <div class="card-name">${esc(t.title)}</div>
      ${epLine ? `<div class="card-ep">${esc(epLine)}</div>` : ''}
      <div class="card-sub">${sub || '&nbsp;'}</div>
    </div>
  </div>`;
}

function cwCardHTML(h) {
  const p = pct(h);
  const epBadge = epShortContinue(h);
  const epLine = epContinueText(h);
  return `<div class="card cw-card" data-open="${esc(h.titleId)}" data-lp-delhist="${esc(h.titleId)}" title="长按或右键删除观看记录">
    <div class="cover" style="${coverStyle(h.titleId)}">
      ${coverImgHTML(h.poster)}
      ${epBadge ? `<span class="badge ep-badge">${esc(epBadge)}</span>` : ''}
      <span class="badge right">已看 ${p}%</span>
      <div class="cover-title">${esc(h.title || '')}</div>
      <div class="progress-line"><i style="width:${p}%"></i></div>
    </div>
    <div class="card-body">
      <div class="card-name">${esc(h.title || h.titleId || '继续播放')}</div>
      ${epLine ? `<div class="card-ep">${esc(epLine)}</div>` : ''}
      <div class="card-sub">${fmtTime(h.positionSec)} / ${fmtTime(h.durationSec)}${h.sourceLabel ? ' · ' + esc(h.sourceLabel) : ''}</div>
    </div>
  </div>`;
}

// ================= DETAIL =================
function openTitleFromCard(id, opts) {
  id = String(id || '').trim();
  if (!id) return;
  opts = opts || {};
  const auto = opts.autoPlay !== false;
  if (auto) unlockVideoForPlayback();
  S._autoPlayFor = auto ? id : '';
  S._autoPlayAt = auto ? Date.now() : 0;
  S._autoCompareDone = '';
  const target = '#/t/' + encodeURIComponent(id);
  if (location.hash === target) showDetail(id);
  else location.hash = target;
}

async function showDetail(id) {
  closePlayerIfOpen();
  S._autoCompareDone = '';
  appEl.innerHTML = headerHTML('home') + `<main class="wrap"><div class="loading">加载中…</div></main>`;
  window.scrollTo(0, 0);
  await loadDetail(id, {});
}

async function loadDetail(id, opts) {
  const res = await api('/api/titles/' + encodeURIComponent(id) + '?deviceId=' + encodeURIComponent(S.deviceId));
  if (!isDetailRoute(id)) return;
  if (!res || res.error) {
    S.title = null;
    if (S._autoPlayFor === id) { S._autoPlayFor = ''; S._autoPlayAt = 0; }
    appEl.innerHTML = headerHTML('home') + `<main class="wrap"><div class="empty">${esc((res && res.error) || '加载失败')}<br><br><a class="btn" href="/#/">返回首页</a></div></main>`;
    return;
  }
  S.title = res;
  if (!opts.keepCompare) S.compare = null;
  renderDetail();
  const cardAutoPlay = S._autoPlayFor === id && Date.now() - (S._autoPlayAt || 0) < 60000;
  if (((res.title && res.title.dynamic) || cardAutoPlay) && !opts.noAutoCompare) {
    setTimeout(() => { if (!P.open && isDetailRoute(id) && S.title && S.title.title.id === id) autoCompareTitle(id); }, 40);
  }
  if (res.refreshPending && !opts.noRefresh) {
    setTimeout(async () => {
      if (!isDetailRoute(id) || !S.title || S.title.title.id !== id || P.open || S._detailLoading) return;
      S._detailLoading = true;
      const r2 = await api('/api/titles/' + encodeURIComponent(id) + '?deviceId=' + encodeURIComponent(S.deviceId));
      S._detailLoading = false;
      if (isDetailRoute(id) && S.title && S.title.title.id === id && !P.open && r2 && !r2.error) {
        const y = window.scrollY;
        S.title = r2;
        renderDetail();
        window.scrollTo(0, y);
      }
    }, 2600);
  }
}

function probeLine(s) {
  const parts = [];
  if (s.lastProbe) {
    if (s.lastProbe.ok) {
      if (s.kind === 'local') parts.push('服务器预检：本地文件就绪');
      else parts.push('服务器预检：可用' + (s.lastProbe.ttfbMs ? ' · 首字 ' + s.lastProbe.ttfbMs + 'ms' : '') + (s.lastProbe.kbps ? ' · ' + fmtRate(s.lastProbe.kbps) : ''));
    } else {
      parts.push('服务器预检：不可用（' + (s.lastProbe.error || '未知错误') + '）');
    }
  } else {
    parts.push('服务器预检：进行中…');
  }
  const lp = s.stats && s.stats.lastClientProbe;
  if (lp) {
    if (lp.ok) parts.push('上次实测：' + fmtRate(lp.kbps) + ' · 首字 ' + lp.ttfbMs + 'ms');
    else parts.push('上次实测失败：' + (lp.error || '未知错误'));
  }
  if (s.stats && s.stats.attempts > 0) parts.push('成功率 ' + Math.round((s.stats.ok / s.stats.attempts) * 100) + '%');
  if (s.stats && s.stats.stalls > 0) parts.push('累计卡顿 ' + s.stats.stalls + ' 次');
  return parts.map(esc).join(' ｜ ');
}

function comparePanelHTML() {
  const cmp = S.compare;
  const d = S.title;
  if (!cmp) return '';
  if (cmp.loading) {
    return `<div class="panel"><h3>播放对比</h3><div class="loading"><span class="spinner"></span> 正在当前网络下实测各候选源的播放速度（首字延迟与吞吐）…</div></div>`;
  }
  if (cmp.error) {
    return `<div class="panel"><h3>选源对比</h3><div class="status-box bad">对比失败：${esc(cmp.error)}</div></div>`;
  }
  const ranking = cmp.ranking || [];
  if (!ranking.length) return '';
  const bestId = cmp.bestSourceId;
  const bestSrc = d && d.sources ? d.sources.find((x) => x.id === bestId) : null;
  const rows = ranking.map((r, i) => {
    const s = d.sources.find((x) => x.id === r.sourceId) || {};
    const isBest = r.sourceId === bestId;
    return `<div class="rank-row ${isBest ? 'best' : ''}" ${isBest ? '' : `data-play-src="${esc(r.sourceId)}"`}>
      <div class="rank-no">${i + 1}</div>
      <div class="rank-main">
        <div class="rank-top">
          <span class="rank-label">${esc(r.label || s.label || '')}</span>
          ${isBest ? '<span class="tag rec">推荐 · 已选</span>' : ''}
          <span class="tag ${esc(s.kind || '')}">${kindLabel(s.kind)}</span>
          ${s.quality ? `<span class="tag">${esc(s.quality)}</span>` : ''}
        </div>
        <div class="rank-reason">${esc(r.reason || '')}</div>
        <div class="score-bar"><i style="width:${Math.max(0, Math.min(100, r.score || 0))}%"></i></div>
      </div>
      <div class="rank-score">${r.score}<small> 分</small></div>
    </div>`;
  }).join('');
  return `<div class="panel">
    <div class="compare-head">
      <h3>播放对比结果</h3>
      ${bestId ? `<button class="btn primary small" data-play-src="${esc(bestId)}">播放推荐源${bestSrc ? ' · ' + esc(bestSrc.label) : ''}</button>` : ''}
    </div>
    ${cmp.aiSummary ? `<div class="ai-summary"><b>AI 建议：</b>${esc(cmp.aiSummary)}</div>` : ''}
    <p class="summary-line">${esc(cmp.summary || '')}</p>
    ${rows}
  </div>`;
}

function hdTMDBImage(src, kind) {
  const u = posterSrc(src);
  if (!u) return '';
  if (/image\.tmdb\.org\/t\/p\//i.test(u)) {
    if (kind === 'poster') return u.replace(/\/t\/p\/[^/]+\//i, '/t/p/original/');
    return u.replace(/\/t\/p\/[^/]+\//i, '/t/p/w1280/');
  }
  return u;
}
function detailPosterSrc(t, meta) {
  const list = [meta && meta.poster, t && t.poster];
  for (const item of list) {
    const u = hdTMDBImage(item, 'poster');
    if (u) return u;
  }
  return '';
}
function detailBackdropSrc(meta) {
  return hdTMDBImage(meta && meta.backdrop, 'backdrop');
}
function detailCoverImgHTML(src) {
  const u = posterSrc(src) || COVER_FALLBACK;
  return `<img class="cover-img detail-cover-img" src="${esc(u)}" data-fb="${esc(COVER_FALLBACK)}" alt="" decoding="async" fetchpriority="high" referrerpolicy="no-referrer">`;
}
function detailEpisodeProgressMatches(prog, sourceId, index, name) {
  if (!prog || prog.completed) return false;
  if (prog.episodeName && name) return normEpName(prog.episodeName) === normEpName(name);
  return !prog.episodeName && typeof prog.episodeIndex === 'number' && prog.episodeIndex === index;
}
function detailEpisodeProgressIndex(prog, eps) {
  if (!prog || !Array.isArray(eps) || !eps.length) return -1;
  let idx = -1;
  if (prog.episodeName) idx = findEpisodeIndexByName(eps, prog.episodeName);
  if (idx < 0 && prog.episodeCount > 0 && typeof prog.episodeIndex === 'number' && prog.episodeIndex >= 0 && prog.episodeIndex < eps.length) idx = prog.episodeIndex;
  return idx;
}
function detailStartSec(d, sourceId, index, name) {
  const prog = d && d.progress;
  if (!prog || prog.completed || !detailEpisodeProgressMatches(prog, sourceId, index, name)) return 0;
  return Math.max(0, Number(prog.positionSec) || 0);
}
const LAST_EP_KEY = 'qqtv_last_episode';
function loadLastEpisodes() {
  try {
    const obj = JSON.parse(qqtvStorageGet(LAST_EP_KEY) || '{}');
    return obj && typeof obj === 'object' ? obj : {};
  } catch (e) { return {}; }
}
function saveLastEpisode(titleId, sourceId, index, name) {
  titleId = String(titleId || '');
  const idx = Number(index);
  if (!titleId || !Number.isFinite(idx) || idx < 0) return;
  const map = loadLastEpisodes();
  map[titleId] = { sourceId: String(sourceId || ''), index: Math.floor(idx), name: String(name || ''), at: Date.now() };
  const keys = Object.keys(map);
  if (keys.length > 200) {
    keys.sort((a, b) => (Number(map[a] && map[a].at) || 0) - (Number(map[b] && map[b].at) || 0));
    keys.slice(0, keys.length - 200).forEach((k) => { delete map[k]; });
  }
  qqtvStorageSet(LAST_EP_KEY, JSON.stringify(map));
}
function rememberedEpisodeFor(titleId) {
  if (!titleId) return null;
  const r = loadLastEpisodes()[titleId];
  const idx = Number(r && r.index);
  if (!r || typeof r !== 'object' || !Number.isFinite(idx) || idx < 0) return null;
  return { sourceId: String(r.sourceId || ''), index: Math.floor(idx), name: String(r.name || ''), at: Number(r.at) || 0 };
}
function forgetRememberedEpisode(titleId) {
  if (!titleId) return;
  const map = loadLastEpisodes();
  if (!Object.prototype.hasOwnProperty.call(map, titleId)) return;
  delete map[titleId];
  qqtvStorageSet(LAST_EP_KEY, JSON.stringify(map));
}
function rememberCurrentEpisodeSelection() {
  if (!P.open || P.isLive || !P.titleId || P.episodeIndex < 0) return;
  saveLastEpisode(P.titleId, P.sourceId, P.episodeIndex, P.episodeName || '');
  if (S.title && S.title.title && S.title.title.id === P.titleId) {
    S.detailSel = { titleId: P.titleId, sourceId: P.sourceId, name: P.episodeName || '', index: P.episodeIndex };
  }
}
function detailEpisodeState(d) {
  if (!d || !d.title) return null;
  const sources = (d.sources || []).filter((s) => s && s.enabled !== false);
  const prog = d.progress;
  if (typeof S !== 'undefined' && S.detailSel && S.detailSel.titleId !== d.title.id) S.detailSel = null;
  const memorySel = (typeof S !== 'undefined' && S.detailSel && S.detailSel.titleId === d.title.id) ? S.detailSel : null;
  let remembered = null;
  if (!memorySel) {
    const rem = rememberedEpisodeFor(d.title.id);
    if (rem) {
      const progAt = prog && prog.updatedAt ? Date.parse(String(prog.updatedAt)) : 0;
      if (!prog || rem.at >= (Number.isFinite(progAt) ? progAt : 0)) remembered = rem;
    }
  }
  const preferredSourceId = (memorySel && memorySel.sourceId) || (remembered && remembered.sourceId) || (prog && prog.sourceId) || '';
  let src = preferredSourceId
    ? sources.find((s) => s.id === preferredSourceId && Array.isArray(s.episodes) && s.episodes.length) || null
    : null;
  if (!src) {
    let max = 0;
    sources.forEach((s) => {
      const n = Array.isArray(s.episodes) ? s.episodes.length : 0;
      if (n > max) { max = n; src = s; }
    });
  }
  if (!src) return null;
  const episodes = Array.isArray(src.episodes) ? src.episodes : [];
  if (episodes.length <= 1) return null;
  let index = -1;
  let manual = false;
  if (memorySel) {
    if (memorySel.name) index = findEpisodeIndexByName(episodes, memorySel.name);
    if (index < 0 && typeof memorySel.index === 'number' && memorySel.index >= 0 && memorySel.index < episodes.length) index = memorySel.index;
    manual = index >= 0;
  }
  if (index < 0 && remembered) {
    if (remembered.name) index = findEpisodeIndexByName(episodes, remembered.name);
    if (index < 0 && remembered.index >= 0 && remembered.index < episodes.length) index = remembered.index;
    manual = index >= 0;
  }
  let fromProgress = false;
  if (index < 0) {
    const info = episodeInfoFor(src, prog);
    index = info.index >= 0 ? info.index : episodes.length - 1;
    if (prog && !prog.completed) {
      const pIdx = detailEpisodeProgressIndex(prog, episodes);
      const epName = episodes[index] && episodes[index].name || '';
      fromProgress = pIdx === index && detailEpisodeProgressMatches(prog, src.id, index, epName);
    }
  }
  const ep = episodes[index] || {};
  return { source: src, episodes, index, name: ep.name || '', fromProgress, manual };
}
function detailEpisodeSelection(st) {
  if (!st) return { episode: null, start: 0 };
  const ep = st.episodes[st.index] || {};
  const name = ep.name || '';
  const episode = name ? { name, index: st.index, strict: true } : (st.index >= 0 ? { index: st.index } : null);
  return { episode, start: detailStartSec(S.title, st.source.id, st.index, name) };
}
function fmtUpdateTime(iso) {
  try {
    const d = new Date(iso);
    if (!isFinite(d.getTime())) return '';
    const now = new Date();
    const dayStart = (x) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
    const days = Math.round((dayStart(now) - dayStart(d)) / 86400000);
    const hm = d.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false });
    if (days === 0) return '今天 ' + hm;
    if (days === 1) return '昨天 ' + hm;
    if (days === 2) return '前天 ' + hm;
    return fmtDate(iso);
  } catch (e) { return ''; }
}
const DETAIL_EP_PAGE_SIZE = 40;
function detailEpPageKey(d, st) {
  return ((d && d.title && d.title.id) || '') + '|' + ((st && st.source && st.source.id) || '');
}
function detailEpPageRange(page, total) {
  const start = page * DETAIL_EP_PAGE_SIZE + 1;
  const end = Math.min(total, (page + 1) * DETAIL_EP_PAGE_SIZE);
  return start + '-' + end;
}
function detailEpPageNumbers(page, count) {
  if (count <= 7) return Array.from({ length: count }, (_, i) => i);
  const picked = new Set([0, count - 1, page - 1, page, page + 1]);
  const nums = [...picked].filter((n) => n >= 0 && n < count).sort((a, b) => a - b);
  const out = [];
  let prev = -1;
  for (const n of nums) {
    if (prev >= 0 && n - prev > 1) out.push(null);
    out.push(n);
    prev = n;
  }
  return out;
}
function detailEpPageCount(total) {
  return Math.max(1, Math.ceil((Number(total) || 0) / DETAIL_EP_PAGE_SIZE));
}
function detailEpisodesHTML(d, st) {
  if (!st) return '';
  const eps = st.episodes || [];
  const asc = getPrefs().epOrder === 'asc';
  const updatedRaw = String(d.episodeUpdatedAt || '').trim();
  const updated = updatedRaw || (d.title && d.title.updatedAt && !/^0001-01-01/.test(String(d.title.updatedAt)) ? d.title.updatedAt : '');
  const updatedText = updated ? fmtUpdateTime(updated) : '';
  const pIdx = detailEpisodeProgressIndex(d.progress, eps);
  const curLabel = (eps[st.index] && eps[st.index].name) || ('第 ' + (st.index + 1) + ' 集');
  const defaultText = st.fromProgress ? '默认选中上次看到：' + curLabel : (st.manual ? '当前选中：' + curLabel : '默认选中最新一集：' + curLabel);
  const latestIdx = eps.length - 1;
  const latestLabel = (eps[latestIdx] && eps[latestIdx].name) || ('第 ' + (latestIdx + 1) + ' 集');
  const progressLabel = pIdx >= 0 && d.progress && !d.progress.completed
    ? ((eps[pIdx] && eps[pIdx].name) || ('第 ' + (pIdx + 1) + ' 集')) : '';
  const pageCount = detailEpPageCount(eps.length);
  const key = detailEpPageKey(d, st);
  let page = 0;
  if (typeof S !== 'undefined' && S.detailEpPage && S.detailEpPage.key === key && Number.isFinite(Number(S.detailEpPage.page))) {
    page = Math.max(0, Math.min(pageCount - 1, Math.floor(Number(S.detailEpPage.page))));
  } else {
    page = st.index >= 0 ? Math.min(pageCount - 1, Math.floor(st.index / DETAIL_EP_PAGE_SIZE)) : 0;
  }
  const pageStart = page * DETAIL_EP_PAGE_SIZE;
  const pageEnd = Math.min(eps.length, pageStart + DETAIL_EP_PAGE_SIZE);
  const pageIndices = [];
  for (let i = pageStart; i < pageEnd; i++) pageIndices.push(i);
  if (!asc) pageIndices.reverse();
  const items = pageIndices.map((i) => {
    const e = eps[i] || {};
    const label = e.name || ('第 ' + (i + 1) + ' 集');
    const active = i === st.index;
    return `<button type="button" class="detail-ep-item${active ? ' active' : ''}" data-detail-ep-select="${i}" aria-pressed="${active}" aria-label="播放第 ${i + 1} 集 ${esc(label)}" title="播放 ${esc(label)}">
      <span class="detail-ep-name">${esc(label)}</span>
    </button>`;
  }).join('');
  let pager = '';
  if (pageCount > 1) {
    const nums = detailEpPageNumbers(page, pageCount).map((n) => {
      if (n === null) return '<span class="detail-ep-page-gap" aria-hidden="true">…</span>';
      const range = detailEpPageRange(n, eps.length);
      return `<button type="button" class="detail-ep-page-btn${n === page ? ' active' : ''}" data-detail-ep-page="${n}" aria-current="${n === page ? 'page' : 'false'}" aria-label="第 ${n + 1} 页，第 ${range} 集" title="第 ${n + 1} 页">${range}</button>`;
    }).join('');
    pager = `<div class="detail-ep-pager" role="navigation" aria-label="选集分页">
      <button type="button" class="detail-ep-page-btn" data-detail-ep-page="${page - 1}" ${page === 0 ? 'disabled' : ''}>上一页</button>
      ${nums}
      <button type="button" class="detail-ep-page-btn" data-detail-ep-page="${page + 1}" ${page >= pageCount - 1 ? 'disabled' : ''}>下一页</button>
      <span class="detail-ep-page-info">第 ${page + 1} / ${pageCount} 页 · 每页 ${DETAIL_EP_PAGE_SIZE} 集</span>
    </div>`;
  }
  const infoChips = [];
  if (progressLabel) infoChips.push(`<span class="detail-ep-info-chip resume">上次看到：<b>${esc(progressLabel)}</b></span>`);
  infoChips.push(`<span class="detail-ep-info-chip latest">最新一集：<b>${esc(latestLabel)}</b>${updatedText ? `<span class="detail-ep-updated"> · 更新于 ${esc(updatedText)}</span>` : ''}</span>`);
  return `<section class="detail-episodes" id="detail-episodes" data-ep-source="${esc(st.source.id)}">
    <div class="section-head detail-ep-head">
      <h2>选集</h2>
      <span class="sub" id="detail-ep-sub">共 ${eps.length} 集 · ${esc(defaultText)}${pageCount > 1 ? ` · 第 ${page + 1}/${pageCount} 页` : ''}</span>
      <div class="detail-ep-tools">
        <button type="button" class="btn small primary" id="detail-ep-play-selected" data-detail-play-selected><span class="ico-play" aria-hidden="true"></span>播放选中集</button>
        <button type="button" class="btn small" id="detail-ep-order" aria-label="切换选集排序">${asc ? '正序<span class="ico-arrow up" aria-hidden="true"></span>' : '倒序<span class="ico-arrow down" aria-hidden="true"></span>'}</button>
      </div>
    </div>
    <div class="detail-ep-info" id="detail-ep-info">${infoChips.join('')}</div>
    <div class="detail-ep-grid" role="group" aria-label="剧集列表">${items}</div>
    ${pager}
  </section>`;
}
function detailEpGoPage(page) {
  const d = S.title, st = detailEpisodeState(d);
  if (!d || !st) return;
  const count = detailEpPageCount(st.episodes.length);
  const next = Math.max(0, Math.min(count - 1, Math.floor(Number(page) || 0)));
  S.detailEpPage = { key: detailEpPageKey(d, st), page: next };
  renderDetail();
  const el = document.getElementById('detail-episodes');
  if (el && typeof el.scrollIntoView === 'function') {
    try { el.scrollIntoView({ block: 'start' }); } catch (e) {}
  }
}
function detailSelectEpisode(index, opts) {
  const d = S.title, st = detailEpisodeState(d);
  if (!d || !st || !Number.isFinite(Number(index))) return;
  const i = Math.max(0, Math.min(st.episodes.length - 1, Math.floor(Number(index))));
  S.detailSel = { titleId: d.title.id, sourceId: st.source.id, name: st.episodes[i] && st.episodes[i].name || '', index: i };
  saveLastEpisode(d.title.id, st.source.id, i, S.detailSel.name);
  if (opts && opts.play) return detailPlaySelected(i);
  renderDetail();
}
function detailToggleEpOrder() {
  setPref('epOrder', getPrefs().epOrder === 'asc' ? 'desc' : 'asc');
  if (S.title) {
    const st = detailEpisodeState(S.title);
    S.detailEpPage = st ? { key: detailEpPageKey(S.title, st), page: 0 } : null;
  }
  renderDetail();
}
function detailPlaySelected(index) {
  const d = S.title, st = detailEpisodeState(d);
  if (!d || !st) return;
  const n = Number(index);
  const i = Number.isFinite(n) ? Math.max(0, Math.min(st.episodes.length - 1, Math.floor(n))) : st.index;
  const ep = st.episodes[i] || {};
  const name = ep.name || '';
  if (i !== st.index) S.detailSel = { titleId: d.title.id, sourceId: st.source.id, name, index: i };
  saveLastEpisode(d.title.id, st.source.id, i, name);
  const episode = name ? { name, index: i, strict: true } : { index: i };
  return playSource(st.source, detailStartSec(d, st.source.id, i, name), {
    titleId: d.title.id, titleName: d.title.title, episode, progress: d.progress,
  });
}

function renderDetail() {
  const d = S.title;
  if (!d) return;
  const t = d.title;
  const prog = d.progress;
  const resumePos = prog && !prog.completed && prog.positionSec > 3 ? prog.positionSec : 0;
  const resumeSrc = resumePos && prog.sourceId ? d.sources.find((s) => s.id === prog.sourceId && s.enabled) : null;
  const resumeEp = epShortText(prog);
  const cmp = S.compare || {};
  const ranking = cmp.ranking || [];
  const rankBy = {};
  ranking.forEach((r) => { rankBy[r.sourceId] = r; });
  const bestId = cmp.bestSourceId;
  const comparing = !!cmp.loading;
  const epState = detailEpisodeState(d);
  const heroPoster = detailPosterSrc(t, d.meta);
  const heroBackdrop = detailBackdropSrc(d.meta);

  const srcHTML = d.sources.map((s) => {
    const r = rankBy[s.id];
    const isBest = s.id === bestId;
    const epCount = Array.isArray(s.episodes) ? s.episodes.length : 0;
    return `<div class="src-card ${isBest ? 'best' : ''}">
      <div class="src-main">
        <div class="src-title">${esc(s.label)}
          <span class="tag ${esc(s.kind)}">${kindLabel(s.kind)}</span>
          ${s.quality ? `<span class="tag">${esc(s.quality)}</span>` : ''}
          ${epCount > 1 ? `<span class="tag ok">${epCount} 集</span>` : ''}
          ${s.bitrateKbps ? `<span class="tag">≈ ${(s.bitrateKbps / 1000).toFixed(1)} Mbps</span>` : ''}
          ${isBest ? '<span class="tag rec">推荐</span>' : ''}
        </div>
        <div class="src-notes">${probeLine(s)}</div>
        ${s.notes ? `<div class="src-notes">${esc(s.notes)}</div>` : ''}
      </div>
      <div class="src-actions">
        ${r ? `<span class="score-chip">${r.score}<small> 分</small></span>` : ''}
        ${s.pageUrl ? `<a class="btn small" href="${esc(s.pageUrl)}" target="_blank" rel="noopener noreferrer" title="打开源站页面">查看页面</a>` : ''}
        <button class="btn small" data-play-src="${esc(s.id)}">${epCount > 1 ? '选集播放' : '播放'}</button>
      </div>
    </div>`;
  }).join('');

  appEl.innerHTML = headerHTML('home') + `<main class="wrap">
    <a class="back-link" href="/#/"><svg class="ico-svg" viewBox="0 0 24 24" aria-hidden="true"><path d="M14.5 6.5 9.5 12l5 5.5"/></svg>返回搜片对比</a>
    <section class="detail-hero">
      <div class="detail-cover" style="${coverStyle(t.id)}">${detailCoverImgHTML(heroPoster || t.poster)}<button type="button" class="detail-cover-play" id="detail-cover-play" aria-label="播放当前选集"><svg viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M6.8 5.4v13.2L17.2 12z"/></svg></button><div class="cover-title">${esc(t.title)}</div></div>
      <div class="detail-info">
        <h1>${esc(t.title)}</h1>
        <div class="meta">
          ${t.year ? `<span class="tag">${t.year}</span>` : ''}
          ${t.license ? `<span class="tag">${esc(t.license)}</span>` : ''}
          <span class="tag">${d.sources.length} 个候选源</span>
          ${t.durationSec ? `<span class="tag">${fmtTime(t.durationSec)}</span>` : ''}
          ${(t.tags || []).map((x) => `<span class="tag">${esc(x)}</span>`).join('')}
        </div>
        <p class="desc">${esc(t.description || '')}</p>
        <div class="actions">
          <button class="btn primary big" id="btn-compare" ${comparing ? 'disabled' : ''}>${comparing ? '对比中…' : '重新测速并播放最优源'}</button>
          ${resumeSrc ? `<button class="btn big" id="btn-resume">继续播放${resumeEp ? ' · ' + esc(resumeEp) : ''} · ${esc(resumeSrc.label)} · ${fmtTime(resumePos)}</button>` : ''}
          ${resumePos && !resumeSrc ? `<span style="color:var(--muted);font-size:13px">上次看到${resumeEp ? ' ' + esc(resumeEp) + ' ' : ' '}${fmtTime(resumePos)}，将接上进度继续播放</span>` : ''}
        </div>
        ${resumeEp || (d.sources[0] && d.sources[0].episodes && d.sources[0].episodes.length > 1) ? `<div class="detail-ep-hint">${resumeEp ? '上次观看：' + esc(resumeEp) : ''}${!resumeEp && d.sources[0] && d.sources[0].episodes && d.sources[0].episodes.length > 1 ? '多集剧集：点击任意一集立即播放；默认选中最新一集，支持换源同步同一集与播放位置。' : ''}</div>` : ''}
      </div>
    </section>
    ${epState ? detailEpisodesHTML(d, epState) : ''}
    <div id="compare-panel">${comparePanelHTML()}</div>
    <div class="section-head"><h2>可用资源</h2><span class="sub">同一作品内选源 · 画质为源站标注，实际画质以播放清单为准</span></div>
    <div class="source-selection">${sourceSelectionControls()}</div>
    <div class="src-list">${srcHTML || '<div class="empty">该影片暂无可用的资源</div>'}</div>
  </main>`;

  bindSourceSelectionControls();
  const bc = $('#btn-compare');
  if (bc) bc.onclick = onCompareClick;
  const br = $('#btn-resume');
  if (br) br.onclick = () => playSource(resumeSrc, resumePos);
  // Apple TV 风格：用高清剧照/海报生成详情头图背后的柔焦氛围背景
  const heroEl = appEl.querySelector('.detail-hero');
  const heroBg = posterSrc(heroBackdrop) || posterSrc(heroPoster) || posterSrc(t.poster);
  if (heroEl && heroBg && heroEl.style && typeof heroEl.style.setProperty === 'function') {
    heroEl.style.setProperty('--poster', 'url("' + heroBg.replace(/["\\]/g, '\\$&') + '")');
  }
  appEl.onclick = (e) => {
    const target = e && e.target;
    if (!target || typeof target.closest !== 'function') return;
    const stop = () => { if (e.preventDefault) e.preventDefault(); };
    const epPage = target.closest('[data-detail-ep-page]');
    if (epPage) { stop(); if (!epPage.disabled) detailEpGoPage(Number(epPage.dataset.detailEpPage)); return; }
    const epSel = target.closest('[data-detail-ep-select]');
    if (epSel) { stop(); detailSelectEpisode(Number(epSel.dataset.detailEpSelect), { play: true }); return; }
    if (target.closest('#detail-ep-order')) { stop(); detailToggleEpOrder(); return; }
    if (target.closest('[data-detail-play-selected]') || target.closest('#detail-cover-play')) { stop(); detailPlaySelected(); return; }
    const el = target.closest('[data-play-src]');
    if (!el) return;
    const s = d.sources.find((x) => x.id === el.dataset.playSrc);
    if (!s) return;
    if (epState) {
      const cur = detailEpisodeState(S.title) || epState;
      const ep = cur.episodes[cur.index] || {};
      const name = ep.name || '';
      const start = detailStartSec(d, cur.source.id, cur.index, name);
      playSource(s, start, { episode: name ? { name, index: cur.index, strict: true } : { index: cur.index }, progress: d.progress });
    } else {
      playSource(s, resumePos);
    }
  };
}
let comparingLock = false;
let comparingFor = '';
let compareProbeAbort = null;
async function onCompareClick() {
  if (!S.title) return;
  const cid = S.title.title.id;
  if (comparingLock && comparingFor === cid) return;
  const d = S.title;
  comparingLock = true;
  comparingFor = cid;
  const resumePos = d.progress && !d.progress.completed && d.progress.positionSec > 3 ? d.progress.positionSec : 0;
  const epState = detailEpisodeState(d);
  const epSel = epState ? detailEpisodeSelection(epState) : { episode: null, start: resumePos };
  S.compare = { loading: true, titleId: cid };
  renderDetail();
  try {
    const res = await compareSources(d.title.id, { explain: true, sources: d.sources, progress: d.progress, episode: epSel.episode });
    S.compare = Object.assign({ loading: false, titleId: d.title.id }, res);
    renderDetail();
    if (res.bestSourceId) {
      const src = d.sources.find((s) => s.id === res.bestSourceId);
      const se = res.sessions[res.bestSourceId];
      if (src && se) {
        openPlayer({
          titleId: d.title.id, titleName: d.title.title, source: src, playUrl: se.playUrl, startSec: epSel.start,
          episodeIndex: se.episodeIndex, episodeName: se.episodeName,
        });
      }
    } else {
      toast('没有可用源，请查看各资源的探测结果');
    }
  } catch (e) {
    S.compare = { loading: false, titleId: cid, error: String((e && e.message) || e) };
    renderDetail();
  } finally {
    if (comparingFor === cid) { comparingLock = false; comparingFor = ''; }
  }
}

async function autoCompareTitle(id) {
  if (P.open) return;
  if (!S.title || S.title.title.id !== id) return;
  if (S._autoCompareDone === id) return;
  if (comparingLock && comparingFor === id) return;
  S._autoCompareDone = id;
  const autoWant = S._autoPlayFor === id && Date.now() - (S._autoPlayAt || 0) < 60000;
  const enabledSources = (S.title.sources || []).filter((s) => s.enabled);
  if (autoWant && enabledSources.length === 1) {
    S._autoPlayFor = '';
    comparingLock = true;
    comparingFor = id;
    try {
      const d = S.title, src = enabledSources[0], prog = d.progress;
      const resume = prog && !prog.completed && prog.positionSec > 3 ? prog.positionSec : 0;
      const epState = detailEpisodeState(d);
      const epSel = epState ? detailEpisodeSelection(epState) : { episode: null, start: resume };
      toast('正在播放：' + src.label, 2000);
      await playSource(src, epSel.start, { titleId: id, titleName: d.title.title, progress: prog, episode: epSel.episode });
    } catch (e) {
      if (S.title && S.title.title.id === id) {
        S.compare = { loading: false, titleId: id, error: String((e && e.message) || e) };
        renderDetail();
        toast('自动播放失败：' + String((e && e.message) || e), 4000);
      }
    } finally {
      if (comparingFor === id) { comparingLock = false; comparingFor = ''; }
    }
    return;
  }
  comparingLock = true;
  comparingFor = id;
  const epState = detailEpisodeState(S.title);
  const epSel = epState ? detailEpisodeSelection(epState) : { episode: null, start: S.title.progress && !S.title.progress.completed && S.title.progress.positionSec > 3 ? S.title.progress.positionSec : 0 };
  S.compare = { loading: true, titleId: id };
  renderDetail();
  try {
    const res = await compareSources(id, { explain: false, sources: S.title.sources, fast: true, progress: S.title.progress, episode: epSel.episode });
    if (P.open) return;
    if (S.title && S.title.title.id === id) {
      S.compare = Object.assign({ loading: false, titleId: id }, res);
      renderDetail();
      if (S._autoPlayFor === id && Date.now() - (S._autoPlayAt || 0) < 60000) {
        S._autoPlayFor = '';
        // One-shot flow: search -> open compare -> auto compare -> play best source.
        const d = S.title;
        const rank = (res.ranking || []).find((r) => r.score > 0 && res.sessions[r.sourceId] && res.sessions[r.sourceId].playUrl)
          || (res.ranking || []).find((r) => res.sessions[r.sourceId] && res.sessions[r.sourceId].playUrl);
        const pickId = (res.bestSourceId && res.sessions[res.bestSourceId] && res.sessions[res.bestSourceId].playUrl && res.bestSourceId)
          || (rank && rank.sourceId) || '';
        const src = pickId ? (d.sources || []).find((s) => s.id === pickId) : null;
        const se = pickId ? res.sessions[pickId] : null;
        if (src && se && se.playUrl) {
          const prog = d.progress;
          const resume = prog && !prog.completed && prog.positionSec > 3 ? prog.positionSec : 0;
          toast('已自动开始播放推荐源：' + src.label + (se.episodeCount > 1 && se.episodeName ? ' · ' + se.episodeName : ''), 2800);
          openPlayer({
            titleId: id, titleName: d.title.title, source: src, playUrl: se.playUrl, startSec: epSel.start,
            episodeIndex: se.episodeIndex, episodeName: se.episodeName,
          });
        } else {
          toast('对比完成，但没有可用播放源', 3500);
        }
      }
    }
  } catch (e) {
    if (S.title && S.title.title.id === id) {
      S.compare = { loading: false, titleId: id, error: String((e && e.message) || e) };
      renderDetail();
      if (S._autoPlayFor === id) {
        S._autoPlayFor = '';
        toast('自动对比失败：' + String((e && e.message) || e), 4000);
      }
    }
  } finally {
    if (S._autoPlayFor === id && (!S.title || !S.title.title || S.title.title.id !== id)) S._autoPlayFor = '';
    if (comparingFor === id) { comparingLock = false; comparingFor = ''; }
  }
}

async function compareSources(titleId, opts) {
  opts = opts || {};
  let srcs = opts.sources;
  if (!srcs) {
    const d = await api('/api/titles/' + encodeURIComponent(titleId));
    if (d && d.error) throw new Error(d.error);
    srcs = (d && d.sources) || [];
  }
  srcs = srcs.filter((s) => s.enabled);
  if (!srcs.length) throw new Error('没有可用资源');
  const epSource = srcs.find((s) => Array.isArray(s.episodes) && s.episodes.length);
  const reference = opts.episode || (opts.progress && opts.progress.episodeName ? { name: opts.progress.episodeName } : null)
    || episodeInfoFor(epSource || srcs[0], opts.progress);
  const items = srcs.map((s) => {
    const item = { sourceId: s.id };
    const eps = Array.isArray(s.episodes) ? s.episodes : [];
    if (!eps.length) return item;
    if (reference && reference.name) {
      item.episodeName = reference.name;
      item.strictEpisode = true;
      return item;
    }
    if (opts.episode && (opts.episode.name || (typeof opts.episode.index === 'number' && opts.episode.index >= 0))) {
      if (opts.episode.name) item.episodeName = opts.episode.name;
      if (typeof opts.episode.index === 'number' && opts.episode.index >= 0) item.episodeIndex = opts.episode.index;
    } else {
      const sel = episodeInfoFor(s, opts.progress);
      if (sel.index >= 0) {
        item.episodeIndex = sel.index;
        if (sel.name) item.episodeName = sel.name;
      }
    }
    return item;
  });
  const sessRes = await api('/api/sessions', { method: 'POST', body: { items } });
  if (sessRes.error) throw new Error(sessRes.error);
  const rawSessions = sessRes.sessions || [];
  let sessions = rawSessions.filter((se) => se && se.playUrl);
  let sessionErrors = rawSessions.filter((se) => se && se.error).map((se) => se.error);
  if (!sessions.length) {
    // Strict same-episode matching can fail across sources with different
    // numbering or missing episode lists. Retry per source so one strict
    // mismatch never blocks the whole comparison.
    const fallback = await Promise.all(srcs.map(async (s) => {
      const sel = fallbackEpisodeSelection(s, reference && reference.name, opts.progress);
      try {
        return await createSessionFor(s, sel);
      } catch (e) {
        return { sourceId: s.id, error: String((e && e.message) || e) };
      }
    }));
    sessions = fallback.filter((se) => se && se.playUrl);
    sessionErrors = fallback.filter((se) => se && se.error).map((se) => se.error);
  }
  if (!sessions.length) {
    const detail = sessionErrors.find(Boolean) || '';
    throw new Error('无法创建播放会话' + (detail ? '：' + detail : ''));
  }
  const probeBytes = opts.fast ? 96 * 1024 : 512 * 1024;
  const probeTimeout = opts.fast ? 2600 : 6500;
  const probeAc = new AbortController();
  compareProbeAbort = probeAc;
  let results;
  try {
    results = await Promise.all(sessions.map(async (se) => {
      const pr = await probeFetch(se.probeUrl, probeBytes, probeTimeout, probeAc.signal);
      return Object.assign({ sourceId: se.sourceId }, pr);
    }));
  } finally {
    if (compareProbeAbort === probeAc) compareProbeAbort = null;
  }
  if (probeAc.signal.aborted) throw new Error('对比已停止');
  const cmp = await api('/api/probe/compare', {
    method: 'POST',
    body: { deviceId: S.deviceId, titleId, explain: !!opts.explain, strategy: sourceStrategy(), qualityPreference: qualityPreference(), results },
  });
  if (cmp.error) throw new Error(cmp.error);
  const sessionMap = {};
  sessions.forEach((se) => { sessionMap[se.sourceId] = se; });
  return {
    ranking: cmp.ranking || [],
    bestSourceId: cmp.bestSourceId || '',
    summary: cmp.summary || '',
    aiSummary: cmp.aiSummary || '',
    sessions: sessionMap,
    sources: srcs,
  };
}

async function probeFetch(url, bytes, timeoutMs, signal) {
  bytes = bytes || 512 * 1024;
  const ac = new AbortController();
  const timer = setTimeout(() => ac.abort(), timeoutMs || 6500);
  const onAbort = () => ac.abort();
  if (signal) {
    if (signal.aborted) ac.abort();
    else signal.addEventListener('abort', onAbort, { once: true });
  }
  const t0 = performance.now();
  try {
    const res = await fetch(url, { headers: { Range: 'bytes=0-' + (bytes - 1) }, cache: 'no-store', signal: ac.signal });
    const ttfb = Math.round(performance.now() - t0);
    if (!(res.status === 206 || res.ok)) throw new Error('HTTP ' + res.status);
    if (!res.body) throw new Error('浏览器不支持流式读取');
    const reader = res.body.getReader();
    let got = 0;
    while (got < bytes) {
      const chunk = await reader.read();
      if (chunk.done) break;
      got += chunk.value.byteLength;
    }
    const total = performance.now() - t0;
    if (got === 0) throw new Error('空响应');
    const dt = Math.max(total - ttfb, 1) / 1000;
    const kbps = Math.round((got * 8) / dt / 1000);
    return { ok: true, ttfbMs: ttfb, totalMs: Math.round(total), kbps, bytes: got, error: '' };
  } catch (e) {
    const abortedByCaller = !!(signal && signal.aborted);
    const msg = e && e.name === 'AbortError' ? (abortedByCaller ? '已取消' : '超时') : String((e && e.message) || e);
    return { ok: false, ttfbMs: 0, totalMs: 0, kbps: 0, bytes: 0, error: msg };
  } finally {
    clearTimeout(timer);
    if (signal) signal.removeEventListener('abort', onAbort);
  }
}

async function playSource(src, startSec, opts) {
  if (compareProbeAbort) {
    try { compareProbeAbort.abort(); } catch (e) {}
    compareProbeAbort = null;
  }
  opts = opts || {};
  const titleId = opts.titleId || (S.title && S.title.title.id) || '';
  const titleName = opts.titleName || (S.title && S.title.title.title) || '';
  let playUrl = opts.playUrl;
  let episodeIndex = opts.episodeIndex;
  let episodeName = opts.episodeName;
  if (!playUrl) {
    const prog = opts.progress || ((S.title && S.title.title && S.title.title.id === titleId) ? S.title.progress : null);
    let sel;
    if (opts.episode && (opts.episode.name || typeof opts.episode.index === 'number')) {
      sel = opts.episode.name ? { name: opts.episode.name, strict: true } : { index: opts.episode.index };
    } else {
      sel = prog && prog.sourceId && prog.sourceId !== src.id && prog.episodeName
        ? { name: prog.episodeName, strict: true } : episodeInfoFor(src, prog);
    }
    const se = await createSessionFor(src, sel);
    if (!se || se.error || !se.playUrl) { toast('无法创建播放会话：' + ((se && se.error) || '未知错误')); return; }
    playUrl = se.playUrl;
    episodeIndex = se.episodeIndex;
    episodeName = se.episodeName;
  }
  openPlayer({
    titleId, titleName, source: src, playUrl, startSec: startSec || 0,
    episodeIndex, episodeName, keepSwitches: !!opts.keepSwitches,
  });
}

async function openSourcePanel() {
  if (!P.open || !P.titleId) return;
  const generation = P.generation, titleId = P.titleId;
  const current = () => P.open && P.generation === generation && P.titleId === titleId;
  let detail = S.title;
  if (!detail || detail.title.id !== titleId) detail = await api('/api/titles/' + encodeURIComponent(titleId));
  if (!current()) return;
  if (!detail || detail.error) { toast('无法加载资源列表'); return; }
  const player = playerRoot.querySelector('.player');
  if (!player) return;
  const previous = document.getElementById('p-source-panel');
  if (previous) { previous.remove(); return; }
  const sources = (detail.sources || []).filter((s) => s.enabled);
  const panel = document.createElement('div');
  panel.id = 'p-source-panel'; panel.className = 'fx-player-panel source-panel';
  panel.innerHTML = `<div class="source-panel-head"><b>选择资源 · ${esc(P.titleName)}</b><button class="pill-btn" data-source-close>关闭</button></div>
    <p>仅当前作品的资源；换源必须匹配同一集，不会按列表位置跳到其他集。画质为源标注。</p>
    ${sources.map((s) => `<button class="source-option" data-source-id="${esc(s.id)}" ${s.id === P.sourceId ? 'disabled' : ''} aria-label="选择资源 ${esc(s.label)}"><b>${esc(s.label)}</b><span>${esc(s.quality || '画质未知')} · ${(s.episodes || []).length || '单'} 集${s.id === P.sourceId ? ' · 当前资源' : ''}</span></button>`).join('')}`;
  const panelHost = (player.querySelector && player.querySelector('.player-stage')) || player;
  panelHost.appendChild(panel);
  panel.onkeydown = (e) => { if (e.key === 'Escape') { e.stopPropagation(); panel.remove(); document.getElementById('p-switch')?.focus(); } };
  panel.onclick = async (e) => {
    e.stopPropagation();
    if (e.target.closest('[data-source-close]')) { panel.remove(); return; }
    const button = e.target.closest('[data-source-id]');
    if (!button || button.disabled || !current()) return;
    const source = sources.find((s) => s.id === button.dataset.sourceId);
    if (!source) return;
    button.disabled = true;
    const episode = P.episodeName ? { name: P.episodeName, strict: true } : null;
    const session = await createSessionFor(source, episode);
    if (!current()) return;
    if (!session || session.error || !session.playUrl) { button.disabled = false; toast('无法切换：' + ((session && session.error) || '未找到同集资源')); return; }
    const position = P.video && Number.isFinite(P.video.currentTime) ? P.video.currentTime : 0;
    openPlayer({ titleId, titleName: P.titleName, source, playUrl: session.playUrl, startSec: position,
      episodeIndex: session.episodeIndex, episodeName: session.episodeName, keepSleepTimer: true });
    toast('已切换资源：' + source.label);
  };
  panel.querySelector('[data-source-close]')?.focus();
}

// ================= 播放页详情（基于视频详情页：头图信息 / 选集 / 资源 / 画质） =================
const PLAYER_REC_CACHE = { at: 0, items: [], promise: null };

function playerRecSeasonBase(title) {
  return String(title || '').trim().toLowerCase()
    .replace(/第\s*[0-9一二三四五六七八九十百]+\s*季/g, ' ')
    .replace(/season\s*\d+/g, ' ')
    .replace(/\bs\d{1,2}\b/g, ' ')
    .replace(/\s+/g, ' ').trim();
}
function playerRecHasSeason(title) {
  return /(第\s*[0-9一二三四五六七八九十百]+\s*季|season\s*\d+|\bs\d{1,2}\b)/i.test(String(title || ''));
}
function playerRecTerms(t) {
  const out = new Set();
  const add = (v) => { const s = String(v || '').trim().toLowerCase(); if (s && !['网络热播', '多源聚合', '在线热播'].includes(s)) out.add(s); };
  for (const x of ((t && t.tags) || [])) add(x);
  for (const x of ((t && t.genres) || [])) add(x);
  if (t && t.typeName) add(t.typeName);
  if (t && typeof hotCategoryOf === 'function') add(hotCategoryOf(t));
  return out;
}
function playerRecBigrams(text) {
  const clean = String(text || '').toLowerCase().replace(/[^\p{L}\p{N}]+/gu, '');
  const out = [];
  for (let i = 0; i < clean.length - 1; i++) out.push(clean.slice(i, i + 2));
  return out;
}
function playerRecTitleSim(a, b) {
  const ga = playerRecBigrams(a), gb = playerRecBigrams(b);
  if (!ga.length || !gb.length) return 0;
  const set = new Set(gb);
  let hit = 0;
  for (const g of ga) if (set.has(g)) hit++;
  return hit / Math.max(1, Math.min(ga.length, gb.length));
}
function playerRecommendationList(current, pool) {
  const cur = current || {};
  const curId = String(cur.id || '');
  const curTitle = String(cur.title || cur.name || '').trim();
  const curCanon = typeof canonName === 'function' ? canonName(curTitle) : curTitle.toLowerCase();
  const curBase = playerRecSeasonBase(curTitle);
  const curTerms = playerRecTerms(cur);
  const curType = String(cur.typeName || '').trim().toLowerCase();
  const curCat = typeof hotCategoryOf === 'function' ? hotCategoryOf(cur) : '';
  const selected = [];
  const seen = new Set();
  (Array.isArray(pool) ? pool : []).forEach((t, idx) => {
    if (!t || !t.id) return;
    const id = String(t.id);
    if (id === curId || seen.has(id)) return;
    const title = String(t.title || t.name || '').trim();
    if (!title) return;
    const canon = typeof canonName === 'function' ? canonName(title) : title.toLowerCase();
    if (curTitle && canon && canon === curCanon) return;
    seen.add(id);
    const base = playerRecSeasonBase(title);
    const hasSeason = playerRecHasSeason(title);
    let score = 0;
    let tag = '';
    const sameSeries = !!(curBase && base && curBase.length >= 2 &&
      (base === curBase || base.indexOf(curBase) === 0 || curBase.indexOf(base) === 0));
    if (sameSeries) {
      score += 80 + (hasSeason ? 12 : 0);
      tag = hasSeason ? '同系列新季' : '同系列';
    }
    const terms = playerRecTerms(t);
    let overlap = 0;
    curTerms.forEach((x) => { if (terms.has(x)) overlap++; });
    if (overlap) {
      score += overlap * 9;
      if (!tag) tag = '同题材';
    }
    const candType = String(t.typeName || '').trim().toLowerCase();
    if (curType && candType && curType === candType) {
      score += 5;
      if (!tag) tag = '同类型';
    }
    if (curCat && typeof hotCategoryOf === 'function' && hotCategoryOf(t) === curCat) score += 7;
    const sim = curBase && base ? playerRecTitleSim(curBase, base) : 0;
    if (sim >= 0.34) {
      score += Math.round(sim * 20);
      if (!tag) tag = '剧情相似';
    }
    if (hasSeason) {
      score += 6;
      if (!tag || tag === '同题材' || tag === '同类型') tag = '多季热剧';
    }
    if ((t.episodeCount || 0) > 1) score += 2;
    if (t.typeName && /剧|动漫|综艺/.test(String(t.typeName))) score += 2;
    score += (1000 - idx) * 0.01;
    selected.push({ item: t, score, tag });
  });
  selected.sort((a, b) => b.score - a.score);
  let picked = selected.filter((x) => x.score >= 8).slice(0, 12);
  if (picked.length < 8) {
    for (const x of selected) {
      if (picked.length >= 8) break;
      if (!picked.some((p) => p.item.id === x.item.id)) picked.push(Object.assign({}, x, { tag: x.tag || '热播推荐' }));
    }
  }
  return picked.slice(0, 12).map(({ item, tag }) => ({ item, tag: tag || '热播推荐' }));
}
function playerRecCardHTML(rec) {
  const r = rec || {};
  const t = r.item || {};
  const p = t.progress && !t.progress.completed ? pct(t.progress) : 0;
  const bits = [];
  if (t.year) bits.push(String(t.year));
  if (t.typeName) bits.push(t.typeName);
  if (t.siteCount) bits.push(t.siteCount + ' 站');
  else if (t.sourceCount) bits.push(t.sourceCount + ' 源');
  const progEp = epContinueText(t.progress);
  const updEp = epUpdateText(t);
  const epLine = progEp ? `${progEp}${p ? ' · 已看 ' + p + '%' : ''}` : updEp;
  const epBadge = latestEpisodeBadge(t);
  return `<div class="card hot-card p-rec-card" data-p-rec-open="${esc(t.id || '')}">
    <div class="cover" style="${coverStyle(String(t.id || ''))}">
      ${coverImgHTML(t.poster)}
      ${r.tag ? `<span class="badge">${esc(r.tag)}</span>` : ''}
      ${epBadge ? `<span class="badge ep-badge">${esc(epBadge)}</span>` : ''}
      ${t.year ? `<span class="badge right">${esc(t.year)}</span>` : ''}
      <div class="cover-title">${esc(t.title || '')}</div>
      ${p ? `<div class="progress-line"><i style="width:${p}%"></i></div>` : ''}
    </div>
    <div class="card-body">
      <div class="card-name">${esc(t.title || '')}</div>
      ${epLine ? `<div class="card-ep">${esc(epLine)}</div>` : ''}
      <div class="card-sub">${esc(bits.join(' · '))}</div>
    </div>
  </div>`;
}
function playerSideRecCardHTML(rec) {
  const r = rec || {};
  const t = r.item || {};
  const bits = [];
  if (t.year) bits.push(String(t.year));
  if (t.typeName) bits.push(t.typeName);
  if (t.episodeCount) bits.push(t.episodeCount + ' 集');
  else if (t.siteCount) bits.push(t.siteCount + ' 站');
  return `<button type="button" class="p-side-rec" data-p-rec-open="${esc(t.id || '')}">
    <span class="p-side-rec-cover">${coverImgHTML(t.poster)}${r.tag ? `<i>${esc(r.tag)}</i>` : ''}</span>
    <span class="p-side-rec-info"><b>${esc(t.title || '')}</b><small>${esc(bits.join(' · ') || '推荐剧集')}</small></span>
  </button>`;
}
function playerRecPool() {
  const map = new Map();
  const add = (t) => { if (!t || !t.id || map.has(String(t.id))) return; map.set(String(t.id), t); };
  (S.hot || []).forEach(add);
  (S.catalog || []).forEach(add);
  if (Date.now() - (PLAYER_REC_CACHE.at || 0) < 120000) (PLAYER_REC_CACHE.items || []).forEach(add);
  return [...map.values()];
}
async function fetchPlayerRecPool() {
  if (PLAYER_REC_CACHE.promise) return PLAYER_REC_CACHE.promise;
  const p = api('/api/hot?deviceId=' + encodeURIComponent(S.deviceId) + '&limit=240', { timeoutMs: 12000 }).then((res) => {
    const items = Array.isArray(res && res.items) ? res.items : [];
    if (items.length) PLAYER_REC_CACHE.at = Date.now();
    if (items.length) PLAYER_REC_CACHE.items = items;
    PLAYER_REC_CACHE.promise = null;
    return playerRecPool();
  }).catch(() => {
    PLAYER_REC_CACHE.promise = null;
    return playerRecPool();
  });
  PLAYER_REC_CACHE.promise = p;
  return p;
}

function playerDetailHeroHTML(o) {
  const detail = (o.detail && o.detail.title) ? o.detail : null;
  const t = Object.assign({ id: o.titleId || '', title: o.titleName || '' }, (detail && detail.title) || {});
  const meta = detail && detail.meta;
  const srcs = Array.isArray(detail && detail.sources) ? detail.sources.filter((s) => s && s.enabled !== false) : [];
  const episodes = Array.isArray(o.episodes) ? o.episodes : [];
  const curIdx = typeof o.episodeIndex === 'number' && o.episodeIndex >= 0 && o.episodeIndex < episodes.length ? o.episodeIndex : -1;
  const curName = String(o.episodeName || (curIdx >= 0 && episodes[curIdx] && episodes[curIdx].name) || '').trim();
  const curEp = curName ? curName + (episodes.length > 1 && curIdx >= 0 ? ' · ' + (curIdx + 1) + '/' + episodes.length : '') : '';
  const tags = Array.isArray(t.tags) ? t.tags : [];
  const poster = detailPosterSrc(t, meta) || t.poster || '';
  const source = o.source || {};
  return `<section class="detail-hero player-detail-hero">
    <div class="detail-cover" style="${coverStyle(t.id)}">
      ${detailCoverImgHTML(poster)}
      <div class="cover-title">${esc(t.title)}</div>
    </div>
    <div class="detail-info">
      <h1>${esc(t.title)}</h1>
      <div class="meta">
        ${curEp ? `<span class="tag rec">正在播放 · ${esc(curEp)}</span>` : ''}
        ${episodes.length > 1 ? `<span class="tag ok">共 ${episodes.length} 集</span>` : ''}
        <span class="tag ${esc(source.kind || '')}">${esc(kindLabel(source.kind))}</span>
        ${source.quality ? `<span class="tag">${esc(source.quality)}</span>` : ''}
        ${srcs.length ? `<span class="tag">${srcs.length} 个候选源</span>` : ''}
        ${t.year ? `<span class="tag">${esc(t.year)}</span>` : ''}
        ${t.license ? `<span class="tag">${esc(t.license)}</span>` : ''}
        ${tags.slice(0, 5).map((x) => `<span class="tag">${esc(x)}</span>`).join('')}
      </div>
      ${t.description ? `<p class="desc">${esc(t.description)}</p>` : ''}
      <div class="actions">
        <button type="button" class="btn primary" id="p-detail-toggle">暂停播放</button>
        <button type="button" class="btn" id="p-detail-close">返回详情页</button>
      </div>
    </div>
  </section>`;
}

function playerDetailEpisodesHTML(episodes, index, page, asc) {
  const eps = Array.isArray(episodes) ? episodes : [];
  if (eps.length <= 1) return '';
  const pageCount = detailEpPageCount(eps.length);
  const safePage = Math.max(0, Math.min(pageCount - 1, Math.floor(Number(page) || 0)));
  const start = safePage * DETAIL_EP_PAGE_SIZE;
  const end = Math.min(eps.length, start + DETAIL_EP_PAGE_SIZE);
  const indices = [];
  for (let i = start; i < end; i++) indices.push(i);
  if (!asc) indices.reverse();
  const curIdx = (typeof index === 'number' && index >= 0 && index < eps.length) ? index : -1;
  const curLabel = curIdx >= 0 ? ((eps[curIdx] && eps[curIdx].name) || ('第 ' + (curIdx + 1) + ' 集')) : '';
  const latestIdx = eps.length - 1;
  const latestLabel = (eps[latestIdx] && eps[latestIdx].name) || ('第 ' + (latestIdx + 1) + ' 集');
  const items = indices.map((i) => {
    const e = eps[i] || {};
    const label = e.name || ('第 ' + (i + 1) + ' 集');
    const active = i === curIdx;
    return `<button type="button" class="detail-ep-item${active ? ' active' : ''}" data-p-detail-ep="${i}" aria-pressed="${active}" aria-label="播放第 ${i + 1} 集 ${esc(label)}" title="播放 ${esc(label)}"><span class="detail-ep-name">${esc(label)}</span></button>`;
  }).join('');
  let pager = '';
  if (pageCount > 1) {
    const nums = detailEpPageNumbers(safePage, pageCount).map((n) => {
      if (n === null) return '<span class="detail-ep-page-gap" aria-hidden="true">…</span>';
      const range = detailEpPageRange(n, eps.length);
      return `<button type="button" class="detail-ep-page-btn${n === safePage ? ' active' : ''}" data-p-detail-ep-page="${n}" aria-current="${n === safePage ? 'page' : 'false'}" aria-label="第 ${n + 1} 页，第 ${range} 集" title="第 ${n + 1} 页">${range}</button>`;
    }).join('');
    pager = `<div class="detail-ep-pager" role="navigation" aria-label="选集分页">
      <button type="button" class="detail-ep-page-btn" data-p-detail-ep-page="${safePage - 1}" ${safePage === 0 ? 'disabled' : ''}>上一页</button>
      ${nums}
      <button type="button" class="detail-ep-page-btn" data-p-detail-ep-page="${safePage + 1}" ${safePage >= pageCount - 1 ? 'disabled' : ''}>下一页</button>
      <span class="detail-ep-page-info">第 ${safePage + 1} / ${pageCount} 页 · 每页 ${DETAIL_EP_PAGE_SIZE} 集</span>
    </div>`;
  }
  const chips = [];
  if (curLabel) chips.push(`<span class="detail-ep-info-chip resume">正在播放：<b>${esc(curLabel)}</b></span>`);
  chips.push(`<span class="detail-ep-info-chip latest">最新一集：<b>${esc(latestLabel)}</b></span>`);
  return `<section class="detail-episodes player-detail-eps" data-p-detail-eps="${safePage}">
    <div class="section-head detail-ep-head">
      <h2>选集</h2>
      <span class="sub">共 ${eps.length} 集${curLabel ? ' · 当前 ' + esc(curLabel) : ''}${pageCount > 1 ? ` · 第 ${safePage + 1}/${pageCount} 页` : ''}</span>
      <div class="detail-ep-tools">
        <button type="button" class="btn small" data-p-detail-ep-order aria-label="切换选集排序">${asc ? '正序<span class="ico-arrow up" aria-hidden="true"></span>' : '倒序<span class="ico-arrow down" aria-hidden="true"></span>'}</button>
      </div>
    </div>
    <div class="detail-ep-info">${chips.join('')}</div>
    <div class="detail-ep-grid" role="group" aria-label="剧集列表">${items}</div>
    ${pager}
  </section>`;
}

function playerDetailQualityHTML(source, isHls) {
  const q = source && source.quality ? String(source.quality) : '';
  if (!isHls) {
    return `<div class="section-head player-detail-head"><h2>画质</h2><span class="sub">资源标注</span></div>
      <div class="p-detail-note">${q ? '当前资源标注画质：<b>' + esc(q) + '</b> · ' : ''}非 HLS 资源的实际画质由源站文件决定；可在「可用资源」中选择标注画质更高的资源。</div>`;
  }
  return `<div class="section-head player-detail-head"><h2>画质</h2><span class="sub">HLS 档位</span></div>
    <div class="p-detail-note">${q ? '当前资源标注画质：<b>' + esc(q) + '</b> · ' : ''}正在读取播放清单中的画质档位…</div>`;
}

function playerDetailSourcesHTML(o) {
  const detail = (o.detail && o.detail.title) ? o.detail : null;
  const rankBy = {};
  const cmp = o.compare;
  if (cmp && Array.isArray(cmp.ranking)) cmp.ranking.forEach((r) => { if (r && r.sourceId) rankBy[r.sourceId] = r; });
  const bestId = cmp && cmp.bestSourceId ? cmp.bestSourceId : '';
  const srcs = [];
  const seen = {};
  (Array.isArray(detail && detail.sources) ? detail.sources : []).forEach((s) => {
    if (!s || s.enabled === false || !s.id || seen[s.id]) return;
    seen[s.id] = 1;
    srcs.push(s);
  });
  if (o.source && o.source.id && !seen[o.source.id]) srcs.unshift(o.source);
  if (!srcs.length) return '<div class="empty">暂无可切换的资源</div>';
  const curId = o.sourceId || (o.source && o.source.id) || '';
  return srcs.map((s) => {
    const r = rankBy[s.id];
    const isBest = s.id === bestId;
    const isCur = s.id === curId;
    const epCount = Array.isArray(s.episodes) ? s.episodes.length : 0;
    return `<div class="src-card${isBest ? ' best' : ''}${isCur ? ' current' : ''}">
      <div class="src-main">
        <div class="src-title">${esc(s.label || s.id)}
          <span class="tag ${esc(s.kind || '')}">${esc(kindLabel(s.kind))}</span>
          ${s.quality ? `<span class="tag">${esc(s.quality)}</span>` : ''}
          ${epCount > 1 ? `<span class="tag ok">${epCount} 集</span>` : (epCount === 1 ? '<span class="tag ok">单集</span>' : '')}
          ${s.bitrateKbps ? `<span class="tag">≈ ${(Number(s.bitrateKbps) / 1000).toFixed(1)} Mbps</span>` : ''}
          ${isCur ? '<span class="tag rec">当前播放</span>' : (isBest ? '<span class="tag rec">推荐</span>' : '')}
        </div>
        <div class="src-notes">${probeLine(s)}</div>
        ${s.notes ? `<div class="src-notes">${esc(s.notes)}</div>` : ''}
      </div>
      <div class="src-actions">
        ${r ? `<span class="score-chip">${esc(String(r.score))}<small> 分</small></span>` : ''}
        ${s.pageUrl ? `<a class="btn small" href="${esc(s.pageUrl)}" target="_blank" rel="noopener noreferrer" title="打开源站页面">查看页面</a>` : ''}
        ${isCur ? '' : `<button type="button" class="btn small" data-p-detail-src="${esc(s.id)}">切换播放${epCount > 1 ? ' · ' + epCount + ' 集' : ''}</button>`}
      </div>
    </div>`;
  }).join('');
}

function playerDetailMainHTML(o) {
  o = o || {};
  const detail = (o.detail && o.detail.title) ? o.detail : null;
  const episodes = Array.isArray(o.episodes) ? o.episodes : [];
  const srcsCount = detail && Array.isArray(detail.sources) ? detail.sources.filter((s) => s && s.enabled !== false).length : 0;
  const hint = episodes.length > 1 ? '切换时保持当前集与播放进度' : '切换时保持播放进度';
  return [
    playerDetailHeroHTML(o),
    `<section class="player-detail-section player-detail-quality" id="p-detail-quality">${playerDetailQualityHTML(o.source, !!o.isHls)}</section>`,
    `<section class="player-detail-section player-detail-sources">
      <div class="section-head player-detail-head"><h2>可用资源</h2><span class="sub">${srcsCount ? '共 ' + srcsCount + ' 个候选源 · ' : ''}${hint}</span></div>
      <div class="src-list">${playerDetailSourcesHTML(o)}</div>
    </section>`,
    '<section class="player-detail-section player-detail-recs" id="p-detail-recs" hidden></section>',
  ].join('');
}

function playerDetailHTML(o) {
  o = o || {};
  const episodes = Array.isArray(o.episodes) ? o.episodes : [];
  const page = Math.max(0, Math.min(detailEpPageCount(episodes.length) - 1, Math.floor(Number(o.page) || 0)));
  const eps = playerDetailEpisodesHTML(episodes, o.episodeIndex, page, !!o.asc);
  return [
    playerDetailMainHTML(o),
    eps ? `<div id="p-detail-eps">${eps}</div>` : '',
  ].join('');
}

// ================= PLAYER =================
const P = {
  open: false,
  titleId: '',
  titleName: '',
  isLive: false,
  source: null,
  sourceId: '',
  episodes: [],
  episodeIndex: -1,
  episodeName: '',
  video: null,
  hls: null,
  engine: '',
  mediaError: '',
  generation: 0,
  qoe: null,
  tick: null,
  saveAcc: 0,
  stallSince: 0,
  lastTime: 0,
  lastProgressAt: 0,
  userPaused: false,
  pausedWhileBuffering: false,
  controlsHidden: false,
  triedIds: [],
  switching: false,
  switchCount: 0,
  _fsCleanup: null,
  _abort: null,
  sleepDeadline: 0,
  sleepMinutes: 0,
  _sleepTimer: null,
  episodeRequest: 0,
  // 智能跳过片头/片尾
  mark: { introSec: 0, outroSec: 0 },
  skipIntroDone: false,
  skipOutroDone: false,
  autoSeeking: false,
  outroAdvancing: false,
  lastPos: 0,
  seekFrom: 0,
  learnPrompt: null,
  promptedIntro: false,
  promptedOutro: false,
  _autoSeekTimer: null,
  _promptTimer: null,
  _skipCheckTimer: null,
};

function isIOSDevice() {
  return /iPad|iPhone|iPod/.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
}

// A valid tiny silent WAV used to unlock the shared <video> element
// synchronously inside a user gesture on iPadOS/iOS Safari.
const UNLOCK_AUDIO = (() => {
  try {
    const n = 1200;
    const buf = new Uint8Array(44 + n);
    const dv = new DataView(buf.buffer);
    const w = (o, s) => { for (let i = 0; i < s.length; i++) buf[o + i] = s.charCodeAt(i); };
    w(0, 'RIFF'); dv.setUint32(4, 36 + n, true); w(8, 'WAVE');
    w(12, 'fmt '); dv.setUint32(16, 16, true); dv.setUint16(20, 1, true);
    dv.setUint16(22, 1, true); dv.setUint32(24, 8000, true); dv.setUint32(28, 8000, true);
    dv.setUint16(32, 1, true); dv.setUint16(34, 8, true);
    w(36, 'data'); dv.setUint32(40, n, true); buf.fill(128, 44);
    let bin = '';
    for (let i = 0; i < buf.length; i++) bin += String.fromCharCode(buf[i]);
    return 'data:audio/wav;base64,' + btoa(bin);
  } catch (e) { return ''; }
})();

// The player reuses one <video> element across plays so that a gesture-unlocked
// element stays unlocked for programmatic play() after async search/compare.
let sharedVideoEl = null;
function getSharedVideo() {
  if (sharedVideoEl) return sharedVideoEl;
  const v = document.createElement('video');
  v.id = 'video';
  v.setAttribute('playsinline', '');
  v.setAttribute('webkit-playsinline', '');
  v.setAttribute('x-webkit-airplay', 'allow');
  v.controls = true;
  v.preload = 'metadata';
  sharedVideoEl = v;
  return v;
}

// Call synchronously from a click/tap handler. On iPadOS Safari this starts
// muted playback on the shared element within the gesture, so the later
// play() (after search + compare) is not blocked by autoplay policy.
function unlockVideoForPlayback() {
  if (!isIOSDevice() || P.open) return;
  const v = getSharedVideo();
  try {
    if (!v.parentNode) {
      v.style.cssText = 'position:fixed;left:-4px;top:-4px;width:4px;height:4px;opacity:0.01;pointer-events:none;';
      document.body.appendChild(v);
    }
    v.controls = false;
    v.muted = true;
    if (UNLOCK_AUDIO) {
      v.src = UNLOCK_AUDIO;
      const pr = v.play();
      if (pr && pr.catch) pr.catch(() => {});
    }
  } catch (e) {}
}

// ---------------- 播放页：选集（默认倒序）与智能跳过片头/片尾 ----------------
const SKIP_LEARN_KEY = 'qqtv_skip_learn';
let skipPlaybackCfg = null;
async function refreshSkipPlaybackCfg() {
  try {
    const r = await api('/api/playback/config');
    if (r && !r.error) skipPlaybackCfg = r;
  } catch (e) {}
}
function skipServerOn() { return !skipPlaybackCfg || skipPlaybackCfg.autoSkipIntro !== false; }

function fmtSkipSec(sec) {
  sec = Math.max(0, Math.round(Number(sec) || 0));
  if (sec < 60) return sec + ' 秒';
  const m = Math.floor(sec / 60), s = sec % 60;
  return s ? m + ' 分 ' + s + ' 秒' : m + ' 分钟';
}
function epOrderText() { return getPrefs().epOrder === 'asc' ? '正序<span class="ico-arrow up" aria-hidden="true"></span>' : '倒序<span class="ico-arrow down" aria-hidden="true"></span>'; }
function epGridHTML() {
  const eps = P.episodes || [];
  const cur = P.episodeIndex;
  const asc = getPrefs().epOrder === 'asc';
  const idxs = [];
  for (let i = 0; i < eps.length; i++) idxs.push(i);
  if (!asc) idxs.reverse();
  const last = eps.length - 1;
  return idxs.map((i) => {
    const e = eps[i] || {};
    const label = e.name || ('第 ' + (i + 1) + ' 集');
    let tag = '';
    if (i === cur) tag = '<i>播放中</i>';
    else if (i === last) tag = '<i class="ep-tag-new">最新</i>';
    return `<button class="ep-item ${i === cur ? 'active' : ''}" data-ep="${i}"><span class="ep-name">${esc(label)}</span>${tag}</button>`;
  }).join('');
}

function playerMark() {
  const m = P.mark || {};
  return {
    introSec: Math.max(0, Math.round(Number(m.introSec) || 0)),
    outroSec: Math.max(0, Math.round(Number(m.outroSec) || 0)),
  };
}
function skipSummaryText() {
  const p = getPrefs();
  const m = playerMark();
  const bits = [];
  if (m.introSec > 0) bits.push('片头 ' + fmtSkipSec(m.introSec));
  if (m.outroSec > 0) bits.push('片尾 ' + fmtSkipSec(m.outroSec));
  let s = bits.length
    ? '本剧已记忆：' + bits.join(' · ') + '。换源、切换剧集与下次观看都会自动沿用。'
    : '本剧尚未记忆片头/片尾：播放时在开头或片尾手动快进一次，即可智能识别并提示记住；也可直接在上方填写秒数后保存。';
  const off = [];
  if (p.skipIntro === false) off.push('片头');
  if (p.skipOutro === false) off.push('片尾');
  if (off.length) s += ' 当前已关闭自动跳过' + off.join('、') + '（记忆保留）。';
  if (!skipServerOn()) s += ' 服务端播放设置中已关闭「自动跳过片头/片尾」。';
  return s;
}
function skipPanelHTML() {
  const p = getPrefs();
  const m = playerMark();
  return `<div class="skip-head">
      <b>智能跳过</b><span>自动跳过片头与片尾 · 本剧生效，换源 / 下一集沿用</span>
      <button class="ep-close" id="skip-close">收起</button>
    </div>
    <div class="skip-toggles">
      <label class="skip-toggle"><input type="checkbox" id="skip-intro-on" ${p.skipIntro !== false ? 'checked' : ''}><span>自动跳过片头</span></label>
      <label class="skip-toggle"><input type="checkbox" id="skip-outro-on" ${p.skipOutro !== false ? 'checked' : ''}><span>自动跳过片尾</span></label>
    </div>
    <div class="skip-form">
      <label>片头长度<input type="number" id="skip-intro-sec" min="0" max="3600" step="1" inputmode="numeric" value="${m.introSec || ''}" placeholder="秒"></label>
      <label>片尾长度<input type="number" id="skip-outro-sec" min="0" max="3600" step="1" inputmode="numeric" value="${m.outroSec || ''}" placeholder="秒"></label>
      <button class="pill-btn" id="skip-save">保存</button>
      <button class="pill-btn" id="skip-clear">清除记忆</button>
    </div>
    <div class="skip-tip" id="skip-tip">${esc(skipSummaryText())}</div>`;
}
function updateSkipTip() {
  const tip = document.getElementById('skip-tip');
  if (tip) tip.textContent = skipSummaryText();
}
function bindSkipPanel() {
  const box = document.getElementById('skip-panel');
  if (!box) return;
  box.onclick = (e) => e.stopPropagation();
  const close = document.getElementById('skip-close');
  const introOn = document.getElementById('skip-intro-on');
  const outroOn = document.getElementById('skip-outro-on');
  const save = document.getElementById('skip-save');
  const clear = document.getElementById('skip-clear');
  if (close) close.onclick = (e) => { e.stopPropagation(); box.hidden = true; };
  if (introOn) introOn.onchange = () => {
    setPref('skipIntro', introOn.checked);
    toast(introOn.checked ? '已开启自动跳过片头' : '已关闭自动跳过片头', 1800);
    updateSkipTip();
    applySmartSkipNow();
  };
  if (outroOn) outroOn.onchange = () => {
    setPref('skipOutro', outroOn.checked);
    toast(outroOn.checked ? '已开启自动跳过片尾' : '已关闭自动跳过片尾', 1800);
    updateSkipTip();
    applySmartSkipNow();
  };
  if (save) save.onclick = () => {
    const iv = Number((document.getElementById('skip-intro-sec') || {}).value) || 0;
    const ov = Number((document.getElementById('skip-outro-sec') || {}).value) || 0;
    saveSkipMark({ introSec: iv, outroSec: ov }, true);
  };
  if (clear) clear.onclick = () => {
    saveSkipMark({ introSec: 0, outroSec: 0 }, '已清除本剧的片头/片尾跳过记忆', true);
  };
}
function refreshSkipPanel() {
  const box = document.getElementById('skip-panel');
  if (!box) return;
  const wasHidden = box.hidden;
  box.innerHTML = skipPanelHTML();
  bindSkipPanel();
  box.hidden = wasHidden;
}

async function saveSkipMark(patch, notify, clearMode) {
  const titleId = P.titleId;
  if (!titleId) return;
  const cur = playerMark();
  const clamp = (v, d) => {
    const n = Math.round(Number(v == null ? d : v) || 0);
    return Math.max(0, Math.min(3600, n));
  };
  const next = clearMode
    ? { introSec: 0, outroSec: 0 }
    : { introSec: clamp(patch.introSec, cur.introSec), outroSec: clamp(patch.outroSec, cur.outroSec) };
  P.mark = next;
  P.skipIntroDone = false;
  P.skipOutroDone = false;
  P.learnPrompt = null;
  clearTimeout(P._promptTimer);
  const promptEl = document.getElementById('skip-prompt');
  if (promptEl) promptEl.hidden = true;
  if (S.title && S.title.title && S.title.title.id === titleId) {
    S.title.mark = { deviceId: S.deviceId, titleId, introSec: next.introSec, outroSec: next.outroSec };
  }
  if (clearMode) {
    const all = loadSkipLearn();
    if (all[titleId]) { delete all[titleId]; storeSkipLearn(all); }
  }
  refreshSkipPanel();
  if (notify) {
    let msg = '';
    if (typeof notify === 'string') msg = notify;
    else {
      const bits = [];
      if (next.introSec > 0) bits.push('片头 ' + fmtSkipSec(next.introSec));
      if (next.outroSec > 0) bits.push('片尾 ' + fmtSkipSec(next.outroSec));
      msg = bits.length ? '已保存跳过设置：' + bits.join(' · ') + '（本剧各集与换源自动生效）' : '已清除本剧的片头/片尾跳过记忆';
    }
    toast(msg, 2600);
  }
  // 若已在播放页外（如关闭后异步返回）也保持界面一致
  applySmartSkipNow();
  try {
    await api('/api/marks', {
      method: 'POST',
      body: { deviceId: S.deviceId, titleId, introSec: next.introSec, outroSec: next.outroSec, clear: !!clearMode },
    });
  } catch (e) {}
}

function autoSeekTo(v, sec, msg) {
  P.autoSeeking = true;
  clearTimeout(P._autoSeekTimer);
  P._autoSeekTimer = setTimeout(() => { P.autoSeeking = false; }, 1500);
  try { v.currentTime = Math.max(0, Number(sec) || 0); } catch (e) { P.autoSeeking = false; }
  if (msg) toast(msg, 1800);
}

function applySmartSkipNow() {
  if (P.open && P.video) checkSmartSkip(P.video);
}

function checkSmartSkip(v) {
  if (!P.open || P.video !== v || v.seeking) return;
  if (!isFinite(v.duration) || v.duration <= 5) return;
  const prefs = getPrefs();
  const mark = playerMark();
  const serverOn = skipServerOn();
  const t = isFinite(v.currentTime) ? v.currentTime : 0;
  const dur = v.duration;
  if (!P.skipIntroDone && prefs.skipIntro !== false && serverOn && mark.introSec >= 5) {
    const intro = mark.introSec;
    if (intro < dur * 0.5 && t >= 0.2 && t < intro - 0.8) {
      P.skipIntroDone = true;
      autoSeekTo(v, intro, '已智能跳过片头 ' + fmtSkipSec(intro));
      return;
    }
  }
  if (!P.skipOutroDone && prefs.skipOutro !== false && serverOn && mark.outroSec >= 5) {
    const outro = mark.outroSec;
    if (outro < dur * 0.45 && t >= dur - outro - 0.15 && t < dur - 0.4) {
      P.skipOutroDone = true;
      handleOutroReached(v, dur);
    }
  }
}

function handleOutroReached(v, dur) {
  const eps = P.episodes || [];
  const hasNext = P.episodeIndex >= 0 && P.episodeIndex < eps.length - 1;
  const autoNext = getPrefs().autoNext !== false;
  if (hasNext && autoNext) {
    const nextIdx = P.episodeIndex + 1;
    const nextName = (eps[nextIdx] && eps[nextIdx].name) || ('第 ' + (nextIdx + 1) + ' 集');
    P.outroAdvancing = true;
    P.qoe.ended = true;
    try { v.pause(); } catch (e) {}
    saveProgress(v, true, false);
    toast('已智能跳过片尾，即将播放下一集：' + nextName, 2200);
    const titleId = P.titleId, generation = P.generation;
    setTimeout(() => {
      if (!P.open || P.generation !== generation || P.titleId !== titleId) return;
      playEpisodeAt(nextIdx);
    }, 700);
    return;
  }
  toast('已智能跳过片尾', 1800);
  autoSeekTo(v, Math.max(0, dur - 0.25), '');
}

function loadSkipLearn() {
  try { return JSON.parse(qqtvStorageGet(SKIP_LEARN_KEY) || '{}') || {}; } catch (e) { return {}; }
}
function storeSkipLearn(obj) {
  qqtvStorageSet(SKIP_LEARN_KEY, JSON.stringify(obj));
}
// Remember the user's manual skips per title; the second consistent skip of the
// same length across episodes promotes the candidate to an auto-skip mark.
function learnCandidate(kind, val) {
  const all = loadSkipLearn();
  const t = all[P.titleId] || {};
  const c = t[kind] || { val: 0, count: 0 };
  if (c.val && Math.abs(c.val - val) <= 5) {
    c.val = Math.round((c.val * c.count + val) / (c.count + 1));
    c.count += 1;
  } else {
    c.val = val;
    c.count = 1;
  }
  t[kind] = c;
  all[P.titleId] = t;
  storeSkipLearn(all);
  return c.count >= 2;
}
function showSkipPrompt(kind, sec) {
  P.learnPrompt = { kind, sec };
  const box = document.getElementById('skip-prompt');
  const txt = document.getElementById('skip-prompt-text');
  if (!box || !txt) return;
  txt.textContent = kind === 'intro'
    ? '刚跳过了开头？记住本剧片头 ' + fmtSkipSec(sec) + '，之后每集自动跳过'
    : '刚跳过了片尾？记住本剧片尾 ' + fmtSkipSec(sec) + '，之后自动跳过';
  box.hidden = false;
  clearTimeout(P._promptTimer);
  P._promptTimer = setTimeout(() => {
    if (box) box.hidden = true;
    P.learnPrompt = null;
  }, 12000);
}
// Detect deliberate manual forward seeks at the very start (intro) or in the
// final 15% (outro) and turn them into learned skip candidates.
function detectSkipLearn(v, from, to) {
  if (!P.open || P.video !== v || !P.titleId) return;
  if (!isFinite(v.duration) || v.duration < 120) return;
  if (!(to - from >= 6)) return;
  const dur = v.duration;
  const mark = playerMark();
  const introFromMax = Math.max(15, Math.min(30, dur * 0.02));
  if (from <= introFromMax && to >= 8 && to <= Math.min(300, dur * 0.25)) {
    const cand = Math.round(to);
    if (mark.introSec > 0 && Math.abs(mark.introSec - cand) <= 6) return;
    if (P.promptedIntro) return;
    P.promptedIntro = true;
    if (learnCandidate('intro', cand)) {
      saveSkipMark({ introSec: cand, outroSec: mark.outroSec }, '已智能识别片头 ' + fmtSkipSec(cand) + '，后续自动跳过');
    } else {
      showSkipPrompt('intro', cand);
    }
    return;
  }
  const outroStart = dur * 0.85;
  if (from <= outroStart && to >= outroStart && to <= dur - 1) {
    const cand = Math.round(dur - to);
    if (cand < 8 || cand > Math.min(360, Math.round(dur * 0.2))) return;
    if (mark.outroSec > 0 && Math.abs(mark.outroSec - cand) <= 6) return;
    if (P.promptedOutro) return;
    P.promptedOutro = true;
    if (learnCandidate('outro', cand)) {
      saveSkipMark({ introSec: mark.introSec, outroSec: cand }, '已智能识别片尾 ' + fmtSkipSec(cand) + '，后续自动跳过');
    } else {
      showSkipPrompt('outro', cand);
    }
  }
}

function destroyPlayerHls() {
  const hls = P.hls;
  P.hls = null;
  if (hls) { try { hls.destroy(); } catch (e) {} }
}

function clearPlayerSleepTimer() {
  clearTimeout(P._sleepTimer);
  P._sleepTimer = null;
  P.sleepDeadline = 0;
  P.sleepMinutes = 0;
}

// Always compare a wall-clock deadline, including after background suspension.
function armPlayerSleepTimer(isCurrent) {
  clearTimeout(P._sleepTimer);
  P._sleepTimer = null;
  if (!isCurrent() || !P.sleepDeadline) return;
  const remaining = P.sleepDeadline - Date.now();
  if (remaining <= 0) {
    closePlayer();
    toast('睡眠定时已到，已停止播放（不会关闭 NAS）', 2600);
    return;
  }
  P._sleepTimer = setTimeout(() => armPlayerSleepTimer(isCurrent), Math.min(remaining, 2147483647));
}

function seekPlayerBy(v, delta) {
  const time = Number(v.currentTime);
  if (!Number.isFinite(time)) return;
  const target = time + delta;
  try {
    if (Number.isFinite(v.duration) && v.duration > 0) {
      v.currentTime = Math.max(0, Math.min(v.duration, target));
      return;
    }
    const ranges = v.seekable;
    let nearest, distance = Infinity;
    for (let i = 0; ranges && i < ranges.length; i++) {
      const start = ranges.start(i), end = ranges.end(i);
      if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) continue;
      const candidate = Math.max(start, Math.min(end, target));
      if (Math.abs(candidate - target) < distance) {
        nearest = candidate;
        distance = Math.abs(candidate - target);
      }
    }
    if (nearest !== undefined) v.currentTime = nearest;
  } catch (e) {}
}

// ================= A-B 循环播放（借鉴 Velan 的 A-B loop）=================
// 状态挂在播放器实例 P 上：P.abLoop = { a: 秒, b: 秒, on: bool }。
function abLoopState() {
  if (!P.abLoop) P.abLoop = { a: 0, b: 0, on: false };
  return P.abLoop;
}
function setABPoint(v, which) {
  const st = abLoopState();
  const t = Number(v.currentTime);
  if (!Number.isFinite(t)) return;
  if (which === 'a') { st.a = t; }
  else { st.b = t; }
  if (typeof toast === 'function') {
    const fmt = (s) => fmtTime(s);
    if (which === 'a') toast('已设置 A 点：' + fmt(st.a) + (st.b > st.a ? '（B ' + fmt(st.b) + '）' : ''), 2000);
    else toast('已设置 B 点：' + fmt(st.b) + (st.a < st.b ? '（A ' + fmt(st.a) + '）' : ''), 2000);
  }
}
function toggleABLoop(v) {
  const st = abLoopState();
  if (st.b <= st.a || st.a < 0) {
    if (typeof toast === 'function') toast('请先设置 A、B 两点（暂停时按 A 设起点、B 设终点）', 2600);
    return;
  }
  st.on = !st.on;
  if (typeof toast === 'function') toast(st.on ? 'A-B 循环已开启' : 'A-B 循环已关闭', 1600);
}
// 在播放器 timeupdate 里检测 A-B 循环（见 checkABLoop 调用点）。
function checkABLoop(v) {
  const st = P && P.abLoop;
  if (!st || !st.on || !st.b || st.b <= st.a) return;
  const t = Number(v.currentTime);
  if (Number.isFinite(t) && t >= st.b) {
    try { v.currentTime = st.a; } catch (e) {}
  }
}

function playerGestureClamp(value, min, max) {
  const n = Number(value);
  if (!Number.isFinite(n)) return min;
  return Math.max(min, Math.min(max, n));
}
function playerGestureValue(side, startValue, startY, clientY, height) {
  const span = Math.max(120, (Number(height) || 600) * 0.45);
  const step = ((Number(startY) || 0) - (Number(clientY) || 0)) / span;
  if (side === 'volume') return playerGestureClamp(Number(startValue) + step, 0, 1);
  return playerGestureClamp(Number(startValue) + step * 1.5, 0.25, 2);
}
function playerGesturePercent(value) {
  return Math.round(playerGestureClamp(value, 0.25, 2) * 100) + '%';
}
function playerGestureFindTouch(list, id) {
  if (!list) return null;
  for (let i = 0; i < list.length; i++) {
    if (list[i] && list[i].identifier === id) return list[i];
  }
  return null;
}

function openPlayer(opts) {
  const sleepDeadline = opts.keepSleepTimer && P.open ? P.sleepDeadline : 0;
  const sleepMinutes = sleepDeadline ? P.sleepMinutes : 0;
  if (P.open) finalizePlayer();
  clearPlayerSleepTimer();
  P.sleepDeadline = sleepDeadline;
  P.sleepMinutes = sleepMinutes;
  destroyPlayerHls();
  const generation = ++P.generation;
  P.mediaError = '';
  refreshSkipPlaybackCfg();
  P.open = true;
  P.titleId = opts.titleId || '';
  P.titleName = opts.titleName || '';
  P.isLive = !!opts.live;
  P.source = opts.source;
  P.sourceId = opts.source.id;
  P.episodes = Array.isArray(opts.source && opts.source.episodes) ? opts.source.episodes : [];
  P.episodeIndex = (typeof opts.episodeIndex === 'number' && opts.episodeIndex >= 0 && opts.episodeIndex < P.episodes.length)
    ? opts.episodeIndex
    : (P.episodes.length === 1 ? 0 : -1);
  P.episodeName = opts.episodeName || (P.episodeIndex >= 0 && P.episodes[P.episodeIndex]
    ? (P.episodes[P.episodeIndex].name || '') : '');
  if (!P.isLive) rememberCurrentEpisodeSelection();
  P.switching = false;
  P.engine = '';
  if (!opts.keepSwitches) P.switchCount = 0;
  P.saveAcc = 0;
  P.triedIds = Array.isArray(opts.triedIds) && opts.triedIds.length
    ? opts.triedIds.slice()
    : (opts.source && opts.source.id ? [opts.source.id] : []);
  P.stallSince = 0;
  P.lastTime = 0;
  P.lastProgressAt = performance.now();
  P.userPaused = false;
  P.pausedWhileBuffering = false;
  P.controlsHidden = false;
  P._gestureLongPress = false;
  P._progressDragging = false;
  P.seekPending = false;
  P._lastGestureAt = undefined;
  P._lastSurfaceClick = null;
  P.qoe = { t0: performance.now(), firstFrameMs: null, stalls: 0, rebufferSec: 0, waitingSince: 0, ended: false, retried: false };
  P.skipIntroDone = false;
  P.skipOutroDone = false;
  P.autoSeeking = false;
  P.outroAdvancing = false;
  P.lastPos = 0;
  P.seekFrom = 0;
  P.learnPrompt = null;
  P.promptedIntro = false;
  P.promptedOutro = false;
  clearTimeout(P._autoSeekTimer);
  clearTimeout(P._promptTimer);
  P.mark = { introSec: 0, outroSec: 0 };
  // 智能跳过：先使用详情接口随附的 mark，缺省时再按标题从服务端拉取
  if (P.titleId) {
    const cachedMark = (S.title && S.title.title && S.title.title.id === P.titleId && S.title.mark) ? S.title.mark : null;
    if (cachedMark) {
      P.mark = { introSec: Number(cachedMark.introSec) || 0, outroSec: Number(cachedMark.outroSec) || 0 };
    } else if (S.deviceId) {
      const reqTitle = P.titleId;
      api('/api/marks?deviceId=' + encodeURIComponent(S.deviceId) + '&titleId=' + encodeURIComponent(reqTitle)).then((r) => {
        if (!P.open || P.generation !== generation || P.titleId !== reqTitle || !r || !r.mark) return;
        P.mark = { introSec: Number(r.mark.introSec) || 0, outroSec: Number(r.mark.outroSec) || 0 };
        if (S.title && S.title.title && S.title.title.id === reqTitle) {
          S.title.mark = { deviceId: S.deviceId, titleId: reqTitle, introSec: P.mark.introSec, outroSec: P.mark.outroSec };
        }
        refreshSkipPanel();
        applySmartSkipNow();
      }).catch(() => {});
    }
  }

  const epLabel = P.episodes.length > 1 && P.episodeIndex >= 0
    ? (P.episodeName || ('第 ' + (P.episodeIndex + 1) + ' 集')) + ' · ' + (P.episodeIndex + 1) + '/' + P.episodes.length
    : (P.episodeName || '');
  const epCurLabel = P.episodeName || (P.episodeIndex >= 0 ? ('第 ' + (P.episodeIndex + 1) + ' 集') : '');
  const hasDetail = !P.isLive && !!P.titleId;
  let detailData = (S.title && S.title.title && S.title.title.id === P.titleId) ? S.title : null;
  let detailPage = null;
  const detailPageNow = () => {
    const eps = P.episodes || [];
    const count = detailEpPageCount(eps.length);
    const base = detailPage == null ? Math.floor((P.episodeIndex >= 0 ? P.episodeIndex : 0) / DETAIL_EP_PAGE_SIZE) : detailPage;
    return Math.max(0, Math.min(count - 1, Math.floor(Number(base) || 0)));
  };
  const detailCtx = () => ({
    detail: detailData, titleId: P.titleId, titleName: P.titleName, source: P.source, sourceId: P.sourceId,
    episodes: P.episodes, episodeIndex: P.episodeIndex, episodeName: P.episodeName,
    page: detailPageNow(), asc: getPrefs().epOrder === 'asc',
    compare: (S.compare && S.compare.titleId === P.titleId) ? S.compare : null,
    isHls: !!(opts.source && opts.source.kind === 'hls'),
  });
  const stageHTML = `<div class="player-stage" id="p-stage">
    <div class="player-top">
      <button class="icon-btn" id="p-close" aria-label="关闭"><svg class="ico-chevron" viewBox="0 0 24 24" aria-hidden="true"><path d="M14.5 6.5 9.5 12l5 5.5"/></svg></button>
      <div class="player-title"><strong>${esc(P.titleName)}${epLabel ? ' · ' + esc(epLabel) : ''}</strong><span>${esc(P.source.label)}</span></div>
      <button type="button" class="pill-btn" id="p-play" aria-label="暂停播放">暂停</button>
      ${P.episodes.length > 1 ? `<button type="button" class="pill-btn" id="p-prev" aria-label="上一集" ${P.episodeIndex <= 0 ? 'disabled' : ''}>上一集</button><button type="button" class="pill-btn" id="p-next" aria-label="下一集" ${P.episodeIndex < 0 || P.episodeIndex >= P.episodes.length - 1 ? 'disabled' : ''}>下一集</button>` : ''}
      ${P.episodes.length > 1 ? `<button class="pill-btn" id="p-eps" aria-label="选集">选集 ${P.episodes.length}</button>` : ''}
      <button class="pill-btn" id="p-skip" aria-label="智能跳过">跳过</button>
      <button class="pill-btn" id="p-fs" aria-label="全屏">全屏</button>
      <button class="pill-btn" id="p-switch">换源</button>
      <select class="pill-btn" id="p-sleep" aria-label="睡眠定时" title="到时停止播放，不会关闭 NAS">
        <option value="0">定时：关闭</option>
        ${[15, 30, 60, 90].map((m) => `<option value="${m}">${m} 分钟后停止</option>`).join('')}
      </select>
      ${opts.source.kind === 'hls' ? '<select class="pill-btn" id="p-quality" aria-label="HLS 画质" disabled><option value="-1">画质：自动</option></select>' : ''}
      ${opts.source.kind === 'hls' ? '<select class="pill-btn" id="p-audio" aria-label="音轨" disabled hidden><option value="-1">音轨：默认</option></select>' : ''}
      <button class="pill-btn" id="p-info" aria-controls="p-info-panel" aria-expanded="false">信息</button>
      <button class="pill-btn" id="p-help" aria-controls="p-help-panel" aria-expanded="false">快捷键</button>
    </div>
    <div class="player-hud" id="p-hud">准备中…</div>
    <div class="player-gesture-hud" id="p-gesture-hud" hidden><b id="p-gesture-title"></b><span id="p-gesture-value"></span></div>
    <div class="player-tap" id="p-tap" hidden><button id="p-tap-btn">点击继续播放</button></div>
    <div class="skip-prompt" id="skip-prompt" hidden>
      <span id="skip-prompt-text"></span>
      <button class="pill-btn" id="skip-prompt-yes">记住</button>
      <button class="pill-btn" id="skip-prompt-no">不用</button>
    </div>
    <div class="player-bottom" id="p-bottom">
      <button type="button" class="player-bar-btn" id="p-b-play" aria-label="暂停播放">暂停</button>
      <span class="player-time" id="p-time">
        <span class="player-time-main" id="p-time-main">0:00 / 0:00</span>
        <small class="player-buffer-label" id="p-buffer-label" hidden></small>
      </span>
      <div class="player-progress" id="p-progress" role="slider" aria-label="播放进度" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0">
        <i class="player-progress-buffer" id="p-buffer-fill"></i>
        <i class="player-progress-played" id="p-buffer-played"></i>
        <span class="player-progress-knob" id="p-progress-knob"></span>
      </div>
      <button type="button" class="player-bar-btn" id="p-b-mute" aria-label="静音">静音</button>
      <input type="range" class="player-volume" id="p-volume" min="0" max="1" step="0.01" value="1" aria-label="音量" title="音量">
      ${P.episodes.length > 1 ? `<button type="button" class="player-bar-btn" id="p-b-next" aria-label="下一集" ${P.episodeIndex < 0 || P.episodeIndex >= P.episodes.length - 1 ? 'disabled' : ''}>下一集</button>` : ''}
      <button type="button" class="player-bar-btn" id="p-b-fs" aria-label="全屏">全屏</button>
    </div>
    </div>`;
  const overlaysHTML = `
    ${P.episodes.length > 1 ? `<div class="ep-panel" id="ep-panel" hidden>
      <div class="ep-head">
        <b>选集</b><span>共 ${P.episodes.length} 集 · 当前 ${esc(epCurLabel)}${getPrefs().autoNext !== false ? ' · 播完自动下一集' : ''}</span>
        <button class="ep-order" id="ep-order" title="切换剧集排序">${epOrderText()}</button>
        <button class="ep-close" id="ep-close">收起</button>
      </div>
      <div class="ep-grid" id="ep-grid">${epGridHTML()}</div>
      <div class="ep-foot">默认倒序（最新一集在最前），可点右上角切换正序；点击任意一集立即播放。</div>
    </div>` : ''}
    <div class="skip-panel" id="skip-panel" hidden></div>
    <div class="skip-panel" id="p-info-panel" hidden>
      <div class="skip-head"><b>播放信息</b><button class="ep-close" id="p-info-close">收起</button></div>
      <div class="fx-info-grid" id="p-info-body"></div>
      <div class="skip-tip">指标直接读取当前播放器与 HLS 引擎；浏览器未提供的字段显示为 —，不代表 0。</div>
    </div>
    <div class="skip-panel" id="p-help-panel" hidden>
      <div class="skip-head"><b>播放快捷键</b><button class="ep-close" id="p-help-close">收起</button></div>
      <div class="skip-tip">空格 / K 播放暂停（等待缓冲时也可暂停） · ← / → 快退快进 5 秒 · ↑ / ↓ 音量 · M 静音 · F 全屏 · Alt + ← / → 上一集 / 下一集 · 暂停时 , / . 逐帧退/进 · 暂停时 A / B 设循环点，L 开关 A-B 循环 · ⌘K / Ctrl+K 全局搜索 · Esc 关闭（全屏时先退出全屏）。全屏时控制栏 3 秒无操作自动隐藏，移动鼠标、触摸或点击画面即可重新显示；播放中点击画面暂停/继续，双击（连点两下）画面进入/退出全屏。手机 / 平板：左侧上下滑动调亮度，右侧上下滑动调音量，长按画面 2 倍速、松开恢复。输入框、按钮、弹窗与原生视频控件使用自己的按键。</div>
    </div>`;
  if (hasDetail) {
    const initPage = detailPageNow();
    const detailEpisodesHTML = playerDetailEpisodesHTML(P.episodes, P.episodeIndex, initPage, getPrefs().epOrder === 'asc');
    playerRoot.innerHTML = `<div class="player has-detail">
      <div class="player-detail" id="p-detail">
        <div class="player-detail-inner">
          <div class="player-layout${detailEpisodesHTML ? '' : ' no-side'}">
            ${stageHTML}
            ${detailEpisodesHTML ? `<div class="player-side-cell"><aside class="player-side" id="p-detail-side"><div id="p-detail-eps">${detailEpisodesHTML}</div><section class="player-side-recs" id="p-detail-side-recs" hidden></section></aside></div>` : ''}
            <div class="player-detail-main" id="p-detail-body">${playerDetailMainHTML(detailCtx())}</div>
          </div>
        </div>
      </div>
      ${overlaysHTML}
    </div>`;
  } else {
    playerRoot.innerHTML = `<div class="player no-detail">${stageHTML}${overlaysHTML}</div>`;
  }

  const playerEl = playerRoot.querySelector('.player');
  if (P._abort) { try { P._abort.abort(); } catch (e) {} P._abort = null; }
  P._abort = new AbortController();
  const sig = P._abort.signal;
  const v = getSharedVideo();
  try { v.pause(); } catch (e) {}
  const savedPrefs = getPrefs();
  const savedVolume = Number(savedPrefs.playerVolume);
  try {
    v.muted = savedPrefs.playerMuted === true;
    v.volume = Number.isFinite(savedVolume) ? playerGestureClamp(savedVolume, 0, 1) : 1;
  } catch (e) { v.muted = false; }
  v.controls = false;
  v.preload = 'auto';
  v.removeAttribute('style');
  const savedBrightness = Number(getPrefs().playerBrightness);
  let brightness = Number.isFinite(savedBrightness) ? playerGestureClamp(savedBrightness, 0.25, 2) : 1;
  const applyBrightness = () => {
    try {
      if (v.style) v.style.filter = Math.abs(brightness - 1) < 0.01 ? '' : 'brightness(' + brightness.toFixed(2) + ')';
    } catch (e) {}
  };
  applyBrightness();
  const stageEl = (playerRoot.querySelector && playerRoot.querySelector('.player-stage')) || playerEl;
  if (v.parentNode) v.parentNode.removeChild(v);
  if (stageEl) stageEl.insertBefore(v, stageEl.firstChild);
  P.video = v;
  const isCurrent = () => !sig.aborted && P.open && P.generation === generation && P.video === v;
  if (typeof ResizeObserver === 'function' && playerEl) {
    const header = playerEl.querySelector('.player-top');
    const layout = new ResizeObserver(() => {
      if (!isCurrent()) return;
      const tools = playerEl.querySelector('.fx-player-tools');
      const top = header.getBoundingClientRect().height;
      playerEl.style.setProperty('--player-toolbar-bottom', top + 'px');
      playerEl.style.setProperty('--player-tools-bottom', (top + (tools ? tools.getBoundingClientRect().height : 0) + 12) + 'px');
      if (tools) layout.observe(tools);
    });
    layout.observe(header);
    sig.addEventListener('abort', () => layout.disconnect(), { once: true });
  }

  // ---- 详情式播放页：双击退出全屏后展示影片信息、选集、资源与画质 ----
  const detailHost = document.getElementById('p-detail');
  let renderDetailQuality = () => {};
  let detailQualityApply = () => {};
  const applyDetailBackdrop = () => {
    const heroEl = playerEl && typeof playerEl.querySelector === 'function' ? playerEl.querySelector('.player-detail .detail-hero') : null;
    if (!heroEl || !heroEl.style || typeof heroEl.style.setProperty !== 'function') return;
    const d = detailData || {};
    const t = d.title || { id: P.titleId, title: P.titleName };
    const bg = posterSrc(detailBackdropSrc(d.meta)) || posterSrc(detailPosterSrc(t, d.meta)) || posterSrc(t.poster);
    if (bg) heroEl.style.setProperty('--poster', 'url("' + bg.replace(/["\\]/g, '\\$&') + '")');
  };
  applyDetailBackdrop();
  const paintDetailEpisodes = () => {
    if (!hasDetail) return;
    const page = detailPageNow();
    const host = document.getElementById('p-detail-eps');
    if (host) host.innerHTML = playerDetailEpisodesHTML(P.episodes, P.episodeIndex, page, getPrefs().epOrder === 'asc');
  };
  const switchDetailSource = async (source, button) => {
    if (!isCurrent() || !source || source.id === P.sourceId) return;
    if (button) button.disabled = true;
    const episode = P.episodeName ? { name: P.episodeName, strict: true } : (P.episodeIndex >= 0 ? { index: P.episodeIndex } : null);
    const session = await createSessionFor(source, episode);
    if (!isCurrent()) return;
    if (!session || session.error || !session.playUrl) {
      if (button) button.disabled = false;
      toast('无法切换：' + ((session && session.error) || '未找到同集资源'));
      return;
    }
    const position = v && Number.isFinite(v.currentTime) ? v.currentTime : 0;
    openPlayer({
      titleId: P.titleId, titleName: P.titleName, source, playUrl: session.playUrl, startSec: position,
      episodeIndex: session.episodeIndex, episodeName: session.episodeName, keepSleepTimer: true,
    });
    toast('已切换资源：' + source.label);
  };
  if (detailHost) {
    detailHost.addEventListener('click', (e) => {
      if (!isCurrent() || !e || !e.target || typeof e.target.closest !== 'function') return;
      const target = e.target;
      const stop = () => { if (e.preventDefault) e.preventDefault(); if (e.stopPropagation) e.stopPropagation(); };
      const epBtn = target.closest('[data-p-detail-ep]');
      if (epBtn) {
        stop();
        const idx = Number(epBtn.dataset.pDetailEp);
        detailPage = detailPageNow();
        if (Number.isFinite(idx) && idx !== P.episodeIndex) playEpisodeAt(idx);
        return;
      }
      const pageBtn = target.closest('[data-p-detail-ep-page]');
      if (pageBtn) {
        stop();
        if (pageBtn.disabled) return;
        detailPage = Math.max(0, Math.min(detailEpPageCount(P.episodes.length) - 1, Number(pageBtn.dataset.pDetailEpPage) || 0));
        paintDetailEpisodes();
        return;
      }
      if (target.closest('[data-p-detail-ep-order]')) {
        stop();
        setPref('epOrder', getPrefs().epOrder === 'asc' ? 'desc' : 'asc');
        paintDetailEpisodes();
        return;
      }
      const srcBtn = target.closest('[data-p-detail-src]');
      if (srcBtn) {
        stop();
        if (srcBtn.disabled) return;
        const all = Array.isArray(detailData && detailData.sources) ? detailData.sources : [];
        const found = all.find((s) => s && s.id === srcBtn.dataset.pDetailSrc);
        if (!found) { toast('未找到该资源', 2400); return; }
        switchDetailSource(found, srcBtn);
        return;
      }
      const qBtn = target.closest('[data-p-detail-quality]');
      if (qBtn) {
        stop();
        detailQualityApply(qBtn.dataset.pDetailQuality);
        return;
      }
      if (target.closest('#p-detail-close')) {
        stop();
        closePlayer();
        return;
      }
      if (target.closest('#p-detail-toggle')) {
        stop();
        if (playTogglePaused()) resumeByUser(); else pauseByUser();
        return;
      }
      const recCard = target.closest('[data-p-rec-open]');
      if (recCard) {
        stop();
        const recId = recCard.dataset.pRecOpen || '';
        if (recId) { closePlayer(); openTitleFromCard(recId); }
        return;
      }
    }, { signal: sig });
  }
  let recAttempt = 0;
  const renderPlayerRecs = (pool, loading) => {
    const sideBox = document.getElementById('p-detail-side-recs');
    const mainBox = document.getElementById('p-detail-recs');
    const box = sideBox || mainBox;
    if (!box) return;
    const sideMode = !!sideBox;
    const cur = (detailData && detailData.title) ? detailData.title : { id: P.titleId, title: P.titleName };
    const recs = Array.isArray(pool) && pool.length ? playerRecommendationList(cur, pool) : [];
    if (!recs.length) {
      if (loading) {
        box.hidden = false;
        box.innerHTML = sideMode
          ? '<div class="player-side-recs-head"><h3>推荐剧集</h3><span>正在加载…</span></div><div class="p-detail-note">正在匹配同系列与相似题材剧集…</div>'
          : '<div class="section-head player-detail-head"><h2>类似剧集推荐</h2><span class="sub">正在加载…</span></div><div class="p-detail-note">正在匹配同系列与相似题材剧集…</div>';
      } else {
        box.hidden = true;
        box.innerHTML = '';
      }
      return;
    }
    box.hidden = false;
    if (sideMode) {
      const sideRecs = recs.slice(0, 10);
      box.innerHTML = `<div class="player-side-recs-head"><h3>推荐剧集</h3><span>同系列 / 多季优先</span></div>
        <div class="player-side-rec-list">${sideRecs.map(playerSideRecCardHTML).join('')}</div>`;
      if (mainBox) { mainBox.hidden = true; mainBox.innerHTML = ''; }
    } else {
      box.innerHTML = `<div class="section-head player-detail-head"><h2>类似剧集推荐</h2><span class="sub">同系列 / 多季优先 · 同题材热播 ${recs.length} 部</span></div>
        <div class="row-scroll player-rec-row">${recs.map(playerRecCardHTML).join('')}</div>`;
    }
  };
  const refreshPlayerRecommendations = async (attempt) => {
    if (!hasDetail || !isCurrent()) return;
    recAttempt = Number(attempt) || 0;
    const pool = playerRecPool();
    renderPlayerRecs(pool, !pool.length);
    if (pool.length >= 8) return;
    const items = await fetchPlayerRecPool();
    if (!isCurrent()) return;
    renderPlayerRecs(items, false);
    if (!items.length && recAttempt < 2) {
      setTimeout(() => { if (isCurrent()) refreshPlayerRecommendations(recAttempt + 1); }, 2500);
    } else if (!items.length) {
      renderPlayerRecs([], false);
    }
  };
  if (hasDetail) refreshPlayerRecommendations(0);
  if (hasDetail && !detailData) {
    const reqTitle = P.titleId;
    api('/api/titles/' + encodeURIComponent(reqTitle) + '?deviceId=' + encodeURIComponent(S.deviceId)).then((res) => {
      if (!isCurrent() || P.titleId !== reqTitle || !res || res.error || !res.title) return;
      detailData = res;
      const body = document.getElementById('p-detail-body');
      if (body) body.innerHTML = playerDetailMainHTML(detailCtx());
      paintDetailEpisodes();
      applyDetailBackdrop();
      renderDetailQuality();
      refreshPlayerRecommendations(0);
    }).catch(() => {});
  }
  const isHls = opts.source.kind === 'hls';
  let liveStartup = false, liveProgressAt = performance.now(), liveTime = Number(v.currentTime) || 0;
  let playingNotified = false;
  const sleepSelect = document.getElementById('p-sleep');
  if (sleepSelect) {
    sleepSelect.value = String(P.sleepMinutes);
    sleepSelect.onchange = () => {
      if (!isCurrent()) return;
      const minutes = Number(sleepSelect.value);
      clearPlayerSleepTimer();
      if ([15, 30, 60, 90].includes(minutes)) {
        P.sleepMinutes = minutes;
        P.sleepDeadline = Date.now() + minutes * 60000;
      }
      sleepSelect.value = String(P.sleepMinutes);
      armPlayerSleepTimer(isCurrent);
    };
  }
  document.addEventListener('visibilitychange', () => {
    if (isCurrent()) armPlayerSleepTimer(isCurrent);
  }, { signal: sig });

  const tap = document.getElementById('p-tap');
  const tapBtn = document.getElementById('p-tap-btn');
  const playToggle = document.getElementById('p-play');
  const barPlay = document.getElementById('p-b-play');
  const barMute = document.getElementById('p-b-mute');
  const progressEl = document.getElementById('p-progress');
  let playAttempt = 0;
  const gestureHud = document.getElementById('p-gesture-hud');
  const gestureTitle = document.getElementById('p-gesture-title');
  const gestureValue = document.getElementById('p-gesture-value');
  let gesture = null;
  let gestureHudTimer = null;
  let gestureSavedRate = 1;
  const showGestureHud = (title, value) => {
    if (!isCurrent() || !gestureHud) return;
    if (gestureTitle) gestureTitle.textContent = title || '';
    if (gestureValue) gestureValue.textContent = value || '';
    gestureHud.hidden = false;
    if (gestureHudTimer) clearTimeout(gestureHudTimer);
    gestureHudTimer = setTimeout(() => { if (isCurrent() && gestureHud) gestureHud.hidden = true; }, 850);
  };
  const clearGestureTimer = () => {
    if (gesture && gesture.timer) { clearTimeout(gesture.timer); gesture.timer = null; }
  };
  const restoreGestureRate = () => {
    if (!P._gestureLongPress) return;
    P._gestureLongPress = false;
    try { v.playbackRate = gestureSavedRate; } catch (e) {}
  };
  const finishGesture = () => {
    if (!gesture) return;
    clearGestureTimer();
    const wasActive = gesture.active;
    const wasMoved = gesture.moved;
    const wasLong = !!P._gestureLongPress;
    const side = gesture.side;
    restoreGestureRate();
    gesture = null;
    if (gestureHud) gestureHud.hidden = true;
    if (wasActive || wasMoved || wasLong) {
      P._lastGestureAt = (typeof performance !== 'undefined' && performance.now) ? performance.now() : Date.now();
    }
    if (wasActive && side === 'brightness') {
      try { setPref('playerBrightness', Math.round(brightness * 100) / 100); } catch (e) {}
    }
    if (wasActive && side === 'volume') {
      try {
        setPref('playerVolume', Math.round((Number(v.volume) || 0) * 100) / 100);
        setPref('playerMuted', !!v.muted);
      } catch (e) {}
    }
  };
  const onGestureStart = (e) => {
    if (!isCurrent() || !e || !e.touches) return;
    if (e.touches.length !== 1) { finishGesture(); return; }
    const touch = e.touches[0];
    const target = e.target;
    if (target && target.closest && target.closest('button, select, input, textarea, a, .player-top, .player-bottom, .fx-player-tools, .skip-panel, .ep-panel, .skip-prompt, .player-tap, .fx-player-panel, .player-detail-main, .player-side')) return;
    const gestureSurface = (stageEl && typeof stageEl.getBoundingClientRect === 'function') ? stageEl : playerEl;
    const rect = gestureSurface && typeof gestureSurface.getBoundingClientRect === 'function'
      ? gestureSurface.getBoundingClientRect()
      : { left: 0, top: 0, width: (typeof window !== 'undefined' && window.innerWidth) || 360, height: (typeof window !== 'undefined' && window.innerHeight) || 640 };
    const x = Number(touch.clientX) - rect.left;
    const y = Number(touch.clientY) - rect.top;
    if (!Number.isFinite(x) || !Number.isFinite(y)) return;
    if (y < 64 || y > rect.height - 88) return;
    finishGesture();
    const side = x < rect.width / 2 ? 'brightness' : 'volume';
    const startVal = side === 'brightness' ? brightness : (Number.isFinite(Number(v.volume)) ? Number(v.volume) : 1);
    gesture = { id: touch.identifier, side, startX: x, startY: y, startVal, active: false, moved: false, timer: null };
    P._gestureLongPress = false;
    gesture.timer = setTimeout(() => {
      if (!isCurrent() || !gesture || gesture.moved) return;
      gesture.timer = null;
      gestureSavedRate = Number.isFinite(Number(v.playbackRate)) ? Number(v.playbackRate) : 1;
      P._gestureLongPress = true;
      try { v.playbackRate = 2; } catch (e) {}
      showGestureHud('倍速播放', '2.0x · 松开恢复');
    }, 420);
  };
  const onGestureMove = (e) => {
    if (!gesture || !e || !e.touches) return;
    const touch = playerGestureFindTouch(e.touches, gesture.id);
    if (!touch) return;
    const gestureSurface = (stageEl && typeof stageEl.getBoundingClientRect === 'function') ? stageEl : playerEl;
    const rect = gestureSurface && typeof gestureSurface.getBoundingClientRect === 'function'
      ? gestureSurface.getBoundingClientRect()
      : { left: 0, top: 0, width: 360, height: 640 };
    const x = Number(touch.clientX) - rect.left;
    const y = Number(touch.clientY) - rect.top;
    const dx = Math.abs(x - gesture.startX), dy = Math.abs(y - gesture.startY);
    if (!P._gestureLongPress && (dx > 12 || dy > 12)) {
      gesture.moved = true;
      clearGestureTimer();
    }
    if (P._gestureLongPress) {
      if (e.cancelable && e.preventDefault) e.preventDefault();
      return;
    }
    if (!gesture.active) {
      if (dx > 14 && dx > dy) { finishGesture(); return; }
      if (dy <= 12) return;
      gesture.active = true;
    }
    if (e.cancelable && e.preventDefault) e.preventDefault();
    const value = playerGestureValue(gesture.side, gesture.startVal, gesture.startY, y, rect.height);
    if (gesture.side === 'brightness') {
      brightness = value;
      applyBrightness();
      showGestureHud('亮度', playerGesturePercent(brightness));
    } else {
      const vol = playerGestureClamp(value, 0, 1);
      try { v.volume = vol; if (v.muted && vol > 0) v.muted = false; } catch (err) {}
      showGestureHud('音量', Math.round(vol * 100) + '%');
    }
  };
  const onGestureEnd = (e) => {
    if (!gesture) return;
    if (e && e.changedTouches && e.changedTouches.length && !playerGestureFindTouch(e.changedTouches, gesture.id)) return;
    finishGesture();
  };
  let surfaceClickTimer = null;
  if (playerEl && typeof playerEl.addEventListener === 'function') {
    playerEl.addEventListener('touchstart', onGestureStart, { signal: sig, passive: true });
    playerEl.addEventListener('touchmove', onGestureMove, { signal: sig, passive: false });
    playerEl.addEventListener('touchend', onGestureEnd, { signal: sig, passive: true });
    playerEl.addEventListener('touchcancel', onGestureEnd, { signal: sig, passive: true });
    playerEl.addEventListener('click', (e) => {
      if (!isCurrent() || P.mediaError || !e) return;
      const nowPerf = (typeof performance !== 'undefined' && performance.now) ? performance.now() : Date.now();
      if (typeof P._lastGestureAt === 'number' && nowPerf - P._lastGestureAt < 500) return;
      const target = e.target;
      if (target && typeof target.closest === 'function' &&
        target.closest('button, select, input, textarea, a, label, .player-top, .player-bottom, .fx-player-tools, .fx-player-panel, .skip-panel, .ep-panel, .skip-prompt, .player-tap, .player-gesture-hud, .player-detail-main, .player-side')) return;
      if (e.preventDefault) e.preventDefault();
      if (e.stopPropagation) e.stopPropagation();
      const x = Number(e.clientX), y = Number(e.clientY);
      const last = P._lastSurfaceClick;
      const sameSpot = !last || !Number.isFinite(x) || !Number.isFinite(y) || !Number.isFinite(last.x) || !Number.isFinite(last.y) ||
        (Math.abs(x - last.x) < 80 && Math.abs(y - last.y) < 80);
      const isDouble = (Number(e.detail) >= 2) || (last && nowPerf - last.at < 260 && sameSpot);
      if (isDouble) {
        P._lastSurfaceClick = null;
        if (surfaceClickTimer) { clearTimeout(surfaceClickTimer); surfaceClickTimer = null; }
        toggleFs();
        return;
      }
      if (fsActiveNow() && P.controlsHidden) {
        P._lastSurfaceClick = { at: nowPerf, x: Number.isFinite(x) ? x : undefined, y: Number.isFinite(y) ? y : undefined };
        if (surfaceClickTimer) { clearTimeout(surfaceClickTimer); surfaceClickTimer = null; }
        revealControls();
        scheduleControlsHide();
        return;
      }
      P._lastSurfaceClick = { at: nowPerf, x: Number.isFinite(x) ? x : undefined, y: Number.isFinite(y) ? y : undefined };
      if (surfaceClickTimer) clearTimeout(surfaceClickTimer);
      surfaceClickTimer = setTimeout(() => {
        surfaceClickTimer = null;
        P._lastSurfaceClick = null;
        if (!isCurrent() || P.mediaError) return;
        if (playTogglePaused()) resumeByUser();
        else pauseByUser();
      }, 260);
    }, { signal: sig });
  }
  sig.addEventListener('abort', () => {
    if (surfaceClickTimer) { clearTimeout(surfaceClickTimer); surfaceClickTimer = null; }
    P._lastSurfaceClick = null;
    clearGestureTimer();
    if (gestureHudTimer) { clearTimeout(gestureHudTimer); gestureHudTimer = null; }
    restoreGestureRate();
    gesture = null;
  }, { once: true });
  const bufferingNow = () => !!(v.readyState < 3 || (P.qoe && P.qoe.waitingSince));
  const pausedForToggle = () => !!(P.userPaused || v.paused || v.ended);
  const playTogglePaused = () => !!(P.userPaused || ((v.paused || v.ended) && !bufferingNow()));
  const showTap = () => {
    if (!isCurrent() || P.mediaError || P.userPaused) return;
    if (!v.paused && !v.ended) return;
    liveStartup = false; // Autoplay rejection needs a gesture, not live failover.
    if (tap) tap.hidden = false;
  };
  const hideTap = () => { if (isCurrent() && tap) tap.hidden = true; };
  const syncPlayerPauseUI = () => {
    if (!isCurrent()) return;
    const isPaused = playTogglePaused();
    if (playToggle) {
      playToggle.textContent = isPaused ? '继续' : '暂停';
      playToggle.setAttribute('aria-label', isPaused ? '继续播放' : '暂停播放');
    }
    if (barPlay) {
      barPlay.textContent = isPaused ? '播放' : '暂停';
      barPlay.setAttribute('aria-label', isPaused ? '继续播放' : '暂停播放');
    }
    const detailToggle = document.getElementById('p-detail-toggle');
    if (detailToggle) {
      detailToggle.textContent = isPaused ? '继续播放' : '暂停播放';
      detailToggle.setAttribute('aria-label', isPaused ? '继续播放' : '暂停播放');
    }
  };
  const pauseByUser = () => {
    if (!isCurrent() || P.mediaError) return;
    P.pausedWhileBuffering = bufferingNow() || (P.qoe && P.qoe.waitingSince > 0);
    P.userPaused = true;
    playAttempt++;
    try { v.pause(); } catch (e) {}
    hideTap();
    revealControls();
    syncPlayerPauseUI();
    updateHUD();
  };
  const tryPlay = (force) => {
    if (!isCurrent() || P.mediaError) return;
    if (P.userPaused && !force) return;
    if (force) {
      P.userPaused = false;
      P.pausedWhileBuffering = false;
    }
    const attempt = ++playAttempt;
    try {
      const pr = v.play();
      if (pr && pr.then) {
        pr.then(() => {
          if (!isCurrent() || attempt !== playAttempt) return;
          hideTap();
          syncPlayerPauseUI();
        }).catch(() => {
          if (!isCurrent() || attempt !== playAttempt || P.userPaused) return;
          showTap();
        });
      }
    } catch (e) {
      if (!P.userPaused) showTap();
    }
  };
  const resumeByUser = () => {
    if (!isCurrent() || P.mediaError) return;
    P.userPaused = false;
    P.pausedWhileBuffering = false;
    syncPlayerPauseUI();
    tryPlay(true);
  };
  const failHls = (message, recoverSource = false) => {
    if (!isCurrent() || P.mediaError) return;
    P.mediaError = message;
    hideTap();
    revealControls();
    const quality = document.getElementById('p-quality');
    if (quality) quality.disabled = true;
    destroyPlayerHls();
    try { v.pause(); } catch (e) {}
    updateHUD();
    let handled = false;
    if (typeof opts.onError === 'function' && isCurrent()) {
      try { handled = opts.onError(message) === true; } catch (e) { console.warn('player onError', e); }
    }
    // The callback may synchronously install a new generation.
    if (!handled && isCurrent()) {
      if (recoverSource && !opts.live && P.titleId) autoSwitch('播放出错');
      else toast(message, 3600);
    }
  };
  if (tapBtn) tapBtn.onclick = (e) => { e.stopPropagation(); hideTap(); resumeByUser(); };
  if (tap) tap.onclick = (e) => { e.stopPropagation(); hideTap(); resumeByUser(); };
  const clickPlayToggle = (e) => {
    if (e && e.stopPropagation) e.stopPropagation();
    if (!isCurrent() || P.mediaError) return;
    if (playTogglePaused()) resumeByUser();
    else pauseByUser();
  };
  if (playToggle) playToggle.onclick = clickPlayToggle;
  if (barPlay) barPlay.onclick = clickPlayToggle;
  if (barMute) {
    const syncMuteUI = () => {
      if (!isCurrent()) return;
      barMute.textContent = v.muted ? '已静音' : '静音';
      barMute.setAttribute('aria-label', v.muted ? '取消静音' : '静音');
    };
    barMute.onclick = (e) => {
      if (e && e.stopPropagation) e.stopPropagation();
      if (!isCurrent()) return;
      try { v.muted = !v.muted; } catch (err) {}
      setPref('playerMuted', !!v.muted);
      syncMuteUI();
      updateHUD();
    };
    syncMuteUI();
    v.addEventListener('volumechange', syncMuteUI, { signal: sig });
  }
  const volSlider = document.getElementById('p-volume');
  if (volSlider) {
    const syncVol = () => {
      const cur = v.muted ? 0 : Math.max(0, Math.min(1, Number(v.volume) || 0));
      volSlider.value = String(cur);
    };
    const applyVol = () => {
      if (!isCurrent()) return;
      const val = Math.max(0, Math.min(1, Number(volSlider.value) || 0));
      try {
        v.volume = val;
        if (val > 0 && v.muted) v.muted = false;
        else if (val === 0) v.muted = true;
      } catch (err) {}
      setPref('playerVolume', Math.round(val * 100) / 100);
      setPref('playerMuted', !!v.muted);
      updateHUD();
    };
    volSlider.oninput = applyVol;
    volSlider.onchange = applyVol;
    v.addEventListener('volumechange', syncVol, { signal: sig });
    syncVol();
  }
  const prevBtn = document.getElementById('p-prev');
  const nextBtn = document.getElementById('p-next');
  const barNext = document.getElementById('p-b-next');
  const jumpEpisode = (delta) => {
    if (!isCurrent()) return;
    const idx = P.episodeIndex + delta;
    if (P.episodeIndex < 0 || idx < 0 || idx >= P.episodes.length) {
      toast(delta > 0 ? '已经是最后一集' : '已经是第一集', 1800);
      return;
    }
    if (typeof noteControlsActivity === 'function') noteControlsActivity();
    playEpisodeAt(idx);
  };
  if (prevBtn) prevBtn.onclick = (e) => { if (e && e.stopPropagation) e.stopPropagation(); jumpEpisode(-1); };
  if (nextBtn) nextBtn.onclick = (e) => { if (e && e.stopPropagation) e.stopPropagation(); jumpEpisode(1); };
  if (barNext) barNext.onclick = (e) => { if (e && e.stopPropagation) e.stopPropagation(); jumpEpisode(1); };
  if (progressEl) {
    let dragging = false;
    const ratioAt = (e) => {
      const rect = progressEl.getBoundingClientRect ? progressEl.getBoundingClientRect() : null;
      if (!rect || !rect.width) return null;
      return Math.max(0, Math.min(1, ((Number(e.clientX) || 0) - rect.left) / rect.width));
    };
    const previewAt = (ratio) => {
      if (ratio == null) return;
      const dur = Number(v.duration);
      if (!Number.isFinite(dur) || dur <= 0) return;
      const pctText = (Math.round(ratio * 1000) / 10) + '%';
      const played = document.getElementById('p-buffer-played');
      const knob = document.getElementById('p-progress-knob');
      const label = document.getElementById('p-buffer-label');
      const timeEl = document.getElementById('p-time-main') || document.getElementById('p-time');
      if (played) played.style.width = pctText;
      if (knob) { knob.style.display = 'block'; knob.style.left = pctText; }
      if (timeEl) timeEl.textContent = fmtTime(ratio * dur) + ' / ' + fmtTime(dur);
      if (label) { label.hidden = false; label.textContent = '跳转到 ' + fmtTime(ratio * dur); }
      progressEl.setAttribute('aria-valuenow', String(Math.round(ratio * 100)));
    };
    const commitAt = (ratio) => {
      if (ratio == null) return;
      const dur = Number(v.duration);
      if (!Number.isFinite(dur) || dur <= 0) return;
      P._progressDragging = false;
      P.seekPending = true;
      try { v.currentTime = Math.max(0, Math.min(dur - 0.05, ratio * dur)); } catch (err) { P.seekPending = false; }
      updateHUD();
    };
    progressEl.addEventListener('pointerdown', (e) => {
      if (P.isLive || (e.button != null && e.button !== 0)) return;
      dragging = true;
      P._progressDragging = true;
      if (progressEl.setPointerCapture && e.pointerId != null) { try { progressEl.setPointerCapture(e.pointerId); } catch (err) {} }
      previewAt(ratioAt(e));
      if (e.preventDefault) e.preventDefault();
      if (e.stopPropagation) e.stopPropagation();
    }, { signal: sig });
    progressEl.addEventListener('pointermove', (e) => {
      if (!dragging) return;
      previewAt(ratioAt(e));
      if (e.preventDefault) e.preventDefault();
    }, { signal: sig });
    progressEl.addEventListener('pointerup', (e) => {
      if (!dragging) return;
      dragging = false;
      commitAt(ratioAt(e));
    }, { signal: sig });
    progressEl.addEventListener('pointercancel', () => {
      if (!dragging) return;
      dragging = false;
      P._progressDragging = false;
      updatePlayerBufferBar(v);
    }, { signal: sig });
  }
  syncPlayerPauseUI();
  document.getElementById('p-close').onclick = () => closePlayer();
  document.getElementById('p-switch').onclick = openSourcePanel;
  const epsBtn = document.getElementById('p-eps');
  const epPanel = document.getElementById('ep-panel');
  const epClose = document.getElementById('ep-close');
  const epOrder = document.getElementById('ep-order');
  const epGrid = document.getElementById('ep-grid');
  const skipBtn = document.getElementById('p-skip');
  const skipPanel = document.getElementById('skip-panel');
  const skipPrompt = document.getElementById('skip-prompt');
  const skipPromptYes = document.getElementById('skip-prompt-yes');
  const skipPromptNo = document.getElementById('skip-prompt-no');
  const scrollActiveEp = () => {
    if (!epGrid) return;
    const act = epGrid.querySelector('.ep-item.active');
    if (act && act.scrollIntoView) { try { act.scrollIntoView({ block: 'center' }); } catch (e) {} }
  };
  if (epsBtn && epPanel) epsBtn.onclick = (e) => {
    e.stopPropagation();
    if (epPanel.hidden && skipPanel) skipPanel.hidden = true;
    hideHelp();
    epPanel.hidden = !epPanel.hidden;
    if (!epPanel.hidden) {
      if (epGrid) epGrid.innerHTML = epGridHTML();
      scrollActiveEp();
    }
  };
  if (epClose && epPanel) epClose.onclick = () => { epPanel.hidden = true; };
  if (epOrder && epGrid) epOrder.onclick = (e) => {
    e.stopPropagation();
    const next = getPrefs().epOrder === 'asc' ? 'desc' : 'asc';
    setPref('epOrder', next);
    epOrder.innerHTML = epOrderText();
    epGrid.innerHTML = epGridHTML();
    scrollActiveEp();
  };
  if (epGrid && epPanel) {
    epGrid.onclick = (e) => {
      const b = e.target.closest('[data-ep]');
      if (!b) return;
      e.stopPropagation();
      const idx = Number(b.dataset.ep);
      epPanel.hidden = true;
      if (Number.isFinite(idx) && idx !== P.episodeIndex) playEpisodeAt(idx);
    };
  }
  if (skipBtn && skipPanel) {
    skipBtn.onclick = (e) => {
      e.stopPropagation();
      if (epPanel) epPanel.hidden = true;
      hideHelp();
      const willShow = skipPanel.hidden;
      skipPanel.hidden = !willShow;
      if (willShow) {
        skipPanel.innerHTML = skipPanelHTML();
        bindSkipPanel();
      }
    };
  }
  if (skipPrompt) skipPrompt.onclick = (e) => e.stopPropagation();
  if (skipPromptYes) skipPromptYes.onclick = (e) => {
    e.stopPropagation();
    const lp = P.learnPrompt;
    if (skipPrompt) skipPrompt.hidden = true;
    P.learnPrompt = null;
    clearTimeout(P._promptTimer);
    if (!lp) return;
    const mark = playerMark();
    if (lp.kind === 'intro') saveSkipMark({ introSec: lp.sec, outroSec: mark.outroSec }, '已记住片头 ' + fmtSkipSec(lp.sec) + '，后续每集自动跳过');
    else saveSkipMark({ introSec: mark.introSec, outroSec: lp.sec }, '已记住片尾 ' + fmtSkipSec(lp.sec) + '，之后自动跳过');
  };
  if (skipPromptNo) skipPromptNo.onclick = (e) => {
    e.stopPropagation();
    if (skipPrompt) skipPrompt.hidden = true;
    P.learnPrompt = null;
    clearTimeout(P._promptTimer);
  };

  // 全屏时控制栏自动隐藏：空闲 3 秒隐藏，鼠标移动 / 触摸 / 按键 / 点击画面后重新显示并重新计时。
  const CONTROLS_IDLE_MS = 3000;
  let controlsTimer = null;
  const fsActiveNow = () => !!(document.fullscreenElement || document.webkitFullscreenElement || v.webkitDisplayingFullscreen);
  const anyControlsPanelOpen = () => {
    try {
      if (typeof playerRoot.querySelector === 'function' &&
        playerRoot.querySelector('#skip-panel:not([hidden]), #p-info-panel:not([hidden]), #p-help-panel:not([hidden]), #ep-panel:not([hidden]), #p-source-panel, .fx-player-panel, #skip-prompt:not([hidden]), .player-tap:not([hidden])')) return true;
      if (typeof document.querySelector === 'function' &&
        document.querySelector('.fx-overlay:not([hidden]), dialog[open], [aria-modal="true"]:not([hidden])')) return true;
    } catch (e) {}
    return false;
  };
  const setControlsHidden = (hidden) => {
    P.controlsHidden = !!hidden;
    if (playerEl && playerEl.classList) {
      if (hidden && typeof playerEl.classList.add === 'function') playerEl.classList.add('is-idle');
      else if (!hidden && typeof playerEl.classList.remove === 'function') playerEl.classList.remove('is-idle');
    }
  };
  const revealControls = () => {
    if (controlsTimer) { clearTimeout(controlsTimer); controlsTimer = null; }
    if (P.controlsHidden) setControlsHidden(false);
  };
  const scheduleControlsHide = () => {
    if (controlsTimer) { clearTimeout(controlsTimer); controlsTimer = null; }
    if (!isCurrent() || !fsActiveNow() || P.controlsHidden) return;
    if (P.mediaError || P.userPaused || v.paused || v.ended) return;
    controlsTimer = setTimeout(() => {
      controlsTimer = null;
      if (!isCurrent() || !fsActiveNow() || P.mediaError || P.userPaused || v.paused || v.ended || P._progressDragging || anyControlsPanelOpen()) return;
      setControlsHidden(true);
    }, CONTROLS_IDLE_MS);
  };
  const noteControlsActivity = () => {
    if (!isCurrent()) return;
    revealControls();
    if (fsActiveNow()) scheduleControlsHide();
  };
  if (playerEl && typeof playerEl.addEventListener === 'function') {
    ['pointermove', 'pointerdown', 'mousemove', 'touchstart', 'wheel'].forEach((ev) => {
      try { playerEl.addEventListener(ev, noteControlsActivity, { signal: sig, passive: true }); } catch (e) {}
    });
  }
  document.addEventListener('keydown', noteControlsActivity, { signal: sig });
  sig.addEventListener('abort', () => { if (controlsTimer) { clearTimeout(controlsTimer); controlsTimer = null; } }, { once: true });

  // Fullscreen: iPhone/iPad Safari has no element fullscreen API for this layout
  // and inline <video controls> does not always expose a fullscreen button, so
  // use the native fullscreen video player (webkitEnterFullscreen) there and
  // the standard Fullscreen API elsewhere.
  const fsBtn = document.getElementById('p-fs');
  const barFs = document.getElementById('p-b-fs');
  const isIOS = /iPad|iPhone|iPod/.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
  const updateFsLabel = () => {
    const nativeFs = !!v.webkitDisplayingFullscreen;
    const docFs = !!(document.fullscreenElement || document.webkitFullscreenElement);
    const full = !!(nativeFs || docFs);
    if (playerEl && playerEl.classList && typeof playerEl.classList.toggle === 'function') playerEl.classList.toggle('is-fs', full);
    if (full) { revealControls(); scheduleControlsHide(); }
    else revealControls();
    const label = full ? '退出全屏' : '全屏';
    if (fsBtn) fsBtn.textContent = label;
    if (barFs) { barFs.textContent = label === '全屏' ? '全屏' : '退出'; barFs.setAttribute('aria-label', label); }
  };
  const enterNativeVideoFs = () => {
    if (typeof v.webkitEnterFullscreen === 'function') {
      try { v.controls = true; v.webkitEnterFullscreen(); return true; } catch (e) {}
    }
    return false;
  };
  const toggleFs = () => {
    if (v.webkitDisplayingFullscreen) {
      try { v.webkitExitFullscreen(); } catch (e) {}
      return;
    }
    const docFsEl = document.fullscreenElement || document.webkitFullscreenElement;
    if (docFsEl) {
      try {
        const ex = document.exitFullscreen || document.webkitExitFullscreen;
        if (ex) { const r = ex.call(document); if (r && r.catch) r.catch(() => {}); }
      } catch (e) {}
      return;
    }
    if (isIOS) {
      if (!enterNativeVideoFs()) toast('当前浏览器不支持全屏');
      return;
    }
    const el = playerRoot.firstElementChild || playerRoot;
    const req = el.requestFullscreen || el.webkitRequestFullscreen;
    if (req) {
      try {
        const r = req.call(el);
        if (r && r.catch) r.catch(() => { if (!enterNativeVideoFs()) toast('无法进入全屏'); });
      } catch (e) { if (!enterNativeVideoFs()) toast('无法进入全屏'); }
    } else if (!enterNativeVideoFs()) {
      toast('当前浏览器不支持全屏');
    }
  };
  if (fsBtn) fsBtn.onclick = (e) => { e.stopPropagation(); toggleFs(); };
  if (barFs) barFs.onclick = (e) => { e.stopPropagation(); toggleFs(); };
  const helpBtn = document.getElementById('p-help');
  const helpPanel = document.getElementById('p-help-panel');
  const hideHelp = () => {
    if (helpPanel) helpPanel.hidden = true;
    if (helpBtn) helpBtn.setAttribute('aria-expanded', 'false');
  };
  if (helpBtn && helpPanel) helpBtn.onclick = () => {
    if (!isCurrent()) return;
    const show = helpPanel.hidden;
    if (epPanel) epPanel.hidden = true;
    if (skipPanel) skipPanel.hidden = true;
    helpPanel.hidden = !show;
    helpBtn.setAttribute('aria-expanded', String(show));
    if (show) hideInfo();
  };
  const helpClose = document.getElementById('p-help-close');
  if (helpClose) helpClose.onclick = hideHelp;
  const infoBtn = document.getElementById('p-info');
  const infoPanel = document.getElementById('p-info-panel');
  const hideInfo = () => {
    if (infoPanel) infoPanel.hidden = true;
    if (infoBtn) infoBtn.setAttribute('aria-expanded', 'false');
  };
  if (infoBtn && infoPanel) infoBtn.onclick = (e) => {
    if (e && e.stopPropagation) e.stopPropagation();
    if (!isCurrent()) return;
    const show = infoPanel.hidden;
    if (epPanel) epPanel.hidden = true;
    if (skipPanel) skipPanel.hidden = true;
    hideHelp();
    infoPanel.hidden = !show;
    infoBtn.setAttribute('aria-expanded', String(show));
    if (show) updatePlayerInfo();
  };
  const infoClose = document.getElementById('p-info-close');
  if (infoClose) infoClose.onclick = hideInfo;
  document.addEventListener('keydown', (e) => {
    if (!isCurrent() || e.defaultPrevented || e.isComposing || e.ctrlKey || e.metaKey || e.shiftKey) return;
    const target = e.target, active = document.activeElement;
    const blocked = (el) => el && (el.isContentEditable || (el.closest && el.closest('input, textarea, select, button, form, [contenteditable]:not([contenteditable="false"]), [role="dialog"]')));
    if (blocked(target) || blocked(active)) return;
    if (document.querySelector('.fx-overlay:not([hidden]), dialog[open], [aria-modal="true"]:not([hidden]), #skip-panel:not([hidden]), .fx-player-panel')) return;
    if (target && target !== document && target !== document.body && !playerRoot.contains(target)) return;
    const key = String(e.key || '').toLowerCase();
    if (e.altKey) {
      if (key !== 'arrowleft' && key !== 'arrowright') return;
      const idx = P.episodeIndex + (key === 'arrowleft' ? -1 : 1);
      if (P.episodeIndex < 0 || idx < 0 || idx >= P.episodes.length) return;
      e.preventDefault();
      if (!e.repeat) playEpisodeAt(idx);
      return;
    }
    // Focused native controls already implement these keys. Leave them alone.
    if (v.controls && (target === v || active === v) && [' ', 'arrowleft', 'arrowright', 'arrowup', 'arrowdown', 'm', 'f'].includes(key)) return;
    if (key === 'escape') {
      if (document.fullscreenElement || document.webkitFullscreenElement || v.webkitDisplayingFullscreen) return;
      e.preventDefault(); closePlayer(); return;
    }
    if (P.mediaError) return;
    if (key === ' ' || key === 'k') {
      e.preventDefault();
      if (!e.repeat) { if (pausedForToggle()) resumeByUser(); else pauseByUser(); }
    } else if (key === 'arrowleft' || key === 'arrowright') {
      e.preventDefault(); seekPlayerBy(v, key === 'arrowleft' ? -5 : 5);
    } else if (key === 'arrowup' || key === 'arrowdown') {
      e.preventDefault();
      try {
        v.volume = Math.max(0, Math.min(1, Math.round((v.volume + (key === 'arrowup' ? 0.1 : -0.1)) * 100) / 100));
        setPref('playerVolume', Math.round(v.volume * 100) / 100);
      } catch (err) {}
    } else if (key === 'm') {
      e.preventDefault();
      if (!e.repeat) {
        v.muted = !v.muted;
        setPref('playerMuted', !!v.muted);
      }
    } else if (key === 'f') {
      e.preventDefault(); if (!e.repeat) toggleFs();
    } else if (key === ',' || key === '.') {
      // 逐帧微调：暂停时按 , 退一帧 / . 进一帧（借鉴 Velan 的逐帧 seek）。
      if (v.paused) {
        e.preventDefault();
        if (e.repeat) return;
        const step = key === ',' ? -1 : 1;
        const frameDur = 1 / 24;
        try { v.currentTime = Math.max(0, v.currentTime + step * frameDur); } catch (err) {}
      }
    } else if (key === 'l') {
      // A-B 循环开关（借鉴 Velan 的 A-B loop）。
      e.preventDefault();
      if (e.repeat) return;
      toggleABLoop(v);
    } else if (key === 'a') {
      // 设置 A 点（A-B 循环起点）。
      if (v.paused) { e.preventDefault(); if (!e.repeat) setABPoint(v, 'a'); }
    } else if (key === 'b') {
      // 设置 B 点（A-B 循环终点）。
      if (v.paused) { e.preventDefault(); if (!e.repeat) setABPoint(v, 'b'); }
    }
  }, { signal: sig });

  // 播放自动全屏：首次真正开始播放时尝试进入全屏（iPad 用原生视频全屏，
  // 桌面用页面全屏）。若浏览器因缺少用户手势而拒绝，不打扰播放，仍可点「全屏」按钮。
  let autoFsTried = false;
  const requestAutoFs = () => {
    if (autoFsTried || !isCurrent()) return;
    autoFsTried = true;
    if (getPrefs().autoFs === false) return;
    const docFsEl = document.fullscreenElement || document.webkitFullscreenElement;
    if (docFsEl || v.webkitDisplayingFullscreen) return;
    if (isIOS) {
      enterNativeVideoFs();
      return;
    }
    const el = playerRoot.firstElementChild || playerRoot;
    const req = el.requestFullscreen || el.webkitRequestFullscreen;
    if (req) {
      try {
        const r = req.call(el);
        if (r && r.catch) r.catch(() => {
          setTimeout(() => {
            if (!isCurrent()) return;
            if (document.fullscreenElement || document.webkitFullscreenElement || v.webkitDisplayingFullscreen) return;
            toast('浏览器未允许自动全屏，可点右上角「全屏」', 2600);
          }, 350);
        });
      } catch (e) {}
    } else if (!enterNativeVideoFs()) {
      toast('当前浏览器不支持全屏', 2600);
    }
  };
  v.addEventListener('webkitbeginfullscreen', updateFsLabel, { signal: sig });
  v.addEventListener('webkitendfullscreen', () => {
    v.controls = false;
    updateFsLabel();
    if (P.open && P.video === v) tryPlay();
  }, { signal: sig });
  document.addEventListener('fullscreenchange', updateFsLabel);
  document.addEventListener('webkitfullscreenchange', updateFsLabel);
  P._fsCleanup = () => {
    document.removeEventListener('fullscreenchange', updateFsLabel);
    document.removeEventListener('webkitfullscreenchange', updateFsLabel);
  };
  updateFsLabel();

  const startSec = opts.startSec || 0;
  v.addEventListener('loadedmetadata', () => {
    if (!isCurrent()) return;
    updatePlayerBufferBar(v);
    if (startSec > 1 && isFinite(v.duration) && startSec < v.duration - 3) {
      P.autoSeeking = true;
      clearTimeout(P._autoSeekTimer);
      P._autoSeekTimer = setTimeout(() => { P.autoSeeking = false; }, 1500);
      try { v.currentTime = startSec; } catch (e) { P.autoSeeking = false; }
    }
    tryPlay();
  }, { once: true, signal: sig });
  v.addEventListener('play', () => {
    if (!isCurrent()) return;
    P.userPaused = false;
    P.pausedWhileBuffering = false;
    liveProgressAt = performance.now();
    liveTime = Number(v.currentTime) || 0;
    hideTap();
    syncPlayerPauseUI();
    if (fsActiveNow()) { revealControls(); scheduleControlsHide(); }
  }, { signal: sig });

  v.addEventListener('playing', () => {
    if (!isCurrent() || P.mediaError || v.paused || v.ended) return;
    P.userPaused = false;
    P.pausedWhileBuffering = false;
    liveStartup = false;
    liveProgressAt = performance.now();
    liveTime = Number(v.currentTime) || 0;
    if (P.qoe.firstFrameMs == null) P.qoe.firstFrameMs = Math.round(performance.now() - P.qoe.t0);
    if (P.qoe.waitingSince) {
      P.qoe.rebufferSec += (performance.now() - P.qoe.waitingSince) / 1000;
      P.qoe.waitingSince = 0;
    }
    P.stallSince = 0;
    P.lastProgressAt = performance.now();
    P.lastTime = isFinite(v.currentTime) ? v.currentTime : 0;
    P.lastPos = P.lastTime;
    hideTap();
    requestAutoFs();
    if (fsActiveNow() && !P.controlsHidden) scheduleControlsHide();
    clearTimeout(P._skipCheckTimer);
    P._skipCheckTimer = setTimeout(() => { if (isCurrent()) checkSmartSkip(v); }, 120);
    if (!playingNotified) {
      playingNotified = true;
      if (typeof opts.onPlaying === 'function') {
        try { opts.onPlaying(); } catch (e) { console.warn('player onPlaying', e); }
      }
    }
  }, { signal: sig });

  v.addEventListener('waiting', () => {
    if (!P.open || P.video !== v) return;
    if (!P.qoe.waitingSince) P.qoe.waitingSince = performance.now();
    if (P.userPaused) {
      P.pausedWhileBuffering = true;
      syncPlayerPauseUI();
    }
    updateHUD();
  }, { signal: sig });

  v.addEventListener('error', () => {
    if (!isCurrent() || P.mediaError) return;
    revealControls();
    if (isHls) failHls('HLS 播放出错，请换源或重新打开', true);
    else if (opts.live) failHls('直播播放出错，请换源或重新打开');
    else handleMediaError(v);
  }, { signal: sig });

  v.addEventListener('ended', () => {
    if (!P.open || P.video !== v) return;
    if (P.outroAdvancing) return;
    revealControls();
    P.qoe.ended = true;
    P.stallSince = 0;
    saveProgress(v, true, false);
    handleEpisodeEnded(v);
  }, { signal: sig });

  v.addEventListener('pause', () => {
    if (!isCurrent()) return;
    revealControls();
    liveStartup = false;
    liveProgressAt = performance.now();
    P.stallSince = 0;
    if (!v.ended && !P.mediaError) {
      if (!P.userPaused) P.pausedWhileBuffering = bufferingNow() || !!P.qoe.waitingSince;
      P.userPaused = true;
      P.qoe.waitingSince = 0;
    }
    syncPlayerPauseUI();
    if (!v.ended) saveProgress(v, false, false);
  }, { signal: sig });
  v.addEventListener('canplay', () => {
    if (P.open && P.video === v) {
      P.stallSince = 0;
      updatePlayerBufferBar(v);
      if (P.userPaused) {
        P.qoe.waitingSince = 0;
        syncPlayerPauseUI();
        updateHUD();
      }
    }
  }, { signal: sig });
  v.addEventListener('progress', () => {
    if (!P.open || P.video !== v) return;
    updatePlayerBufferBar(v);
  }, { signal: sig });
  v.addEventListener('durationchange', () => {
    if (P.open && P.video === v) updatePlayerBufferBar(v);
  }, { signal: sig });
  // Track the last playback position (for learning manual skip gestures) and
  // remember where a seek started before the browser reports the new time.
  v.addEventListener('timeupdate', () => {
    if (!P.open || P.video !== v) return;
    updatePlayerBufferBar(v);
    if (!v.seeking && !P.autoSeeking) {
      P.lastPos = isFinite(v.currentTime) ? v.currentTime : 0;
    }
    checkABLoop(v);
  }, { signal: sig });
  v.addEventListener('seeking', () => {
    if (!P.open || P.video !== v) return;
    if (P.autoSeeking) P.seekFrom = null;
    else P.seekFrom = P.lastPos;
  }, { signal: sig });
  v.addEventListener('seeked', () => {
    if (P.open && P.video === v) {
      P.seekPending = false;
      updatePlayerBufferBar(v);
      const to = isFinite(v.currentTime) ? v.currentTime : 0;
      const from = P.seekFrom;
      const wasAuto = P.autoSeeking;
      P.seekFrom = null;
      P.autoSeeking = false;
      P.lastTime = to;
      P.lastPos = to;
      P.lastProgressAt = performance.now();
      P.stallSince = 0;
      saveProgress(v, false, false);
      if (!wasAuto && typeof from === 'number' && from >= 0 && P.qoe.firstFrameMs != null) {
        detectSkipLearn(v, from, to);
      }
    }
  }, { signal: sig });

  clearInterval(P.tick);
  P.tick = setInterval(() => {
    if (!isCurrent()) return;
    const vv = P.video;
    updateHUD();
    updatePlayerInfo();
    syncPlayerPauseUI();
    if (P.mediaError) return;
    if (opts.live) {
      const now = performance.now(), time = Number(vv.currentTime) || 0;
      if (Math.abs(time - liveTime) > 0.05) {
        liveTime = time;
        liveProgressAt = now;
      } else if (vv.ended || P.userPaused || (vv.paused && !liveStartup)) {
        liveProgressAt = now;
      } else if (now - liveProgressAt > 12000) {
        failHls('直播超过 12 秒未取得播放进展，请换源或重新打开');
        return;
      }
      if (!vv.paused && !vv.ended && !P.userPaused) {
        P.saveAcc++;
        if (P.saveAcc >= 5) { P.saveAcc = 0; saveProgress(vv, false, false); }
      }
      return; // Live failover belongs to the caller, never the VOD switch loop.
    }
    if (!vv.paused && !vv.ended && !P.userPaused) {
      checkSmartSkip(vv);
      // Stall detection based on real playback progress: only sources whose
      // currentTime stops advancing AND readyState < 3 for several seconds are
      // treated as stalled. A video that is actually playing never triggers a
      // source switch.
      const now = performance.now();
      const t = isFinite(vv.currentTime) ? vv.currentTime : 0;
      const moved = Math.abs(t - P.lastTime) > 0.05;
      P.lastTime = t;
      if (moved || vv.readyState >= 3) {
        P.stallSince = 0;
        P.lastProgressAt = now;
      } else if (!P.stallSince) {
        P.stallSince = now;
      }
      if (P.stallSince && now - P.stallSince >= 6000) {
        P.stallSince = 0;
        autoSwitch('卡顿');
      }
      P.saveAcc++;
      if (P.saveAcc >= 5) { P.saveAcc = 0; saveProgress(vv, false, false); }
    } else {
      P.stallSince = 0;
    }
  }, 1000);
  // Keep the session's same-origin gateway URL intact; never use source.url.
  // Install all media listeners before loading, including the tap-to-resume path.
  if (!isHls) {
    v.src = opts.playUrl;
    v.load();
  } else {
    try {
      const enginePref = hlsEngine();
      const nativeOk = !!(v.canPlayType('application/vnd.apple.mpegurl') || v.canPlayType('application/x-mpegURL'));
      let engine = 'none';
      if (enginePref === 'native') {
        if (nativeOk) engine = 'native';
        else failHls('当前 HLS 引擎已设为强制原生，但此浏览器不支持原生 HLS；请在设置中切换为自动或 MSE');
      } else if (enginePref === 'mse') {
        if (window.Hls && window.Hls.isSupported()) engine = 'mse';
        else if (nativeOk) { engine = 'native'; toast('hls.js 不可用，已回退为原生 HLS', 3200); }
        else failHls('当前浏览器不支持 HLS 播放，请使用支持 HLS 或 MSE 的浏览器');
      } else if (window.Hls && window.Hls.isSupported()) {
        engine = 'mse';
      } else if (nativeOk) {
        engine = 'native';
      } else {
        failHls('当前浏览器不支持 HLS 播放，请使用支持 HLS 或 MSE 的浏览器');
      }
      if (engine === 'native') {
        P.engine = 'native';
        const quality = document.getElementById('p-quality');
        if (quality) {
          quality.innerHTML = '<option value="-1">画质：自动（原生 HLS）</option>';
          quality.value = '-1';
          quality.disabled = true;
          quality.title = '原生 HLS 由浏览器自动选择画质';
        }
        renderDetailQuality = () => {
          const box = document.getElementById('p-detail-quality');
          if (!box) return;
          box.innerHTML = `<div class="section-head player-detail-head"><h2>画质</h2><span class="sub">原生 HLS</span></div>
            <div class="p-detail-note">画质：自动（原生 HLS 由浏览器自动选择档位；在设置中切换为 MSE / hls.js 后可手动选择画质）</div>`;
        };
        renderDetailQuality();
        liveStartup = !!opts.live;
        liveProgressAt = performance.now();
        v.src = opts.playUrl;
        v.load();
      } else if (engine === 'mse') {
        P.engine = 'hls.js';
        const measured = opts.source.stats && opts.source.stats.lastClientProbe;
        const hlsCfg = {
          startFragPrefetch: true,
          maxBufferLength: 60,
          maxMaxBufferLength: 120,
        };
        if (measured && measured.ok && Date.now() - Date.parse(measured.at) < 300000 && measured.kbps > 0) {
          hlsCfg.abrEwmaDefaultEstimate = measured.kbps * 800;
        }
        const hls = new window.Hls(hlsCfg);
        P.hls = hls;
        const activeHls = () => isCurrent() && P.hls === hls && !P.mediaError;
        // 音轨切换：hls.js 原生 audioTracks，≥2 条时显示音轨选择器。
        const audioSel = document.getElementById('p-audio');
        let audioTracksLoaded = false;
        const renderAudioTracks = () => {
          if (!audioSel || audioTracksLoaded) return;
          const tracks = Array.isArray(hls.audioTracks) ? hls.audioTracks : [];
          if (!tracks.length) return;
          const labels = tracks.map((t, i) => {
            const bits = [];
            if (t.name) bits.push(t.name);
            else if (t.lang) bits.push(t.lang);
            if (t.lang && t.name && t.lang !== t.name) bits.push(t.lang);
            return bits.join(' · ') || ('音轨 ' + (i + 1));
          });
          if (labels.length < 2) return;
          audioSel.innerHTML = '<option value="-1">音轨：默认</option>' + labels.map((lb, i) => `<option value="${i}">${esc(lb)}</option>`).join('');
          audioSel.disabled = false;
          audioSel.hidden = false;
          audioTracksLoaded = true;
          audioSel.onchange = () => {
            const idx = Number(audioSel.value);
            if (!activeHls()) return;
            try { hls.audioTrack = idx; } catch (e) {}
          };
        };
        hls.on(window.Hls.Events.AUDIO_TRACKS_UPDATED, () => { if (activeHls()) renderAudioTracks(); });
        hls.on(window.Hls.Events.MANIFEST_PARSED, () => { if (activeHls()) renderAudioTracks(); });
        let warned = false;
        hls.on(window.Hls.Events.MEDIA_ATTACHED, () => {
          if (!activeHls()) return;
          liveStartup = !!opts.live;
          liveProgressAt = performance.now();
          try { hls.loadSource(opts.playUrl); }
          catch (e) { failHls('HLS 加载失败，请换源或重新打开'); }
        });
        const quality = document.getElementById('p-quality');
        const levels = () => Array.isArray(hls.levels) ? hls.levels : [];
        const levelLabel = (level, index) => {
          const bits = [];
          if (Number(level.height) > 0) bits.push(level.height + 'p');
          else if (level.name) bits.push(level.name);
          if (Number(level.bitrate) > 0) bits.push((level.bitrate / 1000000).toFixed(1) + ' Mbps');
          return bits.join(' · ') || ('线路 ' + (index + 1));
        };
        let preference = qualityPreference(), selectedQuality = -1, manualQuality = false;
        const applyQuality = () => {
          const list = levels();
          if (manualQuality && selectedQuality >= list.length) { manualQuality = false; preference = 'auto'; selectedQuality = -1; }
          if (manualQuality) { hls.autoLevelCapping = -1; hls.currentLevel = selectedQuality; return; }
          hls.currentLevel = -1;
          hls.autoLevelCapping = -1;
          if (!list.length || preference === 'auto') return;
          const target = Number(preference);
          const candidates = list.map((level, index) => ({ level, index }))
            .filter(({ level }) => Number(level.height) > 0 && (preference === 'max' || Number(level.height) <= target))
            .sort((a, b) => Number(b.level.height) - Number(a.level.height) || Number(b.level.bitrate) - Number(a.level.bitrate));
          if (!candidates.length) return;
          if (preference !== 'max') hls.autoLevelCapping = candidates[0].index;
          const estimate = Number(hls.bandwidthEstimate);
          const viable = candidates.find(({ level }) => !(estimate > 0) || !(Number(level.bitrate) > 0) || Number(level.bitrate) * 1.2 <= estimate);
          if (viable) {
            hls.nextAutoLevel = viable.index;
            const currentStart = Number(hls.startLevel);
            if (!(currentStart >= 0 && currentStart < list.length)) {
              // Start at a moderate level for a fast first frame; ABR can step up afterwards.
              const fast = candidates.find(({ level }) => {
                const h = Number(level.height) || 0;
                return h > 0 && h <= 720;
              }) || candidates[candidates.length - 1] || viable;
              hls.startLevel = fast.index;
            }
          }
        };
        const syncQuality = (data) => {
          if (!activeHls() || !quality) return;
          const list = levels();
          if (selectedQuality >= list.length) applyQuality();
          quality.innerHTML = '<option value="pref:max">画质：最高优先</option><option value="-1">画质：自适应</option>'
            + (!manualQuality && !['max', 'auto'].includes(preference) ? `<option value="pref:${preference}">${preference}p 优先（自动降档）</option>` : '')
            + list.map((level, i) => `<option value="${i}">${esc(levelLabel(level, i))}</option>`).join('');
          quality.value = manualQuality ? String(selectedQuality) : preference === 'auto' ? '-1' : 'pref:' + preference;
          quality.disabled = !list.length;
          const current = data && Number.isInteger(data.level) ? list[data.level] : null;
          quality.title = (current ? '当前播放：' + levelLabel(current, data.level) + '；' : '') + '最高优先/指定偏好会按带宽降档；选具体档位为手动固定。不转码。';
          renderDetailQuality();
        };
        renderDetailQuality = () => {
          if (!activeHls()) return;
          const box = document.getElementById('p-detail-quality');
          if (!box) return;
          const list = levels();
          if (!list.length) return;
          const curVal = manualQuality ? String(selectedQuality) : (preference === 'auto' ? '-1' : 'pref:' + preference);
          const chips = [];
          const addChip = (value, text, title) => chips.push(`<button type="button" class="p-detail-q-chip${curVal === value ? ' active' : ''}" data-p-detail-quality="${esc(value)}" aria-pressed="${curVal === value}" title="${esc(title)}">${esc(text)}</button>`);
          addChip('-1', '自动', '根据当前带宽自动切换画质');
          addChip('pref:max', '最高优先', '优先最高画质，带宽不足时自动降档');
          if (!manualQuality && preference !== 'auto' && preference !== 'max') addChip('pref:' + preference, preference + 'p 优先（自动降档）', '优先 ' + preference + 'p，带宽不足时自动降档');
          list.map((level, index) => ({ level, index }))
            .sort((a, b) => Number(b.level.height || 0) - Number(a.level.height || 0) || Number(b.level.bitrate || 0) - Number(a.level.bitrate || 0) || b.index - a.index)
            .forEach(({ level, index }) => addChip(String(index), levelLabel(level, index), '手动固定档位：' + levelLabel(level, index)));
          const sub = manualQuality ? '手动固定档位' : preference === 'max' ? '最高优先 · 按带宽自动降档' : preference === 'auto' ? '自动 · 按带宽选择' : preference + 'p 优先 · 按带宽自动降档';
          box.innerHTML = `<div class="section-head player-detail-head"><h2>画质</h2><span class="sub">${esc(sub)}</span></div>
            <div class="p-detail-q-chips" role="group" aria-label="画质切换">${chips.join('')}</div>
            <div class="p-detail-note">点选后立即切换当前 HLS 播放档位并记住偏好，之后换集或换源会沿用；不转码。</div>`;
        };
        const setQualityValue = (raw) => {
          if (!activeHls()) return;
          const value = String(raw), index = Number(value);
          manualQuality = value !== '-1' && !value.startsWith('pref:') && Number.isFinite(index) && index >= 0;
          selectedQuality = manualQuality && levels().length ? Math.min(levels().length - 1, Math.floor(index)) : -1;
          if (manualQuality) {
            const height = Number(levels()[selectedQuality]?.height);
            if (Number.isFinite(height) && height > 0) setPref('qualityPreference', String(height));
          } else {
            preference = value === 'pref:max' ? 'max' : value.startsWith('pref:') && QUALITY_PREFERENCES.some(([key]) => 'pref:' + key === value) ? value.slice(5) : 'auto';
            setPref('qualityPreference', preference);
          }
          applyQuality(); syncQuality();
        };
        if (quality) quality.onchange = () => setQualityValue(quality.value);
        detailQualityApply = (value) => { if (!activeHls()) return; const next = String(value); if (quality) quality.value = next; setQualityValue(next); };
        hls.on(window.Hls.Events.MANIFEST_PARSED, () => {
          if (!activeHls()) return;
          applyQuality(); syncQuality();
          tryPlay();
        });
        hls.on(window.Hls.Events.LEVEL_SWITCHED, (_event, data) => syncQuality(data));
        hls.on(window.Hls.Events.ERROR, (_event, data) => {
          if (!activeHls() || !data) return;
          const message = 'HLS 播放出错：' + (data.details || data.type || '加载失败');
          if (data.fatal) failHls(message + '，请换源或重新打开', true);
          else if (!warned) { warned = true; toast(message, 3600); }
        });
        hls.attachMedia(v);
      }
    } catch (e) { failHls('HLS 初始化失败，请换源或重新打开'); }
  }
  if (isCurrent()) {
    updateHUD();
    armPlayerSleepTimer(isCurrent);
  }
}

function playerBufferInfo(v) {
  if (!v) return null;
  const duration = Number(v.duration);
  if (!Number.isFinite(duration) || duration <= 0) return null;
  const current = Math.max(0, Math.min(duration, Number(v.currentTime) || 0));
  let bufferedEnd = current;
  try {
    const b = v.buffered;
    if (b && Number(b.length) > 0) {
      for (let i = 0; i < b.length; i++) {
        const s = Number(b.start(i)) || 0, e = Number(b.end(i)) || 0;
        if (e >= s && s <= current && current <= e) bufferedEnd = Math.max(bufferedEnd, e);
      }
      if (bufferedEnd <= current) {
        for (let i = 0; i < b.length; i++) {
          const s = Number(b.start(i)) || 0, e = Number(b.end(i)) || 0;
          if (e >= s && s > current && s <= current + 1) { bufferedEnd = Math.max(bufferedEnd, e); break; }
        }
      }
    }
  } catch (e) {}
  bufferedEnd = Math.min(duration, Math.max(current, bufferedEnd));
  return {
    duration, current, bufferedEnd,
    ahead: Math.max(0, bufferedEnd - current),
    playedPct: Math.max(0, Math.min(100, current / duration * 100)),
    bufferedPct: Math.max(0, Math.min(100, bufferedEnd / duration * 100)),
  };
}

function playerLiveBufferInfo(v) {
  let ahead = 0;
  try {
    const b = v && v.buffered;
    const cur = Number(v && v.currentTime) || 0;
    if (b && Number(b.length) > 0) {
      for (let i = 0; i < b.length; i++) {
        const s = Number(b.start(i)) || 0, e = Number(b.end(i)) || 0;
        if (e >= s && s <= cur && cur <= e) {
          ahead = Math.max(ahead, e - cur);
          break;
        }
      }
      if (ahead <= 0) {
        for (let i = 0; i < b.length; i++) {
          const s = Number(b.start(i)) || 0, e = Number(b.end(i)) || 0;
          if (e >= s && s > cur && s <= cur + 1) { ahead = Math.max(ahead, Math.max(0, e - cur)); break; }
        }
      }
    }
  } catch (e) {}
  const target = 60;
  return { live: true, ahead, pct: Math.max(0, Math.min(100, ahead / target * 100)) };
}

function updatePlayerBufferBar(v) {
  const progress = document.getElementById('p-progress');
  if (!progress) return;
  if (typeof P !== 'undefined' && P && P._progressDragging) return;
  const fill = document.getElementById('p-buffer-fill');
  const played = document.getElementById('p-buffer-played');
  const label = document.getElementById('p-buffer-label');
  const knob = document.getElementById('p-progress-knob');
  const timeEl = document.getElementById('p-time-main') || document.getElementById('p-time');
  const pctText = (n) => (Math.round(n * 10) / 10) + '%';
  const reset = () => {
    if (fill) fill.style.width = '0%';
    if (played) played.style.width = '0%';
    if (label) label.hidden = true;
    if (knob) knob.style.display = 'none';
    if (progress.classList && typeof progress.classList.toggle === 'function') progress.classList.toggle('indeterminate', false);
    progress.setAttribute('aria-valuenow', '0');
    progress.setAttribute('aria-disabled', 'true');
  };
  if (!v || (typeof P !== 'undefined' && P && P.mediaError)) {
    reset();
    if (timeEl) timeEl.textContent = '0:00 / 0:00';
    return;
  }
  const isLive = typeof P !== 'undefined' && P && P.isLive;
  if (isLive) {
    const live = playerLiveBufferInfo(v);
    const waiting = live.ahead <= 0;
    if (progress.classList && typeof progress.classList.toggle === 'function') progress.classList.toggle('indeterminate', waiting);
    if (fill) fill.style.width = waiting ? '0%' : pctText(Math.max(4, live.pct));
    if (played) played.style.width = '0%';
    if (knob) knob.style.display = 'none';
    if (label) { label.hidden = false; label.textContent = '直播缓冲 ' + Math.round(live.pct) + '%'; }
    if (timeEl) timeEl.textContent = '直播';
    progress.setAttribute('aria-valuenow', String(Math.round(live.pct)));
    progress.setAttribute('aria-disabled', 'true');
    return;
  }
  const info = playerBufferInfo(v);
  if (info) {
    if (progress.classList && typeof progress.classList.toggle === 'function') progress.classList.toggle('indeterminate', false);
    if (fill) fill.style.width = pctText(info.bufferedPct);
    if (played) played.style.width = pctText(info.playedPct);
    if (knob) { knob.style.display = 'block'; knob.style.left = pctText(info.playedPct); }
    if (label) { label.hidden = false; label.textContent = '已缓冲 ' + Math.round(info.bufferedPct) + '%'; }
    if (timeEl) timeEl.textContent = fmtTime(info.current) + ' / ' + fmtTime(info.duration);
    progress.setAttribute('aria-valuenow', String(Math.round(info.playedPct)));
    progress.setAttribute('aria-disabled', 'false');
    return;
  }
  reset();
  if (timeEl) timeEl.textContent = '0:00 / 0:00';
}

function updateHUD() {
  const hud = document.getElementById('p-hud');
  if (!hud || !P.video) return;
  if (P.mediaError) { hud.textContent = P.mediaError; updatePlayerBufferBar(null); return; }
  const v = P.video;
  updatePlayerBufferBar(v);
  let ahead = 0;
  try {
    for (let i = 0; i < v.buffered.length; i++) {
      if (v.buffered.start(i) <= v.currentTime && v.currentTime <= v.buffered.end(i)) {
        ahead = v.buffered.end(i) - v.currentTime;
        break;
      }
    }
  } catch (e) {}
  const bits = [];
  if (P.seekPending) bits.push('跳转中…');
  const liveInfo = (typeof P !== 'undefined' && P && P.isLive) ? playerLiveBufferInfo(v) : null;
  if (v.error) bits.push('播放出错');
  else if (P.userPaused) {
    if (P.pausedWhileBuffering) {
      const waiting = v.readyState < 2 || (P.qoe && P.qoe.waitingSince);
      bits.push((waiting ? '已暂停 · 等待缓冲…' : '已暂停 · 缓冲已就绪') +
        (liveInfo ? ' · 直播缓冲 ' + Math.round(liveInfo.pct) + '%' : (ahead > 0 ? ' · 缓冲 ' + ahead.toFixed(1) + 's' : '')));
    } else bits.push('已暂停');
  } else if (liveInfo) bits.push('直播缓冲 ' + Math.round(liveInfo.pct) + '% · ' + liveInfo.ahead.toFixed(1) + 's');
  else if (v.readyState >= 2) bits.push('缓冲 ' + ahead.toFixed(1) + 's');
  else bits.push('缓冲中…');
  if (P.switchCount) bits.push('已切换 ' + P.switchCount + ' 次');
  if (P.qoe && P.qoe.firstFrameMs != null) bits.push('首帧 ' + P.qoe.firstFrameMs + 'ms');
  hud.textContent = bits.join(' · ');
}

function playerBufferedAhead(v) {
  try {
    for (let i = 0; i < v.buffered.length; i++) {
      if (v.buffered.start(i) <= v.currentTime && v.currentTime <= v.buffered.end(i)) {
        return Math.max(0, v.buffered.end(i) - v.currentTime);
      }
    }
  } catch (e) {}
  return null;
}
function fullscreenLabel() {
  const el = document.fullscreenElement || document.webkitFullscreenElement;
  return el ? '全屏' : '窗口';
}
function updatePlayerInfo() {
  const panel = document.getElementById('p-info-panel');
  const body = document.getElementById('p-info-body');
  if (!panel || !body || panel.hidden || !P.open || !P.video) return;
  const v = P.video;
  const num = (n) => typeof n === 'number' && isFinite(n);
  const ahead = playerBufferedAhead(v);
  const engineText = P.engine === 'hls.js' ? 'hls.js (MSE)' : P.engine === 'native' ? '原生 HLS' : '—';
  let frameStats = null;
  try {
    if (typeof v.getVideoPlaybackQuality === 'function') {
      const q = v.getVideoPlaybackQuality();
      if (q) frameStats = { dropped: Number(q.droppedVideoFrames), total: Number(q.totalVideoFrames) };
    }
  } catch (e) {}
  if (!frameStats && (typeof v.webkitDroppedFrameCount === 'number' || typeof v.webkitDecodedFrameCount === 'number')) {
    frameStats = { dropped: Number(v.webkitDroppedFrameCount), total: Number(v.webkitDecodedFrameCount) };
  }
  const rsNames = ['无信息', '仅元数据', '当前帧可播', '可流畅播放', '信息充足'];
  const rowList = [];
  const add = (k, ok, text) => rowList.push(`<div class="fx-info-row"><span>${esc(k)}</span><b>${esc(ok ? text : '—')}</b></div>`);
  const width = num(v.videoWidth) ? v.videoWidth : 0;
  const height = num(v.videoHeight) ? v.videoHeight : 0;
  add('播放引擎', true, engineText);
  add('资源', true, (P.source && P.source.label ? P.source.label : P.sourceId || '—') + (P.source && P.source.kind ? ' · ' + kindLabel(P.source.kind) : ''));
  if (P.episodeName) add('当前集', true, P.episodeName);
  add('分辨率', width > 0 && height > 0, width + ' × ' + height);
  add('就绪状态', num(v.readyState), (rsNames[Number(v.readyState)] || String(v.readyState)) + ' (' + v.readyState + ')');
  add('缓冲余量', ahead !== null, ahead !== null ? ahead.toFixed(1) + 's' : '');
  add('丢帧 / 解码', !!frameStats && num(frameStats.dropped) && num(frameStats.total), frameStats ? frameStats.dropped + ' / ' + frameStats.total : '');
  if (P.hls) {
    const hls = P.hls;
    const list = Array.isArray(hls.levels) ? hls.levels : [];
    const levelText = (idx) => {
      const l = list[idx];
      if (!l) return '档位 ' + (idx + 1);
      const bits = [];
      if (Number(l.height) > 0) bits.push(l.height + 'p');
      else if (l.name) bits.push(String(l.name));
      if (Number(l.bitrate) > 0) bits.push((Number(l.bitrate) / 1e6).toFixed(1) + ' Mbps');
      return bits.join(' · ') || ('档位 ' + (idx + 1));
    };
    const cur = hls.currentLevel;
    const cap = hls.autoLevelCapping;
    let levelDesc = '自动';
    if (Number.isInteger(cur) && cur >= 0 && cur < list.length) levelDesc = '固定 · ' + levelText(cur);
    else if (Number.isInteger(cap) && cap >= 0 && cap < list.length) levelDesc = '自动 · 上限 ' + levelText(cap);
    add('HLS 当前档位', true, levelDesc);
    add('HLS 档位数', true, String(list.length));
    const bw = Number(hls.bandwidthEstimate);
    add('带宽估计', num(bw) && bw > 0, (bw / 1e6).toFixed(2) + ' Mbps');
  } else {
    add('HLS 当前档位', false);
    add('带宽估计', false);
  }
  const q = P.qoe || {};
  add('首帧时间', q.firstFrameMs != null && num(Number(q.firstFrameMs)), q.firstFrameMs + ' ms');
  add('卡顿 / 重缓冲', true, (Number(q.stalls) || 0) + ' 次 / ' + (Number(q.rebufferSec) || 0).toFixed(1) + 's');
  add('换源次数', true, String(P.switchCount || 0));
  add('播放位置', num(v.currentTime), fmtTime(v.currentTime) + ' / ' + (num(v.duration) && v.duration > 0 ? fmtTime(v.duration) : '—'));
  add('显示模式', true, fullscreenLabel());
  body.innerHTML = rowList.join('');
}

function saveProgress(video, completed, beacon) {
  if (!P.open) return;
  if (P.outroAdvancing && !completed) return;
  const dur = isFinite(video.duration) && video.duration > 0 ? video.duration : 0;
  let pos = isFinite(video.currentTime) ? video.currentTime : 0;
  if (completed && dur > 0) pos = dur;
  if (!completed && pos < 3) return;
  if (P.source && P.source.dramaId) {
    if (typeof window !== 'undefined' && typeof window.fxSaveDramaWatch === 'function') {
      try {
        const ep = (P.episodes || [])[P.episodeIndex >= 0 ? P.episodeIndex : 0] || {};
        window.fxSaveDramaWatch({
          dramaId: P.source.dramaId, title: P.source.dramaTitle || P.titleName || '', cover: P.source.dramaCover || '',
          episodeIndex: P.episodeIndex >= 0 ? P.episodeIndex : 0, episodeId: ep.episodeId || '',
          episodeName: P.episodeName || ep.name || '', episodeCount: (P.episodes || []).length,
          positionSec: Math.round(pos * 10) / 10, durationSec: Math.round(dur * 10) / 10, completed: !!completed,
          updatedAt: Date.now(),
        });
      } catch (e) {}
    }
    return;
  }
  if (!P.titleId) return;
  const payload = {
    deviceId: S.deviceId,
    titleId: P.titleId,
    sourceId: P.sourceId,
    positionSec: Math.round(pos * 10) / 10,
    durationSec: Math.round(dur * 10) / 10,
    episodeIndex: P.episodeIndex >= 0 ? P.episodeIndex : 0,
    episodeName: P.episodeName || '',
    episodeCount: (P.episodes || []).length,
    completed: !!completed,
  };
  const nowIso = new Date().toISOString();
  if (S.title && S.title.title && S.title.title.id === P.titleId) {
    S.title.progress = Object.assign({}, S.title.progress || {}, payload, { updatedAt: nowIso });
  }
  // Also keep the in-memory history list roughly in sync (episode & position).
  (S.history || []).forEach((h) => {
    if (h.titleId === P.titleId) Object.assign(h, payload, { updatedAt: nowIso });
  });
  sendJSON('/api/history', payload, !!beacon);
}

function handleEpisodeEnded(v) {
  if (!P.open || P.video !== v) return;
  const eps = P.episodes || [];
  const hasNext = P.episodeIndex >= 0 && P.episodeIndex < eps.length - 1;
  if (hasNext && getPrefs().autoNext !== false) {
    const nextIdx = P.episodeIndex + 1;
    const nextName = eps[nextIdx].name || ('第 ' + (nextIdx + 1) + ' 集');
    toast('本集播放完毕，即将播放下一集：' + nextName, 2400);
    const generation = P.generation;
    setTimeout(() => {
      if (!P.open || P.generation !== generation || P.video !== v) return;
      playEpisodeAt(nextIdx);
    }, 900);
    return;
  }
  toast(hasNext ? '已播放完毕（自动连播已关闭）' : (eps.length > 1 ? '已播放完毕（最后一集）' : '已播放完毕'), 2600);
}

async function playEpisodeAt(idx) {
  if (!P.open || !P.source || !Number.isInteger(idx)) return;
  const generation = P.generation;
  const request = ++P.episodeRequest;
  const src = P.source;
  const eps = P.episodes || [];
  if (idx < 0 || idx >= eps.length) return;
  const titleId = P.titleId, titleName = P.titleName;
  toast('正在切换剧集：' + (eps[idx].name || ('第 ' + (idx + 1) + ' 集')), 2000);
  const se = await createSessionFor(src, { index: idx });
  if (!P.open || P.generation !== generation || P.episodeRequest !== request || P.sourceId !== src.id || P.titleId !== titleId) return;
  if (!se || se.error || !se.playUrl) {
    toast('切换剧集失败：' + ((se && se.error) || '无法创建播放会话'), 3600);
    return;
  }
  const tried = Array.isArray(P.triedIds) ? P.triedIds.slice() : [];
  openPlayer({
    titleId, titleName, source: src, playUrl: se.playUrl, startSec: 0,
    episodeIndex: se.episodeIndex >= 0 ? se.episodeIndex : idx,
    episodeName: se.episodeName || eps[idx].name || '',
    keepSwitches: true, triedIds: tried, keepSleepTimer: true,
  });
}

function finalizePlayer() {
  clearPlayerSleepTimer();
  ++P.episodeRequest;
  ++P.generation;
  if (P._abort) { try { P._abort.abort(); } catch (e) {} P._abort = null; }
  destroyPlayerHls();
  if (!P.open) return;
  const v = P.video;
  const titleId = P.titleId, sourceId = P.sourceId;
  const qoe = P.qoe || {};
  if (v) {
    try { if (!qoe.ended) saveProgress(v, false, true); } catch (e) {}
    try { if (v.webkitDisplayingFullscreen) v.webkitExitFullscreen(); } catch (e) {}
  }
  if (P._fsCleanup) { try { P._fsCleanup(); } catch (e) {} P._fsCleanup = null; }
  try {
    const docFsEl = document.fullscreenElement || document.webkitFullscreenElement;
    if (docFsEl && playerRoot.contains(docFsEl)) {
      const ex = document.exitFullscreen || document.webkitExitFullscreen;
      if (ex) { const r = ex.call(document); if (r && r.catch) r.catch(() => {}); }
    }
  } catch (e) {}
  if (v) {
    try { v.pause(); } catch (e) {}
    try { v.removeAttribute('src'); v.load(); } catch (e) {}
    try { if (v.parentNode) v.parentNode.removeChild(v); } catch (e) {}
  }
  clearInterval(P.tick); P.tick = null;
  clearTimeout(P._autoSeekTimer); P._autoSeekTimer = null;
  clearTimeout(P._promptTimer); P._promptTimer = null;
  clearTimeout(P._skipCheckTimer); P._skipCheckTimer = null;
  P.stallSince = 0;
  P.triedIds = [];
  P.outroAdvancing = false;
  P.autoSeeking = false;
  P.learnPrompt = null;
  const skipPromptEl = document.getElementById('skip-prompt');
  if (skipPromptEl) skipPromptEl.hidden = true;
  if (sourceId && titleId && qoe.t0) {
    sendJSON('/api/telemetry', {
      deviceId: S.deviceId, titleId, sourceId,
      stalls: qoe.stalls || 0,
      watchedSec: Math.round((performance.now() - qoe.t0) / 1000),
      ended: !!qoe.ended,
    });
  }
  P.open = false;
  P.video = null;
  P.mediaError = '';
  P.source = null;
  P.engine = '';
  P.episodes = [];
  P.episodeIndex = -1;
  P.episodeName = '';
  P.abLoop = null;
  P.mark = { introSec: 0, outroSec: 0 };
  P.skipIntroDone = false;
  P.skipOutroDone = false;
  P.switching = false;
  playerRoot.innerHTML = '';
}

function closePlayerIfOpen() {
  if (P.open) finalizePlayer();
}

function closePlayer() {
  if (!P.open) return;
  finalizePlayer();
  const h = location.hash.replace(/^#\/?/, '');
  if (S.title && h.indexOf('t/') === 0 && S.title.title && S.title.title.id === decodeURIComponent(h.slice(2))) {
    renderDetail();
    return;
  }
  route();
}

async function handleMediaError(v) {
  if (!P.open || P.video !== v || P.switching) return;
  const generation = P.generation;
  if (!P.qoe.retried) {
    P.qoe.retried = true;
    const pos = v.currentTime || 0;
    const sel = P.episodeIndex >= 0 ? { index: P.episodeIndex, name: P.episodeName || '' } : null;
    const se = P.source ? await createSessionFor(P.source, sel) : null;
    if (!P.open || P.video !== v || P.generation !== generation) return;
    if (se && se.playUrl) {
      P.stallSince = 0;
      P.lastTime = 0;
      P.lastProgressAt = performance.now();
      v.src = se.playUrl;
      v.load();
      const retrySig = P._abort ? P._abort.signal : undefined;
      const retryOpts = retrySig ? { once: true, signal: retrySig } : { once: true };
      v.addEventListener('loadedmetadata', () => {
        if (pos > 1) {
          P.autoSeeking = true;
          clearTimeout(P._autoSeekTimer);
          P._autoSeekTimer = setTimeout(() => { P.autoSeeking = false; }, 1500);
          try { v.currentTime = pos; } catch (e) { P.autoSeeking = false; }
        }
        try { const pr = v.play(); if (pr && pr.catch) pr.catch(() => {}); } catch (e) {}
      }, retryOpts);
      return;
    }
  }
  autoSwitch('播放出错');
}

// Automatically move to the next untried source when playback stalls/errors.
// It keeps trying across ALL available sources (no 2-switch cap), skips
// already-attempted sources, and aborts the switch if playback recovered while
// the next source was being prepared.
async function autoSwitch(reason) {
  if (!P.open || P.switching) return;
  const curSourceId = P.sourceId, generation = P.generation;
  const titleId = P.titleId, titleName = P.titleName;
  const current = () => P.open && P.generation === generation && P.sourceId === curSourceId && P.titleId === titleId;
  const tried = (Array.isArray(P.triedIds) && P.triedIds.length ? P.triedIds.slice() : []);
  if (curSourceId && tried.indexOf(curSourceId) < 0) tried.push(curSourceId);
  P.switching = true;
  if (reason === '卡顿' && P.qoe) P.qoe.stalls = (P.qoe.stalls || 0) + 1;
  P.stallSince = 0;
  try {
    toast('当前源' + reason + '，正在寻找下一个可用源…', 3000);
    let d = S.title;
    if (!d || !d.title || d.title.id !== titleId || !d.sources || !d.sources.length) {
      const r = await api('/api/titles/' + encodeURIComponent(titleId) + '?deviceId=' + encodeURIComponent(S.deviceId));
      if (r && !r.error) d = r;
    }
    if (!current()) return;
    if (d && d.title && d.title.id === titleId && (!S.title || !S.title.title || S.title.title.id !== titleId)) S.title = d;

    const sources = ((d && d.sources) || []).filter((s) => s.enabled);
    const untried = sources.filter((s) => tried.indexOf(s.id) < 0);
    if (!sources.length) {
      toast('当前影片没有可用来源', 3500);
      return;
    }
    if (!untried.length) {
      toast('已尝试全部 ' + sources.length + ' 个来源，暂无可切换的源', 3500);
      return;
    }
    const liveEp = P.episodeName ? { name: P.episodeName, strict: true } : null;

    const recovered = () => reason === '卡顿' && P.open && P.video && !P.video.paused && !P.video.ended && !P.video.error
      && P.lastProgressAt && (performance.now() - P.lastProgressAt) < 1500;

    const trySwitchTo = async (src, se) => {
      const playUrl = se && se.playUrl;
      if (!current()) return 'closed';
      if (!src || !playUrl) return 'failed';
      if (recovered()) { toast('当前源已恢复播放，取消切换'); return 'recovered'; }
      const livePos = P.video && isFinite(P.video.currentTime) ? P.video.currentTime : 0;
      const nextTried = tried.concat([src.id]);
      P.switchCount++;
      const epIdx = typeof se.episodeIndex === 'number' && se.episodeIndex >= 0 ? se.episodeIndex : P.episodeIndex;
      const epName = se.episodeName || P.episodeName || '';
      openPlayer({
        titleId, titleName, source: src, playUrl, startSec: livePos, keepSwitches: true, triedIds: nextTried,
        episodeIndex: epIdx, episodeName: epName, keepSleepTimer: true,
      });
      toast('已切换到「' + src.label + '」' + (epName && se.episodeCount > 1 ? ' · ' + epName : '') + '，已同步进度', 2600);
      return 'switched';
    };
    const makeSession = async (sourceId) => {
      const src = sources.find((s) => s.id === sourceId);
      if (!src) return null;
      const se = await createSessionFor(src, liveEp);
      return se && se.playUrl ? se : null;
    };

    // 1) Prefer previously measured ranking for this title (fast: one session call).
    const ranked = [];
    if (S.compare && S.compare.titleId === titleId && Array.isArray(S.compare.ranking)) {
      S.compare.ranking.forEach((r) => {
        if (r && r.sourceId && r.sourceId !== curSourceId && tried.indexOf(r.sourceId) < 0 && r.score > 0 && ranked.indexOf(r.sourceId) < 0) {
          ranked.push(r.sourceId);
        }
      });
    }
    for (const sid of ranked) {
      const src = sources.find((x) => x.id === sid);
      if (!src) continue;
      const se = await makeSession(sid);
      if (!current()) return;
      if (se) {
        const outcome = await trySwitchTo(src, se);
        if (outcome === 'switched' || outcome === 'recovered' || outcome === 'closed') return;
      }
    }

    // 2) Probe remaining untried sources (up to 8 at a time) and pick the best.
    const rest = untried.filter((s) => ranked.indexOf(s.id) < 0);
    if (rest.length) {
      const subset = rest.slice(0, 8);
      try {
        const res = await compareSources(titleId, { explain: false, sources: subset, fast: true, episode: liveEp });
        for (const r of (res.ranking || [])) {
          if (!(r.score > 0)) continue;
          const src = subset.find((x) => x.id === r.sourceId);
          const se = res.sessions && res.sessions[r.sourceId];
          if (src && se && se.playUrl) {
            const outcome = await trySwitchTo(src, se);
            if (outcome === 'switched' || outcome === 'recovered' || outcome === 'closed') return;
          }
        }
      } catch (e) {}
    }

    // 3) Last resort: connect to any untried source in list order.
    for (const src of rest) {
      const se = await makeSession(src.id);
      if (!current()) return;
      if (!se) continue;
      const outcome = await trySwitchTo(src, se);
      if (outcome === 'switched' || outcome === 'recovered' || outcome === 'closed') return;
    }
    toast('切换失败：没有可用来源');
  } catch (e) {
    toast('切换失败：' + String((e && e.message) || e));
  } finally {
    if (current()) P.switching = false;
  }
}

document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'hidden' && P.open && P.video) {
    saveProgress(P.video, false, true);
  }
});
window.addEventListener('pagehide', () => {
  if (P.open && P.video) saveProgress(P.video, false, true);
});

// ================= SEARCH / COMPARE (XPTX) =================
function renderSearchIdle() {
  const box = $('#search-results');
  if (box) box.innerHTML = '';
  const meta = $('#sr-meta');
  if (meta) meta.innerHTML = '';
  const tasks = $('#sr-tasks');
  if (tasks) tasks.innerHTML = '';
  syncSearchStopButton();
}

function renderSearchHistory() {
  const box = $('#sr-hist');
  if (!box) return;
  const list = getSearchHistory();
  if (!list.length) { box.innerHTML = ''; return; }
  box.innerHTML = `<div class="sr-hist-head"><span>最近搜索</span><button type="button" class="sr-hist-clear" id="sr-hist-clear">清空</button></div>
    <div class="sr-hist-chips">${list.map((q) => `<button type="button" class="chip sr-hist-chip" data-sh="${esc(q)}" data-lp-delsearch="${esc(q)}" title="点击搜索 · 长按或右键删除">${esc(q)}</button>`).join('')}</div>`;
}

const SEARCH_RUN = { seq: 0, current: null };
const SEARCH_TASKS = new Map();
let SEARCH_TASK_SEQ = 0;
function searchRouteKey() { return location.pathname + location.hash; }
function isSearchRouteFor(query) {
  const h = location.hash.replace(/^#\/?/, '');
  if (h.indexOf('search/') !== 0) return false;
  try { return decodeURIComponent(h.slice(7)).trim() === query; } catch (e) { return false; }
}
function searchTaskBarHTML() {
  const tasks = [...SEARCH_TASKS.values()];
  if (!tasks.length) return '';
  return `<div class="sr-task-list" role="status" aria-live="polite">${tasks.map((t) => `<span class="sr-task-chip"><span class="spinner"></span><span class="sr-task-label">${esc(t.label)}</span><button type="button" class="btn small danger" data-sr-stop-task="${esc(t.key)}">停止</button></span>`).join('')}</div>`;
}
function syncSearchStopButton() {
  const btn = $('#sr-stop');
  if (!btn) return;
  const loading = !!(S.search && S.search.loading);
  const taskN = SEARCH_TASKS.size;
  const show = loading || taskN > 0;
  btn.hidden = !show;
  if (show) {
    btn.textContent = taskN > 1 ? `停止（${taskN}）` : '停止';
    btn.setAttribute('aria-label', taskN > 1 ? `停止全部 ${taskN} 个进行中的搜索任务` : (loading ? '停止搜索' : '停止进行中的任务'));
  } else {
    btn.textContent = '停止';
  }
}
function renderSearchTaskBar() {
  const box = $('#sr-tasks');
  if (box) box.innerHTML = searchTaskBarHTML();
  syncSearchStopButton();
}
function beginSearchTask(kind, label, onCancel) {
  const key = 'task-' + (++SEARCH_TASK_SEQ);
  const controller = new AbortController();
  SEARCH_TASKS.set(key, { key, kind, label, controller, onCancel: typeof onCancel === 'function' ? onCancel : null });
  renderSearchTaskBar();
  return { key, controller };
}
function endSearchTask(key, controller) {
  const task = SEARCH_TASKS.get(key);
  if (!task) return;
  if (controller && task.controller !== controller) return;
  SEARCH_TASKS.delete(key);
  renderSearchTaskBar();
}
function cancelSearchTask(key, opts) {
  const task = SEARCH_TASKS.get(key);
  if (!task) return false;
  SEARCH_TASKS.delete(key);
  try { task.controller.abort(); } catch (e) {}
  if (typeof task.onCancel === 'function') { try { task.onCancel(); } catch (e) {} }
  if (!opts || opts.render !== false) {
    renderSearchTaskBar();
    if (typeof renderSearchPage === 'function') { try { renderSearchPage(); } catch (e) {} }
  }
  return true;
}
function cancelAllSearchTasks(opts) {
  const list = [...SEARCH_TASKS.values()];
  if (!list.length) {
    if (!opts || opts.render !== false) renderSearchTaskBar();
    return 0;
  }
  SEARCH_TASKS.clear();
  for (const task of list) {
    try { task.controller.abort(); } catch (e) {}
    if (typeof task.onCancel === 'function') { try { task.onCancel(); } catch (e) {} }
  }
  if (!opts || opts.render !== false) {
    renderSearchTaskBar();
    if (typeof renderSearchPage === 'function') { try { renderSearchPage(); } catch (e) {} }
  }
  return list.length;
}
function stopSearchRun() {
  const run = SEARCH_RUN.current;
  const wasLoading = !!(S.search && S.search.loading && run);
  const taskN = SEARCH_TASKS.size;
  if (!wasLoading && !taskN) { renderSearchTaskBar(); return false; }
  if (wasLoading) {
    run.stopped = true;
    try { run.controller.abort(); } catch (e) {}
    SEARCH_RUN.seq++;
    SEARCH_RUN.current = null;
  }
  cancelAllSearchTasks({ render: false });
  if (wasLoading && S.search) {
    S.search = Object.assign({}, S.search, { loading: false, loaded: true, partial: true, stopped: true });
  }
  renderSearchTaskBar();
  if (typeof renderSearchPage === 'function') { try { renderSearchPage(); } catch (e) {} }
  toast(wasLoading ? '已停止搜索，已保留当前结果' : '已停止进行中的任务', 1800);
  return true;
}
function cancelSearch() {
  SEARCH_RUN.seq++;
  const run = SEARCH_RUN.current;
  SEARCH_RUN.current = null;
  if (run) {
    run.controller.abort();
    // Interrupted partial results must not be reused as a completed search.
    if (S.search && S.search.query === run.query && S.search.loading) {
      S.search.loading = false;
      S.search.loaded = false;
    }
  }
  cancelAllSearchTasks({ render: false });
  syncSearchStopButton();
}
function createSearchRun(query) {
  cancelSearch();
  const run = { seq: SEARCH_RUN.seq, query, route: searchRouteKey(), controller: new AbortController(), autoOpened: false };
  SEARCH_RUN.current = run;
  return run;
}
function isCurrentSearch(run) {
  return !!run && SEARCH_RUN.current === run && SEARCH_RUN.seq === run.seq &&
    !run.controller.signal.aborted && run.route === searchRouteKey() && isSearchRouteFor(run.query);
}
function searchRunFor(query) {
  if (!isSearchRouteFor(query)) return null;
  const run = SEARCH_RUN.current;
  return isCurrentSearch(run) && run.query === query ? run : createSearchRun(query);
}
function beginSearch(query) {
  const run = createSearchRun(query);
  if (!isCurrentSearch(run)) return run;
  hideSug();
  pushSearchHistory(query);
  renderSearchHistory();
  S.search = { loading: true, query, loaded: false, groups: [], percent: 0, done: 0, total: 0 };
  S.searchTracks = {};
  renderSearchPage();
  return run;
}
async function loadSearchResults(run) {
  if (!isCurrentSearch(run)) return false;
  const res = await apiRetryNet('/api/search?q=' + encodeURIComponent(run.query), {
    signal: run.controller.signal, timeoutMs: SEARCH_REQUEST_TIMEOUT_MS,
  });
  if (!isCurrentSearch(run)) return false;
  S.search = Object.assign({}, res || {}, { loading: false, query: run.query, loaded: true, partial: false });
  renderSearchPage();
  return !S.search.error;
}
async function runSearch(query, opts) {
  query = String(query || '').trim();
  const run = beginSearch(query);
  if (await loadSearchResults(run) && opts && opts.auto && isCurrentSearch(run)) {
    await autoOpenSearchTop(query, run);
  }
}

// Pick the best matching group for the typed query: exact title match wins,
// then containment, then source/line richness.
function pickBestGroup(groups, query) {
  if (!groups || !groups.length) return null;
  const year = String(query).match(/(?:^|[\s（(])((?:19|20)\d{2})(?:[\s）)]|$)/)?.[1] || '';
  const q = canonName(year ? String(query).replace(year, '') : query);
  let best = null, bestScore = -Infinity;
  groups.forEach((g, gi) => {
    if (year && String(g.year || '') !== year) return;
    const cn = canonName(g.title);
    let sc = (g.sourceCount || 0) * 3 + (g.maxLineCount || 0);
    if (q && cn === q) sc += 2000;
    else if (q && cn.indexOf(q) >= 0) sc += 400 - Math.min(250, cn.length - q.length);
    else if (q && q.indexOf(cn) >= 0 && cn.length >= 2) sc += 180;
    else sc -= 60;
    if (sc > bestScore) { bestScore = sc; best = { g, gi }; }
  });
  return best;
}

// One-shot pipeline entry: search -> open compare -> detail auto compare -> play.
async function autoOpenSearchTop(query, run) {
  const r = S.search;
  if (!r || r.query !== query || r.error || r.loading || !r.loaded) return;
  run = run || searchRunFor(query);
  if (!isCurrentSearch(run) || run.autoOpened) return;
  run.autoOpened = true;
  const matchQuery = r.resolvedQuery || query;
  const pick = pickBestGroup(r.groups || [], matchQuery);
  if (!pick) {
    toast('没有找到匹配“' + query + '”的影片，可换个关键词', 3200);
    return;
  }
  const queryYear = String(matchQuery).match(/(?:^|[\s（(])((?:19|20)\d{2})(?:[\s）)]|$)/)?.[1] || '';
  const sameTitle = (r.groups || []).filter((g) => canonName(g.title) === canonName(pick.g.title) && (!queryYear || String(g.year || '') === queryYear));
  if (sameTitle.length > 1) {
    toast('找到多个同名作品，请先按年份、类型或来源选择正确版本，不会自动开播', 5000);
    return;
  }
  toast('已匹配「' + pick.g.title + '」，正在生成多源对比并准备播放…', 3200);
  await openSearchCandidates(pick.g, null, null, { autoPlay: true, limit: 8, searchRun: run });
}

function renderSearchPage() {
  const meta = $('#sr-meta');
  const box = $('#search-results');
  if (!box) return;
  const r = S.search;
  if (!r || !r.query) { meta.innerHTML = ''; box.innerHTML = ''; renderSearchTaskBar(); return; }
  if (r.loading) {
    meta.innerHTML = '';
    box.innerHTML = `<div class="loading"><span class="spinner"></span> 正在并行检索“${esc(r.query)}”…</div><div class="sr-loading-actions"><button type="button" class="btn small danger" data-sr-stop="all"><span class="ico-stop" aria-hidden="true"></span>停止搜索</button></div>`;
    renderSearchTaskBar();
    return;
  }
  if (r.error) {
    meta.innerHTML = '';
    box.innerHTML = `<div class="panel sr-idle"><div class="sr-warn">${esc(r.error)}</div><div class="help">${typeof fxIsAdminUser === 'function' && !fxIsAdminUser() ? '请联系管理员在设置中添加 XPTX 资源，或稍后重试。' : '请确认已在 <a href="/admin">设置</a> 中添加 XPTX 资源，并检查关键词或稍后重试。'}</div></div>`;
    renderSearchTaskBar();
    return;
  }
  const groups = r.groups || [];
  const stoppedNotice = r.stopped ? `<div class="sr-stopped"><span>已停止搜索${groups.length ? `，已保留 ${groups.length} 组结果` : '，暂未获得结果'}</span><button type="button" class="btn small" data-sr-retry>重新搜索</button></div>` : '';
  const metaBits = [
    `关键词“${esc(r.query)}”`,
    r.resolvedQuery ? `已匹配“${esc(r.resolvedQuery)}”` : '',
    `${groups.length} 组影片`,
    `${r.resultsTotal || 0} 条结果`,
    `${r.sitesQueried || 0} 个源站（成功 ${r.sitesOk || 0} / 失败 ${r.sitesFailed || 0}）`,
    `${r.tookMs || 0} ms`,
  ].filter(Boolean);
  if (r.adultFiltered) metaBits.push(`已过滤成人站 ${r.adultFiltered} 个`);
  if (r.sitesSkipped) metaBits.push(`跳过近期故障站 ${r.sitesSkipped} 个`);
  if (r.stopped) metaBits.push('已停止搜索');
  meta.innerHTML = metaBits.map((x) => `<span>${x}</span>`).join('<i>·</i>');

  const failed = (r.siteResults || []).filter((s) => !s.ok);
  const statuses = failed.length ? `<details class="sr-failed"><summary>${failed.length} 个源站失败 / 无结果，点击查看</summary><div class="sr-failed-list">${failed.map((s) => `<span class="sr-chip bad" title="${esc(s.error || '')}">${esc(s.siteName)}${s.siteType === 3 ? ' · JS' : ''}${s.error ? '：' + esc(s.error) : '：无结果'}</span>`).join('')}</div></details>` : '';
  const jsWarn = r.jsRuntime === false ? `<div class="sr-warn">未检测到 Node.js 运行时，type 3 JS 扩展源本次可能全部失败。</div>` : '';
  if (!groups.length) {
    box.innerHTML = stoppedNotice ? `<div class="panel sr-idle">${stoppedNotice}${statuses}${jsWarn}</div>` : `<div class="panel sr-idle"><div class="empty" style="padding:18px 0">没有找到匹配“${esc(r.query)}”的影片</div>${statuses}${jsWarn}</div>`;
    renderSearchTaskBar();
    return;
  }
  box.innerHTML = `${stoppedNotice}${statuses}${jsWarn}<div class="sr-groups">${groups.map((g, gi) => searchGroupHTML(g, gi)).join('')}</div>`;
  renderSearchTaskBar();
}

function canonName(s) {
  return String(s || '').toLowerCase().replace(/[\s\p{P}\p{S}]+/gu, '');
}

function findProgressByTitle(title, year, typeName) {
  if (!year || !typeName) return null;
  const matches = (S.catalog || []).filter((t) => canonName(t.title || '') === canonName(title)
    && String(t.year || '') === String(year) && (t.genres || []).some((type) => canonName(type) === canonName(typeName)));
  if (matches.length !== 1) return null;
  const match = matches[0];
  return match.progress && !match.progress.completed ? match.progress
    : (S.history || []).find((h) => h.titleId === match.id && !h.completed) || null;
}

function searchGroupHTML(g, gi) {
  const srcs = g.sources || [];
  const pic = g.pic || ((srcs.find((s) => s.pic) || {}).pic) || '';
  const maxEp = srcs.reduce((m, s) => Math.max(m, s.episodeCount || 0), 0);
  const prog = findProgressByTitle(g.title, g.year, g.typeName);
  const progEp = epContinueText(prog);
  const epTxt = progEp || (maxEp > 1 ? `共 ${maxEp} 集` : '');
  const epBadge = progEp ? epShortContinue(prog) : (maxEp > 1 ? `共 ${maxEp} 集` : '');
  const head = `<div class="sr-group-head">
    <div class="sr-group-poster" style="${coverStyle(g.key || g.title)}">
      ${coverImgHTML(pic)}
      ${epBadge ? `<span class="sr-ep-badge">${esc(epBadge)}</span>` : ''}
    </div>
    <div class="sr-group-info">
      <div class="sr-group-title">
        <span class="sr-title-text">${esc(g.title)}</span>
        ${g.year ? `<span class="sr-year">${esc(g.year)}</span>` : ''}
        ${g.typeName ? `<span class="tag">${esc(g.typeName)}</span>` : ''}
      </div>
      <div class="sr-group-meta">${g.sourceCount} 个来源站${g.maxLineCount ? ` · 最多 ${g.maxLineCount} 条线路` : ''}${epTxt ? ` · ${esc(epTxt)}` : ''}</div>
      <button class="btn primary small" data-open-group="${gi}">打开对比（${srcs.length} 源）</button>
    </div>
  </div>`;
  const rows = srcs.map((s, si) => {
    const extraTitle = s.title && canonName(s.title) !== canonName(g.title) ? ` <span class="sr-alias">${esc(s.title)}</span>` : '';
    const bits = [s.skillName || s.skillId || '', s.year || '年份未知', s.typeName || '类型未知'];
    if (s.remarks) bits.push(s.remarks);
    if (s.lineCount) bits.push(`${s.lineCount} 条线路`);
    if (s.episodeCount) bits.push(`${s.episodeCount} 集`);
    if (s.latencyMs) bits.push(`${s.latencyMs} ms`);
    if (s.siteType === 3) bits.push('JS 扩展');
    const tk = S.searchTracks[gi + '-' + si];
    let trackHTML = '';
    if (tk) {
      if (tk.loading) trackHTML = `<div class="sr-tracks-box sr-tracks-loading"><span class="spinner"></span> 正在解析线路…${tk.taskKey ? ` <button type="button" class="btn small danger" data-sr-stop-task="${esc(tk.taskKey)}">停止</button>` : ''}</div>`;
      else if (tk.error) trackHTML = `<div class="sr-tracks-box bad">${esc(tk.error)}</div>`;
      else trackHTML = `<div class="sr-tracks-box">${(tk.groups || []).map((tg) => `<div class="sr-track-line"><b>${esc(tg.title || '线路')}</b>：${(tg.tracks || []).map((t) => esc(t.name)).join(' / ') || '—'}</div>`).join('')}</div>`;
    }
    return `<div class="sr-src">
      <span class="tag ${s.siteType === 3 ? 'hls' : 'local'}">${s.siteType === 3 ? 'JS' : 'CMS'}</span>
      <div class="sr-src-main">
        <div class="sr-src-name">${esc(s.siteName)}${s.siteAds ? ' <span class="tag rec" title="该来源可能包含广告">含广告</span>' : ''}${extraTitle}</div>
        <div class="sr-src-sub">${bits.filter(Boolean).map(esc).join(' · ')}</div>
        ${trackHTML}
      </div>
      <div class="sr-src-actions">
        ${s.pageUrl ? `<a class="btn small" href="${esc(s.pageUrl)}" target="_blank" rel="noopener noreferrer" title="打开 ${esc(s.siteName || '源站')} 页面">查看页面</a>` : ''}
        ${s.siteType === 3 ? `<button class="btn small" data-tracks="${gi}-${si}">查线路</button>` : ''}
        <button class="btn small" data-open-one="${gi}-${si}">仅此源</button>
      </div>
    </div>`;
  }).join('');
  return `<div class="sr-group">${head}<div class="sr-sources">${rows}</div></div>`;
}

function bindSearchEvents() {
  appEl.onclick = async (e) => {
    const hotPrev = e.target.closest('[data-hot-row-prev]');
    if (hotPrev) { if (e.preventDefault) e.preventDefault(); hotRowStep(hotPrev.dataset.hotRowPrev, -1); return; }
    const hotNext = e.target.closest('[data-hot-row-next]');
    if (hotNext) { if (e.preventDefault) e.preventDefault(); hotRowStep(hotNext.dataset.hotRowNext, 1); return; }
    const stopTask = e.target.closest('[data-sr-stop-task]');
    if (stopTask) { if (e.preventDefault) e.preventDefault(); cancelSearchTask(stopTask.dataset.srStopTask); return; }
    const stopAll = e.target.closest('[data-sr-stop]');
    if (stopAll) { if (e.preventDefault) e.preventDefault(); stopSearchRun(); return; }
    const retry = e.target.closest('[data-sr-retry]');
    if (retry) { if (e.preventDefault) e.preventDefault(); const rq = S.search && S.search.query; if (rq) runSearch(rq, { auto: autoPipeOn() }); return; }
    const sugRow = e.target.closest('[data-sug-idx]');
    if (sugRow) {
      const it = SUG.items[Number(sugRow.getAttribute('data-sug-idx'))];
      if (it) runSugItem(it);
      return;
    }
    const openCard = e.target.closest('[data-open]');
    if (openCard) {
      openTitleFromCard(openCard.dataset.open);
      return;
    }
    const clr = e.target.closest('#sr-hist-clear');
    if (clr) {
      if (!confirm('清空全部搜索历史？')) return;
      clearSearchHistory();
      renderSearchHistory();
      toast('已清空搜索历史');
      return;
    }
    const sh = e.target.closest('[data-sh]');
    if (sh) {
      unlockVideoForPlayback();
      const q = sh.getAttribute('data-sh') || '';
      const inp = $('#sq');
      if (inp) inp.value = q;
      const auto = autoPipeOn();
      const target = '#/search/' + encodeURIComponent(q);
      if (location.hash === target) runSearch(q, { auto });
      else {
        S.autoOpenQuery = auto ? q : '';
        location.hash = target;
      }
      return;
    }
    const og = e.target.closest('[data-open-group]');
    const oo = e.target.closest('[data-open-one]');
    const tk = e.target.closest('[data-tracks]');
    if (og) {
      const g = S.search && S.search.groups && S.search.groups[Number(og.dataset.openGroup)];
      if (g) openSearchCandidates(g, null, og, { autoPlay: true });
      return;
    }
    if (oo) {
      const [gi, si] = oo.dataset.openOne.split('-').map(Number);
      const g = S.search && S.search.groups && S.search.groups[gi];
      if (g) openSearchCandidates(g, si, oo, { autoPlay: true });
      return;
    }
    if (tk) {
      const [gi, si] = tk.dataset.tracks.split('-').map(Number);
      const g = S.search && S.search.groups && S.search.groups[gi];
      if (!g) return;
      const s = g.sources[si];
      const key = gi + '-' + si;
      const existing = S.searchTracks[key];
      if (existing && !existing.error && !existing.stopped) return;
      const run = searchRunFor(S.search.query);
      if (!isCurrentSearch(run)) return;
      let task = null;
      task = beginSearchTask('tracks', '解析线路：' + (s.siteName || s.skillName || '源站'), () => {
        const cur = S.searchTracks[key];
        if (cur && cur.taskKey === task.key) S.searchTracks[key] = { error: '已停止解析', stopped: true };
      });
      S.searchTracks[key] = { loading: true, taskKey: task.key };
      renderSearchPage();
      try {
        const res = await apiRetryNet('/api/search/tracks', {
          method: 'POST', body: { siteKey: s.siteKey, ext: s.ext == null ? {} : s.ext },
          signal: task.controller.signal, timeoutMs: SEARCH_REQUEST_TIMEOUT_MS,
        });
        if (!isCurrentSearch(run) || task.controller.signal.aborted) return;
        S.searchTracks[key] = res.error ? { error: res.error } : { groups: res.groups || [], ms: res.ms };
      } finally {
        endSearchTask(task.key, task.controller);
        if (isCurrentSearch(run)) renderSearchPage();
      }
      return;
    }
  };
}

async function openSearchCandidates(g, onlyIdx, btn, opts) {
  opts = opts || {};
  const run = opts.searchRun || searchRunFor(S.search && S.search.query);
  if (!isCurrentSearch(run)) return;
  const limit = onlyIdx == null ? (opts.limit || 24) : 1;
  const srcs = (onlyIdx == null ? (g.sources || []) : [g.sources[onlyIdx]]).slice(0, limit);
  const cands = srcs.map((s) => {
    const c = {
      siteKey: s.siteKey, vodId: s.vodId || '', title: s.title || g.title,
      year: s.year || '', typeName: s.typeName || '', remarks: s.remarks || '',
    };
    if (s.ext != null) c.ext = s.ext;
    if (s.pic) c.pic = s.pic;
    return c;
  });
  if (!cands.length) return;
  const oldText = btn ? btn.textContent : '';
  let task = null;
  let restored = false;
  const restoreBtn = () => {
    if (!btn || restored) return;
    restored = true;
    btn.disabled = false;
    btn.textContent = oldText;
    if (btn.classList) btn.classList.remove('danger');
    try { delete btn.dataset.srStopTask; } catch (e) {}
  };
  let wasStopped = false;
  task = beginSearchTask('open', '解析候选源：' + (g.title || '影片'), () => {
    wasStopped = true;
    if (opts.autoPlay) S._autoPlayFor = '';
  });
  if (btn) {
    btn.disabled = false;
    btn.textContent = '停止解析';
    if (btn.classList) btn.classList.add('danger');
    btn.dataset.srStopTask = task.key;
  }
  try {
    const res = await apiRetryNet('/api/search/open', {
      method: 'POST',
      body: { title: g.title, year: g.year || '', typeName: g.typeName || '', candidates: cands },
      signal: task.controller.signal, timeoutMs: SEARCH_REQUEST_TIMEOUT_MS,
    });
    const stopped = wasStopped || task.controller.signal.aborted || res.aborted;
    if (!isCurrentSearch(run)) return;
    if (stopped) {
      if (opts.autoPlay) S._autoPlayFor = '';
      toast('已停止解析候选源', 2000);
      return;
    }
    if (res.error) { toast('解析失败：' + res.error, 5000); if (opts.autoPlay) S._autoPlayFor = ''; return; }
    const skipped = (res.skipped || []).length;
    S._autoPlayFor = opts.autoPlay ? res.titleId : '';
    S._autoPlayAt = opts.autoPlay ? Date.now() : 0;
    S._autoCompareDone = '';
    toast(`已生成对比影片「${res.title || g.title}」：${res.sourceCount} 个候选源` + (skipped ? `，跳过 ${skipped} 个` : '') + (opts.autoPlay ? '，正在自动测速并播放最优源…' : '，正在自动做播放对比…'), 3600);
    const target = '#/t/' + encodeURIComponent(res.titleId);
    if (location.hash === target) showDetail(res.titleId);
    else location.hash = target;
  } finally {
    endSearchTask(task.key, task.controller);
    restoreBtn();
  }
}

// ================= HISTORY =================
async function showHistory() {
  closePlayerIfOpen();
  appEl.innerHTML = headerHTML('history') + `<main class="wrap"><div class="loading">加载中…</div></main>`;
  const hist = await api('/api/history?deviceId=' + encodeURIComponent(S.deviceId));
  if (!isHistoryRoute()) return;
  S.history = (hist && hist.items) || [];
  renderHistory();
}

function fmtDate(iso) {
  try {
    const d = new Date(iso);
    const now = new Date();
    const sameYear = d.getFullYear() === now.getFullYear();
    return d.toLocaleString('zh-CN', sameYear ? { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' } : { year: 'numeric', month: 'numeric', day: 'numeric' });
  } catch (e) { return ''; }
}

function histRowHTML(h) {
  const p = h.completed ? 100 : pct(h);
  const ep = epShortText(h);
  const total = h.durationSec > 0 ? fmtTime(h.durationSec) : '';
  const posText = h.completed
    ? ('已看完' + (total ? ' · ' + total : ''))
    : (h.durationSec > 0 ? '看到 ' + fmtTime(h.positionSec) + ' / ' + total : '看到 ' + fmtTime(h.positionSec));
  const tags = [];
  if (h.year) tags.push(`<span class="tag">${esc(String(h.year))}</span>`);
  if (h.dynamic) tags.push('<span class="tag hls">聚合影片</span>');
  if (h.sourceCount > 1) tags.push(`<span class="tag">${h.sourceCount} 个源</span>`);
  if (h.completed) tags.push('<span class="tag ok">已看完</span>');
  return `<div class="hist-card" data-open="${esc(h.titleId)}" data-lp-delhist="${esc(h.titleId)}" title="长按或右键删除观看记录">
    <div class="hist-poster" style="${coverStyle(h.titleId)}">
      ${coverImgHTML(h.poster)}
      <span class="hist-pct">${h.completed ? '已看完' : '已看 ' + p + '%'}</span>
      <div class="hist-poster-title">${esc(h.title || h.titleId)}</div>
    </div>
    <div class="hist-info">
      <div class="hist-top">
        <div class="hist-name">${esc(h.title || h.titleId)}</div>
        <span class="hist-rel">${esc(fmtRel(h.updatedAt))}</span>
      </div>
      ${ep || h.sourceLabel ? `<div class="hist-ep">${ep ? `<b>${esc(ep)}</b>` : ''}${ep && h.sourceLabel ? ' · ' : ''}${h.sourceLabel ? '来源：' + esc(h.sourceLabel) : ''}</div>` : ''}
      <div class="hist-bar"><i style="width:${p}%"></i></div>
      <div class="hist-meta">
        <span>${esc(posText)}</span>
        <span>${esc(fmtDate(h.updatedAt))}</span>
      </div>
      <div class="hist-foot">
        <div class="hist-tags">${tags.join('')}</div>
        <div class="hist-actions">
          <button class="btn small primary" data-open="${esc(h.titleId)}">${h.completed ? '重看' : '继续播放'}</button>
          <button class="btn small danger" data-del="${esc(h.titleId)}">删除</button>
        </div>
      </div>
    </div>
  </div>`;
}

function historyMatchesQuery(h, query) {
  if (!query) return true;
  return [h.title, h.titleId, h.episodeName, h.sourceLabel, epShortText(h), epContinueText(h)].filter(Boolean).join(' ').toLowerCase().includes(query);
}

function renderHistory() {
  const items = S.history || [];
  const filter = ['all', 'continue', 'completed'].includes(S.histFilter) ? S.histFilter : 'all';
  S.histFilter = filter;
  const queryRaw = String(S.histQuery || '').trim();
  const query = queryRaw.toLowerCase();
  const cont = items.filter((h) => !h.completed && h.durationSec > 0 && h.positionSec / h.durationSec > 0.02 && h.positionSec / h.durationSec < 0.97);
  const done = items.filter((h) => h.completed).length;
  appEl.innerHTML = headerHTML('history') + `<main class="wrap">
    <div class="hist-hero">
      <div><h1>播放历史</h1><p>共 ${items.length} 条记录${cont.length ? ` · 继续观看 ${cont.length} 部` : ''}${done ? ` · 已看完 ${done} 部` : ''} · 长按或右键可删除</p></div>
    </div>
    <div class="fx-controlbar">
      <div class="fx-chips fx-tabbar" role="tablist" aria-label="历史筛选">
        <button type="button" class="fx-chip ${filter === 'all' ? 'active' : ''}" role="tab" aria-selected="${filter === 'all'}" data-hist-filter="all">全部（${items.length}）</button>
        <button type="button" class="fx-chip ${filter === 'continue' ? 'active' : ''}" role="tab" aria-selected="${filter === 'continue'}" data-hist-filter="continue">继续观看（${cont.length}）</button>
        <button type="button" class="fx-chip ${filter === 'completed' ? 'active' : ''}" role="tab" aria-selected="${filter === 'completed'}" data-hist-filter="completed">已看完（${done}）</button>
      </div>
      <div class="fx-search-field">
        <input class="input" id="hist-q" type="search" value="${esc(queryRaw)}" placeholder="搜索影片、剧集或来源…" aria-label="搜索播放历史" enterkeyhint="search">
        <button type="button" class="btn small" id="hist-q-clear" ${queryRaw ? '' : 'hidden'}>清空</button>
      </div>
    </div>
    <div id="hist-results"></div>
  </main>`;
  const resultsEl = $('#hist-results');
  const paint = () => {
    if (!resultsEl) return;
    const q = String(S.histQuery || '').trim();
    const ql = q.toLowerCase();
    const view = items.filter((h) => {
      if (filter === 'completed' && !h.completed) return false;
      if (filter === 'continue' && !(cont || []).includes(h)) return false;
      return historyMatchesQuery(h, ql);
    });
    const showCont = filter === 'all' && !ql && cont.length > 0;
    const sectionTitle = filter === 'continue' ? '继续观看' : filter === 'completed' ? '已看完' : '观看记录';
    const emptyText = items.length
      ? `没有匹配${q ? `“${esc(q)}”` : ''}的观看记录`
      : '暂无观看记录，去首页搜片挑一部开始看吧。';
    resultsEl.innerHTML = `${showCont ? `<div class="section-head" style="margin-top:12px"><h2>继续观看</h2><span class="sub">${cont.length} 部 · 自动接上剧集与播放位置</span></div>
      <div class="row-scroll">${cont.map(cwCardHTML).join('')}</div>` : ''}
      <div class="section-head"><h2>${sectionTitle}</h2><span class="sub">${view.length} 条${q ? ` · 匹配“${esc(q)}”` : ''}</span></div>
      ${view.length ? `<div class="hist-list hist-cards">${view.map(histRowHTML).join('')}</div>` : `<div class="panel"><div class="empty">${emptyText}${items.length ? `<br><br><button type="button" class="btn small" id="hist-reset">重置筛选</button>` : '<br><br><a class="btn small primary" href="/#/">去首页找片</a>'}</div></div>`}`;
  };
  paint();
  const qInput = $('#hist-q'), qClear = $('#hist-q-clear');
  if (qInput) {
    qInput.oninput = () => {
      S.histQuery = qInput.value || '';
      if (qClear) qClear.hidden = !String(S.histQuery).trim();
      paint();
    };
  }
  if (qClear) qClear.onclick = () => {
    S.histQuery = '';
    if (qInput) { qInput.value = ''; qInput.focus(); }
    qClear.hidden = true;
    paint();
  };
  appEl.onclick = async (e) => {
    const filterBtn = e.target.closest('[data-hist-filter]');
    if (filterBtn) { S.histFilter = filterBtn.dataset.histFilter || 'all'; renderHistory(); return; }
    const reset = e.target.closest('#hist-reset');
    if (reset) { S.histFilter = 'all'; S.histQuery = ''; renderHistory(); return; }
    const del = e.target.closest('[data-del]');
    if (del) {
      e.stopPropagation();
      const id = del.dataset.del;
      const rec = S.history.find((h) => h.titleId === id);
      await deleteHistoryEntry(id, rec && rec.title);
      return;
    }
    const open = e.target.closest('[data-open]');
    if (open) openTitleFromCard(open.dataset.open);
  };
}

// ================= ADMIN =================
const EXAMPLE_SKILL = JSON.stringify({
  id: 'my-own-media',
  name: '我的自有片源',
  description: '示例：把你有权使用的直链或 NAS 本地文件组织成一个 Skill',
  type: 'catalog',
  items: [{
    id: 'my-video',
    title: '我的视频',
    year: 2026,
    description: '示例条目，请替换成你自己的内容。',
    license: '自有版权',
    tags: ['示例'],
    sources: [
      { label: 'NAS 本地 · 1080p', url: 'local:my-video-1080p.mp4', quality: '1080p', bitrateKbps: 5000 },
      { label: '自建 HLS 镜像', url: 'https://example.com/hls/master.m3u8', quality: 'auto', bitrateKbps: 5000 },
    ],
  }],
}, null, 2);

async function showAdmin() {
  closePlayerIfOpen();
  appEl.innerHTML = headerHTML('admin') + `<main class="wrap"><div class="loading">加载中…</div></main>`;
  window.scrollTo(0, 0);
  const seq = S._adminLoadSeq = (S._adminLoadSeq || 0) + 1;
  const [cfg, sk, health, aiUse, tasks, homeCfg] = await Promise.all([
    api('/api/ai/config'), api('/api/skills'), api('/api/health'),
    api('/api/ai/usage'), api('/api/tasks'), api('/api/home/config').catch(() => ({})),
  ]);
  if (!isAdminRoute() || seq !== S._adminLoadSeq) return;
  S.aiCfg = cfg && !cfg.error ? cfg : { baseUrl: '', model: '', hasKey: false, configured: false };
  S.skills = (sk && sk.skills) || [];
  S.health = health && !health.error ? health : {};
  S.aiUsage = aiUse && !aiUse.error ? aiUse : null;
  S.tasks = tasks && !tasks.error ? tasks : null;
  if (homeCfg && !homeCfg.error && Array.isArray(homeCfg.categories)) {
    S.hotCategoryOrder = homeCfg.categories;
    S._homeCfgLoaded = true;
  }
  S.xptxLoading = true;
  renderAdmin();
  api('/api/xptx/status').then((xp) => {
    if (!isAdminRoute() || seq !== S._adminLoadSeq) return;
    S.xptxLoading = false;
    S.xptx = xp && !xp.error ? xp : null;
    if (S.adminTab !== 'overview' && S.adminTab !== 'xptx') return;
    const ae = document.activeElement;
    const editing = ae && ae.closest && ae.closest('.admin-content input, .admin-content textarea, .admin-content select');
    if (!editing) renderAdmin();
  }).catch(() => { if (seq === S._adminLoadSeq) S.xptxLoading = false; });
}

function skillItemHTML(s) {
  const isXp = s.type === 'xptx';
  const detail = isXp
    ? `XPTX 资源 · ${s.siteCount || 0} 个站点${s.adsSiteCount ? `（含广告 ${s.adsSiteCount}）` : ''}${s.adultSiteCount ? `（成人 ${s.adultSiteCount}）` : ''}${s.includeAdult ? ' · 允许成人源' : ''}${s.disabled ? ' · 已禁用' : ''}${s.timeoutSec ? ' · 超时 ' + s.timeoutSec + 's' : ''}`
    : `${s.itemCount} 部 / ${s.sourceCount} 个源`;
  return `<div class="skill-item">
    <div class="skill-main">
      <div class="skill-name">${esc(s.name)} ${s.error ? '<span class="tag bad">加载异常</span>' : ''}${isXp ? `<span class="tag hls">XPTX</span>` : ''}</div>
      <div class="skill-sub">${esc(s.id)} · ${esc(s.type || 'catalog')} · ${detail} · ${esc(s.file || '')}</div>
      ${s.error ? `<div class="skill-sub" style="color:var(--danger)">${esc(s.error)}</div>` : ''}
    </div>
    <button class="btn small danger" data-skill-del="${esc(s.id)}">删除</button>
  </div>`;
}

function xptxPanelHTML() {
  const x = S.xptx;
  if (!x) {
    if (S.xptxLoading) return `<section class="panel" style="margin-top:0"><h3>XPTX 搜片对比</h3><div class="loading"><span class="spinner"></span> 正在检测 JS 运行时与源站状态…</div></section>`;
    return `<section class="panel" style="margin-top:0"><h3>XPTX 搜片对比</h3><div class="empty" style="padding:12px 0">无法读取 XPTX 状态</div></section>`;
  }
  const list = x.skills || [];
  const rows = list.length ? list.map((s) => `<div class="xptx-item">
      <div class="xptx-main">
        <div class="skill-name">${esc(s.name)} ${s.disabled ? '<span class="tag bad">已禁用</span>' : '<span class="tag ok">启用中</span>'}${s.includeAdult ? '<span class="tag bad">含成人源</span>' : ''}</div>
        <div class="skill-sub">${esc(s.id)} · ${s.siteCount} 站（CMS ${s.cms} / JS ${s.js}${s.adsSiteCount ? `，含广告 ${s.adsSiteCount}` : ''}${s.adultSiteCount ? `，成人 ${s.adultSiteCount}` : ''}）· 当前生效 ${s.activeCount} 站</div>
        <div class="skill-sub" style="word-break:break-all">${esc(s.url || '')}</div>
        <div class="xptx-ctl">
          <label class="xptx-check"><input type="checkbox" data-xp-adult="${esc(s.id)}" ${s.includeAdult ? 'checked' : ''}> 允许成人源</label>
          <label class="xptx-check">超时 <select data-xp-timeout="${esc(s.id)}">${[5, 8, 12, 20, 30, 45].map((n) => `<option value="${n}" ${((s.timeoutSec || 12) === n) ? 'selected' : ''}>${n}s</option>`).join('')}</select></label>
          <button class="btn small" data-xp-toggle="${esc(s.id)}" data-xp-disabled="${s.disabled ? '1' : '0'}">${s.disabled ? '启用' : '禁用'}</button>
        </div>
      </div>
    </div>`).join('') : '<div class="empty" style="padding:12px 0">尚未配置 XPTX 资源</div>';
  const idv = 'xptx-' + Math.random().toString(36).slice(2, 6);
  return `<section class="panel" style="margin-top:0">
    <h3>XPTX 搜片对比</h3>
    <div class="kv"><span>JS 运行时（Node.js）</span><span><span class="tag ${x.jsRuntime ? 'ok' : 'bad'}">${x.jsRuntime ? '可用' : '不可用'}</span>${x.nodePath ? ' <code>' + esc(x.nodePath) + '</code>' : ''}</span></div>
    <div class="kv"><span>可搜片源站</span><span>${x.activeSites} 个生效 · 成人站 ${x.adultSites} 个（默认过滤）</span></div>
    <div id="xptx-list" style="margin-top:10px">${rows}</div>
    <div class="xptx-add">
      <div class="xptx-add-title">添加 / 更新 XPTX 资源</div>
      <div class="xptx-grid">
        <div class="field" style="margin:0"><label for="xp-id">Skill ID</label><input class="input" id="xp-id" placeholder="如 xptx-vod" autocomplete="off"></div>
        <div class="field" style="margin:0"><label for="xp-name">名称</label><input class="input" id="xp-name" placeholder="如 XPTX VOD 源" autocomplete="off"></div>
        <div class="field" style="margin:0;grid-column:1/-1"><label for="xp-url">资源 JSON 地址（XPTX 格式，含 sites 数组）</label><input class="input" id="xp-url" placeholder="https://.../XPTV.json" autocomplete="off"></div>
        <div class="field" style="margin:0"><label for="xp-timeout">超时（秒）</label><input class="input" id="xp-timeout" type="number" min="3" max="60" value="12"></div>
        <div class="field" style="margin:0;display:flex;align-items:flex-end"><label class="xptx-check" style="padding-bottom:10px"><input type="checkbox" id="xp-adult"> 允许成人源（默认过滤）</label></div>
      </div>
      <div class="row-btns"><button class="btn primary" id="xp-save">保存并加载</button></div>
    </div>
    <div class="help">
      XPTX 资源 JSON 内含 <code>sites</code> 数组：<code>type 1</code> 为 macCMS JSON API（直连检索与解析）；<code>type 3</code> 为 <code>csp_*</code> JS 扩展（由内置 Node.js 运行器沙箱执行 search / getTracks / getPlayinfo）。<br>
      成人源默认过滤，仅在对应 Skill 勾选「允许成人源」后参与检索；每个 Skill 可单独禁用或调整超时。首页搜索会并行检索并缓存结果，近期连续失败的站点会短暂跳过以加快速度。<br>
      示例：<code>xptx-vod</code> → <code>…/XPTV/main/VOD/XPTV.json</code>；<code>xptx-cms</code> → <code>…/XPTV/main/CMS/XPTV.json</code>；<code>xptx-biu</code> → <code>…/Yswag/xptv-extensions/…/subs/biu.json</code>。
    </div>
  </section>`;
}

function aiUsagePanelHTML() {
  const box = S.aiUsage;
  const u = (box && box.usage) || {};
  const byModel = Object.entries(u.byModel || {}).sort((a, b) => (b[1].totalTokens || 0) - (a[1].totalTokens || 0));
  const recent = u.recent || [];
  return `<section class="panel" style="margin-top:0">
    <h3>AI Token 统计</h3>
    <div class="token-grid">
      <div class="token-card"><span>累计调用</span><b>${fmtNum(u.calls || 0)}</b><small>次</small></div>
      <div class="token-card"><span>输入 Tokens</span><b>${fmtNum(u.promptTokens || 0)}</b></div>
      <div class="token-card"><span>输出 Tokens</span><b>${fmtNum(u.completionTokens || 0)}</b></div>
      <div class="token-card"><span>合计 Tokens</span><b>${fmtNum(u.totalTokens || 0)}</b></div>
    </div>
    ${u.lastAt ? `<div class="kv" style="margin-top:10px"><span>最近调用</span><span>${esc(fmtDate(u.lastAt))}</span></div>` : ''}
    ${u.cachedTokens ? `<div class="kv"><span>命中缓存 Tokens</span><span>${fmtNum(u.cachedTokens)}</span></div>` : ''}
    ${byModel.length ? `<div class="token-models">${byModel.map(([name, m]) => `<div class="kv"><span>${esc(name)}</span><span>${fmtNum(m.calls)} 次 · ${fmtNum(m.totalTokens)} tokens（入 ${fmtNum(m.promptTokens)} / 出 ${fmtNum(m.completionTokens)}）</span></div>`).join('')}</div>` : '<div class="empty" style="padding:10px 0">还没有 Token 记录，调用 AI 推荐、AI 看点或测试连接后会出现。</div>'}
    ${recent.length ? `<details class="token-recent"><summary>最近调用记录（${recent.length}）</summary><div class="token-log">${recent.slice(0, 20).map((r) => `<div class="token-log-row">
      <span class="tag ${r.ok ? 'ok' : 'bad'}">${esc(r.kind || 'call')}</span>
      <span>${esc(fmtDate(r.at))}</span>
      <span>${esc(r.model || '')}</span>
      <span>${fmtNum(r.totalTokens)} tok</span>
      <span>${r.ms} ms</span>
      ${r.ok ? '' : `<span style="color:var(--danger)">${esc(r.error || '失败')}</span>`}
    </div>`).join('')}</div></details>` : ''}
  </section>`;
}

const ADMIN_TABS = [
  { id: 'overview', label: '概览', desc: '系统状态与入口' },
  { id: 'home', label: '首页分类', desc: '分类展开与排序' },
  { id: 'xptx', label: '资源与源站', desc: 'XPTX 搜片对比源' },
  { id: 'skills', label: '资源 Skills', desc: '自定义资源与片源' },
  { id: 'ai', label: 'AI 模型', desc: '接口与模型配置' },
  { id: 'usage', label: 'Token 统计', desc: 'AI 调用统计与近期记录' },
  { id: 'tasks', label: '定时任务', desc: '自动维护与保留天数' },
  { id: 'playback', label: '播放设置', desc: '自动全屏与多集连播' },
  { id: 'reading', label: '字体与阅读', desc: '字体、字号与 iPad 排版' },
];

function overviewPanelHTML() {
  const h = S.health || {};
  const x = S.xptx || {};
  const skills = S.skills || [];
  const tc = S.tasks && S.tasks.config;
  const enabledTasks = tc ? (tc.items || []).filter((i) => i.enabled).length : 0;
  const cfg = S.aiCfg || {};
  return `<section class="panel" style="margin-top:0">
    <h3>概览</h3>
    <div class="ov-grid">
      <div class="ov-card"><span>影片数量</span><b>${fmtNum(h.titles || 0)}</b><small>部</small></div>
      <div class="ov-card"><span>播放资源</span><b>${fmtNum(h.sources || 0)}</b><small>个</small></div>
      <div class="ov-card"><span>资源 Skills</span><b>${fmtNum(skills.length)}</b><small>个</small></div>
      <div class="ov-card"><span>XPTX 生效站点</span><b>${S.xptxLoading && !S.xptx ? '检测中…' : fmtNum(x.activeSites || 0)}</b><small>${S.xptxLoading && !S.xptx ? '后台检测中' : '站'}</small></div>
      <div class="ov-card"><span>AI 模型</span><b class="${cfg.configured ? 'ov-ok' : ''}">${cfg.configured ? '已配置' : '未配置'}</b><small>${esc(cfg.model || '—')}</small></div>
      <div class="ov-card"><span>定时任务</span><b>${tc ? (tc.enabled ? enabledTasks + ' 项启用' : '已关闭') : '—'}</b><small>${tc && tc.enabled ? '后台每 15 秒检查' : '可在左侧开启'}</small></div>
    </div>
    <div class="ov-jump">
      <button class="btn small" data-admin-tab="tasks">配置定时任务</button>
      <button class="btn small" data-admin-tab="playback">播放设置</button>
      <button class="btn small" data-admin-tab="reading">字体与阅读</button>
      <button class="btn small" data-admin-tab="xptx">管理源站</button>
      <button class="btn small" data-admin-tab="ai">AI 模型</button>
    </div>
  </section>
  <section class="panel" id="pwa-panel">
    <h3>安装 App（PWA）</h3>
    <div class="kv"><span>当前运行方式</span><span data-pwa-mode>浏览器标签页</span></div>
    <div class="kv"><span>设备 / 浏览器</span><span data-pwa-platform>检测中…</span></div>
    <div class="kv"><span>连接安全</span><span data-pwa-secure>检测中…</span></div>
    <div class="kv"><span>离线外壳</span><span data-pwa-offline>检测中…</span></div>
    <p class="help" data-pwa-help>安装后可像原生 App 一样从主屏幕或桌面独立窗口启动；HTTPS 下支持离线缓存界面外壳。</p>
    <div class="row-btns">
      <button type="button" class="btn primary" data-pwa-install data-pwa-panel-btn><span data-pwa-action-label>安装 QQTV</span></button>
    </div>
    <div class="help">数据仍保存在 NAS；离线外壳仅缓存页面、脚本与图标，播放与搜索需要连接 NAS。iPhone / iPad 可用 Safari「添加到主屏幕」；安卓与桌面浏览器的可安装 PWA 与离线缓存需要 HTTPS。</div>
  </section>
  <section class="panel">
    <h3>系统信息</h3>
    <div class="kv"><span>版本</span><span>QQTV ${esc(h.version || '')}</span></div>
    <div class="kv"><span>观看入口（内网）</span><code>${esc(location.origin)}/</code></div>
    <div class="kv"><span>设置页</span><code>${esc(location.origin)}/admin</code></div>
    <div class="kv"><span>JS 运行时（Node.js）</span><span><span class="tag ${x.jsRuntime ? 'ok' : 'bad'}">${x.jsRuntime ? '可用' : '不可用'}</span>${x.nodePath ? ' <code>' + esc(x.nodePath) + '</code>' : ''}</span></div>
    <div class="kv"><span>XPTX 源站</span><span>${S.xptxLoading && !S.xptx ? '检测中…' : `${x.activeSites || 0} 个生效${x.adultSites ? ` · 成人站 ${x.adultSites} 个（默认过滤）` : ''}`}</span></div>
    <div class="help">左侧切换分页进行配置。iPad 用 Safari 打开观看入口即可播放（原生 HLS）；可点上方「安装 App」把 QQTV 添加到主屏幕或桌面，HTTPS 下自动启用离线外壳。</div>
  </section>`;
}

function skillsPanelHTML() {
  const skills = S.skills || [];
  return `<section class="panel" style="margin-top:0">
    <h3>资源 Skills</h3>
    <div id="skill-list">${skills.length ? skills.map(skillItemHTML).join('') : '<div class="empty" style="padding:18px 0">暂无 Skill</div>'}</div>
    <div class="field" style="margin-top:14px"><label for="skill-json">新增 / 更新 Skill（JSON）</label><textarea class="input" id="skill-json" spellcheck="false" placeholder="粘贴 Skill JSON…"></textarea></div>
    <div class="row-btns">
      <button class="btn primary" id="skill-save">保存并加载 Skill</button>
      <button class="btn" id="skill-reload">重新加载全部</button>
      <button class="btn small" id="skill-example" style="align-self:center">填入示例</button>
    </div>
    <div class="help">
      一个 Skill 描述一类资源来源，保存在 NAS 的 <code>skills/</code> 目录。<code>type</code> 支持：<br>
      <code>catalog</code>：在 <code>items</code> 中列出影片与多个候选源（<code>url</code> 为 http(s) 直链 / HLS，或 <code>local:文件名</code> 指向 NAS <code>media/</code> 目录）；<br>
      <code>m3u</code>：用 <code>playlist</code> 指向你有权使用的 m3u 播放列表；<br>
      <code>directory</code>：用 <code>path</code>（如 <code>local:library</code>）扫描 <code>media/</code> 下的 mp4 / mov / m3u8 文件。<br>
      <code>xptx</code>：用 <code>url</code> 指向 XPTX 资源 JSON（<code>sites</code> 数组，macCMS / JS 扩展），可选 <code>includeAdult</code>、<code>timeoutSec</code>、<code>disabled</code>，用于首页「搜片对比」。<br>
      同一影片配置多个源后，播放页会在当前网络下自动做播放对比（首字延迟、吞吐与稳定性）。
    </div>
  </section>`;
}

function aiPanelHTML() {
  return `<section class="panel" style="margin-top:0">
    <h3>AI 模型</h3>
    <div class="field"><label for="ai-base">Base URL（OpenAI 兼容接口）</label><input class="input" id="ai-base" type="url" inputmode="url" autocomplete="off" autocapitalize="off" spellcheck="false" placeholder="https://api.deepseek.com/v1"></div>
    <div class="field"><label for="ai-key">API Key</label><input class="input" id="ai-key" type="password" autocomplete="off" autocapitalize="off" spellcheck="false" placeholder="API Key"></div>
    <div class="field"><label for="ai-model">模型名称</label><input class="input" id="ai-model" autocomplete="off" autocapitalize="off" spellcheck="false" placeholder="deepseek-chat"></div>
    <div class="row-btns">
      <button class="btn primary" id="ai-save">保存配置</button>
      <button class="btn" id="ai-test">测试连接</button>
      <button class="btn small" id="ai-clear-key" style="align-self:center">清除 Key</button>
    </div>
    <div class="status-box" id="ai-status" style="display:none"></div>
    <div class="help">
      支持任何 OpenAI 兼容的 <code>/chat/completions</code> 接口：<br>
      DeepSeek：<code>https://api.deepseek.com/v1</code>，模型 <code>deepseek-chat</code><br>
      通义千问：<code>https://dashscope.aliyuncs.com/compatible-mode/v1</code>，模型 <code>qwen-plus</code><br>
      OpenAI / OpenRouter 同理；本地 Ollama：<code>http://主机IP:11434/v1</code>，模型如 <code>qwen2.5:7b</code>，Key 可留空。<br>
      AI 用于：详情页「AI 看点」「AI 相似推荐」与播放对比后的选源建议；每次调用的 Token 用量会自动累计统计。
    </div>
  </section>`;
}

function playbackPanelHTML() {
  const p = getPrefs();
  return `<section class="panel" style="margin-top:0">
    <h3>播放设置</h3>
    <label class="pref-row"><div><b>自动选源策略</b><span>画质优先：在测速可用且带宽有余量的资源中优先较高画质；不够流畅时回退。流畅优先：按网络综合分选择。画质标注不是实测分辨率。</span></div><select id="pref-source-strategy" aria-label="自动选源策略"><option value="quality" ${sourceStrategy() === 'quality' ? 'selected' : ''}>画质优先</option><option value="smooth" ${sourceStrategy() === 'smooth' ? 'selected' : ''}>流畅优先</option></select></label>
    <label class="pref-row"><div><b>画质偏好</b><span>在此浏览器记忆；换集、换源继续沿用。HLS 根据清单和带宽自动降档，也可在播放器手动固定档位；MP4/本地视频需选择不同资源。原生 HLS 由浏览器控制画质。</span></div><select id="pref-quality" aria-label="画质偏好">${qualityPreferenceOptions(qualityPreference())}</select></label>
    <label class="pref-row"><div><b>HLS 播放引擎</b><span>自动：浏览器支持 MSE 时优先 hls.js（缓冲与画质控制更准确），不支持时回退原生 HLS；MSE：强制 hls.js（不可用时回退原生）；强制原生：不支持时明确报错，不会偷偷切换。修改后下次打开播放生效。</span></div><select id="pref-hls-engine" aria-label="HLS 播放引擎">${hlsEngineOptions(hlsEngine())}</select></label>
    <label class="pref-row"><div><b>播放自动全屏</b><span>开始播放后自动进入全屏：iPad / iPhone 使用原生视频全屏，桌面浏览器使用页面全屏。若浏览器因手势限制拒绝，可点播放器右上角「全屏」按钮。</span></div><input type="checkbox" id="pref-autofs" ${p.autoFs !== false ? 'checked' : ''}></label>
    <label class="pref-row"><div><b>多集自动连播</b><span>当前集播放完毕后自动切换到下一集；最后一集播完会提示已播放完毕。播放器右上角「选集」面板默认倒序（最新一集在前），可切换正序。</span></div><input type="checkbox" id="pref-autonext" ${p.autoNext !== false ? 'checked' : ''}></label>
    <label class="pref-row"><div><b>智能跳过片头</b><span>记住本剧片头长度后，每集开始播放自动跳到正片；换源、切集自动沿用。开启后也可在播放页点「跳过」查看或手动填写本剧片头秒数。</span></div><input type="checkbox" id="pref-skipintro" ${p.skipIntro !== false ? 'checked' : ''}></label>
    <label class="pref-row"><div><b>智能跳过片尾</b><span>播放到片尾部分时自动跳过：有下一集且开启自动连播时直接进入下一集，否则跳到结尾并记为已看完。片尾长度会在手动快进片尾时智能识别并提示记住。</span></div><input type="checkbox" id="pref-skipoutro" ${p.skipOutro !== false ? 'checked' : ''}></label>
    <div class="help">
      多集剧集规则：没有观看记录时默认播放<strong>最新一集</strong>；有观看记录时自动接上上次的剧集与播放进度；切换源时严格匹配同一集，缺集或标签有歧义的资源不自动使用，并保持播放位置。观看进度会随播放自动保存，可在「播放历史」中查看与管理。<br>
      智能跳过规则：片头/片尾长度按「本剧」记忆在服务端，同一设备下次观看、切换剧集或换源都会继续生效；在开头或片尾手动快进一次会提示记住，连续两集跳过同一长度会自动记住。
    </div>
  </section>`;
}

function readingPanelHTML() {
  const family = fontFamily(), size = fontSize();
  const presets = [['小', 14], ['标准', 16], ['舒适', 18], ['大', 20], ['特大', 22], ['超大', 24]];
  return `<section class="panel" style="margin-top:0">
    <h3>字体与阅读</h3>
    <p class="help">在此浏览器记忆，作用于全站界面与简介、看点、帮助等阅读文本；播放器画面与字幕不受影响。iPad 建议「宋体 / 衬线」搭配 18–20px，长文更接近纸质书排版。</p>
    <div class="reader-controls">
      <div class="field"><label for="pref-font-family">界面与阅读字体</label><select id="pref-font-family" aria-label="界面与阅读字体">${fontFamilyOptions(family)}</select></div>
      <div class="field">
        <label for="pref-font-size">字号大小</label>
        <div class="reader-size-row">
          <button type="button" class="btn small" id="pref-font-dec" aria-label="减小字号">A−</button>
          <input type="range" id="pref-font-size" min="${FONT_SIZE_MIN}" max="${FONT_SIZE_MAX}" step="1" value="${size}" aria-label="字号大小">
          <output id="pref-font-size-val" for="pref-font-size">${size}px</output>
          <button type="button" class="btn small" id="pref-font-inc" aria-label="增大字号">A+</button>
        </div>
        <div class="reader-presets" role="group" aria-label="常用字号">
          ${presets.map(([label, px]) => `<button type="button" class="btn small ${px === size ? 'active' : ''}" data-font-size-preset="${px}" aria-pressed="${px === size ? 'true' : 'false'}">${label} ${px}</button>`).join('')}
        </div>
        <div class="reader-size-note">可调范围 ${FONT_SIZE_MIN}–${FONT_SIZE_MAX}px，<span id="pref-reading-current">当前：${esc(fontFamilyLabel(family))} · ${size}px</span></div>
      </div>
    </div>
    <div class="reader-preview" id="pref-reading-preview" aria-label="阅读排版预览">
      <div class="reader-preview-kicker">阅读预览</div>
      <h4>夜晚的屏幕，也该有舒服的字</h4>
      <p class="desc">好的排版会让长简介、剧集说明和观看记录读起来更轻松：合适的字距、行高与每行长度，能减少 iPad 横屏和竖屏阅读时的视觉疲劳。拖动上方滑块或点击预设即可实时预览。</p>
      <div class="help">此设置仅保存在当前浏览器；更换设备或清理站点数据后恢复默认（系统字体 · 16px）。</div>
    </div>
    <div class="row-btns">
      <button type="button" class="btn" id="pref-reading-reset">恢复默认字体与字号</button>
    </div>
  </section>`;
}

function taskNextText(it) {
  if (!it.enabled) return '已停用';
  if (!it.lastRunAt) return '等待首次运行';
  const last = new Date(it.lastRunAt).getTime();
  if (!isFinite(last)) return '等待首次运行';
  const next = last + (Number(it.intervalMin) || 60) * 60000;
  const diff = next - Date.now();
  if (diff <= 0) return '即将运行';
  const mins = Math.round(diff / 60000);
  if (mins < 60) return `约 ${Math.max(1, mins)} 分钟后运行`;
  return `约 ${Math.round(mins / 60)} 小时后运行`;
}

function tasksPanelHTML() {
  const tv = S.tasks;
  if (!tv || !tv.config) return `<section class="panel" style="margin-top:0"><h3>定时任务</h3><div class="empty" style="padding:16px 0">无法读取定时任务配置</div></section>`;
  const c = tv.config;
  const running = tv.running || [];
  const items = (c.items || []).map((it) => {
    const isRun = running.indexOf(it.id) >= 0;
    return `<div class="task-item ${it.enabled ? '' : 'off'}">
      <label class="task-check" title="启用 / 停用"><input type="checkbox" data-task-en="${esc(it.id)}" ${it.enabled ? 'checked' : ''}></label>
      <div class="task-main">
        <div class="task-name">${esc(it.name)} ${isRun ? '<span class="tag rec">执行中…</span>' : ''} ${it.runs ? `<span class="tag">已运行 ${it.runs} 次</span>` : ''}</div>
        <div class="task-desc">${esc(it.description || '')}</div>
        <div class="task-last">${it.lastRunAt ? `${esc(fmtRel(it.lastRunAt))}（${esc(fmtDate(it.lastRunAt))}） · <span class="tag ${it.lastOk ? 'ok' : 'bad'}">${it.lastOk ? '成功' : '失败'}</span> ${esc(it.lastMessage || '')}` : '尚未运行'}</div>
      </div>
      <div class="task-actions">
        <label class="task-int">每 <input class="input" type="number" min="1" max="10080" step="1" data-task-int="${esc(it.id)}" value="${Number(it.intervalMin) || 60}"> 分钟</label>
        <div class="task-next">${esc(taskNextText(it))}</div>
        <button class="btn small" data-task-run="${esc(it.id)}" ${isRun ? 'disabled' : ''}>立即执行</button>
      </div>
    </div>`;
  }).join('');
  return `<section class="panel" style="margin-top:0">
    <h3>定时任务</h3>
    <p class="task-intro">后台每 15 秒检查一次到期任务并自动执行，最近一次结果会记录在下方。</p>
    <label class="pref-row"><div><b>启用定时任务调度</b><span>关闭后所有定时任务暂停，仍可手动点「立即执行」。</span></div><input type="checkbox" id="task-enabled" ${c.enabled ? 'checked' : ''}></label>
    <div class="task-params">
      <div class="field"><label for="task-dyn-days">聚合影片保留天数（0 = 不自动清理）</label><input class="input" id="task-dyn-days" type="number" min="0" max="3650" value="${Number(c.cleanDynamicDays) || 0}"></div>
      <div class="field"><label for="task-hist-days">观看历史保留天数（0 = 不自动清理）</label><input class="input" id="task-hist-days" type="number" min="0" max="3650" value="${Number(c.cleanHistoryDays) || 0}"></div>
    </div>
    <div class="task-list">${items}</div>
    <div class="row-btns">
      <button class="btn primary" id="task-save">保存定时任务</button>
      <button class="btn" id="task-run-enabled">立即执行全部已启用任务</button>
    </div>
    <div class="help">清理类任务只删除超过保留天数的数据；「聚合影片」为首页搜片对比动态生成，清理后重新搜索即可再次生成。修改天数或间隔后记得点击「保存定时任务」。</div>
  </section>`;
}

function homePanelHTML() {
  const order = hotCategoryOrder();
  const rows = order.map((cat, i) => `<div class="home-order-row" data-home-order-row="${esc(cat)}">
      <span class="home-order-no">${i + 1}</span>
      <span class="home-order-name">${esc(cat)}</span>
      <span class="home-order-actions">
        <button type="button" class="btn small" data-home-order-up="${esc(cat)}" ${i === 0 ? 'disabled' : ''} aria-label="上移 ${esc(cat)}">上移</button>
        <button type="button" class="btn small" data-home-order-down="${esc(cat)}" ${i === order.length - 1 ? 'disabled' : ''} aria-label="下移 ${esc(cat)}">下移</button>
      </span>
    </div>`).join('');
  return `<section class="panel" style="margin-top:0">
    <h3>首页分类</h3>
    <p class="help" style="margin-top:0">首页热播下方会展开全部热播分类，不收起、不隐藏。可在这里调整分类展示顺序，保存后对所有设备生效。</p>
    <div class="home-order-list" id="home-order-list">${rows}</div>
    <div class="row-btns">
      <button type="button" class="btn primary" id="home-order-save">保存分类排序</button>
      <button type="button" class="btn" id="home-order-reset">恢复默认顺序</button>
    </div>
    <div class="status-box" id="home-order-status" style="display:none"></div>
  </section>`;
}

// Public base-panel resolver shared by the feature pack; keep renderAdmin's entry point.
function baseAdminPanelHTML(tab) {
  if (tab === 'overview') return overviewPanelHTML();
  if (tab === 'home') return homePanelHTML();
  if (tab === 'xptx') return xptxPanelHTML();
  if (tab === 'skills') return skillsPanelHTML();
  if (tab === 'ai') return aiPanelHTML();
  if (tab === 'usage') return aiUsagePanelHTML();
  if (tab === 'tasks') return tasksPanelHTML();
  if (tab === 'playback') return playbackPanelHTML();
  if (tab === 'reading') return readingPanelHTML();
  return '';
}

function adminMobileNavHTML(tab, tabDef) {
  const options = ADMIN_TABS.map((t) => `<option value="${esc(t.id)}" ${t.id === tab ? 'selected' : ''}>${esc(t.label)}</option>`).join('');
  return `<div class="admin-mobile-nav">
    <label for="admin-tab-select">设置分页</label>
    <select id="admin-tab-select" class="input admin-nav-select" aria-label="设置分页">${options}</select>
    <div class="admin-mobile-hint"><b>${esc(tabDef.label)}</b><span>${esc(tabDef.desc)}</span></div>
  </div>`;
}

function renderAdmin() {
  const tab = ADMIN_TABS.some((t) => t.id === S.adminTab) ? S.adminTab : 'overview';
  S.adminTab = tab;
  const content = baseAdminPanelHTML(tab);
  const tabDef = ADMIN_TABS.find((t) => t.id === tab) || ADMIN_TABS[0];
  const side = ADMIN_TABS.map((t) => `<button type="button" class="admin-nav-item ${t.id === tab ? 'active' : ''}" role="tab" aria-selected="${t.id === tab}" data-admin-tab="${t.id}"><span class="admin-nav-label">${esc(t.label)}</span><small>${esc(t.desc)}</small></button>`).join('');
  appEl.innerHTML = headerHTML('admin') + `<main class="wrap">
    <div class="hero admin-hero" style="padding-bottom:2px"><h1>设置</h1><p><b>${esc(tabDef.label)}</b> · ${esc(tabDef.desc)}。仅接入你有权使用的内容源。</p></div>
    <div class="admin-layout">
      <aside class="admin-side">${adminMobileNavHTML(tab, tabDef)}<nav class="admin-nav" role="tablist" aria-label="设置分页">${side}</nav></aside>
      <div class="admin-content" role="tabpanel" aria-label="${esc(tabDef.label)}">${content}</div>
    </div>
  </main>`;
  bindAdmin();
}

function bindAdmin() {
  scrollActiveNavToCenter();
  const allTabButtons = [...appEl.querySelectorAll('[data-admin-tab]')];
  allTabButtons.forEach((btn) => {
    btn.onclick = () => {
      S.adminTab = btn.dataset.adminTab;
      renderAdmin();
      window.scrollTo(0, 0);
    };
  });
  const tabSelect = appEl.querySelector('.admin-nav-select');
  if (tabSelect) {
    tabSelect.onchange = () => {
      const next = ADMIN_TABS.some((t) => t.id === tabSelect.value) ? tabSelect.value : 'overview';
      S.adminTab = next;
      renderAdmin();
      window.scrollTo(0, 0);
    };
  }
  const tabButtons = allTabButtons.filter((btn) => btn.closest && btn.closest('.admin-nav'));
  tabButtons.forEach((btn, index) => {
    btn.onkeydown = (e) => {
      if (!['ArrowDown', 'ArrowRight', 'ArrowUp', 'ArrowLeft', 'Home', 'End'].includes(e.key)) return;
      e.preventDefault();
      let next = index;
      if (e.key === 'ArrowDown' || e.key === 'ArrowRight') next = (index + 1) % tabButtons.length;
      else if (e.key === 'ArrowUp' || e.key === 'ArrowLeft') next = (index - 1 + tabButtons.length) % tabButtons.length;
      else if (e.key === 'Home') next = 0;
      else if (e.key === 'End') next = tabButtons.length - 1;
      tabButtons[next]?.focus();
    };
  });

  // ---- AI 模型 ----
  const base = $('#ai-base'), key = $('#ai-key'), model = $('#ai-model'), status = $('#ai-status');
  if (base && key && model) {
    const cfg = S.aiCfg || {};
    base.value = cfg.baseUrl || '';
    model.value = cfg.model || '';
    const keyPlaceholder = () => {
      key.placeholder = S.aiCfg && S.aiCfg.hasKey ? '已保存 ' + (S.aiCfg.keyHint || '') + '（留空表示不修改）' : 'API Key（本地 Ollama 可留空）';
    };
    keyPlaceholder();
    const showBox = (text, cls) => { if (!status) return; status.style.display = 'block'; status.className = 'status-box ' + (cls || ''); status.textContent = text; };
    if (cfg.lastTest) showBox((cfg.lastTestOk ? '上次测试成功：' : '上次测试失败：') + cfg.lastTest, cfg.lastTestOk ? 'ok' : 'bad');
    else if (cfg.configured) showBox('已保存配置，尚未测试。', 'pending');
    else showBox('尚未配置 AI 模型。配置并保存后，AI 看点、AI 推荐与选源建议会启用。', 'pending');

    const saveBtn = $('#ai-save');
    if (saveBtn) saveBtn.onclick = async () => {
      saveBtn.disabled = true;
      const body = { baseUrl: base.value.trim(), model: model.value.trim() };
      if (key.value.trim()) body.apiKey = key.value.trim();
      const res = await api('/api/ai/config', { method: 'POST', body });
      saveBtn.disabled = false;
      if (res.error) { showBox(res.error, 'bad'); return; }
      S.aiCfg = res;
      key.value = '';
      keyPlaceholder();
      showBox(res.configured ? '配置已保存。点击「测试连接」验证接口是否可用。' : '已保存，但 Base URL 或模型名为空，AI 尚未启用。', res.configured ? 'pending' : 'bad');
    };
    const clearBtn = $('#ai-clear-key');
    if (clearBtn) clearBtn.onclick = async () => {
      const res = await api('/api/ai/config', { method: 'POST', body: { baseUrl: base.value.trim(), model: model.value.trim(), clearKey: true } });
      if (res.error) { showBox(res.error, 'bad'); return; }
      S.aiCfg = res;
      key.value = '';
      keyPlaceholder();
      showBox('已清除 API Key（适用于本地 Ollama 等无需鉴权的接口）。', 'pending');
    };
    const testBtn = $('#ai-test');
    if (testBtn) testBtn.onclick = async () => {
      testBtn.disabled = true;
      showBox('正在测试连接…', 'pending');
      const res = await api('/api/ai/test', { method: 'POST', body: {} });
      testBtn.disabled = false;
      if (res.ok) showBox('测试成功：' + res.message, 'ok');
      else showBox('测试失败：' + (res.error || '未知错误'), 'bad');
    };
  }

  // ---- 资源 Skills ----
  const skillSave = $('#skill-save');
  if (skillSave) skillSave.onclick = async () => {
    const raw = $('#skill-json').value.trim();
    if (!raw) { toast('请先粘贴 Skill JSON'); return; }
    try { JSON.parse(raw); } catch (e) { toast('JSON 格式错误：' + e.message); return; }
    const res = await api('/api/skills', { method: 'POST', body: raw });
    if (res.error) { toast('保存失败：' + res.error); return; }
    toast('Skill 已保存并加载');
    showAdmin();
  };
  const skillReload = $('#skill-reload');
  if (skillReload) skillReload.onclick = async () => {
    const res = await api('/api/skills/reload', { method: 'POST', body: {} });
    if (res.error) { toast('加载失败：' + res.error); return; }
    toast('已重新加载 Skills');
    showAdmin();
  };
  const skillExample = $('#skill-example');
  if (skillExample) skillExample.onclick = () => { const el = $('#skill-json'); if (el) el.value = EXAMPLE_SKILL; };

  // ---- XPTX 源站 ----
  const xpConfig = async (id, patch, okMsg) => {
    const res = await api('/api/xptx/config', { method: 'POST', body: Object.assign({ id }, patch) });
    if (res.error) { toast('操作失败：' + res.error); return false; }
    toast(okMsg || '已更新');
    showAdmin();
    return true;
  };
  const xpSave = $('#xp-save');
  if (xpSave) xpSave.onclick = async () => {
    const id = $('#xp-id').value.trim(), name = $('#xp-name').value.trim(), u = $('#xp-url').value.trim();
    if (!/^[a-z0-9][a-z0-9-]{1,40}$/.test(id)) { toast('Skill ID 只允许小写字母、数字、连字符，长度 2-41'); return; }
    if (!name) { toast('请填写名称'); return; }
    if (!/^https?:\/\//i.test(u)) { toast('请填写 http(s) 资源地址'); return; }
    const body = { id, name, type: 'xptx', description: 'XPTX 搜片对比资源', url: u, timeoutSec: Math.max(3, Math.min(60, Number($('#xp-timeout').value) || 12)) };
    if ($('#xp-adult').checked) body.includeAdult = true;
    xpSave.disabled = true;
    const res = await api('/api/skills', { method: 'POST', body });
    xpSave.disabled = false;
    if (res.error) { toast('保存失败：' + res.error, 4000); return; }
    toast('已保存 XPTX 资源：' + name);
    showAdmin();
  };

  // ---- 播放偏好 ----
  const pstrategy = $('#pref-source-strategy'), pquality = $('#pref-quality'), phls = $('#pref-hls-engine');
  if (pstrategy) pstrategy.onchange = () => { setPref('sourceStrategy', pstrategy.value); S.compare = null; toast('已记忆自动选源策略'); };
  if (pquality) pquality.onchange = () => { setPref('qualityPreference', pquality.value); S.compare = null; toast('已记忆画质偏好'); };
  if (phls) phls.onchange = () => { setPref('hlsEngine', phls.value); toast('已记忆 HLS 播放引擎'); };
  const pfs = $('#pref-autofs'), pnext = $('#pref-autonext');
  if (pfs) pfs.onchange = () => { setPref('autoFs', pfs.checked); toast(pfs.checked ? '已开启播放自动全屏' : '已关闭播放自动全屏'); };
  if (pnext) pnext.onchange = () => { setPref('autoNext', pnext.checked); toast(pnext.checked ? '已开启多集自动连播' : '已关闭多集自动连播'); };
  const pskipIn = $('#pref-skipintro'), pskipOut = $('#pref-skipoutro');
  if (pskipIn) pskipIn.onchange = () => { setPref('skipIntro', pskipIn.checked); toast(pskipIn.checked ? '已开启智能跳过片头' : '已关闭智能跳过片头'); };
  if (pskipOut) pskipOut.onchange = () => { setPref('skipOutro', pskipOut.checked); toast(pskipOut.checked ? '已开启智能跳过片尾' : '已关闭智能跳过片尾'); };

  // ---- 字体与阅读 ----
  const pfam = $('#pref-font-family'), psize = $('#pref-font-size'), psizeVal = $('#pref-font-size-val'), pcur = $('#pref-reading-current');
  if (pfam || psize) {
    const syncReading = () => {
      const fam = fontFamily(), sz = fontSize();
      if (pfam) pfam.value = fam;
      if (psize) psize.value = String(sz);
      if (psizeVal) psizeVal.textContent = sz + 'px';
      if (pcur) pcur.textContent = '当前：' + fontFamilyLabel(fam) + ' · ' + sz + 'px';
      appEl.querySelectorAll('[data-font-size-preset]').forEach((btn) => {
        const on = Number(btn.dataset.fontSizePreset) === sz;
        btn.classList.toggle('active', on);
        btn.setAttribute('aria-pressed', on ? 'true' : 'false');
      });
    };
    const setReadingSize = (raw, announce) => {
      const n = Number(raw);
      const sz = Number.isFinite(n) ? Math.max(FONT_SIZE_MIN, Math.min(FONT_SIZE_MAX, Math.round(n))) : FONT_SIZE_DEFAULT;
      setPref('fontSize', sz);
      applyReadingPrefs();
      syncReading();
      if (announce) toast('字号已设为 ' + sz + 'px');
    };
    if (pfam) pfam.onchange = () => { setPref('fontFamily', pfam.value); applyReadingPrefs(); syncReading(); toast('已切换字体：' + fontFamilyLabel(fontFamily())); };
    if (psize) {
      psize.oninput = () => setReadingSize(psize.value, false);
      psize.onchange = () => toast('字号已设为 ' + fontSize() + 'px');
    }
    const pdec = $('#pref-font-dec'), pinc = $('#pref-font-inc');
    if (pdec) pdec.onclick = () => setReadingSize(fontSize() - 1, true);
    if (pinc) pinc.onclick = () => setReadingSize(fontSize() + 1, true);
    appEl.querySelectorAll('[data-font-size-preset]').forEach((btn) => { btn.onclick = () => setReadingSize(btn.dataset.fontSizePreset, true); });
    const presetReset = $('#pref-reading-reset');
    if (presetReset) presetReset.onclick = () => {
      setPref('fontFamily', 'default');
      setPref('fontSize', FONT_SIZE_DEFAULT);
      applyReadingPrefs();
      renderAdmin();
      toast('已恢复默认字体与字号');
    };
    syncReading();
  }

  // ---- 首页分类排序 ----
  const homeOrderList = $('#home-order-list');
  if (homeOrderList) {
    const moveHomeOrder = (cat, delta) => {
      const order = hotCategoryOrder();
      const i = order.indexOf(cat);
      const j = i + delta;
      if (i < 0 || j < 0 || j >= order.length) return;
      [order[i], order[j]] = [order[j], order[i]];
      S.hotCategoryOrder = order;
      renderAdmin();
      toast('已调整分类顺序，点击「保存分类排序」生效');
    };
    appEl.querySelectorAll('[data-home-order-up]').forEach((btn) => {
      btn.onclick = () => moveHomeOrder(btn.dataset.homeOrderUp, -1);
    });
    appEl.querySelectorAll('[data-home-order-down]').forEach((btn) => {
      btn.onclick = () => moveHomeOrder(btn.dataset.homeOrderDown, 1);
    });
  }
  const homeOrderReset = $('#home-order-reset');
  if (homeOrderReset) homeOrderReset.onclick = () => {
    S.hotCategoryOrder = HOT_CATEGORY_DEFAULT_ORDER.slice();
    renderAdmin();
    toast('已恢复默认顺序，点击「保存分类排序」生效');
  };
  const homeOrderSave = $('#home-order-save');
  if (homeOrderSave) homeOrderSave.onclick = async () => {
    const status = $('#home-order-status');
    const show = (text, cls) => { if (!status) return; status.style.display = 'block'; status.className = 'status-box ' + (cls || ''); status.textContent = text; };
    homeOrderSave.disabled = true;
    const res = await api('/api/home/config', { method: 'POST', body: { categories: hotCategoryOrder() } });
    homeOrderSave.disabled = false;
    if (res && res.error) { show('保存失败：' + res.error, 'bad'); return; }
    if (res && Array.isArray(res.categories)) S.hotCategoryOrder = res.categories;
    S._homeCfgLoaded = true;
    show('分类排序已保存，返回首页即可生效。', 'ok');
    toast('分类排序已保存');
  };

  // ---- 定时任务 ----
  const taskSave = $('#task-save');
  if (taskSave) taskSave.onclick = async () => {
    const items = [];
    appEl.querySelectorAll('[data-task-en]').forEach((cb) => {
      const id = cb.dataset.taskEn;
      const intEl = Array.from(appEl.querySelectorAll('[data-task-int]')).find((el) => el.dataset.taskInt === id);
      items.push({ id, enabled: !!cb.checked, intervalMin: Math.max(1, Math.min(10080, Number(intEl && intEl.value) || 60)) });
    });
    const body = {
      enabled: !!($('#task-enabled') && $('#task-enabled').checked),
      cleanDynamicDays: Math.max(0, Math.min(3650, Number($('#task-dyn-days') && $('#task-dyn-days').value) || 0)),
      cleanHistoryDays: Math.max(0, Math.min(3650, Number($('#task-hist-days') && $('#task-hist-days').value) || 0)),
      items,
    };
    taskSave.disabled = true;
    const res = await api('/api/tasks', { method: 'POST', body });
    taskSave.disabled = false;
    if (res.error) { toast('保存失败：' + res.error, 4000); return; }
    S.tasks = res;
    toast('定时任务已保存');
    renderAdmin();
  };
  const taskRunEnabled = $('#task-run-enabled');
  if (taskRunEnabled) taskRunEnabled.onclick = async () => {
    if (!confirm('立即执行全部已启用的定时任务？')) return;
    taskRunEnabled.disabled = true;
    const res = await api('/api/tasks/run', { method: 'POST', body: { id: '' } });
    taskRunEnabled.disabled = false;
    if (res.error) { toast('执行失败：' + res.error, 4000); return; }
    if (res.view) S.tasks = res.view;
    const fails = (res.results || []).filter((x) => !x.lastOk).length;
    toast(fails ? `已执行，${fails} 项失败` : '已执行全部已启用任务', 3200);
    renderAdmin();
  };

  appEl.onchange = async (e) => {
    const ad = e.target.closest('[data-xp-adult]');
    if (ad) {
      const on = ad.checked;
      if (on && !confirm('确认允许该资源中的成人源参与搜片？')) { ad.checked = false; return; }
      await xpConfig(ad.dataset.xpAdult, { includeAdult: on }, on ? '已允许成人源' : '已过滤成人源');
      return;
    }
    const tm = e.target.closest('[data-xp-timeout]');
    if (tm) { await xpConfig(tm.dataset.xpTimeout, { timeoutSec: Number(tm.value) || 12 }, '已更新超时'); }
  };

  appEl.onclick = async (e) => {
    const taskRun = e.target.closest('[data-task-run]');
    if (taskRun) {
      const id = taskRun.dataset.taskRun;
      taskRun.disabled = true;
      const res = await api('/api/tasks/run', { method: 'POST', body: { id } });
      if (res.error) { toast('执行失败：' + res.error, 4000); renderAdmin(); return; }
      if (res.view) S.tasks = res.view;
      toast((res.ok ? '任务执行成功：' : '任务执行失败：') + ((res.item && res.item.name) || id) + (res.item && res.item.lastMessage ? ' · ' + res.item.lastMessage : ''), 4200);
      renderAdmin();
      return;
    }
    const xpToggle = e.target.closest('[data-xp-toggle]');
    if (xpToggle) {
      const willDisable = xpToggle.dataset.xpDisabled !== '1';
      xpToggle.disabled = true;
      await xpConfig(xpToggle.dataset.xpToggle, { disabled: willDisable }, willDisable ? '已禁用该资源' : '已启用该资源');
      return;
    }
    const del = e.target.closest('[data-skill-del]');
    if (!del) return;
    const id = del.dataset.skillDel;
    if (!confirm('确定删除 Skill「' + id + '」？对应影片会从片源移除，观看历史保留。')) return;
    const res = await api('/api/skills/' + encodeURIComponent(id), { method: 'DELETE' });
    if (res.error) { toast('删除失败：' + res.error); return; }
    toast('已删除 Skill');
    showAdmin();
  };
}

// ================= boot =================
window.addEventListener('hashchange', route);
window.addEventListener('pagehide', () => { cancelSearch(); hideSug(); S.autoOpenQuery = ''; });
const syncHotRowsOnResize = () => {
  const box = typeof document !== 'undefined' ? document.getElementById('home-hot') : null;
  if (box) syncHotRowPagers(box);
};
window.addEventListener('resize', syncHotRowsOnResize);
window.addEventListener('orientationchange', syncHotRowsOnResize);
initLongPressDeletion();
document.addEventListener('pointerdown', (e) => {
  if (!SUG.items.length) return;
  if (e.target && e.target.closest && e.target.closest('.search-wrap')) return;
  hideSug();
});
if ('serviceWorker' in navigator && window.isSecureContext) {
  const sw = navigator.serviceWorker;
  const hadController = !!sw.controller;
  let reloading = false;
  sw.addEventListener('controllerchange', () => {
    if (!hadController || reloading) return;
    reloading = true;
    location.reload();
  });
  const checkUpdate = (reg) => {
    if (reg && typeof reg.update === 'function') reg.update().catch(() => {});
  };
  window.addEventListener('load', () => {
    sw.register('/sw.js').then(checkUpdate).catch(() => {});
  });
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState !== 'visible' || typeof sw.getRegistration !== 'function') return;
    sw.getRegistration().then((reg) => { if (reg) checkUpdate(reg); }).catch(() => {});
  });
}

'use strict';

/**
 * XPTV csp_* JavaScript extension runner for QQTV.
 * Reads one JSON request from stdin, writes one JSON response to stdout.
 * Only the host API surface used by common XPTV extensions is exposed:
 *   $fetch / $cache / $config_str / $print / $utils / $html / $config
 *   argsify / jsonify / createCheerio / createCryptoJS / loadJSEncrypt
 * vm is a compatibility context, NOT a security sandbox. Extensions must be
 * trusted; hostile scripts require OS/container isolation in addition to this
 * controlled host API and subprocess memory/concurrency limits.
 */

const vm = require('node:vm');
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const dns = require('node:dns');
const net = require('node:net');
const http = require('node:http');
const https = require('node:https');
const zlib = require('node:zlib');
const cheerio = require('cheerio');
const CryptoJS = require('crypto-js');
const iconv = require('iconv-lite');
const jsencryptPkg = require('jsencrypt');
const JSEncryptCtor = jsencryptPkg.JSEncrypt || jsencryptPkg.default || jsencryptPkg;

const DEFAULT_UA =
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36';

const EXT_TTL_MS = 2 * 60 * 60 * 1000;
const MAX_EXT_BYTES = 2 * 1024 * 1024;
const MAX_RESPONSE_BYTES = 8 * 1024 * 1024;
const SITE_CONCURRENCY = 4;

function policyError(message) {
  const error = new Error(message);
  error.code = 'XPTV_POLICY';
  return error;
}

function blockedIP(address) {
  const family = net.isIP(address);
  if (family === 4) {
    const [a, b, c] = address.split('.').map(Number);
    return a === 0 || a === 10 || a === 127 || a >= 224 ||
      (a === 100 && b >= 64 && b <= 127) || (a === 169 && b === 254) ||
      (a === 172 && b >= 16 && b <= 31) ||
      (a === 192 && (b === 168 || (b === 0 && (c === 0 || c === 2)) || (b === 88 && c === 99))) ||
      (a === 198 && (b === 18 || b === 19 || (b === 51 && c === 100))) ||
      (a === 203 && b === 0 && c === 113);
  }
  if (family !== 6 || address.includes('%')) return true;
  let text = address.toLowerCase();
  if (text.includes('.')) {
    const offset = text.lastIndexOf(':');
    const octets = text.slice(offset + 1).split('.').map(Number);
    text = text.slice(0, offset + 1) + ((octets[0] << 8) | octets[1]).toString(16) + ':' + ((octets[2] << 8) | octets[3]).toString(16);
  }
  const halves = text.split('::');
  const left = halves[0] ? halves[0].split(':') : [];
  const right = halves[1] ? halves[1].split(':') : [];
  const groups = halves.length === 2 ? [...left, ...Array(8 - left.length - right.length).fill('0'), ...right] : left;
  const value = BigInt('0x' + groups.map((group) => group.padStart(4, '0')).join(''));
  if ((value >> 32n) === 0xffffn) {
    const v4 = Number(value & 0xffffffffn);
    return blockedIP([v4 >>> 24, (v4 >>> 16) & 255, (v4 >>> 8) & 255, v4 & 255].join('.'));
  }
  // Only global unicast; exclude special-use/documentation/transition ranges.
  return (value >> 125n) !== 1n || (value >> 105n) === (0x20010000000000000000000000000000n >> 105n) ||
    (value >> 96n) === 0x20010db8n || (value >> 112n) === 0x2002n ||
    (value >> 108n) === 0x3fff0n;
}

function checkedURL(raw, policy) {
  const url = new URL(String(raw));
  if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) {
    throw policyError('仅允许无凭据的 HTTP(S) 上游地址');
  }
  const hostname = url.hostname.replace(/^\[|\]$/g, '');
  if (!policy.allowPrivateUpstream && net.isIP(hostname) && blockedIP(hostname)) {
    throw policyError('已拦截内网/保留地址访问');
  }
  return url;
}

// Return the checked address to the socket lookup itself. There is no second
// DNS resolution between validation and connect, including every redirect hop.
function safeLookup(policy) {
  return (hostname, options, callback) => {
    dns.lookup(hostname, { all: true, verbatim: true }, (error, addresses) => {
      if (error) return callback(error);
      if (policy.signal && policy.signal.aborted) return callback(new Error('操作已取消'));
      const approved = addresses.filter((entry) => policy.allowPrivateUpstream || !blockedIP(entry.address));
      if (!approved.length) return callback(policyError('目标域名解析到内网/保留地址，已拦截'));
      // Prevent Node's family auto-selection from dialing any unchecked answer.
      if (options && options.all) return callback(null, approved);
      const entry = approved.find((entry) => !options.family || entry.family === options.family) || approved[0];
      callback(null, entry.address, entry.family);
    });
  };
}

async function collectResponse(response, limit) {
  if (Number(response.headers['content-length']) > limit) {
    response.destroy();
    throw policyError('响应内容过大');
  }
  let stream = response;
  const encoding = String(response.headers['content-encoding'] || '').toLowerCase();
  if (encoding && encoding !== 'identity') {
    const decoder = encoding === 'gzip' ? zlib.createGunzip() : encoding === 'deflate' ? zlib.createInflate() : encoding === 'br' ? zlib.createBrotliDecompress() : null;
    if (!decoder) {
      response.destroy();
      throw policyError('不支持的响应压缩格式');
    }
    let wireBytes = 0;
    response.on('data', (chunk) => {
      wireBytes += chunk.length;
      if (wireBytes > limit) response.destroy(policyError('响应内容过大'));
    });
    response.on('error', (error) => decoder.destroy(error));
    stream = response.pipe(decoder);
  }
  const chunks = [];
  let size = 0;
  try {
    for await (const chunk of stream) {
      size += chunk.length;
      if (size > limit) throw policyError('响应内容过大');
      chunks.push(chunk);
    }
    return Buffer.concat(chunks, size);
  } finally {
    if (stream !== response) stream.destroy();
    response.destroy();
  }
}

async function safeRequest(raw, options, policy, limit, hops = 0) {
  const url = checkedURL(raw, policy);
  if (policy.signal && policy.signal.aborted) throw new Error('操作已取消');
  const headers = normalizeHeaders(options.headers);
  for (const key of Object.keys(headers)) {
    if (['host', 'connection', 'content-length', 'accept-encoding', 'proxy-authorization'].includes(key.toLowerCase())) delete headers[key];
  }
  headers['Accept-Encoding'] = 'identity';
  // Deliberately direct: environment proxies are not trusted to validate or
  // pin destination DNS. Native http(s) does not consume proxy environment vars.
  const response = await new Promise((resolve, reject) => {
    const client = url.protocol === 'https:' ? https : http;
    const request = client.request(url, {
      method: options.method || 'GET', headers, agent: false,
      lookup: safeLookup(policy), signal: policy.signal,
      rejectUnauthorized: true, maxHeaderSize: 32 * 1024,
    }, resolve);
    request.on('error', reject);
    request.end(options.body);
  });
  const status = response.statusCode;
  if ([301, 302, 303, 307, 308].includes(status) && response.headers.location) {
    response.destroy();
    if (hops >= 5) throw policyError('重定向次数过多');
    const next = checkedURL(new URL(response.headers.location, url).href, policy);
    let method = options.method || 'GET';
    let body = options.body;
    if (status === 303 && method !== 'HEAD' || [301, 302].includes(status) && method === 'POST') {
      method = 'GET';
      body = undefined;
      for (const key of Object.keys(headers)) if (key.toLowerCase() === 'content-type') delete headers[key];
    }
    if (next.origin !== url.origin) {
      for (const key of Object.keys(headers)) {
        if (['authorization', 'cookie', 'cookie2'].includes(key.toLowerCase())) delete headers[key];
      }
    }
    return safeRequest(next.href, { method, body, headers }, policy, limit, hops + 1);
  }
  return { status, statusText: response.statusMessage, headers: response.headers, url: url.href, buffer: await collectResponse(response, limit) };
}

async function timedRequest(url, options, policy, limit, timeoutMs) {
  const controller = new AbortController();
  const abort = () => controller.abort();
  if (policy.signal) {
    if (policy.signal.aborted) abort();
    else policy.signal.addEventListener('abort', abort, { once: true });
  }
  const timer = setTimeout(abort, timeoutMs);
  try {
    return await safeRequest(url, options, { ...policy, signal: controller.signal }, limit);
  } catch (error) {
    if (controller.signal.aborted) throw new Error('请求超时或已取消');
    throw error;
  } finally {
    clearTimeout(timer);
    if (policy.signal) policy.signal.removeEventListener('abort', abort);
  }
}

async function mapLimited(items, callback) {
  const results = new Array(items.length);
  let next = 0;
  await Promise.all(Array.from({ length: Math.min(SITE_CONCURRENCY, items.length) }, async () => {
    while (next < items.length) {
      const index = next++;
      results[index] = await callback(items[index], index);
    }
  }));
  return results;
}

async function siteOperation(site, policy, callback) {
  const controller = new AbortController();
  try {
    return await withTimeout(Promise.resolve().then(() => callback({ ...policy, signal: controller.signal })),
      Math.min(Math.max(Number(site.timeoutMs) || 12000, 1000), 30000), '源站操作');
  } finally {
    // A timed-out extension cannot keep host fetches alive behind the worker.
    controller.abort();
  }
}

function readStdin() {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let size = 0;
    process.stdin.on('data', (c) => {
      size += c.length;
      if (size > 4 * 1024 * 1024) {
        reject(policyError('runner 输入过大'));
        process.stdin.destroy();
        return;
      }
      chunks.push(c);
    });
    process.stdin.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')));
    process.stdin.on('error', reject);
  });
}

function writeResult(obj) {
  process.stdout.write(JSON.stringify(obj));
}

function sha1(s) {
  return crypto.createHash('sha1').update(String(s)).digest('hex');
}

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

function withTimeout(promise, ms, label) {
  let timer;
  const timeout = new Promise((_, reject) => {
    timer = setTimeout(() => reject(new Error(`${label || '操作'}超时（${ms}ms）`)), ms);
  });
  return Promise.race([promise, timeout]).finally(() => clearTimeout(timer));
}

function normalizeHeaders(h) {
  const out = {};
  if (!h || typeof h !== 'object') return out;
  for (const [k, v] of Object.entries(h)) {
    if (v === undefined || v === null) continue;
    out[k] = String(v);
  }
  return out;
}

function decodeBody(buf, contentType) {
  let enc = 'utf-8';
  const m = /charset\s*=\s*["']?([\w-]+)/i.exec(contentType || '');
  if (m && m[1]) enc = m[1].toLowerCase();
  else {
    const head = buf.subarray(0, 4096).toString('latin1');
    const mm = /<meta[^>]+charset\s*=\s*["']?([\w-]+)/i.exec(head);
    if (mm && mm[1]) enc = mm[1].toLowerCase();
  }
  if (enc === 'gb2312') enc = 'gbk';
  if (enc === 'x-gbk') enc = 'gbk';
  if (enc === 'utf8') enc = 'utf-8';
  if (enc === 'utf-8' || enc === 'utf8') {
    const text = buf.toString('utf8');
    // Some Chinese sites omit the charset header but serve GBK. Fall back when UTF-8 looks broken.
    const bad = (text.match(/\uFFFD/g) || []).length;
    if (bad > 3) {
      try {
        const gbk = iconv.decode(buf, 'gbk');
        if ((gbk.match(/\uFFFD/g) || []).length < bad) return gbk;
      } catch (_) {}
    }
    return text;
  }
  try {
    if (iconv.encodingExists(enc)) return iconv.decode(buf, enc);
  } catch (_) {}
  return buf.toString('utf8');
}

function makeFetch(siteTimeoutMs, policy = {}) {
  async function request(method, url, body, options) {
    options = options || {};
    const headers = { 'User-Agent': DEFAULT_UA, Accept: '*/*', ...normalizeHeaders(options.headers) };
    let finalUrl = String(url);
    if (options.params && typeof options.params === 'object') {
      const u = new URL(finalUrl);
      for (const [k, v] of Object.entries(options.params)) {
        if (v !== undefined && v !== null) u.searchParams.set(k, String(v));
      }
      finalUrl = u.toString();
    }
    let sendBody;
    if (body !== undefined && body !== null && method !== 'GET') {
      const ct = Object.entries(headers).find(([k]) => k.toLowerCase() === 'content-type')?.[1] || '';
      if (Buffer.isBuffer(body)) {
        sendBody = body;
      } else if (typeof body === 'string') {
        sendBody = body;
      } else if (typeof body === 'object') {
        if (/x-www-form-urlencoded/i.test(ct)) {
          const sp = new URLSearchParams();
          for (const [k, v] of Object.entries(body)) {
            if (v === undefined || v === null) continue;
            if (Array.isArray(v)) v.forEach((x) => sp.append(k, String(x)));
            else sp.append(k, typeof v === 'object' ? JSON.stringify(v) : String(v));
          }
          sendBody = sp.toString();
        } else {
          if (!ct) headers['Content-Type'] = 'application/json';
          sendBody = JSON.stringify(body);
        }
      } else {
        sendBody = String(body);
      }
    }
    const timeoutMs = Math.min(Math.max(Number(options.timeout || siteTimeoutMs) || 12000, 1000), 30000);
    const t0 = Date.now();
    const res = await timedRequest(finalUrl, { method, headers, body: sendBody }, policy, MAX_RESPONSE_BYTES, timeoutMs);
    const headersObj = {};
    for (const [key, value] of Object.entries(res.headers)) {
      headersObj[key] = Array.isArray(value) ? value.join(', ') : String(value || '');
    }
    const out = {
      data: decodeBody(res.buffer, headersObj['content-type'] || ''),
      headers: headersObj, respHeaders: headersObj,
      status: res.status, statusText: res.statusText, url: res.url,
      ms: Date.now() - t0,
    };
    if (res.status >= 400) {
      const error = new Error(`HTTP ${res.status}`);
      error.status = res.status;
      error.response = out;
      throw error;
    }
    return out;
  }
  const shim = function (config) {
    config = config || {};
    const method = String(config.method || 'GET').toUpperCase();
    return request(method, config.url, config.data !== undefined ? config.data : config.body, config);
  };
  shim.get = (url, options) => request('GET', url, undefined, options);
  shim.post = (url, body, options) => request('POST', url, body, options);
  shim.put = (url, body, options) => request('PUT', url, body, options);
  shim.request = request;
  return shim;
}

function makeCache(cacheDir, siteKey) {
  const dir = cacheDir || path.join(require('node:os').tmpdir(), 'qqtv-xptv');
  const file = path.join(dir, `cache-${sha1(siteKey || 'default')}.json`);
  let store = {};
  try {
    const raw = fs.readFileSync(file, 'utf8');
    const obj = JSON.parse(raw);
    if (obj && typeof obj === 'object') store = obj;
    // Drop expired entries (cache file persists across runner invocations).
    const now = Date.now();
    for (const k of Object.keys(store)) {
      if (store[k] && store[k].exp && store[k].exp < now) delete store[k];
    }
  } catch (_) {}
  let saveTimer = null;
  const save = () => {
    if (saveTimer) return;
    saveTimer = setTimeout(() => {
      saveTimer = null;
      try {
        fs.mkdirSync(dir, { recursive: true });
        fs.writeFileSync(file, JSON.stringify(store), 'utf8');
      } catch (_) {}
    }, 0);
  };
  const api = {
    get(key) {
      const e = store[String(key)];
      if (!e) return null;
      if (e.exp && e.exp < Date.now()) {
        delete store[String(key)];
        return null;
      }
      return typeof e.val === 'string' ? e.val : JSON.stringify(e.val);
    },
    set(key, val, ttlSec) {
      let exp = null;
      if (ttlSec !== undefined) exp = Date.now() + Number(ttlSec) * 1000;
      else if (val && typeof val === 'object' && typeof val.__ttl === 'number') exp = Date.now() + val.__ttl * 1000;
      store[String(key)] = { val: typeof val === 'string' ? val : JSON.stringify(val), exp };
      save();
    },
    remove(key) {
      delete store[String(key)];
      save();
    },
    delete(key) {
      delete store[String(key)];
      save();
    },
    clear() {
      store = {};
      save();
    },
  };
  return api;
}

function buildHtmlHelper() {
  const wrap = (sel) => sel.map((i, el) => sel.eq(i)).get();
  return {
    elements(html, selector) {
      try {
        const $ = cheerio.load(String(html == null ? '' : html));
        return wrap($(selector));
      } catch (_) {
        return [];
      }
    },
    attr(ctx, selector, name) {
      try {
        if (typeof ctx === 'string') {
          return cheerio.load(ctx)(selector).first().attr(name) || '';
        }
        if (ctx && typeof ctx.find === 'function') return ctx.find(selector).first().attr(name) || '';
        return '';
      } catch (_) {
        return '';
      }
    },
    text(ctx, selector) {
      try {
        if (typeof ctx === 'string') {
          return cheerio.load(ctx)(selector).first().text() || '';
        }
        if (ctx && typeof ctx.find === 'function') return ctx.find(selector).first().text() || '';
        return '';
      } catch (_) {
        return '';
      }
    },
    html(ctx, selector) {
      try {
        if (typeof ctx === 'string') return cheerio.load(ctx)(selector).first().html() || '';
        if (ctx && typeof ctx.find === 'function') return ctx.find(selector).first().html() || '';
        return '';
      } catch (_) {
        return '';
      }
    },
  };
}

function makeContext(site, cacheDir, policy) {
  const timeoutMs = Number(site.timeoutMs || 12000);
  const cache = makeCache(cacheDir, site.key);
  const fetchShim = makeFetch(timeoutMs, policy);
  const noop = () => {};
  const utils = new Proxy(
    {
      toastInfo: noop,
      toast: noop,
      openSafari: noop,
      log: (...a) => console.error('[xptv-utils]', ...a),
      sleep,
    },
    {
      get(target, prop) {
        if (prop in target) return target[prop];
        return noop;
      },
    }
  );
  const sandbox = {
    console: {
      log: (...a) => console.error('[xptv]', ...a),
      warn: (...a) => console.error('[xptv]', ...a),
      error: (...a) => console.error('[xptv]', ...a),
    },
    $fetch: fetchShim,
    $http: fetchShim,
    $cache: cache,
    $config_str: JSON.stringify(site.config || {}),
    $config: site.config || {},
    $print: (...a) => console.error('[xptv-print]', ...a),
    $utils: utils,
    $html: buildHtmlHelper(),
    $headers: {},
    atob: (s) => Buffer.from(String(s), 'base64').toString('binary'),
    btoa: (s) => Buffer.from(String(s), 'binary').toString('base64'),
    URL,
    URLSearchParams,
    TextEncoder,
    TextDecoder,
    setTimeout,
    clearTimeout,
    setInterval,
    clearInterval,
    argsify(v) {
      if (typeof v !== 'string') return v;
      try {
        return JSON.parse(v);
      } catch (_) {
        return v;
      }
    },
    jsonify(v) {
      if (typeof v === 'string') return v;
      try {
        return JSON.stringify(v);
      } catch (_) {
        return '{}';
      }
    },
    createCheerio() {
      return cheerio;
    },
    createCryptoJS() {
      return CryptoJS;
    },
    loadJSEncrypt() {
      return JSEncryptCtor;
    },
  };
  const ctx = vm.createContext(sandbox, { name: `xptv:${site.key || ''}` });
  return ctx;
}

function readLimitedFile(file, limit) {
  const fd = fs.openSync(file, 'r');
  try {
    if (!fs.fstatSync(fd).isFile() || fs.fstatSync(fd).size > limit) throw policyError('扩展/缓存文件过大或不是普通文件');
    const buffer = Buffer.alloc(limit + 1);
    let size = 0;
    while (size <= limit) {
      const count = fs.readSync(fd, buffer, size, buffer.length - size, null);
      if (!count) break;
      size += count;
    }
    if (size > limit) throw policyError('扩展/缓存文件过大');
    return buffer.subarray(0, size).toString('utf8');
  } finally {
    fs.closeSync(fd);
  }
}

async function fetchExtCode(site, cacheDir, policy = {}) {
  const extUrl = String(site.ext || '');
  if (!extUrl) throw new Error('缺少 ext 脚本地址');
  if (extUrl.startsWith('local:')) {
    if (!cacheDir) throw policyError('本地扩展必须位于 cacheDir 内');
    const relative = extUrl.slice(6);
    if (!relative || path.isAbsolute(relative) || relative.split(/[\\/]/).includes('..') || relative.includes(':')) {
      throw policyError('非法本地扩展路径');
    }
    const root = fs.realpathSync(cacheDir);
    const file = fs.realpathSync(path.resolve(root, relative));
    const inside = path.relative(root, file);
    if (!inside || inside.startsWith('..' + path.sep) || inside === '..' || path.isAbsolute(inside)) {
      throw policyError('本地扩展不允许越过 cacheDir（含符号链接）');
    }
    return readLimitedFile(file, MAX_EXT_BYTES);
  }
  checkedURL(extUrl, policy);
  const cacheFile = path.join(cacheDir || require('node:os').tmpdir(), `ext-${sha1(extUrl)}.js`);
  let cached = null;
  let stat = null;
  try {
    stat = fs.statSync(cacheFile);
    cached = readLimitedFile(cacheFile, MAX_EXT_BYTES);
  } catch (error) {
    if (error.code === 'XPTV_POLICY') throw error;
  }
  if (cached && stat && Date.now() - stat.mtimeMs < EXT_TTL_MS) return cached;
  try {
    const timeoutMs = Math.min(Math.max(Number(site.timeoutMs) || 12000, 1000), 20000);
    const res = await timedRequest(extUrl, { headers: { 'User-Agent': DEFAULT_UA, Accept: '*/*' } }, policy, MAX_EXT_BYTES, timeoutMs);
    if (res.status >= 400) throw new Error(`加载扩展脚本失败 HTTP ${res.status}`);
    const text = res.buffer.toString('utf8');
    if (!text || text.trim().length < 10) throw new Error('扩展脚本内容为空');
    try {
      fs.mkdirSync(path.dirname(cacheFile), { recursive: true });
      fs.writeFileSync(cacheFile, text, 'utf8');
    } catch (_) {}
    return text;
  } catch (error) {
    // Policy failures and cancellation must not resurrect stale code.
    if (cached && error.code !== 'XPTV_POLICY' && !(policy.signal && policy.signal.aborted)) return cached;
    throw error;
  }
}

async function loadExtension(site, cacheDir, policy) {
  const code = await fetchExtCode(site, cacheDir, policy);
  // Add a harmless console/global guard for extensions that rely on browser-like globals.
  const wrapped = `(async () => {\n${code}\n;return {\n  getConfig: typeof getConfig === 'function' ? getConfig : null,\n  getCards: typeof getCards === 'function' ? getCards : null,\n  getTracks: typeof getTracks === 'function' ? getTracks : null,\n  getPlayinfo: typeof getPlayinfo === 'function' ? getPlayinfo : null,\n  search: typeof search === 'function' ? search : null,\n};})()`;
  const ctx = makeContext(site, cacheDir, policy);
  const script = new vm.Script(wrapped, { filename: site.ext || 'xptv-ext.js' });
  const fn = script.runInContext(ctx, { timeout: 8000 });
  const api = await withTimeout(fn, 15000, '加载扩展');
  return { api, ctx, site };
}

function parseMaybeJSON(v) {
  if (typeof v !== 'string') return v;
  const s = v.trim();
  if (!s) return null;
  try {
    return JSON.parse(s);
  } catch (_) {
    return v;
  }
}

function normalizeCard(card) {
  if (!card || typeof card !== 'object') return null;
  const vodId = card.vod_id !== undefined ? String(card.vod_id) : card.vodId !== undefined ? String(card.vodId) : card.id !== undefined ? String(card.id) : '';
  const title = String(card.vod_name || card.vodName || card.title || card.name || '').trim();
  if (!title) return null;
  const out = {
    vodId,
    title,
    year: card.vod_year || card.vodYear || card.year || '',
    remarks: String(card.vod_remarks || card.vodRemarks || card.remarks || ''),
    pic: String(card.vod_pic || card.vodPic || card.pic || ''),
    typeName: String(card.type_name || card.typeName || card.type || ''),
  };
  if (card.ext !== undefined) out.ext = card.ext;
  else if (card.vod_id === undefined && card.vodId === undefined && card.id !== undefined) out.ext = { id: String(card.id) };
  return out;
}

function normalizeSearchOutput(raw, maxItems) {
  let out = parseMaybeJSON(raw);
  if (Array.isArray(out)) return { items: out.map(normalizeCard).filter(Boolean).slice(0, maxItems) };
  if (!out || typeof out !== 'object') return { items: [] };
  const arr = out.list || out.data || out.items || out.videos || [];
  const items = (Array.isArray(arr) ? arr : []).map(normalizeCard).filter(Boolean).slice(0, maxItems);
  return { items };
}

function normalizeTracksOutput(raw) {
  let out = parseMaybeJSON(raw);
  if (!out || typeof out !== 'object') return [];
  const list = out.list || out.tracks || out.groups || [];
  if (!Array.isArray(list)) return [];
  return list
    .map((g) => {
      if (!g || typeof g !== 'object') return null;
      const tracks = Array.isArray(g.tracks) ? g.tracks : [];
      const norm = tracks
        .map((t) => {
          if (!t || typeof t !== 'object') return null;
          return {
            name: String(t.name || t.title || ''),
            ext: t.ext,
            pan: t.pan || '',
          };
        })
        .filter(Boolean);
      if (!norm.length) return null;
      return { title: String(g.title || g.name || '播放'), tracks: norm };
    })
    .filter(Boolean);
}

function normalizePlayinfoOutput(raw) {
  let out = parseMaybeJSON(raw);
  if (!out || typeof out !== 'object') return { urls: [], headers: {} };
  let urls = out.urls || out.url || out.list || [];
  if (typeof urls === 'string') urls = [urls];
  if (!Array.isArray(urls)) urls = [];
  urls = urls.filter((x) => typeof x === 'string' && /^https?:\/\//i.test(x));
  let headers = {};
  const hs = out.headers || out.header;
  if (Array.isArray(hs)) {
    for (const h of hs) {
      if (h && typeof h === 'object') Object.assign(headers, normalizeHeaders(h));
    }
  } else if (hs && typeof hs === 'object') {
    headers = normalizeHeaders(hs);
  }
  return { urls, headers };
}

async function callExt(site, cacheDir, op, input, policy) {
  const loaded = await loadExtension(site, cacheDir, policy);
  const api = loaded.api;
  const fn = api[op];
  if (typeof fn !== 'function') throw new Error(`扩展未实现 ${op}`);
  const arg = JSON.stringify(input || {});
  const result = await fn.call(loaded.ctx, arg);
  return result;
}

async function handleSearch(req) {
  const sites = Array.isArray(req.sites) ? req.sites : [];
  const query = String(req.query || '');
  const maxItems = Number(req.maxItems || 20);
  const cacheDir = req.cacheDir || '';
  const results = await mapLimited(sites, async (site) => {
      const t0 = Date.now();
      const timeoutMs = Number(site.timeoutMs || 12000);
      try {
        const raw = await siteOperation(site, req, (policy) => callExt(site, cacheDir, 'search', { text: query, page: 1, quick: true }, policy));
        const norm = normalizeSearchOutput(raw, maxItems);
        return { key: site.key, ok: true, ms: Date.now() - t0, items: norm.items };
      } catch (e) {
        return {
          key: site.key,
          ok: false,
          ms: Date.now() - t0,
          items: [],
          error: String((e && e.message) || e).slice(0, 200),
        };
      }
    });
  return { results };
}

async function handleTracks(req) {
  const site = req.site;
  const ext = req.ext;
  const t0 = Date.now();
  const raw = await siteOperation(site, req, (policy) => callExt(site, req.cacheDir || '', 'getTracks', ext !== undefined ? ext : {}, policy));
  return { ok: true, ms: Date.now() - t0, groups: normalizeTracksOutput(raw) };
}

async function handlePlayinfo(req) {
  const site = req.site;
  const ext = req.ext;
  const t0 = Date.now();
  const raw = await siteOperation(site, req, (policy) => callExt(site, req.cacheDir || '', 'getPlayinfo', ext !== undefined ? ext : {}, policy));
  const info = normalizePlayinfoOutput(raw);
  return { ok: true, ms: Date.now() - t0, ...info };
}

async function handlePlayinfoMany(req) {
  const targets = Array.isArray(req.targets) ? req.targets : [];
  const cacheDir = req.cacheDir || '';
  const results = await mapLimited(targets, async (t) => {
      const t0 = Date.now();
      const site = t.site || {};
      const timeoutMs = Number(site.timeoutMs || 12000);
      try {
        return await siteOperation(site, req, async (policy) => {
        const loaded = await loadExtension(site, cacheDir, policy);
        const api = loaded.api;
        if (!api || typeof api.getPlayinfo !== 'function') throw new Error('扩展未实现 getPlayinfo');
        const raw = await withTimeout(
          api.getPlayinfo.call(loaded.ctx, JSON.stringify(t.ext === undefined ? {} : t.ext)),
          timeoutMs,
          '解析播放地址'
        );
        const info = normalizePlayinfoOutput(raw);
        if (!info.urls.length) {
          return { key: t.key, ok: false, ms: Date.now() - t0, urls: [], headers: {}, error: '未解析到播放地址' };
        }
        return { key: t.key, ok: true, ms: Date.now() - t0, urls: info.urls, headers: info.headers || {} };
        });
      } catch (e) {
        return { key: t.key, ok: false, ms: Date.now() - t0, urls: [], headers: {}, error: String((e && e.message) || e).slice(0, 200) };
      }
    });
  return { ok: true, results };
}

async function handleResolve(req) {
  const targets = Array.isArray(req.targets)
    ? req.targets
    : [{ key: req.key || (req.site && req.site.key), site: req.site, ext: req.ext }];
  const cacheDir = req.cacheDir || '';
  const results = await mapLimited(targets, async (t) => {
      const t0 = Date.now();
      const site = t.site || {};
      const timeoutMs = Number(site.timeoutMs || 12000);
      try {
        return await siteOperation(site, req, async (policy) => {
        const loaded = await loadExtension(site, cacheDir, policy);
        const api = loaded.api;
        if (!api || typeof api.getTracks !== 'function') throw new Error('扩展未实现 getTracks');
        const tracksArg = JSON.stringify(t.ext === undefined ? {} : t.ext);
        const tracksRaw = await withTimeout(api.getTracks.call(loaded.ctx, tracksArg), timeoutMs, '解析线路');
        const groups = normalizeTracksOutput(tracksRaw);
        let chosen = null;
        for (const g of groups) {
          if (g.tracks && g.tracks.length) {
            chosen = { groupTitle: g.title, group: g, track: g.tracks[0], trackIndex: 0 };
            break;
          }
        }
        if (!chosen) return { key: t.key, ok: false, ms: Date.now() - t0, error: '未解析到播放线路', groups: [] };
        if (typeof api.getPlayinfo !== 'function') throw new Error('扩展未实现 getPlayinfo');
        const playRaw = await withTimeout(
          api.getPlayinfo.call(loaded.ctx, JSON.stringify(chosen.track.ext === undefined ? {} : chosen.track.ext)),
          timeoutMs,
          '解析播放地址'
        );
        const info = normalizePlayinfoOutput(playRaw);
        const groupsBrief = groups.map((g) => ({
          title: g.title,
          tracks: g.tracks.map((tr) => ({ name: tr.name })),
        }));
        // Every track in the chosen group is one episode. The first track's
        // playback URL is resolved eagerly above; later episodes are resolved
        // lazily by playinfo_many when the user switches episode.
        const episodes = (chosen.group && Array.isArray(chosen.group.tracks) ? chosen.group.tracks : [])
          .slice(0, 300)
          .map((tr) => ({ name: tr.name || '', ext: tr.ext === undefined ? {} : tr.ext }));
        if (!info.urls.length) {
          return { key: t.key, ok: false, ms: Date.now() - t0, error: '未解析到播放地址', groups: groupsBrief, episodes };
        }
        return {
          key: t.key,
          ok: true,
          ms: Date.now() - t0,
          groups: groupsBrief,
          episodes,
          track: { group: chosen.groupTitle, name: chosen.track.name || '' },
          urls: info.urls,
          headers: info.headers || {},
        };
        });
      } catch (e) {
        return { key: t.key, ok: false, ms: Date.now() - t0, error: String((e && e.message) || e).slice(0, 200), groups: [] };
      }
    });
  return { results };
}

async function main() {
  let req;
  try {
    const raw = await readStdin();
    req = JSON.parse(raw || '{}');
  } catch (e) {
    writeResult({ ok: false, error: 'runner 输入解析失败: ' + ((e && e.message) || e) });
    process.exit(1);
  }
  try {
    let out;
    if (req.op === 'search') out = await handleSearch(req);
    else if (req.op === 'tracks') out = await handleTracks(req);
    else if (req.op === 'playinfo') out = await handlePlayinfo(req);
    else if (req.op === 'playinfo_many') out = await handlePlayinfoMany(req);
    else if (req.op === 'resolve') out = await handleResolve(req);
    else if (req.op === 'ping') out = { ok: true, node: process.version, cheerio: require('cheerio/package.json').version };
    else throw new Error('未知 op: ' + req.op);
    writeResult({ ok: true, ...out });
  } catch (e) {
    writeResult({ ok: false, error: String((e && e.message) || e) });
    process.exitCode = 1;
  } finally {
    // Give stdout a tick to flush, then exit so stray timers/handles cannot keep the process alive.
    setTimeout(() => process.exit(process.exitCode || 0), 20);
  }
}

if (require.main === module) main();
module.exports = { blockedIP, checkedURL, safeLookup, makeFetch, fetchExtCode, mapLimited, handleSearch, handleTracks, handlePlayinfo, handlePlayinfoMany, handleResolve };

'use strict';
// Bump RELEASE together with index.html whenever shell resources change.
const RELEASE = '83';
const CACHE = 'qqtv-shell-v' + RELEASE;
const SHELL = ['/', '/styles.css?v=83', '/vendor/hls-1.6.13.min.js?v=83', '/app.js?v=83', '/features.js?v=83', '/manifest.webmanifest?v=83', '/favicon.ico?v=83', '/icons/icon-32.png?v=83', '/icons/icon-180.png?v=83', '/icons/icon-192.png?v=83'];

async function isReleaseHTML(res) {
  return !!res && res.ok && (res.headers.get('content-type') || '').toLowerCase().includes('text/html') &&
    (await res.clone().text()).includes('<meta name="qqtv-shell" content="' + RELEASE + '">');
}
function isShellAsset(res, path) {
  if (!res || !res.ok) return false;
  const type = (res.headers.get('content-type') || '').toLowerCase();
  if (path.startsWith('/icons/') || path.startsWith('/favicon.ico')) return type.startsWith('image/');
  if (path.startsWith('/styles.css')) return type.includes('text/css');
  if (path.startsWith('/app.js') || path.startsWith('/features.js') || path.startsWith('/vendor/') && path.split('?')[0].endsWith('.js')) return /(?:java|ecma)script/.test(type);
  return type.includes('json');
}
function offlineResponse() {
  return new Response('QQTV 暂时无法连接，请联网后重试。', { status: 503, headers: { 'Content-Type': 'text/plain; charset=utf-8' } });
}

self.addEventListener('install', (event) => {
  event.waitUntil((async () => {
    // Validate the entire release before writing anything. No HTTP-error pages
    // or SPA HTML masquerading as JS may enter an offline shell.
    const responses = await Promise.all(SHELL.map((path) => fetch(path, { cache: 'reload' })));
    for (let i = 0; i < SHELL.length; i++) {
      const valid = i === 0 ? await isReleaseHTML(responses[i]) : isShellAsset(responses[i], SHELL[i]);
      if (!valid) throw new Error('Invalid QQTV shell: ' + SHELL[i]);
    }
    const cache = await caches.open(CACHE);
    await Promise.all(SHELL.map((path, i) => cache.put(path, responses[i])));
    // The shell is fully validated and cached before taking over, so skipWaiting
    // cannot expose a half-written release to open pages.
    if (typeof self.skipWaiting === 'function') await self.skipWaiting();
  })());
});

self.addEventListener('activate', (event) => {
  event.waitUntil((async () => {
    const keys = await caches.keys();
    const obsolete = keys.filter((key) => key.startsWith('qqtv-shell-') && key !== CACHE);
    await Promise.all(obsolete.map((key) => caches.delete(key)));
    if (self.clients && typeof self.clients.claim === 'function') {
      try { await self.clients.claim(); } catch (e) {}
    }
    if (obsolete.length && self.clients && typeof self.clients.matchAll === 'function') {
      try {
        const clients = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
        for (const client of clients) {
          try {
            if (client && typeof client.navigate === 'function') {
              const pending = client.navigate(client.url);
              // Navigation resolves after this activation finishes; never await it here.
              if (pending && typeof pending.catch === 'function') pending.catch(() => {});
            }
          } catch (e) {}
        }
      } catch (e) {}
    }
  })());
});

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);
  if (event.request.method !== 'GET' || url.origin !== self.location.origin) return;
  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/g/')) return;
  const path = url.pathname + url.search;
  const navigation = event.request.mode === 'navigate';
  if (!navigation && !SHELL.includes(path)) return;

  const work = (async () => {
    const cache = await caches.open(CACHE);
    const hit = await cache.match(navigation ? '/' : event.request);
    // Versioned shell assets are immutable for this worker. Never update JS
    // underneath an already loaded HTML document using stale-while-revalidate.
    if (!navigation && hit) return hit;
    try {
      const res = await fetch(event.request);
      if (navigation) {
        if (await isReleaseHTML(res)) {
          await cache.put('/', res.clone());
          return res;
        }
        // A new release will be installed by the browser's worker update
        // check; until then keep serving this complete, consistent shell.
        return hit || (res.ok ? offlineResponse() : res);
      }
      if (isShellAsset(res, path)) {
        await cache.put(event.request, res.clone());
        return res;
      }
      return res.ok ? offlineResponse() : res;
    } catch (e) {
      return hit || offlineResponse();
    }
  })();
  event.respondWith(work);
  // Protect every asynchronous cache write for the lifetime of this event.
  event.waitUntil(work.then(() => {}, () => {}));
});

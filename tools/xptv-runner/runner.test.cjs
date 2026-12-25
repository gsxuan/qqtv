'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const http = require('node:http');
const dns = require('node:dns');
const zlib = require('node:zlib');
const { EventEmitter } = require('node:events');
const { Readable } = require('node:stream');
const { spawnSync } = require('node:child_process');

// Source AND the actual embedded bundle execute the same local-only suite.
for (const entry of ['./runner.js', './dist/runner.cjs']) {
  const runner = require(entry);
  test(entry, async (t) => {
    const cacheDir = fs.mkdtempSync(path.join(os.tmpdir(), 'qqtv-runner-test-'));
    let requests = 0;
    let active = 0;
    let peak = 0;
    const server = http.createServer((req, res) => {
      requests++;
      if (req.url === '/wait') {
        peak = Math.max(peak, ++active);
        res.on('close', () => active--);
        return;
      }
      if (req.url === '/slow') {
        setTimeout(() => res.end('ok'), 15);
        return;
      }
      if (req.url === '/large') {
        res.writeHead(200, { 'Content-Length': 8 * 1024 * 1024 + 1 });
        res.end();
        return;
      }
      if (req.url === '/chunked') {
        res.end(Buffer.alloc(8 * 1024 * 1024 + 1));
        return;
      }
      if (req.url === '/gzip') {
        res.writeHead(200, { 'Content-Encoding': 'gzip' });
        res.end(zlib.gzipSync(Buffer.alloc(8 * 1024 * 1024 + 1)));
        return;
      }
      if (req.url === '/ext-large') {
        res.writeHead(200, { 'Content-Length': 2 * 1024 * 1024 + 1 });
        res.end();
        return;
      }
      if (req.url === '/ext') {
        res.end('async function search() { return [{ title: "mock" }]; }');
        return;
      }
      if (req.url === '/redirect') {
        res.writeHead(302, { Location: '/ext' });
        res.end();
        return;
      }
      res.end('mock data');
    });
    await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
    const base = `http://127.0.0.1:${server.address().port}`;
    t.after(async () => {
      server.closeAllConnections();
      await new Promise((resolve) => server.close(resolve));
      fs.rmSync(cacheDir, { recursive: true, force: true });
    });

    await t.test('blocks private, special-use and normalized IPs without touching the mock', async () => {
      const before = requests;
      for (const address of ['127.0.0.1', '10.0.0.1', '172.16.0.1', '192.168.1.1', '169.254.169.254', '100.64.0.1', '0.0.0.0', '224.0.0.1', '240.0.0.1', '192.0.2.1', '198.51.100.1', '203.0.113.1', '::1', '::', 'fe80::1', 'fd00::1', 'ff02::1', '::ffff:127.0.0.1', '2001:db8::1', '2002::1', '3fff::1']) {
        assert.equal(runner.blockedIP(address), true, address);
      }
      for (const address of ['8.8.8.8', '1.1.1.1', '2606:4700::1111', '2001:4860::8888']) {
        // Classification only: no public connection is ever made.
        assert.equal(runner.blockedIP(address), false, address);
      }
      for (const url of [base, base.replace('127.0.0.1', '2130706433'), 'http://[::ffff:127.0.0.1]/']) {
        await assert.rejects(runner.makeFetch(1000).get(url), /拦截/);
      }
      await assert.rejects(runner.fetchExtCode({ ext: base + '/ext' }, cacheDir), /拦截/);
      await assert.rejects(runner.makeFetch(1000).get(base.replace('127.0.0.1', 'localhost')), /拦截/);
      assert.equal(requests, before);
    });

    await t.test('socket lookup pins checked DNS results and rejects rebinding answers', async () => {
      const original = dns.lookup;
      try {
        let answers = [{ address: '127.0.0.1', family: 4 }, { address: '1.1.1.1', family: 4 }];
        dns.lookup = (_host, _options, callback) => callback(null, answers);
        const lookup = runner.safeLookup({ allowPrivateUpstream: false });
        const selected = await new Promise((resolve, reject) => lookup('mock.invalid', { all: true }, (error, result) => error ? reject(error) : resolve(result)));
        assert.deepEqual(selected, [{ address: '1.1.1.1', family: 4 }]);
        answers = [{ address: '127.0.0.1', family: 4 }];
        await assert.rejects(new Promise((resolve, reject) => lookup('mock.invalid', {}, (error, result) => error ? reject(error) : resolve(result))), /拦截/);
      } finally { dns.lookup = original; }
    });

    await t.test('revalidates redirected destinations before another socket', async () => {
      const original = http.request;
      let sockets = 0;
      try {
        // A synthetic public first-hop response; this does not dial any host.
        http.request = (_url, _options, callback) => {
          sockets++;
          const request = new EventEmitter();
          request.end = () => {
            const response = Readable.from([]);
            response.statusCode = 302;
            response.headers = { location: base + '/ext' };
            callback(response);
          };
          return request;
        };
        await assert.rejects(runner.makeFetch(1000).get('http://mock.invalid/redirect'), /拦截/);
        assert.equal(sockets, 1);
      } finally { http.request = original; }
    });

    await t.test('explicitly allowed local mock works and redirect is followed', async () => {
      const policy = { allowPrivateUpstream: true };
      assert.equal((await runner.makeFetch(1000, policy).get(base + '/data')).data, 'mock data');
      assert.match(await runner.fetchExtCode({ ext: base + '/redirect' }, cacheDir, policy), /function search/);
      assert.match(await runner.fetchExtCode({ ext: base + '/ext' }, cacheDir, policy), /function search/);
    });

    await t.test('ordinary responses are capped at 8 MiB including decompression', async () => {
      const fetch = runner.makeFetch(2000, { allowPrivateUpstream: true });
      for (const endpoint of ['/large', '/chunked', '/gzip']) {
        await assert.rejects(fetch.get(base + endpoint), /过大/, endpoint);
      }
      await assert.rejects(runner.fetchExtCode({ ext: base + '/ext-large' }, cacheDir, { allowPrivateUpstream: true }), /过大/);
    });

    await t.test('local extensions reject traversal, absolute paths and oversized files', async () => {
      fs.writeFileSync(path.join(cacheDir, 'mock.js'), 'async function search() { return []; }');
      assert.match(await runner.fetchExtCode({ ext: 'local:mock.js' }, cacheDir), /function search/);
      for (const ext of ['local:../runner.js', 'local:..\\runner.js', 'local:/absolute.js', 'local:C:\\outside.js']) {
        await assert.rejects(runner.fetchExtCode({ ext }, cacheDir), /非法|不允许/);
      }
      fs.writeFileSync(path.join(cacheDir, 'big.js'), Buffer.alloc(2 * 1024 * 1024 + 1));
      await assert.rejects(runner.fetchExtCode({ ext: 'local:big.js' }, cacheDir), /过大/);
    });

    await t.test('all operations propagate the default private-upstream policy', async () => {
      fs.writeFileSync(path.join(cacheDir, 'network.js'), `
        async function search() { await $fetch.get(${JSON.stringify(base + '/data')}); return []; }
        async function getTracks() { await $fetch.get(${JSON.stringify(base + '/data')}); return {list: []}; }
        async function getPlayinfo() { await $fetch.get(${JSON.stringify(base + '/data')}); return {urls: []}; }
      `);
      const site = { key: 'network', ext: 'local:network.js', timeoutMs: 1000 };
      const req = { site, sites: [site], targets: [{ key: 't', site }], cacheDir };
      assert.match((await runner.handleSearch(req)).results[0].error, /拦截/);
      await assert.rejects(runner.handleTracks(req), /拦截/);
      await assert.rejects(runner.handlePlayinfo(req), /拦截/);
      assert.match((await runner.handlePlayinfoMany(req)).results[0].error, /拦截/);
      assert.match((await runner.handleResolve(req)).results[0].error, /拦截/);
    });

    await t.test('four workers limit source concurrency and retain order', async () => {
      let running = 0;
      let max = 0;
      const result = await runner.mapLimited(Array.from({ length: 17 }, (_, index) => index), async (index) => {
        max = Math.max(max, ++running);
        try { await runner.makeFetch(1000, { allowPrivateUpstream: true }).get(base + '/slow'); return index; }
        finally { running--; }
      });
      assert.equal(max, 4);
      assert.deepEqual(result, Array.from({ length: 17 }, (_, index) => index));
    });

    await t.test('timed-out sources abort their fetches rather than leaving background sockets', async () => {
      fs.writeFileSync(path.join(cacheDir, 'wait.js'), `async function search() { await $fetch.get(${JSON.stringify(base + '/wait')}); return []; }`);
      const sites = Array.from({ length: 9 }, (_, index) => ({ key: 'wait' + index, ext: 'local:wait.js', timeoutMs: 1000 }));
      const out = await runner.handleSearch({ sites, cacheDir, allowPrivateUpstream: true });
      assert.equal(out.results.length, 9);
      assert.ok(out.results.every((result) => !result.ok));
      // A socket-close event can arrive just after a replacement starts; allow
      // one event-loop turn before verifying that no active request remains.
      await new Promise((resolve) => setTimeout(resolve, 30));
      assert.equal(active, 0);
      assert.ok(peak <= 5, `peak live sockets = ${peak}`);
    });
  });
}

test('embedded bundle CLI responds without inherited NODE_OPTIONS', () => {
  const result = spawnSync(process.execPath, ['--max-old-space-size=192', path.join(__dirname, 'dist/runner.cjs')], {
    input: '{"op":"ping","allowPrivateUpstream":false}', encoding: 'utf8', timeout: 10000,
    env: { PATH: process.env.PATH, SystemRoot: process.env.SystemRoot, NODE_NO_WARNINGS: '1', ELECTRON_RUN_AS_NODE: process.env.ELECTRON_RUN_AS_NODE || '' },
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).ok, true);
});

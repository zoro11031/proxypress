// Regression checks for the Electron desktop bridge and Go --desktop sidecar.
// No network or Electron install needed.
const assert = require('node:assert/strict');
const { spawnSync } = require('node:child_process');
const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');

const { startServer, configureNavigation, resolveServerBinary } = require(
  path.resolve(process.argv[2] || 'electron/main.js')
);
const { windowBounds, clampZoom, readState, writeState, filesFromArgs, readOpenFile, isNewerVersion } = require(
  path.resolve('electron/desktop.js')
);

function httpRequest(baseUrl, method, reqPath, opts = {}) {
  return new Promise((resolve, reject) => {
    const target = new URL(reqPath, baseUrl);
    let settled = false;
    let gotResponse = false;
    const req = http.request({
      hostname: target.hostname,
      port: target.port,
      path: target.pathname + target.search,
      method,
      headers: opts.headers || {}
    }, res => {
      gotResponse = true;
      const chunks = [];
      res.on('data', c => chunks.push(c));
      res.on('end', () => {
        if (settled) return;
        settled = true;
        resolve({
          status: res.statusCode,
          headers: res.headers,
          body: Buffer.concat(chunks)
        });
      });
      res.on('error', err => {
        if (settled) return;
        settled = true;
        reject(err);
      });
    });
    req.on('error', err => {
      if (settled || gotResponse) return;
      settled = true;
      reject(err);
    });
    if (opts.chunkedBody !== undefined) {
      req.write(opts.chunkedBody);
      req.end();
    } else if (opts.body !== undefined) {
      req.end(opts.body);
    } else {
      req.end();
    }
  });
}

function buildOrFindBinary(tempDir) {
  const fromEnv = process.env.PROXYPRESS_SERVER_BIN;
  if (fromEnv && fs.existsSync(fromEnv) && fs.statSync(fromEnv).isFile()) {
    return path.resolve(fromEnv);
  }
  const binName = process.platform === 'win32' ? 'proxypress-server.exe' : 'proxypress-server';
  const outPath = path.join(tempDir, binName);
  const goBin = process.env.GO_BIN || 'go';
  const result = spawnSync(
    goBin,
    ['build', '-o', outPath, './cmd/proxypress-server'],
    { cwd: path.resolve('.'), env: { ...process.env, CGO_ENABLED: '0' }, stdio: 'pipe' }
  );
  if (result.error) {
    throw new Error(`Failed to invoke "${goBin}": ${result.error.message}`);
  }
  if (result.status !== 0) {
    const stderr = (result.stderr || Buffer.alloc(0)).toString('utf8').trim();
    throw new Error(`go build failed (exit ${result.status}): ${stderr}`);
  }
  return outPath;
}

(async () => {
  const failures = [];
  const check = async (name, run) => {
    try {
      await run();
      console.log('PASS ' + name);
    } catch (err) {
      failures.push(name + ': ' + err.message);
    }
  };

  const tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'pp-desktop-check-'));
  let srv = null;
  let fallbackSrv = null;

  try {
    await check('Navigation checks exact origin and never opens file URLs', () => {
      const handlers = {};
      const opened = [];
      const win = {
        webContents: {
          setWindowOpenHandler(fn) { handlers.open = fn; },
          on(name, fn) { handlers[name] = fn; }
        }
      };
      const testShell = { openExternal: target => opened.push(target) };
      configureNavigation(win, 'http://127.0.0.1:8642', testShell);

      for (const target of ['https://example.com/127.0.0.1:8642', 'file:///tmp/test', 'http://127.0.0.1:8642/']) {
        let prevented = false;
        handlers['will-navigate']({ preventDefault() { prevented = true; } }, target);
        assert.equal(prevented, !target.startsWith('http://127.0.0.1:8642/'));
      }
      assert.deepEqual(opened, ['https://example.com/127.0.0.1:8642']);

      const openResult = handlers.open({ url: 'file:///tmp/test' });
      assert.deepEqual(openResult, { action: 'deny' });
      assert.equal(opened.length, 1);

      assert.equal(typeof handlers['will-redirect'], 'function');
      let redirectPrevented = false;
      handlers['will-redirect']({ preventDefault() { redirectPrevented = true; } }, 'file:///etc/passwd');
      assert.equal(redirectPrevented, true);
      assert.equal(opened.length, 1);
    });

    await check('Window bounds are restored only when they are still on a screen', () => {
      const screens = [{ x: 0, y: 0, width: 1920, height: 1040 }];
      const saved = { x: 200, y: 100, width: 1000, height: 800 };
      assert.deepEqual(windowBounds(saved, screens), saved);
      assert.deepEqual(windowBounds({ ...saved, x: 2500 }, screens), { width: 1000, height: 800 });
      assert.deepEqual(windowBounds({ ...saved, y: -400 }, screens), { width: 1000, height: 800 });
      assert.deepEqual(windowBounds({ width: 10, height: 10 }, screens), { width: 640, height: 640 });
      for (const bad of [undefined, null, {}, { width: 'wide', height: 5 }]) assert.deepEqual(windowBounds(bad, screens), { width: 1400, height: 900 });
      assert.equal(clampZoom(99), 4);
      assert.equal(clampZoom('big'), 0);
    });

    await check('Window state survives a round trip and a damaged file', () => {
      const file = path.join(tempDir, 'window-state.json');
      assert.deepEqual(readState(file), {});
      writeState(file, { zoomLevel: 1 });
      assert.deepEqual(readState(file), { zoomLevel: 1 });
      fs.writeFileSync(file, '{"zoom');
      assert.deepEqual(readState(file), {});
    });

    await check('Command lines yield only existing deck, list and image files', async () => {
      const deckFile = path.join(tempDir, 'my deck.json');
      fs.writeFileSync(deckFile, '{}');
      fs.writeFileSync(path.join(tempDir, 'notes.exe'), '');
      const args = ['--no-sandbox', '.', 'my deck.json', 'notes.exe', 'missing.txt', require('node:url').pathToFileURL(deckFile).href, 'file://%zz'];
      assert.deepEqual(filesFromArgs(args, tempDir), [deckFile, deckFile]);
      const opened = await readOpenFile(deckFile);
      assert.deepEqual([opened.name, opened.type, String(opened.data)], ['my deck.json', 'application/json', '{}']);
    });

    await check('Update check compares versions by number', () => {
      assert.equal(isNewerVersion('0.17.0', '0.16.1'), true);
      assert.equal(isNewerVersion('v0.16.10', '0.16.9'), true);
      assert.equal(isNewerVersion('0.16.1', '0.16.1'), false);
      assert.equal(isNewerVersion('0.9.0', '0.16.1'), false);
      assert.equal(isNewerVersion('', '0.16.1'), false);
    });

    await check('resolveServerBinary checks env, packaged resource, local bin, and repo root in order', () => {
      const fakeRoot = path.join(tempDir, 'resolve-test');
      const fakeElectron = path.join(fakeRoot, 'electron');
      const fakeResources = path.join(fakeRoot, 'resources');
      const envBin = path.join(fakeRoot, 'custom-bin');
      const pkgLinux = path.join(fakeResources, 'bin', 'proxypress-server');
      const pkgWin = path.join(fakeResources, 'bin', 'proxypress-server.exe');
      const localBin = path.join(fakeElectron, 'bin', 'proxypress-server');
      const rootBin = path.join(fakeRoot, 'proxypress-server');

      for (const f of [envBin, pkgLinux, pkgWin, localBin, rootBin]) {
        fs.mkdirSync(path.dirname(f), { recursive: true });
        fs.writeFileSync(f, '');
      }

      assert.equal(
        resolveServerBinary({ env: { PROXYPRESS_SERVER_BIN: envBin }, platform: 'linux', isPackaged: true, resourcesPath: fakeResources, baseDir: fakeElectron }),
        envBin
      );
      assert.equal(
        resolveServerBinary({ env: {}, platform: 'linux', isPackaged: true, resourcesPath: fakeResources, baseDir: fakeElectron }),
        pkgLinux
      );
      assert.equal(
        resolveServerBinary({ env: {}, platform: 'win32', isPackaged: true, resourcesPath: fakeResources, baseDir: fakeElectron }),
        pkgWin
      );
      assert.equal(
        resolveServerBinary({ env: {}, platform: 'linux', isPackaged: false, resourcesPath: fakeResources, baseDir: fakeElectron }),
        localBin
      );

      fs.rmSync(localBin);
      assert.equal(
        resolveServerBinary({ env: {}, platform: 'linux', isPackaged: false, resourcesPath: fakeResources, baseDir: fakeElectron }),
        rootBin
      );

      fs.rmSync(rootBin);
      assert.throws(
        () => resolveServerBinary({ env: {}, platform: 'linux', isPackaged: false, resourcesPath: fakeResources, baseDir: fakeElectron }),
        /Could not locate proxypress-server/
      );
    });

    const binaryPath = buildOrFindBinary(tempDir);
    const cacheDir = path.join(tempDir, 'cache');

    await check('Desktop sidecar starts on an ephemeral port and emits PROXYPRESS_READY', async () => {
      srv = await startServer(0, { binaryPath, cacheDir });
      assert.ok(Number.isInteger(srv.port) && srv.port > 0);
      assert.equal(srv.url, `http://127.0.0.1:${srv.port}`);
      assert.equal(typeof srv.server?.close, 'function');
      assert.ok(srv.child && srv.child.pid > 0);
    });

    if (srv) {
      await check('Desktop server serves healthz, security headers, CSP without cdnjs, and weak ETag 304', async () => {
        const hz = await httpRequest(srv.url, 'GET', '/healthz');
        assert.equal(hz.status, 200);
        assert.equal(hz.body.toString('utf8'), 'ok');

        const r1 = await httpRequest(srv.url, 'GET', '/');
        assert.equal(r1.status, 200);
        assert.equal(r1.headers['x-content-type-options'], 'nosniff');
        assert.equal(r1.headers['x-frame-options'], 'DENY');
        assert.ok(r1.headers['content-security-policy']);
        assert.ok(!r1.headers['content-security-policy'].includes('cdnjs.cloudflare.com'));
        assert.ok(r1.headers['etag']);

        const r304 = await httpRequest(srv.url, 'GET', '/', {
          headers: { 'If-None-Match': 'W/' + r1.headers['etag'] }
        });
        assert.equal(r304.status, 304);
      });

      await check('Desktop server serves asset manifest, studio3 templates, local jsPDF, and rejects malformed asset URLs', async () => {
        const resAssets = await httpRequest(srv.url, 'GET', '/assets/manifest.json');
        assert.equal(resAssets.status, 200);
        const assets = JSON.parse(resAssets.body.toString('utf8'));
        assert.ok(Array.isArray(assets.fonts));
        assert.ok(Array.isArray(assets.frames));

        const resMan = await httpRequest(srv.url, 'GET', '/assets/studio3/manifest.json');
        assert.equal(resMan.status, 200);
        const man = JSON.parse(resMan.body.toString('utf8'));
        assert.ok(man['letter-landscape']?.file);

        const resTpl = await httpRequest(srv.url, 'GET', '/assets/studio3/' + man['letter-landscape'].file);
        assert.equal(resTpl.status, 200);
        assert.ok(resTpl.body.length > 1000);

        const resPdf = await httpRequest(srv.url, 'GET', '/assets/vendor/jspdf.umd.min.js');
        assert.equal(resPdf.status, 200);
        assert.ok(resPdf.body.length > 1000);

        const resBad = await httpRequest(srv.url, 'GET', '/assets/%ZZ');
        assert.ok([400, 404].includes(resBad.status));
      });

      await check('Desktop mode disables server-only multi-user routes', async () => {
        for (const route of ['/shares', '/account/me', '/art', '/login']) {
          const res = await httpRequest(srv.url, 'GET', route);
          assert.equal(res.status, 404, `expected 404 for ${route}, got ${res.status}`);
        }
      });

      await check('Relay rejects unknown paths, disallowed methods, oversized bodies, and accepts chunked POST in desktop mode', async () => {
        for (const [method, url, expected] of [
          ['GET', '/sf/account', 404],
          ['POST', '/sf/cards/search', 404],
          ['GET', '/mpc/admin/', 404],
          ['DELETE', '/sf/cards/named', 405],
          ['HEAD', '/sf/cards/named?exact=Sol+Ring', 405],
          ['HEAD', '/mpc/2/sources/', 405],
          ['HEAD', '/deck?u=https://moxfield.com/decks/abc', 405],
          ['HEAD', '/suggest/sol-ring', 405],
          ['GET', '/suggest/https:%2f%2fevil.example', 404],
          ['GET', '/deck?u=https://evil.example/decks/1', 400]
        ]) {
          const res = await httpRequest(srv.url, method, url);
          assert.equal(res.status, expected, `${method} ${url}: expected ${expected}, got ${res.status}`);
        }

        const big = Buffer.alloc(256 * 1024 + 1, 0x61);
        const resBig = await httpRequest(srv.url, 'POST', '/sf/cards/collection', {
          headers: { 'Content-Type': 'application/json', 'Content-Length': String(big.length) },
          body: big
        });
        assert.equal(resBig.status, 413);

        const resChunked = await httpRequest(srv.url, 'POST', '/sf/cards/collection', {
          headers: { 'Content-Type': 'application/json', 'Transfer-Encoding': 'chunked' },
          chunkedBody: '{}'
        });
        assert.equal(resChunked.status, 400);
      });

      await check('Port collision rejects cleanly and falls back to an ephemeral port', async () => {
        await assert.rejects(
          startServer(srv.port, { binaryPath, cacheDir }),
          /exited before ready/
        );
        fallbackSrv = await startServer(srv.port, { binaryPath, cacheDir }).catch(
          () => startServer(0, { binaryPath, cacheDir })
        );
        assert.ok(fallbackSrv.port > 0 && fallbackSrv.port !== srv.port);
        const hz = await httpRequest(fallbackSrv.url, 'GET', '/healthz');
        assert.equal(hz.status, 200);
        await fallbackSrv.server.close();
        fallbackSrv = null;
      });

      await check('Closing sidecar stdin shuts down the Go server cleanly', async () => {
        const child = srv.child;
        await srv.server.close();
        srv = null;
        assert.equal(child.exitCode, 0);
      });
    }
  } finally {
    if (fallbackSrv?.server) {
      try { await fallbackSrv.server.close(); } catch {}
    }
    if (srv?.server) {
      try { await srv.server.close(); } catch {}
    }
    fs.rmSync(tempDir, { recursive: true, force: true });
  }

  if (failures.length) {
    console.error(failures.join('\n'));
    process.exitCode = 1;
  }
})();

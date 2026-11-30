// SPDX-License-Identifier: GPL-3.0-or-later
let app, BrowserWindow, shell, Menu, protocol, net;
try {
  ({ app, BrowserWindow, shell, Menu, protocol, net } = require('electron'));
} catch {}
const http = require('node:http');
const fs = require('node:fs');
const fsp = fs.promises;
const path = require('node:path');
const crypto = require('node:crypto');
const MAX_BODY = 256 * 1024, MAX_UPSTREAM = 20 * 1024 * 1024, MAX_CACHE_FILES = 60000, MEM_CACHE_BYTES = 48 * 1024 * 1024;
const CARD_TTL = 14 * 86400, SEARCH_TTL = 3 * 86400, MPC_TTL = 2 * 86400, SYMBOL_TTL = 14 * 86400, DECK_TTL = 1800;
const MPC_PATHS = new Set(['2/editorSearch/', '2/cards/', '2/sources/', '2/cardbacks/', '2/languages/', '2/DFCPairs/']);
const memCache = new Map();
let memCacheBytes = 0;
const inflight = new Map();
let lastCachePrune = Date.now() / 1000;
let sfQueue = Promise.resolve();
let sfLastCall = 0;
let pageCache = { mtimeMs: 0, html: null, csp: '', etag: '' };
let ogCache = { sig: '', body: null, etag: '' };
let manifestCache = { sig: '', body: null, etag: '' };

function logError(msg, err) {
  if (typeof console !== 'undefined' && console.error) console.error(msg, err);
}

async function readUpstream(response, limit = MAX_UPSTREAM) {
  const chunks = []; let size = 0;
  for await (const chunk of response.body || []) {
    size += chunk.length;
    if (size > limit) throw new Error('Response too large');
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}

function configureNavigation(win, serverUrl) {
  const external = target => { if (/^https?:\/\//i.test(target)) shell.openExternal(target); };
  win.webContents.setWindowOpenHandler(({ url: target }) => { external(target); return { action: 'deny' }; });
  const navigate = (event, target) => {
    try { if (new URL(target).origin === serverUrl) return; } catch {}
    event.preventDefault(); external(target);
  };
  win.webContents.on('will-navigate', navigate);
  win.webContents.on('will-redirect', navigate);
}

function getResourcePath(...subpaths) {
  if (app && app.isPackaged) {
    const packaged = path.join(process.resourcesPath, ...subpaths);
    if (fs.existsSync(packaged)) return packaged;
    const asar = path.join(__dirname, ...subpaths);
    if (fs.existsSync(asar)) return asar;
  }
  const local = path.join(__dirname, ...subpaths);
  if (fs.existsSync(local)) return local;
  const parent = path.join(__dirname, '..', ...subpaths);
  if (fs.existsSync(parent)) return parent;
  return local;
}

const htmlFile = getResourcePath('proxy-press.html');
const ogImage = getResourcePath('og.png');
const assetsDir = getResourcePath('assets');
const runtimeAssetsDir = getResourcePath('runtime-assets');
const cacheDir = app ? path.join(app.getPath('userData'), 'cache') : path.join(__dirname, 'cache');
try { fs.mkdirSync(cacheDir, { recursive: true }); } catch {}

const ASSET_TYPES = {
  '.ttf': 'font/ttf',
  '.otf': 'font/otf',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.png': 'image/png',
  '.svg': 'image/svg+xml',
  '.json': 'application/json',
  '.studio3': 'application/octet-stream',
  '.js': 'application/javascript; charset=utf-8'
};

function isBundledAsset(rel) {
  if (rel.split('/').includes('..')) return false;
  return rel === 'vendor/jspdf.umd.min.js'
    || /^(?:studio3\/(?:borderless\/)?[^/]+\.(?:json|studio3)|vendor\/fonts\/[^/]+\.woff2)$/.test(rel);
}

function pageCsp(htmlContent) {
  const hashes = [...htmlContent.matchAll(/<script>(.*?)<\/script>/gs)]
    .map(m => `'sha256-${crypto.createHash('sha256').update(m[1]).digest('base64')}'`)
    .join(' ');
  return [
    "default-src 'self'",
    `script-src 'self' ${hashes}`,
    "style-src 'self' 'unsafe-inline'",
    "font-src 'self'",
    "img-src 'self' data: blob: https://cards.scryfall.io https://svgs.scryfall.io https://img.mpcautofill.com https://cdn.mpcautofill.com",
    "connect-src 'self' data: blob: https://api.scryfall.com https://cards.scryfall.io https://img.mpcautofill.com https://cdn.mpcautofill.com",
    "object-src 'none'",
    "base-uri 'none'",
    "form-action 'self'",
    "frame-ancestors 'none'"
  ].join('; ');
}

function etagMatches(inm, etag) {
  if (!inm || !etag) return false;
  const target = etag.startsWith('W/') ? etag.slice(2) : etag;
  for (const part of String(inm).split(',')) {
    let cand = part.trim();
    if (cand === '*') return true;
    if (cand.startsWith('W/')) cand = cand.slice(2);
    if (cand === target) return true;
  }
  return false;
}

function sendResponse(req, res, status, body, ctype, extra = {}) {
  const etag = extra.ETag || extra.etag;
  const inm = req?.headers?.['if-none-match'];
  if (status === 200 && etagMatches(inm, etag)) {
    const h304 = {};
    for (const k of ['ETag', 'Cache-Control', 'Vary']) {
      if (extra[k]) h304[k] = extra[k];
    }
    res.writeHead(304, h304);
    return res.end();
  }
  const headers = {
    'Content-Type': ctype,
    'Cache-Control': 'no-store',
    'X-Content-Type-Options': 'nosniff',
    'Referrer-Policy': 'no-referrer',
    'X-Frame-Options': 'DENY',
    'Cross-Origin-Resource-Policy': 'same-origin',
    'Permissions-Policy': 'camera=(), microphone=(), geolocation=(), payment=(), usb=()',
    ...extra
  };
  res.writeHead(status, headers);
  return res.end(req?.method === 'HEAD' ? undefined : body);
}

function assetManifest() {
  const fonts = [];
  const frames = [];
  const fontDir = path.join(assetsDir, 'fonts');
  const frameDir = path.join(assetsDir, 'frames');
  try {
    if (fs.existsSync(fontDir) && fs.statSync(fontDir).isDirectory()) {
      for (const file of fs.readdirSync(fontDir)) {
        if (['.ttf', '.otf', '.woff', '.woff2'].includes(path.extname(file).toLowerCase())) {
          fonts.push(file);
        }
      }
      fonts.sort();
    }
  } catch {}
  try {
    if (fs.existsSync(frameDir) && fs.statSync(frameDir).isDirectory()) {
      for (const name of fs.readdirSync(frameDir)) {
        try {
          const d = path.join(frameDir, name);
          const stylePath = path.join(d, 'style');
          if (fs.statSync(d).isDirectory() && fs.existsSync(stylePath)) {
            const files = fs.readdirSync(d).filter(f => {
              try { return fs.statSync(path.join(d, f)).isFile(); } catch { return false; }
            }).sort();
            const style = fs.readFileSync(stylePath, 'utf8');
            frames.push({ name, files, style });
          }
        } catch {}
      }
      frames.sort((a, b) => a.name.localeCompare(b.name));
    }
  } catch {}
  return { fonts, frames };
}

async function assetManifestData() {
  const fontDir = path.join(assetsDir, 'fonts');
  const frameDir = path.join(assetsDir, 'frames');
  const parts = [];
  for (const d of [fontDir, frameDir]) {
    try { parts.push(`${d}:${(await fsp.stat(d)).mtimeMs}`); } catch { parts.push(`${d}:0`); }
  }
  let frameNames = [];
  try {
    frameNames = (await fsp.readdir(frameDir)).sort();
    for (const name of frameNames) {
      const d = path.join(frameDir, name);
      try {
        const st = await fsp.stat(d);
        if (!st.isDirectory()) continue;
        let smt = 0;
        try { smt = (await fsp.stat(path.join(d, 'style'))).mtimeMs; } catch {}
        parts.push(`${name}:${st.mtimeMs}:${smt}`);
      } catch {}
    }
  } catch {}
  const sig = parts.join('|');
  if (manifestCache.body !== null && manifestCache.sig === sig) {
    return manifestCache;
  }
  const fonts = [];
  try {
    const names = await fsp.readdir(fontDir);
    for (const file of names) {
      if (['.ttf', '.otf', '.woff', '.woff2'].includes(path.extname(file).toLowerCase())) fonts.push(file);
    }
    fonts.sort();
  } catch {}
  const frames = [];
  for (const name of frameNames) {
    const d = path.join(frameDir, name);
    const stylePath = path.join(d, 'style');
    try {
      const st = await fsp.stat(d);
      if (!st.isDirectory()) continue;
      const style = await fsp.readFile(stylePath, 'utf8');
      const entries = await fsp.readdir(d);
      const files = [];
      for (const f of entries) {
        try { if ((await fsp.stat(path.join(d, f))).isFile()) files.push(f); } catch {}
      }
      files.sort();
      frames.push({ name, files, style });
    } catch {}
  }
  frames.sort((a, b) => a.name.localeCompare(b.name));
  const body = JSON.stringify({ fonts, frames });
  const etag = makeEtag(body);
  manifestCache = { sig, body, etag };
  return manifestCache;
}

function safeAssetPath(reqRoute) {
  let rel;
  try { rel = decodeURIComponent(reqRoute.slice('/assets/'.length)); } catch { return null; }
  if (rel.includes('\0')) return null;
  const roots = isBundledAsset(rel) ? [runtimeAssetsDir, assetsDir] : [assetsDir];
  for (const root of roots) {
    let rootReal, full;
    try {
      rootReal = fs.realpathSync(root);
      full = fs.realpathSync(path.join(root, rel));
    } catch { continue; }
    if (!full.startsWith(rootReal + path.sep)) continue;
    try {
      if (!fs.statSync(full).isFile()) continue;
    } catch { continue; }
    const ext = path.extname(full).toLowerCase();
    const ctype = ASSET_TYPES[ext] || (path.basename(full) === 'style' ? 'text/plain; charset=utf-8' : null);
    if (ctype) return { full, ctype };
  }
  return null;
}

function cacheKey(key) {
  return path.join(cacheDir, crypto.createHash('sha256').update(key).digest('hex') + '.json');
}

function makeEtag(data) {
  return `"${crypto.createHash('sha256').update(data).digest('hex').slice(0, 16)}"`;
}

function cacheMemPut(key, ts, data, serialized = null) {
  const isStr = typeof data === 'string';
  const stored = isStr ? data : (serialized !== null ? serialized : JSON.stringify(data));
  const size = Buffer.byteLength(stored, 'utf8');
  if (size > 256 * 1024) return;
  const prev = memCache.get(key);
  if (prev) { memCacheBytes -= prev.size; memCache.delete(key); }
  while (memCache.size && memCacheBytes + size > MEM_CACHE_BYTES) {
    const oldestKey = memCache.keys().next().value;
    memCacheBytes -= memCache.get(oldestKey).size;
    memCache.delete(oldestKey);
  }
  memCache.set(key, { ts, stored, size, isJson: !isStr });
  memCacheBytes += size;
}

async function cacheGet(key, ttlSec = SEARCH_TTL) {
  const now = Date.now() / 1000;
  const mem = memCache.get(key);
  if (mem) {
    if (now - mem.ts < ttlSec) {
      memCache.delete(key);
      memCache.set(key, mem);
      return mem.isJson ? JSON.parse(mem.stored) : mem.stored;
    }
    memCacheBytes -= mem.size;
    memCache.delete(key);
  }
  try {
    const raw = await fsp.readFile(cacheKey(key), 'utf8');
    const [ts, data] = JSON.parse(raw);
    if (now - ts < ttlSec) {
      cacheMemPut(key, ts, data);
      return data;
    }
  } catch {}
  return null;
}

async function pruneDiskCache(now) {
  try {
    const all = await fsp.readdir(cacheDir);
    const stats = [];
    for (let i = 0; i < all.length; i += 64) {
      const batch = all.slice(i, i + 64);
      const results = await Promise.all(batch.map(async n => {
        const p = path.join(cacheDir, n);
        try {
          const m = (await fsp.stat(p)).mtimeMs / 1000;
          if (n.endsWith('.tmp')) {
            if (now - m > 3600) await fsp.unlink(p).catch(() => {});
            return null;
          }
          if (!n.endsWith('.json')) return null;
          return { p, m };
        } catch { return null; }
      }));
      for (const r of results) if (r) stats.push(r);
    }
    stats.sort((a, b) => a.m - b.m);
    for (let i = 0; i < stats.length; i++) {
      if (now - stats[i].m > CARD_TTL || stats.length - i > MAX_CACHE_FILES) {
        try { await fsp.unlink(stats[i].p); } catch {}
      }
    }
  } catch {}
}

function cachePut(key, data) {
  const now = Date.now() / 1000;
  const serialized = typeof data === 'string' ? null : JSON.stringify(data);
  cacheMemPut(key, now, data, serialized);
  const f = cacheKey(key);
  const tmp = `${f}.${process.pid}.${Math.random().toString(36).slice(2, 8)}.tmp`;
  const payload = serialized !== null ? `[${now},${serialized}]` : JSON.stringify([now, data]);
  const writePromise = fsp.writeFile(tmp, payload, 'utf8')
    .then(() => fsp.rename(tmp, f))
    .catch(() => { fsp.unlink(tmp).catch(() => {}); });
  if (now - lastCachePrune > 3600) {
    lastCachePrune = now;
    pruneDiskCache(now);
  }
  return writePromise;
}

function singleflight(key, fn) {
  let p = inflight.get(key);
  if (!p) {
    p = Promise.resolve().then(fn).finally(() => inflight.delete(key));
    inflight.set(key, p);
  }
  return p;
}

function identKey(ident) {
  const norm = {};
  for (const k of Object.keys(ident).sort()) {
    norm[k] = String(ident[k]).toLowerCase();
  }
  return 'id:' + JSON.stringify(norm);
}

function identMatches(card, ident) {
  if ('id' in ident) return String(card.id || '').toLowerCase() === String(ident.id).toLowerCase();
  if ('oracle_id' in ident) return String(card.oracle_id || '').toLowerCase() === String(ident.oracle_id).toLowerCase();
  if ('illustration_id' in ident) return String(card.illustration_id || '').toLowerCase() === String(ident.illustration_id).toLowerCase();
  if ('mtgo_id' in ident) return String(card.mtgo_id ?? '') === String(ident.mtgo_id);
  if ('multiverse_id' in ident) return Array.isArray(card.multiverse_ids) && card.multiverse_ids.includes(ident.multiverse_id);
  if ('collector_number' in ident) {
    return String(card.set || '').toLowerCase() === String(ident.set || '').toLowerCase()
      && String(card.collector_number || '').toLowerCase() === String(ident.collector_number).toLowerCase();
  }
  const n = String(ident.name || '').toLowerCase();
  const nameOk = String(card.name || '').toLowerCase() === n
    || (card.card_faces || []).some(f => String(f.name || '').toLowerCase() === n);
  const setOk = !('set' in ident) || String(card.set || '').toLowerCase() === String(ident.set).toLowerCase();
  return nameOk && setOk;
}

function waitSfSlot() {
  sfQueue = sfQueue.catch(() => {}).then(async () => {
    const wait = 100 - (Date.now() - sfLastCall);
    if (wait > 0 && typeof setTimeout === 'function') await new Promise(r => setTimeout(r, wait));
    sfLastCall = Date.now();
  });
  return sfQueue;
}

async function handleMpc(req, res, method, reqPath, body) {
  const targetUrl = 'https://mpcfill.com' + reqPath.slice('/mpc'.length);
  const bodyHash = crypto.createHash('sha256').update(body || Buffer.alloc(0)).digest('hex');
  const cKey = `mpc:${method}:${reqPath}:${bodyHash}`;
  const hit = await cacheGet(cKey, MPC_TTL);
  if (hit !== null) {
    const hdrs = method === 'GET' ? { 'Cache-Control': 'private, max-age=86400', 'ETag': makeEtag(hit) } : {};
    return sendResponse(req, res, 200, hit, 'application/json', hdrs);
  }
  try {
    const result = await singleflight(cKey, async () => {
      const again = await cacheGet(cKey, MPC_TTL);
      if (again !== null) return { status: 200, text: again };
      const headers = {
        'User-Agent': 'ProxyPress/1.0',
        'Accept': 'application/json'
      };
      if (body) headers['Content-Type'] = 'application/json';
      const upstream = await fetch(targetUrl, {
        method,
        headers,
        signal: AbortSignal.timeout(60000), redirect: 'error',
        body: body && body.length ? body : undefined
      });
      let text = (await readUpstream(upstream)).toString('utf8');
      if (upstream.status === 200) {
        await cachePut(cKey, text);
      } else {
        try { JSON.parse(text); } catch { text = JSON.stringify({ name: 'Relay error', message: `mpcfill.com returned HTTP ${upstream.status}` }); }
      }
      return { status: upstream.status, text };
    });
    const hdrs = method === 'GET' && result.status === 200 ? { 'Cache-Control': 'private, max-age=86400', 'ETag': makeEtag(result.text) } : {};
    return sendResponse(req, res, result.status, result.text, 'application/json', hdrs);
  } catch (err) {
    return sendResponse(req, res, 502, JSON.stringify({ name: 'Relay error', message: 'Could not reach mpcfill.com' }), 'application/json');
  }
}

async function handleSfCollection(req, res, body) {
  let ids = null;
  try { ids = JSON.parse((body || Buffer.alloc(0)).toString('utf8')).identifiers; } catch {}
  if (!Array.isArray(ids) || !ids.length || ids.length > 75 || !ids.every(i => i && typeof i === 'object' && !Array.isArray(i))) {
    return sendResponse(req, res, 400, JSON.stringify({ object: 'error', details: 'Bad identifiers' }), 'application/json');
  }
  const found = [], miss = [];
  for (const ident of ids) {
    const hit = await cacheGet(identKey(ident), CARD_TTL);
    if (hit && typeof hit === 'object') found.push(hit);
    else miss.push(ident);
  }
  let notFound = [];
  if (miss.length) {
    await waitSfSlot();
    const upstream = await fetch('https://api.scryfall.com/cards/collection', {
      method: 'POST',
      headers: { 'User-Agent': 'ProxyPress/1.0', 'Accept': 'application/json', 'Content-Type': 'application/json' },
      signal: AbortSignal.timeout(60000), redirect: 'error',
      body: JSON.stringify({ identifiers: miss })
    });
    const text = (await readUpstream(upstream)).toString('utf8');
    if (upstream.status !== 200) {
      return sendResponse(req, res, upstream.status, text, 'application/json');
    }
    const j = JSON.parse(text);
    const data = j.data || [];
    for (const card of data) {
      if (card && card.id) cachePut(identKey({ id: card.id }), card);
      found.push(card);
    }
    for (const ident of miss) {
      const matched = data.find(card => card && identMatches(card, ident));
      if (matched) cachePut(identKey(ident), matched);
    }
    notFound = j.not_found || [];
  }
  return sendResponse(req, res, 200, JSON.stringify({ object: 'list', not_found: notFound, data: found }), 'application/json');
}

async function handleSf(req, res, method, reqPath, body) {
  if (method === 'POST' && reqPath.split('?')[0] === '/sf/cards/collection') {
    try { return await handleSfCollection(req, res, body); }
    catch {
      return sendResponse(req, res, 502, JSON.stringify({ message: 'Could not reach Scryfall' }), 'application/json');
    }
  }
  const targetUrl = 'https://api.scryfall.com' + reqPath.slice('/sf'.length);
  const route = reqPath.slice('/sf'.length).split('?')[0];
  const isSearch = route === '/cards/search' || route === '/cards/autocomplete';
  const ttl = isSearch ? SEARCH_TTL : CARD_TTL;
  const maxAge = isSearch ? 3600 : 86400;
  const bodyHash = method === 'POST' ? ':' + crypto.createHash('sha256').update(body || Buffer.alloc(0)).digest('hex') : '';
  const cKey = `sf:${method}:${targetUrl}${bodyHash}`;
  const cacheHit = await cacheGet(cKey, ttl);
  if (cacheHit) {
    const hdrs = method === 'GET' ? { 'Cache-Control': `private, max-age=${maxAge}`, 'ETag': makeEtag(cacheHit) } : {};
    return sendResponse(req, res, 200, cacheHit, 'application/json', hdrs);
  }
  try {
    const result = await singleflight(cKey, async () => {
      const again = await cacheGet(cKey, ttl);
      if (again) return { status: 200, text: again };
      await waitSfSlot();
      const headers = {
        'User-Agent': 'ProxyPress/1.0',
        'Accept': 'application/json'
      };
      if (body) headers['Content-Type'] = 'application/json';
      const upstream = await fetch(targetUrl, {
        method,
        headers,
        signal: AbortSignal.timeout(60000), redirect: 'error',
        body: body && body.length ? body : undefined
      });
      const text = (await readUpstream(upstream)).toString('utf8');
      if (upstream.status === 200) await cachePut(cKey, text);
      return { status: upstream.status, text };
    });
    // Same as the Python relay: an empty result is a 200 carrying Scryfall's error object.
    let status = result.status, text = result.text, isErr = false;
    if (status === 404) {
      try {
        const parsed = JSON.parse(text);
        if (parsed && parsed.object === 'error') {
          if (parsed.status === undefined) { parsed.status = 404; text = JSON.stringify(parsed); }
          status = 200; isErr = true;
        }
      } catch {}
    }
    const hdrs = method === 'GET' && status === 200 && !isErr ? { 'Cache-Control': `private, max-age=${maxAge}`, 'ETag': makeEtag(text) } : {};
    return sendResponse(req, res, status, text, 'application/json', hdrs);
  } catch (err) {
    return sendResponse(req, res, 502, JSON.stringify({ message: 'Could not reach Scryfall' }), 'application/json');
  }
}

async function handleSym(req, res, reqPath) {
  const name = reqPath.slice('/sym/'.length);
  const cKey = 'sym:' + name;
  const isIndex = name === 'index.json';
  const ctype = isIndex ? 'application/json' : 'image/svg+xml';
  const extraBase = isIndex
    ? { 'Cache-Control': 'private, max-age=86400' }
    : { 'Cache-Control': 'private, max-age=2592000, immutable', 'Content-Security-Policy': "default-src 'none'; style-src 'unsafe-inline'" };
  const hit = await cacheGet(cKey, SYMBOL_TTL);
  if (hit) {
    return sendResponse(req, res, 200, hit, ctype, { ...extraBase, 'ETag': makeEtag(hit) });
  }

  try {
    const out = await singleflight(cKey, async () => {
      const again = await cacheGet(cKey, SYMBOL_TTL);
      if (again) return { status: 200, body: again };
      if (isIndex) {
        await waitSfSlot();
        const upstream = await fetch('https://api.scryfall.com/symbology', { headers: { 'Accept': 'application/json', 'User-Agent': 'ProxyPress/1.0' }, signal: AbortSignal.timeout(30000), redirect: 'error' });
        if (!upstream.ok) throw new Error('Symbology unavailable');
        const data = JSON.parse((await readUpstream(upstream)).toString('utf8'));
        const map = {};
        for (const s of data.data || []) {
          if (typeof s.svg_uri === 'string' && /^https:\/\/svgs\.scryfall\.io\/card-symbols\/[A-Z0-9]{1,12}\.svg(\?\d+)?$/.test(s.svg_uri)) {
            const rawName = s.svg_uri.split('/').pop().split('?')[0];
            map[s.symbol] = '/sym/' + rawName;
          }
        }
        const body = JSON.stringify(map);
        await cachePut(cKey, body);
        return { status: 200, body };
      } else {
        const upstream = await fetch('https://svgs.scryfall.io/card-symbols/' + encodeURIComponent(name), { headers: { 'User-Agent': 'ProxyPress/1.0' }, signal: AbortSignal.timeout(30000), redirect: 'error' });
        if (!upstream.ok) return { status: upstream.status, body: 'Not found' };
        const svg = (await readUpstream(upstream, 256 * 1024)).toString('utf8');
        if (!svg.slice(0, 2048).includes('<svg')) return { status: 502, body: 'Invalid symbol SVG' };
        await cachePut(cKey, svg);
        return { status: 200, body: svg };
      }
    });
    if (out.status !== 200) return sendResponse(req, res, out.status, out.body, 'text/plain');
    return sendResponse(req, res, 200, out.body, ctype, { ...extraBase, 'ETag': makeEtag(out.body) });
  } catch (err) {
    return sendResponse(req, res, 502, 'Error reaching Scryfall symbology', 'text/plain');
  }
}

async function handleSuggestions(req, res, slug) {
  if (!/^[a-z0-9][a-z0-9-]{0,159}$/.test(slug)) {
    return sendResponse(req, res, 404, 'Not found', 'text/plain');
  }
  const key = 'suggest:' + slug, hit = await cacheGet(key, SEARCH_TTL);
  if (hit) {
    return sendResponse(req, res, 200, hit, 'application/json', { 'Cache-Control': 'private, max-age=86400', 'ETag': makeEtag(hit) });
  }
  try {
    const result = await singleflight(key, async () => {
      const again = await cacheGet(key, SEARCH_TTL);
      if (again) return again;
      const upstream = await fetch(`https://json.edhrec.com/pages/cards/${slug}.json`, { headers: { 'Accept': 'application/json', 'User-Agent': 'ProxyPress/1.0' }, signal: AbortSignal.timeout(20000), redirect: 'error' });
      if (upstream.status !== 404 && !upstream.ok) throw new Error('Suggestions unavailable');
      const data = upstream.status === 404 ? {} : JSON.parse((await readUpstream(upstream, 2 * 1024 * 1024)).toString('utf8')), cards = new Map();
      const add = (name, score, kind) => { if (typeof name === 'string' && name.length && name.length <= 300 && !cards.has(name)) cards.set(name, { name, score, kind }); };
      (data.similar || []).slice(0, 24).forEach((name, i) => add(name, 80 - i, 'Similar card'));
      for (const group of data.container?.json_dict?.cardlists || []) {
        const base = { highliftcards: 60, topcards: 30 }[group.tag];
        if (base) (group.cardviews || []).slice(0, 20).forEach((card, i) => add(card.name, base - i, 'Often played together'));
      }
      const out = JSON.stringify({ cards: [...cards.values()].slice(0, 64) });
      await cachePut(key, out);
      return out;
    });
    return sendResponse(req, res, 200, result, 'application/json', { 'Cache-Control': 'private, max-age=86400', 'ETag': makeEtag(result) });
  } catch {
    return sendResponse(req, res, 502, JSON.stringify({ message: 'Suggestions are unavailable right now' }), 'application/json');
  }
}

async function handleDeck(req, res, parsedUrl) {
  const deckUrl = (parsedUrl.searchParams?.get('u') || '').trim();
  const m = deckUrl.match(/^https?:\/\/(?:www\.)?(moxfield|archidekt)\.com\/decks\/([A-Za-z0-9_-]{1,40})(?:[/?#]|$)/);
  if (!m) {
    return sendResponse(req, res, 400, JSON.stringify({ message: 'Paste a Moxfield or Archidekt deck link' }), 'application/json');
  }
  const [, site, deckId] = m;
  const cKey = `deck:v2:${site}:${deckId}`;
  const hit = await cacheGet(cKey, DECK_TTL);
  if (hit) {
    return sendResponse(req, res, 200, hit, 'application/json', { 'Cache-Control': 'private, max-age=300' });
  }
  const apiUrl = site === 'moxfield'
    ? `https://api2.moxfield.com/v2/decks/all/${deckId}`
    : `https://archidekt.com/api/decks/${deckId}/`;
  const siteTitle = site[0].toUpperCase() + site.slice(1);

  try {
    const result = await singleflight(cKey, async () => {
      const again = await cacheGet(cKey, DECK_TTL);
      if (again) return { status: 200, body: again };
      const upstream = await fetch(apiUrl, { headers: { 'User-Agent': 'ProxyPress/1.0', 'Accept': 'application/json' }, signal: AbortSignal.timeout(30000), redirect: 'error' });
      if (!upstream.ok) {
        const msg = (upstream.status === 403 || upstream.status === 404)
          ? 'Deck not found or not public'
          : `${siteTitle} returned ${upstream.status}`;
        return { status: 502, body: JSON.stringify({ message: msg }) };
      }
      const j = JSON.parse((await readUpstream(upstream)).toString('utf8'));
      const lines = [], rows = [];
      const fmt = (q, n, st, cn) => `${q} ${n}` + (typeof st === 'string' && st && cn ? ` (${st.toUpperCase()}) ${cn}` : '');
      const add = (q, n, st, cn, section) => {
        if (typeof n !== 'string' || !n.trim()) return;
        const sourceLine = fmt(q, n, st, cn);
        lines.push(sourceLine);
        rows.push({ sourceLine, section });
      };
      if (site === 'moxfield') {
        for (const board of ['commanders', 'companions', 'signatureSpells', 'mainboard', 'sideboard', 'attractions', 'stickers', 'contraptions']) {
          const boardData = j[board];
          if (!boardData || typeof boardData !== 'object' || Array.isArray(boardData)) continue;
          for (const v of Object.values(boardData)) {
            if (!v || typeof v !== 'object') continue;
            const c = v.card || {};
            add(v.quantity ?? 1, c.name || '', c.set || '', c.cn || '', board);
          }
        }
      } else {
        const skip = new Set((j.categories || []).filter(c => c && !c.includedInDeck && c.name !== 'Sideboard').map(c => c.name));
        for (const c of j.cards || []) {
          if (!c || typeof c !== 'object') continue;
          if ((c.categories || []).some(name => skip.has(name))) continue;
          const cd = c.card || {}, ed = cd.edition || {};
          add(c.quantity ?? 1, cd.oracleCard?.name || cd.name || '', ed.editioncode || '', cd.collectorNumber || '', (c.categories || []).filter(name => typeof name === 'string').join(', '));
        }
      }
      const out = JSON.stringify({ name: j.name || '', text: lines.join('\n'), version: 2, rows });
      await cachePut(cKey, out);
      return { status: 200, body: out };
    });
    const hdrs = result.status === 200 ? { 'Cache-Control': 'private, max-age=300' } : {};
    return sendResponse(req, res, result.status, result.body, 'application/json', hdrs);
  } catch (err) {
    return sendResponse(req, res, 502, JSON.stringify({ message: `Could not reach ${siteTitle}` }), 'application/json');
  }
}

function startServer(port = 0) {
  return new Promise((resolve, reject) => {
    const server = http.createServer(async (req, res) => {
      try {
        let parsed;
        try {
          parsed = new URL(req.url, 'http://127.0.0.1');
        } catch {
          return sendResponse(req, res, 400, 'Bad request', 'text/plain');
        }
        const reqPath = parsed.pathname;
        const isRead = req.method === 'GET' || req.method === 'HEAD';

        if (isRead && (reqPath === '/' || reqPath === '/proxy-press.html')) {
          try {
            const st = await fsp.stat(htmlFile);
            if (pageCache.html === null || pageCache.mtimeMs !== st.mtimeMs) {
              const html = await fsp.readFile(htmlFile, 'utf8');
              pageCache = { mtimeMs: st.mtimeMs, html, csp: pageCsp(html), etag: makeEtag(html) };
            }
            return sendResponse(req, res, 200, pageCache.html, 'text/html; charset=utf-8', {
              'Content-Security-Policy': pageCache.csp,
              'Cache-Control': 'no-cache',
              'ETag': pageCache.etag
            });
          } catch (e) {
            return sendResponse(req, res, 500, 'Error loading proxy-press.html: ' + e.message, 'text/plain');
          }
        }

        if (isRead && reqPath === '/og.png') {
          try {
            const st = await fsp.stat(ogImage);
            const sig = `${st.mtimeMs}-${st.size}`;
            if (ogCache.body === null || ogCache.sig !== sig) {
              const body = await fsp.readFile(ogImage);
              ogCache = { sig, body, etag: `"${Math.floor(st.mtimeMs / 1000).toString(16)}-${st.size.toString(16)}"` };
            }
            return sendResponse(req, res, 200, ogCache.body, 'image/png', {
              'Cache-Control': 'public, max-age=86400',
              'Cross-Origin-Resource-Policy': 'cross-origin',
              'ETag': ogCache.etag
            });
          } catch {
            return sendResponse(req, res, 404, 'Not found', 'text/plain');
          }
        }

        if (isRead && reqPath === '/assets/manifest.json') {
          const { body, etag } = await assetManifestData();
          return sendResponse(req, res, 200, body, 'application/json', {
            'Cache-Control': 'private, max-age=3600',
            'ETag': etag
          });
        }

        if (isRead && reqPath.startsWith('/assets/')) {
          const found = safeAssetPath(reqPath);
          if (!found) return sendResponse(req, res, 404, 'Asset not found', 'text/plain');
          try {
            const st = await fsp.stat(found.full);
            const etag = `"${Math.floor(st.mtimeMs / 1000).toString(16)}-${st.size.toString(16)}"`;
            const hdrs = { 'Cache-Control': 'private, max-age=86400', 'ETag': etag };
            if (etagMatches(req?.headers?.['if-none-match'], etag)) {
              return sendResponse(req, res, 200, '', found.ctype, hdrs);
            }
            if (!found.ctype.startsWith('application/javascript')) {
              hdrs['Content-Security-Policy'] = "default-src 'none'; style-src 'unsafe-inline'";
            }
            const data = await fsp.readFile(found.full);
            return sendResponse(req, res, 200, data, found.ctype, hdrs);
          } catch {
            return sendResponse(req, res, 404, 'Asset not found', 'text/plain');
          }
        }

        if (isRead && reqPath.startsWith('/sym/')) {
          if (!/^(index\.json|[A-Z0-9]{1,12}\.svg)$/.test(reqPath.slice(5))) {
            return sendResponse(req, res, 404, 'Not found', 'text/plain');
          }
          return await handleSym(req, res, reqPath);
        }

        if (isRead && reqPath === '/deck') {
          if (req.method === 'HEAD') return sendResponse(req, res, 405, 'Method not allowed', 'text/plain', { 'Allow': 'GET' });
          return await handleDeck(req, res, parsed);
        }

        if (isRead && reqPath.startsWith('/suggest/')) {
          if (req.method === 'HEAD') return sendResponse(req, res, 405, 'Method not allowed', 'text/plain', { 'Allow': 'GET' });
          return await handleSuggestions(req, res, reqPath.slice(9));
        }

        if (isRead && reqPath === '/healthz') {
          return sendResponse(req, res, 200, 'ok', 'text/plain');
        }

        if (reqPath.startsWith('/sf/') || reqPath.startsWith('/mpc/')) {
          if (!['GET', 'POST'].includes(req.method)) {
            return sendResponse(req, res, 405, 'Method not allowed', 'text/plain', { 'Allow': 'GET, POST' });
          }
          const sfRoute = reqPath.slice(3);
          const allowed = reqPath.startsWith('/mpc/') ? MPC_PATHS.has(reqPath.slice(5)) : req.method === 'POST'
            ? sfRoute === '/cards/collection' : /^\/cards\/(named|search|autocomplete|[0-9a-f-]{36})$|^\/symbology$/.test(sfRoute);
          if (!allowed) return sendResponse(req, res, 404, 'Endpoint not relayed', 'text/plain');
          const route = reqPath + parsed.search;
          if (req.method === 'GET') {
            return await (reqPath.startsWith('/sf/') ? handleSf(req, res, 'GET', route) : handleMpc(req, res, 'GET', route));
          }
          const declaredLen = Number(req?.headers?.['content-length']);
          if (Number.isFinite(declaredLen) && declaredLen > MAX_BODY) {
            return sendResponse(req, res, 413, 'Request body too large', 'text/plain', { 'Connection': 'close' });
          }
          const chunks = []; let size = 0; let aborted = false;
          req.on('error', () => { aborted = true; });
          req.on('data', c => {
            if (aborted) return;
            size += c.length;
            if (size > MAX_BODY) {
              aborted = true;
              if (!res.writableEnded) {
                sendResponse(req, res, 413, 'Request body too large', 'text/plain', { 'Connection': 'close' });
              }
              if (typeof req.destroy === 'function') req.destroy();
              return;
            }
            chunks.push(c);
          });
          req.on('end', async () => {
            if (aborted || size > MAX_BODY) return;
            try {
              const body = Buffer.concat(chunks);
              if (reqPath.startsWith('/sf/')) {
                await handleSf(req, res, req.method, route, body);
              } else {
                await handleMpc(req, res, req.method, route, body);
              }
            } catch (err) {
              logError('[proxypress] POST handler error:', err);
              if (!res.headersSent) sendResponse(req, res, 500, 'Internal server error', 'text/plain');
            }
          });
          return;
        }

        return sendResponse(req, res, 404, 'Not found', 'text/plain');
      } catch (err) {
        logError('[proxypress] request error:', err);
        if (!res.headersSent) {
          try { sendResponse(req, res, 500, 'Internal server error', 'text/plain'); } catch {}
        }
      }
    });

    server.listen(port, '127.0.0.1', () => {
      resolve({ server, port: server.address().port });
    });
    server.on('error', reject);
  });
}

if (app) {
  let mainWindow = null;
  let srv = null;

  function createMainWindow(rendererOrigin, iconPath) {
    const win = new BrowserWindow({
      width: 1400,
      height: 900,
      minWidth: 960,
      minHeight: 640,
      title: 'Proxy Press',
      backgroundColor: '#121a24',
      darkTheme: true,
      show: false,
      icon: fs.existsSync(iconPath) ? iconPath : undefined,
      autoHideMenuBar: true,
      webPreferences: {
        contextIsolation: true,
        nodeIntegration: false,
        sandbox: true
      }
    });
    win.once('ready-to-show', () => win.show());
    win.on('closed', () => { if (mainWindow === win) mainWindow = null; });
    configureNavigation(win, rendererOrigin);
    win.loadURL(rendererOrigin + '/?desktop=1');
    return win;
  }

  app.whenReady().then(async () => {
    if (process.platform === 'win32') {
      app.setAppUserModelId('io.github.zoro11031.proxypress');
    }
    srv = await startServer(8642).catch(() => startServer(0));

    const rendererOrigin = 'http://127.0.0.1:8642';
    if (srv.port !== 8642) {
      protocol.handle('http', request => {
        const target = new URL(request.url);
        if (target.origin !== rendererOrigin) return net.fetch(request, { bypassCustomProtocolHandlers: true });
        const internal = new URL(target.pathname + target.search, `http://127.0.0.1:${srv.port}`);
        const body = ['GET', 'HEAD'].includes(request.method) ? undefined : request.body;
        return net.fetch(internal.href, { method: request.method, headers: request.headers, body, duplex: 'half', bypassCustomProtocolHandlers: true });
      });
    }

    const iconPath = process.platform === 'win32'
      ? path.join(__dirname, 'icon.ico')
      : path.join(__dirname, 'icon.png');

    mainWindow = createMainWindow(rendererOrigin, iconPath);

    const isMac = process.platform === 'darwin';
    const menuTemplate = [
      ...(isMac ? [{
        label: app.name,
        submenu: [
          { role: 'about' },
          { type: 'separator' },
          { role: 'services' },
          { type: 'separator' },
          { role: 'hide' },
          { role: 'hideOthers' },
          { role: 'unhide' },
          { type: 'separator' },
          { role: 'quit' }
        ]
      }] : []),
      {
        label: 'File',
        submenu: [
          isMac ? { role: 'close' } : { role: 'quit' }
        ]
      },
      {
        label: 'Edit',
        submenu: [
          { role: 'undo' },
          { role: 'redo' },
          { type: 'separator' },
          { role: 'cut' },
          { role: 'copy' },
          { role: 'paste' },
          { role: 'selectAll' }
        ]
      },
      {
        label: 'View',
        submenu: [
          { role: 'reload' },
          { role: 'forceReload' },
          { type: 'separator' },
          { role: 'resetZoom' },
          { role: 'zoomIn' },
          { role: 'zoomOut' },
          { type: 'separator' },
          { role: 'togglefullscreen' }
        ]
      },
      {
        label: 'Help',
        submenu: [
          {
            label: 'GitHub Repository',
            click: () => shell.openExternal('https://github.com/zoro11031/proxypress')
          },
          {
            label: 'Art search website',
            click: () => shell.openExternal('https://mpcfill.com')
          },
          {
            label: 'Support the autofill tool (Patreon)',
            click: () => shell.openExternal('https://www.patreon.com/mpcfill')
          },
          {
            label: 'Scryfall',
            click: () => shell.openExternal('https://scryfall.com')
          }
        ]
      }
    ];

    Menu.setApplicationMenu(Menu.buildFromTemplate(menuTemplate));

    app.on('activate', () => {
      if (BrowserWindow.getAllWindows().length === 0) {
        mainWindow = createMainWindow(rendererOrigin, iconPath);
      }
    });
  }).catch(err => {
    logError('[proxypress] failed to start:', err);
    app.quit();
  });

  app.on('before-quit', () => {
    if (srv?.server) {
      try { srv.server.close(); } catch {}
      srv = null;
    }
  });

  app.on('window-all-closed', () => {
    if (process.platform !== 'darwin') app.quit();
  });
}

module.exports = { startServer, assetManifest };

#!/usr/bin/env node
// SPDX-License-Identifier: GPL-3.0-or-later
// Drive the unpacked desktop app the way a person does: quit after an edit, open it
// twice, open files with it, save files, and lose the background server.
// Build first with `npm run pack` in electron/. Needs a display (xvfb-run works).
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const binary = path.resolve(process.argv[2] || 'electron/dist/linux-unpacked/proxypress');
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
const root = fs.mkdtempSync(path.join(os.tmpdir(), 'pp-desktop-app-'));
const running = new Set();
// Below 32768, where Linux starts handing out ports to outgoing connections.
let nextPort = 20000 + process.pid % 600 * 20;

async function until(what, probe, ms = 15000) {
  const end = Date.now() + ms;
  let last;
  while (Date.now() < end) {
    try { const value = await probe(); if (value) return value; } catch (err) { last = err; }
    await sleep(100);
  }
  throw new Error(`Timed out waiting for ${what}${last ? ': ' + last.message : ''}`);
}

async function connect(url) {
  const ws = new WebSocket(url), pending = new Map();
  let id = 0;
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = () => reject(new Error('socket failed')); });
  const events = [];
  ws.onmessage = ({ data }) => {
    const message = JSON.parse(data);
    if (!message.id) return events.push(message);
    const { resolve, reject } = pending.get(message.id);
    pending.delete(message.id);
    message.error ? reject(new Error(message.error.message)) : resolve(message.result);
  };
  ws.onclose = () => { for (const { reject } of pending.values()) reject(new Error('socket closed')); pending.clear(); };
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    pending.set(++id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
  const evaluate = async (expression, options = {}) => {
    const { result, exceptionDetails } = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true, ...options });
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description || exceptionDetails.text);
    return result.value;
  };
  return { send, evaluate, events, close: () => ws.close() };
}

function start(profile, files = []) {
  const pagePort = nextPort++, mainPort = nextPort++;
  const args = [`--inspect=127.0.0.1:${mainPort}`, `--remote-debugging-port=${pagePort}`, `--user-data-dir=${profile}`, '--disable-gpu', ...files];
  if (process.env.CI || process.getuid?.() === 0) args.unshift('--no-sandbox');
  const child = spawn(binary, args, { stdio: ['ignore', 'pipe', 'pipe'], detached: true });
  let log = '';
  for (const stream of [child.stdout, child.stderr]) stream.on('data', data => { log = (log + data).slice(-4000); });
  const exited = new Promise(resolve => child.once('exit', resolve));
  running.add(child);
  exited.then(() => running.delete(child));
  return { child, exited, pagePort, mainPort, log: () => log };
}

const targets = port => fetch(`http://127.0.0.1:${port}/json/list`).then(r => r.json());

async function open(profile, files) {
  const app = start(profile, files);
  try {
    const mainTarget = await until('the main process', async () => (await targets(app.mainPort))[0]);
    app.main = await connect(mainTarget.webSocketDebuggerUrl);
    const pageTarget = await until('the window', async () => (await targets(app.pagePort)).find(t => t.type === 'page' && t.url.startsWith('http://127.0.0.1:8642')));
    app.page = await connect(pageTarget.webSocketDebuggerUrl);
    await until('the workspace', () => app.page.evaluate("typeof S !== 'undefined' && !!S.deckId && !!window.jspdf"));
  } catch (err) {
    throw new Error(`${err.message}\n${app.log()}`);
  }
  app.electron = body => app.main.evaluate(`(() => { const { app, BrowserWindow, Menu, screen } = process.mainModule.require('electron'); const win = BrowserWindow.getAllWindows()[0]; ${body} })()`);
  app.menu = label => app.electron(`const find = items => { for (const item of items) { if (item.label === ${JSON.stringify(label)}) return item; const hit = item.submenu && find(item.submenu.items); if (hit) return hit; } }; find(Menu.getApplicationMenu().items).click(); return true;`);
  app.quit = async how => {
    await app.electron(`setTimeout(() => ${how === 'quit' ? 'app.quit()' : 'win.close()'}, 50);`);
    app.main.close(); // An attached debugger holds the process open.
    const done = await Promise.race([app.exited.then(() => true), sleep(12000)]);
    assert.ok(done, 'the app did not exit');
  };
  app.toast = text => until(`the notice "${text}"`, () => app.page.evaluate(`$('#toast').style.display !== 'none' && $('#toastMessage').textContent.includes(${JSON.stringify(text)})`));
  return app;
}

const addDeck = (id, name) => `S.welcomed = true; closeModal(true); S.decks.push({...structuredClone(deck()), id:'${id}', name:'${name}', temp:false}); S.deckId = '${id}'; save(true); saveQueue.then(() => true)`;
const names = 'S.decks.map(d => d.name)';

const checks = {
  async 'an edit made just before closing or quitting is kept'() {
    const profile = path.join(root, 'close');
    let app = await open(profile);
    await app.page.evaluate(addDeck('kept', 'Before'));
    for (const how of ['close', 'quit']) {
      await app.page.evaluate(`S.decks[0].name = 'After ${how}'; save(); true`);
      await app.quit(how);
      app = await open(profile);
      assert.deepEqual(await app.page.evaluate(names), [`After ${how}`]);
    }
    await app.quit('close');
  },

  async 'closing waits for images that are still being added'() {
    const profile = path.join(root, 'upload');
    let app = await open(profile);
    await app.page.evaluate(addDeck('upload', 'Upload'));
    await app.page.evaluate(`(async () => { const c = document.createElement('canvas'); c.width = 63; c.height = 88; const blob = await new Promise(r => c.toBlob(r)); const set = store.set; store.set = async (...args) => { await sleep(500); return set.apply(store, args); }; uploadImages([1, 2, 3].map(n => new File([blob], n + '.png', { type: 'image/png' }))); })()`);
    await app.quit('close');
    app = await open(profile);
    assert.equal(await app.page.evaluate("S.decks[0].entries.length"), 3);
    await app.quit('close');
  },

  async 'closing asks first when the last change could not be saved'() {
    const app = await open(path.join(root, 'failed'));
    await app.page.evaluate(addDeck('risk', 'At risk'));
    await app.electron("const { dialog } = process.mainModule.require('electron'); globalThis.asked = []; dialog.showMessageBox = async (_win, options) => { asked.push(options.message); return { response: asked.length > 1 ? 1 : 0 }; };");
    await app.page.evaluate("store.commit = async () => { throw new Error('disk full'); }; deck().name = 'Lost'; save(); true");
    await app.electron('win.close();');
    await until('the warning', () => app.main.evaluate('asked.length === 1'));
    await sleep(300);
    assert.equal(await app.electron('return BrowserWindow.getAllWindows().length;'), 1, 'window stays open after Go back');
    await app.quit('close');
  },

  async 'a second launch focuses the first window and hands over its file'() {
    const profile = path.join(root, 'second');
    const app = await open(profile);
    await app.page.evaluate(addDeck('first', 'First window'));
    const pack = path.join(root, 'shared deck.json');
    fs.writeFileSync(pack, await app.page.evaluate(`(async () => { const c = document.createElement('canvas'); c.width = 63; c.height = 88; c.getContext('2d').fillRect(0, 0, 63, 88); const key = await storeImage(await new Promise(r => c.toBlob(r))); deck().entries = [{uid:uid(), name:'Handed over', qty:2, faces:[{name:'Handed over', custom:key}]}]; const data = await makePrintDeck(); deck().entries = []; data.deck.name = 'From file'; return JSON.stringify(data); })()`));
    const second = start(profile, [pack]);
    assert.ok(await Promise.race([second.exited.then(() => true), sleep(10000)]), 'the second copy should exit');
    await until('the deck file prompt', () => app.page.evaluate("$('#modal').textContent.includes('From file')"));
    assert.equal(await app.electron('return BrowserWindow.getAllWindows().length;'), 1);
    assert.equal(await app.page.evaluate('store.persistent'), true);
    await app.quit('close');

    const cold = await open(path.join(root, 'cold'), [pack]);
    await until('the deck file prompt on a cold start', () => cold.page.evaluate("$('#modal').textContent.includes('From file')"));
    await cold.quit('close');
  },

  async 'window size and interface size come back'() {
    const profile = path.join(root, 'window');
    let app = await open(profile);
    await app.electron('win.setBounds({ x: 30, y: 30, width: 860, height: 690 });');
    await app.menu('Larger Interface');
    await sleep(300);
    await app.quit('close');
    app = await open(profile);
    const { width, height } = await app.electron('return win.getBounds();');
    assert.deepEqual({ width, height }, { width: 860, height: 690 });
    await until('the interface size', async () => await app.electron('return win.webContents.getZoomLevel();') === 0.5);
    await app.quit('close');
  },

  async 'the background server is restarted when it stops'() {
    const app = await open(path.join(root, 'server'));
    const served = "fetch('/healthz?' + Date.now(), { cache: 'no-store' }).then(r => r.ok, () => false)";
    assert.equal(await app.page.evaluate(served), true);
    const pid = await app.main.evaluate("process._getActiveHandles().find(h => h.spawnfile?.includes('proxypress-server')).pid");
    process.kill(pid, 'SIGKILL');
    await until('the old server to go', () => { try { process.kill(pid, 0); return false; } catch { return true; } });
    await until('a new server', () => app.page.evaluate(served));
    await app.quit('close');
  },

  async 'saved files and the File menu'() {
    const app = await open(path.join(root, 'files'));
    await app.page.evaluate(addDeck('files', 'Files'));
    const target = path.join(root, 'saved.pdf');
    await app.electron(`globalThis.opened = []; const { shell } = process.mainModule.require('electron'); shell.openPath = async file => { opened.push(file); return ''; }; win.webContents.session.prependListener('will-download', (_event, item) => item.setSavePath(${JSON.stringify(target)}));`);
    await app.page.evaluate("download(new Blob(['%PDF-1.4'], { type: 'application/pdf' }), 'sheet.pdf'); true");
    await app.toast('Saved saved.pdf');
    assert.equal(await app.page.evaluate("$('#toastAction').textContent"), 'Open PDF');
    await app.page.evaluate("$('#toastAction').click()");
    await until('the PDF to open', () => app.main.evaluate(`opened[0] === ${JSON.stringify(target)}`));

    // The page's own message waits for the save, and a canceled save says nothing.
    await app.page.evaluate("globalThis.finished = 0; download(new Blob(['x']), 'sheet.pdf'); downloaded('Print at 100%.', 9000, null, () => finished++); true");
    await app.toast('Print at 100%.');
    assert.equal(await app.page.evaluate('finished'), 1);
    await app.page.evaluate("$('#toast').style.display = 'none'; true");
    await app.main.evaluate(`globalThis.saves = [];`);
    for (const name of ['first', 'second']) {
      await app.page.evaluate(`downloaded('The ${name} file.', 9000, null, () => finished++); true`);
      await app.electron(`const item = new (process.mainModule.require('node:events'))(); item.getFilename = () => 'sheet.pdf'; item.getSavePath = () => ${JSON.stringify(target)}; item.setSaveDialogOptions = options => { item.title = options.title; }; item.setSavePath = () => {}; saves.push(item); win.webContents.session.emit('will-download', {}, item);`);
      await until('the save to start', () => app.page.evaluate('awaitingSave === null'));
    }
    assert.equal(await app.main.evaluate('saves[0].title'), 'Save File');
    await app.main.evaluate("saves[1].emit('done', {}, 'cancelled')");
    await sleep(200);
    assert.deepEqual(await app.page.evaluate("[finished, $('#toast').style.display]"), [1, 'none']);
    await app.main.evaluate("saves[0].emit('done', {}, 'completed')");
    await app.toast('The first file.');
    assert.equal(await app.page.evaluate('finished'), 2);

    await app.menu('Save Deck File…');
    await app.toast('Add cards before saving');
    await app.page.send('Page.enable');
    await app.page.send('Page.setInterceptFileChooserDialog', { enabled: true });
    await app.menu('Open Deck or List…');
    await until('the file picker', () => app.page.events.some(event => event.method === 'Page.fileChooserOpened'));
    await app.quit('close');
  }
};

(async () => {
  let failed = 0;
  const only = process.env.ONLY;
  try {
    for (const [name, run] of Object.entries(checks)) {
      if (only && !name.includes(only)) continue;
      try { await run(); console.log('PASS ' + name); }
      catch (err) { failed++; console.error(`FAIL ${name}: ${err.message}`); }
      for (const child of running) { try { process.kill(-child.pid, 'SIGKILL'); } catch {} }
      await sleep(300);
    }
  } finally {
    fs.rmSync(root, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  }
  process.exit(failed ? 1 : 0);
})();

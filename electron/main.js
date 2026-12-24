// SPDX-License-Identifier: GPL-3.0-or-later
let app, BrowserWindow, shell, Menu, protocol, net, dialog, ipcMain, screen, session, clipboard;
if (process.versions && process.versions.electron) {
  try {
    ({ app, BrowserWindow, shell, Menu, protocol, net, dialog, ipcMain, screen, session, clipboard } = require('electron'));
  } catch {}
}
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const { MIN_WINDOW, readState, writeState, clampZoom, windowBounds, filesFromArgs, readOpenFile, isNewerVersion } = require('./desktop');

const READY_RE = /^PROXYPRESS_READY (http:\/\/127\.0\.0\.1:(\d+))/;
const STARTUP_TIMEOUT_MS = 15000;
const SHUTDOWN_TERM_MS = 1500;
const SHUTDOWN_KILL_MS = 2000;
const MAX_STDERR_CHARS = 8192;
const FLUSH_TIMEOUT_MS = 5000;
const UPDATE_TIMEOUT_MS = 10000;
const MAX_SERVER_RESTARTS = 3;
const SERVER_RESTART_WINDOW_MS = 60000;
const PREFERRED_PORT = 8642;
// Decks live in browser storage keyed by this origin, so it must never change.
const RENDERER_ORIGIN = `http://127.0.0.1:${PREFERRED_PORT}`;
const REPOSITORY = 'zoro11031/proxypress';

function logError(msg, err) {
  if (typeof console !== 'undefined' && console.error) console.error(msg, err);
}

function isRegularFile(targetPath) {
  if (!targetPath) return false;
  try {
    return fs.statSync(targetPath).isFile();
  } catch {
    return false;
  }
}

function configureNavigation(win, serverUrl, shellApi = shell) {
  const external = target => {
    if (/^https?:\/\//i.test(target) && shellApi && typeof shellApi.openExternal === 'function') {
      shellApi.openExternal(target);
    }
  };
  win.webContents.setWindowOpenHandler(({ url: target }) => {
    external(target);
    return { action: 'deny' };
  });
  const navigate = (event, target) => {
    try {
      if (new URL(target).origin === serverUrl) return;
    } catch {}
    event.preventDefault();
    external(target);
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

function resolveServerBinary(opts = {}) {
  const platform = opts.platform || process.platform;
  const binName = platform === 'win32' ? 'proxypress-server.exe' : 'proxypress-server';
  const env = opts.env || process.env;
  const isPackaged = opts.isPackaged !== undefined ? opts.isPackaged : Boolean(app && app.isPackaged);
  const resourcesPath = opts.resourcesPath !== undefined ? opts.resourcesPath : process.resourcesPath;
  const baseDir = opts.baseDir || __dirname;

  const candidates = [];
  if (env && env.PROXYPRESS_SERVER_BIN) {
    candidates.push(env.PROXYPRESS_SERVER_BIN);
  }
  if (isPackaged && resourcesPath) {
    candidates.push(path.join(resourcesPath, 'bin', binName));
  }
  candidates.push(path.join(baseDir, 'bin', binName));
  candidates.push(path.join(baseDir, '..', binName));

  for (const candidate of candidates) {
    if (isRegularFile(candidate)) return candidate;
  }

  throw new Error(
    `Could not locate ${binName}. Run "npm run build:backend" in electron/ or set PROXYPRESS_SERVER_BIN. Checked: ${candidates.join(', ')}`
  );
}

function startServer(port = 0, opts = {}) {
  return new Promise((resolve, reject) => {
    let binaryPath;
    try {
      binaryPath = opts.binaryPath || resolveServerBinary(opts);
    } catch (err) {
      reject(err);
      return;
    }

    const appDir = opts.appDir || path.dirname(getResourcePath('proxy-press.html'));
    const assetsDir = opts.assetsDir || getResourcePath('assets');
    const cacheDir = opts.cacheDir || (app ? path.join(app.getPath('userData'), 'cache') : path.join(__dirname, 'cache'));
    try {
      fs.mkdirSync(cacheDir, { recursive: true });
    } catch (err) {
      reject(new Error(`Could not create cache directory ${cacheDir}: ${err.message}`));
      return;
    }

    const args = [
      '--desktop',
      '--exit-on-stdin-eof',
      '--host', '127.0.0.1',
      '--port', String(port),
      '--app-dir', appDir,
      '--assets-dir', assetsDir,
      '--cache-dir', cacheDir
    ];

    const spawnEnv = opts.env ? { ...process.env, ...opts.env } : process.env;
    const child = spawn(binaryPath, args, {
      stdio: ['pipe', 'pipe', 'pipe'],
      windowsHide: true,
      env: spawnEnv
    });

    if (child.stdin) {
      child.stdin.on('error', () => {});
    }

    let settled = false;
    let exited = false;
    let closingPromise = null;
    let stdoutBuf = '';
    let stderrBuf = '';

    child.once('exit', () => {
      exited = true;
    });

    function close() {
      if (closingPromise) return closingPromise;
      closingPromise = new Promise(done => {
        if (exited || child.exitCode !== null || child.signalCode !== null) {
          done();
          return;
        }
        let finished = false;
        let termTimer = null;
        let killTimer = null;
        const finish = () => {
          if (finished) return;
          finished = true;
          if (termTimer) clearTimeout(termTimer);
          if (killTimer) clearTimeout(killTimer);
          done();
        };
        child.once('exit', finish);
        try {
          if (child.stdin && !child.stdin.destroyed) {
            child.stdin.end();
          }
        } catch {}
        termTimer = setTimeout(() => {
          if (finished) return;
          try { child.kill('SIGTERM'); } catch {}
          killTimer = setTimeout(() => {
            if (finished) return;
            try { child.kill('SIGKILL'); } catch {}
            finish();
          }, SHUTDOWN_KILL_MS);
          if (typeof killTimer.unref === 'function') killTimer.unref();
        }, SHUTDOWN_TERM_MS);
        if (typeof termTimer.unref === 'function') termTimer.unref();
      });
      return closingPromise;
    }

    const startupTimeoutMs = opts.startupTimeoutMs ?? STARTUP_TIMEOUT_MS;
    const startupTimer = setTimeout(() => {
      if (settled) return;
      settled = true;
      close();
      const detail = stderrBuf.trim() ? `: ${stderrBuf.trim()}` : '';
      reject(new Error(`Timed out waiting for proxypress-server after ${startupTimeoutMs}ms${detail}`));
    }, startupTimeoutMs);
    if (typeof startupTimer.unref === 'function') startupTimer.unref();

    const failStartup = err => {
      if (settled) return;
      settled = true;
      clearTimeout(startupTimer);
      reject(err);
    };

    const handleStdoutLine = rawLine => {
      const line = rawLine.replace(/\r$/, '');
      const match = line.match(READY_RE);
      if (!match || settled) return;
      settled = true;
      clearTimeout(startupTimer);
      const url = match[1];
      const actualPort = Number(match[2]);
      resolve({ server: { close }, port: actualPort, url, child });
    };

    child.stdout.on('data', chunk => {
      if (settled) return;
      stdoutBuf += chunk.toString('utf8');
      let nl = stdoutBuf.indexOf('\n');
      while (nl !== -1) {
        const line = stdoutBuf.slice(0, nl);
        stdoutBuf = stdoutBuf.slice(nl + 1);
        handleStdoutLine(line);
        if (settled) {
          stdoutBuf = '';
          break;
        }
        nl = stdoutBuf.indexOf('\n');
      }
    });

    child.stderr.on('data', chunk => {
      const text = chunk.toString('utf8');
      if (!settled) {
        stderrBuf = (stderrBuf + text).slice(-MAX_STDERR_CHARS);
      } else {
        logError('[proxypress-server]', text.trimEnd());
      }
    });

    child.once('error', err => {
      failStartup(new Error(`Failed to start proxypress-server (${binaryPath}): ${err.message}`));
    });

    child.once('close', (code, signal) => {
      if (settled) return;
      if (stdoutBuf.length > 0) {
        handleStdoutLine(stdoutBuf);
        if (settled) return;
      }
      const reason = signal ? `signal ${signal}` : `exit code ${code}`;
      const detail = stderrBuf.trim() ? `: ${stderrBuf.trim()}` : '';
      failStartup(new Error(`proxypress-server exited before ready (${reason})${detail}`));
    });
  });
}

function runDesktop() {
  // Two copies would fight over the same storage, and the second one could not
  // read or save any decks. Hand its files to the first copy instead.
  if (!app.requestSingleInstanceLock()) {
    app.quit();
    return;
  }

  const stateFile = path.join(app.getPath('userData'), 'window-state.json');
  const state = readState(stateFile);
  const iconPath = path.join(__dirname, process.platform === 'win32' ? 'icon.ico' : 'icon.png');
  const isMac = process.platform === 'darwin';
  let mainWindow = null;
  let srv = null;
  let quitting = false;
  let started = false;
  let proxied = false;
  let pageReady = false;
  let restarts = [];
  let pendingFiles = filesFromArgs(process.argv.slice(1));
  let flushId = 0;
  const flushes = new Map();
  let downloadId = 0;
  let savedId = 0;
  let savedPath = null;

  function saveState(changes) {
    Object.assign(state, changes);
    try { writeState(stateFile, state); } catch (err) { logError('[proxypress] could not save window state:', err); }
  }

  function send(channel, ...args) {
    if (mainWindow && !mainWindow.isDestroyed()) mainWindow.webContents.send(channel, ...args);
  }

  // ---- server ----

  // If another program holds the usual port, serve the same origin from a different one.
  function proxyOrigin() {
    if (proxied || srv.port === PREFERRED_PORT) return;
    proxied = true;
    protocol.handle('http', request => {
      const target = new URL(request.url);
      if (target.origin !== RENDERER_ORIGIN) return net.fetch(request, { bypassCustomProtocolHandlers: true });
      const internal = new URL(target.pathname + target.search, `http://127.0.0.1:${srv.port}`);
      const body = ['GET', 'HEAD'].includes(request.method) ? undefined : request.body;
      return net.fetch(internal.href, { method: request.method, headers: request.headers, body, duplex: 'half', bypassCustomProtocolHandlers: true });
    });
  }

  async function launchServer() {
    const next = await startServer(PREFERRED_PORT).catch(() => startServer(0));
    if (quitting) {
      next.server.close();
      return;
    }
    srv = next;
    proxyOrigin();
    const onExit = () => { if (srv === next && !quitting) recoverServer(); };
    if (next.child.exitCode !== null || next.child.signalCode !== null) onExit();
    else next.child.once('exit', onExit);
  }

  async function recoverServer() {
    const now = Date.now();
    restarts = restarts.filter(time => now - time < SERVER_RESTART_WINDOW_MS);
    try {
      if (restarts.length >= MAX_SERVER_RESTARTS) throw new Error('The background service keeps stopping.');
      restarts.push(now);
      await launchServer();
    } catch (err) {
      logError('[proxypress] could not restart the server:', err);
      if (!quitting) dialog.showErrorBox('Proxy Press needs a restart', `Card search and import have stopped working. Your saved decks are safe.\n\n${err?.message || err}`);
    }
  }

  // ---- window ----

  // Edits reach storage a moment after they are made. Resolves true once they are
  // written, false if they could not be.
  function flushPage(win) {
    if (!pageReady || win.webContents.isCrashed()) return Promise.resolve(true);
    return new Promise(resolve => {
      const id = ++flushId;
      const finish = ok => {
        clearTimeout(timer);
        flushes.delete(id);
        resolve(ok);
      };
      const timer = setTimeout(() => finish(false), FLUSH_TIMEOUT_MS);
      flushes.set(id, finish);
      win.webContents.send('desktop:flush', id);
    });
  }

  async function flushOrConfirm(win, action) {
    if (await flushPage(win)) return true;
    if (win.isDestroyed()) return true;
    const { response } = await dialog.showMessageBox(win, {
      type: 'warning',
      message: 'Your latest changes may not be saved.',
      detail: 'Proxy Press is still working, or could not write them to disk.',
      buttons: ['Go back', action],
      defaultId: 0,
      cancelId: 0
    });
    return response === 1;
  }

  async function reloadPage(ignoreCache = false) {
    const win = mainWindow;
    if (!win || !await flushOrConfirm(win, 'Reload anyway') || win.isDestroyed()) return;
    if (ignoreCache) win.webContents.reloadIgnoringCache();
    else win.webContents.reload();
  }

  function setZoom(level) {
    const zoomLevel = clampZoom(level);
    mainWindow?.webContents.setZoomLevel(zoomLevel);
    saveState({ zoomLevel });
  }

  function showContextMenu(win, params) {
    const items = [];
    if (params.isEditable) {
      items.push(
        { role: 'undo', enabled: params.editFlags.canUndo },
        { role: 'redo', enabled: params.editFlags.canRedo },
        { type: 'separator' },
        { role: 'cut', enabled: params.editFlags.canCut },
        { role: 'copy', enabled: params.editFlags.canCopy },
        { role: 'paste', enabled: params.editFlags.canPaste },
        { type: 'separator' },
        { role: 'selectAll', enabled: params.editFlags.canSelectAll }
      );
    } else {
      if (params.selectionText.trim()) items.push({ role: 'copy' });
      if (/^https?:/i.test(params.linkURL) && new URL(params.linkURL).origin !== RENDERER_ORIGIN) {
        items.push(
          { label: 'Open Link in Browser', click: () => shell.openExternal(params.linkURL) },
          { label: 'Copy Link', click: () => clipboard.writeText(params.linkURL) }
        );
      }
    }
    // A menu opened from the keyboard belongs at the field, not wherever the pointer is.
    const at = params.menuSourceType === 'keyboard' ? { x: params.x, y: params.y } : {};
    if (items.length) Menu.buildFromTemplate(items).popup({ window: win, ...at });
  }

  function trackWindow(win) {
    let timer = null;
    const remember = () => {
      clearTimeout(timer);
      if (win.isDestroyed()) return;
      saveState({ bounds: win.getNormalBounds(), maximized: win.isMaximized() });
    };
    const later = () => {
      clearTimeout(timer);
      timer = setTimeout(remember, 400);
    };
    for (const event of ['resize', 'move', 'maximize', 'unmaximize']) win.on(event, later);
    return remember;
  }

  function createMainWindow() {
    const win = new BrowserWindow({
      ...windowBounds(state.bounds, screen.getAllDisplays().map(display => display.workArea)),
      minWidth: MIN_WINDOW.width,
      minHeight: MIN_WINDOW.height,
      title: 'Proxy Press',
      backgroundColor: '#1d1e20',
      darkTheme: true,
      show: false,
      icon: fs.existsSync(iconPath) ? iconPath : undefined,
      autoHideMenuBar: !state.showMenuBar,
      webPreferences: {
        preload: path.join(__dirname, 'preload.js'),
        contextIsolation: true,
        nodeIntegration: false,
        sandbox: true,
        // Card names are not dictionary words.
        spellcheck: false
      }
    });
    mainWindow = win;
    pageReady = false;
    const remember = trackWindow(win);
    win.once('ready-to-show', () => {
      if (state.maximized) win.maximize();
      win.show();
    });

    let closing = false;
    win.on('close', event => {
      remember();
      event.preventDefault();
      if (closing) return;
      closing = true;
      flushOrConfirm(win, 'Close anyway').then(ok => {
        closing = false;
        if (!ok) {
          quitting = false;
          return;
        }
        if (!win.isDestroyed()) win.destroy();
        if (quitting) app.quit();
      });
    });
    win.on('closed', () => {
      if (mainWindow === win) {
        mainWindow = null;
        pageReady = false;
      }
    });

    const contents = win.webContents;
    contents.on('did-start-navigation', details => {
      if (details.isMainFrame && !details.isSameDocument) pageReady = false;
    });
    contents.on('did-finish-load', () => contents.setZoomLevel(clampZoom(state.zoomLevel)));
    contents.on('context-menu', (_event, params) => showContextMenu(win, params));
    contents.on('render-process-gone', async (_event, details) => {
      pageReady = false;
      if (details.reason === 'clean-exit' || quitting || win.isDestroyed()) return;
      logError('[proxypress] page stopped:', details.reason);
      const { response } = await dialog.showMessageBox(win, {
        type: 'error',
        message: 'Proxy Press ran into a problem.',
        detail: 'Reload to carry on from your last saved change.',
        buttons: ['Reload', 'Quit'],
        defaultId: 0,
        cancelId: 0
      });
      if (response === 1) app.quit();
      else if (!win.isDestroyed()) win.webContents.reload();
    });
    contents.session.removeListener('will-download', onDownload);
    contents.session.on('will-download', onDownload);

    configureNavigation(win, RENDERER_ORIGIN);
    win.loadURL(RENDERER_ORIGIN + '/?desktop=1');
    return win;
  }

  function focusWindow() {
    if (!mainWindow) {
      if (started) createMainWindow();
      return;
    }
    if (mainWindow.isMinimized()) mainWindow.restore();
    mainWindow.show();
    mainWindow.focus();
  }

  // ---- files ----

  function onDownload(_event, item) {
    const suggested = path.basename(item.getFilename());
    const ext = path.extname(suggested).slice(1);
    const folder = state.saveFolder && fs.existsSync(state.saveFolder) ? state.saveFolder : app.getPath('downloads');
    item.setSaveDialogOptions({
      title: 'Save File', // Otherwise the title is the page's internal address for the file.
      defaultPath: path.join(folder, suggested),
      filters: ext ? [{ name: `${ext.toUpperCase()} file`, extensions: [ext] }, { name: 'All files', extensions: ['*'] }] : undefined
    });
    const id = ++downloadId;
    send('desktop:saving', id);
    item.once('done', (_done, result) => {
      if (result === 'completed') {
        savedPath = item.getSavePath();
        savedId = id;
        saveState({ saveFolder: path.dirname(savedPath) });
        const name = path.basename(savedPath);
        send('desktop:saved', { id, name, opens: /\.pdf$/i.test(name) });
        return;
      }
      send('desktop:not-saved', id);
      if (result === 'interrupted') {
        send('desktop:notice', `Could not save ${suggested}. Check that the folder is writable and has free space.`);
      }
    });
  }

  async function deliverFiles() {
    if (!pageReady || !pendingFiles.length) return;
    const paths = pendingFiles;
    pendingFiles = [];
    const files = [];
    for (const file of paths) {
      try {
        files.push(await readOpenFile(file));
      } catch (err) {
        send('desktop:notice', `Could not open the file. ${err.message}`);
      }
    }
    if (files.length) send('desktop:open-files', files);
  }

  const fromPage = event => mainWindow && !mainWindow.isDestroyed() && event.sender === mainWindow.webContents;
  ipcMain.on('desktop:ready', event => {
    if (!fromPage(event)) return;
    pageReady = true;
    deliverFiles();
  });
  ipcMain.on('desktop:flushed', (event, id, ok) => {
    if (fromPage(event)) flushes.get(id)?.(ok === true);
  });
  ipcMain.on('desktop:show-saved', (event, id) => {
    if (!fromPage(event) || id !== savedId || !savedPath) return;
    if (!isRegularFile(savedPath)) send('desktop:notice', 'That file has been moved or deleted.');
    else if (/\.pdf$/i.test(savedPath)) shell.openPath(savedPath).then(err => { if (err) shell.showItemInFolder(savedPath); });
    else shell.showItemInFolder(savedPath);
  });

  // ---- menu ----

  async function checkForUpdates() {
    const releases = `https://github.com/${REPOSITORY}/releases/latest`;
    let options;
    try {
      const response = await net.fetch(`https://api.github.com/repos/${REPOSITORY}/releases/latest`, {
        headers: { Accept: 'application/vnd.github+json' },
        signal: AbortSignal.timeout(UPDATE_TIMEOUT_MS)
      });
      if (!response.ok) throw new Error(`GitHub answered ${response.status}`);
      const latest = String((await response.json()).tag_name || '').replace(/^v/, '');
      options = isNewerVersion(latest, app.getVersion())
        ? { type: 'info', message: `Proxy Press ${latest} is available.`, detail: `You have ${app.getVersion()}. Your decks stay in place when you install the new version.`, buttons: ['Open download page', 'Later'], cancelId: 1 }
        : { type: 'info', message: 'Proxy Press is up to date.', detail: `Version ${app.getVersion()}`, buttons: ['OK'], cancelId: 0 };
    } catch (err) {
      logError('[proxypress] update check failed:', err);
      options = { type: 'warning', message: 'Could not check for updates.', detail: 'Check your internet connection, or look at the download page.', buttons: ['Open download page', 'Close'], cancelId: 1 };
    }
    options.defaultId = 0;
    const { response } = mainWindow ? await dialog.showMessageBox(mainWindow, options) : await dialog.showMessageBox(options);
    if (options.buttons.length > 1 && response === 0) shell.openExternal(releases);
  }

  async function runCommand(name) {
    if (!pageReady) return;
    // A menu click does not count as a click in the page, which Chromium wants
    // before it will show a file picker. Running a script as a gesture does.
    await mainWindow.webContents.executeJavaScript('0', true).catch(() => {});
    send('desktop:command', name);
  }

  function buildMenu() {
    const command = (label, name, accelerator) => ({ label, accelerator, click: () => runCommand(name) });
    const link = (label, url) => ({ label, click: () => shell.openExternal(url) });
    const zoomBy = step => () => setZoom((mainWindow?.webContents.getZoomLevel() ?? 0) + step);
    return Menu.buildFromTemplate([
      ...(isMac ? [{ role: 'appMenu' }] : []),
      {
        label: 'File',
        submenu: [
          command('Open Deck or List…', 'open', 'CmdOrCtrl+O'),
          command('Save Deck File…', 'save-file', 'CmdOrCtrl+S'),
          { type: 'separator' },
          command('Download for Printing…', 'export', 'CmdOrCtrl+P'),
          { type: 'separator' },
          isMac ? { role: 'close' } : { role: 'quit' }
        ]
      },
      { role: 'editMenu' },
      {
        label: 'View',
        submenu: [
          { label: 'Larger Interface', accelerator: 'CmdOrCtrl+Plus', click: zoomBy(0.5) },
          { label: 'Larger Interface', accelerator: 'CmdOrCtrl+=', visible: false, acceleratorWorksWhenHidden: true, click: zoomBy(0.5) },
          { label: 'Smaller Interface', accelerator: 'CmdOrCtrl+-', click: zoomBy(-0.5) },
          { label: 'Normal Size', accelerator: 'CmdOrCtrl+Shift+0', click: () => setZoom(0) },
          { type: 'separator' },
          { role: 'togglefullscreen' },
          ...(isMac ? [] : [{
            label: 'Always Show Menu Bar',
            type: 'checkbox',
            checked: Boolean(state.showMenuBar),
            click: item => {
              saveState({ showMenuBar: item.checked });
              mainWindow?.setAutoHideMenuBar(!item.checked);
              mainWindow?.setMenuBarVisibility(item.checked);
            }
          }]),
          { type: 'separator' },
          { label: 'Reload', accelerator: 'CmdOrCtrl+R', click: () => reloadPage() },
          { label: 'Force Reload', accelerator: 'CmdOrCtrl+Shift+R', click: () => reloadPage(true) }
        ]
      },
      {
        label: 'Help',
        submenu: [
          command('Help and Shortcuts', 'help', 'F1'),
          { label: 'Check for Updates…', click: checkForUpdates },
          { type: 'separator' },
          link('GitHub Repository', `https://github.com/${REPOSITORY}`),
          link('Art search website', 'https://mpcfill.com'),
          link('Support the autofill tool (Patreon)', 'https://www.patreon.com/mpcfill'),
          link('Scryfall', 'https://scryfall.com'),
          ...(isMac ? [] : [{ type: 'separator' }, { label: 'About Proxy Press', role: 'about' }])
        ]
      }
    ]);
  }

  // ---- lifecycle ----

  app.on('second-instance', (_event, argv, cwd) => {
    pendingFiles.push(...filesFromArgs(argv.slice(1), cwd));
    focusWindow();
    deliverFiles();
  });
  app.on('open-file', (event, file) => {
    event.preventDefault();
    pendingFiles.push(...filesFromArgs([file]));
    focusWindow();
    deliverFiles();
  });
  app.on('before-quit', () => { quitting = true; });
  app.on('will-quit', () => {
    if (srv) srv.server.close();
    srv = null;
  });
  app.on('window-all-closed', () => {
    if (!isMac) app.quit();
  });

  app.whenReady().then(async () => {
    if (process.platform === 'win32') app.setAppUserModelId('io.github.zoro11031.proxypress');
    app.setAboutPanelOptions({
      applicationName: 'Proxy Press',
      applicationVersion: app.getVersion(),
      copyright: 'GPL-3.0-or-later',
      website: `https://github.com/${REPOSITORY}`,
      iconPath
    });
    // Otherwise Chromium downloads a dictionary from Google at startup.
    session.defaultSession.setSpellCheckerLanguages([]);
    session.defaultSession.setSpellCheckerEnabled(false);
    await launchServer();
    if (quitting) return;
    started = true;
    Menu.setApplicationMenu(buildMenu());
    createMainWindow();
    app.on('activate', focusWindow);
  }).catch(err => {
    logError('[proxypress] failed to start:', err);
    try { dialog.showErrorBox('Proxy Press could not start', String(err?.message || err)); } catch {}
    app.quit();
  });
}

if (app) runDesktop();

module.exports = { startServer, configureNavigation, resolveServerBinary };

// SPDX-License-Identifier: GPL-3.0-or-later
let app, BrowserWindow, shell, Menu, protocol, net, dialog;
if (process.versions && process.versions.electron) {
  try {
    ({ app, BrowserWindow, shell, Menu, protocol, net, dialog } = require('electron'));
  } catch {}
}
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');

const READY_RE = /^PROXYPRESS_READY (http:\/\/127\.0\.0\.1:(\d+))/;
const STARTUP_TIMEOUT_MS = 15000;
const SHUTDOWN_TERM_MS = 1500;
const SHUTDOWN_KILL_MS = 2000;
const MAX_STDERR_CHARS = 8192;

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

if (app) {
  let mainWindow = null;
  let srv = null;

  function createMainWindow(rendererOrigin, iconPath) {
    const win = new BrowserWindow({
      width: 1400,
      height: 900,
      minWidth: 640,
      minHeight: 640,
      title: 'Proxy Press',
      backgroundColor: '#1d1e20',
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
    if (srv?.server) {
      try { srv.server.close(); } catch {}
      srv = null;
    }
    try { dialog.showErrorBox('Proxy Press could not start', String(err?.message || err)); } catch {}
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

module.exports = { startServer, configureNavigation, resolveServerBinary };

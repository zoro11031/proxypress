// SPDX-License-Identifier: GPL-3.0-or-later
// Desktop helpers that do not need Electron, so plain Node can test them.
const fs = require('node:fs');
const path = require('node:path');
const { fileURLToPath } = require('node:url');

const DEFAULT_WINDOW = { width: 1400, height: 900 };
const MIN_WINDOW = { width: 640, height: 640 };
const MIN_VISIBLE = 100;
const ZOOM_MIN = -3;
const ZOOM_MAX = 4;
// Files this large go through the in-app file picker, which streams them from disk.
const MAX_OPEN_BYTES = 512 * 1024 * 1024;

const FILE_TYPES = {
  '.json': 'application/json',
  '.txt': 'text/plain', '.dec': 'text/plain', '.dek': 'text/plain', '.csv': 'text/csv',
  '.xml': 'text/xml',
  '.png': 'image/png', '.jpg': 'image/jpeg', '.jpeg': 'image/jpeg', '.webp': 'image/webp'
};

function readState(file) {
  try {
    const state = JSON.parse(fs.readFileSync(file, 'utf8'));
    return state && typeof state === 'object' && !Array.isArray(state) ? state : {};
  } catch {
    return {};
  }
}

function writeState(file, state) {
  const temp = `${file}.tmp`;
  fs.writeFileSync(temp, JSON.stringify(state));
  fs.renameSync(temp, file);
}

function clampZoom(level) {
  return Number.isFinite(level) ? Math.min(ZOOM_MAX, Math.max(ZOOM_MIN, level)) : 0;
}

// Restore the last window, unless the monitor it was on is gone.
function windowBounds(saved, workAreas) {
  if (!saved || !['width', 'height'].every(key => Number.isFinite(saved[key]))) return { ...DEFAULT_WINDOW };
  const size = {
    width: Math.max(MIN_WINDOW.width, Math.round(saved.width)),
    height: Math.max(MIN_WINDOW.height, Math.round(saved.height))
  };
  if (!Number.isFinite(saved.x) || !Number.isFinite(saved.y)) return size;
  const x = Math.round(saved.x), y = Math.round(saved.y);
  const reachable = workAreas.some(area =>
    Math.min(x + size.width, area.x + area.width) - Math.max(x, area.x) >= MIN_VISIBLE &&
    y >= area.y - 10 && y <= area.y + area.height - MIN_VISIBLE);
  return reachable ? { x, y, ...size } : size;
}

// Pick the deck, list and image files out of a command line.
function filesFromArgs(args, cwd = process.cwd()) {
  const files = [];
  for (const arg of args) {
    if (!arg || arg.startsWith('-')) continue;
    try {
      const file = /^file:/i.test(arg) ? fileURLToPath(arg) : path.resolve(cwd, arg);
      if (FILE_TYPES[path.extname(file).toLowerCase()] && fs.statSync(file).isFile()) files.push(file);
    } catch {}
  }
  return files;
}

async function readOpenFile(file) {
  const name = path.basename(file);
  const { size } = await fs.promises.stat(file);
  if (size > MAX_OPEN_BYTES) throw new Error(`${name} is too large to open this way. Use File > Open instead.`);
  return { name, type: FILE_TYPES[path.extname(file).toLowerCase()] || '', data: await fs.promises.readFile(file) };
}

function isNewerVersion(candidate, current) {
  const parse = value => /^v?(\d+)\.(\d+)\.(\d+)$/.exec(String(value))?.slice(1).map(Number);
  const a = parse(candidate), b = parse(current);
  if (!a || !b) return false;
  for (let i = 0; i < 3; i++) if (a[i] !== b[i]) return a[i] > b[i];
  return false;
}

module.exports = { MIN_WINDOW, readState, writeState, clampZoom, windowBounds, filesFromArgs, readOpenFile, isNewerVersion };

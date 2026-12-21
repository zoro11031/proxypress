#!/usr/bin/env node
// SPDX-License-Identifier: GPL-3.0-or-later
// Build or stage the static Go proxypress-server binary into electron/bin/.
const { spawnSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');

function parseTarget(argv) {
  let target = 'host';
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--target') {
      if (i + 1 >= argv.length) {
        throw new Error('--target requires a value (linux, win, or host)');
      }
      target = argv[++i];
    } else if (arg.startsWith('--target=')) {
      target = arg.slice('--target='.length);
    } else {
      throw new Error(`Unknown argument: ${arg}`);
    }
  }
  if (!['linux', 'win', 'host'].includes(target)) {
    throw new Error(`Unsupported --target "${target}" (expected linux, win, or host)`);
  }
  return target;
}

function main() {
  let target;
  try {
    target = parseTarget(process.argv.slice(2));
  } catch (err) {
    console.error(err.message);
    process.exit(1);
  }

  const isWinTarget = target === 'win' || (target === 'host' && process.platform === 'win32');
  const binName = isWinTarget ? 'proxypress-server.exe' : 'proxypress-server';
  const binDir = path.join(__dirname, 'bin');
  const outPath = path.join(binDir, binName);
  const repoRoot = path.resolve(__dirname, '..');

  fs.mkdirSync(binDir, { recursive: true });

  // Clean stale binaries for other targets so extraResources only ships the target binary.
  for (const stale of ['proxypress-server', 'proxypress-server.exe']) {
    const stalePath = path.join(binDir, stale);
    if (stalePath !== outPath) {
      fs.rmSync(stalePath, { force: true });
    }
  }

  const prebuilt = process.env.PROXYPRESS_SERVER_BIN;
  if (prebuilt) {
    const srcPath = path.resolve(prebuilt);
    let stat;
    try {
      stat = fs.statSync(srcPath);
    } catch {
      console.error(`PROXYPRESS_SERVER_BIN does not exist: ${srcPath}`);
      process.exit(1);
    }
    if (!stat.isFile()) {
      console.error(`PROXYPRESS_SERVER_BIN is not a file: ${srcPath}`);
      process.exit(1);
    }
    if (path.resolve(srcPath) !== path.resolve(outPath)) {
      fs.copyFileSync(srcPath, outPath);
    }
    if (!isWinTarget && process.platform !== 'win32') {
      fs.chmodSync(outPath, 0o755);
    }
    console.log(`Staged ${outPath} from PROXYPRESS_SERVER_BIN`);
    return;
  }

  fs.rmSync(outPath, { force: true });

  const goBin = process.env.GO_BIN || 'go';
  const env = { ...process.env, CGO_ENABLED: '0' };
  if (target === 'linux') {
    env.GOOS = 'linux';
    env.GOARCH = 'amd64';
  } else if (target === 'win') {
    env.GOOS = 'windows';
    env.GOARCH = 'amd64';
  }

  const result = spawnSync(
    goBin,
    ['build', '-trimpath', '-ldflags', '-s -w', '-o', outPath, './cmd/proxypress-server'],
    { cwd: repoRoot, env, stdio: 'inherit' }
  );

  if (result.error) {
    console.error(`Failed to run "${goBin}": ${result.error.message}`);
    process.exit(1);
  }
  if (result.status !== 0) {
    process.exit(result.status || 1);
  }
  if (!isWinTarget && process.platform !== 'win32') {
    fs.chmodSync(outPath, 0o755);
  }
  console.log(`Built ${outPath} (target=${target})`);
}

main();

import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { existsSync, mkdirSync, mkdtempSync, openSync, closeSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { homedir, tmpdir } from 'node:os';
import { resolve, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';
import { setTimeout as delay } from 'node:timers/promises';

const require = createRequire(import.meta.url);
export const root = fileURLToPath(new URL('..', import.meta.url));

function resolveDefaultBinary() {
  if (process.env.AGENTSCREEN_BIN) return resolve(process.env.AGENTSCREEN_BIN);
  const goArch = process.arch === 'arm64' ? 'arm64' : process.arch === 'x64' ? 'amd64' : process.arch;
  const candidates = [
    join(root, `build/darwin-${goArch}/AgentScreen.app/Contents/MacOS/AgentScreen`),
    join(root, 'build/darwin-arm64/AgentScreen.app/Contents/MacOS/AgentScreen'),
    join(root, 'build/darwin-amd64/AgentScreen.app/Contents/MacOS/AgentScreen'),
    join(root, 'build/AgentScreen'),
    join(root, 'build/agentscreen'),
    join(root, 'dist/agentscreen'),
    join(root, `dist/linux-${goArch}/agentscreen`),
    join(root, `dist/windows-${goArch}/agentscreen.exe`),
  ];
  for (const candidate of candidates) {
    if (existsSync(candidate)) return candidate;
  }
  return candidates[0];
}

export const binary = resolveDefaultBinary();

export function loadPlaywright() {
  const external = process.env.AGENTSCREEN_PLAYWRIGHT_ROOT;
  return require(external ? join(external, 'playwright') : 'playwright');
}

function resolveOptionalHelper(envName, fallbackRelative) {
  const explicit = process.env[envName];
  if (explicit) {
    if (!existsSync(explicit)) throw new Error(`${envName} does not exist: ${explicit}`);
    return explicit;
  }
  const legacy = join(homedir(), '.codex/skills/fluentread-browser-translation-test/scripts', fallbackRelative);
  if (existsSync(legacy)) return legacy;
  throw new Error(`Missing external helper. Set ${envName} to a compatible module (see README.md).`);
}

export function loadFocusHelper() {
  return require(resolveOptionalHelper('AGENTSCREEN_FOCUS_SAFE_HELPER', 'focus-safe-browser.cjs'));
}

export function startExtensionDiagnostics() {
  return require(resolveOptionalHelper('AGENTSCREEN_EXTENSION_DIAGNOSTICS_HELPER', 'runtime-diagnostics.cjs')).createRuntimeDiagnostics();
}

export function evidence() {
  const directory = resolve(process.argv[2] || 'test-results');
  mkdirSync(directory, { recursive: true });
  return directory;
}

export function safeEvidence(argIndex = 2) {
  const explicit = process.argv[argIndex] && !process.argv[argIndex].startsWith('--')
    ? process.argv[argIndex]
    : process.env.AGENTSCREEN_EVIDENCE_DIR;
  if (explicit) {
    const directory = resolve(explicit);
    mkdirSync(directory, { recursive: true });
    return { directory, cleanup: false };
  }
  const directory = mkdtempSync(join(tmpdir(), 'as-qa-evidence-'));
  return { directory, cleanup: true };
}

export function jsonFile(path, report) {
  writeFileSync(path, JSON.stringify(report, null, 2) + '\n');
}

export function command(env, ...args) {
  let stdout;
  try {
    stdout = execFileSync(binary, [...args, '--json'], { env, encoding: 'utf8', timeout: 22000, stdio: ['ignore', 'pipe', 'pipe'] });
  } catch (error) {
    if (!error.stdout) throw error;
    stdout = error.stdout;
  }
  return JSON.parse(stdout);
}

export function commandResult(env, args, options = {}) {
  const binPath = options.bin || binary;
  try {
    const stdout = execFileSync(binPath, args, {
      env,
      encoding: 'utf8',
      timeout: options.timeout ?? 22000,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let json = null;
    try { json = JSON.parse(stdout); } catch {}
    return { status: 0, stdout, stderr: '', json };
  } catch (error) {
    const stdout = typeof error.stdout === 'string' ? error.stdout : '';
    const stderr = typeof error.stderr === 'string' ? error.stderr : '';
    let json = null;
    try { json = JSON.parse(stdout); } catch {}
    return {
      status: typeof error.status === 'number' ? error.status : 1,
      stdout,
      stderr,
      json,
      signal: error.signal ?? null,
    };
  }
}

export function isSandboxSocketEperm(result) {
  const msg = `${result?.json?.error?.message || ''} ${result?.stderr || ''} ${result?.stdout || ''}`;
  return /Operation not permitted/i.test(msg) && /Connect to AgentScreen|socket|control\.sock/i.test(msg);
}

export function requireSuccess(reply) {
  if (!reply.ok) throw new Error(`${reply.error?.code}: ${reply.error?.message}`);
  return reply;
}

export async function eventually(check, description, milliseconds = 5000) {
  const deadline = performance.now() + milliseconds;
  do {
    if (await check()) return;
    await delay(60);
  } while (performance.now() < deadline);
  throw new Error(`Timed out: ${description}`);
}

export async function withService(directory, operation) {
  if (process.platform !== 'darwin') throw new Error('This regression needs a logged-in macOS session.');
  if (!existsSync(binary)) throw new Error(`Build AgentScreen first or set AGENTSCREEN_BIN: ${binary}`);
  const runtime = mkdtempSync(join(tmpdir(), 'as-qa-'));
  const env = { ...process.env, AGENTSCREEN_RUNTIME_DIR: runtime };
  const log = openSync(join(directory, 'service.log'), 'a');
  const controller = new AbortController();
  const daemon = spawn(binary, ['serve'], { env, stdio: ['ignore', log, log] });
  closeSync(log);
  const exited = once(daemon, 'close');
  exited.catch(() => {});
  const interrupted = () => controller.abort(new Error('Regression interrupted'));
  process.once('SIGINT', interrupted);
  process.once('SIGTERM', interrupted);
  try {
    await eventually(() => existsSync(join(runtime, 'control.sock')) || daemon.exitCode !== null, 'start service');
    if (daemon.exitCode !== null) throw new Error('AgentScreen service exited. See service.log.');
    const call = (...args) => command(env, ...args);
    return await operation(call, { env, controller, pid: daemon.pid });
  } finally {
    process.off('SIGINT', interrupted);
    process.off('SIGTERM', interrupted);
    if (daemon.exitCode === null && daemon.signalCode === null) daemon.kill('SIGTERM');
    await exited;
    rmSync(runtime, { recursive: true, force: true });
  }
}

/**
 * Hardware-safe mock service runner. ALWAYS enforces AGENTSCREEN_BACKEND=mock
 * and AGENTSCREEN_ALLOW_REAL_DISPLAY=0 so CGVirtualDisplay is never touched.
 */
export async function withMockService(directory, operation, extraEnv = {}) {
  if (!existsSync(binary)) throw new Error(`Build AgentScreen first or set AGENTSCREEN_BIN: ${binary}`);
  const runtime = mkdtempSync('/tmp/as-mock-');
  const env = {
    ...process.env,
    AGENTSCREEN_RUNTIME_DIR: runtime,
    AGENTSCREEN_BACKEND: 'mock',
    AGENTSCREEN_ALLOW_REAL_DISPLAY: '0',
    AGENTSCREEN_MOCK_CONNECT_MS: '0',
    ...extraEnv,
  };
  const logPath = join(directory, 'mock-service.log');
  const log = openSync(logPath, 'a');
  const controller = new AbortController();
  const daemon = spawn(binary, ['serve', '--backend', 'mock'], { env, stdio: ['ignore', log, log] });
  closeSync(log);
  const exited = once(daemon, 'close');
  exited.catch(() => {});
  const interrupted = () => controller.abort(new Error('Mock verification interrupted'));
  process.once('SIGINT', interrupted);
  process.once('SIGTERM', interrupted);
  try {
    await eventually(() => existsSync(join(runtime, 'control.sock')) || daemon.exitCode !== null, 'start mock service');
    if (daemon.exitCode !== null) {
      const logContent = existsSync(logPath) ? readFileSync(logPath, 'utf8') : '';
      throw new Error(`AgentScreen mock service exited (${daemon.exitCode}). ${logContent}`);
    }
    const call = (...args) => command(env, ...args);
    const callRaw = (...args) => commandResult(env, args);
    return await operation({ call, callRaw, env, controller, pid: daemon.pid, runtime, daemon, exited });
  } finally {
    process.off('SIGINT', interrupted);
    process.off('SIGTERM', interrupted);
    if (daemon.exitCode === null && daemon.signalCode === null) {
      daemon.kill('SIGTERM');
    }
    await exited;
    rmSync(runtime, { recursive: true, force: true });
  }
}

export function inspectPNG(buffer) {
  if (!Buffer.isBuffer(buffer) || buffer.length < 33) {
    throw new Error(`Invalid PNG buffer length: ${buffer?.length ?? 0}`);
  }
  const magic = buffer.subarray(0, 8).toString('hex');
  if (magic !== '89504e470d0a1a0a') {
    throw new Error(`Invalid PNG signature: ${magic}`);
  }
  const ihdrType = buffer.subarray(12, 16).toString('ascii');
  if (ihdrType !== 'IHDR') {
    throw new Error(`Expected IHDR chunk, got: ${ihdrType}`);
  }
  const width = buffer.readUInt32BE(16);
  const height = buffer.readUInt32BE(20);
  const bitDepth = buffer.readUInt8(24);
  const colorType = buffer.readUInt8(25);
  let hasIDAT = false;
  let hasIEND = false;
  let offset = 8;
  while (offset + 12 <= buffer.length) {
    const length = buffer.readUInt32BE(offset);
    const type = buffer.subarray(offset + 4, offset + 8).toString('ascii');
    if (type === 'IDAT' && length > 0) hasIDAT = true;
    if (type === 'IEND') { hasIEND = true; break; }
    offset += 12 + length;
  }
  if (!hasIDAT || !hasIEND) {
    throw new Error(`Incomplete PNG chunks (hasIDAT=${hasIDAT}, hasIEND=${hasIEND})`);
  }
  return { width, height, bitDepth, colorType, bytes: buffer.length };
}

/**
 * Parse a named `Record<string, string>` constant from a TypeScript file
 * without requiring `--experimental-strip-types` on older Node 22 minors.
 */
export function parseTsStringCatalog(source, exportName) {
  const marker = new RegExp(`export\\s+const\\s+${exportName}\\b[^=]*=\\s*\\{`);
  const match = marker.exec(source);
  if (!match) {
    throw new Error(`Could not find exported catalog "${exportName}"`);
  }
  let idx = match.index + match[0].length;
  let depth = 1;
  while (idx < source.length && depth > 0) {
    const ch = source[idx];
    if (ch === '"' || ch === "'" || ch === '`') {
      const quote = ch;
      idx += 1;
      while (idx < source.length) {
        if (source[idx] === '\\') { idx += 2; continue; }
        if (source[idx] === quote) { idx += 1; break; }
        idx += 1;
      }
      continue;
    }
    if (ch === '/' && source[idx + 1] === '/') {
      const end = source.indexOf('\n', idx + 2);
      idx = end === -1 ? source.length : end + 1;
      continue;
    }
    if (ch === '/' && source[idx + 1] === '*') {
      const end = source.indexOf('*/', idx + 2);
      idx = end === -1 ? source.length : end + 2;
      continue;
    }
    if (ch === '{') depth += 1;
    else if (ch === '}') depth -= 1;
    idx += 1;
  }
  if (depth !== 0) {
    throw new Error(`Unclosed object literal for "${exportName}"`);
  }
  const body = source.slice(match.index + match[0].length, idx - 1);
  const entries = new Map();
  const entryRe = /"((?:[^"\\]|\\.)*)"\s*:\s*"((?:[^"\\]|\\.)*)"\s*,?/g;
  let entry;
  while ((entry = entryRe.exec(body)) !== null) {
    const key = JSON.parse(`"${entry[1]}"`);
    const val = JSON.parse(`"${entry[2]}"`);
    if (entries.has(key)) {
      throw new Error(`Duplicate i18n key "${key}" in ${exportName}`);
    }
    entries.set(key, val);
  }
  return entries;
}

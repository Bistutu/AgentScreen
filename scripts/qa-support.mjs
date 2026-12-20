import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { existsSync, mkdirSync, mkdtempSync, openSync, closeSync, rmSync, writeFileSync } from 'node:fs';
import { homedir, tmpdir } from 'node:os';
import { resolve, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';
import { setTimeout as delay } from 'node:timers/promises';

const require = createRequire(import.meta.url);
export const root = fileURLToPath(new URL('..', import.meta.url));
export const binary = resolve(process.env.AGENTSCREEN_BIN || join(root, '.build/debug/agentscreen'));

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
  const runtime = mkdtempSync(join(tmpdir(), 'sf-qa-'));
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

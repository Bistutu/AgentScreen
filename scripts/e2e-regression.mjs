#!/usr/bin/env node
/**
 * Hardware-safe full-stack E2E regression suite for AgentScreen (Go + MyGo + Vue 3).
 *
 * Launches the real Go binary with `--headless-bridge 127.0.0.1:<port>` under
 * `AGENTSCREEN_BACKEND=mock AGENTSCREEN_ALLOW_REAL_DISPLAY=0` (ZERO CGVirtualDisplay),
 * serves `frontend/dist` on a loopback HTTP server, and drives real Chromium through:
 *   - Empty State (Light EN) -> screenshot
 *   - Quick Create 1080p -> Live Stage Canvas non-blank pixel check (Light EN) -> screenshot
 *   - Create Display modal -> screenshot -> Create Portrait display
 *   - Sidebar + Wall view switch (Light EN & Dark EN) -> screenshots
 *   - Stream settings (60 FPS, Native, Cursor, Pause/Resume)
 *   - Move Window popover (PID 1001)
 *   - Extend Lease (+30m)
 *   - Permissions & Settings modal (Dark zh-Hans) -> screenshot
 *   - Pop-out Preview view (`/?mode=popout&sessionId=...`) -> screenshot
 *   - Close displays -> back to Empty State
 *
 * Driver resolution:
 *   1. Playwright (`PLAYWRIGHT_MODULE`, `playwright`, or `playwright-core`) — primary.
 *   2. Zero-dependency Node 22 native CDP WebSocket fallback against local Chrome/Chromium.
 */

import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, '..');
const require = createRequire(import.meta.url);

const MIME_TYPES = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.ico': 'image/x-icon',
  '.woff2': 'font/woff2',
  '.webp': 'image/webp',
};

function parseArgs(argv) {
  let outDir = process.env.AGENTSCREEN_E2E_OUT || path.join(repoRoot, 'qa/e2e-screenshots');
  let binPath = process.env.AGENTSCREEN_E2E_BIN || '';
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--out-dir') {
      if (!argv[i + 1]) throw new Error('Missing value for --out-dir');
      outDir = argv[++i];
    } else if (arg === '--bin') {
      if (!argv[i + 1]) throw new Error('Missing value for --bin');
      binPath = argv[++i];
    } else if (arg === '--help' || arg === '-h') {
      console.log('Usage: node scripts/e2e-regression.mjs [--out-dir <dir>] [--bin <binary>]');
      process.exit(0);
    } else {
      throw new Error(`Unknown option: ${arg}`);
    }
  }
  return { outDir: path.resolve(outDir), binPath: binPath ? path.resolve(binPath) : '' };
}

function tryLoadPlaywright() {
  const candidates = [
    process.env.PLAYWRIGHT_MODULE,
    'playwright',
    'playwright-core',
  ].filter(Boolean);
  for (const mod of candidates) {
    try {
      return require(mod);
    } catch {
      // try next candidate
    }
  }
  return null;
}

function findChromeExecutable() {
  const candidates = [
    process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE,
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/Applications/Chromium.app/Contents/MacOS/Chromium',
    '/usr/bin/google-chrome',
    '/usr/bin/chromium',
    '/usr/bin/chromium-browser',
  ].filter(Boolean);
  for (const p of candidates) {
    if (fs.existsSync(p)) return p;
  }
  return '';
}

async function findFreePort() {
  const srv = net.createServer();
  srv.unref();
  await new Promise((resolve, reject) => {
    srv.once('error', reject);
    srv.listen(0, '127.0.0.1', resolve);
  });
  const port = srv.address().port;
  await new Promise((resolve) => srv.close(() => resolve()));
  return port;
}

async function waitForHttp(url, timeoutMs = 30000) {
  const deadline = Date.now() + timeoutMs;
  let lastErr;
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url);
      if (res.ok) return res;
      lastErr = new Error(`HTTP ${res.status}`);
    } catch (err) {
      lastErr = err;
    }
    await new Promise((r) => setTimeout(r, 120));
  }
  throw new Error(`Timed out waiting for ${url}: ${lastErr}`);
}

function killProcessGroup(child) {
  if (!child || !child.pid || child.exitCode !== null) return;
  try {
    process.kill(-child.pid, 'SIGTERM');
  } catch {
    try { child.kill('SIGTERM'); } catch {}
  }
}

function forceKillProcessGroup(child) {
  if (!child || !child.pid || child.exitCode !== null) return;
  try {
    process.kill(-child.pid, 'SIGKILL');
  } catch {
    try { child.kill('SIGKILL'); } catch {}
  }
}

function startStaticServer(distDir) {
  const resolvedDist = path.resolve(distDir);
  const server = http.createServer((req, res) => {
    const reqUrl = new URL(req.url || '/', 'http://127.0.0.1');
    let relPath;
    try {
      relPath = decodeURIComponent(reqUrl.pathname);
    } catch {
      res.writeHead(400).end('Bad Request');
      return;
    }
    if (relPath === '/') relPath = '/index.html';
    const candidate = path.resolve(resolvedDist, `.${relPath}`);
    if (!candidate.startsWith(resolvedDist + path.sep) && candidate !== resolvedDist) {
      res.writeHead(403).end('Forbidden');
      return;
    }
    let filePath = candidate;
    if (!fs.existsSync(filePath) || fs.statSync(filePath).isDirectory()) {
      filePath = path.join(resolvedDist, 'index.html');
    }
    const ext = path.extname(filePath).toLowerCase();
    res.writeHead(200, { 'Content-Type': MIME_TYPES[ext] || 'application/octet-stream' });
    fs.createReadStream(filePath).pipe(res);
  });
  return new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => {
      resolve({ server, port: server.address().port });
    });
  });
}

async function launchCDPDriver(tmpDir, consoleErrors, pageErrors) {
  const chromePath = findChromeExecutable();
  if (!chromePath) {
    throw new Error('Neither Playwright nor local Chrome/Chromium was found.');
  }
  const cdpPort = await findFreePort();
  const profileDir = path.join(tmpDir, 'chrome-profile');
  fs.mkdirSync(profileDir, { recursive: true });
  const chromeProc = spawn(
    chromePath,
    [
      '--headless=new',
      '--disable-gpu',
      '--no-first-run',
      '--no-default-browser-check',
      `--remote-debugging-port=${cdpPort}`,
      `--user-data-dir=${profileDir}`,
      '--window-size=1180,760',
      'about:blank',
    ],
    { detached: true, stdio: ['ignore', 'pipe', 'pipe'] }
  );
  // Drain Chrome stdout/stderr to prevent 64 KB OS pipe buffer deadlocks.
  chromeProc.stdout?.resume();
  chromeProc.stderr?.resume();

  await waitForHttp(`http://127.0.0.1:${cdpPort}/json/version`, 20000);
  const targets = await (await fetch(`http://127.0.0.1:${cdpPort}/json/list`)).json();
  const pageTarget = targets.find((t) => t.type === 'page') ?? targets[0];
  if (!pageTarget?.webSocketDebuggerUrl) {
    killProcessGroup(chromeProc);
    throw new Error('Could not find CDP page WebSocket target');
  }

  const ws = new WebSocket(pageTarget.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => {
    ws.addEventListener('open', resolve, { once: true });
    ws.addEventListener('error', reject, { once: true });
  });

  let nextId = 1;
  let wsClosed = false;
  const pending = new Map();
  const rejectAll = (reason) => {
    wsClosed = true;
    for (const [, { reject }] of pending) reject(reason);
    pending.clear();
  };
  ws.addEventListener('close', () => rejectAll(new Error('CDP WebSocket closed')));
  ws.addEventListener('error', () => rejectAll(new Error('CDP WebSocket error')));
  chromeProc.once('exit', (code) => rejectAll(new Error(`Chrome exited prematurely (${code})`)));
  ws.addEventListener('message', (ev) => {
    const msg = JSON.parse(String(ev.data));
    if (msg.id && pending.has(msg.id)) {
      const { resolve, reject } = pending.get(msg.id);
      pending.delete(msg.id);
      if (msg.error) reject(new Error(msg.error.message || JSON.stringify(msg.error)));
      else resolve(msg.result);
      return;
    }
    if (msg.method === 'Runtime.consoleAPICalled' && msg.params?.type === 'error') {
      const text = (msg.params.args || []).map((a) => a.value ?? a.description ?? '').join(' ');
      consoleErrors.push(text);
    }
    if (msg.method === 'Runtime.exceptionThrown') {
      pageErrors.push(msg.params?.exceptionDetails?.text || 'Runtime.exceptionThrown');
    }
  });

  const send = (method, params = {}) => {
    if (wsClosed) return Promise.reject(new Error(`CDP closed before ${method}`));
    const id = nextId++;
    return new Promise((resolve, reject) => {
      pending.set(id, { resolve, reject });
      ws.send(JSON.stringify({ id, method, params }));
    });
  };

  await send('Page.enable');
  await send('Runtime.enable');
  await send('Emulation.setDeviceMetricsOverride', {
    width: 1180,
    height: 760,
    deviceScaleFactor: 1,
    mobile: false,
  });

  const evalJS = async (expression) => {
    const res = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (res.exceptionDetails) throw new Error(res.exceptionDetails.text || 'JS eval failed');
    return res.result?.value;
  };
  const waitFor = async (body, timeoutMs = 15000, label = body) => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      if (await evalJS(`Boolean((() => { ${body} })())`)) return;
      await new Promise((r) => setTimeout(r, 80));
    }
    throw new Error(`CDP waitFor timed out: ${label}`);
  };

  return {
    name: 'cdp-native',
    async goto(url) {
      await send('Page.navigate', { url });
      await waitFor('return document.readyState === "complete"', 20000, 'readyState');
    },
    async waitVisible(testId, timeoutMs = 15000) {
      await waitFor(
        `const el = document.querySelector('[data-testid="${testId}"]'); if (!el) return false; const st = getComputedStyle(el); const r = el.getBoundingClientRect(); return st.display !== 'none' && st.visibility !== 'hidden' && r.width > 0 && r.height > 0;`,
        timeoutMs,
        `visible:${testId}`
      );
    },
    async waitSelector(selector, timeoutMs = 15000) {
      await waitFor(
        `const el = document.querySelector(${JSON.stringify(selector)}); if (!el) return false; const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0;`,
        timeoutMs,
        `selector:${selector}`
      );
    },
    async click(testId) {
      await this.waitVisible(testId);
      await evalJS(`document.querySelector('[data-testid="${testId}"]')?.click()`);
    },
    async clickSelector(selector) {
      await this.waitSelector(selector);
      await evalJS(`document.querySelector(${JSON.stringify(selector)})?.click()`);
    },
    async count(testId) {
      return await evalJS(`document.querySelectorAll('[data-testid="${testId}"]').length`);
    },
    async innerText(testId) {
      await this.waitVisible(testId);
      return await evalJS(`document.querySelector('[data-testid="${testId}"]')?.innerText ?? ''`);
    },
    async evalExpr(expr) {
      return await evalJS(expr);
    },
    async waitExpr(expr, timeoutMs = 15000) {
      await waitFor(`return Boolean(${expr});`, timeoutMs, expr);
    },
    async screenshot(filePath) {
      const { data } = await send('Page.captureScreenshot', { format: 'png' });
      fs.writeFileSync(filePath, Buffer.from(data, 'base64'));
    },
    async sleep(ms) {
      await new Promise((r) => setTimeout(r, ms));
    },
    async close() {
      wsClosed = true;
      try { ws.close(); } catch {}
      killProcessGroup(chromeProc);
      await new Promise((r) => setTimeout(r, 200));
      forceKillProcessGroup(chromeProc);
    },
  };
}

async function launchPlaywrightDriver(pw, consoleErrors, pageErrors) {
  const launchOpts = { headless: true };
  let browser;
  if (process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE) {
    launchOpts.executablePath = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE;
    browser = await pw.chromium.launch(launchOpts);
  } else {
    try {
      browser = await pw.chromium.launch(launchOpts);
    } catch (err) {
      const fallback = findChromeExecutable();
      if (!fallback) throw err;
      browser = await pw.chromium.launch({ headless: true, executablePath: fallback });
    }
  }
  const context = await browser.newContext({ viewport: { width: 1180, height: 760 } });
  const page = await context.newPage();
  page.on('console', (msg) => {
    if (msg.type() === 'error') consoleErrors.push(msg.text());
  });
  page.on('pageerror', (err) => pageErrors.push(String(err)));

  return {
    name: 'playwright',
    async goto(url) {
      await page.goto(url, { waitUntil: 'domcontentloaded' });
    },
    async waitVisible(testId, timeoutMs = 15000) {
      await page.getByTestId(testId).waitFor({ state: 'visible', timeout: timeoutMs });
    },
    async waitSelector(selector, timeoutMs = 15000) {
      await page.locator(selector).first().waitFor({ state: 'visible', timeout: timeoutMs });
    },
    async click(testId) {
      await page.getByTestId(testId).click();
    },
    async clickSelector(selector) {
      await page.locator(selector).first().click();
    },
    async count(testId) {
      return await page.getByTestId(testId).count();
    },
    async innerText(testId) {
      return await page.getByTestId(testId).innerText();
    },
    async evalExpr(expr) {
      return await page.evaluate(expr);
    },
    async waitExpr(expr, timeoutMs = 15000) {
      await page.waitForFunction(expr, undefined, { timeout: timeoutMs });
    },
    async screenshot(filePath) {
      await page.screenshot({ path: filePath });
    },
    async sleep(ms) {
      await page.waitForTimeout(ms);
    },
    async close() {
      await browser.close().catch(() => {});
    },
  };
}

async function verifyNonBlankDisplayCanvas(driver) {
  await driver.waitExpr(
    `(() => {
      const el = document.querySelector('[data-testid="display-canvas"]');
      if (!el) return false;
      const r = el.getBoundingClientRect();
      if (r.width < 100 || r.height < 60) return false;
      if (el.tagName === 'IMG') return el.complete && el.naturalWidth > 0 && el.naturalHeight > 0;
      if (el.tagName === 'CANVAS') {
        const ctx = el.getContext('2d');
        if (!ctx || el.width === 0 || el.height === 0) return false;
        const patch = 16;
        const cols = 5, rows = 5;
        let min = 255 * 3, max = 0;
        for (let gy = 0; gy < rows; gy++) {
          for (let gx = 0; gx < cols; gx++) {
            const x = Math.min(Math.max(0, Math.floor((el.width - patch) * gx / (cols - 1))), Math.max(0, el.width - 1));
            const y = Math.min(Math.max(0, Math.floor((el.height - patch) * gy / (rows - 1))), Math.max(0, el.height - 1));
            const w = Math.min(patch, el.width - x);
            const h = Math.min(patch, el.height - y);
            const data = ctx.getImageData(x, y, w, h).data;
            for (let i = 0; i < data.length; i += 4) {
              const lum = data[i] + data[i + 1] + data[i + 2];
              if (lum < min) min = lum;
              if (lum > max) max = lum;
              if (max - min > 12) return true;
            }
          }
        }
        return false;
      }
      return true;
    })()`,
    15000
  );
}

async function main() {
  const { outDir, binPath } = parseArgs(process.argv.slice(2));
  const distDir = path.join(repoRoot, 'frontend/dist');
  assert.ok(fs.existsSync(path.join(distDir, 'index.html')), 'frontend/dist/index.html missing — run `npm --prefix frontend run build` first');
  fs.mkdirSync(outDir, { recursive: true });

  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'agentscreen-e2e-'));
  const runtimeDir = path.join(tmpDir, 'runtime');
  const homeDir = path.join(tmpDir, 'home');
  fs.mkdirSync(runtimeDir, { recursive: true, mode: 0o700 });
  fs.mkdirSync(homeDir, { recursive: true });

  const bridgePort = await findFreePort();
  const bridgeUrl = `http://127.0.0.1:${bridgePort}`;
  let staticSrv;
  let goProc;
  let driver;
  let cleaned = false;
  const goLogs = [];

  const cleanup = async () => {
    if (cleaned) return;
    cleaned = true;
    if (driver) await driver.close().catch(() => {});
    if (staticSrv) await new Promise((r) => staticSrv.close(() => r()));
    killProcessGroup(goProc);
    await new Promise((r) => setTimeout(r, 250));
    forceKillProcessGroup(goProc);
    fs.rmSync(tmpDir, { recursive: true, force: true });
  };
  const onSignal = (sig) => {
    const exitCode = sig === 'SIGTERM' ? 143 : 130;
    console.error(`[e2e] received ${sig}, cleaning up...`);
    cleanup().finally(() => process.exit(exitCode));
  };
  process.once('SIGINT', onSignal);
  process.once('SIGTERM', onSignal);

  try {
    let bridgeBin = binPath;
    if (!bridgeBin) {
      bridgeBin = path.join(tmpDir, 'AgentScreen-e2e');
      console.log(`[e2e] building Go desktop binary (${bridgeBin})...`);
      execFileSync('go', ['build', '-o', bridgeBin, '.'], {
        cwd: repoRoot,
        env: { ...process.env, CGO_ENABLED: '0' },
        stdio: 'pipe',
      });
    }
    assert.ok(fs.existsSync(bridgeBin), `Binary not found: ${bridgeBin}`);

    console.log(`[e2e] starting headless bridge on ${bridgeUrl} (backend=mock, allow_real_display=0)...`);
    goProc = spawn(bridgeBin, ['--headless-bridge', `127.0.0.1:${bridgePort}`], {
      cwd: repoRoot,
      detached: true,
      env: {
        ...process.env,
        HOME: homeDir,
        AGENTSCREEN_RUNTIME_DIR: runtimeDir,
        AGENTSCREEN_BACKEND: 'mock',
        AGENTSCREEN_ALLOW_REAL_DISPLAY: '0',
        AGENTSCREEN_MOCK_CONNECT_MS: '0',
      },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    goProc.stdout.on('data', (d) => goLogs.push(d.toString()));
    goProc.stderr.on('data', (d) => goLogs.push(d.toString()));
    await waitForHttp(`${bridgeUrl}/api/state`, 30000);

    const started = await startStaticServer(distDir);
    staticSrv = started.server;
    const appOrigin = `http://127.0.0.1:${started.port}`;
    const appUrl = `${appOrigin}/?bridge=${encodeURIComponent(bridgeUrl)}`;

    const consoleErrors = [];
    const pageErrors = [];
    const pw = tryLoadPlaywright();
    driver = pw
      ? await launchPlaywrightDriver(pw, consoleErrors, pageErrors)
      : await launchCDPDriver(tmpDir, consoleErrors, pageErrors);
    console.log(`[e2e] browser driver ready: ${driver.name}`);

    const snap = async (name) => {
      const p = path.join(outDir, name);
      await driver.sleep(180);
      await driver.screenshot(p);
      assert.ok(fs.statSync(p).size > 2000, `Screenshot unexpectedly tiny: ${p}`);
      console.log(`[e2e] saved ${name}`);
    };

    // Force Light EN baseline via Settings
    await driver.goto(appUrl);
    await driver.waitVisible('studio-empty-state');
    await driver.click('toolbar-settings-btn');
    await driver.waitVisible('permissions-modal');
    await driver.click('appearance-light');
    await driver.click('language-en');
    await driver.click('permissions-done-btn');
    await driver.waitVisible('studio-empty-state');

    // 1. Empty State (Light EN)
    await snap('01-empty-light-en.png');

    // 2. Quick Create 1080p -> Live Stage non-blank pixel check (Light EN)
    await driver.click('quick-create-fhd1080');
    await driver.waitVisible('live-stage-view');
    await verifyNonBlankDisplayCanvas(driver);
    // Verify ASPF v1 binary preview delivery from headless bridge
    const afterQuickState = await (await fetch(`${bridgeUrl}/api/state`)).json();
    assert.ok(afterQuickState.sessions?.length >= 1, 'Expected session after quick-create');
    const firstSession = afterQuickState.sessions[0];
    assert.equal(firstSession.expiresAt ?? null, null, 'Expected quick-create unlimited display (expiresAt == null)');
    let aspfRes;
    const aspfDeadline = Date.now() + 5000;
    while (Date.now() < aspfDeadline) {
      aspfRes = await fetch(
        `${bridgeUrl}/api/preview/frame/${encodeURIComponent(firstSession.id)}?fmt=aspf&base=0`
      );
      if (aspfRes.status === 200) break;
      await new Promise((r) => setTimeout(r, 100));
    }
    assert.ok(aspfRes && aspfRes.status === 200, `Expected ASPF 200, got ${aspfRes?.status}`);
    const aspfType = (aspfRes.headers.get('content-type') || '').toLowerCase();
    assert.ok(aspfType.includes('application/octet-stream'), `Expected octet-stream Content-Type, got "${aspfType}"`);
    const aspfEnc = aspfRes.headers.get('x-frame-encoding') || '';
    assert.ok(aspfEnc === 'keyframe' || aspfEnc === 'delta', `Expected X-Frame-Encoding keyframe|delta, got "${aspfEnc}"`);
    const aspfBytes = new Uint8Array(await aspfRes.arrayBuffer());
    assert.ok(aspfBytes.length >= 16, `Expected ASPF packet >= 16 bytes, got ${aspfBytes.length}`);
    assert.equal(
      String.fromCharCode(aspfBytes[0], aspfBytes[1], aspfBytes[2], aspfBytes[3]),
      'ASPF',
      'Expected ASPF magic header bytes'
    );
    await snap('02-stage-1080p-light-en.png');

    // 3. Create Display modal -> screenshot -> Create Portrait display ("No limit" -> expiresAt == null)
    await driver.click('toolbar-new-btn');
    await driver.waitVisible('create-display-modal');
    await snap('03-create-modal-light-en.png');
    await driver.click('create-preset-portrait');
    await driver.click('create-lease-none');
    await driver.click('create-submit-btn');
    await driver.waitVisible('display-sidebar');
    await verifyNonBlankDisplayCanvas(driver);
    const afterPortraitState = await (await fetch(`${bridgeUrl}/api/state`)).json();
    const portraitSession = afterPortraitState.sessions.find((s) => s.size?.width === 1080 && s.size?.height === 1920);
    assert.ok(portraitSession, 'Expected Portrait display in state');
    assert.equal(portraitSession.expiresAt ?? null, null, 'Expected "No limit" display to have expiresAt == null');
    await snap('04-sidebar-light-en.png');

    // 4. Wall View (Light EN & Dark EN) + verify toast does not overlap card footers
    await driver.click('layout-wall-btn');
    await driver.waitVisible('display-wall-view');
    const toastOverlap = await driver.evalExpr(`(() => {
      const toast = document.querySelector('[data-testid="studio-toast"]');
      if (!toast) return null;
      const tr = toast.getBoundingClientRect();
      const footers = [...document.querySelectorAll('[data-testid^="wall-tile-"] footer')];
      for (const f of footers) {
        const fr = f.getBoundingClientRect();
        const overlaps = tr.left < fr.right && tr.right > fr.left && tr.top < fr.bottom && tr.bottom > fr.top;
        if (overlaps) return { toast: { top: tr.top, bottom: tr.bottom }, footer: { top: fr.top, bottom: fr.bottom } };
      }
      return null;
    })()`);
    assert.equal(toastOverlap, null, `Wall toast overlaps card footer: ${JSON.stringify(toastOverlap)}`);
    await snap('05-wall-light-en.png');

    await driver.click('toolbar-settings-btn');
    await driver.waitVisible('permissions-modal');
    await driver.click('appearance-dark');
    await driver.click('permissions-done-btn');
    await driver.waitVisible('display-wall-view');
    await snap('06-wall-dark-en.png');

    // Return to Stage view
    await driver.click('layout-stage-btn');
    await driver.waitVisible('live-stage-view');

    // 5. Stream settings (60 FPS, Native, Cursor, Pause/Resume)
    await driver.click('toolbar-stream-btn');
    await driver.waitVisible('stream-settings-popover');
    await driver.click('stream-fps-60');
    await driver.click('stream-native-toggle');
    await driver.click('stream-cursor-toggle');
    await driver.click('stream-pause-toggle');
    await driver.waitVisible('overlay-paused');
    await driver.click('stream-pause-toggle');
    await driver.waitExpr(`!document.querySelector('[data-testid="overlay-paused"]')`);
    // Close popover
    await driver.click('toolbar-stream-btn');

    // 6. Move Window popover (PID 1001)
    await driver.click('toolbar-move-btn');
    await driver.waitVisible('move-window-popover');
    await driver.waitSelector('[data-testid^="move-window-row-"]');
    const rowText = await driver.evalExpr(
      `document.querySelector('[data-testid^="move-window-row-"]')?.innerText ?? ''`
    );
    assert.ok(rowText.length > 0, 'Expected at least one movable window row');
    await driver.clickSelector('[data-testid^="move-window-row-"]');
    await driver.sleep(200);

    // 7. Extend Lease (+30m) — ensure a leased display is selected first
    if ((await driver.count('stage-extend-30m')) === 0) {
      await driver.click('toolbar-new-btn');
      await driver.waitVisible('create-display-modal');
      await driver.click('create-preset-hd720');
      await driver.click('create-lease-minutes30');
      await driver.click('create-submit-btn');
      await driver.waitVisible('stage-extend-30m');
    }
    await driver.click('stage-extend-30m');
    await driver.sleep(150);

    // 8. Permissions & Settings modal (Dark zh-Hans)
    await driver.click('toolbar-settings-btn');
    await driver.waitVisible('permissions-modal');
    await driver.click('appearance-dark');
    await driver.click('language-zh-Hans');
    await driver.waitExpr(`document.body.innerText.includes('权限与设置')`);
    await snap('07-settings-dark-zh.png');
    await driver.click('permissions-done-btn');

    // 9. Pop-out Preview view (`/?mode=popout&sessionId=...`)
    const state = await (await fetch(`${bridgeUrl}/api/state`)).json();
    assert.ok(state.sessions && state.sessions.length >= 2, 'Expected at least 2 active sessions');
    const popoutSessionId = state.sessions[0].id;
    const popoutRes = await fetch(`${bridgeUrl}/api/displays/${encodeURIComponent(popoutSessionId)}/popout`, {
      method: 'POST',
    });
    assert.equal(popoutRes.status, 200, `Expected POST /api/displays/${popoutSessionId}/popout to return 200, got ${popoutRes.status}`);
    const popoutUrl = `${appOrigin}/?mode=popout&sessionId=${encodeURIComponent(popoutSessionId)}&bridge=${encodeURIComponent(bridgeUrl)}`;
    await driver.goto(popoutUrl);
    await driver.waitVisible('popout-preview-view');
    await verifyNonBlankDisplayCanvas(driver);
    await driver.waitExpr(
      `(() => {
        const el = document.querySelector('[data-testid="display-canvas"]');
        if (!el) return false;
        if (el.tagName === 'IMG') return el.complete && el.naturalWidth > 360;
        if (el.tagName === 'CANVAS') return el.width > 360;
        return true;
      })()`,
      15000
    );
    await snap('08-popout-dark-zh.png');

    // 10. Close displays -> back to Empty State (bounded loop)
    await driver.goto(appUrl);
    await driver.waitVisible('live-stage-view');
    const MAX_CLOSE_ITERS = 12;
    let closeIters = 0;
    while (closeIters < MAX_CLOSE_ITERS) {
      closeIters++;
      const stillStage = await driver.count('stage-close-btn');
      if (stillStage === 0) break;
      await driver.click('stage-close-btn');
      const hasConfirm = await driver.count('confirm-close-modal');
      if (hasConfirm > 0) {
        await driver.click('confirm-close-submit');
      }
      await driver.sleep(200);
      if ((await driver.count('studio-empty-state')) > 0) break;
    }
    assert.ok(closeIters <= MAX_CLOSE_ITERS, `Close loop exceeded ${MAX_CLOSE_ITERS} iterations`);
    await driver.waitVisible('studio-empty-state');

    assert.deepEqual(pageErrors, [], `Page errors detected: ${pageErrors.join('; ')}`);
    assert.deepEqual(consoleErrors, [], `Console errors detected: ${consoleErrors.join('; ')}`);
    console.log(`[e2e] PASS — all Studio flows & 8 screenshots verified (${outDir})`);
  } catch (err) {
    console.error('[e2e] FAILED:', err);
    if (goLogs.length) {
      console.error('[e2e] Go bridge logs:\n' + goLogs.join('').slice(-4000));
    }
    process.exitCode = 1;
  } finally {
    await cleanup();
  }
}

main();

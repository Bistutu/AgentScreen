import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createServer } from 'node:http';
import { once } from 'node:events';
import { setTimeout as delay } from 'node:timers/promises';
import { mkdtempSync, readFileSync, readdirSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { pathToFileURL } from 'node:url';
import { randomUUID } from 'node:crypto';
import { evidence, eventually, jsonFile, loadPlaywright, loadFocusHelper, requireSuccess, root, startExtensionDiagnostics, withService } from './qa-support.mjs';

const directory = evidence();
const report = { ok: false, cases: [], diagnostics: [] };
const { chromium } = loadPlaywright();
const helper = loadFocusHelper();
const extensionPath = process.env.AGENTSCREEN_EXTENSION_DIR;
let translationURL = process.env.AGENTSCREEN_TRANSLATION_URL;
const extensionDiagnostics = translationURL ? startExtensionDiagnostics() : null;
let server;
try {
  if (translationURL === 'fixture') {
    const source = readFileSync(join(root, 'testdata/fixtures/translation.html'));
    server = createServer((request, response) => {
      if (request.url !== '/') { response.writeHead(204).end(); return; }
      response.writeHead(200, {'Content-Type': 'text/html; charset=utf-8', 'Content-Language': 'en'});
      response.end(source);
    });
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    translationURL = `http://127.0.0.1:${server.address().port}/`;
  }
  await withService(directory, async (call, { controller, pid }) => {
    if (translationURL && !extensionPath) throw new Error('Specify AGENTSCREEN_EXTENSION_DIR for the translation test.');
    const measure = process.env.AGENTSCREEN_MEASURE_IDLE === '1';
    const measuredPIDs = measure ? {daemon: pid, windowServer: windowServerPID()} : {};
    if (measure) {
      report.noDisplaySample = await sampleDesktop(measuredPIDs, controller.signal);
    }
    const display = requireSuccess(call('create', '--size', '1920x1080', '--name',
      `AgentScreen browser ${randomUUID().slice(0, 8)}`, '--ttl', '180')).session;
    report.display = display;
    const profile = mkdtempSync(join(tmpdir(), 'sf-browser-'));
    let browserClosed = false;
    let browser;
    const monitor = helper.startFocusEventMonitor();
    try {
      await monitor.ready;
      browser = await helper.launchFocusSafePersistentContext({
        chromium, profileDir: profile, browserPath: chromium.executablePath(),
        headless: false, background: true, displayTarget: `name:${display.name}`,
        viewport: { width: 1170, height: 810 },
        browserArgs: ['--no-first-run', '--no-default-browser-check', '--disable-background-networking', '--disable-features=Translate',
          ...extensionPath ? [`--disable-extensions-except=${resolve(extensionPath)}`, `--load-extension=${resolve(extensionPath)}`] : []],
      });
      await extensionDiagnostics?.start(browser.context);
      const page = browser.context.pages().find(candidate => candidate.url().startsWith('about:blank#fluentread-background-'));
      assert.ok(page, 'The guarded launch did not produce an owned tab');
      controller.signal.throwIfAborted();
      report.placement = browser.windowPlacement;
      assert.equal(report.placement.displayId, display.displayID);
      assert.equal(report.placement.browserFrontmost, false);
      report.cases.push('headed Chromium created on the named virtual display');
      page.on('pageerror', error => report.diagnostics.push(error.message));
      page.on('console', message => {
        if (['error', 'warning'].includes(message.type())) report.diagnostics.push(message.text());
      });
      const fixture = pathToFileURL(join(root, 'testdata/fixtures/workspace.html'));
      await page.goto(fixture.href);
      assert.equal(await page.title(), 'AgentScreen browser regression');
      const task = page.getByRole('button', {name: 'Run task'});
      await task.click();
      const status = page.getByRole('status');
      await status.getByText('Running on the virtual display').waitFor();
      await page.screenshot({ path: join(directory, 'chromium-page.png'), animations: 'disabled' });
      const frame = join(directory, 'chromium-display.png');
      requireSuccess(call('screenshot', display.id, '--output', frame));
      const png = readFileSync(frame);
      assert.equal(png.readUInt32BE(16), 1920);
      assert.equal(png.readUInt32BE(20), 1080);
      if (measure) {
        const expectedAnimation = await page.locator('.pulse').evaluate(node => getComputedStyle(node).animationName);
        assert.equal(expectedAnimation, 'progress');
        const activePIDs = {...measuredPIDs, chromiumBrowser: report.placement.focusSafety?.browserPid};
        await delay(1200, undefined, {signal: controller.signal});
        report.noPreviewSample = await sampleDesktop(activePIDs, controller.signal);
        const extra = [];
        try {
          for (const size of ['1280x720', '1080x1920']) {
            extra.push(requireSuccess(call('create', '--size', size, '--name', `QA ${size}`, '--ttl', '120')).session);
          }
          assert.equal(requireSuccess(call('list')).sessions.filter(session => session.bounds).length, 3);
          const pulse = page.locator('.pulse');
          const xBefore = (await pulse.boundingBox()).x;
          await delay(1200, undefined, {signal: controller.signal});
          assert.notEqual((await pulse.boundingBox()).x, xBefore);
          report.threeDisplaySample = await sampleDesktop(activePIDs, controller.signal);
          report.measurementDisplays = [display, ...extra].map(session => session.size);
        } finally {
          for (const session of extra) requireSuccess(call('close', session.id));
        }
        assert.equal(requireSuccess(call('list')).sessions.length, 1);
        report.cases.push('resource samples for one and three displays with the same Chromium workload');
      }
      await page.getByRole('button', {name: 'Reset task'}).click();
      await status.getByText('Ready').waitFor();
      assert.deepEqual(report.diagnostics, []);
      report.cases.push('page click, virtual-display PNG and reset through CDP');
      if (extensionPath) {
        const expected = JSON.parse(readFileSync(join(extensionPath, 'manifest.json'), 'utf8'));
        const localesDirectory = join(extensionPath, '_locales');
        const names = expected.name.startsWith('__MSG_')
          ? readdirSync(localesDirectory, {withFileTypes: true}).filter(entry => entry.isDirectory()).map(entry => {
              const translations = JSON.parse(readFileSync(join(localesDirectory, entry.name, 'messages.json'), 'utf8'));
              return translations[expected.name.slice(6, -2)]?.message;
            }).filter(Boolean)
          : [expected.name];
        let selectedWorker;
        await eventually(async () => {
          for (const worker of browser.context.serviceWorkers()) {
            if (new URL(worker.url()).pathname !== '/' + expected.background.service_worker) continue;
            const actual = await worker.evaluate(() => {
              const {name, version} = chrome.runtime.getManifest();
              const resolved = name.startsWith('__MSG_') ? chrome.i18n.getMessage(name.slice(6, -2)) : name;
              return {name: resolved, version, id: chrome.runtime.id};
            });
            if (actual.version === expected.version && names.includes(actual.name)) {
              report.extension = actual;
              selectedWorker = worker;
              return true;
            }
          }
          return false;
        }, `load ${names[0]} ${expected.version} service worker`, 15000);
        report.cases.push('unpacked MV3 extension loaded in its own profile');
        if (translationURL) {
          extensionDiagnostics.setExtensionId(report.extension.id);
          await extensionDiagnostics.attachPage(page, 'agentscreen-translation');
          extensionDiagnostics.setPhase('initialize-clean-profile');
          const popup = await helper.newPageWithoutForeground(browser.context);
          try {
            await extensionDiagnostics.attachPage(popup, 'agentscreen-fluentread-popup');
            await popup.goto(`chrome-extension://${report.extension.id}/popup.html`, {waitUntil: 'domcontentloaded'});
            await popup.locator('body').waitFor();
            await delay(400);
          } finally {
            await popup.close();
          }
          const pageSession = await browser.context.newCDPSession(page);
          await pageSession.send('Emulation.setFocusEmulationEnabled', {enabled: true});
          extensionDiagnostics.setPhase('load-public-fixture');
          await page.goto(translationURL, {waitUntil: 'domcontentloaded', timeout: 18000});
          await page.waitForSelector('#fluent-read-page-styles', {state: 'attached', timeout: 15000});
          report.translationConfig = await selectedWorker.evaluate(async url => {
            const tabs = await chrome.tabs.query({});
            const tab = tabs.find(candidate => candidate.url === url);
            if (!tab?.id) throw new Error('FluentRead could not find the test tab');
            await chrome.tabs.update(tab.id, {active: true});
            let {config} = await chrome.storage.local.get('config');
            if (typeof config === 'string') config = JSON.parse(config);
            return {on: config?.on, hotkey: config?.hotkey, service: config?.service, to: config?.to};
          }, page.url());
          const target = page.locator('p').first();
          const selector = '.fluent-read-bilingual-content';
          await target.waitFor();
          await delay(1000);
          report.pageReady = await page.evaluate(() => ({
            focused: document.hasFocus(), visibility: document.visibilityState,
            text: document.querySelector('p')?.textContent?.trim().slice(0, 160),
          }));
          await page.screenshot({path: join(directory, 'fluentread-source.png')});
          assert.match(report.pageReady.text ?? '', /[A-Za-z]{4}/, 'FluentRead needs an untranslated English source paragraph');
          const expectedHotkey = report.translationConfig.hotkey || 'Control';
          assert.equal(expectedHotkey, 'Control');
          assert.notEqual(report.translationConfig.on, false);
          report.translationCounts = [];
          for (const expectedCount of [1, 0, 1]) {
            extensionDiagnostics.setPhase(`translation-${report.translationCounts.length + 1}`);
            const box = await target.boundingBox();
            assert.ok(box, 'The public fixture paragraph must be visible');
            const x = box.x + box.width * 0.35;
            const y = box.y + box.height / 2;
            await page.mouse.move(x, y);
            await page.mouse.click(x, y);
            await page.keyboard.down(expectedHotkey);
            await page.keyboard.up(expectedHotkey);
            await eventually(async () => await target.locator(selector).count() === expectedCount,
              `FluentRead inline translation count ${expectedCount}`, 24000);
            report.translationCounts.push(expectedCount);
            if (await page.locator('p').count() > 1) assert.equal(await page.locator('p').nth(1).locator(selector).count(), 0);
            await page.screenshot({path: join(directory, `fluentread-toggle-${report.translationCounts.length}.png`)});
          }
          const translated = await target.locator(selector).first().textContent();
          assert.match(translated, /[\u3400-\u9fff]/u);
          await extensionDiagnostics.flush();
          extensionDiagnostics.assertClean();
          report.cases.push('FluentRead translate, restore, and translate through CDP');
        }
      }
    } finally {
      try {
        if (extensionDiagnostics) {
          await extensionDiagnostics.flush().catch(() => {});
          report.extensionDiagnostics = extensionDiagnostics.snapshot();
        }
        if (browser) {
          await browser.close();
          browserClosed = true;
        }
        await monitor.stop();
        const ownedPID = report.placement?.focusSafety?.browserPid;
        report.browserActivationCount = monitor.events.filter(event => event.pid === ownedPID).length;
        if (ownedPID) assert.equal(report.browserActivationCount, 0);
      } finally {
        if (browserClosed) rmSync(profile, { recursive: true, force: true });
        const closed = call('close', display.id);
        if (!closed.ok && closed.error.code !== 'not_found') requireSuccess(closed);
      }
    }
    assert.deepEqual(requireSuccess(call('list')).sessions, []);
    report.cases.push('owned profile, browser, and virtual display cleaned up');
  });
  report.ok = true;
  process.stdout.write(`Playwright passed (${report.cases.length} cases)\n`);
} catch (error) {
  report.error = error.stack;
  console.error(error);
  process.exitCode = 1;
} finally {
  server?.close();
  jsonFile(join(directory, 'playwright.json'), report);
}

function processUsage(pid) {
  const [clock, rss] = execFileSync('/bin/ps', ['-p', String(pid), '-o', 'time=,rss='],
    {encoding: 'utf8', timeout: 2000}).trim().split(/\s+/);
  const cpu = clock.split(':').reduce((seconds, part) => seconds * 60 + Number(part), 0);
  assert.ok(Number.isFinite(cpu) && Number(rss) > 0);
  return {cpu, rss: Number(rss)};
}

function windowServerPID() {
  try {
    const lines = execFileSync('/usr/bin/pgrep', ['-x', 'WindowServer'], {encoding: 'utf8', timeout: 2000})
      .trim().split(/\s+/);
    return lines.length === 1 && /^\d+$/.test(lines[0]) ? Number(lines[0]) : null;
  } catch {
    return null;
  }
}

function systemGPU() {
  try {
    const state = execFileSync('/usr/sbin/ioreg', ['-r', '-c', 'IOAccelerator', '-d', '1', '-l'], {
      encoding: 'utf8', timeout: 2000, maxBuffer: 1024 * 1024,
    });
    const matches = [...state.matchAll(/"Device Utilization %"=(\d+)/g)];
    return matches.length === 1 ? Number(matches[0][1]) : null;
  } catch {
    return null;
  }
}

async function sampleDesktop(pids, signal) {
  const entries = Object.entries(pids).filter(([, pid]) => Number.isInteger(pid));
  const began = performance.now();
  const before = new Map(entries.map(([kind, pid]) => [kind, processUsage(pid)]));
  const devices = [];
  const rssSamples = Object.fromEntries(entries.map(([kind]) => [kind, []]));
  const after = new Map();
  for (let index = 0; index < 8; index++) {
    await delay(950, undefined, {signal});
    for (const [kind, pid] of entries) {
      const usage = processUsage(pid);
      rssSamples[kind].push(usage.rss);
      after.set(kind, usage);
    }
    const device = systemGPU();
    if (device !== null) devices.push(device);
  }
  const seconds = (performance.now() - began) / 1000;
  const processes = Object.fromEntries(entries.map(([kind]) => {
    const cpu = after.get(kind).cpu - before.get(kind).cpu;
    return [kind, {
      cpuSeconds: Number(cpu.toFixed(2)),
      percentOfSingleCore: Number((cpu * 100 / seconds).toFixed(2)),
      firstRSSKiB: before.get(kind).rss,
      lastRSSKiB: after.get(kind).rss,
      peakSampledRSSKiB: Math.max(...rssSamples[kind], before.get(kind).rss),
    }];
  }));
  return {seconds, processes, systemWideGPUPercentSamples: devices};
}

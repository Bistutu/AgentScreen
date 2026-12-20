import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import { createReadStream, existsSync, realpathSync, statSync } from 'node:fs';
import { extname, join, resolve, sep } from 'node:path';
import { evidence, jsonFile, loadPlaywright } from './qa-support.mjs';

const screenshots = evidence();
const distInput = resolve(process.argv[3] || '../../../sites/sideframe/dist');
if (!existsSync(distInput)) {
  console.error(`Site dist directory not found: ${distInput}`);
  process.exit(2);
}
const dist = realpathSync(distInput);
const mime = {'.html': 'text/html; charset=utf-8', '.css': 'text/css', '.js': 'text/javascript',
  '.png': 'image/png', '.zip': 'application/zip', '.gz': 'application/gzip' };
const server = createServer((request, response) => {
  try {
    const {pathname} = new URL(request.url, 'http://127.0.0.1');
    const candidate = resolve(dist, '.' + (pathname === '/' ? '/index.html' : decodeURIComponent(pathname)));
    if (!candidate.startsWith(dist + sep)) throw new Error('Path outside dist');
    const file = realpathSync(candidate);
    if (!file.startsWith(dist + sep) || !statSync(file).isFile()) throw new Error('Missing asset');
    response.setHeader('Content-Type', mime[extname(file)] || 'application/octet-stream');
    response.setHeader('Content-Length', statSync(file).size);
    if (request.method === 'HEAD') response.end();
    else createReadStream(file).pipe(response);
  } catch {
    response.writeHead(404).end();
  }
});
server.listen(0, '127.0.0.1');
await once(server, 'listening');
const url = `http://127.0.0.1:${server.address().port}`;
const { chromium } = loadPlaywright();
let browser;
const report = {ok: false, cases: [], errors: []};
try {
  browser = await chromium.launch();
  const context = await browser.newContext({
    viewport: {width: 1440, height: 1000}, reducedMotion: 'reduce',
    permissions: ['clipboard-read', 'clipboard-write'], acceptDownloads: true,
  });
  const page = await context.newPage();
  page.on('pageerror', error => report.errors.push(error.message));
  page.on('response', res => { if (!res.ok()) report.errors.push(`${res.status()} ${res.url()}`); });
  await page.goto(url, {waitUntil: 'networkidle'});
  assert.match(await page.title(), /Sideframe/);
  assert.equal(await page.locator('.hero-visual img').evaluate(img => img.naturalWidth > 0), true);
  await page.screenshot({path: join(screenshots, 'site-desktop.png'), fullPage: true});
  await page.getByRole('tab', {name: '创建'}).focus();
  await page.keyboard.press('ArrowRight');
  const tab = page.getByRole('tab', {name: '截图'});
  assert.equal(await tab.getAttribute('aria-selected'), 'true');
  const command = await page.locator('#command').textContent();
  assert.match(command, /sideframe screenshot <session>/);
  await page.getByRole('button', {name: '复制'}).click();
  await page.getByRole('button', {name: '已复制'}).waitFor();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), command);
  report.cases.push('keyboard-accessible CLI tabs and clipboard');

  const download = page.waitForEvent('download');
  await page.getByRole('link', {name: '下载 macOS 试用版'}).click();
  const file = await download;
  assert.match(file.suggestedFilename(), /^Sideframe-0\.1\.0-macOS-universal\.zip$/);
  assert.equal(await file.failure(), null);
  for (const link of await page.locator('a[download]').all()) {
    const response = await context.request.head(new URL(await link.getAttribute('href'), url).href);
    assert.ok(response.ok());
    assert.ok(Number(response.headers()['content-length']) > 0);
  }
  report.cases.push('real release download and asset status');

  await page.setViewportSize({width: 390, height: 844});
  await page.goto(url, {waitUntil: 'networkidle'});
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
  await page.screenshot({path: join(screenshots, 'site-mobile.png'), fullPage: true});
  assert.deepEqual(report.errors, []);
  report.cases.push('mobile layout, image rendering, and runtime diagnostics');
  report.ok = true;
  console.log(`Website passed (${report.cases.length} cases)`);
} catch (error) {
  report.failure = error.stack;
  console.error(error);
  process.exitCode = 1;
} finally {
  await browser?.close();
  server.close();
  jsonFile(join(screenshots, 'site.json'), report);
}

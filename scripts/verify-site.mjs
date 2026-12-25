import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import { createReadStream, existsSync, readFileSync, realpathSync, statSync } from 'node:fs';
import { extname, join, resolve, sep } from 'node:path';
import { evidence, jsonFile, loadPlaywright, root } from './qa-support.mjs';

const screenshots = evidence();
const distInput = resolve(process.argv[3] || join(root, 'site'));
if (!existsSync(distInput)) {
  console.error(`Site dist directory not found: ${distInput}`);
  process.exit(2);
}
const dist = realpathSync(distInput);
const mime = {
  '.html': 'text/html; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.ico': 'image/x-icon',
  '.json': 'application/json; charset=utf-8',
  '.zip': 'application/zip',
  '.gz': 'application/gzip',
};

const server = createServer((request, response) => {
  try {
    const { pathname } = new URL(request.url, 'http://127.0.0.1');
    const decoded = decodeURIComponent(pathname);
    let candidate = resolve(dist, '.' + (decoded.endsWith('/') ? decoded + 'index.html' : decoded));
    if (candidate !== dist && !candidate.startsWith(dist + sep)) {
      throw new Error('Path outside dist');
    }
    if (existsSync(candidate) && statSync(candidate).isDirectory()) {
      candidate = join(candidate, 'index.html');
    }
    const file = realpathSync(candidate);
    if (!file.startsWith(dist + sep) || !statSync(file).isFile()) {
      throw new Error('Missing asset');
    }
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
const baseUrl = `http://127.0.0.1:${server.address().port}`;
const { chromium } = loadPlaywright();

const routes = [
  { path: '/', slug: 'en-index', locale: 'en', kind: 'home' },
  { path: '/faq.html', slug: 'en-faq', locale: 'en', kind: 'faq' },
  { path: '/zh/', slug: 'zh-index', locale: 'zh', kind: 'home' },
  { path: '/zh/faq.html', slug: 'zh-faq', locale: 'zh', kind: 'faq' },
];

let browser;
const report = { ok: false, cases: [], errors: [] };

function attachListeners(page, label) {
  page.on('pageerror', (error) => report.errors.push(`[${label}] pageerror: ${error.message}`));
  page.on('console', (msg) => {
    if (msg.type() === 'error') {
      report.errors.push(`[${label}] console.error: ${msg.text()}`);
    }
  });
  page.on('response', (res) => {
    if (res.status() >= 400) {
      report.errors.push(`[${label}] HTTP ${res.status()} ${res.url()}`);
    }
  });
}

async function verifyStageAndCopy(page, isMobile, routeLabel) {
  const metrics = await page.evaluate(() => {
    const stageCard = document.querySelector('.stage-card');
    const heroGrid = document.querySelector('.hero-grid');
    const stageSvg = document.querySelector('svg.stage-svg');
    const copyBtn = document.querySelector('[data-copy]');
    const cs = stageCard ? getComputedStyle(stageCard) : null;
    const gridCs = heroGrid ? getComputedStyle(heroGrid) : null;
    const stageRect = stageCard ? stageCard.getBoundingClientRect() : null;
    const gridRect = heroGrid ? heroGrid.getBoundingClientRect() : null;
    const svgRect = stageSvg ? stageSvg.getBoundingClientRect() : null;
    const copyRect = copyBtn ? copyBtn.getBoundingClientRect() : null;
    const contentLeft = gridRect && gridCs ? gridRect.left + parseFloat(gridCs.paddingLeft) : 0;
    const contentRight = gridRect && gridCs ? gridRect.right - parseFloat(gridCs.paddingRight) : 0;
    return {
      innerWidth: window.innerWidth,
      scrollWidth: document.documentElement.scrollWidth,
      marginLeft: cs?.marginLeft,
      marginRight: cs?.marginRight,
      stageRightDelta: stageRect && gridRect ? Math.abs(stageRect.right - contentRight) : 999,
      stageLeftDelta: stageRect && gridRect ? Math.abs(stageRect.left - contentLeft) : 999,
      svgWidth: svgRect?.width || 0,
      svgHeight: svgRect?.height || 0,
      copyVisible: Boolean(
        copyRect &&
        copyRect.width > 0 &&
        copyRect.height >= 30 &&
        copyRect.left >= 0 &&
        copyRect.right <= window.innerWidth
      ),
      copyRect,
    };
  });

  assert.equal(
    metrics.scrollWidth <= metrics.innerWidth,
    true,
    `${routeLabel}: horizontal overflow (${metrics.scrollWidth} > ${metrics.innerWidth})`
  );
  assert.equal(metrics.marginLeft, '0px', `${routeLabel}: stage-card marginLeft must be 0px`);
  assert.equal(metrics.marginRight, '0px', `${routeLabel}: stage-card marginRight must be 0px`);
  assert.ok(
    metrics.stageRightDelta <= 2,
    `${routeLabel}: stage-card right edge misaligned by ${metrics.stageRightDelta}px`
  );
  if (isMobile) {
    assert.ok(
      metrics.stageLeftDelta <= 2,
      `${routeLabel}: mobile stage-card left edge misaligned by ${metrics.stageLeftDelta}px`
    );
    assert.ok(
      metrics.svgWidth >= 280 && metrics.svgHeight >= 150,
      `${routeLabel}: mobile stage-svg too small (${metrics.svgWidth}x${metrics.svgHeight})`
    );
  } else {
    assert.ok(
      metrics.svgWidth >= 340 && metrics.svgHeight >= 200,
      `${routeLabel}: desktop stage-svg too small (${metrics.svgWidth}x${metrics.svgHeight})`
    );
  }
  assert.equal(
    metrics.copyVisible,
    true,
    `${routeLabel}: copy button not fully visible within viewport (${JSON.stringify(metrics.copyRect)})`
  );
}

try {
  // 1. Static HTML audit: zero inline style="..." attributes in all 4 HTML files.
  const htmlFiles = ['index.html', 'faq.html', 'zh/index.html', 'zh/faq.html'];
  for (const rel of htmlFiles) {
    const html = readFileSync(join(dist, rel), 'utf8');
    assert.equal(
      /\sstyle\s*=/i.test(html),
      false,
      `Static HTML ${rel} must not contain inline style="..." attributes`
    );
  }
  report.cases.push('zero-inline-styles-in-html');

  browser = await chromium.launch();

  // 2. Desktop (1440x900) full pass across all 4 bilingual routes (normal motion)
  const desktopContext = await browser.newContext({
    viewport: { width: 1440, height: 900 },
    permissions: ['clipboard-read', 'clipboard-write'],
  });
  const page = await desktopContext.newPage();
  attachListeners(page, 'desktop');

  for (const route of routes) {
    await page.goto(`${baseUrl}${route.path}`, { waitUntil: 'networkidle' });
    assert.match(await page.title(), /AgentScreen/);

    const brandLoaded = await page.locator('.brand img').evaluate((img) => img.complete && img.naturalWidth > 0);
    assert.equal(brandLoaded, true, `${route.slug}: brand mark.svg failed to load`);

    const noOverflow = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
    assert.equal(noOverflow, true, `${route.slug} desktop: horizontal overflow`);

    if (route.kind === 'home') {
      await verifyStageAndCopy(page, false, `${route.slug} desktop`);
    }

    await page.screenshot({ path: join(screenshots, `${route.slug}-desktop.png`), fullPage: true });
  }
  report.cases.push('desktop-all-4-routes-rendered-and-overflow-free');

  // 3. Keyboard WAI-ARIA tabs + sliding indicator + clipboard copy + live region (EN & ZH)
  for (const spec of [
    { path: '/', secondTab: 'macOS Create', thirdTab: 'Capture JSON', copyIdle: 'Copy', copyDone: 'Copied', expectedCmd: /agentscreen screenshot --output/ },
    { path: '/zh/', secondTab: 'macOS 创建', thirdTab: '截图 JSON', copyIdle: '复制', copyDone: '已复制', expectedCmd: /agentscreen screenshot --output/ },
  ]) {
    await page.goto(`${baseUrl}${spec.path}`, { waitUntil: 'networkidle' });

    // Initial pre-populated Linux tab checks
    const panel = page.locator('#console-panel');
    assert.equal(await panel.getAttribute('role'), 'tabpanel');
    assert.equal(await panel.getAttribute('aria-labelledby'), 'tab-linux');
    assert.match(await page.locator('[data-command-output]').textContent(), /agentscreen run/);

    // Focus tab 1 and press ArrowRight twice -> macOS -> Capture
    const linuxTab = page.locator('#tab-linux');
    await linuxTab.focus();
    await page.keyboard.press('ArrowRight');
    const secondTab = page.getByRole('tab', { name: spec.secondTab });
    assert.equal(await secondTab.getAttribute('aria-selected'), 'true');
    assert.equal(await secondTab.getAttribute('tabindex'), '0');
    assert.equal(await linuxTab.getAttribute('tabindex'), '-1');
    assert.equal(await panel.getAttribute('aria-labelledby'), 'tab-macos');

    await page.keyboard.press('ArrowRight');
    const thirdTab = page.getByRole('tab', { name: spec.thirdTab });
    assert.equal(await thirdTab.getAttribute('aria-selected'), 'true');
    assert.equal(await thirdTab.getAttribute('aria-controls'), 'console-panel');
    assert.equal(await panel.getAttribute('aria-labelledby'), 'tab-capture');

    // Verify GPU-composited sliding indicator matches active tab offsetLeft & offsetWidth
    const indicatorAligned = await page.evaluate(() => {
      const tab = document.querySelector('#tab-capture');
      const ind = document.querySelector('[data-tab-indicator]');
      if (!tab || !ind) return false;
      return ind.style.transform === `translateX(${tab.offsetLeft}px) scaleX(${tab.offsetWidth})`;
    });
    assert.equal(indicatorAligned, true, `${spec.path}: sliding tab indicator transform mismatch`);

    const command = (await page.locator('[data-command-output]').textContent()) || '';
    assert.match(command, spec.expectedCmd);

    // Click copy and verify label, .is-copied class, clipboard content, and aria-live status
    const copyBtn = page.locator('[data-copy]');
    assert.equal((await copyBtn.textContent()).trim(), spec.copyIdle);
    await copyBtn.click();
    await page.waitForFunction(
      (expected) => {
        const btn = document.querySelector('[data-copy]');
        const status = document.querySelector('[data-copy-status]');
        return Boolean(
          btn &&
          btn.classList.contains('is-copied') &&
          btn.textContent.includes(expected) &&
          status &&
          status.textContent.trim().length > 0
        );
      },
      spec.copyDone
    );
    const clip = await page.evaluate(() => navigator.clipboard.readText());
    assert.equal(clip, command);

    // Verify overlapping rapid Copy multi-clicks under async clipboard latency do not leak reset timers
    if (spec.path === '/') {
      const noTimerRace = await page.evaluate(async () => {
        const btn = document.querySelector('[data-copy]');
        const origWrite = navigator.clipboard.writeText.bind(navigator.clipboard);
        navigator.clipboard.writeText = (text) =>
          new Promise((resolveWrite) => setTimeout(() => resolveWrite(origWrite(text)), 60));
        try {
          btn.click();
          await new Promise((r) => setTimeout(r, 15));
          btn.click();
          await new Promise((r) => setTimeout(r, 900));
          btn.click();
          // Past 1600ms from click 1/2, but well within 1600ms of click 3
          await new Promise((r) => setTimeout(r, 860));
          return btn.classList.contains('is-copied');
        } finally {
          navigator.clipboard.writeText = origWrite;
        }
      });
      assert.equal(noTimerRace, true, 'Overlapping rapid Copy clicks leaked an earlier reset timer');
    }
  }
  report.cases.push('bilingual-keyboard-tabs-aria-and-clipboard-live-region');

  // 4. FAQ Search, Category Filter, Empty-State Reset, and Interruptible Rapid Accordion Toggle (EN & ZH)
  for (const faqSpec of [
    { path: '/faq.html', query: 'ImageMagick', category: 'linux', emptyQuery: 'zzzz-no-match-999', resetLabel: 'Reset filters' },
    { path: '/zh/faq.html', query: 'ImageMagick', category: 'linux', emptyQuery: 'zzzz-无匹配-999', resetLabel: '重置筛选' },
  ]) {
    await page.goto(`${baseUrl}${faqSpec.path}`, { waitUntil: 'networkidle' });

    const countEl = page.locator('[data-faq-count]');
    const initialCountText = await countEl.textContent();
    assert.match(initialCountText, /17/);

    // Category filter
    await page.locator(`[data-faq-filter="${faqSpec.category}"]`).click();
    const linuxVisible = await page.locator('.faq-item:not([hidden])').count();
    assert.equal(linuxVisible, 4);

    // Search within category
    const searchInput = page.locator('[data-faq-search]');
    await searchInput.fill(faqSpec.query);
    assert.equal(await page.locator('.faq-item:not([hidden])').count(), 1);
    assert.equal(await page.locator('[data-faq-clear]').isVisible(), true);

    // Trigger empty state and click Reset filters
    await searchInput.fill(faqSpec.emptyQuery);
    assert.equal(await page.locator('[data-faq-empty]').isVisible(), true);
    await page.getByRole('button', { name: faqSpec.resetLabel }).click();
    assert.equal(await page.locator('[data-faq-empty]').isVisible(), false);
    assert.equal(await page.locator('.faq-item:not([hidden])').count(), 17);
    assert.equal(await searchInput.inputValue(), '');

    // Interruptible rapid accordion toggling: closed -> triple-click -> open; open -> triple-click -> closed
    const secondItem = page.locator('details.faq-item').nth(1);
    const secondSummary = secondItem.locator(':scope > summary');
    assert.equal(await secondItem.evaluate((el) => el.open), false);

    // Rapid triple click from closed (open -> mid-open close -> mid-close open)
    await secondSummary.click();
    await page.waitForTimeout(35);
    await secondSummary.click();
    await page.waitForTimeout(35);
    await secondSummary.click();
    await page.waitForTimeout(260);
    assert.equal(await secondItem.evaluate((el) => el.open && el.dataset.state === 'open'), true);

    // Rapid triple click from open (close -> mid-close open -> mid-open close)
    await secondSummary.click();
    await page.waitForTimeout(35);
    await secondSummary.click();
    await page.waitForTimeout(35);
    await secondSummary.click();
    await page.waitForTimeout(260);
    assert.equal(await secondItem.evaluate((el) => !el.open && el.dataset.state === 'closed'), true);
  }
  report.cases.push('bilingual-faq-search-filter-reset-and-interruptible-accordions');

  await desktopContext.close();

  // 5. Mobile (390x844) pass across all 4 routes + Copy visible + aligned header + Mobile Navigation + 320px gutter check
  const mobileContext = await browser.newContext({
    viewport: { width: 390, height: 844 },
    permissions: ['clipboard-read', 'clipboard-write'],
  });
  const mobilePage = await mobileContext.newPage();
  attachListeners(mobilePage, 'mobile');

  for (const route of routes) {
    await mobilePage.goto(`${baseUrl}${route.path}`, { waitUntil: 'networkidle' });

    const noOverflow = await mobilePage.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
    assert.equal(noOverflow, true, `${route.slug} mobile: horizontal overflow`);

    // Verify all 3 mobile header action controls share identical height (34px on fine pointer)
    const headerHeightsAligned = await mobilePage.evaluate(() => {
      const lang = document.querySelector('.lang-switch')?.getBoundingClientRect().height;
      const gh = document.querySelector('.nav-actions .btn-sm')?.getBoundingClientRect().height;
      const toggle = document.querySelector('[data-nav-toggle]')?.getBoundingClientRect().height;
      return Boolean(lang && gh && toggle && Math.abs(lang - gh) <= 0.5 && Math.abs(toggle - lang) <= 0.5);
    });
    assert.equal(headerHeightsAligned, true, `${route.slug} mobile: header action button heights misaligned`);

    if (route.kind === 'home') {
      await verifyStageAndCopy(mobilePage, true, `${route.slug} mobile`);

      // Verify stacked platform cards show Status pills cleanly within 390px viewport
      const statusInView = await mobilePage.evaluate(() => {
        const pills = Array.from(document.querySelectorAll('.status-pill'));
        return pills.length === 3 && pills.every((el) => {
          const r = el.getBoundingClientRect();
          return r.width > 0 && r.left >= 0 && r.right <= window.innerWidth;
        });
      });
      assert.equal(statusInView, true, `${route.slug} mobile: platform status pills clipped`);
    }

    // Verify mobile navigation menu opens, is opaque (no nested backdrop-filter ghosting), has >= 44px links, and closes on Escape
    const navToggle = mobilePage.locator('[data-nav-toggle]');
    assert.equal(await navToggle.isVisible(), true, `${route.slug} mobile: nav toggle hidden`);
    assert.equal(await navToggle.getAttribute('aria-expanded'), 'false');

    await navToggle.click();
    const mobileNav = mobilePage.locator('#mobile-nav');
    await mobileNav.waitFor({ state: 'visible' });
    assert.equal(await navToggle.getAttribute('aria-expanded'), 'true');

    const navOpaque = await mobileNav.evaluate((el) => {
      const cs = getComputedStyle(el);
      return cs.backgroundColor === 'rgb(13, 18, 24)' && cs.backdropFilter === 'none';
    });
    assert.equal(navOpaque, true, `${route.slug} mobile: #mobile-nav should be opaque obsidian without nested backdrop-filter`);

    const linkHeightsOk = await mobileNav.locator('a').evaluateAll((links) =>
      links.length === 4 &&
      links.every((a) => a.offsetHeight >= 44 && Math.round(a.getBoundingClientRect().height) >= 44)
    );
    assert.equal(linkHeightsOk, true, `${route.slug} mobile: nav links must have >= 44px height`);

    await mobilePage.keyboard.press('Escape');
    await mobileNav.waitFor({ state: 'hidden' });
    assert.equal(await navToggle.getAttribute('aria-expanded'), 'false');
    const toggleFocused = await navToggle.evaluate((el) => document.activeElement === el);
    assert.equal(toggleFocused, true, `${route.slug} mobile: Escape should return focus to nav toggle`);

    // On home routes, also verify outside-click close AND in-page link close
    if (route.kind === 'home') {
      await navToggle.click();
      await mobileNav.waitFor({ state: 'visible' });
      await mobilePage.mouse.click(195, 500);
      await mobileNav.waitFor({ state: 'hidden' });
      assert.equal(await navToggle.getAttribute('aria-expanded'), 'false');

      await navToggle.click();
      await mobileNav.waitFor({ state: 'visible' });
      await mobileNav.locator('a[href="#quickstart"]').click();
      await mobileNav.waitFor({ state: 'hidden' });
      assert.equal(await navToggle.getAttribute('aria-expanded'), 'false');
      await mobilePage.evaluate(() => window.scrollTo(0, 0));
    }

    await mobilePage.screenshot({ path: join(screenshots, `${route.slug}-mobile.png`), fullPage: true });
  }

  // Verify 320px narrow mobile retains clean symmetric right gutter & zero horizontal overflow
  await mobilePage.setViewportSize({ width: 320, height: 640 });
  for (const narrowPath of ['/', '/zh/']) {
    await mobilePage.goto(`${baseUrl}${narrowPath}`, { waitUntil: 'networkidle' });
    const narrowMetrics = await mobilePage.evaluate(() => {
      const toggleRect = document.querySelector('[data-nav-toggle]')?.getBoundingClientRect();
      return {
        noOverflow: document.documentElement.scrollWidth <= window.innerWidth,
        toggleRight: toggleRect ? toggleRect.right : 999,
      };
    });
    assert.equal(narrowMetrics.noOverflow, true, `${narrowPath} 320px: horizontal overflow`);
    assert.ok(
      narrowMetrics.toggleRight <= 310,
      `${narrowPath} 320px: header right gutter collapsed (toggleRight=${narrowMetrics.toggleRight})`
    );
  }
  report.cases.push('mobile-390px-and-320px-all-4-routes-copy-stacked-cards-and-mobile-nav');

  await mobileContext.close();

  // 6. Reduced-motion verification across EN landing + EN FAQ
  const reducedContext = await browser.newContext({
    viewport: { width: 1440, height: 900 },
    reducedMotion: 'reduce',
    permissions: ['clipboard-read', 'clipboard-write'],
  });
  const reducedPage = await reducedContext.newPage();
  attachListeners(reducedPage, 'reduced-motion');

  await reducedPage.goto(`${baseUrl}/`, { waitUntil: 'networkidle' });
  await reducedPage.locator('#tab-linux').focus();
  await reducedPage.keyboard.press('ArrowRight');
  assert.equal(await reducedPage.locator('#tab-macos').getAttribute('aria-selected'), 'true');
  await reducedPage.locator('[data-copy]').click();
  await reducedPage.waitForFunction(() => document.querySelector('[data-copy]')?.classList.contains('is-copied'));

  await reducedPage.goto(`${baseUrl}/faq.html`, { waitUntil: 'networkidle' });
  const firstFaq = reducedPage.locator('details.faq-item').first();
  assert.equal(await firstFaq.evaluate((el) => el.open), true);
  await firstFaq.locator(':scope > summary').click();
  // Synchronous collapse under reduced motion
  assert.equal(await firstFaq.evaluate((el) => !el.open && el.dataset.state === 'closed'), true);
  await firstFaq.locator(':scope > summary').click();
  assert.equal(await firstFaq.evaluate((el) => el.open && el.dataset.state === 'open'), true);

  await reducedContext.close();
  report.cases.push('reduced-motion-instant-transitions-and-zero-errors');

  assert.deepEqual(report.errors, []);
  report.ok = true;
  console.log(`Website passed (${report.cases.length} cases): ${report.cases.join(', ')}`);
} catch (error) {
  report.failure = error.stack;
  console.error(error);
  process.exitCode = 1;
} finally {
  await browser?.close();
  server.close();
  jsonFile(join(screenshots, 'site.json'), report);
}

import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, readdirSync, readFileSync, rmSync, statSync } from 'node:fs';
import { join, relative } from 'node:path';
import { binary, commandResult, jsonFile, parseTsStringCatalog, root, safeEvidence } from './qa-support.mjs';

const { directory, cleanup } = safeEvidence();
const report = {
  ok: false,
  checks: [],
  warnings: [],
};

const SKIP_DIRS = new Set(['.git', 'node_modules', 'build', 'dist', 'qa', '.mygo', 'test-results']);

function walk(dir, results = []) {
  if (!existsSync(dir)) return results;
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.isDirectory() && SKIP_DIRS.has(entry.name)) continue;
    const full = join(dir, entry.name);
    if (entry.isDirectory()) walk(full, results);
    else results.push(full);
  }
  return results;
}

function placeholders(str) {
  const matches = str.match(/\{[a-zA-Z0-9_]+\}/g);
  return matches ? [...matches].sort() : [];
}

try {
  // 1. Legacy Swift / Obj-C / nested-Go removal check
  const forbiddenLegacyPaths = ['Package.swift', 'Sources', 'Tests', 'brand', 'platforms'];
  const presentLegacyPaths = forbiddenLegacyPaths.filter(p => existsSync(join(root, p)));
  assert.deepEqual(
    presentLegacyPaths,
    [],
    `Legacy paths must be removed after Go + MyGo migration: ${presentLegacyPaths.join(', ')}`
  );

  const legacySourceFiles = walk(root)
    .filter(f => /\.(swift|m|mm|h|c)$/i.test(f))
    .map(f => relative(root, f).replaceAll('\\', '/'));
  assert.deepEqual(
    legacySourceFiles,
    [],
    `Forbidden Swift/Obj-C/C leftovers found: ${legacySourceFiles.join(', ')}`
  );
  report.checks.push('zero legacy Swift/Obj-C/C/Package.swift/Sources/Tests/brand/platforms leftovers');

  // 2. Hardware Safety Guardrail across Go backend and tests:
  //    - Private CGVirtualDisplay API references must ONLY appear inside internal/macos/
  //    - Test files (*_test.go, frontend/tests/*.ts) must never call unguarded hardware connect/display creation
  const goFiles = [
    ...walk(join(root, 'internal')),
    ...walk(join(root, 'cmd')),
  ].filter(f => f.endsWith('.go'));
  const rootGoFiles = readdirSync(root)
    .filter(name => name.endsWith('.go'))
    .map(name => join(root, name));

  const cgVirtualCallers = [];
  for (const file of [...goFiles, ...rootGoFiles]) {
    const rel = relative(root, file).replaceAll('\\', '/');
    const isTest = file.endsWith('_test.go');
    const stripped = readFileSync(file, 'utf8')
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/\/\/.*$/gm, '');
    if (/CGVirtualDisplayDescriptor|CGVirtualDisplaySettings|CGVirtualDisplayMode|objc_getClass\(\s*"CGVirtualDisplay/.test(stripped)) {
      if (!rel.startsWith('internal/macos/') || isTest) {
        cgVirtualCallers.push(rel);
      }
    }
    if (isTest && rel !== 'internal/safety/safety_test.go' && /\bAGENTSCREEN_ALLOW_REAL_DISPLAY\s*=\s*"?1|Setenv\s*\(\s*"AGENTSCREEN_ALLOW_REAL_DISPLAY"\s*,\s*"1"/.test(stripped)) {
      assert.fail(`Test file ${rel} must never force AGENTSCREEN_ALLOW_REAL_DISPLAY=1`);
    }
  }
  assert.deepEqual(
    cgVirtualCallers,
    [],
    `CGVirtualDisplay private API leaked outside internal/macos/ production files: ${cgVirtualCallers.join(', ')}`
  );

  // Verify internal/safety enforces mock/test hardware blocking
  const safetyFiles = walk(join(root, 'internal/safety')).filter(f => f.endsWith('.go') && !f.endsWith('_test.go'));
  assert.ok(safetyFiles.length >= 1, 'internal/safety must exist');
  const safetyCode = safetyFiles.map(f => readFileSync(f, 'utf8')).join('\n');
  assert.match(safetyCode, /AGENTSCREEN_ALLOW_REAL_DISPLAY/, 'internal/safety must check AGENTSCREEN_ALLOW_REAL_DISPLAY');
  assert.match(safetyCode, /AGENTSCREEN_BACKEND/, 'internal/safety must check AGENTSCREEN_BACKEND');
  report.checks.push('CGVirtualDisplay isolation & internal/safety hardware interlock verified');

  // 3. Hardware verification scripts stay segregated from safe scripts
  for (const hwScript of ['scripts/verify-macos.mjs', 'scripts/verify-playwright.mjs']) {
    const text = readFileSync(join(root, hwScript), 'utf8');
    assert.match(text, /withService/, `${hwScript} must keep isolated withService() guardrail`);
  }
  for (const safeScript of ['scripts/verify-local.mjs', 'scripts/verify-cli.mjs', 'scripts/run-all-tests.sh', 'scripts/e2e-regression.mjs']) {
    const full = join(root, safeScript);
    if (!existsSync(full)) continue;
    const activeLines = readFileSync(full, 'utf8')
      .split('\n')
      .filter(line => !/^\s*(#|\/\/|\*)/.test(line))
      .join('\n');
    assert.doesNotMatch(activeLines, /verify-macos\.mjs|verify-playwright\.mjs|__verify_ui/, `${safeScript} must never invoke hardware display scripts`);
  }
  report.checks.push('hardware scripts intact and strictly segregated from safe scripts');

  // 4. Branding hygiene check across Go, Vue, and mygo.json
  const brandingPaths = [
    ...goFiles,
    ...rootGoFiles,
    ...walk(join(root, 'frontend/src')),
    join(root, 'mygo.json'),
  ].filter(existsSync);
  const legacyBrandHits = [];
  for (const file of brandingPaths) {
    const text = readFileSync(file, 'utf8');
    if (/\bsideframe\b/i.test(text)) {
      legacyBrandHits.push(relative(root, file).replaceAll('\\', '/'));
    }
  }
  assert.deepEqual(legacyBrandHits, [], `Stray legacy brand name found in: ${legacyBrandHits.join(', ')}`);
  report.checks.push('100% AgentScreen branding verified across Go, frontend, and mygo.json');

  // 5. Frontend i18n parity (EN_MESSAGES <-> ZH_HANS_MESSAGES)
  const i18nPath = join(root, 'frontend/src/lib/i18n.ts');
  assert.ok(existsSync(i18nPath), 'frontend/src/lib/i18n.ts must exist');
  const i18nSource = readFileSync(i18nPath, 'utf8');
  const enEntries = parseTsStringCatalog(i18nSource, 'EN_MESSAGES');
  const zhEntries = parseTsStringCatalog(i18nSource, 'ZH_HANS_MESSAGES');
  assert.ok(enEntries.size >= 100, `Expected >= 100 keys in EN_MESSAGES, found ${enEntries.size}`);
  const missingInZh = [...enEntries.keys()].filter(k => !zhEntries.has(k));
  const missingInEn = [...zhEntries.keys()].filter(k => !enEntries.has(k));
  assert.deepEqual(missingInZh, [], `Keys missing in ZH_HANS_MESSAGES: ${missingInZh.join(', ')}`);
  assert.deepEqual(missingInEn, [], `Keys missing in EN_MESSAGES: ${missingInEn.join(', ')}`);
  for (const [key, enVal] of enEntries.entries()) {
    const zhVal = zhEntries.get(key);
    assert.ok(enVal.trim().length > 0, `Empty EN_MESSAGES value for "${key}"`);
    assert.ok(zhVal.trim().length > 0, `Empty ZH_HANS_MESSAGES value for "${key}"`);
    assert.deepEqual(
      placeholders(zhVal),
      placeholders(enVal),
      `Placeholder mismatch for key "${key}": en="${enVal}" vs zh="${zhVal}"`
    );
  }
  report.localizationKeys = enEntries.size;
  report.checks.push(`frontend/src/lib/i18n.ts EN <-> zh-Hans 100% key & placeholder parity (${enEntries.size} keys)`);

  // 6. Version & mygo.json metadata parity
  const mygo = JSON.parse(readFileSync(join(root, 'mygo.json'), 'utf8'));
  const serverJson = JSON.parse(readFileSync(join(root, 'server.json'), 'utf8'));
  const rootPkg = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8'));
  const fePkg = JSON.parse(readFileSync(join(root, 'frontend/package.json'), 'utf8'));
  const buildinfoSrc = readFileSync(join(root, 'internal/buildinfo/buildinfo.go'), 'utf8');
  const buildinfoMatch = /Version\s*=\s*"([^"]+)"/.exec(buildinfoSrc);
  assert.ok(buildinfoMatch, 'Could not parse Version from internal/buildinfo/buildinfo.go');

  const versions = {
    'mygo.json': mygo.version,
    'server.json': serverJson.version,
    'package.json': rootPkg.version,
    'frontend/package.json': fePkg.version,
    'internal/buildinfo/buildinfo.go': buildinfoMatch[1],
  };
  const uniqueVersions = [...new Set(Object.values(versions))];
  assert.equal(
    uniqueVersions.length,
    1,
    `Version mismatch across manifests: ${JSON.stringify(versions)}`
  );
  assert.equal(mygo.identifier, 'dev.agentscreen.app', 'mygo.json must retain dev.agentscreen.app identifier');
  const plist = mygo.macos?.infoPlist || {};
  assert.ok(Array.isArray(plist.CFBundleLocalizations) && plist.CFBundleLocalizations.includes('en') && plist.CFBundleLocalizations.includes('zh-Hans'), 'mygo.json missing en/zh-Hans CFBundleLocalizations');
  assert.ok(typeof plist.NSScreenCaptureUsageDescription === 'string' && plist.NSScreenCaptureUsageDescription.length >= 10, 'mygo.json missing NSScreenCaptureUsageDescription');
  assert.ok(typeof plist.NSAccessibilityUsageDescription === 'string' && plist.NSAccessibilityUsageDescription.length >= 10, 'mygo.json missing NSAccessibilityUsageDescription');
  assert.ok(existsSync(join(root, 'assets/AgentScreen.icns')), 'assets/AgentScreen.icns must exist');
  assert.ok(existsSync(join(root, 'assets/entitlements.plist')), 'assets/entitlements.plist must exist');
  if (process.platform === 'darwin') {
    execFileSync('/usr/bin/plutil', ['-lint', join(root, 'assets/entitlements.plist')], { stdio: 'pipe' });
  }
  report.version = uniqueVersions[0];
  report.checks.push(`version parity (v${uniqueVersions[0]}) & mygo.json/assets metadata verified`);

  // 7. Embedded MCP SKILL.md byte-for-byte sync check
  const skillSrc = join(root, 'skills/agentscreen/SKILL.md');
  const skillEmbed = join(root, 'internal/mcp/SKILL.md');
  assert.ok(existsSync(skillSrc) && existsSync(skillEmbed), 'Both skills/agentscreen/SKILL.md and internal/mcp/SKILL.md must exist');
  assert.ok(
    readFileSync(skillSrc).equals(readFileSync(skillEmbed)),
    'skills/agentscreen/SKILL.md and internal/mcp/SKILL.md are out of sync'
  );
  report.checks.push('skills/agentscreen/SKILL.md == internal/mcp/SKILL.md byte parity');

  // 8. Test fixtures check
  for (const fixture of ['workspace.html', 'translation.html', 'windows-display.ps1']) {
    assert.ok(existsSync(join(root, 'testdata/fixtures', fixture)), `Missing migrated fixture testdata/fixtures/${fixture}`);
  }
  report.checks.push('testdata/fixtures/ intact');

  // 9. Script syntax validation across JS & shell scripts
  for (const script of readdirSync(join(root, 'scripts'))) {
    const full = join(root, 'scripts', script);
    if (!statSync(full).isFile()) continue;
    if (script.endsWith('.mjs')) {
      execFileSync(process.execPath, ['--check', full], { stdio: 'pipe' });
    } else if (script.endsWith('.sh') || script === 'agentscreen') {
      const firstLine = readFileSync(full, 'utf8').split('\n', 1)[0] || '';
      const shell = firstLine.includes('bash') ? '/bin/bash' : '/bin/sh';
      execFileSync(shell, ['-n', full], { stdio: 'pipe' });
    }
  }
  report.checks.push('all scripts/*.mjs and shell scripts passed syntax checks');

  // 10. Stateless binary sanity check (if compiled binary exists on macOS)
  if (process.platform === 'darwin' && existsSync(binary)) {
    const env = { ...process.env, AGENTSCREEN_BACKEND: 'mock', AGENTSCREEN_ALLOW_REAL_DISPLAY: '0' };
    const ver = commandResult(env, ['--version']);
    assert.equal(ver.status, 0, `--version exited ${ver.status}: ${ver.stderr}`);
    const verText = ver.stdout.trim();
    const verEsc = report.version.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    assert.match(verText, new RegExp(`^(?:AgentScreen\\s+)?${verEsc}(?:\\s|\\(|$)`), `Binary --version (${verText}) != manifest (${report.version})`);
    const help = commandResult(env, ['--help']);
    assert.equal(help.status, 0, `--help exited ${help.status}`);
    assert.match(help.stdout, /AgentScreen/i);
    report.binaryVersion = verText;
    report.checks.push(`binary stateless checks passed (${verText})`);
  }

  report.ok = true;
  console.log(`Safety verification passed (${report.checks.length} checks${report.warnings.length ? `, ${report.warnings.length} warnings` : ''}).`);
} catch (error) {
  report.failure = error.stack;
  console.error(error);
  process.exitCode = 1;
} finally {
  if (!cleanup) {
    jsonFile(join(directory, 'safety.json'), report);
  } else {
    rmSync(directory, { recursive: true, force: true });
  }
}

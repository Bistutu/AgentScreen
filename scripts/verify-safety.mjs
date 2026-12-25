import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, readdirSync, readFileSync, rmSync, statSync } from 'node:fs';
import { join, relative } from 'node:path';
import { binary, commandResult, jsonFile, parseStringsFile, root, safeEvidence } from './qa-support.mjs';

const { directory, cleanup } = safeEvidence();
const report = {
  ok: false,
  checks: [],
  warnings: [],
};

function walk(dir, results = []) {
  if (!existsSync(dir)) return results;
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) walk(full, results);
    else results.push(full);
  }
  return results;
}

function formatSpecifiers(str) {
  return [...str.matchAll(/%(?:\d+\$)?(?:\.\d+)?(?:lld|ld|d|u|f|@|s)/g)].map(m => m[0]).sort();
}

try {
  // 1. Hardware Safety Guardrail:
  //    - Private CGVirtualDisplay Obj-C APIs must ONLY appear inside VirtualDisplayBridge.m
  //    - ASVirtualDisplay/SFVirtualDisplay connect calls must ONLY appear inside MacDisplayBackend.swift
  const sourceFiles = walk(join(root, 'Sources')).filter(f => /\.(swift|m|mm|h|c)$/.test(f));
  const cgVirtualCallers = [];
  const bridgeConnectCallers = [];
  for (const file of sourceFiles) {
    const rel = relative(root, file).replaceAll('\\', '/');
    const stripped = readFileSync(file, 'utf8')
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/\/\/.*$/gm, '');
    if (/CGVirtualDisplayDescriptor|CGVirtualDisplaySettings|CGVirtualDisplayMode|NSClassFromString\s*\(\s*@"CGVirtualDisplay/.test(stripped)) {
      cgVirtualCallers.push(rel);
    }
    if (/\b(?:AS|SF)VirtualDisplay\.connect\s*\(/.test(stripped)) {
      bridgeConnectCallers.push(rel);
    }
  }
  assert.deepEqual(
    cgVirtualCallers,
    ['Sources/VirtualDisplayBridge/VirtualDisplayBridge.m'],
    `CGVirtualDisplay private API leaked outside VirtualDisplayBridge.m: ${cgVirtualCallers.join(', ')}`
  );
  assert.ok(
    bridgeConnectCallers.length >= 1 && bridgeConnectCallers.every(p => p.endsWith('/MacDisplayBackend.swift')),
    `VirtualDisplay.connect() leaked outside MacDisplayBackend.swift: ${bridgeConnectCallers.join(', ')}`
  );
  report.checks.push('CGVirtualDisplay & VirtualDisplay.connect strictly isolated to VirtualDisplayBridge.m & MacDisplayBackend.swift');

  // 2. Verify MacDisplayBackend contains explicit hardware safety interlock
  const macBackendPaths = [
    join(root, 'Sources/AgentScreen/Core/MacDisplayBackend.swift'),
    join(root, 'Sources/AgentScreen/MacDisplayBackend.swift'),
  ].filter(existsSync);
  assert.ok(macBackendPaths.length >= 1, 'MacDisplayBackend.swift must exist');
  const macBackendSource = readFileSync(macBackendPaths[0], 'utf8');
  assert.match(
    macBackendSource,
    /AGENTSCREEN_ALLOW_REAL_DISPLAY|AGENTSCREEN_BACKEND|HardwareSafety/i,
    'MacDisplayBackend must enforce HardwareSafety interlock before calling VirtualDisplay.connect'
  );
  report.checks.push('MacDisplayBackend hardware safety interlock verified');

  // 3. Verify hardware test scripts keep isolation & are never invoked by safe local scripts
  for (const hwScript of ['scripts/verify-macos.mjs', 'scripts/verify-playwright.mjs']) {
    const text = readFileSync(join(root, hwScript), 'utf8');
    assert.match(text, /withService/, `${hwScript} must keep isolated withService() guardrail`);
  }
  for (const safeScript of ['scripts/verify-local.mjs', 'scripts/verify-cli.mjs', 'scripts/run-all-tests.sh']) {
    const full = join(root, safeScript);
    if (!existsSync(full)) continue;
    const activeLines = readFileSync(full, 'utf8')
      .split('\n')
      .filter(line => !/^\s*(#|\/\/)/.test(line))
      .join('\n');
    assert.doesNotMatch(activeLines, /verify-macos\.mjs|verify-playwright\.mjs|__verify_ui/, `${safeScript} must never invoke hardware display scripts`);
  }
  report.checks.push('hardware scripts intact and strictly segregated from safe local scripts');

  // 4. Branding hygiene check: zero stray Sideframe identifiers in AgentScreen production sources/resources/plist
  const brandingPaths = [
    ...walk(join(root, 'Sources')),
    join(root, 'brand/Info.plist'),
    join(root, 'Package.swift'),
  ].filter(existsSync);
  const legacyBrandHits = [];
  for (const file of brandingPaths) {
    const text = readFileSync(file, 'utf8');
    if (/\bsideframe\b/i.test(text)) {
      legacyBrandHits.push(relative(root, file).replaceAll('\\', '/'));
    }
  }
  assert.deepEqual(legacyBrandHits, [], `Stray legacy brand name found in: ${legacyBrandHits.join(', ')}`);
  report.checks.push('100% AgentScreen branding verified across Sources, Package.swift, and Info.plist');

  // 5. Localization parity (en.lproj <-> zh-Hans.lproj)
  const enPath = join(root, 'Sources/AgentScreen/Resources/en.lproj/Localizable.strings');
  const zhPath = join(root, 'Sources/AgentScreen/Resources/zh-Hans.lproj/Localizable.strings');
  assert.ok(existsSync(enPath) && existsSync(zhPath), 'Both en.lproj and zh-Hans.lproj Localizable.strings must exist');
  const enEntries = parseStringsFile(enPath);
  const zhEntries = parseStringsFile(zhPath);
  assert.ok(enEntries.size >= 100, `Expected >= 100 keys in en.lproj/Localizable.strings, found ${enEntries.size}`);
  const missingInZh = [...enEntries.keys()].filter(k => !zhEntries.has(k));
  const missingInEn = [...zhEntries.keys()].filter(k => !enEntries.has(k));
  assert.deepEqual(missingInZh, [], `Keys missing in zh-Hans.lproj: ${missingInZh.join(', ')}`);
  assert.deepEqual(missingInEn, [], `Keys missing in en.lproj: ${missingInEn.join(', ')}`);
  for (const [key, enVal] of enEntries.entries()) {
    const zhVal = zhEntries.get(key);
    assert.ok(enVal.trim().length > 0, `Empty en.lproj value for "${key}"`);
    assert.ok(zhVal.trim().length > 0, `Empty zh-Hans.lproj value for "${key}"`);
    assert.deepEqual(
      formatSpecifiers(zhVal),
      formatSpecifiers(enVal),
      `Format specifier mismatch for key "${key}": en="${enVal}" vs zh="${zhVal}"`
    );
  }
  report.localizationKeys = enEntries.size;
  report.checks.push(`en.lproj <-> zh-Hans.lproj 100% key & format-specifier parity (${enEntries.size} keys)`);

  // 6. Info.plist XML & required metadata validation
  const plistPath = join(root, 'brand/Info.plist');
  assert.ok(existsSync(plistPath), 'brand/Info.plist must exist');
  const plist = readFileSync(plistPath, 'utf8');
  for (const requiredKey of [
    'CFBundleIdentifier',
    'CFBundleExecutable',
    'CFBundleShortVersionString',
    'CFBundleLocalizations',
    'LSMinimumSystemVersion',
    'NSHighResolutionCapable',
  ]) {
    assert.match(plist, new RegExp(`<key>${requiredKey}</key>`), `Info.plist missing ${requiredKey}`);
  }
  assert.match(plist, /<string>dev\.agentscreen\.app<\/string>/, 'Info.plist must retain dev.agentscreen.app bundle ID');
  assert.match(plist, /<string>en<\/string>/, 'Info.plist missing en localization');
  assert.match(plist, /<string>zh-Hans<\/string>/, 'Info.plist missing zh-Hans localization');
  assert.match(plist, /<key>NSScreenCaptureUsageDescription<\/key>/, 'brand/Info.plist must include NSScreenCaptureUsageDescription');
  report.checks.push('brand/Info.plist schema, bundle ID & NSScreenCaptureUsageDescription validated');
  if (process.platform === 'darwin') {
    execFileSync('/usr/bin/plutil', ['-lint', plistPath], { stdio: 'pipe' });
  }

  // 7. Embedded MCP SKILL.md byte-for-byte sync check
  const skillSrc = join(root, 'skills/agentscreen/SKILL.md');
  const skillEmbed = join(root, 'platforms/internal/mcp/SKILL.md');
  if (existsSync(skillSrc) && existsSync(skillEmbed)) {
    assert.ok(
      readFileSync(skillSrc).equals(readFileSync(skillEmbed)),
      'skills/agentscreen/SKILL.md and platforms/internal/mcp/SKILL.md are out of sync'
    );
    report.checks.push('skills/agentscreen/SKILL.md == platforms/internal/mcp/SKILL.md');
  }

  // 8. Script syntax validation across JS & shell scripts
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

  // 9. Stateless binary sanity check (if compiled binary exists on macOS)
  if (process.platform === 'darwin' && existsSync(binary)) {
    const env = { ...process.env, AGENTSCREEN_BACKEND: 'mock', AGENTSCREEN_ALLOW_REAL_DISPLAY: '0' };
    const ver = commandResult(env, ['--version']);
    assert.equal(ver.status, 0, `--version exited ${ver.status}: ${ver.stderr}`);
    assert.match(ver.stdout.trim(), /^\d+\.\d+\.\d+/, `Unexpected --version output: ${ver.stdout}`);
    const help = commandResult(env, ['--help']);
    assert.equal(help.status, 0, `--help exited ${help.status}`);
    assert.match(help.stdout, /AgentScreen/i);
    report.binaryVersion = ver.stdout.trim();
    report.checks.push(`binary stateless checks passed (v${ver.stdout.trim()})`);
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

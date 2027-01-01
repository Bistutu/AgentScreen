import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { chmodSync, existsSync, mkdtempSync, readFileSync, realpathSync, rmSync } from 'node:fs';
import { basename, join, resolve } from 'node:path';
import {
  binary,
  commandResult,
  evidence,
  eventually,
  isSandboxSocketEperm,
  jsonFile,
  loadFocusHelper,
  requireSuccess,
  withService,
} from './qa-support.mjs';

const staticMode = process.argv.includes('--static');
const positional = process.argv.slice(2).filter(arg => !arg.startsWith('--'));
if (!positional[1]) {
  console.error('Usage: node scripts/verify-bundle.mjs <evidence-dir> <path-to-AgentScreen.app> [--static]');
  process.exit(2);
}
const directory = evidence();
const app = resolve(positional[1]);
const report = { ok: false, mode: staticMode ? 'static' : 'live', checks: [] };

assert.equal(basename(app), 'AgentScreen.app');
assert.ok(existsSync(join(app, 'Contents', 'Info.plist')), 'Missing Contents/Info.plist');

const appBinary = join(app, 'Contents', 'MacOS', 'AgentScreen');

function readPlistKey(plistPath, key) {
  return execFileSync('/usr/libexec/PlistBuddy', ['-c', `Print :${key}`, plistPath], { encoding: 'utf8' }).trim();
}

try {
  if (staticMode) {
    // Hardware-safe static + mock bundle verification (ZERO CGVirtualDisplay, ZERO GUI launch)
    const plistPath = join(app, 'Contents', 'Info.plist');
    execFileSync('/usr/bin/plutil', ['-lint', plistPath], { stdio: 'pipe' });
    assert.ok(existsSync(appBinary), `Missing executable at ${appBinary}`);
    assert.ok(existsSync(join(app, 'Contents', 'Resources', 'AgentScreen.icns')), 'Missing AgentScreen.icns');
    assert.ok(!existsSync(join(app, 'Contents', 'Resources', 'AppIcon.icns')), 'Duplicate AppIcon.icns found alongside AgentScreen.icns');

    const bundleID = readPlistKey(plistPath, 'CFBundleIdentifier');
    const plistVersion = readPlistKey(plistPath, 'CFBundleShortVersionString');
    const minOS = readPlistKey(plistPath, 'LSMinimumSystemVersion');
    const captureUsage = readPlistKey(plistPath, 'NSScreenCaptureUsageDescription');
    const accessibilityUsage = readPlistKey(plistPath, 'NSAccessibilityUsageDescription');
    const localizations = readPlistKey(plistPath, 'CFBundleLocalizations');
    assert.equal(bundleID, 'dev.agentscreen.app');
    assert.match(plistVersion, /^\d+\.\d+\.\d+/);
    assert.ok(parseFloat(minOS) >= 14.0, `Unexpected LSMinimumSystemVersion: ${minOS}`);
    assert.ok(captureUsage.length >= 10, `Missing or too-short NSScreenCaptureUsageDescription: "${captureUsage}"`);
    assert.ok(accessibilityUsage.length >= 10, `Missing or too-short NSAccessibilityUsageDescription: "${accessibilityUsage}"`);
    assert.match(localizations, /\ben\b/, 'CFBundleLocalizations missing en');
    assert.match(localizations, /zh-Hans/, 'CFBundleLocalizations missing zh-Hans');
    report.version = plistVersion;
    report.checks.push(`Info.plist validated (id=${bundleID}, version=${plistVersion}, minOS=${minOS}, localizations=en/zh-Hans)`);

    // Architecture & fat-binary-safe system-only dylib linkage check
    const archs = execFileSync('/usr/bin/lipo', ['-archs', appBinary], { encoding: 'utf8' }).trim();
    assert.ok(archs.length > 0, 'lipo returned no architectures');
    report.archs = archs.split(/\s+/);
    const dylibs = [...new Set(
      execFileSync('/usr/bin/otool', ['-arch', 'all', '-L', appBinary], { encoding: 'utf8' })
        .split('\n')
        .filter(line => line.startsWith('\t'))
        .map(line => line.trim().split(/\s+/)[0])
    )];
    const disallowed = dylibs.filter(lib => !/^(\/System\/Library\/|\/usr\/lib\/|@rpath\/|@executable_path\/)/.test(lib));
    assert.deepEqual(disallowed, [], `Binary links non-system dylibs: ${disallowed.join(', ')}`);
    report.checks.push(`binary architectures (${archs}) and clean system framework linkage`);

    // Code signature integrity (avoid deprecated --deep where possible; verify bundle strictly)
    execFileSync('/usr/bin/codesign', ['--verify', '--strict', '--verbose=2', app], { stdio: 'pipe' });
    report.checks.push('codesign --verify --strict passed');

    // Safe stateless binary execution
    const mockEnv = { ...process.env, AGENTSCREEN_BACKEND: 'mock', AGENTSCREEN_ALLOW_REAL_DISPLAY: '0' };
    const ver = commandResult(mockEnv, ['--version'], { bin: appBinary });
    assert.equal(ver.status, 0, `--version failed: ${ver.stderr}`);
    const verText = ver.stdout.trim();
    const verEsc = plistVersion.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    assert.match(verText, new RegExp(`^(?:AgentScreen\\s+)?${verEsc}(?:\\s|\\(|$)`), `Binary --version (${verText}) != Info.plist (${plistVersion})`);
    const help = commandResult(mockEnv, ['--help'], { bin: appBinary });
    assert.equal(help.status, 0);
    const mcpStatus = commandResult(mockEnv, ['mcp', 'status'], { bin: appBinary });
    assert.equal(mcpStatus.status, 0, `mcp status failed: ${mcpStatus.stderr || mcpStatus.stdout}`);
    report.checks.push(`packaged binary --version (${verText}) matches Info.plist and mcp status exits 0`);

    // Isolated mock doctor probe (strict in CI; skips gracefully on Seatbelt EPERM; always stops & cleans up)
    const probeDir = mkdtempSync('/tmp/as-bundle-probe-');
    chmodSync(probeDir, 0o700);
    const probeEnv = { ...mockEnv, AGENTSCREEN_RUNTIME_DIR: probeDir };
    let daemonMayBeRunning = false;
    try {
      const probe = commandResult(probeEnv, ['doctor', '--backend', 'mock', '--json'], { bin: appBinary });
      if (probe.status === 0 && probe.json?.ok) {
        daemonMayBeRunning = true;
        assert.equal(probe.json.doctor?.backend, 'mock', 'Bundled doctor probe must use mock backend');
        report.checks.push('packaged binary mock doctor check passed (isolated runtime dir)');
      } else if (isSandboxSocketEperm(probe) && !process.env.CI) {
        report.checks.push('packaged binary UDS probe skipped in Seatbelt sandbox');
      } else {
        daemonMayBeRunning = true;
        assert.fail(`packaged binary mock doctor failed (exit ${probe.status}): ${probe.stderr || probe.stdout}`);
      }
    } finally {
      if (daemonMayBeRunning) {
        commandResult(probeEnv, ['stop', '--force', '--json'], { bin: appBinary });
      }
      rmSync(probeDir, { recursive: true, force: true });
    }

    report.ok = true;
    console.log(`Static bundle verification passed (${report.checks.length} checks) for AgentScreen ${plistVersion}.`);
  } else {
    // Existing live LaunchServices verification (requires explicit real-hardware approval)
    const expectedBinary = realpathSync(appBinary);
    assert.equal(realpathSync(binary), expectedBinary);

    const exactAppPIDs = () =>
      execFileSync('/bin/ps', ['-axww', '-o', 'pid=', '-o', 'command='], { encoding: 'utf8' })
        .split('\n')
        .map(line => /^\s*(\d+)\s+(.*)$/.exec(line))
        .filter(match => match?.[2] === binary || match?.[2] === expectedBinary)
        .map(match => Number(match[1]));

    assert.deepEqual(exactAppPIDs(), [], 'Use a fresh extracted app for this launch regression');
    await withService(directory, async (call, { env }) => {
      const display = requireSuccess(call('create', '--size', '1920x1080', '--name', 'AgentScreen packaged launch', '--ttl', '90')).session;
      const monitor = loadFocusHelper().startFocusEventMonitor();
      let ownedPID;
      try {
        await monitor.ready;
        execFileSync('/usr/bin/open', ['-g', '-n', '-a', app, '--env', `AGENTSCREEN_RUNTIME_DIR=${env.AGENTSCREEN_RUNTIME_DIR}`]);
        await eventually(() => {
          const pids = exactAppPIDs();
          ownedPID = pids.length === 1 ? pids[0] : undefined;
          return !!ownedPID;
        }, 'packaged AgentScreen UI process', 8000);
        await eventually(() => {
          const moved = call('move', display.id, '--pid', String(ownedPID), '--title', 'AgentScreen');
          return moved.ok;
        }, 'visible AgentScreen dashboard on the owned display', 10000);
        const screenshot = join(directory, 'packaged-app-display.png');
        requireSuccess(call('screenshot', display.id, '--output', screenshot));
        assert.equal(readFileSync(screenshot).readUInt32BE(16), 1920);
        report.screenshot = screenshot;
        report.version = execFileSync(binary, ['--version'], { encoding: 'utf8' }).trim();
      } finally {
        if (ownedPID && exactAppPIDs().includes(ownedPID)) {
          process.kill(ownedPID, 'SIGTERM');
          await eventually(() => !exactAppPIDs().includes(ownedPID), 'exit packaged UI', 5000);
        }
        try {
          await monitor.stop();
          report.appActivationCount = monitor.events.filter(event => event.pid === ownedPID).length;
          assert.equal(report.appActivationCount, 0);
        } finally {
          requireSuccess(call('close', display.id));
        }
      }
    });
    report.ok = true;
    console.log('Packaged AgentScreen.app launched through LaunchServices and remained in the background.');
  }
} catch (error) {
  report.failure = error.stack;
  console.error(error);
  process.exitCode = 1;
} finally {
  jsonFile(join(directory, staticMode ? 'bundle-static.json' : 'bundle.json'), report);
}

import assert from 'node:assert/strict';
import { existsSync, readFileSync, rmSync } from 'node:fs';
import { join } from 'node:path';
import {
  binary,
  commandResult,
  inspectPNG,
  isSandboxSocketEperm,
  jsonFile,
  requireSuccess,
  safeEvidence,
  withMockService,
} from './qa-support.mjs';

const { directory, cleanup } = safeEvidence();
const report = { ok: false, cases: [], skippedDaemonChecks: false };

try {
  assert.ok(existsSync(binary), `Build AgentScreen first or set AGENTSCREEN_BIN: ${binary}`);
  const statelessEnv = {
    ...process.env,
    AGENTSCREEN_BACKEND: 'mock',
    AGENTSCREEN_ALLOW_REAL_DISPLAY: '0',
  };

  // 1. Stateless flags & help/version
  const ver = commandResult(statelessEnv, ['--version']);
  assert.equal(ver.status, 0);
  assert.match(ver.stdout.trim(), /^(?:AgentScreen\s+)?\d+\.\d+\.\d+/);
  const help = commandResult(statelessEnv, ['--help']);
  assert.equal(help.status, 0);
  assert.match(help.stdout, /agentscreen create/i);
  const helpCmd = commandResult(statelessEnv, ['help']);
  assert.equal(helpCmd.status, 0);
  report.version = ver.stdout.trim();
  report.cases.push('stateless --version, --help, and help exit 0');

  // 2. Stateless invalid input matrix (must return exit code 2 + invalid_input JSON)
  const invalidCases = [
    ['unknown-cmd'],
    ['create', '--size', '1920:1080'],
    ['create', '--size', '639x1080'],
    ['create', '--size', '3841x640'],
    ['create', '--size', '3840x3840'],
    ['create', '--ttl', '0'],
    ['create', '--ttl', '86401'],
    ['create', '--persist', '--ttl', '30'],
    ['create', '--size', '1080p', '--size', '720p'],
    ['create', '--backend', 'invalid'],
    ['close', 'not-a-uuid'],
    ['renew', 'not-a-uuid', '--ttl', '60'],
    ['renew', '00000000-0000-0000-0000-000000000001'],
    ['screenshot', '00000000-0000-0000-0000-000000000001'],
    ['move', '00000000-0000-0000-0000-000000000001'],
    ['move', '00000000-0000-0000-0000-000000000001', '--pid', '100', '--title', 'A', '--window', '0'],
  ];
  for (const args of invalidCases) {
    const res = commandResult(statelessEnv, [...args, '--json']);
    assert.equal(res.status, 2, `Expected exit 2 for [${args.join(' ')}], got ${res.status}: ${res.stdout} ${res.stderr}`);
    assert.equal(res.json?.ok, false, `Expected ok:false for [${args.join(' ')}]`);
    assert.equal(res.json?.error?.code, 'invalid_input', `Expected invalid_input for [${args.join(' ')}]`);
    assert.ok(typeof res.json?.error?.message === 'string' && res.json.error.message.length > 0);
  }
  report.cases.push(`invalid CLI argument matrix (${invalidCases.length} cases, exit 2 + invalid_input)`);

  // 3. Stateful CLI + JSON schema compatibility against mock daemon
  await withMockService(directory, async ({ callRaw, pid }) => {
    const probe = callRaw('doctor', '--json');
    if (isSandboxSocketEperm(probe)) {
      if (process.env.CI === 'true') {
        throw new Error(`Unexpected UDS EPERM in CI: ${probe.stdout}`);
      }
      report.skippedDaemonChecks = true;
      report.sandboxNote = 'AF_UNIX connect blocked by sandbox; full IPC/CLI coverage verified via Go socketpair suite.';
      return;
    }

    // doctor (JSON + text)
    assert.equal(probe.status, 0);
    const doctor = requireSuccess(probe.json).doctor;
    assert.equal(doctor.pid, pid);
    assert.equal(doctor.virtualDisplayAvailable, true);
    assert.equal(typeof doctor.screenRecordingGranted, 'boolean');
    assert.equal(typeof doctor.accessibilityGranted, 'boolean');
    const doctorText = callRaw('doctor');
    assert.equal(doctorText.status, 0);
    assert.match(doctorText.stdout, /Service PID/i);
    report.cases.push('doctor JSON schema & text output');

    // Presets & Unicode × & --hidpi & --persist
    const presetExpectations = [
      ['720p', 1280, 720],
      ['1080p', 1920, 1080],
      ['1440p', 2560, 1440],
      ['4k', 3840, 2160],
      ['portrait', 1080, 1920],
      ['1600×900', 1600, 900],
    ];
    const created = [];
    for (const [spec, w, h] of presetExpectations) {
      const extra = spec === '1080p' ? ['--hidpi', '--persist'] : ['--ttl', '120'];
      const res = callRaw('create', '--name', `CLI ${spec}`, '--size', spec, ...extra, '--json');
      assert.equal(res.status, 0, `create ${spec} failed: ${res.stdout} ${res.stderr}`);
      const session = requireSuccess(res.json).session;
      assert.equal(session.size.width, w);
      assert.equal(session.size.height, h);
      assert.ok(session.displayID >= 0x5f000000, `Expected mock displayID >= 0x5F000000, got ${session.displayID}`);
      assert.ok(session.bounds && session.visibleBounds);
      if (spec === '1080p') assert.equal(session.expiresAt ?? null, null);
      created.push(session);
    }
    report.cases.push('presets (720p/1080p/1440p/4k/portrait/Unicode ×), --hidpi, --persist');

    // Capacity (7th display must fail with exit 1 + capacity)
    const capRes = callRaw('create', '--size', '720p', '--json');
    assert.equal(capRes.status, 1);
    assert.equal(capRes.json?.error?.code, 'capacity');

    // Close one, test duplicate name (name_in_use)
    const closeFirst = callRaw('close', created[0].id, '--json');
    assert.equal(closeFirst.status, 0);
    const dupRes = callRaw('create', '--name', created[1].name.toLowerCase(), '--size', '720p', '--json');
    assert.equal(dupRes.status, 1);
    assert.equal(dupRes.json?.error?.code, 'name_in_use');
    report.cases.push('capacity and case-insensitive name_in_use rejection (exit 1)');

    // list (JSON & text)
    const listJson = callRaw('list', '--json');
    assert.equal(listJson.status, 0);
    assert.equal(requireSuccess(listJson.json).sessions.length, 5);
    const listText = callRaw('list');
    assert.equal(listText.status, 0);
    assert.match(listText.stdout, /CLI 1080p/);
    report.cases.push('list JSON & text output');

    // renew --ttl and renew --persist
    const renewTTL = callRaw('renew', created[2].id, '--ttl', '600', '--json');
    assert.equal(renewTTL.status, 0);
    assert.ok(Date.parse(requireSuccess(renewTTL.json).session.expiresAt) > Date.parse(created[2].expiresAt));
    const renewPersist = callRaw('renew', created[2].id, '--persist', '--json');
    assert.equal(renewPersist.status, 0);
    assert.equal(requireSuccess(renewPersist.json).session.expiresAt ?? null, null);
    report.cases.push('renew --ttl and renew --persist');

    // screenshot PNG + sha256/width/height metadata
    const pngPath = join(directory, 'cli-screenshot.png');
    const shot = callRaw('screenshot', created[1].id, '--output', pngPath, '--json');
    assert.equal(shot.status, 0, `screenshot failed: ${shot.stdout} ${shot.stderr}`);
    const shotReply = requireSuccess(shot.json);
    assert.equal(shotReply.path, pngPath);
    const meta = inspectPNG(readFileSync(pngPath));
    assert.equal(meta.width, created[1].size.width);
    assert.equal(meta.height, created[1].size.height);
    if (shotReply.sha256) {
      assert.match(shotReply.sha256, /^[0-9a-f]{64}$/);
      assert.equal(shotReply.width, created[1].size.width);
      assert.equal(shotReply.height, created[1].size.height);
    }
    report.cases.push('screenshot PNG creation, sha256 metadata & IHDR verification');

    // stop must fail with busy while displays are open
    const busyStop = callRaw('stop', '--json');
    assert.equal(busyStop.status, 1);
    assert.equal(busyStop.json?.error?.code, 'busy');

    // close --all & clean stop
    const closeAll = callRaw('close', '--all', '--json');
    assert.equal(closeAll.status, 0);
    assert.deepEqual(requireSuccess(callRaw('list', '--json').json).sessions, []);
    const notFound = callRaw('close', created[1].id, '--json');
    assert.equal(notFound.status, 1);
    assert.equal(notFound.json?.error?.code, 'not_found');

    const cleanStop = callRaw('stop', '--json');
    assert.equal(cleanStop.status, 0);
    assert.equal(cleanStop.json?.ok, true);
    report.cases.push('stop busy guard, close --all, not_found, and clean stop');
  });

  report.ok = true;
  console.log(
    `CLI verification passed (${report.cases.length} cases${report.skippedDaemonChecks ? '; UDS skipped in sandbox' : ''}).`
  );
} catch (error) {
  report.failure = error.stack;
  console.error(error);
  process.exitCode = 1;
} finally {
  if (!cleanup) {
    jsonFile(join(directory, 'cli.json'), report);
  } else {
    rmSync(directory, { recursive: true, force: true });
  }
}

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import {
  binary,
  commandResult,
  eventually,
  inspectPNG,
  isSandboxSocketEperm,
  jsonFile,
  requireSuccess,
  safeEvidence,
  withMockService,
} from './qa-support.mjs';

const { directory, cleanup } = safeEvidence();
const report = { ok: false, cases: [], captures: [], skippedInSandbox: false };

function intersects(a, b) {
  return a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;
}

function sha256(buf) {
  return createHash('sha256').update(buf).digest('hex');
}

try {
  assert.ok(existsSync(binary), `Build AgentScreen first or set AGENTSCREEN_BIN: ${binary}`);

  // Primary simulated E2E lifecycle against mock daemon (zero real CGVirtualDisplay)
  await withMockService(directory, async ({ callRaw, env, pid, runtime, exited }) => {
    const doctorRes = callRaw('doctor', '--json');
    if (isSandboxSocketEperm(doctorRes)) {
      if (process.env.CI === 'true') {
        throw new Error(`Unexpected UDS EPERM in CI: ${doctorRes.stdout}`);
      }
      report.skippedInSandbox = true;
      report.sandboxNote = 'AF_UNIX connect blocked by Seatbelt sandbox; full mock E2E runs in Swift Testing via socketpair.';
      return;
    }

    const doctor = requireSuccess(doctorRes.json).doctor;
    assert.equal(doctor.pid, pid);
    assert.equal(doctor.virtualDisplayAvailable, true);
    assert.equal(doctor.backend, 'mock');
    assert.deepEqual(requireSuccess(callRaw('list', '--json').json).sessions, []);
    report.cases.push('mock daemon healthy with backend=mock and zero real hardware');

    // 1. Multi-display creation (presets + custom) & non-overlapping auto-layout
    const specs = [
      { name: 'Stage 1080p', size: '1080p', w: 1920, h: 1080 },
      { name: 'Portrait QA', size: 'portrait', w: 1080, h: 1920 },
      { name: 'Custom Studio', size: '1600x900', w: 1600, h: 900 },
    ];
    const screens = specs.map(spec => {
      const res = callRaw('create', '--name', spec.name, '--size', spec.size, '--ttl', '90', '--json');
      assert.equal(res.status, 0, `create ${spec.name} failed: ${res.stdout}`);
      const session = requireSuccess(res.json).session;
      assert.equal(session.size.width, spec.w);
      assert.equal(session.size.height, spec.h);
      assert.ok(session.displayID >= 0x5f000000);
      assert.equal(session.bounds.width, spec.w);
      assert.equal(session.bounds.height, spec.h);
      return session;
    });
    const arranged = requireSuccess(callRaw('list', '--json').json).sessions;
    assert.equal(arranged.length, 3);
    assert.equal(new Set(arranged.map(s => s.displayID)).size, 3);
    for (const s of arranged) {
      assert.ok(arranged.every(other => other.id === s.id || !intersects(other.bounds, s.bounds)));
    }
    report.cases.push('multi-display presets & custom creation with non-overlapping bounds');

    // 2. Screenshot PNG output, IHDR dimensions, sha256 match & pixel diff after mock window move
    const target = screens[0];
    const beforePath = join(directory, 'mock-before-move.png');
    const beforeShot = callRaw('screenshot', target.id, '--output', beforePath, '--json');
    assert.equal(beforeShot.status, 0);
    const beforeReply = requireSuccess(beforeShot.json);
    const beforeBytes = readFileSync(beforePath);
    const beforeMeta = inspectPNG(beforeBytes);
    assert.equal(beforeMeta.width, target.size.width);
    assert.equal(beforeMeta.height, target.size.height);
    if (beforeReply.sha256) {
      assert.equal(beforeReply.sha256, sha256(beforeBytes));
    }
    report.captures.push({ label: 'before-move', ...beforeMeta });

    // Move pre-seeded simulated mock window (pid 1001, title "Browser QA") onto target display
    const moveRes = callRaw('move', target.id, '--pid', '1001', '--title', 'Browser QA', '--fit', '--json');
    assert.equal(moveRes.status, 0, `mock move failed: ${moveRes.stdout}`);
    requireSuccess(moveRes.json);

    const afterPath = join(directory, 'mock-after-move.png');
    const afterShot = callRaw('screenshot', target.id, '--output', afterPath, '--json');
    assert.equal(afterShot.status, 0);
    const afterBytes = readFileSync(afterPath);
    const afterMeta = inspectPNG(afterBytes);
    assert.equal(afterMeta.width, target.size.width);
    assert.equal(afterMeta.height, target.size.height);
    assert.notEqual(sha256(beforeBytes), sha256(afterBytes), 'Moved window must visibly update the synthetic display frame');
    report.captures.push({ label: 'after-move', ...afterMeta });
    report.cases.push('PNG capture IHDR/SHA-256 validation and mock window move frame update');

    // 3. Close all existing & verify screenshot rejection after close
    for (const s of screens) {
      requireSuccess(callRaw('close', s.id, '--json').json);
    }
    const postClose = callRaw('screenshot', target.id, '--output', join(directory, 'closed.png'), '--json');
    assert.equal(postClose.status, 1);
    assert.equal(postClose.json?.error?.code, 'not_found');
    report.cases.push('display close teardown and post-close screenshot rejection');

    // 4. TTL lease creation, renewal & automatic expiration cleanup
    const lease = requireSuccess(callRaw('create', '--name', 'Ephemeral', '--size', '720p', '--ttl', '2', '--json').json).session;
    const renewed = requireSuccess(callRaw('renew', lease.id, '--ttl', '4', '--json').json).session;
    assert.ok(Date.parse(renewed.expiresAt) > Date.parse(lease.expiresAt));
    await delay(2300);
    assert.equal(requireSuccess(callRaw('list', '--json').json).sessions.length, 1);
    await eventually(() => requireSuccess(callRaw('list', '--json').json).sessions.length === 0, 'mock TTL lease auto-expiry', 5000);
    report.cases.push('TTL renewal and deterministic auto-expiry cleanup');

    // 5. Concurrent clients hitting the daemon simultaneously
    const burst = await Promise.all(
      Array.from({ length: 12 }, (_, idx) =>
        Promise.resolve().then(() =>
          idx < 4
            ? callRaw('create', '--name', 'Race Display', '--size', '720p', '--ttl', '30', '--json')
            : callRaw('list', '--json')
        )
      )
    );
    const creates = burst.slice(0, 4);
    assert.equal(creates.filter(r => r.status === 0).length, 1, 'Exactly one concurrent duplicate create should succeed');
    assert.equal(creates.filter(r => r.json?.error?.code === 'name_in_use').length, 3);
    assert.ok(burst.slice(4).every(r => r.status === 0));
    report.cases.push('concurrent multi-client burst and duplicate name race isolation');

    // 6. stop --force cleans active sessions and removes socket; auto-start recovers
    const forceStop = callRaw('stop', '--force', '--json');
    assert.equal(forceStop.status, 0);
    await exited;
    assert.equal(existsSync(join(runtime, 'control.sock')), false, 'control.sock should be cleaned up on stop');

    const recoveryDir = mkdtempSync('/tmp/as-recover-');
    try {
      const recoveryEnv = { ...env, AGENTSCREEN_RUNTIME_DIR: recoveryDir };
      const recovered = commandResult(recoveryEnv, ['doctor', '--backend', 'mock', '--json']);
      assert.equal(recovered.status, 0, `Auto-start recovery failed: ${recovered.stdout} ${recovered.stderr}`);
      assert.equal(recovered.json?.doctor?.backend, 'mock');
      const stopRecovered = commandResult(recoveryEnv, ['stop', '--force', '--json']);
      assert.equal(stopRecovered.status, 0);
      await delay(300);
    } finally {
      rmSync(recoveryDir, { recursive: true, force: true });
    }
    report.cases.push('stop --force cleanup and daemon auto-start recovery');
  });

  // 7. Permission denied & fault injection flows (isolated second mock daemon)
  if (!report.skippedInSandbox) {
    await withMockService(
      directory,
      async ({ callRaw }) => {
        const doc = requireSuccess(callRaw('doctor', '--json').json).doctor;
        assert.equal(doc.screenRecordingGranted, false);
        assert.equal(doc.accessibilityGranted, false);

        const sess = requireSuccess(callRaw('create', '--name', 'PermCheck', '--size', '720p', '--ttl', '30', '--json').json).session;
        const shotDenied = callRaw('screenshot', sess.id, '--output', join(directory, 'denied.png'), '--json');
        assert.equal(shotDenied.status, 1);
        assert.equal(shotDenied.json?.error?.code, 'recording_permission');

        const moveDenied = callRaw('move', sess.id, '--pid', '1001', '--title', 'Browser QA', '--json');
        assert.equal(moveDenied.status, 1);
        assert.equal(moveDenied.json?.error?.code, 'accessibility_permission');

        requireSuccess(callRaw('close', sess.id, '--json').json);
        requireSuccess(callRaw('stop', '--json').json);
        report.cases.push('permission denied flows (recording_permission & accessibility_permission)');
      },
      { AGENTSCREEN_MOCK_PERMISSIONS: 'recording:denied,accessibility:denied' }
    );

    await withMockService(
      directory,
      async ({ callRaw }) => {
        const failed = callRaw('create', '--name', 'Faulted', '--size', '720p', '--json');
        assert.equal(failed.status, 1);
        assert.equal(failed.json?.error?.code, 'unavailable');
        assert.deepEqual(requireSuccess(callRaw('list', '--json').json).sessions, []);
        requireSuccess(callRaw('stop', '--json').json);
        report.cases.push('fault injection leaves zero leaked sessions');
      },
      { AGENTSCREEN_MOCK_FAULT: 'create:unavailable' }
    );
  }

  report.ok = true;
  console.log(
    `Local simulated E2E passed (${report.cases.length} cases${report.skippedInSandbox ? '; UDS skipped in sandbox' : ''}).`
  );
} catch (error) {
  report.failure = error.stack;
  console.error(error);
  process.exitCode = 1;
} finally {
  if (!cleanup) {
    jsonFile(join(directory, 'local-e2e.json'), report);
  } else {
    rmSync(directory, { recursive: true, force: true });
  }
}

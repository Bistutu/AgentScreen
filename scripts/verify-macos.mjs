import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { binary, evidence, eventually, jsonFile, requireSuccess, root, withService } from './qa-support.mjs';

const directory = evidence();
const report = {ok: false, cases: [], captures: [], displayStartup: []};

function intersects(a, b) {
  return a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;
}

try {
  await withService(directory, async (call, {env, pid}) => {
    const doctor = requireSuccess(call('doctor')).doctor;
    assert.equal(doctor.pid, pid);
    assert.equal(doctor.virtualDisplayAvailable, true);
    report.permissions = {screenRecording: doctor.screenRecordingGranted, accessibility: doctor.accessibilityGranted};
    assert.deepEqual(requireSuccess(call('list')).sessions, []);
    assert.equal(call('create', '--size', '1920:1080').error.code, 'invalid_input');
    assert.equal(call('create', '--ttl', '0').error.code, 'invalid_input');
    assert.equal(call('create', '--persist', '--ttl', '9').error.code, 'invalid_input');
    assert.equal(call('close', 'not-an-id').error.code, 'invalid_input');
    report.cases.push('doctor and malformed CLI commands');

    const displaySizes = ['1920x1080', '1080x1920', '2560x1440'];
    const screens = displaySizes.map(size => {
      const began = performance.now();
      const session = requireSuccess(call('create', '--name', `QA ${size}`, '--size', size, '--ttl', '90')).session;
      report.displayStartup.push({size, milliseconds: Math.round(performance.now() - began), displayID: session.displayID});
      assert.ok(session.bounds?.width && session.bounds?.height);
      return session;
    });
    assert.equal(new Set(screens.map(screen => screen.displayID)).size, 3);
    const arranged = requireSuccess(call('list')).sessions;
    report.arranged = arranged;
    assert.equal(arranged.length, 3);
    for (const [index, screen] of arranged.entries()) {
      assert.equal(`${screen.bounds.width}x${screen.bounds.height}`, displaySizes[index]);
      assert.ok(arranged.every(other => other.id === screen.id || !intersects(other.bounds, screen.bounds)));
    }
    assert.equal(call('create', '--name', screens[0].name.toLowerCase()).error.code, 'name_in_use');
    assert.equal(call('stop').error.code, 'busy');
    report.cases.push('three simultaneous WindowServer displays with distinct modes and bounds');

    for (const screen of screens) {
      const file = join(directory, `display-${screen.size.width}x${screen.size.height}.png`);
      const start = performance.now();
      requireSuccess(call('screenshot', screen.id, '--output', file));
      const image = readFileSync(file);
      assert.equal(image.subarray(0, 8).toString('hex'), '89504e470d0a1a0a');
      assert.equal(image.readUInt32BE(16), screen.size.width);
      assert.equal(image.readUInt32BE(20), screen.size.height);
      report.captures.push({milliseconds: Math.round(performance.now() - start), bytes: image.length, file});
      requireSuccess(call('close', screen.id));
    }
    assert.equal(call('screenshot', screens[0].id, '--output', join(directory, 'should-not-exist.png')).error.code, 'not_found');
    report.cases.push('full-resolution PNG for each display and capture rejection after close');

    const lease = requireSuccess(call('create', '--size', '1280x720', '--ttl', '3')).session;
    const renewal = requireSuccess(call('renew', lease.id, '--ttl', '5')).session;
    assert.ok(Date.parse(renewal.expiresAt) > Date.parse(lease.expiresAt));
    await delay(3300);
    assert.equal(requireSuccess(call('list')).sessions.length, 1);
    await eventually(() => requireSuccess(call('list')).sessions.length === 0, 'time-limited lease to expire');
    report.cases.push('lease renewal and automatic expiry');

    const debug = resolve(process.env.AGENTSCREEN_DEBUG_BIN || binary);
    if (existsSync(debug) && process.env.AGENTSCREEN_RUN_LEGACY_VERIFY_UI === '1') {
      const output = join(directory, 'ui');
      execFileSync(debug, ['__verify_ui', output], {env, timeout: 75000, stdio: 'inherit'});
      report.cases.push('native dashboard and live preview pause, restore, and close');
    }
    assert.deepEqual(requireSuccess(call('list')).sessions, []);
    requireSuccess(call('stop'));
    report.cases.push('service stopped after all displays were released');
  });
  report.ok = true;
  console.log(`macOS passed (${report.cases.length} cases) using ${binary}`);
} catch (error) {
  report.error = error.stack;
  console.error(error);
  process.exitCode = 1;
} finally {
  jsonFile(join(directory, 'macos.json'), report);
}

import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync, realpathSync } from 'node:fs';
import { basename, join, resolve } from 'node:path';
import { binary, evidence, eventually, jsonFile, loadFocusHelper, requireSuccess, withService } from './qa-support.mjs';

const directory = evidence();
if (!process.argv[3]) {
  console.error('Usage: node scripts/verify-bundle.mjs <evidence-dir> <path-to-AgentScreen.app>');
  process.exit(2);
}
const app = resolve(process.argv[3]);
const report = {ok: false};
assert.equal(basename(app), 'AgentScreen.app');
assert.ok(existsSync(join(app, 'Contents', 'Info.plist')));
const expectedBinary = realpathSync(join(app, 'Contents', 'MacOS', 'agentscreen'));
assert.equal(realpathSync(binary), expectedBinary);

function exactAppPIDs() {
  return execFileSync('/bin/ps', ['-axww', '-o', 'pid=', '-o', 'command='], {encoding: 'utf8'})
    .split('\n').map(line => /^\s*(\d+)\s+(.*)$/.exec(line))
    .filter(match => match?.[2] === binary || match?.[2] === expectedBinary).map(match => Number(match[1]));
}

try {
  assert.deepEqual(exactAppPIDs(), [], 'Use a fresh extracted app for this launch regression');
  await withService(directory, async (call, {env}) => {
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
      report.version = execFileSync(binary, ['--version'], {encoding: 'utf8'}).trim();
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
} catch (error) {
  report.failure = error.stack;
  console.error(error);
  process.exitCode = 1;
} finally {
  jsonFile(join(directory, 'bundle.json'), report);
}

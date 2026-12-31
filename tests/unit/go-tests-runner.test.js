import { describe, expect, test } from '@jest/globals';
import { spawnSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';

const pythonTests = path.resolve(process.cwd(), 'tests/unit/go_tests_runner_test.py');

function proves(name) {
  const result = spawnSync('python3', [pythonTests, name], { encoding: 'utf8', timeout: 110000 });
  if (result.status !== 0) throw new Error(result.stderr + result.stdout);
  expect(result.status).toBe(0);
}

describe('Go tests in parts', () => {
  test.each([
    ['runs every test once and joins the parts', 'Runner.test_every_test_runs_once_and_the_parts_read_as_one_package'],
    ['names a failing test', 'Runner.test_a_failure_names_its_test_and_fails_the_run'],
    ['fails a package that stopped early', 'Runner.test_a_panic_fails_the_package_though_no_test_failed_by_name'],
    ['fails a package whose test did not run', 'Runner.test_a_test_that_did_not_run_fails_the_package'],
    ['fails a long package that lists no tests', 'Runner.test_a_long_package_that_lists_no_tests_fails'],
    ['fails a package whose child keeps the output open', 'Runner.test_a_child_that_keeps_the_output_open_fails_the_package'],
    ['leaves code that does not build to go test', 'Runner.test_code_that_does_not_compile_or_vet_is_reported_by_go_itself'],
    ['takes turns with a test that fills the disk', 'Runner.test_a_test_that_fills_the_disk_runs_once_at_a_time'],
    ['keeps the turns out of the tests', 'Runner.test_tests_do_not_inherit_the_turns'],
  ])('%s', (_, name) => proves(name), 120000);
});

describe('shared turns', () => {
  test.each([
    ['bound how much runs at once', 'Slots.test_no_more_run_at_once_than_there_are_turns'],
    ['do not deadlock callers that want several', 'Slots.test_callers_that_want_several_turns_do_not_block_each_other'],
    ['go first to a caller that wants several', 'Slots.test_a_caller_that_wants_several_turns_is_not_overtaken'],
    ['come back from a killed holder', 'Slots.test_a_killed_holder_gives_its_turn_back'],
    ['are not held by breaks that wait', 'Slots.test_work_that_can_wait_holds_nothing_while_it_waits'],
    ['let spare work go on while tests wait', 'Slots.test_spare_work_goes_on_while_others_wait'],
    ['give spare work every core only while the tests run', 'Slots.test_spare_work_fills_the_cores_only_while_the_tests_run'],
    ['go to breaks last', 'Slots.test_work_that_can_wait_goes_last'],
    ['pass the exit code on', 'Slots.test_the_exit_code_is_the_command_s'],
  ])('%s', (_, name) => proves(name), 120000);
});

test('a Jest test file takes a turn and hides the turns from its tests', () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'jest-turns-'));
  const floor = path.resolve(process.cwd(), 'tools/floor');
  const slots = path.join(root, 'slots');
  try {
    expect(spawnSync('python3', [path.join(floor, 'slots.py'), 'create', slots, '1']).status).toBe(0);
    for (const name of ['a', 'b', 'c']) {
      fs.writeFileSync(path.join(root, `${name}.test.js`), `
        const fs = require('fs');
        test('alone', async () => {
          fs.mkdirSync(${JSON.stringify(path.join(root, 'busy'))});
          await new Promise((done) => setTimeout(done, 300));
          fs.rmdirSync(${JSON.stringify(path.join(root, 'busy'))});
          const seen = require('child_process').execSync('echo "$PEER_SLOTS"', { encoding: 'utf8' });
          expect(seen + (process.env.PEER_SLOTS || '')).toBe('\\n');
        });`);
    }
    const config = { rootDir: root, testEnvironment: path.join(floor, 'jest-turns.cjs'), transform: {} };
    const jest = path.resolve(process.cwd(), 'node_modules/jest/bin/jest.js');
    const run = spawnSync(process.execPath, [jest, '--ci', '--maxWorkers=3', '--config', JSON.stringify(config)], {
      encoding: 'utf8', timeout: 60000, env: { ...process.env, PEER_SLOTS: slots },
    });
    expect(run.stderr).toContain('3 passed, 3 total');
    expect(run.status).toBe(0);
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
}, 90000);

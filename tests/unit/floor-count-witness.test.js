import { describe, expect, test } from '@jest/globals';
import path from 'path';
import { spawnSync } from 'child_process';
import { buildFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';


const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');

// spawnSync, not execFileSync. execFileSync leaves stderr INHERITED when
// stdio is unset — the very leak this suite guards against — so a warning
// floor prints on a SUCCESSFUL run would be invisible to the assertions
// below, making an unfired check look identical to a working one.
function runFloor(repoRoot, args = []) {
  const r = spawnSync(floorSh, ['--repo-root', repoRoot, '--json', ...args], {
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe']
  });
  return {
    rc: r.status,
    stderr: r.stderr || '',
    json: r.stdout && r.stdout.trim() ? JSON.parse(r.stdout) : null
  };
}

const NO_DISAGREEMENT = /disagree with jest\.json/;
const STOOD_DOWN = /count cross-check stood down/;

describe('floor cross-checks its counts against jest.json (sample-ref0047)', () => {
  test('a plain green run agrees silently — no warning, no stand-down', () => {
    const { repoRoot } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/a.test.js': "test('a1', () => { expect(1).toBe(1); });\ntest('a2', () => { expect(1).toBe(1); });\n"
      }
    });
    const { rc, json, stderr } = runFloor(repoRoot);
    expect(rc).toBe(0);
    expect(json.counts.jest_suites).toBe(1);
    expect(json.counts.jest_tests).toBe(2);
    expect(stderr).not.toMatch(NO_DISAGREEMENT);
    expect(stderr).not.toMatch(STOOD_DOWN);
  });

  test('skipped tests and a wholly-skipped suite do not trip it', () => {
    // The shape most likely to make two witnesses disagree: jest counts a
    // skipped suite as "pending", and the summary line words it differently
    // for suites than for tests.
    const { repoRoot } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/mixed.test.js': "test('m1', () => { expect(1).toBe(1); });\ntest.skip('m2', () => {});\n",
        'tests/unit/allskip.test.js': "describe.skip('s', () => { test('s1', () => {}); test('s2', () => {}); });\n"
      }
    });
    const { rc, json, stderr } = runFloor(repoRoot);
    expect(rc).toBe(0);
    expect(json.counts.jest_suites).toBe(1);
    expect(json.counts.jest_suites_skipped).toBe(1);
    expect(json.counts.jest_tests).toBe(1);
    expect(json.counts.jest_tests_skipped).toBe(3);
    expect(stderr).not.toMatch(NO_DISAGREEMENT);
    expect(stderr).not.toMatch(STOOD_DOWN);
  });

  test('todo tests are ignored by both witnesses alike', () => {
    const { repoRoot } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/todo.test.js': "test('t1', () => { expect(1).toBe(1); });\ntest.todo('someday');\n"
      }
    });
    const { rc, json, stderr } = runFloor(repoRoot);
    expect(rc).toBe(0);
    expect(json.counts.jest_tests).toBe(1);
    expect(stderr).not.toMatch(NO_DISAGREEMENT);
  });

  test('a RED run still fails for the right reason, not a cross-check alarm', () => {
    const { repoRoot } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/good.test.js': "test('g', () => { expect(1).toBe(1); });\n",
        'tests/unit/bad.test.js': "test('b', () => { expect(1).toBe(2); });\n"
      }
    });
    const { rc, json, stderr } = runFloor(repoRoot);
    expect(rc).not.toBe(0);
    expect(stderr).not.toMatch(NO_DISAGREEMENT);
    expect(json.ok).toBe(false);
    expect(json.counts.jest_suites).toBe(1);
    expect(json.counts.jest_tests).toBe(1);
  });
});

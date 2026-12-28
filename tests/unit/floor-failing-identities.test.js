import { describe, expect, test } from '@jest/globals';
import fs from 'fs';
import path from 'path';
import { execFileSync } from 'child_process';
import { buildFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';


const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');

function runFloor(repoRoot, args = []) {
  try {
    const out = execFileSync(floorSh, ['--repo-root', repoRoot, '--json', ...args], { encoding: 'utf8' });
    return { rc: 0, json: JSON.parse(out) };
  } catch (e) {
    return { rc: e.status, json: JSON.parse(e.stdout) };
  }
}

describe('floor names the tests that failed (sample-ref0034)', () => {
  test('a green run reports no failures, and says its source was jest.json', () => {
    const { repoRoot } = buildFixtureRepo({
      baseFiles: { 'tests/unit/ok.test.js': "test('ok', () => { expect(1).toBe(1); });\n" }
    });
    const { rc, json } = runFloor(repoRoot);
    expect(rc).toBe(0);
    expect(json.failing.jest).toEqual([]);
    expect(json.failing.jest_total).toBe(0);
    expect(json.failing.jest_truncated).toBe(false);
    expect(json.failing.jest_source).toBe('jest.json');
    expect(json.failing.jest_unexplained).toBe(false);
  });

  test('a failing assertion is named by suite AND test, not just counted', () => {
    const { repoRoot } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/broken.test.js':
          "describe('outer', () => {\n  test('the failing one', () => { expect(1).toBe(2); });\n  test('the passing one', () => { expect(1).toBe(1); });\n});\n"
      }
    });
    const { rc, json } = runFloor(repoRoot);
    expect(rc).not.toBe(0);
    expect(json.ok).toBe(false);

    expect(json.failing.jest_total).toBe(1);
    const [only] = json.failing.jest;
    expect(only.suite).toBe('tests/unit/broken.test.js');
    expect(only.test).toContain('the failing one');
    expect(JSON.stringify(json.failing.jest)).not.toContain('the passing one');
  });

  test('a suite that dies before any assertion runs is still named', () => {
    const { repoRoot } = buildFixtureRepo({
      baseFiles: { 'tests/unit/explodes.test.js': "throw new Error('boom at import time');\n" }
    });
    const { rc, json } = runFloor(repoRoot);
    expect(rc).not.toBe(0);
    expect(json.failing.jest_total).toBe(1);
    const [only] = json.failing.jest;
    expect(only.suite).toBe('tests/unit/explodes.test.js');
    expect(only.test).toBeNull();
    expect(only.note).toMatch(/before any assertion ran/);
  });

  test('the failing list is capped, and never capped silently', () => {
    const baseFiles = {};
    for (let i = 0; i < 105; i += 1) {
      baseFiles[`tests/unit/f${i}.test.js`] = `test('f${i}', () => { expect(1).toBe(2); });\n`;
    }
    const { repoRoot } = buildFixtureRepo({ baseFiles });
    const { json } = runFloor(repoRoot);
    expect(json.failing.jest_total).toBe(105);
    expect(json.failing.jest.length).toBe(100);
    expect(json.failing.jest_truncated).toBe(true);
  }, 180000);

  test('`failing` is NOT in the manifest, so adding it did not move any digest', () => {
    const { repoRoot } = buildFixtureRepo({
      baseFiles: { 'tests/unit/ok.test.js': "test('ok', () => { expect(1).toBe(1); });\n" }
    });
    const manifestPath = path.join(repoRoot, 'emitted-manifest.json');
    const { json } = runFloor(repoRoot, ['--emit-manifest', manifestPath]);
    const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));

    expect(manifest).not.toHaveProperty('failing');
    expect(Object.keys(manifest).sort()).toEqual(
      ['digest', 'go_ok_packages', 'jest_suites', 'jest_suites_skipped', 'jest_tests', 'jest_tests_skipped', 'suites']
    );
    expect(json.failing).toBeDefined();
  });
});

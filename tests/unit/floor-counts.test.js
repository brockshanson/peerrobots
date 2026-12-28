import { describe, expect, test } from '@jest/globals';
import { execFileSync, spawnSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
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

function buildKnownCountFixture() {
  return buildFixtureRepo({
    baseFiles: {
      'tests/unit/known.test.js': "test('known', () => { expect(1).toBe(1); });\n"
    }
  });
}

describe('floor --expect (§V1-V3)', () => {
  test('V1 — positive control: correct --expect on a clean tree exits 0, synthetic:false', () => {
    const { repoRoot } = buildKnownCountFixture();
    const { rc, json } = runFloor(repoRoot, ['--expect', '1']);
    expect(rc).toBe(0);
    expect(json.ok).toBe(true);
    expect(json.synthetic).toBe(false);
    expect(json.counts.jest_tests).toBe(1);
  });

  test('V2 — --expect fails in BOTH directions, not just when the count drops', () => {
    const { repoRoot } = buildKnownCountFixture();

    const under = runFloor(repoRoot, ['--expect', '0']);
    expect(under.rc).not.toBe(0);
    expect(under.json.ok).toBe(false);
    expect(under.json.expect.ok).toBe(false);

    const over = runFloor(repoRoot, ['--expect', '2']);
    expect(over.rc).not.toBe(0);
    expect(over.json.ok).toBe(false);
    expect(over.json.expect.ok).toBe(false);

    expect(under.json.expect.expected).toBe(0);
    expect(under.json.expect.got).toBe(1);
  });

  test('V3 — --expect (manifest form) fails per-dimension, not in aggregate', () => {
    const { repoRoot } = buildKnownCountFixture();

    const emitted = runFloor(repoRoot, ['--emit-manifest', path.join(repoRoot, 'manifest.json')]);
    expect(emitted.rc).toBe(0);

    
    const manifestPath = path.join(repoRoot, 'manifest.json');
    const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
    expect(manifest.jest_suites).toBe(1);
    expect(manifest.jest_tests).toBe(1);
    expect(manifest.go_ok_packages).toBe(0); // no go.mod in this fixture

    manifest.jest_tests = 5; // corrupt ONLY this dimension
    fs.writeFileSync(manifestPath, JSON.stringify(manifest, null, 2));

    const { rc, json } = runFloor(repoRoot, ['--expect', manifestPath]);
    expect(rc).not.toBe(0);
    expect(json.expect.mode).toBe('manifest');
    expect(json.expect.ok).toBe(false);
    const failedDims = json.expect.dimension_failures.map((f) => f.dimension);
    expect(failedDims).toEqual(['jest_tests']);
    expect(failedDims).not.toContain('jest_suites');
    expect(failedDims).not.toContain('go_ok_packages');
  });

  test('V3b — --expect manifest names an ADDED suite as a readable diff, not an opaque number', () => {
    const { repoRoot } = buildKnownCountFixture();
    const emitted = runFloor(repoRoot, ['--emit-manifest', path.join(repoRoot, 'manifest.json')]);
    expect(emitted.rc).toBe(0);

    
    const manifestPath = path.join(repoRoot, 'manifest.json');
    const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
    manifest.suites['tests/unit/imaginary.test.js'] = 9;
    manifest.jest_tests += 9;
    manifest.jest_suites += 1;
    fs.writeFileSync(manifestPath, JSON.stringify(manifest, null, 2));

    const { json } = runFloor(repoRoot, ['--expect', manifestPath]);
    expect(json.expect.suite_diff).toContainEqual({
      op: 'removed',
      suite: 'tests/unit/imaginary.test.js',
      tests: 9
    });
  });
});

describe('floor --json / exit code agreement (§V7)', () => {
  test('exit_code == 0 iff json.ok == true — over one pass and two distinct fail causes', () => {
    const { repoRoot } = buildKnownCountFixture();

    const pass = runFloor(repoRoot, ['--expect', '1']);
    expect(pass.rc === 0).toBe(pass.json.ok === true);
    expect(pass.json.ok).toBe(true);

    const countMismatch = runFloor(repoRoot, ['--expect', '2']);
    expect(countMismatch.rc === 0).toBe(countMismatch.json.ok === true);
    expect(countMismatch.json.ok).toBe(false);

    const noNewTests = runFloor(repoRoot, ['--require-mutation-proof', '--base', 'HEAD']);
    expect(noNewTests.rc === 0).toBe(noNewTests.json.ok === true);
    expect(noNewTests.json.ok).toBe(false);
  });
});

describe('floor --verify-stamp (§V9)', () => {
  test('mutation controls name these tests by their Jest fullName', () => {
    const table = JSON.parse(fs.readFileSync(
      path.resolve(process.cwd(), 'tools/floor/mutations/floor-mutation-speed.json'),
      'utf8',
    ));
    const expected = [
      'floor --verify-stamp (§V9) cache is pre-push-only: explicit-base mutation proof and stamp verification both refuse it',
      'floor --verify-stamp (§V9) a stamp whose mutation proof replayed a cache entry is not a clean receipt',
    ];
    for (const fullName of expected) {
      expect(table.some((entry) => entry.expect_fail?.includes(fullName))).toBe(true);
    }
  });

  test('a stamp whose sha matches the gated sha verifies; a mismatched sha is rejected', () => {
    const { repoRoot } = buildKnownCountFixture();
    const stampPath = path.join(repoRoot, 'stamp.json');
    const r = runFloor(repoRoot, ['--stamp', stampPath]);
    expect(r.rc).toBe(0);

    execFileSync(floorSh, ['--verify-stamp', stampPath, '--sha', r.json.sha], { encoding: 'utf8' });

    expect(() => {
      execFileSync(floorSh, ['--verify-stamp', stampPath, '--sha', 'not-the-real-sha'], { encoding: 'utf8' });
    }).toThrow();
  });

  test('cache is pre-push-only: explicit-base mutation proof and stamp verification both refuse it', () => {
    const cache = path.join(os.tmpdir(), `floor-cache-${process.pid}`);
    const tagTier = spawnSync(
      floorSh,
      ['--require-mutation-proof', '--base', 'HEAD', '--no-git'],
      { encoding: 'utf8', env: { ...process.env, FLOOR_MUTATION_CACHE: cache } },
    );
    expect(tagTier.status).toBe(2);
    expect(tagTier.stderr).toMatch(/FLOOR_MUTATION_CACHE is pre-push only/);

    const stampPath = path.join(os.tmpdir(), `floor-cache-stamp-${process.pid}.json`);
    fs.writeFileSync(stampPath, JSON.stringify({ sha: 'cache-sha', ok: true, dirty: false, synthetic: false }));
    try {
      const verify = spawnSync(
        floorSh,
        ['--verify-stamp', stampPath, '--sha', 'cache-sha'],
        { encoding: 'utf8', env: { ...process.env, FLOOR_MUTATION_CACHE: cache } },
      );
      expect(verify.status).toBe(2);
      expect(verify.stderr).toMatch(/forbidden with --verify-stamp/);
    } finally {
      fs.rmSync(stampPath, { force: true });
    }
  });

  test('a stamp whose mutation proof replayed a cache entry is not a clean receipt', () => {
    const stampPath = path.join(os.tmpdir(), `floor-cached-proof-${process.pid}.json`);
    fs.writeFileSync(stampPath, JSON.stringify({
      sha: 'cache-sha', ok: true, dirty: false, synthetic: false,
      mutation_proof: { ok: true, cache_hits: 1 },
    }));
    try {
      expect(() => {
        execFileSync(floorSh, ['--verify-stamp', stampPath, '--sha', 'cache-sha'], { encoding: 'utf8' });
      }).toThrow();
    } finally {
      fs.rmSync(stampPath, { force: true });
    }
  });

  test('a non-null mutation proof must state an integer zero cache-hit count', () => {
    const stampPath = path.join(os.tmpdir(), `floor-cache-provenance-${process.pid}.json`);
    try {
      for (const mutationProof of [
        { ok: true },
        { ok: true, cache_hits: false },
      ]) {
        fs.writeFileSync(stampPath, JSON.stringify({
          sha: 'cache-sha', ok: true, dirty: false, synthetic: false,
          mutation_proof: mutationProof,
        }));
        expect(() => {
          execFileSync(floorSh, ['--verify-stamp', stampPath, '--sha', 'cache-sha'], { encoding: 'utf8' });
        }).toThrow();
      }
    } finally {
      fs.rmSync(stampPath, { force: true });
    }
  });
});

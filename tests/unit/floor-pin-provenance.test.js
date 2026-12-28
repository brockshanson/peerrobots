import { describe, expect, test } from '@jest/globals';
import { execFileSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { hasGit } from './helpers/git-gate.js';
import { buildFixtureRepo, cleanupFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';

const REPO_ROOT = path.resolve(process.cwd());
const PIN_DIMENSIONS = ['go_ok_packages', 'jest_suites', 'jest_tests', 'jest_suites_skipped', 'jest_tests_skipped'];

/**
 * @param {string} repoRoot
 * @param {string} baselinePath - absolute path to a floor-baseline/1 manifest.
 * @returns {{ ok: boolean, failures: string[] }}
 */
function checkPinProvenance(repoRoot, baselinePath) {
  if (!fs.existsSync(baselinePath)) {
    return { ok: false, failures: [`baseline not found: ${baselinePath}`] };
  }

  let baseline;
  try {
    baseline = JSON.parse(fs.readFileSync(baselinePath, 'utf8'));
  } catch (e) {
    return { ok: false, failures: [`baseline does not parse: ${e.message}`] };
  }

  const failures = [];
  const gitAvailable = hasGit(repoRoot);
  const environments = baseline.environments || {};
  const stamps = baseline.stamps || {};

  for (const arm of Object.keys(environments)) {
    const env = environments[arm];
    const stampRel = stamps[arm];
    if (!stampRel) {
      failures.push(`${arm}: baseline names no stamp path (baseline.stamps.${arm} is missing)`);
      continue;
    }
    const stampAbs = path.join(repoRoot, stampRel);

    if (!fs.existsSync(stampAbs)) {
      failures.push(
        `${arm}: no committed stamp at ${stampRel} for sha ${baseline.sha} — this is a provenance gap, ` +
        `not a missing file to ignore; re-pin per the documented two-stage procedure before trusting this pin`
      );
      continue;
    }

    // The stamp must be TRACKED, not merely present. Inside a real
    // no-git export (hasGit()===false), the assertion is free: `git
    // archive` only ever contains tracked files, so mere presence already
    // proves tracked-ness — asserted structurally by reaching this point,
    // not skipped.
    if (gitAvailable) {
      let tracked = false;
      try {
        const out = execFileSync('git', ['-C', repoRoot, 'ls-files', stampRel], { encoding: 'utf8' });
        tracked = out.trim().length > 0;
      } catch {
        tracked = false;
      }
      if (!tracked) {
        failures.push(`${arm}: stamp at ${stampRel} exists on disk but is not tracked in git — a local, untracked stamp is not a receipt`);
        continue;
      }
    }

    let stamp;
    try {
      stamp = JSON.parse(fs.readFileSync(stampAbs, 'utf8'));
    } catch (e) {
      failures.push(`${arm}: stamp at ${stampRel} does not parse: ${e.message}`);
      continue;
    }

    if (stamp.sha !== baseline.sha) {
      failures.push(`${arm}: stamp sha (${JSON.stringify(stamp.sha)}) != baseline sha (${JSON.stringify(baseline.sha)})`);
    }

    if (stamp.ok !== true) failures.push(`${arm}: stamp.ok is not true (${JSON.stringify(stamp.ok)})`);
    if (stamp.synthetic !== false) failures.push(`${arm}: stamp.synthetic is not false (${JSON.stringify(stamp.synthetic)}) — a synthetic run proves nothing`);
    if (arm === 'nogit') {
      if (stamp.dirty !== null) failures.push(`${arm}: stamp.dirty is not null (${JSON.stringify(stamp.dirty)}) — a --no-git receipt's dirty state is UNKNOWN, never a guessed boolean`);
      if (stamp.sha_source !== 'injected') failures.push(`${arm}: stamp.sha_source is not "injected" (${JSON.stringify(stamp.sha_source)})`);
    } else if (stamp.dirty !== false) {
      failures.push(`${arm}: stamp.dirty is not false (${JSON.stringify(stamp.dirty)}) — a stamp taken over uncommitted work is not a claim about a sha`);
    }

    for (const d of PIN_DIMENSIONS) {
      if (env[d] === undefined) continue;
      const got = stamp.counts ? stamp.counts[d] : undefined;
      if (got !== env[d]) {
        failures.push(`${arm}: dimension ${d} — baseline pins ${env[d]}, committed stamp says ${JSON.stringify(got)}`);
      }
    }
  }

  return { ok: failures.length === 0, failures };
}

const describeRealBaseline = fs.existsSync(path.join(REPO_ROOT, '.agents', 'floor-baseline.json')) ? describe : describe.skip;

describeRealBaseline('kib pin-check — the REAL committed baseline (L8a, L9, L10, L11) [skipped without .agents/floor-baseline.json]', () => {
  test('.agents/floor-baseline.json agrees with its committed, clean, non-synthetic stamps, per arm', () => {
    const result = checkPinProvenance(REPO_ROOT, path.join(REPO_ROOT, '.agents', 'floor-baseline.json'));
    if (!result.ok) {
      throw new Error('floor-baseline.json disagrees with its committed stamp(s):\n' + result.failures.join('\n'));
    }
    expect(result.ok).toBe(true);
  });
});

describe('kib pin-check — vacuity: a missing stamp is a failure, never a skip (L9)', () => {
  test('a baseline naming a sha with no committed stamp is red, naming the sha and the re-pin procedure', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-pin-l9-'));
    try {
      const baselinePath = path.join(dir, 'floor-baseline.json');
      fs.writeFileSync(baselinePath, JSON.stringify({
        schema: 'floor-baseline/1',
        sha: 'deadbeefdeadbeefdeadbeefdeadbeefdeadbeef',
        slack: { go_ok_packages: 0, jest_suites: 0, jest_tests: 0 },
        stamps: { git: '.agents/floor-deadbeefdeadbeefdeadbeefdeadbeefdeadbeef-git.json' },
        environments: { git: { go_ok_packages: 1, jest_suites: 1, jest_tests: 1, jest_suites_skipped: 0, jest_tests_skipped: 0, suites: {} } }
      }));
      const result = checkPinProvenance(dir, baselinePath);
      expect(result.ok).toBe(false);
      expect(result.failures.join('\n')).toMatch(/deadbeef/);
      expect(result.failures.join('\n')).toMatch(/re-pin/i);
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  });
});

describe('kib pin-check — vacuity: a receipt taken over a dirty or synthetic run is not a receipt (L11)', () => {
  test.each([
    ['dirty:true', { sha: 'abc', ok: true, dirty: true, synthetic: false, counts: { go_ok_packages: 1, jest_suites: 1, jest_tests: 1, jest_suites_skipped: 0, jest_tests_skipped: 0 } }],
    ['synthetic:true', { sha: 'abc', ok: true, dirty: false, synthetic: true, counts: { go_ok_packages: 1, jest_suites: 1, jest_tests: 1, jest_suites_skipped: 0, jest_tests_skipped: 0 } }],
  ])('a stamp with %s fails the pin check even though the sha and every count agree', (_label, stampBody) => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-pin-l11-'));
    try {
      fs.mkdirSync(path.join(dir, '.agents'));
      fs.writeFileSync(path.join(dir, '.agents', 'floor-abc-git.json'), JSON.stringify(stampBody));
      const baselinePath = path.join(dir, 'floor-baseline.json');
      fs.writeFileSync(baselinePath, JSON.stringify({
        schema: 'floor-baseline/1', sha: 'abc',
        slack: { go_ok_packages: 0, jest_suites: 0, jest_tests: 0 },
        stamps: { git: '.agents/floor-abc-git.json' },
        environments: { git: { go_ok_packages: 1, jest_suites: 1, jest_tests: 1, jest_suites_skipped: 0, jest_tests_skipped: 0, suites: {} } }
      }));
      const result = checkPinProvenance(dir, baselinePath);
      expect(result.ok).toBe(false);
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  });
});

describe('kib pin-check — vacuity: pin/stamp agreement, both directions (L8)', () => {
  test('L8(a) — a matching pin/stamp pair (base commit) passes; L8(b) — the SAME pair with jest_tests bumped in the pin only (head commit) fails, naming jest_tests', () => {
    const cleanStamp = {
      sha: 'abc123', ok: true, dirty: false, synthetic: false,
      counts: { go_ok_packages: 5, jest_suites: 5, jest_tests: 50, jest_suites_skipped: 0, jest_tests_skipped: 0 }
    };
    const matchingBaseline = {
      schema: 'floor-baseline/1', sha: 'abc123',
      slack: { go_ok_packages: 0, jest_suites: 0, jest_tests: 0 },
      stamps: { git: '.agents/floor-abc123-git.json' },
      environments: { git: { go_ok_packages: 5, jest_suites: 5, jest_tests: 50, jest_suites_skipped: 0, jest_tests_skipped: 0, suites: {} } }
    };
    const bumpedBaseline = {
      ...matchingBaseline,
      environments: { git: { ...matchingBaseline.environments.git, jest_tests: 999 } } // the pin, bumped; the stamp (unchanged) still says 50
    };

    const fx = buildFixtureRepo({
      ownGit: true,
      baseFiles: {
        '.agents/floor-abc123-git.json': JSON.stringify(cleanStamp),
        'floor-baseline.json': JSON.stringify(matchingBaseline)
      },
      headFiles: {
        'floor-baseline.json': JSON.stringify(bumpedBaseline)
      }
    });
    try {
      execFileSync('git', ['-C', fx.repoRoot, 'checkout', '-q', fx.baseSha]);
      const atBase = checkPinProvenance(fx.repoRoot, path.join(fx.repoRoot, 'floor-baseline.json'));
      expect(atBase.ok).toBe(true);

      execFileSync('git', ['-C', fx.repoRoot, 'checkout', '-q', fx.headSha]);
      const atHead = checkPinProvenance(fx.repoRoot, path.join(fx.repoRoot, 'floor-baseline.json'));
      expect(atHead.ok).toBe(false);
      expect(atHead.failures.join('\n')).toMatch(/jest_tests/);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });
});

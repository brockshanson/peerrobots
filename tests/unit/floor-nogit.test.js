import { describe, expect, test } from '@jest/globals';
import { execFileSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { buildFixtureRepo, cleanupFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';
import { hasGit, gitTest } from './helpers/git-gate.js';

const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');

function runFloor(args = []) {
  try {
    const out = execFileSync(floorSh, ['--json', ...args], { encoding: 'utf8' });
    return { rc: 0, json: JSON.parse(out) };
  } catch (e) {
    let json = null;
    try {
      json = JSON.parse(e.stdout);
    } catch {
    }
    return { rc: e.status, json, stderr: e.stderr ? e.stderr.toString() : '' };
  }
}

/**
 * --verify-stamp mode never emits JSON on stdout (it prints one
 * human-readable line and exits), regardless of --json — unlike a normal
 * run. A dedicated helper avoids conflating "JSON.parse failed" with "the
 * process failed" the way a shared JSON-parsing helper would.
 */
function runVerifyStamp(args) {
  try {
    const out = execFileSync(floorSh, args, { encoding: 'utf8' });
    return { rc: 0, stdout: out };
  } catch (e) {
    return { rc: e.status, stderr: e.stderr ? e.stderr.toString() : '' };
  }
}

const KNOWN_HEAD_FILES = {
  'tests/unit/known.test.js': "test('known', () => { expect(1).toBe(1); });\n"
};

describe('floor D1 — the foreign-sha refusal, as a pair (L1)', () => {
  test('L1(a) — no .git of its own, nested inside a foreign repo that ignores it → refuses, names the foreign toplevel, writes no stamp anywhere', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: false, ancestorGit: 'committed' });
    try {
      const { rc, json, stderr } = runFloor(['--repo-root', fx.repoRoot]);
      expect(rc).toBe(1);
      expect(json).toBeNull();
      expect(stderr).toMatch(/no \.git under/);
      expect(stderr).toContain(fx.ancestorRoot);
      const stampFiles = fs.readdirSync(fx.ancestorRoot, { recursive: true })
        .filter((p) => /floor-.*\.json$/.test(p));
      expect(stampFiles).toEqual([]);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L1(b) — the identical tree, but with its own .git → exit 0, stamp carries ITS OWN sha (never the ancestor\'s)', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: true, ancestorGit: 'committed' });
    try {
      const { rc, json } = runFloor(['--repo-root', fx.repoRoot]);
      expect(rc).toBe(0);
      expect(json.ok).toBe(true);
      expect(json.sha).toBe(fx.headSha);
      const ancestorSha = execFileSync('git', ['-C', fx.ancestorRoot, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim();
      expect(json.sha).not.toBe(ancestorSha);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('vacuity control — a plain fixture with no ancestor at all still refuses the same way (no regression from the ancestor-detection code path)', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: false });
    try {
      const { rc, json, stderr } = runFloor(['--repo-root', fx.repoRoot]);
      expect(rc).toBe(1);
      expect(json).toBeNull();
      expect(stderr).toMatch(/no \.git under/);
      expect(stderr).not.toMatch(/nested inside a foreign repo/);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });
});

describe('floor --verify-stamp hardening (found by peer review, owner-decisions-2026-08-17)', () => {
  function writeStamp(dir, obj) {
    const p = path.join(dir, 'stamp.json');
    fs.writeFileSync(p, JSON.stringify(obj));
    return p;
  }

  test('a clean receipt (ok:true dirty:false synthetic:false) for the right sha verifies clean — positive control', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-verify-'));
    try {
      const p = writeStamp(dir, { sha: 'abc123', ok: true, dirty: false, synthetic: false });
      const { rc } = runVerifyStamp(['--verify-stamp', p, '--sha', 'abc123']);
      expect(rc).toBe(0);
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  });

  test.each([
    ['dirty:true', { sha: 'abc123', ok: true, dirty: true, synthetic: false }],
    ['synthetic:true', { sha: 'abc123', ok: true, dirty: false, synthetic: true }],
    ['ok:false', { sha: 'abc123', ok: false, dirty: false, synthetic: false }],
  ])('a self-declared-bad receipt (%s) for the RIGHT sha is refused, not verified clean — hole 2', (_label, stamp) => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-verify-'));
    try {
      const p = writeStamp(dir, stamp);
      const { rc, stderr } = runVerifyStamp(['--verify-stamp', p, '--sha', 'abc123']);
      expect(rc).not.toBe(0);
      expect(stderr).toMatch(/not a clean receipt/);
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  });

  test('a stamp with sha:null (an unattributed run) refuses --verify-stamp for ANY --sha value — hole precursor to L3(b)', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-verify-'));
    try {
      const p = writeStamp(dir, { sha: null, ok: true, dirty: null, synthetic: false });
      const rA = runVerifyStamp(['--verify-stamp', p, '--sha', 'abc123']);
      const rB = runVerifyStamp(['--verify-stamp', p, '--sha', 'anything-else']);
      expect(rA.rc).not.toBe(0);
      expect(rB.rc).not.toBe(0);
      expect(rA.stderr).toMatch(/sha:null/);
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  });

  test('a clean receipt for a FOREIGN (mismatched) sha is still refused — hole 1, unchanged behaviour retained', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-verify-'));
    try {
      const p = writeStamp(dir, { sha: 'abc123', ok: true, dirty: false, synthetic: false });
      const { rc, stderr } = runVerifyStamp(['--verify-stamp', p, '--sha', 'deadbeef']);
      expect(rc).not.toBe(0);
      expect(stderr).toMatch(/stale stamp/);
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  });
});

describe('floor --no-git / --sha (L2, L3)', () => {
  test('L2(a) — --no-git --sha X on a no-git tree → stamp sha == X, sha_source == "injected"', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: false });
    try {
      const { rc, json } = runFloor(['--repo-root', fx.repoRoot, '--no-git', '--sha', 'deadbeef00000000000000000000000000000000']);
      expect(rc).toBe(0);
      expect(json.sha).toBe('deadbeef00000000000000000000000000000000');
      expect(json.sha_source).toBe('injected');
      expect(json.dirty).toBeNull();
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L2(b) — --sha X in a real checkout whose HEAD is Y != X → exit 2', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: true });
    try {
      const { rc, stderr } = runFloor(['--repo-root', fx.repoRoot, '--sha', 'deadbeef00000000000000000000000000000000']);
      expect(rc).toBe(2);
      expect(stderr).toMatch(/disagrees with the resolvable HEAD/);
      expect(stderr).toContain(fx.headSha);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L2 vacuity control — --sha matching the resolvable HEAD is a harmless no-op, not a refusal', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: true });
    try {
      const { rc, json } = runFloor(['--repo-root', fx.repoRoot, '--sha', fx.headSha]);
      expect(rc).toBe(0);
      expect(json.sha).toBe(fx.headSha);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L3(a) — --no-git with no --sha → runs, gates, writes NO stamp file anywhere', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: false });
    try {
      const { rc, json } = runFloor(['--repo-root', fx.repoRoot, '--no-git']);
      expect(rc).toBe(0);
      expect(json.sha).toBeNull();
      expect(json.sha_source).toBe('none');
      const stampFiles = fs.readdirSync(fx.repoRoot, { recursive: true }).filter((p) => /floor-.*\.json$/.test(p));
      expect(stampFiles).toEqual([]);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L3(b) — with an explicit --stamp, the stamp has sha:null, and --verify-stamp on it refuses for ANY --sha', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: false });
    const stampPath = path.join(fx.repoRoot, 'explicit-stamp.json');
    try {
      const { rc } = runFloor(['--repo-root', fx.repoRoot, '--no-git', '--stamp', stampPath]);
      expect(rc).toBe(0);
      expect(fs.existsSync(stampPath)).toBe(true);
      const stamp = JSON.parse(fs.readFileSync(stampPath, 'utf8'));
      expect(stamp.sha).toBeNull();

      const v1 = runVerifyStamp(['--verify-stamp', stampPath, '--sha', 'abc123']);
      const v2 = runVerifyStamp(['--verify-stamp', stampPath, '--sha', 'anything-else-entirely']);
      expect(v1.rc).not.toBe(0);
      expect(v2.rc).not.toBe(0);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });
});

describe('floor --expect-min (L4, L5)', () => {
  function buildBaseline(env) {
    return {
      schema: 'floor-baseline/1',
      sha: 'test-baseline',
      slack: { go_ok_packages: 0, jest_suites: 0, jest_tests: 0 },
      environments: { git: env }
    };
  }

  function writeBaseline(dir, env) {
    const p = path.join(dir, 'baseline.json');
    fs.writeFileSync(p, JSON.stringify(buildBaseline(env)));
    return p;
  }

  const KNOWN_SUITE = 'tests/unit/known.test.js';

  test('L4(a) — a baseline whose counts are STRICTLY BELOW observed (not merely equal), suite map a subset → exit 0', () => {
    const fx = buildFixtureRepo({
      headFiles: {
        ...KNOWN_HEAD_FILES,
        'tests/unit/extra.test.js': "test('extra', () => { expect(1).toBe(1); });\n"
      },
      ownGit: true
    });
    try {
      const p = path.join(fx.repoRoot, 'baseline.json');
      fs.writeFileSync(p, JSON.stringify({
        schema: 'floor-baseline/1',
        sha: 'test-baseline',
        slack: { go_ok_packages: 5, jest_suites: 5, jest_tests: 5 }, // room for the +1 suite/+1 test
        environments: {
          git: {
            go_ok_packages: 0, jest_suites: 1, jest_tests: 1, // observed is 2/2
            jest_suites_skipped: 0, jest_tests_skipped: 0,
            suites: { [KNOWN_SUITE]: 1 } // subset — extra.test.js is not named at all
          }
        }
      }));
      const { rc, json } = runFloor(['--repo-root', fx.repoRoot, '--expect-min', p]);
      expect(rc).toBe(0);
      expect(json.expect_min.ok).toBe(true);
      expect(json.expect_min.arm).toBe('git');
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L4(b) — a dimension observed BELOW the baseline → exit 1, naming the dimension', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: true });
    try {
      const p = writeBaseline(fx.repoRoot, {
        go_ok_packages: 0, jest_suites: 1, jest_tests: 5, // observed is 1
        jest_suites_skipped: 0, jest_tests_skipped: 0,
        suites: { [KNOWN_SUITE]: 1 }
      });
      const { rc, json } = runFloor(['--repo-root', fx.repoRoot, '--expect-min', p]);
      expect(rc).not.toBe(0);
      expect(json.expect_min.ok).toBe(false);
      expect(json.expect_min.dimension_failures.map((f) => f.dimension)).toContain('jest_tests');
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L4(c) — a suite present in the baseline and absent from the run → exit 1, naming the suite (removal)', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: true });
    try {
      const p = writeBaseline(fx.repoRoot, {
        go_ok_packages: 0, jest_suites: 1, jest_tests: 1,
        jest_suites_skipped: 0, jest_tests_skipped: 0,
        suites: { [KNOWN_SUITE]: 1, 'tests/unit/gone.test.js': 3 }
      });
      const { rc, json } = runFloor(['--repo-root', fx.repoRoot, '--expect-min', p]);
      expect(rc).not.toBe(0);
      expect(json.expect_min.suite_diff).toEqual(
        expect.arrayContaining([expect.objectContaining({ op: 'removed', suite: 'tests/unit/gone.test.js' })])
      );
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L4(d) — a suite whose count DROPPED → exit 1', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: true });
    try {
      const p = writeBaseline(fx.repoRoot, {
        go_ok_packages: 0, jest_suites: 1, jest_tests: 1,
        jest_suites_skipped: 0, jest_tests_skipped: 0,
        suites: { [KNOWN_SUITE]: 5 } // observed is 1, a decrease
      });
      const { rc, json } = runFloor(['--repo-root', fx.repoRoot, '--expect-min', p]);
      expect(rc).not.toBe(0);
      expect(json.expect_min.suite_diff).toEqual(
        expect.arrayContaining([expect.objectContaining({ op: 'decreased', suite: KNOWN_SUITE, from: 5, to: 1 })])
      );
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L4 vacuity control — an ADDED suite (absent from the baseline map) is not a failure, within slack', () => {
    const fx = buildFixtureRepo({
      headFiles: {
        ...KNOWN_HEAD_FILES,
        'tests/unit/extra.test.js': "test('extra', () => { expect(1).toBe(1); });\n"
      },
      ownGit: true
    });
    try {
      const p = path.join(fx.repoRoot, 'baseline.json');
      fs.writeFileSync(p, JSON.stringify({
        schema: 'floor-baseline/1',
        sha: 'test-baseline',
        slack: { go_ok_packages: 5, jest_suites: 5, jest_tests: 5 },
        environments: {
          git: {
            go_ok_packages: 0, jest_suites: 1, jest_tests: 1,
            jest_suites_skipped: 0, jest_tests_skipped: 0,
            suites: { [KNOWN_SUITE]: 1 } // extra.test.js is not in the baseline at all
          }
        }
      }));
      const { rc, json } = runFloor(['--repo-root', fx.repoRoot, '--expect-min', p]);
      expect(rc).toBe(0);
      expect(json.expect_min.ok).toBe(true);
      expect(json.expect_min.suite_diff).toEqual([]);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L5 — a dimension above floor+slack → exit 1, "the pin is stale, not the tree"', () => {
    const fx = buildFixtureRepo({ headFiles: KNOWN_HEAD_FILES, ownGit: true });
    try {
      const p = path.join(fx.repoRoot, 'baseline.json');
      fs.writeFileSync(p, JSON.stringify({
        schema: 'floor-baseline/1',
        sha: 'test-baseline',
        slack: { go_ok_packages: 0, jest_suites: 0, jest_tests: 0 }, // zero slack
        environments: {
          git: {
            go_ok_packages: 0, jest_suites: 0, jest_tests: 0, // observed (1 suite/1 test) exceeds this
            jest_suites_skipped: 0, jest_tests_skipped: 0,
            suites: {}
          }
        }
      }));
      const { rc, json, stderr } = runFloor(['--repo-root', fx.repoRoot, '--expect-min', p]);
      expect(rc).not.toBe(0);
      expect(json.expect_min.ok).toBe(false);
      const jestFail = json.expect_min.dimension_failures.find((f) => f.dimension === 'jest_suites');
      expect(jestFail).toBeDefined();
      expect(stderr).toMatch(/the pin is stale, not the tree/);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });
});

describe('git-gate.js — the detector verdict overrides the filesystem in both directions', () => {
  const ORIG_ENV = process.env.PEER_TEST_GIT_PRESENT;
  afterEach(() => {
    if (ORIG_ENV === undefined) delete process.env.PEER_TEST_GIT_PRESENT;
    else process.env.PEER_TEST_GIT_PRESENT = ORIG_ENV;
  });

  function fakeTest() {
    const calls = [];
    const fn = (name) => calls.push({ mode: 'run', name });
    fn.skip = (name) => calls.push({ mode: 'skip', name });
    fn.calls = calls;
    return fn;
  }

  test('L6(a) — a real .git present, verdict FORCED TO ABSENT → gitTest skips (env wins over a filesystem that says "yes")', () => {
    const fx = buildFixtureRepo({ ownGit: true });
    try {
      process.env.PEER_TEST_GIT_PRESENT = '0';
      const t = fakeTest();
      gitTest(t, fx.repoRoot, 'example', () => {});
      expect(t.calls).toHaveLength(1);
      expect(t.calls[0].mode).toBe('skip');
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L6(b) — no .git of its own, under a foreign ancestor repo, verdict FORCED TO PRESENT → gitTest registers a real test (env wins over a filesystem that says "no")', () => {
    const fx = buildFixtureRepo({ ownGit: false, ancestorGit: 'committed' });
    try {
      process.env.PEER_TEST_GIT_PRESENT = '1';
      const t = fakeTest();
      gitTest(t, fx.repoRoot, 'example', () => {});
      expect(t.calls).toHaveLength(1);
      expect(t.calls[0].mode).toBe('run');
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('L6 vacuity control — with PEER_TEST_GIT_PRESENT unset, hasGit() falls back to the real filesystem/git check, both directions', () => {
    delete process.env.PEER_TEST_GIT_PRESENT;
    const withGit = buildFixtureRepo({ ownGit: true });
    const withoutGit = buildFixtureRepo({ ownGit: false });
    try {
      expect(hasGit(withGit.repoRoot)).toBe(true);
      expect(hasGit(withoutGit.repoRoot)).toBe(false);
    } finally {
      cleanupFixtureRepo(withGit.cleanupRoot);
      cleanupFixtureRepo(withoutGit.cleanupRoot);
    }
  });

  test('an unrecognised PEER_TEST_GIT_PRESENT value throws rather than silently falling back to the filesystem', () => {
    process.env.PEER_TEST_GIT_PRESENT = 'yes';
    expect(() => hasGit(os.tmpdir())).toThrow(/PEER_TEST_GIT_PRESENT/);
  });
});

describe('floor + jest end-to-end — detector verdict propagation', () => {
  const GIT_GATED_PATTERN = 'jest-collection-anchor\\.test\\.js$';

  /** Mirrors floor.sh's own resolve_default_jest_cmd(): this repo's worktrees
   * nest under the real checkout and have no node_modules of their own. */
  function findAncestorNodeModules(startDir) {
    let dir = startDir;
    while (dir && dir !== path.dirname(dir)) {
      const candidate = path.join(dir, 'node_modules');
      if (fs.existsSync(path.join(candidate, '.bin', 'jest'))) return candidate;
      dir = path.dirname(dir);
    }
    throw new Error(`no ancestor node_modules/.bin/jest found walking up from ${startDir}`);
  }

  function buildRealExport({ ancestor } = {}) {
    const repoCwd = process.cwd();
    const realNodeModules = findAncestorNodeModules(repoCwd);
    let ancestorRoot = null;
    let exportDir;
    if (ancestor) {
      ancestorRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-l7-ancestor-'));
      exportDir = path.join(ancestorRoot, 'nested', 'export');
      fs.mkdirSync(exportDir, { recursive: true });
      const agit = (...args) => execFileSync('git', ['-C', ancestorRoot, ...args], { encoding: 'utf8' });
      agit('init', '-q');
      agit('config', 'user.email', 'floor-l7-ancestor@example.invalid');
      agit('config', 'user.name', 'floor l7 ancestor');
      fs.writeFileSync(path.join(ancestorRoot, '.gitignore'), 'nested/\n');
      fs.writeFileSync(path.join(ancestorRoot, 'ancestor-file.txt'), 'ancestor\n');
      agit('add', '-A');
      agit('commit', '-q', '-m', 'ancestor base'); // 'committed' — probe B's real trigger
    } else {
      exportDir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-l7-export-'));
    }

    execFileSync('sh', ['-c', 'git archive HEAD | tar -x -C "$1"', 'sh', exportDir], { cwd: repoCwd });
    fs.symlinkSync(realNodeModules, path.join(exportDir, 'node_modules'));

    return { exportDir, cleanupRoot: ancestorRoot ?? exportDir, ancestorRoot };
  }

  function l7FloorEnvironment(exportDir) {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-l7-env-'));
    const home = path.join(root, 'home');
    const xdgConfig = path.join(root, 'xdg-config');
    const xdgCache = path.join(root, 'xdg-cache');
    const xdgData = path.join(root, 'xdg-data');
    const tmpdir = path.join(root, 'tmp');
    const binDir = path.join(root, 'bin');
    for (const dir of [home, xdgConfig, xdgCache, xdgData, tmpdir, binDir]) {
      fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
      fs.chmodSync(dir, 0o700);
    }

    const auditPath = path.join(root, 'child-env.txt');
    const leakPath = path.join(root, 'leaked-parent-env.txt');
    const codexLogPath = path.join(root, 'codex-invocations.log');
    const codexShim = path.join(binDir, 'codex');
    fs.writeFileSync(codexShim, '#!/bin/sh\nprintf \'%s\\n\' "$*" >> "$FLOOR_L7_CODEX_LOG"\nexit 70\n', { mode: 0o755 });

    // The node directory is needed by Jest's #!/usr/bin/env node launcher;
    // the system paths supply sh, tar, git, and python3. Deliberately do not
    // derive this from process.env.PATH: doing so would re-admit ~/.local/bin
    // and whatever provider binaries the caller happened to expose.
    const pathEntries = [binDir, path.dirname(process.execPath), '/usr/bin', '/bin', '/usr/sbin', '/sbin'];
    const cleanPath = [...new Set(pathEntries)].join(path.delimiter);
    const goTestCommand = [
      'printf \'%s\\n\' "$HOME" "$XDG_CONFIG_HOME" "$XDG_CACHE_HOME" "$XDG_DATA_HOME" "$TMPDIR" "$PATH" > "$FLOOR_L7_ENV_AUDIT"',
      'if [ -n "${PEER_TEST_REQUIRE_FENCE_PROBES+x}" ] || [ -n "${PEER_TEST_CODEX_SANDBOX_PROBES+x}" ]; then printf \'leaked fence-probe environment\\n\' > "$FLOOR_L7_ENV_LEAK"; fi',
      'printf \'%s\\n\' \'{"Action":"pass","Package":"github.com/peerrobots/peerrobots/l7-synthetic"}\''
    ].join('; ');

    return {
      root,
      expectedAudit: [home, xdgConfig, xdgCache, xdgData, tmpdir, cleanPath],
      env: {
        HOME: home,
        XDG_CONFIG_HOME: xdgConfig,
        XDG_CACHE_HOME: xdgCache,
        XDG_DATA_HOME: xdgData,
        TMPDIR: tmpdir,
        PATH: cleanPath,
        FLOOR_GO_BUILD_CMD: ':',
        FLOOR_GO_VET_CMD: ':',
        FLOOR_GO_CROSSBUILD_CMD: ':',
        FLOOR_GO_TEST_CMD: goTestCommand,
        FLOOR_GO_TEST_CASSETTE_CMD: ':',
        FLOOR_JEST_CMD: `${path.join(exportDir, 'node_modules', '.bin', 'jest')} --testPathPattern='${GIT_GATED_PATTERN}'`,
        FLOOR_L7_ENV_AUDIT: auditPath,
        FLOOR_L7_ENV_LEAK: leakPath,
        FLOOR_L7_CODEX_LOG: codexLogPath
      },
      readResult() {
        return {
          audit: fs.readFileSync(auditPath, 'utf8').trimEnd().split('\n'),
          parentEnvLeaked: fs.existsSync(leakPath),
          codexInvoked: fs.existsSync(codexLogPath)
        };
      }
    };
  }

  function runNoGitExport(exportDir) {
    const floorInExport = path.join(exportDir, 'tools', 'floor', 'floor.sh');
    const scoped = l7FloorEnvironment(exportDir);
    try {
      const out = execFileSync(
        floorInExport,
        ['--repo-root', exportDir, '--no-git', '--json'],
        { encoding: 'utf8', env: scoped.env }
      );
      return { json: JSON.parse(out), ...scoped.readResult(), expectedAudit: scoped.expectedAudit };
    } finally {
      fs.rmSync(scoped.root, { recursive: true, force: true });
    }
  }

  gitTest(test, process.cwd(), 'L7 — a no-.git export under a VALID ancestor repo, and the same export under NO ancestor, produce the SAME skip counts and both exit 0', () => {
    const withAncestor = buildRealExport({ ancestor: true });
    const bare = buildRealExport({ ancestor: false });
    const priorRequireFenceProbes = process.env.PEER_TEST_REQUIRE_FENCE_PROBES;
    process.env.PEER_TEST_REQUIRE_FENCE_PROBES = 'poisoned-by-L7-parent';
    try {
      const a = runNoGitExport(withAncestor.exportDir);
      const b = runNoGitExport(bare.exportDir);

      for (const result of [a, b]) {
        const [home, xdgConfig, xdgCache, xdgData, phaseTmpdir, cleanPath] = result.audit;
        expect([home, xdgConfig, xdgCache, xdgData, cleanPath]).toEqual(
          [0, 1, 2, 3, 5].map((i) => result.expectedAudit[i]));
        expect(phaseTmpdir).toMatch(/[\\/]f\.[^\\/]+[\\/]t$/);
        expect(phaseTmpdir).not.toBe(result.expectedAudit[4]);
        expect(result.parentEnvLeaked).toBe(false);
        expect(result.codexInvoked).toBe(false);
        expect(result.audit[5].split(path.delimiter)).not.toContain(path.join(os.homedir(), '.local', 'bin'));
      }

      expect(a.json.ok).toBe(true);
      expect(b.json.ok).toBe(true);
      expect(a.json.synthetic).toBe(true);
      expect(b.json.synthetic).toBe(true);

      expect(a.json.counts.jest_suites_skipped).toBe(b.json.counts.jest_suites_skipped);
      expect(a.json.counts.jest_tests_skipped).toBe(b.json.counts.jest_tests_skipped);

      expect(a.json.counts.jest_suites_skipped + a.json.counts.jest_tests_skipped).toBeGreaterThan(0);
    } finally {
      if (priorRequireFenceProbes === undefined) {
        delete process.env.PEER_TEST_REQUIRE_FENCE_PROBES;
      } else {
        process.env.PEER_TEST_REQUIRE_FENCE_PROBES = priorRequireFenceProbes;
      }
      cleanupFixtureRepo(withAncestor.cleanupRoot);
      cleanupFixtureRepo(bare.cleanupRoot);
    }
  }, 120000);
});

describe('floor-nogit.test.js is itself well-behaved inside the real no-git export (self-check)', () => {
  test('this file adds exactly one gitTest-gated test (L7) — everything else here must survive the real no-git gate unconditionally', () => {
    const src = fs.readFileSync(path.resolve(process.cwd(), 'tests/unit/floor-nogit.test.js'), 'utf8');
    const gitTestRegistrations = (src.match(/\bgitTest\(test,/g) || []).length;
    expect(gitTestRegistrations).toBe(1);
  });
});

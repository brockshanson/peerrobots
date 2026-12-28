/**
 * By design, every test here runs floor.sh against a throwaway
 * FIXTURE repo (build-fixture-repo.js), never the real checkout — with one
 * exception: O10 uses FLOOR_GO_TEST_CMD to feed
 * canned `go test -json` events (disclosed synthetic, stamped synthetic:true),
 * because the property under test ("a build/vet failure inside `go test`
 * itself is never excusable") is about the MATCHER's rule, not about
 * reproducing a real Go compile error under `go vet` (which would trip
 * floor.sh's pre-existing, undeferred go_vet hard-fail before the blocked-set
 * mechanism is ever reached).
 */
import { describe, expect, test } from '@jest/globals';
import { execFileSync } from 'child_process';
import fs from 'fs';
import path from 'path';
import { buildFixtureRepo, cleanupFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';
import { pathWithStubCodex } from '../fixtures/floor/stub-codex.js';

const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');

function runFloor(repoRoot, args = [], env = {}) {
  try {
    const out = execFileSync(floorSh, ['--repo-root', repoRoot, '--json', ...args], {
      encoding: 'utf8',
      env: { ...process.env, PATH: pathWithStubCodex(), ...env },
    });
    return { rc: 0, json: JSON.parse(out), stderr: '' };
  } catch (e) {
    let json = null;
    try {
      json = JSON.parse(e.stdout);
    } catch {
    }
    return { rc: e.status, json, stderr: e.stderr ? e.stderr.toString() : '' };
  }
}

function readJSON(p) {
  return JSON.parse(fs.readFileSync(p, 'utf8'));
}

function writeJSON(p, obj) {
  fs.writeFileSync(p, JSON.stringify(obj, null, 2));
}

function emitScaffold(repoRoot, outPath) {
  runFloor(repoRoot, ['--emit-blocked', outPath]); // rc is not 0 when jest raw-fails; scaffold is still written.
  return readJSON(outPath);
}

function emitManifest(repoRoot, outPath) {
  runFloor(repoRoot, ['--emit-manifest', outPath]);
  return readJSON(outPath);
}

function fillCauses(manifest, cause) {
  for (const e of manifest.entries) e.cause = cause;
  return manifest;
}

describe('O1 — positive control', () => {
  test('O1 — a declared failing assertion is excused, reconciled counts equal canonical', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/green.test.js': "test('green passes', () => { expect(1).toBe(1); });\n",
        'tests/unit/mixed.test.js':
          "test('a passes', () => { expect(1).toBe(1); });\ntest('b fails', () => { expect(2).toBe(1); });\n",
      },
    });

    const scaffoldPath = path.join(repoRoot, 'scaffold.json');
    const declared = emitScaffold(repoRoot, scaffoldPath);
    expect(declared.entries).toHaveLength(1);
    expect(declared.entries[0]).toMatchObject({
      toolchain: 'jest',
      suite: 'tests/unit/mixed.test.js',
      tests: ['b fails'],
    });
    fillCauses(declared, 'known flaky assertion, tracked in ABC-1');
    writeJSON(scaffoldPath, declared);

    const rawManifestPath = path.join(repoRoot, 'raw-manifest.json');
    const raw = emitManifest(repoRoot, rawManifestPath);
    const canonical = JSON.parse(JSON.stringify(raw));
    canonical.jest_tests += 1;
    canonical.jest_suites += 1;
    canonical.suites['tests/unit/mixed.test.js'] += 1;
    const canonicalPath = path.join(repoRoot, 'canonical.json');
    writeJSON(canonicalPath, canonical);

    const { rc, json } = runFloor(repoRoot, [
      '--expect', canonicalPath,
      '--expect-blocked', scaffoldPath,
      '--base', baseSha,
    ]);

    expect(rc).toBe(0);
    expect(json.ok).toBe(true);
    expect(json.fence.entries).toEqual([
      { toolchain: 'jest', suite: 'tests/unit/mixed.test.js', test: 'b fails' },
    ]);
    expect(json.fence.unexcused).toEqual([]);
    expect(json.expect.ok).toBe(true);

    cleanupFixtureRepo(repoRoot);
  });
});

describe('O2 — a failure OUTSIDE the set is still a failure (brief oracle (a))', () => {
  test('O2 — an undeclared failing test is named as unexcused and fails the run', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/green.test.js': "test('green passes', () => { expect(1).toBe(1); });\n",
        'tests/unit/mixed.test.js':
          "test('b fails', () => { expect(2).toBe(1); });\ntest('c fails', () => { expect(3).toBe(1); });\n",
      },
    });

    const scaffoldPath = path.join(repoRoot, 'scaffold.json');
    const declared = emitScaffold(repoRoot, scaffoldPath);
    expect(declared.entries).toHaveLength(1);
    expect(declared.entries[0].tests.sort()).toEqual(['b fails', 'c fails']);
    declared.entries[0].tests = ['b fails'];
    fillCauses(declared, 'declaring only b, c is left undeclared on purpose (O2)');
    writeJSON(scaffoldPath, declared);

    const rawManifestPath = path.join(repoRoot, 'raw-manifest.json');
    const raw = emitManifest(repoRoot, rawManifestPath);
    writeJSON(path.join(repoRoot, 'canonical.json'), raw); // isolate the assertion to reconcile, not --expect

    const { rc, json, stderr } = runFloor(repoRoot, [
      '--expect', path.join(repoRoot, 'canonical.json'),
      '--expect-blocked', scaffoldPath,
      '--base', baseSha,
    ]);

    expect(rc).toBe(1);
    expect(json.ok).toBe(false);
    expect(json.fence.entries).toEqual([
      { toolchain: 'jest', suite: 'tests/unit/mixed.test.js', test: 'b fails' },
    ]);
    expect(json.fence.unexcused).toEqual([
      { toolchain: 'jest', suite: 'tests/unit/mixed.test.js', test: 'c fails' },
    ]);
    expect(stderr).toContain('jest test: tests/unit/mixed.test.js :: c fails');
    expect(stderr).not.toContain('UNEXCUSED (not in the declared set): jest test: tests/unit/mixed.test.js :: b fails');

    cleanupFixtureRepo(repoRoot);
  });
});

describe('O3 — the relaxation is opt-in, and comes from the flag, not the environment', () => {
  test('O3 — the exact same red fixture, run without --expect-blocked, is ordinary red', () => {
    const { repoRoot } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/green.test.js': "test('green passes', () => { expect(1).toBe(1); });\n",
        'tests/unit/mixed.test.js':
          "test('b fails', () => { expect(2).toBe(1); });\ntest('c fails', () => { expect(3).toBe(1); });\n",
      },
    });

    const { rc, json } = runFloor(repoRoot, [], { CODEX_SANDBOX: '1' });

    expect(rc).toBe(1);
    expect(json.ok).toBe(false);
    expect(json.fence).toBeNull();

    cleanupFixtureRepo(repoRoot);
  });
});

describe('O4 — a declared test that passes fails the run (anti-padding)', () => {
  test('O4 — a recovered declared entry fails closed, and --allow-blocked-recovered grants no free credit', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/ok.test.js': "test('ok', () => { expect(1).toBe(1); });\n",
      },
    });

    const canonicalPath = path.join(repoRoot, 'canonical.json');
    const canonical = emitManifest(repoRoot, canonicalPath); // real, clean state — this IS the canonical.

    const declaredPath = path.join(repoRoot, 'declared.json');
    const declared = {
      schema: 'floor-blocked/1',
      seat: 'test',
      emitted_from: { sha: baseSha, platform: canonical.platform || process.platform },
      entries: [
        {
          toolchain: 'jest',
          suite: 'tests/unit/ok.test.js',
          tests: ['ok'],
          cause: 'declared, but this test does not actually fail — O4 recovered case',
        },
      ],
    };
    writeJSON(declaredPath, declared);

    const without = runFloor(repoRoot, [
      '--expect', canonicalPath,
      '--expect-blocked', declaredPath,
      '--base', baseSha,
    ]);
    expect(without.rc).toBe(1);
    expect(without.json.ok).toBe(false);
    expect(without.json.fence.entries).toEqual([]);
    expect(without.json.fence.recovered).toEqual([
      { toolchain: 'jest', suite: 'tests/unit/ok.test.js', test: 'ok' },
    ]);
    expect(without.json.fence.allow_blocked_recovered).toBe(false);

    const withAllow = runFloor(repoRoot, [
      '--expect', canonicalPath,
      '--expect-blocked', declaredPath,
      '--base', baseSha,
      '--allow-blocked-recovered',
    ]);
    expect(withAllow.rc).toBe(0);
    expect(withAllow.json.ok).toBe(true);
    expect(withAllow.json.fence.recovered).toEqual([
      { toolchain: 'jest', suite: 'tests/unit/ok.test.js', test: 'ok' },
    ]);
    expect(withAllow.json.fence.allow_blocked_recovered).toBe(true);
    expect(withAllow.json.expect.ok).toBe(true);
    expect(withAllow.json.expect.dimension_failures).toEqual([]);
    expect(withAllow.json.expect.suite_diff).toEqual([]);

    cleanupFixtureRepo(repoRoot);
  });
});

describe('O5 — a set may not excuse a test the lane itself added (brief oracle (c))', () => {
  test('O5a — declaring the lane\'s own new failing test is refused, naming the file and --base', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: { 'tests/unit/green.test.js': "test('green passes', () => { expect(1).toBe(1); });\n" },
      headFiles: { 'tests/unit/new.test.js': "test('new fails', () => { expect(1).toBe(2); });\n" },
    });

    const declaredPath = path.join(repoRoot, 'declared.json');
    writeJSON(declaredPath, {
      schema: 'floor-blocked/1',
      seat: 'test',
      emitted_from: { sha: baseSha, platform: process.platform },
      entries: [
        {
          toolchain: 'jest',
          suite: 'tests/unit/new.test.js',
          tests: ['new fails'],
          cause: 'attempting to launder my own new failing test (O5a)',
        },
      ],
    });
    const canonicalPath = path.join(repoRoot, 'canonical.json');
    emitManifest(repoRoot, canonicalPath); // content unused — refusal happens first.

    const { rc, json, stderr } = runFloor(repoRoot, [
      '--expect', canonicalPath,
      '--expect-blocked', declaredPath,
      '--base', baseSha,
    ]);

    expect(rc).toBe(2);
    expect(json).toBeNull(); // a refusal prints no JSON on stdout.
    expect(stderr).toContain('tests/unit/new.test.js');
    expect(stderr).toContain(`--base (${baseSha})`);
    expect(stderr).toContain("may not excuse the lane's own work");

    cleanupFixtureRepo(repoRoot);
  });

  test('O5b — the same lane-added failing test, NOT declared, is ordinary red (not a refusal)', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: { 'tests/unit/green.test.js': "test('green passes', () => { expect(1).toBe(1); });\n" },
      headFiles: { 'tests/unit/new.test.js': "test('new fails', () => { expect(1).toBe(2); });\n" },
    });

    const declaredPath = path.join(repoRoot, 'declared.json');
    writeJSON(declaredPath, {
      schema: 'floor-blocked/1',
      seat: 'test',
      emitted_from: { sha: baseSha, platform: process.platform },
      entries: [], // nothing declared at all
    });
    const canonicalPath = path.join(repoRoot, 'canonical.json');
    emitManifest(repoRoot, canonicalPath);

    const { rc, json } = runFloor(repoRoot, [
      '--expect', canonicalPath,
      '--expect-blocked', declaredPath,
      '--base', baseSha,
    ]);

    expect(rc).toBe(1); // NOT 2 — refusal is about excusing, not about the diff.
    expect(json.ok).toBe(false);
    expect(json.fence.unexcused).toEqual([
      { toolchain: 'jest', suite: 'tests/unit/new.test.js', test: 'new fails' },
    ]);

    cleanupFixtureRepo(repoRoot);
  });
});

describe('O6 — a blocked set with nothing to reconcile against is refused', () => {
  test('O6a — --expect-blocked without --expect is refused, naming --emit-manifest', () => {
    const { repoRoot } = buildFixtureRepo({});
    const { rc, stderr } = runFloor(repoRoot, ['--expect-blocked', path.join(repoRoot, 'whatever.json')]);
    expect(rc).toBe(2);
    expect(stderr).toContain('--expect-blocked requires --expect');
    expect(stderr).toContain('--emit-manifest');
    cleanupFixtureRepo(repoRoot);
  });

  test('O6b — --expect-blocked without --base is refused', () => {
    const { repoRoot } = buildFixtureRepo({});
    const manifestPath = path.join(repoRoot, 'manifest.json');
    emitManifest(repoRoot, manifestPath);
    const { rc, stderr } = runFloor(repoRoot, [
      '--expect', manifestPath,
      '--expect-blocked', path.join(repoRoot, 'whatever.json'),
    ]);
    expect(rc).toBe(2);
    expect(stderr).toContain('--expect-blocked requires --base');
    cleanupFixtureRepo(repoRoot);
  });
});

describe('O7 — manifest hygiene, both directions', () => {
  function buildValidO1Fixture() {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/green.test.js': "test('green passes', () => { expect(1).toBe(1); });\n",
        'tests/unit/mixed.test.js':
          "test('a passes', () => { expect(1).toBe(1); });\ntest('b fails', () => { expect(2).toBe(1); });\n",
      },
    });
    const scaffoldPath = path.join(repoRoot, 'scaffold.json');
    const declared = emitScaffold(repoRoot, scaffoldPath);
    fillCauses(declared, 'known flaky assertion (O7)');
    writeJSON(scaffoldPath, declared);

    const rawManifestPath = path.join(repoRoot, 'raw-manifest.json');
    const raw = emitManifest(repoRoot, rawManifestPath);
    const canonical = JSON.parse(JSON.stringify(raw));
    canonical.jest_tests += 1;
    canonical.jest_suites += 1;
    canonical.suites['tests/unit/mixed.test.js'] += 1;
    const canonicalPath = path.join(repoRoot, 'canonical.json');
    writeJSON(canonicalPath, canonical);

    return { repoRoot, baseSha, declared, scaffoldPath, canonicalPath };
  }

  test('O7 — empty cause, unknown key, and unknown schema are all refused; the valid manifest is not', () => {
    const { repoRoot, baseSha, declared, scaffoldPath, canonicalPath } = buildValidO1Fixture();

    const runWith = (mutate, label) => {
      const clone = JSON.parse(JSON.stringify(declared));
      mutate(clone);
      const p = path.join(repoRoot, `mutant-${label}.json`);
      writeJSON(p, clone);
      return runFloor(repoRoot, ['--expect', canonicalPath, '--expect-blocked', p, '--base', baseSha]);
    };

    const emptyCause = runWith((m) => { m.entries[0].cause = ''; }, 'empty-cause');
    expect(emptyCause.rc).toBe(2);
    expect(emptyCause.stderr).toContain('cause is empty or missing');

    const missingCause = runWith((m) => { delete m.entries[0].cause; }, 'missing-cause');
    expect(missingCause.rc).toBe(2);
    expect(missingCause.stderr).toContain('cause is empty or missing');

    const unknownKey = runWith((m) => { m.entries[0].not_a_real_field = 'x'; }, 'unknown-key');
    expect(unknownKey.rc).toBe(2);
    expect(unknownKey.stderr).toContain('unknown key');

    const unknownSchema = runWith((m) => { m.schema = 'floor-blocked/2'; }, 'unknown-schema');
    expect(unknownSchema.rc).toBe(2);
    expect(unknownSchema.stderr).toContain('unknown schema');

    const valid = runFloor(repoRoot, ['--expect', canonicalPath, '--expect-blocked', scaffoldPath, '--base', baseSha]);
    expect(valid.rc).toBe(0);
    expect(valid.json.ok).toBe(true);

    cleanupFixtureRepo(repoRoot);
  });
});

describe('O8 — provenance binds the manifest to the base', () => {
  test('O8 — a manifest emitted AFTER --base is refused; the same manifest emitted at/before --base succeeds', () => {
    const { repoRoot, baseSha, headSha } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/green.test.js': "test('green passes', () => { expect(1).toBe(1); });\n",
        'tests/unit/mixed.test.js':
          "test('a passes', () => { expect(1).toBe(1); });\ntest('b fails', () => { expect(2).toBe(1); });\n",
      },
      headFiles: { 'tests/unit/harmless.test.js': "test('harmless passes', () => { expect(1).toBe(1); });\n" },
    });

    const scaffoldPath = path.join(repoRoot, 'scaffold.json');
    const declared = emitScaffold(repoRoot, scaffoldPath);
    expect(declared.entries).toEqual([
      { toolchain: 'jest', suite: 'tests/unit/mixed.test.js', tests: ['b fails'], cause: '' },
    ]);
    fillCauses(declared, 'known flaky assertion (O8)');

    const negative = JSON.parse(JSON.stringify(declared));
    negative.emitted_from.sha = headSha;
    const negativePath = path.join(repoRoot, 'negative.json');
    writeJSON(negativePath, negative);
    const canonicalStub = path.join(repoRoot, 'canonical-stub.json');
    emitManifest(repoRoot, canonicalStub);

    const bad = runFloor(repoRoot, ['--expect', canonicalStub, '--expect-blocked', negativePath, '--base', baseSha]);
    expect(bad.rc).toBe(2);
    expect(bad.stderr).toContain('is not an ancestor of --base');

    const positive = JSON.parse(JSON.stringify(declared));
    positive.emitted_from.sha = baseSha;
    const positivePath = path.join(repoRoot, 'positive.json');
    writeJSON(positivePath, positive);

    const rawManifestPath = path.join(repoRoot, 'raw-manifest.json');
    const raw = emitManifest(repoRoot, rawManifestPath);
    const canonical = JSON.parse(JSON.stringify(raw));
    canonical.jest_tests += 1;
    canonical.jest_suites += 1;
    canonical.suites['tests/unit/mixed.test.js'] += 1;
    const canonicalPath = path.join(repoRoot, 'canonical.json');
    writeJSON(canonicalPath, canonical);

    const good = runFloor(repoRoot, ['--expect', canonicalPath, '--expect-blocked', positivePath, '--base', headSha]);
    expect(good.rc).toBe(0);
    expect(good.json.ok).toBe(true);

    cleanupFixtureRepo(repoRoot);
  });
});

describe('O9 — the arithmetic closes, and cannot be forged', () => {
  test('O9a — suite_fails_to_run credits back exactly the canonical count, not a hardcoded 1', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/green.test.js': "test('green passes', () => { expect(1).toBe(1); });\n",
        'tests/unit/broken.test.js':
          "require('nonexistent-xyz-o9a');\ntest('x', () => { expect(1).toBe(1); });\ntest('y', () => { expect(1).toBe(1); });\n",
      },
    });

    const scaffoldPath = path.join(repoRoot, 'scaffold.json');
    const declared = emitScaffold(repoRoot, scaffoldPath);
    expect(declared.entries).toEqual([
      { toolchain: 'jest', suite: 'tests/unit/broken.test.js', suite_fails_to_run: true, cause: '' },
    ]);
    fillCauses(declared, 'suite fails to collect — missing dependency (O9a)');
    writeJSON(scaffoldPath, declared);

    const rawManifestPath = path.join(repoRoot, 'raw-manifest.json');
    const raw = emitManifest(repoRoot, rawManifestPath);
    const canonical = JSON.parse(JSON.stringify(raw));
    canonical.suites['tests/unit/broken.test.js'] = 2;
    canonical.jest_tests += 2;
    canonical.jest_suites += 1;
    const canonicalPath = path.join(repoRoot, 'canonical.json');
    writeJSON(canonicalPath, canonical);

    const { rc, json } = runFloor(repoRoot, [
      '--expect', canonicalPath,
      '--expect-blocked', scaffoldPath,
      '--base', baseSha,
    ]);

    expect(rc).toBe(0);
    expect(json.ok).toBe(true);
    expect(json.fence.entries).toEqual([
      { toolchain: 'jest', suite: 'tests/unit/broken.test.js', suite_fails_to_run: true },
    ]);
    expect(json.expect.ok).toBe(true); // reconciled counts == canonical, exactly.

    cleanupFixtureRepo(repoRoot);
  });

  test('O9b — crediting a suite absent from the canonical manifest is refused', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/green.test.js': "test('green passes', () => { expect(1).toBe(1); });\n",
        'tests/unit/broken.test.js': "require('nonexistent-xyz-o9b');\ntest('x', () => { expect(1).toBe(1); });\n",
      },
    });

    const scaffoldPath = path.join(repoRoot, 'scaffold.json');
    const declared = emitScaffold(repoRoot, scaffoldPath);
    fillCauses(declared, 'suite fails to collect (O9b)');
    writeJSON(scaffoldPath, declared);

    const rawManifestPath = path.join(repoRoot, 'raw-manifest.json');
    const raw = emitManifest(repoRoot, rawManifestPath);
    const canonical = JSON.parse(JSON.stringify(raw));
    delete canonical.suites['tests/unit/broken.test.js']; // absent from canonical, on purpose.
    const canonicalPath = path.join(repoRoot, 'canonical.json');
    writeJSON(canonicalPath, canonical);

    const { rc, stderr } = runFloor(repoRoot, [
      '--expect', canonicalPath,
      '--expect-blocked', scaffoldPath,
      '--base', baseSha,
    ]);

    expect(rc).toBe(2);
    expect(stderr).toContain('absent from the canonical');

    cleanupFixtureRepo(repoRoot);
  });

  test('O9c — the right COUNT of declared tests but the wrong NAMES is still ordinary red (identity, not arity)', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/broken2.test.js':
          "test('p fails', () => { expect(1).toBe(2); });\ntest('q fails', () => { expect(1).toBe(2); });\n",
      },
    });

    const declaredPath = path.join(repoRoot, 'declared.json');
    writeJSON(declaredPath, {
      schema: 'floor-blocked/1',
      seat: 'test',
      emitted_from: { sha: baseSha, platform: process.platform },
      entries: [
        {
          toolchain: 'jest',
          suite: 'tests/unit/broken2.test.js',
          tests: ['p WRONG', 'q WRONG'],
          cause: 'wrong names, right count (O9c)',
        },
      ],
    });
    const canonicalPath = path.join(repoRoot, 'canonical.json');
    emitManifest(repoRoot, canonicalPath);

    const { rc, json } = runFloor(repoRoot, [
      '--expect', canonicalPath,
      '--expect-blocked', declaredPath,
      '--base', baseSha,
    ]);

    expect(rc).toBe(1); // ordinary gate failure, not a refusal — arity alone never satisfies this.
    expect(json.ok).toBe(false);
    const unexcusedTests = json.fence.unexcused.map((i) => i.test).sort();
    expect(unexcusedTests).toEqual(['p fails', 'q fails']);
    const recoveredTests = json.fence.recovered.map((i) => i.test).sort();
    expect(recoveredTests).toEqual(['p WRONG', 'q WRONG']);

    cleanupFixtureRepo(repoRoot);
  });
});

describe('O10 — Go matcher, disclosed synthetic', () => {
  const GO_MOD_FILES = {
    'go.mod': 'module floorfixture\n\ngo 1.21\n',
    'lib.go': 'package floorfixture\n\nfunc Noop() {}\n',
  };

  function cannedGoTestCmd(lines) {
    const quoted = lines.map((l) => `'${l.replace(/'/g, "'\\''")}'`).join(' ');
    return `printf '%s\\n' ${quoted}; exit 1`;
  }

  test('O10a — a package whose every failing test is declared counts as ok (this run stamps synthetic:true)', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        ...GO_MOD_FILES,
        'tests/unit/ok.test.js': "test('ok', () => { expect(1).toBe(1); });\n",
      },
    });

    const declaredPath = path.join(repoRoot, 'declared.json');
    writeJSON(declaredPath, {
      schema: 'floor-blocked/1',
      seat: 'test',
      emitted_from: { sha: baseSha, platform: process.platform },
      entries: [
        {
          toolchain: 'go',
          package: 'pkgA',
          tests: ['TestExcused'],
          cause: 'known flaky Go test, declared (O10a)',
        },
      ],
    });
    const canonicalPath = path.join(repoRoot, 'canonical.json');
    writeJSON(canonicalPath, {
      go_ok_packages: 1, // pkgA WOULD have counted as ok had its declared test not failed.
      jest_suites: 1,
      jest_tests: 1,
      jest_suites_skipped: 0,
      jest_tests_skipped: 0,
      suites: { 'tests/unit/ok.test.js': 1 },
    });

    const goTestCmd = cannedGoTestCmd([
      '{"Action":"start","Package":"pkgA"}',
      '{"Action":"run","Package":"pkgA","Test":"TestExcused"}',
      '{"Action":"fail","Package":"pkgA","Test":"TestExcused","Elapsed":0}',
      '{"Action":"fail","Package":"pkgA"}',
    ]);

    const { rc, json } = runFloor(
      repoRoot,
      ['--expect', canonicalPath, '--expect-blocked', declaredPath, '--base', baseSha],
      { FLOOR_GO_TEST_CMD: goTestCmd },
    );

    expect(json.synthetic).toBe(true);
    expect(rc).toBe(0);
    expect(json.ok).toBe(true);
    expect(json.fence.entries).toEqual([{ toolchain: 'go', package: 'pkgA', test: 'TestExcused' }]);
    expect(json.fence.unexcused).toEqual([]);

    cleanupFixtureRepo(repoRoot);
  });

  test('O10b — a build/vet failure inside go test is never excusable, even if declared (synthetic:true)', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        ...GO_MOD_FILES,
        'tests/unit/ok.test.js': "test('ok', () => { expect(1).toBe(1); });\n",
      },
    });

    const declaredPath = path.join(repoRoot, 'declared.json');
    writeJSON(declaredPath, {
      schema: 'floor-blocked/1',
      seat: 'test',
      emitted_from: { sha: baseSha, platform: process.platform },
      entries: [
        {
          toolchain: 'go',
          package: 'pkgA',
          tests: ['TestExcused'],
          cause: 'known flaky Go test, declared (O10b)',
        },
        {
          toolchain: 'go',
          package: 'pkgB',
          tests: [''],
          cause: 'attempting to launder a build failure — should never work (O10b)',
        },
      ],
    });
    const canonicalPath = path.join(repoRoot, 'canonical.json');
    writeJSON(canonicalPath, {
      go_ok_packages: 2,
      jest_suites: 1,
      jest_tests: 1,
      jest_suites_skipped: 0,
      jest_tests_skipped: 0,
      suites: { 'tests/unit/ok.test.js': 1 },
    });

    const goTestCmd = cannedGoTestCmd([
      '{"Action":"start","Package":"pkgA"}',
      '{"Action":"run","Package":"pkgA","Test":"TestExcused"}',
      '{"Action":"fail","Package":"pkgA","Test":"TestExcused","Elapsed":0}',
      '{"Action":"fail","Package":"pkgA"}',
      '{"ImportPath":"pkgB","Action":"build-output","Output":"pkgB/broken.go:1: synthetic compile error"}',
      '{"ImportPath":"pkgB","Action":"build-fail"}',
    ]);

    const { rc, json } = runFloor(
      repoRoot,
      ['--expect', canonicalPath, '--expect-blocked', declaredPath, '--base', baseSha],
      { FLOOR_GO_TEST_CMD: goTestCmd },
    );

    expect(json.synthetic).toBe(true);
    expect(rc).toBe(1); // exit 1 regardless of the manifest declaring pkgB.
    expect(json.ok).toBe(false);
    expect(json.fence.entries).toEqual([{ toolchain: 'go', package: 'pkgA', test: 'TestExcused' }]);
    expect(json.fence.unexcused).toEqual([{ toolchain: 'go', package: 'pkgB', build_failure: true }]);

    cleanupFixtureRepo(repoRoot);
  });
});

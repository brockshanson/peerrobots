import { afterAll, beforeAll, describe, expect, test } from '@jest/globals';
import { execFileSync, spawnSync } from 'child_process';
import crypto from 'crypto';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { buildFixtureRepo, cleanupFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';
import { sweepLaneCertifyTemps } from '../fixtures/floor/lane-certify-sweep.js';
import { hasGit } from './helpers/git-gate.js';

const describeGit = hasGit(process.cwd()) || process.env.PEER_TEST_REQUIRE_GIT === '1' ? describe : describe.skip;

const protect = path.resolve(process.cwd(), 'tools/floor/protect.py');
const protectAst = path.resolve(process.cwd(), 'tools/floor/protect_ast.go');
const receiptParser = path.resolve(process.cwd(), 'tools/floor/lane_certify_receipt.py');
const scratch = fs.mkdtempSync(path.join(os.tmpdir(), 'lane-certify-guards-'));
const goScratch = path.join(scratch, 'go');
const baseTest = `package guard

import "testing"

func TestProtectedSecretGuard(t *testing.T) {
	if Value() != 1 {
		t.Fatal("secret guard failed")
	}
}
`;
const baseComment = '// Keys must never cross the seat boundary.';
let baseHash;

function toolEnv() {
  return {
    ...process.env,
    GOCACHE: path.join(goScratch, 'cache'),
    GOTMPDIR: path.join(goScratch, 'tmp'),
    TMPDIR: path.join(goScratch, 'tmp'),
    GOTOOLCHAIN: 'local',
  };
}

function hashTest(source) {
  return crypto.createHash('sha256').update(execFileSync(
    'go',
    ['run', protectAst, '--', '-', 'TestProtectedSecretGuard'],
    { cwd: path.dirname(protectAst), env: toolEnv(), input: source },
  )).digest('hex');
}

function testManifest(hash) {
  return JSON.stringify({
    schema: 'peerrobots/protected-tests/v1',
    tests: [{
      file: 'guard/guard_test.go',
      name: 'TestProtectedSecretGuard',
      sha256: hash,
      reason: 'fixture secret guard must remain intact',
    }],
  }, null, 2);
}

function emptyOverrides() {
  return JSON.stringify({ schema: 'peerrobots/protected-overrides/v2', overrides: [] }, null, 2);
}

function guardFixture({ candidateTest = baseTest, candidateHash = baseHash, candidateComment = baseComment } = {}) {
  return buildFixtureRepo({
    baseFiles: {
      'go.mod': 'module lanecertifyfixture\n\ngo 1.21\n',
      'guard/guard.go': 'package guard\n\nfunc Value() int { return 1 }\n',
      'guard/guard_test.go': baseTest,
      'guard/secrets.go': `package guard\n\n${baseComment}\nconst fixtureSecretBoundary = true\n`,
      'tools/floor/protected-tests.json': testManifest(baseHash),
      'tools/floor/protected-overrides.json': emptyOverrides(),
      'tools/floor/protected-comments.json': JSON.stringify({
        schema: 'peerrobots/protected-comments/v1',
        files: [{ pattern: 'guard/secrets.go', reason: 'fixture safety comment' }],
      }, null, 2),
    },
    headFiles: {
      'README.md': 'candidate\n',
      'guard/guard_test.go': candidateTest,
      'guard/secrets.go': `package guard\n\n${candidateComment}\nconst fixtureSecretBoundary = true\n`,
      'tools/floor/protected-tests.json': testManifest(candidateHash),
    },
  });
}

function fixtureHead(fixture) {
  return execFileSync('git', ['-C', fixture.repoRoot, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim();
}

function runProtect(args, root) {
  const result = spawnSync('python3', ['-I', protect, ...args, root], { encoding: 'utf8', env: toolEnv() });
  return { result, receipt: JSON.parse(result.stdout) };
}

function testOverride(fixture, candidateHash, extra = {}) {
  const overridePath = path.join(scratch, `override-${path.basename(fixture.cleanupRoot)}.json`);
  fs.writeFileSync(overridePath, JSON.stringify({
    schema: 'peerrobots/protected-overrides/v2',
    overrides: [{
      kind: 'test',
      file: 'guard/guard_test.go',
      name: 'TestProtectedSecretGuard',
      reason: 'fixture owner approved this exact candidate change',
      owner_ruling: 'message-id: guard-unit-1234',
      candidate_base: fixture.baseSha,
      from_sha256: baseHash,
      to_sha256: candidateHash,
      expires: '2099-12-31',
      ...extra,
    }],
  }, null, 2));
  return overridePath;
}

function commentOverride(fixture) {
  const overridePath = path.join(scratch, `comment-override-${path.basename(fixture.cleanupRoot)}.json`);
  fs.writeFileSync(overridePath, JSON.stringify({
    schema: 'peerrobots/protected-overrides/v2',
    overrides: [{
      kind: 'comment',
      file: 'guard/secrets.go',
      reason: 'fixture owner approved this exact safety-comment revision',
      owner_ruling: 'message-id: guard-unit-1234',
      candidate_base: fixture.baseSha,
      from_sha256: crypto.createHash('sha256').update(baseComment).digest('hex'),
      expires: '2099-12-31',
    }],
  }, null, 2));
  return overridePath;
}

function dispose(fixture, extra = []) {
  cleanupFixtureRepo(fixture.cleanupRoot);
  for (const file of extra) fs.rmSync(file, { force: true });
}

beforeAll(() => {
  const result = sweepLaneCertifyTemps();
  if (result.status !== 0) {
    throw new Error(`lane-certify stale-root sweep failed: ${result.stderr}`);
  }
  fs.mkdirSync(path.join(goScratch, 'cache'), { recursive: true });
  fs.mkdirSync(path.join(goScratch, 'tmp'), { recursive: true });
  baseHash = hashTest(baseTest);
});

afterAll(() => fs.rmSync(scratch, { recursive: true, force: true }));

describeGit('lane certification guard units', () => {
  test('removes only stale lane temporary roots before setting up fixtures', () => {
    const stale = path.join(scratch, 'lane-certify-test-stale-sweep');
    const fresh = path.join(scratch, 'peer-lane-certify.fresh-sweep');
    const unrelated = path.join(scratch, 'not-a-lane-root');
    for (const dir of [stale, fresh, unrelated]) fs.mkdirSync(dir);
    const old = new Date(Date.now() - (121 * 60 * 1000));
    fs.utimesSync(stale, old, old);

    const result = sweepLaneCertifyTemps({ tmpdir: scratch });

    expect(result.status).toBe(0);
    expect(result.stderr).toContain(`removed stale temporary directory ${stale}`);
    expect(fs.existsSync(stale)).toBe(false);
    expect(fs.existsSync(fresh)).toBe(true);
    expect(fs.existsSync(unrelated)).toBe(true);
  });

  test('refuses a changed protected test even when its candidate manifest hash is updated', () => {
    const changed = baseTest.replace('\t}\n}\n', '\t}\n\tt.Log("changed")\n}\n');
    const fixture = guardFixture({ candidateTest: changed, candidateHash: hashTest(changed) });
    try {
      const { result, receipt } = runProtect(['verify', '--base', fixture.baseSha], fixture.repoRoot);
      expect(result.status).toBe(1);
      expect(receipt.errors).toContain('protected test body changed without override: guard/guard_test.go:TestProtectedSecretGuard');
    } finally {
      dispose(fixture);
    }
  });

  test('reports a changed assertion through the assertion report CLI', () => {
    const fixture = buildFixtureRepo({
      baseFiles: { 'tests/unit/guard.test.js': 'test("guard", () => { expect(true).toBe(true); });\n' },
      headFiles: { 'tests/unit/guard.test.js': 'test("guard", () => { expect(true).toBe(false); });\n' },
    });
    try {
      const { result, receipt } = runProtect(['assertions', '--base', fixture.baseSha, '--candidate', fixtureHead(fixture)], fixture.repoRoot);
      expect(result.status).toBe(0);
      expect(receipt.changes).toEqual(expect.arrayContaining([
        expect.objectContaining({ file: 'tests/unit/guard.test.js', change: 'removed', text: expect.stringContaining('toBe(true)') }),
        expect.objectContaining({ file: 'tests/unit/guard.test.js', change: 'added', text: expect.stringContaining('toBe(false)') }),
      ]));
    } finally {
      dispose(fixture);
    }
  });

  test('requires a protected Go test to have a PASS event', () => {
    const fixture = guardFixture();
    const output = path.join(fixture.repoRoot, 'go-test.json');
    fs.writeFileSync(output, '');
    try {
      const { result, receipt } = runProtect(['runs', '--base', fixture.baseSha, '--go-test-output', output], fixture.repoRoot);
      expect(result.status).toBe(1);
      expect(receipt.errors).toContain('protected test did not PASS (missing): guard/guard_test.go:TestProtectedSecretGuard');
    } finally {
      dispose(fixture);
    }
  });

  test('parses failing Go test events into the receipt', () => {
    const root = fs.mkdtempSync(path.join(scratch, 'receipt-'));
    const files = {
      phases: path.join(root, 'phases'),
      go: path.join(root, 'go.json'),
      jest: path.join(root, 'jest.json'),
      anchors: path.join(root, 'anchors.json'),
      engine: path.join(root, 'engine.json'),
      protection: path.join(root, 'protection.json'),
      runs: path.join(root, 'runs.json'),
      assertions: path.join(root, 'assertions.json'),
    };
    fs.writeFileSync(files.phases, 'go_test\t1\n');
    fs.writeFileSync(files.go, `${JSON.stringify({ Action: 'fail', Package: 'fixture/guard', Test: 'TestReceiptedFailure' })}\n`);
    for (const file of [files.jest, files.anchors, files.engine, files.protection, files.runs, files.assertions]) {
      fs.writeFileSync(file, JSON.stringify({ ok: true, mutations: [] }));
    }
    try {
      const result = spawnSync('python3', [
        '-I', receiptParser,
        '--candidate', 'candidate', '--base', 'base', '--started', '0', '--phases', files.phases,
        '--go-output', files.go, '--jest-json', files.jest, '--anchors', files.anchors,
        '--engine', files.engine, '--protection', files.protection, '--protected-test-runs', files.runs,
        '--assertions', files.assertions, '--mode', 'full',
      ], { encoding: 'utf8', env: toolEnv() });
      const receipt = JSON.parse(result.stdout);
      expect(result.status).toBe(1);
      expect(receipt.failing_tests.go).toEqual(['fixture/guard.TestReceiptedFailure']);
      expect(receipt.counts.go_failed_tests).toBe(1);
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });

  test('records a host-excluded protected test without requiring PASS', () => {
    const excluded = process.platform === 'win32' ? 'linux' : 'windows';
    const manifest = JSON.stringify({
      schema: 'peerrobots/protected-tests/v1',
      tests: [{
        file: `guard/guard_${excluded}_test.go`,
        name: 'TestProtectedSecretGuard',
        sha256: baseHash,
        reason: 'fixture secret guard must remain intact',
      }],
    }, null, 2);
    const fixture = buildFixtureRepo({
      baseFiles: {
        'go.mod': 'module lanecertifyfixture\n\ngo 1.21\n',
        'guard/guard.go': 'package guard\n\nfunc Value() int { return 1 }\n',
        [`guard/guard_${excluded}_test.go`]: baseTest,
        'tools/floor/protected-tests.json': manifest,
      },
      headFiles: { 'README.md': 'candidate\n' },
    });
    const output = path.join(fixture.repoRoot, 'go-test.json');
    fs.writeFileSync(output, '');
    try {
      const { result, receipt } = runProtect(['runs', '--base', fixture.baseSha, '--go-test-output', output], fixture.repoRoot);
      expect(result.status).toBe(0);
      expect(receipt.not_applicable_on_host).toEqual([
        expect.objectContaining({ file: `guard/guard_${excluded}_test.go`, name: 'TestProtectedSecretGuard' }),
      ]);
    } finally {
      dispose(fixture);
    }
  });

  test('uses the certifier baseline rather than a pre-policy candidate manifest', () => {
    const fixture = buildFixtureRepo({
      baseFiles: {
        'go.mod': 'module lanecertifyfixture\n\ngo 1.21\n',
        'guard/guard.go': 'package guard\n\nfunc Value() int { return 1 }\n',
        'guard/guard_test.go': baseTest,
      },
      headFiles: {
        'README.md': 'candidate\n',
        'tools/floor/protected-tests.json': JSON.stringify({ tests: [] }),
      },
    });
    const baselinePath = path.join(fixture.repoRoot, 'baseline.json');
    fs.writeFileSync(baselinePath, testManifest(baseHash));
    const harness = [
      'import importlib.util, json, sys',
      'spec = importlib.util.spec_from_file_location("protect", sys.argv[1])',
      'guard = importlib.util.module_from_spec(spec)',
      'spec.loader.exec_module(guard)',
      'baseline = json.load(open(sys.argv[3], encoding="utf-8"))',
      'guard.certifier_baseline = lambda root, relpath, label, errors: baseline if relpath == guard.TESTS_MANIFEST else None',
      'print(json.dumps(guard.verify(sys.argv[2], sys.argv[4])))',
    ].join('; ');
    try {
      const result = spawnSync('python3', ['-I', '-c', harness, protect, fixture.repoRoot, baselinePath, fixture.baseSha], {
        encoding: 'utf8', env: toolEnv(),
      });
      const receipt = JSON.parse(result.stdout);
      expect(result.status).toBe(0);
      expect(receipt).toMatchObject({ ok: true, protected_tests: { checked: 1, baseline: 1 } });
    } finally {
      dispose(fixture);
    }
  });

  test('permits and records a valid operator-scoped test override', () => {
    const changed = baseTest.replace('\t}\n}\n', '\t}\n\tt.Log("changed")\n}\n');
    const candidateHash = hashTest(changed);
    const fixture = guardFixture({ candidateTest: changed, candidateHash });
    const override = testOverride(fixture, candidateHash);
    try {
      const { result, receipt } = runProtect(['verify', '--base', fixture.baseSha, '--overrides', override], fixture.repoRoot);
      expect(result.status).toBe(0);
      expect(receipt.overrides_applied).toEqual([expect.objectContaining({ candidate_base: fixture.baseSha, to_sha256: candidateHash })]);
    } finally {
      dispose(fixture, [override]);
    }
  });

  test('hashes a build constraint in a protected test', () => {
    const tagged = `//go:build never\n\n${baseTest}`;
    const candidateHash = hashTest(tagged);
    const fixture = guardFixture({ candidateTest: tagged, candidateHash });
    const override = testOverride(fixture, candidateHash);
    try {
      const { result, receipt } = runProtect(['verify', '--base', fixture.baseSha, '--overrides', override], fixture.repoRoot);
      expect(result.status).toBe(0);
      expect(receipt.overrides_applied).toHaveLength(1);
    } finally {
      dispose(fixture, [override]);
    }
  });

  test('permits and records a valid operator-scoped comment override', () => {
    const fixture = guardFixture({ candidateComment: '// Keys must never cross.' });
    const override = commentOverride(fixture);
    try {
      const { result, receipt } = runProtect(['verify', '--base', fixture.baseSha, '--overrides', override], fixture.repoRoot);
      expect(result.status).toBe(0);
      expect(receipt.overrides_applied).toEqual([expect.objectContaining({ kind: 'comment', file: 'guard/secrets.go' })]);
    } finally {
      dispose(fixture, [override]);
    }
  });

  test('refuses an external override that is expired', () => {
    const changed = baseTest.replace('\t}\n}\n', '\t}\n\tt.Log("changed")\n}\n');
    const candidateHash = hashTest(changed);
    const fixture = guardFixture({ candidateTest: changed, candidateHash });
    const override = testOverride(fixture, candidateHash, { expires: '2000-01-01' });
    try {
      const { result, receipt } = runProtect(['verify', '--base', fixture.baseSha, '--overrides', override], fixture.repoRoot);
      expect(result.status).toBe(1);
      expect(receipt.errors.join('\n')).toContain('expired on 2000-01-01');
    } finally {
      dispose(fixture, [override]);
    }
  });

  test('refuses an external override for another candidate base', () => {
    const changed = baseTest.replace('\t}\n}\n', '\t}\n\tt.Log("changed")\n}\n');
    const candidateHash = hashTest(changed);
    const fixture = guardFixture({ candidateTest: changed, candidateHash });
    const override = testOverride(fixture, candidateHash, { candidate_base: '0000000000000000000000000000000000000000' });
    try {
      const { result, receipt } = runProtect(['verify', '--base', fixture.baseSha, '--overrides', override], fixture.repoRoot);
      expect(result.status).toBe(1);
      expect(receipt.errors.join('\n')).toContain('targets a different candidate base');
    } finally {
      dispose(fixture, [override]);
    }
  });
});

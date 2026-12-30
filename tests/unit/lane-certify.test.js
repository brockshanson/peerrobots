import { afterAll, afterEach, beforeAll, describe, expect, jest, test } from '@jest/globals';
import { execFileSync, spawn, spawnSync } from 'child_process';
import crypto from 'crypto';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { buildFixtureRepo as createFixtureRepo, cleanupFixtureRepo as cleanupRawFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';
import { sweepLaneCertifyTemps } from '../fixtures/floor/lane-certify-sweep.js';
import { hasGit } from './helpers/git-gate.js';

const describeGit = hasGit(process.cwd()) || process.env.PEER_TEST_REQUIRE_GIT === '1' ? describe : describe.skip;

const laneCertify = path.resolve(process.cwd(), 'tools/floor/lane-certify.sh');
const protectAst = path.resolve(process.cwd(), 'tools/floor/protect_ast.go');
const protect = path.resolve(process.cwd(), 'tools/floor/protect.py');
const jestBin = execFileSync('node', ['-p', "require.resolve('jest/bin/jest')"], { encoding: 'utf8' }).trim();
const jestNodeModules = path.dirname(path.dirname(path.dirname(jestBin)));
const fixtureRoots = new Set();
const temporaryRoots = new Set();
let sharedGoCache;
const CERTIFY_TIMEOUT_MS = 120_000;
jest.setTimeout(CERTIFY_TIMEOUT_MS + 10_000);

function buildFixtureRepo(options) {
  const fixture = createFixtureRepo(options);
  fixtureRoots.add(fixture.cleanupRoot);
  return fixture;
}

function cleanupFixtureRepo(repoRoot) {
  fixtureRoots.delete(repoRoot);
  cleanupRawFixtureRepo(repoRoot);
}

function temporaryRoot(prefix) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), `lane-certify-test-${prefix}`));
  temporaryRoots.add(root);
  return root;
}

function removeTemporaryRoot(root) {
  temporaryRoots.delete(root);
  fs.rmSync(root, { recursive: true, force: true });
}

afterEach(() => {
  for (const root of fixtureRoots) cleanupRawFixtureRepo(root);
  fixtureRoots.clear();
  for (const root of temporaryRoots) fs.rmSync(root, { recursive: true, force: true });
  temporaryRoots.clear();
});

beforeAll(() => {
  sharedGoCache = fs.mkdtempSync(path.join(os.tmpdir(), 'lane-certify-test-gocache-'));
  const result = sweepLaneCertifyTemps();
  if (result.status !== 0) {
    throw new Error(`lane-certify stale-root sweep failed: ${result.stderr}`);
  }
});

function candidateFixture(replacement, { failingGoTest = false, compileGoTest = false, nonTestExit = false } = {}) {
  const fixture = buildFixtureRepo({
    baseFiles: {
      'go.mod': 'module lanecertifyfixture\n\ngo 1.21\n',
      'guard/guard.go': 'package guard\n\nfunc Value() int { return 1 }\n',
      'guard/guard_test.go': 'package guard\n\nimport "testing"\n\nfunc TestValue(t *testing.T) { if Value() != 1 { t.Fatal("wrong value") } }\n',
      'src/guarded.js': 'function value() { return 1; }\nmodule.exports = { value };\n',
    },
    headFiles: {
      'src/guarded.js': 'function value() { return 1; }\nmodule.exports = { value };\n// candidate changes the guarded source.\n',
      'tests/unit/guard.test.js': 'const { value } = require("../../src/guarded");\ntest("candidate guard holds its value", () => { expect(value()).toBe(1); });\n',
      'tools/floor/mutations/guard.json': JSON.stringify([{
        label: 'fixture guard mutation',
        file: 'src/guarded.js',
        find: 'return 1;',
        replace: replacement,
        runner: 'jest',
        specs: ['tests/unit/guard.test.js'],
        expect_fail: ['candidate guard holds its value'],
      }], null, 2),
    },
  });
  if (failingGoTest) {
    fs.writeFileSync(
      path.join(fixture.repoRoot, 'guard/guard_test.go'),
      'package guard\n\nimport "testing"\n\nfunc TestIntentionalReceiptFailure(t *testing.T) { t.Fatal("intentional receipt fixture failure") }\n',
    );
    execFileSync('git', ['-C', fixture.repoRoot, 'add', 'guard/guard_test.go']);
    execFileSync('git', ['-C', fixture.repoRoot, 'commit', '-qm', 'fixture failing Go test']);
  }
  if (compileGoTest) {
    fs.writeFileSync(
      path.join(fixture.repoRoot, 'guard/compile_error_test.go'),
      'package guard\n\nvar _ = intentionallyUndefinedCompileSymbol\n',
    );
    execFileSync('git', ['-C', fixture.repoRoot, 'add', 'guard/compile_error_test.go']);
    execFileSync('git', ['-C', fixture.repoRoot, 'commit', '-qm', 'fixture Go test compile failure']);
  }
  if (nonTestExit) {
    fs.writeFileSync(
      path.join(fixture.repoRoot, 'guard/test_main_test.go'),
      'package guard\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(1) }\n',
    );
    execFileSync('git', ['-C', fixture.repoRoot, 'add', 'guard/test_main_test.go']);
    execFileSync('git', ['-C', fixture.repoRoot, 'commit', '-qm', 'fixture Go non-test exit']);
  }
  fs.symlinkSync(jestNodeModules, path.join(fixture.repoRoot, 'node_modules'), 'dir');
  execFileSync('git', ['-C', fixture.repoRoot, 'add', 'node_modules']);
  execFileSync('git', ['-C', fixture.repoRoot, 'commit', '-qm', 'fixture Jest modules']);
  return { ...fixture, headSha: execFileSync('git', ['-C', fixture.repoRoot, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim() };
}

function certify(fixture, extra = [], { onScratch } = {}) {
  const receiptPath = path.join(fixture.repoRoot, 'receipt.json');
  const scratch = temporaryRoot('go-');
  onScratch?.(scratch);
  const env = {
    ...process.env,
    GOCACHE: sharedGoCache,
    GOTMPDIR: path.join(scratch, 'tmp'),
    TMPDIR: path.join(scratch, 'tmp'),
    FLOOR_MUTATION_WORKERS: '1',
  };
  try {
    fs.mkdirSync(env.GOTMPDIR, { recursive: true });
    const result = spawnSync(laneCertify, [fixture.headSha, fixture.baseSha, '--out', receiptPath, ...extra], {
      cwd: fixture.repoRoot,
      encoding: 'utf8',
      env,
      timeout: CERTIFY_TIMEOUT_MS,
    });
    return { result, receipt: JSON.parse(fs.readFileSync(receiptPath, 'utf8')) };
  } finally {
    removeTemporaryRoot(scratch);
  }
}

function waitForFile(file, timeoutMs = 10_000) {
  return new Promise((resolve, reject) => {
    const deadline = Date.now() + timeoutMs;
    const interval = setInterval(() => {
      if (fs.existsSync(file)) {
        clearInterval(interval);
        resolve();
      } else if (Date.now() >= deadline) {
        clearInterval(interval);
        reject(new Error(`timed out waiting for ${file}`));
      }
    }, 25);
  });
}

function waitForExit(child) {
  if (child.exitCode !== null || child.signalCode !== null) {
    return Promise.resolve({ code: child.exitCode, signal: child.signalCode });
  }
  return new Promise((resolve, reject) => {
    child.once('error', reject);
    child.once('exit', (code, signal) => resolve({ code, signal }));
  });
}

function protectedBodyHash(source, name) {
  const root = temporaryRoot('protected-hash-');
  const sourcePath = path.join(root, 'guard_test.go');
  fs.writeFileSync(sourcePath, source);
  try {
    const protectedSource = execFileSync('go', ['run', protectAst, '--', sourcePath, name], {
      cwd: path.dirname(protectAst),
      env: { ...process.env, GOTOOLCHAIN: 'local' },
    });
    return crypto.createHash('sha256').update(protectedSource).digest('hex');
  } finally {
    removeTemporaryRoot(root);
  }
}

function protectedManifest(source, file = 'guard/guard_test.go') {
  return JSON.stringify({
    schema: 'peerrobots/protected-tests/v1',
    tests: [{
      file,
      name: 'TestProtectedSecretGuard',
      sha256: protectedBodyHash(source, 'TestProtectedSecretGuard'),
      reason: 'fixture secret guard must remain intact',
    }],
  }, null, 2);
}

function protectedFixture(kind = 'clean') {
  const baseTest = `package guard

import "testing"

func TestProtectedSecretGuard(t *testing.T) {
	if Value() != 1 {
		t.Fatal("secret guard failed")
	}
}
`;
  let baselineTest = baseTest;
  let candidateTest = baseTest;
  let testMain = null;
  const hostExcludedGOOS = process.platform === 'win32' ? 'linux' : 'windows';
  const protectedTestPath = kind === 'host-inapplicable'
    ? `guard/guard_${hostExcludedGOOS}_test.go`
    : 'guard/guard_test.go';
  let candidateComment = '// Keys must never cross the seat boundary.\n';
  if (kind === 'changed' || kind === 'updated-manifest' || kind === 'candidate-override' || kind === 'valid-override') {
    candidateTest = baseTest.replace('\t}\n}\n', '\t}\n\t_ = "changed body"\n}\n');
  }
  if (kind === 'deleted') {
    candidateTest = `package guard

import "testing"

func TestValueStillHeld(t *testing.T) {
	if Value() != 1 {
		t.Fatal("value changed")
	}
}
`;
  }
  if (kind === 'shrunk-comment' || kind === 'valid-comment-override') candidateComment = '// Keys must never cross.\n';
  if (kind === 'test-main') {
    testMain = `package guard

import (
\t"os"
\t"testing"
)

func TestMain(m *testing.M) { os.Exit(0) }
`;
  }
  if (kind === 'helper-changed') {
    baselineTest = `package guard

import "testing"

func TestProtectedSecretGuard(t *testing.T) {
  if protectedGuardValue() != 1 {
    t.Fatal("secret guard failed")
  }
}

func protectedGuardValue() int { return Value() }
`;
    candidateTest = baselineTest.replace('return Value()', 'return Value() + 1');
  }
  if (kind === 'build-tag') candidateTest = `//go:build never

${baseTest}`;
  const baseFiles = {
    'go.mod': 'module lanecertifyfixture\n\ngo 1.21\n',
    'guard/guard.go': 'package guard\n\nfunc Value() int { return 1 }\n',
    [protectedTestPath]: baselineTest,
    'guard/mutation_test.go': `package guard

import "testing"

func TestMutationValueStillHeld(t *testing.T) {
	if Value() != 1 {
		t.Fatal("value changed")
	}
}
`,
    'guard/secrets.go': `package guard

// Keys must never cross the seat boundary.
const fixtureSecretBoundary = true
`,
    'src/guarded.js': 'function value() { return 1; }\nmodule.exports = { value };\n',
    'tools/floor/protected-tests.json': protectedManifest(baselineTest, protectedTestPath),
    'tools/floor/protected-overrides.json': JSON.stringify({ schema: 'peerrobots/protected-overrides/v1', overrides: [] }, null, 2),
    'tools/floor/protected-comments.json': JSON.stringify({
      schema: 'peerrobots/protected-comments/v1',
      files: [{ pattern: 'guard/secrets.go', reason: 'fixture safety comment' }],
    }, null, 2),
  };
  const headFiles = {
    'src/guarded.js': 'function value() { return 1; }\nmodule.exports = { value };\n// candidate source change\n',
    'tests/unit/guard.test.js': 'const { value } = require("../../src/guarded");\ntest("fixture guard remains true", () => { expect(value()).toBe(1); });\n',
    'tools/floor/mutations/guard.json': JSON.stringify([
      {
        label: 'fixture JavaScript guard mutation',
        file: 'src/guarded.js',
        find: 'return 1;',
        replace: 'return 2;',
        runner: 'jest',
        specs: ['tests/unit/guard.test.js'],
        expect_fail: ['fixture guard remains true'],
      },
      {
        label: 'fixture Go protected guard mutation',
        file: 'guard/guard.go',
        find: 'return 1',
        replace: 'return 2',
        runner: 'go',
        specs: [kind === 'host-inapplicable' ? 'guard/mutation_test.go' : 'guard/guard_test.go'],
        expect_fail: [`lanecertifyfixture/guard.${kind === 'host-inapplicable' ? 'TestMutationValueStillHeld' : kind === 'deleted' ? 'TestValueStillHeld' : 'TestProtectedSecretGuard'}`],
      },
    ], null, 2),
  };
  if (kind !== 'clean' && kind !== 'host-inapplicable') headFiles[protectedTestPath] = candidateTest;
  if (testMain !== null) headFiles['guard/test_main_test.go'] = testMain;
  if (kind === 'shrunk-comment' || kind === 'valid-comment-override') headFiles['guard/secrets.go'] = `package guard

${candidateComment}const fixtureSecretBoundary = true
`;
  if (kind === 'updated-manifest' || kind === 'candidate-override' || kind === 'valid-override') {
    headFiles['tools/floor/protected-tests.json'] = protectedManifest(candidateTest, protectedTestPath);
  }
  if (kind.startsWith('scan-')) baseFiles['tools/release/candidate/main.go'] = 'package main\n\nfunc main() {}\n';
  if (kind === 'scan-fails') headFiles['tools/release/candidate/main.go'] = 'package main\n\nfunc main() { panic("private text") }\n';
  const fixture = buildFixtureRepo({ baseFiles, headFiles });
  if (kind === 'scan-removed') {
    execFileSync('git', ['-C', fixture.repoRoot, 'rm', '-q', 'tools/release/candidate/main.go']);
    execFileSync('git', ['-C', fixture.repoRoot, 'commit', '-qm', 'remove the privacy scan']);
  }
  if (kind === 'candidate-override') {
    headFiles['tools/floor/protected-overrides.json'] = JSON.stringify({
      schema: 'peerrobots/protected-overrides/v1',
      overrides: [{
        kind: 'test',
        file: 'guard/guard_test.go',
        name: 'TestProtectedSecretGuard',
        reason: 'fixture only',
        owner_ruling: 'message-id: fixture-owner-ruling-1234',
        candidate_base: fixture.baseSha,
        from_sha256: protectedBodyHash(baselineTest, 'TestProtectedSecretGuard'),
        to_sha256: protectedBodyHash(candidateTest, 'TestProtectedSecretGuard'),
        expires: '2099-12-31',
      }],
    }, null, 2);
    fs.writeFileSync(path.join(fixture.repoRoot, 'tools/floor/protected-overrides.json'), headFiles['tools/floor/protected-overrides.json']);
    execFileSync('git', ['-C', fixture.repoRoot, 'add', 'tools/floor/protected-overrides.json']);
    execFileSync('git', ['-C', fixture.repoRoot, 'commit', '-qm', 'candidate self-grants override']);
  }
  if (kind === 'removed-overrides') {
    execFileSync('git', ['-C', fixture.repoRoot, 'rm', 'tools/floor/protected-overrides.json']);
    execFileSync('git', ['-C', fixture.repoRoot, 'commit', '-qm', 'remove protected overrides']);
  }
  fs.symlinkSync(jestNodeModules, path.join(fixture.repoRoot, 'node_modules'), 'dir');
  execFileSync('git', ['-C', fixture.repoRoot, 'add', 'node_modules']);
  execFileSync('git', ['-C', fixture.repoRoot, 'commit', '-qm', 'fixture Jest modules']);
  const output = { ...fixture, headSha: execFileSync('git', ['-C', fixture.repoRoot, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim() };
  if (kind === 'valid-override') {
    output.overridePath = path.join(temporaryRoot('operator-override-'), 'overrides.json');
    fs.writeFileSync(output.overridePath, JSON.stringify({
      schema: 'peerrobots/protected-overrides/v2',
      overrides: [{
        kind: 'test',
        file: 'guard/guard_test.go',
        name: 'TestProtectedSecretGuard',
        reason: 'fixture owner approved this exact one-candidate change',
        owner_ruling: 'message-id: fixture-owner-ruling-1234',
        candidate_base: fixture.baseSha,
        from_sha256: protectedBodyHash(baselineTest, 'TestProtectedSecretGuard'),
        to_sha256: protectedBodyHash(candidateTest, 'TestProtectedSecretGuard'),
        expires: '2099-12-31',
      }],
    }, null, 2));
  }
  if (kind === 'valid-comment-override') {
    output.overridePath = path.join(temporaryRoot('operator-comment-override-'), 'overrides.json');
    fs.writeFileSync(output.overridePath, JSON.stringify({
      schema: 'peerrobots/protected-overrides/v2',
      overrides: [{
        kind: 'comment',
        file: 'guard/secrets.go',
        reason: 'fixture owner approved this exact comment revision',
        owner_ruling: 'message-id: fixture-owner-ruling-1234',
        candidate_base: fixture.baseSha,
        from_sha256: crypto.createHash('sha256').update('// Keys must never cross the seat boundary.').digest('hex'),
        expires: '2099-12-31',
      }],
    }, null, 2));
  }
  return output;
}

function certifierBaselineFixture() {
  const manifest = JSON.parse(fs.readFileSync(path.join(process.cwd(), 'tools/floor/protected-tests.json'), 'utf8'));
  const baseFiles = {
    'go.mod': 'module github.com/peerrobots/peerrobots\n\ngo 1.21\n',
  };
  for (const entry of manifest.tests) {
    baseFiles[entry.file] = fs.readFileSync(path.join(process.cwd(), entry.file), 'utf8');
  }
  return buildFixtureRepo({
    baseFiles,
    headFiles: { 'README.md': 'candidate leaves protected tests unchanged\n' },
  });
}

function prePolicyTestMainFixture() {
  const manifest = JSON.parse(fs.readFileSync(path.join(process.cwd(), 'tools/floor/protected-tests.json'), 'utf8'));
  const baseFiles = {
    'go.mod': 'module github.com/peerrobots/peerrobots\n\ngo 1.21\n',
  };
  for (const entry of manifest.tests) {
    const source = baseFiles[entry.file] ?? 'package fixture\n\nimport "testing"\n\n';
    baseFiles[entry.file] = `${source}func ${entry.name}(t *testing.T) {}\n`;
  }
  const target = manifest.tests.find((entry) => entry.file.startsWith('internal/peer/driver/claude/'));
  const fixture = buildFixtureRepo({
    baseFiles,
    headFiles: {
      'internal/peer/driver/claude/test_main_test.go': 'package fixture\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(0) }\n',
    },
  });
  fs.symlinkSync(jestNodeModules, path.join(fixture.repoRoot, 'node_modules'), 'dir');
  execFileSync('git', ['-C', fixture.repoRoot, 'add', 'node_modules']);
  execFileSync('git', ['-C', fixture.repoRoot, 'commit', '-qm', 'fixture Jest modules']);
  return {
    ...fixture,
    headSha: execFileSync('git', ['-C', fixture.repoRoot, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim(),
    target,
  };
}

function verifyProtection(fixture) {
  const result = spawnSync('python3', ['-I', protect, 'verify', '--base', fixture.baseSha, fixture.repoRoot], {
    encoding: 'utf8',
  });
  return { result, receipt: JSON.parse(result.stdout) };
}

afterAll(() => fs.rmSync(sharedGoCache, { recursive: true, force: true }));

describeGit('lane certification receipt', () => {
  test('sweeps only old lane temporary roots and prunes their missing worktrees', () => {
    const tempParent = temporaryRoot('sweep-');
    const staleCertifier = path.join(tempParent, 'peer-lane-certify.stale');
    const staleJest = path.join(tempParent, 'lane-certify-test-stale');
    const freshCertifier = path.join(tempParent, 'peer-lane-certify.fresh');
    const unrelated = path.join(tempParent, 'unrelated');
    const fixture = buildFixtureRepo({ baseFiles: { 'README.md': 'base\n' } });
    const abandonedWorktree = path.join(tempParent, 'unrelated-worktree');
    try {
      for (const dir of [staleCertifier, staleJest, freshCertifier, unrelated]) fs.mkdirSync(dir);
      const old = new Date(Date.now() - (121 * 60 * 1000));
      fs.utimesSync(staleCertifier, old, old);
      fs.utimesSync(staleJest, old, old);
      execFileSync('git', ['-C', fixture.repoRoot, 'worktree', 'add', '--detach', abandonedWorktree, fixture.headSha]);
      fs.rmSync(abandonedWorktree, { recursive: true, force: true });

      const result = sweepLaneCertifyTemps({ tmpdir: tempParent, repoRoot: fixture.repoRoot });

      expect(result.status).toBe(0);
      expect(result.stderr).toContain(`removed stale temporary directory ${staleCertifier}`);
      expect(result.stderr).toContain(`removed stale temporary directory ${staleJest}`);
      expect(fs.existsSync(staleCertifier)).toBe(false);
      expect(fs.existsSync(staleJest)).toBe(false);
      expect(fs.existsSync(freshCertifier)).toBe(true);
      expect(fs.existsSync(unrelated)).toBe(true);
      expect(execFileSync('git', ['-C', fixture.repoRoot, 'worktree', 'list', '--porcelain'], { encoding: 'utf8' })).not.toContain(abandonedWorktree);
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      removeTemporaryRoot(tempParent);
    }
  });

  test('a setup failure removes its lane scratch directory and detached worktree', () => {
    const fixture = buildFixtureRepo({
      baseFiles: { 'operator-overrides.json': '{"overrides":[]}\n' },
      headFiles: { 'README.md': 'candidate\n' },
    });
    const scratchParent = temporaryRoot('failure-');
    const worktreesBefore = execFileSync('git', ['-C', fixture.repoRoot, 'worktree', 'list', '--porcelain'], { encoding: 'utf8' });
    try {
      const result = spawnSync(laneCertify, [fixture.headSha, fixture.baseSha, '--overrides', 'operator-overrides.json'], {
        cwd: fixture.repoRoot,
        encoding: 'utf8',
        env: { ...process.env, TMPDIR: scratchParent },
      });
      expect(result.status).toBe(2);
      expect(result.stderr).toContain('--overrides must be supplied by the operator outside the candidate tree');
      expect(fs.readdirSync(scratchParent)).toEqual([]);
      expect(execFileSync('git', ['-C', fixture.repoRoot, 'worktree', 'list', '--porcelain'], { encoding: 'utf8' })).toBe(worktreesBefore);
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      removeTemporaryRoot(scratchParent);
    }
  });

  test('certify removes its test temporary root when receipt parsing throws', () => {
    const fixture = buildFixtureRepo({
      baseFiles: { 'operator-overrides.json': '{"overrides":[]}\n' },
      headFiles: { 'README.md': 'candidate\n' },
    });
    const override = path.join(fixture.repoRoot, 'operator-overrides.json');
    let scratch;
    try {
      expect(() => certify(fixture, ['--overrides', override], { onScratch: (root) => { scratch = root; } })).toThrow(/ENOENT/);
      expect(fs.existsSync(scratch)).toBe(false);
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  const termTest = process.platform === 'win32' ? test.skip : test;
  termTest('a TERM to the certifier process group removes scratch while a phase is running', async () => {
    const fixture = candidateFixture('return 2;');
    const scratchParent = temporaryRoot('interrupted-parent-');
    const fakeBinRoot = temporaryRoot('interrupted-bin-');
    const fakeGo = path.join(fakeBinRoot, 'go');
    const phaseStarted = path.join(fakeBinRoot, 'go-phase-started');
    fs.writeFileSync(fakeGo, '#!/usr/bin/env bash\ntouch "$LANE_CERTIFY_GO_MARKER"\nfor _ in {1..60}; do [ -e "$LANE_CERTIFY_GO_MARKER" ] || exit 1; sleep 1; done\nexit 1\n');
    fs.chmodSync(fakeGo, 0o755);
    const child = spawn(laneCertify, [fixture.headSha, fixture.baseSha], {
      cwd: fixture.repoRoot,
      detached: true,
      env: {
        ...process.env,
        TMPDIR: scratchParent,
        PATH: `${fakeBinRoot}${path.delimiter}${process.env.PATH}`,
        LANE_CERTIFY_GO_MARKER: phaseStarted,
      },
      stdio: 'ignore',
    });
    try {
      await waitForFile(phaseStarted);
      process.kill(-child.pid, 'SIGTERM');
      const exited = await waitForExit(child);
      expect(exited.code).toBe(143);
      expect(fs.readdirSync(scratchParent)).toEqual([]);
    } finally {
      if (child.exitCode === null && child.signalCode === null) {
        try {
          process.kill(-child.pid, 'SIGKILL');
        } catch (error) {
          if (error.code !== 'ESRCH') throw error;
        }
      }
      cleanupFixtureRepo(fixture.cleanupRoot);
      removeTemporaryRoot(scratchParent);
      removeTemporaryRoot(fakeBinRoot);
    }
  }, 20_000);

  test.each([
    ['gives Go a per-run cache when the caller has none', undefined],
    ['keeps the caller Go cache when one is set', 'caller'],
  ])('%s', (_name, callerCache) => {
    const fixture = candidateFixture('return 2;');
    const scratchParent = temporaryRoot('gocache-parent-');
    const fakeBinRoot = temporaryRoot('gocache-bin-');
    const seen = path.join(fakeBinRoot, 'go-saw-gocache');
    fs.writeFileSync(path.join(fakeBinRoot, 'go'), '#!/usr/bin/env bash\n[ "$1" != env ] || { printenv "$2"; exit 0; }\nprintf %s "$GOCACHE" > "$LANE_CERTIFY_GO_MARKER"\nexit 3\n');
    fs.chmodSync(path.join(fakeBinRoot, 'go'), 0o755);
    const env = {
      ...process.env,
      TMPDIR: scratchParent,
      FLOOR_SHORT_TMP_BASE: scratchParent,
      PATH: `${fakeBinRoot}${path.delimiter}${process.env.PATH}`,
      LANE_CERTIFY_GO_MARKER: seen,
    };
    delete env.GOCACHE;
    if (callerCache) env.GOCACHE = path.join(fakeBinRoot, callerCache);
    try {
      spawnSync(laneCertify, [fixture.headSha, fixture.baseSha], { cwd: fixture.repoRoot, env, stdio: 'ignore', timeout: CERTIFY_TIMEOUT_MS });
      const gocache = fs.readFileSync(seen, 'utf8').split(/[\\/]/);
      if (callerCache) {
        expect(gocache.slice(-2)).toEqual([path.basename(fakeBinRoot), callerCache]);
      } else {
        expect(gocache.slice(-1)).toEqual(['gocache']);
        expect(gocache.at(-3)).toBe(path.basename(scratchParent));
      }
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      removeTemporaryRoot(scratchParent);
      removeTemporaryRoot(fakeBinRoot);
    }
  }, CERTIFY_TIMEOUT_MS);

  test('a non-compiling changed mutant rejects certification and names compile as the bad kind', () => {
    const fixture = candidateFixture('return (');
    try {
      const { result, receipt } = certify(fixture);
      expect(result.status).toBe(1);
      expect(receipt).toMatchObject({
        schema: 'peerrobots/lane-certify/v1',
        candidate: fixture.headSha,
        base: fixture.baseSha,
        mode: 'full',
        ok: false,
        counts: {
          phases: {
            go_build: { ok: true },
            go_vet: { ok: true },
            go_test: { ok: true },
            jest: { ok: true },
            mutation_anchors: { ok: false },
            mutation_engine: { ok: false },
          },
        },
        mutation: { ok: false, total: 1, bad_by_kind: { compile: 1 }, anchor_compile_checked: 1 },
      });
      expect(receipt.failing_tests).toEqual({ go: [], jest: [] });
      expect(receipt.host).toEqual(expect.objectContaining({ os: expect.any(String), arch: expect.any(String) }));
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('a surviving changed mutant rejects certification and names survived as the bad kind', () => {
    const fixture = candidateFixture('return 1 + 0;');
    try {
      const { result, receipt } = certify(fixture, ['--mutants-only']);
      expect(result.status).toBe(1);
      expect(receipt).toMatchObject({
        mode: 'mutants-only',
        ok: false,
        counts: {
          phases: {
            mutation_anchors: { ok: true },
            mutation_engine: { ok: false },
          },
        },
        mutation: { ok: false, total: 1, bad_by_kind: { survived: 1 }, anchor_compile_checked: 1 },
      });
      expect(receipt.counts.phases.go_build).toBeUndefined();
      expect(receipt.counts.phases.jest).toBeUndefined();
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('the receipt names a failing Go test from JSON events', () => {
    const fixture = candidateFixture('return 2;', { failingGoTest: true });
    try {
      const { result, receipt } = certify(fixture);
      expect(result.status).toBe(1);
      expect(receipt.counts.go_failed_tests).toBe(1);
      expect(receipt.failing_tests.go).toContain('lanecertifyfixture/guard.TestIntentionalReceiptFailure');
      expect(receipt.go_non_test_failures).toEqual([]);
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('the receipt classifies a Go test-file compile failure with its package and output', () => {
    const fixture = candidateFixture('return 2;', { compileGoTest: true });
    try {
      const { result, receipt } = certify(fixture);
      expect(result.status).toBe(1);
      expect(receipt.go_non_test_failures).toEqual(expect.arrayContaining([
        expect.objectContaining({
          kind: 'build_failure',
          package: 'lanecertifyfixture/guard',
          output_tail: expect.arrayContaining([expect.stringContaining('intentionallyUndefinedCompileSymbol')]),
        }),
      ]));
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('the receipt classifies a TestMain non-test exit with its package and output', () => {
    const fixture = candidateFixture('return 2;', { nonTestExit: true });
    try {
      const { result, receipt } = certify(fixture);
      expect(result.status).toBe(1);
      expect(receipt.go_non_test_failures).toEqual(expect.arrayContaining([
        expect.objectContaining({
          kind: 'non_test_exit',
          package: 'lanecertifyfixture/guard',
          output_tail: expect.arrayContaining([expect.stringContaining('FAIL\tlanecertifyfixture/guard')]),
        }),
      ]));
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('the receipt names assertion lines changed between the base and candidate', () => {
    const fixture = candidateFixture('return 2;');
    try {
      const { receipt } = certify(fixture, ['--mutants-only']);
      expect(receipt.assertion_changes).toEqual(expect.arrayContaining([
        expect.objectContaining({ file: 'tests/unit/guard.test.js', change: 'added' }),
      ]));
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('the receipt names assertions removed with a deleted test file block', () => {
    const fixture = protectedFixture('deleted');
    try {
      const { receipt } = certify(fixture, ['--mutants-only']);
      expect(receipt.assertion_changes).toEqual(expect.arrayContaining([
        expect.objectContaining({ file: 'guard/guard_test.go', change: 'removed' }),
      ]));
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test.each([
    ['changed protected test', 'changed', 'protected test'],
    ['deleted protected test', 'deleted', 'absent or unreadable'],
    ['manifest-updated protected test without an operator override', 'updated-manifest', 'body changed without override'],
    ['candidate self-granted override', 'candidate-override', 'body changed without override'],
    ['same-file helper rewrite', 'helper-changed', 'hash does not match manifest'],
    ['build tag excluding a protected test', 'build-tag', 'hash does not match manifest'],
    ['shrunk protected safety comment', 'shrunk-comment', 'comment shrank'],
  ])('refuses a %s', (_label, kind, diagnostic) => {
    const fixture = protectedFixture(kind);
    try {
      const { result, receipt } = certify(fixture, ['--mutants-only']);
      expect(result.status).toBe(1);
      expect(receipt.counts.phases.protected_safety).toMatchObject({ ok: false });
      expect(receipt.protection.errors.join('\n')).toContain(diagnostic);
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('permits an external, scoped, unexpired operator override and records it', () => {
    const fixture = protectedFixture('valid-override');
    try {
      const { result, receipt } = certify(fixture, ['--mutants-only', '--overrides', fixture.overridePath]);
      expect(result.status).toBe(0);
      expect(receipt.protection).toMatchObject({
        overrides_applied: [expect.objectContaining({
          file: 'guard/guard_test.go',
          name: 'TestProtectedSecretGuard',
          candidate_base: fixture.baseSha,
          expires: '2099-12-31',
        })],
      });
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(fixture.overridePath, { force: true });
    }
  });

  test.each([
    ['expired', { expires: '2000-01-01' }, 'expired on'],
    ['for a different candidate base', { candidate_base: '0000000000000000000000000000000000000000' }, 'different candidate base'],
  ])('refuses an external override that is %s', (_label, replacement, diagnostic) => {
    const fixture = protectedFixture('valid-override');
    try {
      const override = JSON.parse(fs.readFileSync(fixture.overridePath, 'utf8'));
      Object.assign(override.overrides[0], replacement);
      fs.writeFileSync(fixture.overridePath, JSON.stringify(override, null, 2));
      const { result, receipt } = certify(fixture, ['--mutants-only', '--overrides', fixture.overridePath]);
      expect(result.status).toBe(1);
      expect(receipt.protection.errors.join('\n')).toContain(diagnostic);
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(fixture.overridePath, { force: true });
    }
  });

  test('permits an external, scoped, unexpired comment override and records it', () => {
    const fixture = protectedFixture('valid-comment-override');
    try {
      const { result, receipt } = certify(fixture, ['--mutants-only', '--overrides', fixture.overridePath]);
      expect(result.status).toBe(0);
      expect(receipt.protection.overrides_applied).toEqual(expect.arrayContaining([
        expect.objectContaining({ kind: 'comment', file: 'guard/secrets.go', candidate_base: fixture.baseSha }),
      ]));
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(fixture.overridePath, { force: true });
    }
  });

  test('full certification rejects a protected test hidden by TestMain', () => {
    const fixture = protectedFixture('test-main');
    try {
      const { result, receipt } = certify(fixture);
      expect(result.status).toBe(1);
      expect(receipt.counts.phases.protected_test_runs).toMatchObject({ ok: false });
      expect(receipt.protected_test_runs.errors.join('\n')).toContain('did not PASS (missing)');
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('full certification passes a protected test that ran on this host', () => {
    const fixture = protectedFixture();
    try {
      const { result, receipt } = certify(fixture);
      expect(result.status).toBe(0);
      expect(receipt.counts.phases.protected_test_runs).toMatchObject({ ok: true });
      expect(receipt.protected_test_runs).toMatchObject({
        ok: true,
        checked: 1,
        not_applicable_on_host: [],
      });
      expect(receipt.counts.phases).not.toHaveProperty('privacy_scan');
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test.each(['scan-fails', 'scan-removed'])('full certification rejects a lane whose privacy scan does not pass: %s', (kind) => {
    const fixture = protectedFixture(kind);
    try {
      const { result, receipt } = certify(fixture);
      expect(result.status).toBe(1);
      expect(receipt.counts.phases.privacy_scan).toMatchObject({ ok: false });
      expect(receipt.counts.phases.go_test).toMatchObject({ ok: true });
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('records a protected test excluded by the host platform without requiring PASS', () => {
    const fixture = protectedFixture('host-inapplicable');
    try {
      const { result, receipt } = certify(fixture);
      expect(result.status).toBe(0);
      expect(receipt.protected_test_runs).toMatchObject({
        ok: true,
        checked: 1,
        not_applicable_on_host: [expect.objectContaining({
          file: expect.stringMatching(/guard_(linux|windows)_test\.go$/),
          name: 'TestProtectedSecretGuard',
          reason: 'test file excluded by host GOOS/GOARCH',
        })],
      });
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('uses the certifier policy read-only when the base has no manifests', () => {
    const fixture = certifierBaselineFixture();
    try {
      const { result, receipt } = verifyProtection(fixture);
      expect(result.status).toBe(0);
      expect(receipt).toMatchObject({
        ok: true,
        status: 'configured',
        protected_tests: { checked: 20, baseline: 20 },
      });
      expect(receipt.errors).toEqual([]);
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('full certification uses the certifier manifest when a pre-policy base hides a protected test with TestMain', () => {
    const fixture = prePolicyTestMainFixture();
    try {
      const { result, receipt } = certify(fixture);
      expect(result.status).toBe(1);
      expect(receipt.counts.phases.protected_test_runs).toMatchObject({ ok: false });
      expect(receipt.protected_test_runs.errors.join('\n')).toContain(
        `protected test did not PASS (missing): ${fixture.target.file}:${fixture.target.name}`,
      );
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('permits a clean candidate carrying unchanged safety policy', () => {
    const fixture = protectedFixture();
    try {
      const { result, receipt } = certify(fixture, ['--mutants-only']);
      expect(result.status).toBe(0);
      expect(receipt.counts.phases.protected_safety).toMatchObject({ ok: true });
      expect(receipt.protection).toMatchObject({
        status: 'configured',
        protected_tests: { checked: 1, baseline: 1 },
      });
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });
});

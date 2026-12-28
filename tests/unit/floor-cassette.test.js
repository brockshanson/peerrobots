import { afterAll, beforeAll, describe, expect, test } from '@jest/globals';
import { execFileSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { buildFixtureRepo, cleanupFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';

const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');
const cassettePackagesPy = path.resolve(process.cwd(), 'tools/floor/cassette_packages.py');

jest.setTimeout(60000);

function runFloor(repoRoot, args = [], env = process.env, floorShPath = floorSh) {
  try {
    const out = execFileSync(floorShPath, ['--repo-root', repoRoot, '--json', ...args], { encoding: 'utf8', env });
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

function brokenDiscoveryFloorCopy() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-cassette-broken-'));
  const floorDir = path.join(root, 'tools', 'floor');
  fs.mkdirSync(floorDir, { recursive: true });
  fs.cpSync(path.resolve(process.cwd(), 'tools/floor'), floorDir, { recursive: true });
  fs.symlinkSync(path.resolve(process.cwd(), 'node_modules'), path.join(root, 'node_modules'), 'dir');
  const discoveryPath = path.join(floorDir, 'cassette_packages.py');
  const original = fs.readFileSync(discoveryPath, 'utf8');
  const anchor = 'if files - base.get(import_path, set())';
  if (!original.includes(anchor)) {
    throw new Error(`brokenDiscoveryFloorCopy: anchor not found in cassette_packages.py: ${anchor}`);
  }
  fs.writeFileSync(discoveryPath, original.replace(anchor, 'if False'));
  return { floorSh: path.join(floorDir, 'floor.sh'), cleanupRoot: root };
}

function codexStubDir() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-cassette-codex-stub-'));
  fs.writeFileSync(path.join(dir, 'codex'), '#!/bin/sh\nexit 70\n', { mode: 0o755 });
  return dir;
}

const GO_MOD = 'module floorcassettefixture\n\ngo 1.21\n';
const KNOWN_JEST_TEST = { 'tests/unit/known.test.js': "test('known', () => { expect(1).toBe(1); });\n" };
const PLAIN_GO_PKG = {
  'pkga/a.go': 'package pkga\n\nfunc Value() int { return 1 }\n',
  'pkga/a_test.go': 'package pkga\n\nimport "testing"\n\nfunc TestValue(t *testing.T) { if Value() != 1 { t.Fatal("bad") } }\n',
};

function cassettePkg(wantValue) {
  return {
    'pkgb/b.go': 'package pkgb\n\nfunc Value() int { return 2 }\n',
    'pkgb/cassette_test.go': [
      '//go:build cassette',
      '',
      'package pkgb',
      '',
      'import "testing"',
      '',
      'func TestCassetteValue(t *testing.T) {',
      `\tif Value() != ${wantValue} {`,
      '\t\tt.Fatal("cassette value mismatch")',
      '\t}',
      '}',
      '',
    ].join('\n'),
  };
}

describe('tools/floor/cassette_packages.py — discovery (positive and negative control)', () => {
  test('finds only the package whose test file is gated by //go:build cassette', () => {
    const fx = buildFixtureRepo({ baseFiles: { 'go.mod': GO_MOD, ...PLAIN_GO_PKG, ...cassettePkg(2) } });
    try {
      const out = execFileSync('python3', ['-I', cassettePackagesPy, fx.repoRoot], { encoding: 'utf8' });
      expect(out.trim().split('\n').filter(Boolean)).toEqual(['floorcassettefixture/pkgb']);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('vacuity control — a module with no cassette-tagged test file reports none (not a false positive on pkga)', () => {
    const fx = buildFixtureRepo({ baseFiles: { 'go.mod': GO_MOD, ...PLAIN_GO_PKG } });
    try {
      const out = execFileSync('python3', ['-I', cassettePackagesPy, fx.repoRoot], { encoding: 'utf8' });
      expect(out.trim()).toBe('');
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });
});

describe('floor.sh go_test_cassette phase', () => {
  let stubDir;
  let envWithCodex;

  beforeAll(() => {
    stubDir = codexStubDir();
    envWithCodex = {
      ...process.env,
      PATH: `${stubDir}${path.delimiter}${process.env.PATH}`,
      FLOOR_GO_CROSSBUILD_CMD: ':',
    };
  });

  afterAll(() => {
    fs.rmSync(stubDir, { recursive: true, force: true });
  });

  test('a passing cassette test: floor exits 0, reports status "ran" with the discovered package and go_ok_packages 1', () => {
    const fx = buildFixtureRepo({ baseFiles: { 'go.mod': GO_MOD, ...PLAIN_GO_PKG, ...cassettePkg(2), ...KNOWN_JEST_TEST } });
    try {
      const { rc, json } = runFloor(fx.repoRoot, [], envWithCodex);
      expect(rc).toBe(0);
      expect(json.ok).toBe(true);
      expect(json.cassette.status).toBe('ran');
      expect(json.cassette.ok).toBe(true);
      expect(json.cassette.packages).toEqual(['floorcassettefixture/pkgb']);
      expect(json.cassette.go_ok_packages).toBe(1);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('a failing cassette test fails the WHOLE floor, not just its own "cassette" key — the control for the disabling mutant', () => {
    const fx = buildFixtureRepo({ baseFiles: { 'go.mod': GO_MOD, ...PLAIN_GO_PKG, ...cassettePkg(999), ...KNOWN_JEST_TEST } });
    try {
      const { rc, json } = runFloor(fx.repoRoot, [], envWithCodex);
      expect(rc).not.toBe(0);
      expect(json.ok).toBe(false);
      expect(json.cassette.status).toBe('ran');
      expect(json.cassette.ok).toBe(false);
      expect(json.cassette.failing.failing_tests).toEqual(
        expect.arrayContaining([expect.objectContaining({ test: 'TestCassetteValue' })])
      );
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('no cassette-tagged test files anywhere in the module: floor exits 0 and reports "skipped_no_packages", confirmed by the independent grep control finding zero too', () => {
    const fx = buildFixtureRepo({ baseFiles: { 'go.mod': GO_MOD, ...PLAIN_GO_PKG, ...KNOWN_JEST_TEST } });
    try {
      const { rc, json } = runFloor(fx.repoRoot, [], envWithCodex);
      expect(rc).toBe(0);
      expect(json.ok).toBe(true);
      expect(json.cassette.status).toBe('skipped_no_packages');
      expect(json.cassette.packages).toEqual([]);
      expect(json.cassette.constraint_file_count).toBe(0);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('empty discovery that CONTRADICTS the independent grep control (a file still carries //go:build cassette) fails the WHOLE floor instead of passing silently', () => {
    const fx = buildFixtureRepo({ baseFiles: { 'go.mod': GO_MOD, ...PLAIN_GO_PKG, ...cassettePkg(2), ...KNOWN_JEST_TEST } });
    const broken = brokenDiscoveryFloorCopy();
    try {
      const { rc, json } = runFloor(fx.repoRoot, [], envWithCodex, broken.floorSh);
      expect(rc).not.toBe(0);
      expect(json.ok).toBe(false);
      expect(json.cassette.status).toBe('discovery_contradicts_positive_control');
      expect(json.cassette.ok).toBe(false);
      expect(json.cassette.packages).toEqual([]);
      expect(json.cassette.constraint_file_count).toBe(1);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
      fs.rmSync(broken.cleanupRoot, { recursive: true, force: true });
    }
  });

  test('--no-git runs the real phase (discovery + -tags cassette), not just its synthetic seam', () => {
    const fx = buildFixtureRepo({ baseFiles: { 'go.mod': GO_MOD, ...PLAIN_GO_PKG, ...cassettePkg(2), ...KNOWN_JEST_TEST } });
    try {
      const { rc, json } = runFloor(fx.repoRoot, ['--no-git'], envWithCodex);
      expect(rc).toBe(0);
      expect(json.cassette.status).toBe('ran');
      expect(json.cassette.ok).toBe(true);
      expect(json.cassette.packages).toEqual(['floorcassettefixture/pkgb']);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('no go.mod at all (the ordinary floor fixture): cassette reports "not_applicable", same honesty as go build/vet/test', () => {
    const fx = buildFixtureRepo({ baseFiles: KNOWN_JEST_TEST });
    try {
      const { rc, json } = runFloor(fx.repoRoot);
      expect(rc).toBe(0);
      expect(json.go_present).toBe(false);
      expect(json.cassette.status).toBe('not_applicable');
      expect(json.cassette.ok).toBe(true);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('FLOOR_GO_TEST_CASSETTE_CMD overrides the phase and marks the run synthetic, mirroring every other FLOOR_*_CMD seam', () => {
    const fx = buildFixtureRepo({ baseFiles: { 'go.mod': GO_MOD, ...PLAIN_GO_PKG, ...cassettePkg(2), ...KNOWN_JEST_TEST } });
    try {
      const env = { ...envWithCodex, FLOOR_GO_TEST_CASSETTE_CMD: 'echo synthetic-cassette-ran' };
      const { rc, json } = runFloor(fx.repoRoot, [], env);
      expect(rc).toBe(0);
      expect(json.synthetic).toBe(true);
      expect(json.cassette.status).toBe('ran');
      expect(json.cassette.ok).toBe(true);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });

  test('the override seam skips discovery too, not just execution — needs no real `go` on PATH at all', () => {
    const fx = buildFixtureRepo({ baseFiles: { 'go.mod': GO_MOD, ...PLAIN_GO_PKG, ...cassettePkg(2), ...KNOWN_JEST_TEST } });
    try {
      const minimalPath = [stubDir, '/usr/bin', '/bin', '/usr/sbin', '/sbin'].join(path.delimiter);
      const env = {
        PATH: minimalPath,
        HOME: process.env.HOME,
        TMPDIR: process.env.TMPDIR,
        FLOOR_GO_BUILD_CMD: ':',
        FLOOR_GO_VET_CMD: ':',
        FLOOR_GO_CROSSBUILD_CMD: ':',
        FLOOR_GO_TEST_CMD: 'printf \'%s\\n\' \'{"Action":"pass","Package":"synthetic"}\'',
        FLOOR_JEST_CMD: ':',
        FLOOR_GO_TEST_CASSETTE_CMD: 'echo no-go-needed',
      };
      const { rc, json } = runFloor(fx.repoRoot, [], env);
      expect(rc).toBe(0);
      expect(json.ok).toBe(true);
      expect(json.cassette.ok).toBe(true);
    } finally {
      cleanupFixtureRepo(fx.cleanupRoot);
    }
  });
});

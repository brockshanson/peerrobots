import { afterAll, describe, expect, test } from '@jest/globals';
import { spawnSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { buildFixtureRepo, cleanupFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';
import { pathWithStubCodex } from '../fixtures/floor/stub-codex.js';

const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');

const shortBase = fs.mkdtempSync('/tmp/flt-');
afterAll(() => fs.rmSync(shortBase, { recursive: true, force: true }));

function writeGoStub(dir) {
  const goBin = path.join(dir, 'go');
  fs.writeFileSync(goBin, [
    '#!/usr/bin/env bash',
    'if [ "$1" = "env" ] && [ "$2" = "GOCACHE" ]; then',
    '  printf "%s\\n" "$GOCACHE"',
    '  exit 0',
    'fi',
    'printf "%s\\t%s\\n" "$*" "$GOCACHE" >> "$FLOOR_GO_TRACE"',
    'if [ "$1" = "test" ]; then',
    "  printf '{\"Action\":\"pass\",\"Package\":\"fixture\"}\\n'",
    'fi',
    ''
  ].join('\n'), { mode: 0o755 });
  return goBin;
}

function buildGoFixture() {
  return buildFixtureRepo({
    baseFiles: {
      'go.mod': 'module floorfixture\n\ngo 1.24\n',
      'tests/unit/known.test.js': "test('known', () => { expect(1).toBe(1); });\n"
    }
  });
}

function runFloor(repoRoot, env) {
  const result = spawnSync(floorSh, ['--repo-root', repoRoot, '--json'], {
    encoding: 'utf8',
    env: {
      ...process.env,
      FLOOR_SHORT_TMP_BASE: shortBase,
      ...env,
      GOCACHE: env.GOCACHE ?? path.join(env.TMPDIR ?? os.tmpdir(), 'go-default')
    }
  });
  return {
    rc: result.status,
    json: result.stdout.trim() ? JSON.parse(result.stdout) : null,
    stderr: result.stderr
  };
}

function tracedCaches(tracePath) {
  return fs.readFileSync(tracePath, 'utf8').trim().split('\n')
    .filter(Boolean)
    .map((line) => line.split('\t')[1]);
}

describe('floor Go build cache', () => {
  test('a default run gives every Go phase the owned cache and removes it', () => {
    const callerTmpdir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-gocache-'));
    const stubDirOutsideTmpdir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-gocache-stub-'));
    const fixture = buildGoFixture();
    const goBin = writeGoStub(stubDirOutsideTmpdir);
    const tracePath = path.join(callerTmpdir, 'trace');
    const callerCache = path.join(callerTmpdir, 'caller-cache');
    try {
      const run = runFloor(fixture.repoRoot, {
        TMPDIR: callerTmpdir,
        GOCACHE: callerCache,
        FLOOR_GOCACHE: '',
        FLOOR_GO_TRACE: tracePath,
        GO_BIN: goBin,
        PATH: pathWithStubCodex()
      });
      const caches = tracedCaches(tracePath);

      expect(run.rc).toBe(0);
      expect(run.json.synthetic).toBe(false);
      expect(caches).not.toHaveLength(0);
      expect(caches.every((cache) => cache !== callerCache)).toBe(true);
      const workdirBase = shortBase;
      expect(caches.every((cache) => cache.startsWith(`${workdirBase}${path.sep}f.`) && cache.endsWith(`${path.sep}gc`))).toBe(true);
      expect(fs.existsSync(caches[0])).toBe(false);
      expect(fs.readdirSync(callerTmpdir)).toEqual(['trace']);
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(callerTmpdir, { recursive: true, force: true });
      fs.rmSync(stubDirOutsideTmpdir, { recursive: true, force: true });
    }
  });

  test('FLOOR_GOCACHE is honoured and retained', () => {
    const callerTmpdir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-gocache-'));
    const fixture = buildGoFixture();
    const goBin = writeGoStub(callerTmpdir);
    const tracePath = path.join(callerTmpdir, 'trace');
    const persistentCache = path.join(callerTmpdir, 'persistent');
    fs.mkdirSync(persistentCache);
    fs.writeFileSync(path.join(persistentCache, 'sentinel'), 'keep');
    try {
      const run = runFloor(fixture.repoRoot, {
        TMPDIR: callerTmpdir,
        FLOOR_GOCACHE: persistentCache,
        FLOOR_GO_TRACE: tracePath,
        GO_BIN: goBin,
        PATH: pathWithStubCodex()
      });
      const caches = tracedCaches(tracePath);

      expect(run.rc).toBe(0);
      expect(caches).not.toHaveLength(0);
      expect(caches.every((cache) => cache === persistentCache)).toBe(true);
      expect(fs.readFileSync(path.join(persistentCache, 'sentinel'), 'utf8')).toBe('keep');
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(callerTmpdir, { recursive: true, force: true });
    }
  });

  test('an oversized persistent cache is cleared through the synthetic phase seams', () => {
    const callerTmpdir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-gocache-'));
    const fixture = buildGoFixture();
    const goBin = writeGoStub(callerTmpdir);
    const tracePath = path.join(callerTmpdir, 'trace');
    const persistentCache = path.join(callerTmpdir, 'persistent');
    fs.mkdirSync(persistentCache);
    fs.writeFileSync(path.join(persistentCache, 'oversized'), 'x');
    try {
      const run = runFloor(fixture.repoRoot, {
        TMPDIR: callerTmpdir,
        FLOOR_GOCACHE: persistentCache,
        FLOOR_GOCACHE_MAX_GB: '0',
        FLOOR_GO_TRACE: tracePath,
        GO_BIN: goBin,
        PATH: pathWithStubCodex(),
        FLOOR_GO_BUILD_CMD: ':',
        FLOOR_GO_VET_CMD: ':',
        FLOOR_GO_TEST_CMD: ':',
        FLOOR_GO_CROSSBUILD_CMD: ':'
      });

      expect(run.rc).toBe(0);
      expect(run.json.synthetic).toBe(true);
      expect(run.stderr).toContain('clearing the entire cache with go clean -cache');
      expect(fs.readFileSync(tracePath, 'utf8')).toContain(`clean -cache\t${persistentCache}`);
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(callerTmpdir, { recursive: true, force: true });
    }
  });

  test('a persistent cache below its cap never runs go clean -cache', () => {
    const callerTmpdir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-gocache-'));
    const fixture = buildGoFixture();
    const goBin = writeGoStub(callerTmpdir);
    const tracePath = path.join(callerTmpdir, 'trace');
    const persistentCache = path.join(callerTmpdir, 'persistent');
    fs.mkdirSync(persistentCache);
    fs.writeFileSync(path.join(persistentCache, 'small'), 'x');
    try {
      const run = runFloor(fixture.repoRoot, {
        TMPDIR: callerTmpdir,
        FLOOR_GOCACHE: persistentCache,
        FLOOR_GOCACHE_MAX_GB: '1',
        FLOOR_GO_TRACE: tracePath,
        GO_BIN: goBin,
        PATH: pathWithStubCodex()
      });
      const trace = fs.readFileSync(tracePath, 'utf8');
      const caches = tracedCaches(tracePath);

      expect(run.rc).toBe(0);
      expect(caches).not.toHaveLength(0);
      expect(caches.every((cache) => cache === persistentCache)).toBe(true);
      expect(trace).not.toContain('clean -cache');
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(callerTmpdir, { recursive: true, force: true });
    }
  });

  test('refuses a relative FLOOR_GOCACHE', () => {
    const callerTmpdir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-gocache-'));
    const fixture = buildGoFixture();
    const goBin = writeGoStub(callerTmpdir);
    try {
      const run = runFloor(fixture.repoRoot, {
        TMPDIR: callerTmpdir,
        FLOOR_GOCACHE: 'relative-cache',
        FLOOR_GO_TRACE: path.join(callerTmpdir, 'trace'),
        GO_BIN: goBin,
        PATH: pathWithStubCodex()
      });

      expect(run.rc).toBe(2);
      expect(run.json).toBeNull();
      expect(run.stderr).toContain('FLOOR_GOCACHE must be an absolute path');
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(callerTmpdir, { recursive: true, force: true });
    }
  });

  test('refuses FLOOR_GOCACHE that resolves to the caller default cache', () => {
    const callerTmpdir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-gocache-'));
    const fixture = buildGoFixture();
    const goBin = writeGoStub(callerTmpdir);
    const defaultCache = path.join(callerTmpdir, 'default-cache');
    try {
      const run = runFloor(fixture.repoRoot, {
        TMPDIR: callerTmpdir,
        FLOOR_GOCACHE: defaultCache,
        GOCACHE: defaultCache,
        FLOOR_GO_TRACE: path.join(callerTmpdir, 'trace'),
        GO_BIN: goBin,
        PATH: pathWithStubCodex()
      });

      expect(run.rc).toBe(2);
      expect(run.json).toBeNull();
      expect(run.stderr).toContain('resolves to the caller default Go cache');
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(callerTmpdir, { recursive: true, force: true });
    }
  });

  test.each(['01', '-1', '1.5', '1025', '999999999999999999999'])('refuses invalid FLOOR_GOCACHE_MAX_GB=%s', (maxGb) => {
    const callerTmpdir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-gocache-'));
    const fixture = buildGoFixture();
    const goBin = writeGoStub(callerTmpdir);
    try {
      const run = runFloor(fixture.repoRoot, {
        TMPDIR: callerTmpdir,
        FLOOR_GOCACHE: path.join(callerTmpdir, 'persistent'),
        FLOOR_GOCACHE_MAX_GB: maxGb,
        FLOOR_GO_TRACE: path.join(callerTmpdir, 'trace'),
        GO_BIN: goBin,
        PATH: pathWithStubCodex()
      });

      expect(run.rc).toBe(2);
      expect(run.json).toBeNull();
      expect(run.stderr).toContain('FLOOR_GOCACHE_MAX_GB must be a plain decimal integer from 0 through 1024');
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(callerTmpdir, { recursive: true, force: true });
    }
  });
});

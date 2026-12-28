import { afterAll, describe, expect, test } from '@jest/globals';
import { execFileSync, spawn, spawnSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { buildFixtureRepo, cleanupFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';

const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');
const shortBase = fs.mkdtempSync('/tmp/flt-');
afterAll(() => fs.rmSync(shortBase, { recursive: true, force: true }));

function runFloor(repoRoot, tmpdir, extraEnv = {}) {
  const result = spawnSync(floorSh, ['--repo-root', repoRoot, '--json'], {
    encoding: 'utf8',
    env: { ...process.env, TMPDIR: tmpdir, FLOOR_SHORT_TMP_BASE: shortBase, ...extraEnv }
  });
  return {
    rc: result.status,
    stderr: result.stderr,
    json: JSON.parse(result.stdout)
  };
}

function phaseTest(fails, phaseTmpPath) {
  return [
    "const fs = require('fs');",
    "const os = require('os');",
    "const path = require('path');",
    "test('phase creates scratch', () => {",
    "  fs.mkdtempSync(path.join(os.tmpdir(), 'phase-scratch-'));",
    `  fs.writeFileSync(${JSON.stringify(phaseTmpPath)}, os.tmpdir());`,
    `  expect('phase').toBe('${fails ? 'failed' : 'phase'}');`,
    '});',
    ''
  ].join('\n');
}

function waitForPath(target, timeoutMs = 5000) {
  return new Promise((resolve, reject) => {
    const deadline = Date.now() + timeoutMs;
    const timer = setInterval(() => {
      if (fs.existsSync(target)) {
        clearInterval(timer);
        resolve();
      } else if (Date.now() >= deadline) {
        clearInterval(timer);
        reject(new Error(`timed out waiting for ${target}`));
      }
    }, 20);
  });
}

function waitForClose(child) {
  return new Promise((resolve, reject) => {
    child.once('error', reject);
    child.once('close', (code, signal) => resolve({ code, signal }));
  });
}

describe('floor scratch cleanup', () => {
  test('passing and failing phases leave no caller TMPDIR residue', () => {
    for (const fails of [false, true]) {
      const callerTmpdir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-caller-'));
      const phaseTmpPath = path.join(callerTmpdir, 'phase-tmpdir');
      const fixture = buildFixtureRepo({
        headFiles: { 'tests/unit/phase.test.js': phaseTest(fails, phaseTmpPath) }
      });
      try {
        const run = runFloor(fixture.repoRoot, callerTmpdir);
        expect(run.rc === 0).toBe(!fails);
        const phaseTmpdir = fs.readFileSync(phaseTmpPath, 'utf8');
        expect(fs.existsSync(path.dirname(phaseTmpdir))).toBe(false);
        expect(phaseTmpdir.startsWith(`${shortBase}/f.`)).toBe(true);
        expect(fs.readdirSync(callerTmpdir)).toEqual(['phase-tmpdir']);
      } finally {
        cleanupFixtureRepo(fixture.cleanupRoot);
        fs.rmSync(callerTmpdir, { recursive: true, force: true });
      }
    }
  });

  test('an unwritable short base falls back to the caller TMPDIR', () => {
    const callerTmpdir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-caller-'));
    const blocker = path.join(callerTmpdir, 'not-a-dir');
    fs.writeFileSync(blocker, '');
    const unusableBase = path.join(blocker, 'base');
    const phaseTmpPath = path.join(callerTmpdir, 'phase-tmpdir');
    const fixture = buildFixtureRepo({
      headFiles: { 'tests/unit/phase.test.js': phaseTest(false, phaseTmpPath) }
    });
    try {
      const run = runFloor(fixture.repoRoot, callerTmpdir, { FLOOR_SHORT_TMP_BASE: unusableBase });
      expect(run.rc).toBe(0);
      expect(run.stderr).toContain('is not writable; using TMPDIR=');
      const phaseTmpdir = fs.readFileSync(phaseTmpPath, 'utf8');
      expect(phaseTmpdir.startsWith(`${callerTmpdir}${path.sep}f.`)).toBe(true);
      expect(fs.readdirSync(callerTmpdir).sort()).toEqual(['not-a-dir', 'phase-tmpdir']);
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(callerTmpdir, { recursive: true, force: true });
    }
  });

  test('SIGTERM restores an active mutation, removes the workdir, and kills its child group', async () => {
    const callerTmpdir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-signal-'));
    const readyPath = path.join(callerTmpdir, 'mutation-ready');
    const fixture = buildFixtureRepo({
      baseFiles: {
        'src/real-guarded.js': "module.exports = { state: 'clean' };\n"
      },
      headFiles: {
        'src/guarded.js': "module.exports = { state: 'clean' };\n",
        'tests/unit/interrupt.test.js': [
          "const fs = require('fs');",
          "const { state } = require('../../src/guarded.js');",
          "test('mutant phase remains interruptible', () => {",
          "  if (state === 'mutated') {",
          `    fs.writeFileSync(${JSON.stringify(readyPath)}, 'ready');`,
          '    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 30000);',
          '  }',
          "  expect(state).toBe('clean');",
          '});',
          ''
        ].join('\n'),
        'tools/floor/mutations/interrupt.json': JSON.stringify([
          {
            label: 'mutant phase blocks after the source guard changes',
            file: 'src/guarded.js',
            find: "state: 'clean'",
            replace: "state: 'mutated'",
            specs: ['tests/unit/interrupt.test.js'],
            expect_fail: ['mutant phase remains interruptible']
          }
        ], null, 2)
      }
    });
    const sourcePath = path.join(fixture.repoRoot, 'src/real-guarded.js');
    const guardedPath = path.join(fixture.repoRoot, 'src/guarded.js');
    fs.unlinkSync(guardedPath);
    fs.symlinkSync(sourcePath, guardedPath);
    execFileSync('git', ['-C', fixture.repoRoot, 'add', 'src/guarded.js']);
    execFileSync('git', ['-C', fixture.repoRoot, 'commit', '-m', 'test: make the interrupt guard a tracked link'], { stdio: 'ignore' });
    const before = fs.readFileSync(sourcePath, 'utf8');
    const child = spawn(floorSh, [
      '--repo-root', fixture.repoRoot,
      '--require-mutation-proof',
      '--base', fixture.baseSha,
      '--json'
    ], {
      env: { ...process.env, TMPDIR: callerTmpdir, FLOOR_SHORT_TMP_BASE: shortBase },
      stdio: 'ignore'
    });
    const closed = waitForClose(child);

    try {
      await waitForPath(readyPath, 30000);
      expect(child.kill('SIGTERM')).toBe(true);
      expect(child.kill('SIGTERM')).toBe(true);
      expect(await closed).toEqual({ code: 143, signal: null });
      expect(fs.readdirSync(callerTmpdir)).toEqual(['mutation-ready']);
      expect(fs.readFileSync(sourcePath, 'utf8')).toBe(before);
    } finally {
      child.kill('SIGKILL');
      cleanupFixtureRepo(fixture.cleanupRoot);
      fs.rmSync(callerTmpdir, { recursive: true, force: true });
    }
  }, 60000);
});

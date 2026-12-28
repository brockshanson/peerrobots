
import { afterEach, describe, expect, test } from '@jest/globals';
import { execFileSync } from 'child_process';
import fs from 'fs';
import path from 'path';
import { gitTest } from './helpers/git-gate.js';

const repoRoot = path.resolve(__dirname, '../..');

const IS_TEST_FILE = /\.(test|spec)\.js$/;

/**
 * This must stay lazy — evaluated only when this function is called, never
 * at module scope. `resolvedTestFiles()` is invoked only from inside the
 * three `gitTest(...)` bodies below, so on a `gitTest`-skip path (no `.git`,
 * e.g. a no-.git export) this never runs and cannot convert a
 * clean skip into a suite-load failure. A module-scope `require.resolve`
 * would throw at import time instead, in every environment, including ones
 * where the skip is the correct behaviour.
 * `require.resolve('jest/bin/jest')` — no `.js` suffix. jest@29's package
 * `exports` map keys the subpath as `"./bin/jest": "./bin/jest.js"`; the
 * suffixed form (`'jest/bin/jest.js'`) is not an exported subpath and fails
 * resolution (`ERR_PACKAGE_PATH_NOT_EXPORTED` under plain node).
 */
function resolvedTestFiles() {
  let jestBin;
  try {
    jestBin = require.resolve('jest/bin/jest');
  } catch (err) {
    throw new Error(
      `jest-collection-anchor: cannot resolve 'jest/bin/jest' via require.resolve() from ` +
      `${repoRoot}. This test needs to invoke jest's own --listTests to determine what jest ` +
      'would collect; without a resolvable jest binary it cannot run at all, and must fail ' +
      'loudly rather than skip — a silent skip here would make this the sole anchor-collection ' +
      `oracle vacuous. Original resolution error: ${err.message}`
    );
  }

  const out = execFileSync(process.execPath, [jestBin, '--listTests'], {
    cwd: repoRoot,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
    maxBuffer: 16 * 1024 * 1024
  });
  return new Set(
    out.split(/\r?\n/).map((line) => line.trim()).filter(Boolean).map((p) => path.resolve(p))
  );
}

/**
 * "Nested below", not merely "not us", and the difference is load-bearing: this
 * repo places worktrees INSIDE itself (.claude/worktrees/, .peerrobots/
 * worktrees/), so when this test runs from within one of them the MAIN
 * checkout's path is a proper prefix of ours. A filter of `root !== repoRoot`
 * therefore treats the parent as a foreign worktree and, by prefix match,
 * excludes every file this checkout owns — leaving an empty expected set and
 * a vacuously passing assertion. Only descendants can actually contain files
 * that are not its own; a parent or sibling checkout's files never appear in
 * this checkout's `git ls-files` output to begin with.
 */
function nestedWorktreeRoots() {
  const out = execFileSync('git', ['worktree', 'list', '--porcelain'], {
    cwd: repoRoot,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe']
  });
  return out
    .split(/\r?\n/)
    .filter((line) => line.startsWith('worktree '))
    .map((line) => path.resolve(line.slice('worktree '.length)))
    .filter((root) => root.startsWith(repoRoot + path.sep));
}

const VENDORED = 'node_modules';
function checkoutTestFiles() {
  const out = execFileSync('git', ['ls-files', '--cached', '--others', '--exclude-standard', '-z'], {
    cwd: repoRoot,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
    maxBuffer: 64 * 1024 * 1024
  });
  const worktrees = nestedWorktreeRoots();
  const insideNestedWorktree = (abs) =>
    worktrees.some((root) => abs === root || abs.startsWith(root + path.sep));

  return out
    .split('\0')
    .filter(Boolean)
    .filter((rel) => IS_TEST_FILE.test(rel))
    .filter((rel) => !rel.split('/').includes(VENDORED))
    .map((rel) => path.resolve(repoRoot, rel))
    .filter((abs) => fs.existsSync(abs))
    .filter((abs) => !insideNestedWorktree(abs));
}

const scratch = [];

const SCRATCH_NS = `pid${process.pid}`;
const SCRATCH_RE = /(^|\/)\.jest-anchor-guard-scratch\/|\.scratch\.test\.js$/;

function writeScratchTest(relPath) {
  const abs = path.resolve(repoRoot, relPath);
  fs.mkdirSync(path.dirname(abs), { recursive: true });
  fs.writeFileSync(abs, "import { test, expect } from '@jest/globals';\ntest('scratch', () => expect(true).toBe(true));\n");
  scratch.push(abs);
  return abs;
}

afterEach(() => {
  while (scratch.length) {
    const abs = scratch.pop();
    fs.rmSync(abs, { force: true });
    let dir = path.dirname(abs);
    while (dir.startsWith(repoRoot + path.sep) && fs.existsSync(dir) && fs.readdirSync(dir).length === 0) {
      fs.rmdirSync(dir);
      dir = path.dirname(dir);
    }
  }
});

describe('jest collection is anchored to this checkout (sample-ref0114)', () => {
  gitTest(test, repoRoot, 'collects every real test file in the checkout — nothing silently skipped', () => {
    const resolved = resolvedTestFiles();
    const expected = checkoutTestFiles().filter((abs) => !SCRATCH_RE.test(abs));

    expect(expected.length).toBeGreaterThan(0);

    const missing = expected.filter((abs) => !resolved.has(abs));
    expect(missing).toEqual([]);
  }, 120000);

  gitTest(test, repoRoot, 'does not collect test files from a nested copy of the repo', () => {
    const decoy = writeScratchTest(`.jest-anchor-guard-scratch/${SCRATCH_NS}/nested/tests/unit/decoy.test.js`);
    const resolved = resolvedTestFiles();
    expect(resolved.has(decoy)).toBe(false);
  }, 120000);

  gitTest(test, repoRoot, 'still collects a newly added test under tests/ — the anchor is not too narrow', () => {
    const added = writeScratchTest(`tests/unit/anchor-positive-control.${SCRATCH_NS}.scratch.test.js`);
    const resolved = resolvedTestFiles();
    expect(resolved.has(added)).toBe(true);
  }, 120000);
});

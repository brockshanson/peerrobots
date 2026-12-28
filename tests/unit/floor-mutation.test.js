import { describe, expect, test } from '@jest/globals';
import { execFileSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { buildFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';
import { pathWithStubCodex } from '../fixtures/floor/stub-codex.js';

const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');

function runMutationProof(repoRoot, baseSha, extraArgs = [], env = {}) {
  try {
    const out = execFileSync(
      floorSh,
      ['--repo-root', repoRoot, '--require-mutation-proof', '--base', baseSha, '--json', ...extraArgs],
      { encoding: 'utf8', env: { ...process.env, PATH: pathWithStubCodex(), ...env } }
    );
    return { rc: 0, json: JSON.parse(out) };
  } catch (e) {
    return { rc: e.status, json: JSON.parse(e.stdout) };
  }
}

const FAKE_AGY_PIN = '9.9.9';
const FAKE_CEILING_GO =
  'package gemini\n\n' +
  '// agyVersionMeasured mirrors the real driver constant of the same name,\n' +
  '// scoped to this fixture only (see the comment above FAKE_AGY_PIN).\n' +
  `const agyVersionMeasured = "${FAKE_AGY_PIN}"\n`;

function withFakeAgyOnPath() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-mutation-fake-agy-'));
  fs.writeFileSync(path.join(dir, 'agy'), `#!/usr/bin/env bash\necho "${FAKE_AGY_PIN}"\n`, { mode: 0o755 });
  return { PATH: `${dir}${path.delimiter}${pathWithStubCodex()}`, PEER_AGY_BIN: '' };
}

describe('§V4 — --require-mutation-proof fails when there is nothing to prove', () => {
  test('V4.1 — a new test file with NO mutation entry naming it fails, naming the file', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {},
      headFiles: {
        'tests/unit/uncovered.test.js': "test('uncovered', () => { expect(1).toBe(1); });\n"
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    expect(json.ok).toBe(false);
    expect(json.mutation_proof.uncovered).toEqual(['tests/unit/uncovered.test.js']);
  });

  test('V4.1b — an owner-approved exemption removes a file from uncovered and names it as exempt', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {},
      headFiles: {
        'tests/unit/live.test.js': "test('live', () => { expect(1).toBe(1); });\n",
        'tools/floor/mutation-exemptions.json': JSON.stringify([
          { file: 'tests/unit/live.test.js', reason: 'opt-in live seat', approved_by: 'owner', approved_at: '2026-12-13' }
        ])
      }
    });
    const { json } = runMutationProof(repoRoot, baseSha);
    expect(json.mutation_proof.exempt).toEqual(['tests/unit/live.test.js']);
    expect(json.mutation_proof.uncovered).toBeUndefined();
  });

  test('V4.1c — an exemption with no approver is refused, not honoured', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {},
      headFiles: {
        'tests/unit/live.test.js': "test('live', () => { expect(1).toBe(1); });\n",
        'tools/floor/mutation-exemptions.json': JSON.stringify([
          { file: 'tests/unit/live.test.js', reason: 'opt-in live seat', approved_at: '2026-12-13' }
        ])
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    expect(json.ok).toBe(false);
    expect(json.mutation_proof.error).toMatch(/approved_by/);
  });

  test('V4.2 — a mutation entry whose replacement does not change behavior: MUTANT SURVIVES, fails', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'src/guarded.js':
          "module.exports.add = function add(a, b) {\n  // adds two numbers\n  return a + b;\n};\n"
      },
      headFiles: {
        'tests/unit/real.test.js':
          "const { add } = require('../../src/guarded.js');\n" +
          "test('real', () => { expect(add(2, 3)).toBe(5); });\n",
        'tools/floor/mutations/noop.json': JSON.stringify(
          [
            {
              label: 'noop: comment-only replacement does not touch behavior',
              file: 'src/guarded.js',
              find: '// adds two numbers',
              replace: '// ADDS TWO NUMBERS (shouted)',
              specs: ['tests/unit/real.test.js'],
              expect_fail: ['real']
            }
          ],
          null,
          2
        )
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    expect(json.ok).toBe(false);
    const m = json.mutation_proof.mutations[0];
    expect(m.ok).toBe(false);
    expect(m.killed).toBe(false);
    expect(m.error).toMatch(/MUTANT SURVIVED/);
    expect(m.baseline_green).toBe(true);
  });

  test('V4.3 — specs go red, but the pre-registered expect_fail test is NOT among the failures: fails', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'src/guarded.js': 'module.exports.add = function add(a, b) { return a + b; };\n'
      },
      headFiles: {
        'tests/unit/twotests.test.js':
          "const { add } = require('../../src/guarded.js');\n" +
          "test('real test', () => { expect(add(2, 3)).toBe(5); });\n" +
          "test('unrelated test', () => { expect(1).toBe(1); });\n",
        'tools/floor/mutations/mismatch.json': JSON.stringify(
          [
            {
              label: 'mismatch: expect_fail names the wrong test',
              file: 'src/guarded.js',
              find: 'return a + b;',
              replace: 'return a - b;',
              specs: ['tests/unit/twotests.test.js'],
              expect_fail: ['a test that does not exist']
            }
          ],
          null,
          2
        )
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    expect(json.ok).toBe(false);
    const m = json.mutation_proof.mutations[0];
    expect(m.ok).toBe(false);
    expect(m.killed).toBe(false);
    expect(m.observed_failing).toContain('real test');
    expect(m.missing_expected_fail).toEqual(['a test that does not exist']);
  });

  test('V4/D8 — no new test files fails by default, and passes with --allow-no-new-tests (visible in the stamp)', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'src/a.js': 'module.exports = 1;\n',
        'tests/unit/stable.test.js': "test('stable', () => { expect(1).toBe(1); });\n"
      },
      headFiles: {
        'src/a.js': 'module.exports = 2;\n' // behavior changed, no test added
      }
    });

    const refused = runMutationProof(repoRoot, baseSha);
    expect(refused.rc).not.toBe(0);
    expect(refused.json.ok).toBe(false);
    expect(refused.json.mutation_proof.error).toMatch(/no new tests to prove/);

    const allowed = runMutationProof(repoRoot, baseSha, ['--allow-no-new-tests']);
    expect(allowed.rc).toBe(0);
    expect(allowed.json.ok).toBe(true);
    expect(allowed.json.allow_no_new_tests).toBe(true); // visible in the stamp, per D8
    expect(allowed.json.mutation_proof.allow_no_new_tests).toBe(true);
    expect(allowed.json.mutation_proof.cache_hits).toBe(0); // every proof receipt declares cache provenance
  });
});

describe('§V5 — the self-referential test: floor detects a genuinely vacuous test', () => {
  test('a spec asserting expect(true).toBe(true), mutation-covered, stays green under mutation: floor reports FAIL — mutant survived', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'src/guarded.js': 'module.exports.add = function add(a, b) { return a + b; };\n'
      },
      headFiles: {
        'tests/unit/vacuous.test.js': "test('vacuous', () => { expect(true).toBe(true); });\n",
        'tools/floor/mutations/vacuous.json': JSON.stringify(
          [
            {
              label: 'vacuous: add() guard is fake',
              file: 'src/guarded.js',
              find: 'return a + b;',
              replace: 'return a - b;',
              specs: ['tests/unit/vacuous.test.js'],
              expect_fail: ['vacuous']
            }
          ],
          null,
          2
        )
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    expect(json.ok).toBe(false);
    const m = json.mutation_proof.mutations[0];
    expect(m.baseline_green).toBe(true); // it was green before mutation too — the giveaway
    expect(m.killed).toBe(false);
    expect(m.error).toMatch(/MUTANT SURVIVED/);
    expect(m.observed_failing).toEqual([]); // truly nothing went red
  });
});

describe('§V6 — restoration is proven under failure, not only under success', () => {
  test('a non-unique anchor is rejected BEFORE any write — the target file is untouched', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'src/guarded.js':
          'module.exports.add = function add(a, b) { return a + b; };\n' +
          'module.exports.addAgain = function addAgain(a, b) { return a + b; };\n'
      },
      headFiles: {
        'tests/unit/dup.test.js':
          "const { add } = require('../../src/guarded.js');\n" +
          "test('dup', () => { expect(add(2, 3)).toBe(5); });\n",
        'tools/floor/mutations/dup.json': JSON.stringify(
          [
            {
              label: 'anchor not unique: find string occurs twice',
              file: 'src/guarded.js',
              find: 'return a + b;',
              replace: 'return a - b;',
              specs: ['tests/unit/dup.test.js'],
              expect_fail: ['dup']
            }
          ],
          null,
          2
        )
      }
    });
    const targetPath = path.join(repoRoot, 'src/guarded.js');
    const before = fs.readFileSync(targetPath, 'utf8');

    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    expect(json.ok).toBe(false);
    expect(json.mutation_proof.mutations[0].error).toMatch(/anchor not unique/);

    const after = fs.readFileSync(targetPath, 'utf8');
    expect(after).toBe(before); // byte-identical: rejected before any write
  });

  test('restoration holds after a KILLED mutation (the success path) too', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'src/guarded.js': 'module.exports.add = function add(a, b) { return a + b; };\n'
      },
      headFiles: {
        'tests/unit/real2.test.js':
          "const { add } = require('../../src/guarded.js');\n" +
          "test('real2', () => { expect(add(2, 3)).toBe(5); });\n",
        'tools/floor/mutations/real2.json': JSON.stringify(
          [
            {
              label: 'real2: add() is genuinely guarded',
              file: 'src/guarded.js',
              find: 'return a + b;',
              replace: 'return a - b;',
              specs: ['tests/unit/real2.test.js'],
              expect_fail: ['real2']
            }
          ],
          null,
          2
        )
      }
    });
    const targetPath = path.join(repoRoot, 'src/guarded.js');
    const before = fs.readFileSync(targetPath, 'utf8');

    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).toBe(0);
    expect(json.ok).toBe(true);
    expect(json.mutation_proof.mutations[0].killed).toBe(true);

    const after = fs.readFileSync(targetPath, 'utf8');
    expect(after).toBe(before); // byte-identical: restored even though it went red as designed
  });

  test('restoration holds after a SURVIVING mutant (a failure path) too', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'src/guarded.js': 'module.exports.add = function add(a, b) { return a + b; };\n'
      },
      headFiles: {
        'tests/unit/vacuous2.test.js': "test('vacuous2', () => { expect(true).toBe(true); });\n",
        'tools/floor/mutations/vacuous2.json': JSON.stringify(
          [
            {
              label: 'vacuous2: another fake guard',
              file: 'src/guarded.js',
              find: 'return a + b;',
              replace: 'return a - b;',
              specs: ['tests/unit/vacuous2.test.js'],
              expect_fail: ['vacuous2']
            }
          ],
          null,
          2
        )
      }
    });
    const targetPath = path.join(repoRoot, 'src/guarded.js');
    const before = fs.readFileSync(targetPath, 'utf8');

    const { rc } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);

    const after = fs.readFileSync(targetPath, 'utf8');
    expect(after).toBe(before);
  });
});

describe('grouped baselines and copy-isolated mutation workers', () => {
  function sharedSpecFixture({ redBaseline = false } = {}) {
    return {
      baseFiles: {
        'src/left.js': 'module.exports.left = () => 1;\n',
        'src/right.js': 'module.exports.right = () => 2;\n'
      },
      headFiles: {
        'tests/unit/shared-baseline.test.js':
          "const { left } = require('../../src/left.js');\n" +
          "const { right } = require('../../src/right.js');\n" +
          "test('shared baseline observes both guarded values', () => {\n" +
          '  expect(left()).toBe(1);\n' +
          (redBaseline ? '  expect(right()).toBe(99);\n' : '  expect(right()).toBe(2);\n') +
          '});\n',
        'tools/floor/mutations/shared.json': JSON.stringify(
          [
            {
              label: 'left guard',
              file: 'src/left.js',
              find: '=> 1',
              replace: '=> 0',
              specs: ['tests/unit/shared-baseline.test.js'],
              expect_fail: ['shared baseline observes both guarded values']
            },
            {
              label: 'right guard',
              file: 'src/right.js',
              find: '=> 2',
              replace: '=> 0',
              specs: ['tests/unit/shared-baseline.test.js'],
              expect_fail: ['shared baseline observes both guarded values']
            }
          ],
          null,
          2
        )
      }
    };
  }

  test('one green baseline is reused by every entry with the same runner, target set, and cwd', () => {
    const { repoRoot, baseSha } = buildFixtureRepo(sharedSpecFixture());
    const { rc, json } = runMutationProof(repoRoot, baseSha, [], { FLOOR_MUTATION_WORKERS: '1' });

    expect(rc).toBe(0);
    const proof = json.mutation_proof;
    expect(proof.baselines).toHaveLength(1);
    expect(proof.baselines[0]).toMatchObject({
      runner: 'jest',
      package_set: ['tests/unit/shared-baseline.test.js'],
      cwd: '.',
      entry_count: 2,
      ok: true,
      tree_unmutated: true
    });
    expect(proof.mutations.map((mutation) => mutation.baseline_group)).toEqual([0, 0]);
    expect(proof.mutations.every((mutation) => mutation.baseline_green && mutation.killed)).toBe(true);
  });

  test('one red shared baseline fails every dependent entry without running either mutant', () => {
    const { repoRoot, baseSha } = buildFixtureRepo(sharedSpecFixture({ redBaseline: true }));
    const { rc, json } = runMutationProof(repoRoot, baseSha, [], { FLOOR_MUTATION_WORKERS: '2' });

    expect(rc).not.toBe(0);
    const proof = json.mutation_proof;
    expect(proof.baselines).toHaveLength(1);
    expect(proof.baselines[0]).toMatchObject({ ok: false, tree_unmutated: true, entry_count: 2 });
    for (const mutation of proof.mutations) {
      expect(mutation.baseline_group).toBe(0);
      expect(mutation.baseline_green).toBeUndefined();
      expect(mutation.error).toMatch(/baseline \(unmutated\) is not green/);
      expect(mutation.baseline_failing).toContain('shared baseline observes both guarded values');
    }
  });

  test('parallel and serial workers return an identical ordered mutation receipt', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'src/first.js': 'module.exports.first = () => 1;\n',
        'src/second.js': 'module.exports.second = () => 2;\n'
      },
      headFiles: {
        'tests/unit/first-parallel.test.js':
          "const { first } = require('../../src/first.js');\n" +
          "test('first parallel guard', () => { expect(first()).toBe(1); });\n",
        'tests/unit/second-parallel.test.js':
          "const { second } = require('../../src/second.js');\n" +
          "test('second parallel guard', () => { expect(second()).toBe(2); });\n",
        'tools/floor/mutations/parallel.json': JSON.stringify(
          [
            {
              label: 'first independent package',
              file: 'src/first.js',
              find: '=> 1',
              replace: '=> 0',
              specs: ['tests/unit/first-parallel.test.js'],
              expect_fail: ['first parallel guard']
            },
            {
              label: 'second independent package',
              file: 'src/second.js',
              find: '=> 2',
              replace: '=> 0',
              specs: ['tests/unit/second-parallel.test.js'],
              expect_fail: ['second parallel guard']
            }
          ],
          null,
          2
        )
      }
    });

    const serial = runMutationProof(repoRoot, baseSha, [], { FLOOR_MUTATION_WORKERS: '1' });
    const parallel = runMutationProof(repoRoot, baseSha, [], { FLOOR_MUTATION_WORKERS: '2' });

    expect(serial.rc).toBe(0);
    expect(parallel.rc).toBe(0);
    expect(parallel.json.mutation_proof).toEqual(serial.json.mutation_proof);
  });
});

describe('§V8 — the forgery seam declares itself', () => {
  test('a FLOOR_*_CMD override marks the run synthetic and --require-mutation-proof refuses outright, regardless of everything else', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'src/guarded.js': 'module.exports.add = function add(a, b) { return a + b; };\n'
      },
      headFiles: {
        'tests/unit/real3.test.js':
          "const { add } = require('../../src/guarded.js');\n" +
          "test('real3', () => { expect(add(2, 3)).toBe(5); });\n",
        'tools/floor/mutations/real3.json': JSON.stringify(
          [
            {
              label: 'real3: genuinely guarded',
              file: 'src/guarded.js',
              find: 'return a + b;',
              replace: 'return a - b;',
              specs: ['tests/unit/real3.test.js'],
              expect_fail: ['real3']
            }
          ],
          null,
          2
        )
      }
    });

    function findJestBin(startDir) {
      let dir = startDir;
      for (;;) {
        const candidate = path.join(dir, 'node_modules', '.bin', 'jest');
        if (fs.existsSync(candidate)) return candidate;
        const parent = path.dirname(dir);
        if (parent === dir) return undefined;
        dir = parent;
      }
    }
    const jestBin = findJestBin(process.cwd());
    expect(jestBin).toBeTruthy();

    let out;
    let rc = 0;
    try {
      out = execFileSync(
        floorSh,
        ['--repo-root', repoRoot, '--require-mutation-proof', '--base', baseSha, '--json'],
        { encoding: 'utf8', env: { ...process.env, PATH: pathWithStubCodex(), FLOOR_JEST_CMD: jestBin } }
      );
    } catch (e) {
      rc = e.status;
      out = e.stdout;
    }
    const json = JSON.parse(out);
    expect(json.synthetic).toBe(true);
    expect(rc).not.toBe(0);
    expect(json.ok).toBe(false);
    expect(json.mutation_proof.ok).toBe(false);
    expect(json.mutation_proof.error).toMatch(/refused: synthetic run/);
  });

  test('a dirty tree also refuses --require-mutation-proof outright (§D9)', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {
        'tests/unit/stable.test.js': "test('stable', () => { expect(1).toBe(1); });\n"
      }
    });
    fs.writeFileSync(path.join(repoRoot, 'uncommitted.txt'), 'dirty\n');

    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    expect(json.dirty).toBe(true);
    expect(json.mutation_proof.error).toMatch(/refused: dirty tree/);
  });
});

describe('an entry may stand somewhere other than the repo root', () => {
  const anchorFixture = {
    baseFiles: {
      'src/anchor.js':
        "const path = require('path');\n" +
        'module.exports.anchor = function anchor() {\n' +
        "  return path.resolve(__dirname, '..');\n" +
        '};\n',
      'sub/placeholder.txt': 'a directory to stand in\n'
    },
    headTest: {
      'tests/unit/anchor.test.js':
        "const path = require('path');\n" +
        "const { anchor } = require('../../src/anchor.js');\n" +
        "test('anchor is the repo root wherever it is invoked from', () => {\n" +
        "  expect(anchor()).toBe(path.resolve(__dirname, '../..'));\n" +
        '});\n'
    }
  };

  function anchorEntry(extra) {
    return JSON.stringify(
      [
        {
          label: 'the anchor is re-derived from cwd instead of __dirname',
          file: 'src/anchor.js',
          find: "path.resolve(__dirname, '..')",
          replace: 'path.resolve(process.cwd())',
          specs: ['tests/unit/anchor.test.js'],
          expect_fail: ['anchor is the repo root wherever it is invoked from'],
          ...extra
        }
      ],
      null,
      2
    );
  }

  test('the control: run from the repo root, the cwd-sensitivity mutation is UNKILLABLE', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: anchorFixture.baseFiles,
      headFiles: {
        ...anchorFixture.headTest,
        'tools/floor/mutations/sample0216-root.json': anchorEntry({})
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    const m = json.mutation_proof.mutations[0];
    expect(m.baseline_green).toBe(true);
    expect(m.killed).toBe(false);
    expect(m.error).toMatch(/MUTANT SURVIVED/);
    expect(rc).not.toBe(0);
    expect(json.mutation_proof.ok).toBe(false);
  });

  test('the fix: the SAME mutation, run from a subdirectory, is killed by the pre-registered test', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: anchorFixture.baseFiles,
      headFiles: {
        ...anchorFixture.headTest,
        'tools/floor/mutations/sample0216-sub.json': anchorEntry({ cwd: 'sub' })
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    const m = json.mutation_proof.mutations[0];
    expect(m.cwd).toBe('sub');
    expect(m.baseline_green).toBe(true);
    expect(m.ok).toBe(true);
    expect(m.killed).toBe(true);
    expect(m.observed_failing).toContain('anchor is the repo root wherever it is invoked from');
    expect(rc).toBe(0);
    expect(json.mutation_proof.ok).toBe(true);
  });

  test('an entry cwd that escapes the repo root is refused, not clamped', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: anchorFixture.baseFiles,
      headFiles: {
        ...anchorFixture.headTest,
        'tools/floor/mutations/sample0216-escape.json': anchorEntry({ cwd: '../..' })
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    expect(json.mutation_proof.ok).toBe(false);
    expect(json.mutation_proof.mutations[0].error).toMatch(/escapes the repo root/);
  });

  test('an entry cwd that does not exist is a named refusal, not a traceback', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: anchorFixture.baseFiles,
      headFiles: {
        ...anchorFixture.headTest,
        'tools/floor/mutations/sample0216-missing.json': anchorEntry({ cwd: 'no/such/dir' })
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    expect(json.mutation_proof.ok).toBe(false);
    expect(json.mutation_proof.mutations[0].error).toMatch(/is not a directory under the repo root/);
  });
});

describe('a Go test file is proven by a Go runner, or not proven at all', () => {
  const goFixture = {
    baseFiles: {
      'go.mod': 'module floorfixture\n\ngo 1.24\n',
      'guard/guard.go': 'package guard\n\n// Add is the guarded site.\nfunc Add(a, b int) int {\n\treturn a + b\n}\n',
      'internal/peer/driver/gemini/ceiling.go': FAKE_CEILING_GO,
      'tests/unit/present.test.js': "test('the fixture has a jest suite', () => { expect(1).toBe(1); });\n"
    },
    headTest: {
      'guard/guard_test.go':
        'package guard\n\nimport "testing"\n\n' +
        'func TestAdd(t *testing.T) {\n\tif got := Add(2, 3); got != 5 {\n\t\tt.Fatalf("Add(2,3) = %d, want 5", got)\n\t}\n}\n'
    }
  };

  const goEntry = (over = {}) =>
    JSON.stringify(
      [
        {
          label: 'the guarded site returns a product instead of a sum',
          file: 'guard/guard.go',
          find: 'return a + b',
          replace: 'return a * b',
          runner: 'go',
          specs: ['guard/guard_test.go'],
          expect_fail: ['floorfixture/guard.TestAdd'],
          ...over
        }
      ],
      null,
      2
    );

  test('a changed *_test.go with no entry naming it is UNCOVERED — at HEAD it was not even looked at', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: {},
      headFiles: {
        'guard/guard_test.go': 'package guard\n\nimport "testing"\n\nfunc TestAdd(t *testing.T) {}\n'
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    expect(json.mutation_proof.ok).toBe(false);
    expect(json.mutation_proof.uncovered).toEqual(['guard/guard_test.go']);
  });

  test('a go entry kills its mutant and reports the failure fully qualified', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: goFixture.baseFiles,
      headFiles: {
        ...goFixture.headTest,
        'tools/floor/mutations/go5km.json': goEntry()
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha, [], {
      ...withFakeAgyOnPath(),
      FLOOR_TEST_AGY_PIN_PLATFORM: 'darwin'
    });
    expect(json.mutation_proof.ok).toBe(true);
    expect(json.agy_pin_drift.status).toBe('ok');
    expect(rc).toBe(0);
    const m = json.mutation_proof.mutations[0];
    expect(m.runner).toBe('go');
    expect(m.baseline_green).toBe(true);
    expect(m.killed).toBe(true);
    expect(m.observed_failing).toContain('floorfixture/guard.TestAdd');
  });

  test('a bare test name in expect_fail is not enough — the package must be named', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: goFixture.baseFiles,
      headFiles: {
        ...goFixture.headTest,
        'tools/floor/mutations/go5km-bare.json': goEntry({ expect_fail: ['TestAdd'] })
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    const m = json.mutation_proof.mutations[0];
    expect(m.killed).toBe(false);
    expect(m.missing_expected_fail).toEqual(['TestAdd']);
    expect(m.observed_failing).toContain('floorfixture/guard.TestAdd');
  });

  test('an entry may not claim a *_test.go spec under the jest runner', () => {
    const { repoRoot, baseSha } = buildFixtureRepo({
      baseFiles: goFixture.baseFiles,
      headFiles: {
        ...goFixture.headTest,
        'tools/floor/mutations/go5km-wrong.json': goEntry({ runner: 'jest' })
      }
    });
    const { rc, json } = runMutationProof(repoRoot, baseSha);
    expect(rc).not.toBe(0);
    expect(json.mutation_proof.ok).toBe(false);
    expect(json.mutation_proof.mutations[0].error).toMatch(/only the 'go' runner can run/);
  });
});

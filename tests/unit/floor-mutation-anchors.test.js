import { afterAll, describe, expect, test } from '@jest/globals';
import { execFileSync, spawnSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { buildFixtureRepo, cleanupFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';

const checker = path.resolve(process.cwd(), 'tools/floor/check_mutation_anchors.py');
const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');
const fixtureSHA = 'deadbeef00000000000000000000000000000000';
const checkerScratch = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-anchors-'));
const checkerGoCache = path.join(checkerScratch, 'go-build');
const checkerGoTmp = path.join(checkerScratch, 'go-tmp');
afterAll(() => fs.rmSync(checkerScratch, { recursive: true, force: true }));

function checkerEnv(env = {}) {
  fs.mkdirSync(checkerGoCache, { recursive: true });
  fs.mkdirSync(checkerGoTmp, { recursive: true });
  return { ...process.env, GOCACHE: checkerGoCache, GOTMPDIR: checkerGoTmp, ...env };
}

function writeFixtureTable(repoRoot, rotted = true) {
  fs.mkdirSync(path.join(repoRoot, 'tools/floor/mutations'), { recursive: true });
  fs.mkdirSync(path.join(repoRoot, 'src'), { recursive: true });
  fs.writeFileSync(path.join(repoRoot, 'src/guarded.js'), 'export const guarded = "anchor";\n');
  fs.writeFileSync(
    path.join(repoRoot, 'tools/floor/mutations/table.json'),
    JSON.stringify([
      {
        label: 'clean entry',
        file: 'src/guarded.js',
        find: 'export const guarded = "anchor";',
      },
      {
        label: 'rotted entry',
        file: 'src/guarded.js',
        find: rotted ? 'export const guarded = "former anchor";' : 'export const guarded = "anchor";',
      },
    ], null, 2),
  );
}

function check(repoRoot, ...args) {
  return spawnSync('python3', ['-I', checker, ...args, repoRoot], { encoding: 'utf8', env: checkerEnv() });
}

function checkWithEnv(repoRoot, env, ...args) {
  return spawnSync('python3', ['-I', checker, ...args, repoRoot], {
    encoding: 'utf8',
    env: checkerEnv(env),
  });
}

function runFloor(repoRoot, script = floorSh, { args = ['--no-git', '--sha', fixtureSHA], env = {} } = {}) {
  try {
    const stdout = execFileSync(
      script,
      ['--repo-root', repoRoot, ...args, '--json'],
      { encoding: 'utf8', env: { ...process.env, ...env } },
    );
    return { rc: 0, json: JSON.parse(stdout) };
  } catch (error) {
    return { rc: error.status, json: JSON.parse(error.stdout) };
  }
}

function floorWithBrokenAnchorChecker(repoRoot) {
  const fixtureFloorDir = path.join(repoRoot, 'tools/floor');
  fs.mkdirSync(path.dirname(fixtureFloorDir), { recursive: true });
  fs.cpSync(path.resolve(process.cwd(), 'tools/floor'), fixtureFloorDir, { recursive: true });
  fs.writeFileSync(
    path.join(fixtureFloorDir, 'check_mutation_anchors.py'),
    '#!/usr/bin/env python3\nimport sys\nprint("partial, not JSON")\nraise SystemExit(7)\n',
  );
  // The copied floor script deliberately treats the fixture as its own root,
  // so give it the test runner Jest already uses without fetching anything.
  fs.symlinkSync(path.resolve(process.cwd(), 'node_modules'), path.join(repoRoot, 'node_modules'), 'dir');
  return path.join(fixtureFloorDir, 'floor.sh');
}

describe('whole-table mutation anchors', () => {
  test('rejects an exact duplicate across tables and permits different proof on the same anchor', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchor-duplicates-'));
    try {
      writeFixtureTable(repoRoot, false);
      const dir = path.join(repoRoot, 'tools/floor/mutations');
      fs.mkdirSync(path.join(repoRoot, 'tests'));
      fs.writeFileSync(path.join(repoRoot, 'tests/a.test.js'), "test('assertion A', () => {});");
      fs.writeFileSync(path.join(repoRoot, 'tests/b.test.js'), "test('assertion B', () => {});");
      const original = {
        label: 'same label',
        file: 'src/guarded.js',
        find: 'export const guarded = "anchor";',
        replace: 'export const guarded = "changed";',
        specs: ['tests/a.test.js'],
        expect_fail: ['assertion A'],
      };
      const reordered = Object.fromEntries(Object.entries(original).reverse());
      fs.writeFileSync(path.join(dir, 'a.json'), JSON.stringify([original]));
      const second = path.join(dir, 'b.json');
      fs.writeFileSync(second, JSON.stringify([reordered]));
      const duplicate = check(repoRoot);
      expect(duplicate.status).toBe(1);
      expect(duplicate.stderr).toContain('b.json [same label]');
      expect(duplicate.stderr).toContain('duplicate mutation already declared in a.json entry 1');

      fs.writeFileSync(second, JSON.stringify([{
        ...reordered,
        specs: ['tests/b.test.js'],
        expect_fail: ['assertion B'],
      }]));
      const distinct = check(repoRoot);
      expect(distinct.status).toBe(0);
      expect(distinct.stdout).toMatch(/4 entries checked/);
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  });

  test('checks expected test names in the runner’s packages and suites without executing them', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-names-'));
    try {
      writeFixtureTable(repoRoot, false);
      const file = (name, text) => fs.writeFileSync(path.join(repoRoot, name), text);
      const go = { runner: 'go', specs: ['src/guard_test.go'] };
      const jest = { runner: 'jest', specs: ['src/guard.test.js'] };
      const entry = (label, spec, ...names) => ({
        file: 'src/guarded.js', find: 'export const guarded = "anchor";',
        ...spec, label, expect_fail: names,
      });
      file('go.mod', 'module "example.com/names"\n\ngo 1.24\n');
      fs.mkdirSync(path.join(repoRoot, 'src', 'status'));
      file('src/status/state.go', 'package status\n type State string\n const Ready State = "ready"\n const Gone State = "gone"\n');
      file('src/control.go', 'package guard\n type Action string\n const Continue Action = "continue"\n');
      file('src/guard_test.go', `package guard
import "testing"
import "example.com/names/src/status"
func TestReal(t *testing.T) { t.Run("two words", func(t *testing.T){}) }
func TestState(t *testing.T) {
  for _, state := range []status.State{status.Ready, status.Gone} { t.Run(string(state),func(t *testing.T){}) }
}
func TestAction(t *testing.T) {
  for _, action := range []Action{Continue} { t.Run(string(action),func(t *testing.T){}) }
}
func TestComputed(t *testing.T) { t.Run(unknown(), func(t *testing.T){}) }
func TestTable(t *testing.T) {
  for _, item := range []struct{title string}{{"case one"}, {title: "case two"}} {
    t.Run(item.title, func(t *testing.T){})
  }
} // func TestComment(t *testing.T) {}
var sample = "func TestString(t *testing.T) {}"
type harness struct{}
func (harness) TestMethod(t *testing.T) {}
func TestWrongSignature() {}
`);
      file('src/other_windows_test.go', `//go:build windows && special

package guard_test
import tt "testing"
func TestSibling(t *tt.T) { panic("do not run the suite") }
`);
      fs.mkdirSync(path.join(repoRoot, 'schemas'));
      file('schemas/current.json', '{}');
      file('schemas/ignored.txt', '');
      file('src/guard.test.js', `throw Error("the guard must never evaluate specs");
const repoRoot = path.resolve(process.cwd());
const schemasDir = path.join(repoRoot, 'schemas');
const files = fs.readdirSync(schemasDir).filter(f => f.endsWith('.json')).sort();
test.each(files)('schema %s exists', () => {});
describe('outer', () => {
  describe('inner', () => { it('kept', () => {}); });
  test.each(['one','two'])('case %s', () => {});
  const describeSeats = enabled ? describe : describe.skip;
  describeSeats('group', () => { for (const seat of ['first', 'second']) test(\`seat \${seat}\`, () => {}); });
  const choices = ['red', 'blue'];
  test.each(choices)('color %s', () => {});
  test.each(computed())('computed %s', () => {});
  test(\`both \${choices.join(' and ')}\`, () => {}); // test('lost', () => {})
});`);
      const pkg = 'example.com/names/src.';
      const good = [
        entry('generated states', go, pkg + 'TestState/ready', pkg + 'TestAction/continue'),
        entry('listed file', jest, 'schema current.json exists'),
        entry('package siblings', go, pkg + 'TestSibling', pkg + 'TestReal/two_words', pkg + 'TestTable/case_two'),
        entry('suite path', jest, 'outer inner kept', 'outer case one', 'outer color blue', 'outer group seat second', 'outer both red and blue'),
      ];
      const bad = [
        ...['TestGone','TestString','TestComment','TestMethod','TestWrongSignature','TestReal/gone'].map(name => entry(name, go, pkg + name)),
        entry('wrong package', go, 'example.com/elsewhere.TestReal'),
        entry('one of two missing', go, pkg + 'TestReal', pkg + 'TestRenamed'),
        entry('wrong suite', jest, 'outer kept'),
        entry('renamed enum', go, pkg + 'TestState/waiting'),
        entry('renamed action', go, pkg + 'TestAction/run'),
        entry('absent schema', jest, 'schema renamed.json exists'),
        entry('filtered case', jest, 'schema ignored.txt exists'),
        entry('missing title in loop', jest, 'outer group seat third'),
        entry('missing named row', jest, 'outer color black'),
        entry('missing joined value', jest, 'outer both red and green'),
        entry('missing case', jest, 'outer case three'),
        entry('missing row', go, pkg + 'TestTable/case_three'),
        entry('unresolved Go', go, pkg + 'TestComputed/unknown'),
        entry('unresolved Jest', jest, 'outer computed unknown'),
        entry('comment', jest, 'outer lost'),
        entry('absent spec', { ...jest, specs: ['src/gone.test.js'] }, 'outer inner kept'),
      ];
      const run = entries => {
        file('tools/floor/mutations/names.json', JSON.stringify(entries));
        return checkWithEnv(repoRoot, { GOCACHE: process.env.GOCACHE || '' }, '--json');
      };
      const mixed = run([...good, ...bad]);
      expect(mixed.status).toBe(1);
      const receipt = JSON.parse(mixed.stdout);
      expect(receipt.compile).toBe(false);
      expect(receipt.rotted.map(item => item.label).sort()).toEqual(bad.map(item => item.label).sort());
      expect(mixed.stderr).toContain('names.json [one of two missing]');
      expect(mixed.stderr).toContain(pkg + 'TestRenamed');
      expect(mixed.stderr).toContain('outer kept');
      expect(mixed.stderr).toContain('cannot resolve generated test');
      expect(mixed.stderr).toContain('TestComputed/unknown');
      expect(mixed.stderr).toContain('outer computed unknown');
      expect(run(good).status).toBe(0);
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  }, 90000);

  test('reports a rotted entry by table filename and label, while a clean sibling does not mask it', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchor-check-'));
    try {
      writeFixtureTable(repoRoot, true);
      const rotted = check(repoRoot);
      expect(rotted.status).toBe(1);
      expect(rotted.stderr).toContain('table.json [rotted entry]');
      expect(rotted.stderr).toMatch(/found 0x/);
      expect(rotted.stderr).not.toContain('clean entry');

      writeFixtureTable(repoRoot, false);
      const repaired = check(repoRoot);
      expect(repaired.status).toBe(0);
      expect(repaired.stdout).toMatch(/2 entries checked/);
      const unchanged = check(repoRoot, '--json');
      expect(JSON.parse(unchanged.stdout).compile).toBe(false);
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  });

  test('reports an unreadable source as a rotted entry instead of crashing before JSON output', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchor-decode-'));
    try {
      writeFixtureTable(repoRoot, false);
      fs.writeFileSync(path.join(repoRoot, 'src/guarded.js'), Buffer.from([0xff, 0xfe]));
      const result = spawnSync('python3', ['-I', checker, '--json', repoRoot], { encoding: 'utf8' });
      expect(result.status).toBe(1);
      const receipt = JSON.parse(result.stdout);
      expect(receipt).toMatchObject({
        ok: false,
        checked: 2,
        rotted: [
          expect.objectContaining({ table: 'table.json', label: 'clean entry', file: 'src/guarded.js' }),
          expect.objectContaining({ table: 'table.json', label: 'rotted entry', file: 'src/guarded.js' }),
        ],
      });
      for (const entry of receipt.rotted) expect(entry.error).toMatch(/cannot read .* as UTF-8/);
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  });

  test('always records whether compile ran, including when there are no mutation tables', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchor-empty-'));
    try {
      const ordinary = check(repoRoot, '--json');
      expect(ordinary.status).toBe(0);
      expect(JSON.parse(ordinary.stdout)).toMatchObject({ ok: true, checked: 0, compile: false });

      const compiled = check(repoRoot, '--compile', '--json');
      expect(compiled.status).toBe(0);
      expect(JSON.parse(compiled.stdout)).toMatchObject({ ok: true, checked: 0, compile: true });
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  });

  test('--compile rejects non-building Go mutants and invalid JavaScript without changing source files', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchor-compile-'));
    try {
      fs.mkdirSync(path.join(repoRoot, 'tools/floor/mutations'), { recursive: true });
      fs.mkdirSync(path.join(repoRoot, 'guard'), { recursive: true });
      fs.mkdirSync(path.join(repoRoot, 'src'), { recursive: true });
      fs.writeFileSync(path.join(repoRoot, 'go.mod'), 'module compilefixture\n\ngo 1.21\n');
      fs.writeFileSync(path.join(repoRoot, 'package.json'), '{"type":"module"}\n');
      fs.writeFileSync(
        path.join(repoRoot, 'guard/guard.go'),
        'package guard\n\nfunc guarded() int {\n\tvalue := 1\n\t_ = value\n\treturn 1\n}\n',
      );
      fs.writeFileSync(
        path.join(repoRoot, 'guard/guard_test.go'),
        'package guard\n\nimport "testing"\n\nfunc TestGuard(t *testing.T) { if guarded() != 1 { t.Fatal("bad result") } }\n',
      );
      fs.writeFileSync(path.join(repoRoot, 'src/guarded.js'), 'export const guarded = "anchor";\n');
      fs.writeFileSync(path.join(repoRoot, 'src/guarded.py'), 'def guarded():\n    return 1\n');
      const table = [
        {
          label: 'unused Go local',
          file: 'guard/guard.go',
          find: '_ = value',
          replace: '// removed',
          runner: 'go',
          specs: ['guard/guard_test.go'],
        },
        {
          label: 'building Go mutant',
          file: 'guard/guard.go',
          find: 'return 1',
          replace: 'return value',
          runner: 'go',
          specs: ['guard/guard_test.go'],
        },
        {
          label: 'invalid JavaScript mutant',
          file: 'src/guarded.js',
          find: 'const guarded = "anchor";',
          replace: 'const guarded = ;',
          runner: 'jest',
          specs: ['tests/unit/fixture.test.js'],
        },
        {
          label: 'invalid Python mutant',
          file: 'src/guarded.py',
          find: 'return 1',
          replace: 'return (',
          runner: 'jest',
          specs: ['tests/unit/fixture.test.js'],
        },
      ];
      fs.writeFileSync(
        path.join(repoRoot, 'tools/floor/mutations/table.json'),
        JSON.stringify(table, null, 2),
      );
      const snapshot = () => {
        const files = {};
        const visit = (directory) => {
          for (const item of fs.readdirSync(directory, { withFileTypes: true })) {
            const fullPath = path.join(directory, item.name);
            if (item.isDirectory()) visit(fullPath);
            else files[path.relative(repoRoot, fullPath)] = fs.readFileSync(fullPath);
          }
        };
        visit(repoRoot);
        return files;
      };
      const before = snapshot();

      const result = check(repoRoot, '--compile', '--json');
      expect(result.status).toBe(1);
      const receipt = JSON.parse(result.stdout);
      expect(receipt.rotted).toEqual(expect.arrayContaining([
        expect.objectContaining({
          table: 'table.json',
          label: 'unused Go local',
          error: 'mutant does not compile',
          detail: expect.stringMatching(/declared and not used/),
        }),
        expect.objectContaining({
          table: 'table.json',
          label: 'invalid JavaScript mutant',
          error: 'mutant does not compile',
          detail: expect.stringMatching(/SyntaxError/),
        }),
        expect.objectContaining({
          table: 'table.json',
          label: 'invalid Python mutant',
          error: 'mutant does not compile',
          detail: expect.stringMatching(/SyntaxError/),
        }),
      ]));
      expect(receipt.rotted).not.toEqual(expect.arrayContaining([
        expect.objectContaining({ label: 'building Go mutant' }),
      ]));
      expect(snapshot()).toEqual(before);

      const human = check(repoRoot, '--compile');
      expect(human.status).toBe(1);
      expect(human.stderr).toContain('declared and not used');
      expect(human.stderr).toMatch(/SyntaxError/);
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  });

  test('--compile exits zero for a fixture whose Go mutant builds', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchor-building-'));
    try {
      fs.mkdirSync(path.join(repoRoot, 'tools/floor/mutations'), { recursive: true });
      fs.mkdirSync(path.join(repoRoot, 'guard'), { recursive: true });
      fs.writeFileSync(path.join(repoRoot, 'go.mod'), 'module compilefixture\n\ngo 1.21\n');
      fs.writeFileSync(
        path.join(repoRoot, 'guard/guard.go'),
        'package guard\n\nfunc guarded() int {\n\tvalue := 1\n\treturn value\n}\n',
      );
      fs.writeFileSync(
        path.join(repoRoot, 'guard/guard_test.go'),
        'package guard\n\nimport "testing"\n\nfunc TestGuard(t *testing.T) { if guarded() != 1 { t.Fatal("bad result") } }\n',
      );
      fs.writeFileSync(
        path.join(repoRoot, 'tools/floor/mutations/table.json'),
        JSON.stringify([{
          label: 'building Go mutant',
          file: 'guard/guard.go',
          find: 'return value',
          replace: 'return value + 0',
          runner: 'go',
          specs: ['guard/guard_test.go'],
        }]),
      );

      const result = check(repoRoot, '--compile', '--json');
      expect(result.status).toBe(0, result.stderr);
      expect(JSON.parse(result.stdout)).toMatchObject({ ok: true, compile: true, rotted: [] });
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  });

  test('treats a JavaScript baseline that node cannot parse as not applicable', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchor-node-baseline-'));
    try {
      fs.mkdirSync(path.join(repoRoot, 'tools/floor/mutations'), { recursive: true });
      fs.mkdirSync(path.join(repoRoot, 'src'), { recursive: true });
      fs.writeFileSync(path.join(repoRoot, 'src/transformed.js'), 'const guarded: string = "anchor";\n');
      fs.writeFileSync(
        path.join(repoRoot, 'tools/floor/mutations/table.json'),
        JSON.stringify([{
          label: 'Babel syntax has no node parser claim',
          file: 'src/transformed.js',
          find: 'guarded: string = "anchor"',
          replace: 'guarded: string = ;',
          runner: 'jest',
          specs: ['tests/unit/fixture.test.js'],
        }]),
      );

      const result = check(repoRoot, '--compile', '--json');
      expect(result.status).toBe(0, result.stderr);
      expect(JSON.parse(result.stdout)).toMatchObject({ ok: true, compile: true, rotted: [] });
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  });

  test('compiles a symlinked Go root with a real PWD, entry cwd, goos, and selected binary', () => {
    const container = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchor-symlink-'));
    const repoRoot = path.join(container, 'real-repo');
    const linkedRoot = path.join(container, 'linked-repo');
    try {
      const hostGoos = spawnSync('go', ['env', 'GOOS'], { encoding: 'utf8' });
      expect(hostGoos.status).toBe(0, hostGoos.stderr);
      const goos = hostGoos.stdout.trim();
      fs.mkdirSync(path.join(repoRoot, 'tools/floor/mutations'), { recursive: true });
      fs.mkdirSync(path.join(repoRoot, 'nested/guard'), { recursive: true });
      fs.writeFileSync(path.join(repoRoot, 'go.mod'), 'module parentfixture\n\ngo 1.21\n');
      fs.writeFileSync(path.join(repoRoot, 'nested/go.mod'), 'module nestedfixture\n\ngo 1.21\n');
      fs.writeFileSync(
        path.join(repoRoot, 'nested/guard/guard.go'),
        'package guard\n\nfunc guarded() int {\n\tvalue := 1\n\treturn value\n}\n',
      );
      fs.writeFileSync(
        path.join(repoRoot, 'nested/guard/guard_test.go'),
        'package guard\n\nimport "testing"\n\nfunc TestGuard(t *testing.T) { if guarded() != 1 { t.Fatal("bad result") } }\n',
      );
      fs.writeFileSync(
        path.join(repoRoot, 'tools/floor/mutations/table.json'),
        JSON.stringify([
          {
            label: 'symlinked Go overlay remains active',
            file: 'nested/guard/guard.go',
            find: 'return value',
            replace: 'return value + 0',
            runner: 'go',
            cwd: 'nested',
            goos: [goos],
            specs: ['nested/guard/guard_test.go'],
          },
          {
            label: 'other-platform Go entry is skipped like the engine',
            file: 'nested/guard/guard.go',
            find: 'return value',
            replace: 'return 1',
            runner: 'go',
            cwd: 'nested',
            goos: [goos === 'darwin' ? 'linux' : 'darwin'],
            specs: ['nested/guard/guard_test.go'],
          },
        ]),
      );
      const goLog = path.join(container, 'go-log.jsonl');
      const fakeGo = path.join(container, 'selected-go');
      fs.writeFileSync(fakeGo, [
        '#!/usr/bin/env python3',
        'import json, os, sys',
        'with open(os.environ["GO_LOG"], "a") as log:',
        '    log.write(json.dumps({"args": sys.argv[1:], "pwd": os.environ.get("PWD")}) + "\\n")',
        'os.execvp("go", ["go", *sys.argv[1:]])',
      ].join('\n'));
      fs.chmodSync(fakeGo, 0o755);
      fs.symlinkSync(repoRoot, linkedRoot, 'dir');

      const result = checkWithEnv(linkedRoot, {
        PWD: linkedRoot,
        FLOOR_MUTATE_GO_CMD: fakeGo,
        GO_LOG: goLog,
      }, '--compile', '--json');
      expect(result.status).toBe(0, result.stderr);
      expect(JSON.parse(result.stdout)).toMatchObject({ ok: true, compile: true, rotted: [] });
      const invocations = fs.readFileSync(goLog, 'utf8').trim().split('\n').map(line => JSON.parse(line));
      expect(invocations.some(invocation => invocation.args[0] === 'env')).toBe(true);
      expect(invocations.some(invocation => invocation.args[0] === 'test')).toBe(true);
      expect(invocations.every(invocation => invocation.pwd === fs.realpathSync(path.join(repoRoot, 'nested')))).toBe(true);
    } finally {
      fs.rmSync(container, { recursive: true, force: true });
    }
  });

  test('type-checks a large table in one pass and still reports the mutant that does not build', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchor-type-check-'));
    try {
      fs.mkdirSync(path.join(repoRoot, 'tools/floor/mutations'), { recursive: true });
      fs.mkdirSync(path.join(repoRoot, 'guard'), { recursive: true });
      fs.writeFileSync(path.join(repoRoot, 'go.mod'), 'module typecheckfixture\n\ngo 1.21\n');
      const lines = Array.from({ length: 9 }, (_, i) => `func guarded${i}() int { return ${i} }`);
      fs.writeFileSync(path.join(repoRoot, 'guard/guard.go'), `package guard\n\n${lines.join('\n')}\n`);
      fs.writeFileSync(
        path.join(repoRoot, 'guard/guard_test.go'),
        'package guard\n\nimport "testing"\n\nfunc TestGuard(t *testing.T) { _ = guarded0() }\n',
      );
      fs.writeFileSync(
        path.join(repoRoot, 'tools/floor/mutations/table.json'),
        JSON.stringify(lines.map((line, i) => ({
          label: `mutant ${i}`,
          file: 'guard/guard.go',
          find: line,
          replace: line.replace(`return ${i}`, i === 4 ? 'return "text"' : 'return 99'),
          runner: 'go',
          specs: ['guard/guard_test.go'],
        }))),
      );
      const goLog = path.join(repoRoot, 'go-log');
      const loggedGo = path.join(repoRoot, 'logged-go');
      fs.writeFileSync(loggedGo, '#!/bin/sh\necho "$1" >>"$GO_LOG"\nexec go "$@"\n');
      fs.chmodSync(loggedGo, 0o755);
      const links = (env) => {
        fs.writeFileSync(goLog, '');
        const result = checkWithEnv(repoRoot, { FLOOR_MUTATE_GO_CMD: loggedGo, GO_LOG: goLog, ...env }, '--compile', '--json');
        expect(result.status).toBe(1);
        return {
          rotted: JSON.parse(result.stdout).rotted.map(r => ({ ...r, detail: r.detail.replace(/^\S*guard\.go/, 'guard.go') })),
          count: fs.readFileSync(goLog, 'utf8').split('\n').filter(line => line === 'test').length,
        };
      };
      const checked = links({ FLOOR_MUTATION_REBUILD: '' });
      const rebuilt = links({ FLOOR_MUTATION_REBUILD: '1' });
      expect(checked.rotted).toEqual([expect.objectContaining({ label: 'mutant 4', error: 'mutant does not compile' })]);
      expect(rebuilt.rotted).toEqual(checked.rotted);
      expect([checked.count, rebuilt.count]).toEqual([3, 11]);
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  });

  test('fails closed when Go ignores an overlay', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchor-overlay-control-'));
    try {
      fs.mkdirSync(path.join(repoRoot, 'tools/floor/mutations'), { recursive: true });
      fs.mkdirSync(path.join(repoRoot, 'guard'), { recursive: true });
      fs.writeFileSync(path.join(repoRoot, 'go.mod'), 'module overlayfixture\n\ngo 1.21\n');
      fs.writeFileSync(
        path.join(repoRoot, 'guard/guard.go'),
        'package guard\n\nfunc guarded() int {\n\tvalue := 1\n\treturn value\n}\n',
      );
      fs.writeFileSync(
        path.join(repoRoot, 'guard/guard_test.go'),
        'package guard\n\nimport "testing"\n\nfunc TestGuard(t *testing.T) { if guarded() != 1 { t.Fatal("bad result") } }\n',
      );
      fs.writeFileSync(
        path.join(repoRoot, 'tools/floor/mutations/table.json'),
        JSON.stringify([{
          label: 'overlay control mutant',
          file: 'guard/guard.go',
          find: 'return value',
          replace: 'return value + 0',
          runner: 'go',
          specs: ['guard/guard_test.go'],
        }]),
      );
      const fakeGo = path.join(repoRoot, 'go-without-overlay');
      fs.writeFileSync(fakeGo, [
        '#!/usr/bin/env python3',
        'import os, subprocess, sys',
        'args = []',
        'skip = False',
        'for arg in sys.argv[1:]:',
        '    if skip:',
        '        skip = False',
        '        continue',
        '    if arg == "-overlay":',
        '        skip = True',
        '        continue',
        '    args.append(arg)',
        'raise SystemExit(subprocess.call(["go", *args]))',
      ].join('\n'));
      fs.chmodSync(fakeGo, 0o755);

      const result = checkWithEnv(repoRoot, { FLOOR_MUTATE_GO_CMD: fakeGo }, '--compile', '--json');
      expect(result.status).toBe(1);
      expect(JSON.parse(result.stdout).rotted).toEqual(expect.arrayContaining([
        expect.objectContaining({ label: 'overlay control mutant', error: 'overlay positive control did not fail' }),
      ]));
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  });

  test('refuses a Go entry whose expected test is not built on a system that runs it', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchors-systems-'));
    try {
      const specs = {
        'any_test.go': '',
        'linux_only_test.go': '//go:build linux\n\n',
        'name_linux_test.go': '',
        'unix_test.go': '//go:build !windows && (amd64 || arm64)\n\n',
        'mac_test.go': '//go:build darwin\n\n',
        'tagged_test.go': '//go:build stress\n\n',
      };
      fs.mkdirSync(path.join(repoRoot, 'tools/floor/mutations'), { recursive: true });
      fs.writeFileSync(path.join(repoRoot, 'guard.go'), 'package p\n\nvar guarded = 1\n');
      for (const [name, rule] of Object.entries(specs)) {
        fs.writeFileSync(path.join(repoRoot, name), `${rule}package p\n\nfunc TestGuard(t *testing.T) {}\n`);
      }
      fs.writeFileSync(path.join(repoRoot, 'helper_test.go'), 'package p\n');
      const entry = (label, files, more = {}) => ({
        label, file: 'guard.go', find: 'guarded = 1', replace: 'guarded = 2', runner: 'go',
        specs: files, expect_fail: ['example.com/p.TestGuard/case'], ...more,
      });
      fs.writeFileSync(path.join(repoRoot, 'tools/floor/mutations/table.json'), JSON.stringify([
        entry('any', ['any_test.go']),
        entry('unix', ['unix_test.go']),
        entry('linux, marked', ['linux_only_test.go'], { goos: ['linux'] }),
        entry('one test for each', ['linux_only_test.go', 'mac_test.go']),
        entry('tagged', ['tagged_test.go'], { tags: ['stress'] }),
        entry('bad: linux', ['linux_only_test.go']),
        entry('bad: linux by name', ['name_linux_test.go']),
        entry('bad: linux with a helper', ['linux_only_test.go', 'helper_test.go']),
        entry('bad: marked for the wrong system', ['mac_test.go'], { goos: ['linux'] }),
        entry('bad: tag left out', ['tagged_test.go']),
      ]));
      const result = check(repoRoot, '--json');
      expect(result.status).toBe(1);
      const systems = Object.fromEntries(JSON.parse(result.stdout).rotted
        .map(item => [item.label, item.error.match(/not built on (.*);/)?.[1]]));
      expect(systems).toEqual({
        'bad: linux': 'darwin',
        'bad: linux by name': 'darwin',
        'bad: linux with a helper': 'darwin',
        'bad: marked for the wrong system': 'linux',
        'bad: tag left out': 'darwin or linux',
      });
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  });

  test('preserves dot-prefixed directories when it derives a Go package path', () => {
    const result = spawnSync('python3', [
      '-I',
      '-c',
      [
        'import importlib.util',
        `spec = importlib.util.spec_from_file_location("checker", ${JSON.stringify(checker)})`,
        'module = importlib.util.module_from_spec(spec)',
        'spec.loader.exec_module(module)',
        'print(module.package_dir(".peerrobots/check/guard.go"))',
      ].join('; '),
    ], { encoding: 'utf8' });
    expect(result.status).toBe(0, result.stderr);
    expect(result.stdout.trim()).toBe('./.peerrobots/check');
  });

  test('reports a missing Go toolchain once as an environment failure, not per mutant', () => {
    const repoRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mutation-anchor-toolchain-'));
    try {
      fs.mkdirSync(path.join(repoRoot, 'tools/floor/mutations'), { recursive: true });
      fs.mkdirSync(path.join(repoRoot, 'guard'), { recursive: true });
      fs.writeFileSync(path.join(repoRoot, 'go.mod'), 'module compilefixture\n\ngo 1.24\n');
      fs.writeFileSync(
        path.join(repoRoot, 'guard/guard.go'),
        'package guard\n\nfunc guarded() int {\n\tvalue := 1\n\t_ = value\n\treturn value\n}\n',
      );
      fs.writeFileSync(
        path.join(repoRoot, 'guard/guard_test.go'),
        'package guard\n\nimport "testing"\n\nfunc TestGuard(t *testing.T) { if guarded() != 1 { t.Fatal("bad result") } }\n',
      );
      fs.writeFileSync(
        path.join(repoRoot, 'tools/floor/mutations/table.json'),
        JSON.stringify([
          {
            label: 'first Go mutant',
            file: 'guard/guard.go',
            find: '_ = value',
            replace: '_ = value',
            runner: 'go',
            specs: ['guard/guard_test.go'],
          },
          {
            label: 'second Go mutant',
            file: 'guard/guard.go',
            find: 'return value',
            replace: 'return 1',
            runner: 'go',
            specs: ['guard/guard_test.go'],
          },
        ], null, 2),
      );

      const result = checkWithEnv(repoRoot, { GO_BIN: path.join(repoRoot, 'missing-go') }, '--compile', '--json');
      expect(result.status).toBe(1);
      const receipt = JSON.parse(result.stdout);
      expect(receipt.rotted).toEqual([
        expect.objectContaining({ table: '<toolchain>', label: 'go', error: expect.stringMatching(/unavailable/) }),
      ]);
    } finally {
      fs.rmSync(repoRoot, { recursive: true, force: true });
    }
  });

  test('floor compile-checks changed entries by default, allows an explicit loud opt-out, and records the failure', () => {
    const table = JSON.stringify([
      {
        label: 'fixture non-compiling JavaScript mutation',
        file: 'src/guarded.js',
        find: 'return 1',
        replace: 'return (',
        runner: 'jest',
        specs: ['tests/unit/present.test.js'],
        expect_fail: ['fixture guard stays protected'],
      },
    ], null, 2);
    const fixture = buildFixtureRepo({
      baseFiles: {
        'src/guarded.js': 'function guarded() { return 1; }\nmodule.exports = { guarded };\n',
      },
      headFiles: {
        'tests/unit/present.test.js': 'const { guarded } = require("../../src/guarded");\ntest("fixture guard stays protected", () => { expect(guarded()).toBe(1); });\n',
        'tools/floor/mutations/table.json': table,
      },
    });
    const proofFixture = buildFixtureRepo({
      baseFiles: {
        'src/guarded.js': 'function guarded() { return 1; }\nmodule.exports = { guarded };\n',
      },
      headFiles: {
        'tests/unit/present.test.js': 'const { guarded } = require("../../src/guarded");\ntest("fixture guard stays protected", () => { expect(guarded()).toBe(1); });\n',
        'tools/floor/mutations/table.json': JSON.stringify([JSON.parse(table)[0]], null, 2),
      },
    });
    try {
      const result = runFloor(fixture.repoRoot, floorSh, {
        args: ['--require-mutation-proof', '--base', fixture.baseSha],
        env: {
          FLOOR_MUTATION_COMPILE: '1',
        },
      });
      expect(result.rc).toBe(1);
      expect(result.json.mutation_anchors).toMatchObject({
        ok: false,
        compile: true,
        rotted: [expect.objectContaining({ label: 'fixture non-compiling JavaScript mutation', error: 'mutant does not compile' })],
      });

      const ignored = spawnSync(
        floorSh,
        ['--repo-root', proofFixture.repoRoot, '--no-git', '--sha', fixtureSHA, '--json'],
        {
          encoding: 'utf8',
          env: { ...process.env, FLOOR_MUTATION_COMPILE: '1' },
        },
      );
      expect(ignored.status).toBe(0, ignored.stderr);
      expect(ignored.stderr).toContain('FLOOR_MUTATION_COMPILE=1 is ignored without --require-mutation-proof');

      const changedDefault = runFloor(proofFixture.repoRoot, floorSh, {
        args: ['--require-mutation-proof', '--base', proofFixture.baseSha],
      });
      expect(changedDefault.rc).toBe(1);
      expect(changedDefault.json.mutation_anchors).toMatchObject({
        ok: false,
        compile: true,
        compile_scope: 'changed',
        compile_checked: 1,
        rotted: [expect.objectContaining({ label: 'fixture non-compiling JavaScript mutation', error: 'mutant does not compile' })],
      });

      const noCompile = runFloor(proofFixture.repoRoot, floorSh, {
        args: ['--require-mutation-proof', '--base', proofFixture.baseSha],
        env: {
          FLOOR_MUTATION_COMPILE: '0',
        },
      });
      expect(noCompile.json.mutation_anchors).toMatchObject({ compile: false, compile_scope: 'none', compile_checked: 0 });
      expect(noCompile.rc).toBe(1); // the selected mutation run itself still catches the bad mutant
      expect(noCompile.json.mutation_proof.mutations[0]).toMatchObject({ build_failed: true });
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
      cleanupFixtureRepo(proofFixture.cleanupRoot);
    }
  });

  test('floor records the standalone checker result and fails its own step', () => {
    const fixture = buildFixtureRepo({
      baseFiles: {
        'tests/unit/present.test.js': "test('fixture jest suite', () => { expect(1).toBe(1); });\n",
      },
      ownGit: false,
    });
    try {
      writeFixtureTable(fixture.repoRoot, true);
      const result = runFloor(fixture.repoRoot);
      expect(result.rc).toBe(1);
      expect(result.json.ok).toBe(false);
      expect(result.json.mutation_anchors).toMatchObject({
        ok: false,
        checked: 2,
        rotted: [expect.objectContaining({ table: 'table.json', label: 'rotted entry', matches: 0 })],
      });
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });

  test('floor emits a failed anchor receipt when its checker crashes before producing JSON', () => {
    const fixture = buildFixtureRepo({
      baseFiles: {
        'tests/unit/present.test.js': "test('fixture jest suite', () => { expect(1).toBe(1); });\n",
      },
      ownGit: false,
    });
    try {
      const fixtureFloor = floorWithBrokenAnchorChecker(fixture.repoRoot);
      const result = runFloor(fixture.repoRoot, fixtureFloor);
      expect(result.rc).toBe(1);
      expect(result.json.ok).toBe(false);
      expect(result.json.mutation_anchors).toEqual({ ok: false, error: 'checker crashed rc=7' });
    } finally {
      cleanupFixtureRepo(fixture.cleanupRoot);
    }
  });
});

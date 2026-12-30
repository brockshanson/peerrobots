import { afterAll, describe, expect, test } from '@jest/globals';
import { spawnSync } from 'child_process';
import path from 'path';
import { buildFixtureRepo, cleanupFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';

const script = path.resolve(process.cwd(), 'tools/floor/breaks.py');
const table = 'tools/floor/mutations/calc.json';
const roots = [];
afterAll(() => roots.forEach(cleanupFixtureRepo));

function breaks(repoRoot, ...args) {
  const result = spawnSync('python3', ['-I', script, '--root', repoRoot, ...args], { encoding: 'utf8', timeout: 170000 });
  return { ...result, report: args.includes('--list') ? null : JSON.parse(result.stdout || 'null') };
}

const picked = (result) => result.stdout.trim().split('\n').filter(Boolean).map((line) => {
  const [, why, , label] = line.split('\t');
  return `${label}: ${why}`;
});

const calc = (add = 'a + b', sub = 'a - b', mul = 'a * b') => `package calc

func Add(a, b int) int {
\treturn ${add}
}

func Sub(a, b int) int {
\treturn ${sub}
}

func Mul(a, b int) int {
\treturn ${mul}
}
`;

const goTest = (extra = {}) => `package calc

import "testing"

func check(t *testing.T, got, want int) {
\tif got != want {
\t\tt.Fatal(${extra.helper || 'got, want'})
\t}
}

func TestAdd(t *testing.T) {
\tcheck(t, Add(1, 2), 3)${extra.add || ''}
}

func TestSub(t *testing.T) {
\tcheck(t, Sub(3, 2), 1)
}

func TestMul(t *testing.T) {
\tcheck(t, Mul(3, 2), ${extra.mul || 6})
}
`;

const entry = (name, find, replace) => ({
  label: name, file: 'calc.go', find: `return ${find}`, replace: `return ${replace}`, runner: 'go',
  specs: ['calc_test.go'], expect_fail: [`calc.Test${name}`]
});
const entries = [entry('Add', 'a + b', 'a'), entry('Sub', 'a - b', 'a'), entry('Mul', 'a * b', 'a')];

function repo(headFiles) {
  const made = buildFixtureRepo({
    baseFiles: { 'go.mod': 'module calc\n\ngo 1.21\n', 'calc.go': calc(), 'calc_test.go': goTest(), [table]: JSON.stringify(entries) },
    headFiles
  });
  roots.push(made.cleanupRoot);
  return made;
}

describe('recorded breaks for a change', () => {
  test('picks the breaks whose lines, test or entry changed and no others', () => {
    const cases = [
      [{ 'calc.go': calc('a + b // sum') }, ['Add: broken lines changed']],
      [{ 'calc_test.go': goTest({ add: '\n\tcheck(t, Add(2, 2), 4)' }) }, ['Add: test changed']],
      [{ 'calc_test.go': goTest({ helper: '"wrong", got, want' }) }, ['Add: test changed', 'Sub: test changed', 'Mul: test changed']],
      [{ [table]: JSON.stringify([entries[0], entry('Sub', 'a - b', 'b'), entries[2]]) }, ['Sub: entry changed']],
      [{ 'NOTES.md': 'words\n' }, []]
    ];
    for (const [headFiles, want] of cases) {
      const { repoRoot, baseSha } = repo(headFiles);
      expect(picked(breaks(repoRoot, '--since', baseSha, '--list'))).toEqual(want);
    }
  });

  test('proves exactly the picked breaks and leaves the checkout alone', () => {
    const { repoRoot, baseSha, headSha } = repo({ 'calc.go': calc('a + b // sum') });
    const { status, report, stderr } = breaks(repoRoot, '--since', baseSha);
    expect({ status, stderr }).toMatchObject({ status: 0 });
    expect(report.mutations.map((item) => [item.label, item.killed])).toEqual([['Add', true]]);
    expect(report.selection).toMatchObject({ commit: headSha, picked: 1, recorded: 3, proved: 1 });
    const state = spawnSync('git', ['-C', repoRoot, 'status', '--porcelain'], { encoding: 'utf8' }).stdout
      + spawnSync('git', ['-C', repoRoot, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).stdout;
    expect(state).toBe(`${headSha}\n`);
  }, 180000);

  test('proves them all, and names one that no test catches', () => {
    const { repoRoot } = repo({ 'NOTES.md': 'words\n' });
    const { status, report, stderr } = breaks(repoRoot, '--all');
    expect(status).toBe(0);
    expect(report.selection).toMatchObject({ picked: 3, proved: 3 });
    expect(stderr).toContain('3 proved');

    const weak = repo({ [table]: JSON.stringify([entries[0], entry('Sub', 'a - b', 'a - b + 0')]) });
    const failed = breaks(weak.repoRoot, '--all');
    expect(failed.status).toBe(1);
    expect(failed.report.ok).toBe(false);
    expect(failed.stderr).toContain('NOT CAUGHT calc.json: Sub');
  }, 180000);

  test('proves the breaks signed out', () => {
    const { repoRoot } = repo({
      'home_test.go': `package calc

import (
	"os"
	"testing"
)

func TestHome(t *testing.T) {
	_, err := os.ReadDir(os.Getenv("HOME"))
	if err != nil || os.Getenv("HOME") == ${JSON.stringify(process.env.HOME)} {
		t.Fatal(os.Getenv("HOME"), err)
	}
	check(t, Add(1, 2), 3)
}
`,
      [table]: JSON.stringify([{ ...entry('Home', 'a + b', 'a'), specs: ['home_test.go'] }])
    });
    expect(breaks(repoRoot, '--all').report).toMatchObject({ ok: true, selection: { proved: 1 } });
  }, 180000);

  test('stops on Windows before it does anything', () => {
    const code = `import os, sys
sys.path.insert(0, ${JSON.stringify(path.dirname(script))})
import breaks
os.name = 'nt'
sys.argv = ['breaks.py', '--no-such-option']
breaks.main()`;
    const result = spawnSync('python3', ['-I', '-c', code], { encoding: 'utf8' });
    expect([result.status, result.stdout]).toEqual([1, '']);
    expect(result.stderr).toMatch(/^breaks: this runs on macOS and Linux only; .*\n$/);
  });

  test('shows the tests every recorded break, not only the picked ones', () => {
    const { repoRoot, baseSha } = repo({
      'tables_test.go': `package calc

import (
	"os"
	"strings"
	"testing"
)

func TestTables(t *testing.T) {
	table, err := os.ReadFile("${table}")
	if err != nil || strings.Count(string(table), "label") != 4 {
		t.Fatal(string(table), err)
	}
	check(t, Add(1, 2), 3)
}
`,
      [table]: JSON.stringify([...entries, { ...entry('Tables', 'a + b', 'a'), specs: ['tables_test.go'] }])
    });
    expect(breaks(repoRoot, '--since', baseSha).report).toMatchObject({ ok: true, selection: { picked: 1, proved: 1 } });
  }, 180000);

  test('refuses a changed test that no entry names', () => {
    const { repoRoot, baseSha } = repo({ 'more_test.go': 'package calc\n\nimport "testing"\n\nfunc TestMore(t *testing.T) {}\n' });
    const { status, report } = breaks(repoRoot, '--since', baseSha);
    expect(status).toBe(1);
    expect(report.uncovered).toEqual(['more_test.go']);
  });

  test('refuses a change with no test and no break unless told to allow it', () => {
    const { repoRoot, baseSha } = repo({ 'NOTES.md': 'words\n' });
    expect(breaks(repoRoot, '--since', baseSha).status).toBe(1);
    expect(breaks(repoRoot, '--since', baseSha, '--allow-no-new-tests').report).toMatchObject({ ok: true, mutations: [] });
  });
});

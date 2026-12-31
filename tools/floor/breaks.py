#!/usr/bin/env python3
"""Prove the recorded breaks a change touches, or all of them.

A recorded break is one entry in tools/floor/mutations/*.json: a deliberate
fault in one place, and the tests that must fail because of it.

    breaks.py --since REF [--list]    before every change lands
    breaks.py --all [--list]          every night, and once per release

--since picks an entry when the change since the merge base with REF
  - touches the lines the entry breaks,
  - adds or edits the entry itself, or
  - touches a test the entry expects to fail. For Go that is the lines of the
    test function. A change to shared code in the test file, or to any part of
    a Jest file, picks every entry that names the file.
A changed test file that no entry names is refused, as in mutate_engine.py.
What this can miss, such as a test weakened through a helper in another file,
is what the nightly --all run is for.

mutate_engine.py does the proving. It picks entries by changed test
file, so this gives it a throwaway clone with two extra commits: one without
the picked entries' tests, then one with them back. FLOOR_MUTATION_TABLES points
it at the picked entries. The result is the engine's, with a "selection" block
added.

It runs with an empty home and no sign-in, because a break can make a test start
a real vendor program. The work stays out of the temporary folder: seat limits
leave that open, so their tests need a home and a checkout somewhere else.
"""
import argparse
import collections
import json
import os
import re
import subprocess
import sys
import tempfile

SCRIPT_DIR = os.path.dirname(os.path.abspath(__file__))
TABLES = 'tools/floor/mutations'
EXEMPTIONS = 'tools/floor/mutation-exemptions.json'
IDENTITY = ('-c', 'user.name=breaks', '-c', 'user.email=breaks@example.invalid', '-c', 'commit.gpgsign=false',
            '-c', 'core.hooksPath=/dev/null')


def git(root, *args):
    done = subprocess.run(['git', *IDENTITY, '-C', root, *args], capture_output=True, text=True)
    if done.returncode != 0:
        raise SystemExit(f'breaks: git {" ".join(args)}: {done.stderr.strip()}')
    return done.stdout.strip()


def contents(root, rev, paths):
    """{path: text at rev}, from one git process."""
    if not paths:
        return {}
    asked = ''.join(f'{rev}:{path}\n' for path in paths).encode()
    done = subprocess.run(['git', '-C', root, 'cat-file', '--batch'], input=asked, capture_output=True)
    found, at = {}, 0
    for path in paths:
        end = done.stdout.find(b'\n', at)
        header = done.stdout[at:end].split()
        if end < 0 or len(header) != 3 or header[1] != b'blob':
            raise SystemExit(f'breaks: cannot read {path} at {rev}')
        size = int(header[2])
        found[path] = done.stdout[end + 1:end + 1 + size].decode()
        at = end + size + 2
    return found


def entries_at(root, rev):
    """{table path: [entry]} as committed at rev."""
    names = git(root, 'ls-tree', '-r', '--name-only', rev, '--', TABLES).splitlines()
    tables = contents(root, rev, [name for name in names if name.endswith('.json')])
    return {name: json.loads(text) for name, text in tables.items()}


def changed_lines(root, base, rev):
    """{path: line numbers in rev}. A deletion counts as the lines on both sides of it."""
    changed = collections.defaultdict(set)
    path = None
    diff = git(root, 'diff', '-U0', '--no-renames', '--no-ext-diff', '--no-color', base, rev)
    for line in diff.splitlines():
        if line.startswith('+++ '):
            path = line[6:] if line.startswith('+++ b/') else None
        hunk = re.match(r'@@ -\S+ \+(\d+)(?:,(\d+))? @@', line)
        if hunk and path:
            start, count = int(hunk[1]), int(hunk[2] or 1)
            changed[path] |= set(range(start, start + count)) if count else {start, start + 1}
    return changed


def go_functions(text):
    """[(name, first line, last line)] of the top-level functions in gofmt'd source."""
    found, open_name, start = [], None, 0
    for number, line in enumerate(text.splitlines(), 1):
        head = re.match(r'func (?:\([^)]*\) )?(\w+)', line)
        if head:
            open_name, start = head[1], number
        if open_name and (line == '}' or (head and line.endswith('}'))):
            found.append((open_name, start, number))
            open_name = None
    return found


def touched_tests(text, lines):
    """Names of the Go tests that lines fall in, or None when they reach shared code."""
    source = text.splitlines()
    functions = go_functions(text)
    names = set()
    for number in lines:
        content = source[number - 1].strip() if 0 < number <= len(source) else ''
        if not content or content.startswith('//'):
            continue
        owner = next((name for name, first, last in functions if first <= number <= last), None)
        if owner is None and re.match(r'(import|package)\b|"|\)$|\w+ "', content):
            continue
        if owner is None or not owner.startswith('Test'):
            return None
        names.add(owner)
    return names


def pick(tables, old_tables, changed, read):
    old = {json.dumps(entry, sort_keys=True) for table in old_tables.values() for entry in table}
    tests = {path: touched_tests(read(path), lines) if path.endswith('_test.go') else None
             for path, lines in changed.items() if path.endswith(('_test.go', '.test.js'))}

    def reason(entry):
        if json.dumps(entry, sort_keys=True) not in old:
            return 'entry changed'
        if entry['file'] in changed:
            text = read(entry['file'])
            at = text.find(entry['find'])
            first = text.count('\n', 0, at) + 1
            if at < 0 or changed[entry['file']] & set(range(first, first + entry['find'].count('\n') + 1)):
                return 'broken lines changed'
        expected = {name.rsplit('.', 1)[-1].split('/')[0] for name in entry.get('expect_fail', [])}
        for spec in entry.get('specs', []):
            if spec in tests and (tests[spec] is None or not expected or tests[spec] & expected):
                return 'test changed'
        return None

    return {name: [(entry, why) for entry in table if (why := reason(entry))] for name, table in tables.items()}


def uncovered(root, rev, tables, base):
    changed = git(root, 'diff', '--name-only', '--diff-filter=AM', base, rev, '--', 'tests/**/*.test.js', '*_test.go').splitlines()
    named = {spec for table in tables.values() for entry in table for spec in entry.get('specs', [])}
    if git(root, 'ls-tree', '--name-only', rev, '--', EXEMPTIONS):
        named |= {entry.get('file') for entry in json.loads(contents(root, rev, [EXEMPTIONS])[EXEMPTIONS])}
    return changed, [path for path in changed if path not in named]


def stage(root, rev, picked, workdir):
    """A clone whose last commit adds the picked entries' tests. Returns (clone, base commit, tables).

    That commit holds the tree under proof, whole, because some tests read the
    tables. The picked entries go in tables of their own, beside the clone.
    """
    holder = tempfile.mkdtemp(prefix='breaks-', dir=workdir)
    clone, chosen = os.path.join(holder, 'repo'), os.path.join(holder, 'tables')
    git(root, 'clone', '--quiet', '--shared', root, clone)
    git(clone, 'checkout', '--quiet', '--detach', rev)
    specs = sorted({spec for table in picked.values() for entry in table for spec in entry['specs']})
    git(clone, 'rm', '--quiet', '--cached', '--', *specs)
    git(clone, 'commit', '--quiet', '-m', 'breaks: without the picked tests')
    base = git(clone, 'rev-parse', 'HEAD')
    git(clone, 'add', '-f', '--', *specs)
    git(clone, 'commit', '--quiet', '-m', 'breaks: with them back')
    os.mkdir(chosen)
    for name, table in picked.items():
        with open(os.path.join(chosen, os.path.basename(name)), 'w') as f:
            json.dump(table, f, indent=1)
    return clone, base, chosen


def link_node_modules(root, clone):
    here = os.path.realpath(root)
    while not os.path.isdir(os.path.join(here, 'node_modules')):
        if os.path.dirname(here) == here:
            return
        here = os.path.dirname(here)
    if not os.path.lexists(os.path.join(clone, 'node_modules')):
        os.symlink(os.path.join(here, 'node_modules'), os.path.join(clone, 'node_modules'))


def main():
    if os.name == 'nt':
        raise SystemExit('breaks: this runs on macOS and Linux only; prove Windows breaks by hand, as docs/release/release-runbook.md says')
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    scope = parser.add_mutually_exclusive_group(required=True)
    scope.add_argument('--since', metavar='REF')
    scope.add_argument('--all', action='store_true')
    parser.add_argument('--root', default='.')
    parser.add_argument('--workdir', help='where the clones go (default: the cache folder)')
    parser.add_argument('--jest', default='npx jest')
    parser.add_argument('--go', default=os.environ.get('GO_BIN') or 'go')
    parser.add_argument('--passed-later', metavar='FILE', help='write the tests that passed only on the second try here, as JSON')
    parser.add_argument('--allow-no-new-tests', action='store_true', help='pass a change that touches no break and no test')
    parser.add_argument('--list', action='store_true', help='print the picked entries and prove nothing')
    args = parser.parse_args()

    root = git(args.root, 'rev-parse', '--show-toplevel')
    rev = git(root, 'rev-parse', '--verify', 'HEAD')
    tables = entries_at(root, rev)
    total = sum(map(len, tables.values()))
    changed_tests, missing, base = [], [], None
    if args.all:
        picked = {name: [(entry, 'all') for entry in table] for name, table in tables.items()}
    else:
        base = git(root, 'merge-base', args.since, rev)
        texts = {}

        def read(path):
            if path not in texts:
                texts.update(contents(root, rev, [path]))
            return texts[path]

        picked = pick(tables, entries_at(root, base), changed_lines(root, base, rev), read)
        changed_tests, missing = uncovered(root, rev, tables, base)
    reasons = collections.Counter(why for table in picked.values() for _, why in table)
    count = sum(reasons.values())
    selection = {'commit': rev, 'since': base, 'picked': count, 'recorded': total, 'reasons': dict(sorted(reasons.items()))}
    print(f'breaks: {count} of {total} recorded breaks picked', file=sys.stderr)

    if args.list:
        for name, table in picked.items():
            for entry, why in table:
                print(f'{name}\t{why}\t{entry["file"]}\t{entry["label"]}')
        return 0

    def report(result, code):
        for item in result['mutations']:
            if not item.get('ok'):
                print(f'breaks: NOT CAUGHT {item.get("entry_source")}: {item.get("label")}: {item.get("error")}', file=sys.stderr)
        passed_later = result.get('passed_second_try', [])
        for test in passed_later:
            print(f'breaks: PASSED ON THE SECOND TRY {test}', file=sys.stderr)
        if args.passed_later:
            with open(args.passed_later, 'w') as f:
                json.dump(passed_later, f)
        skipped = sum(1 for item in result['mutations'] if item.get('skipped'))
        failed = sum(1 for item in result['mutations'] if not item.get('ok'))
        selection.update(proved=len(result['mutations']) - skipped - failed, failed=failed, other_platform=skipped)
        print(f'breaks: {"ok" if code == 0 else "FAILED"}: {selection["proved"]} proved, {failed} not, '
              f'{skipped} for another platform. {result.get("error") or result.get("note") or ""}'.rstrip(), file=sys.stderr)
        print(json.dumps({**result, 'selection': selection}, indent=2, sort_keys=True))
        return code

    outcome = {'base': args.since, 'new_test_files': changed_tests, 'mutations': []}
    if missing:
        return report({**outcome, 'ok': False, 'uncovered': missing,
                       'error': 'new test file(s) with no mutation entry naming them in specs'}, 1)
    if not count:
        ok = args.allow_no_new_tests or bool(changed_tests)
        note = {'note': 'the change touches no recorded break'} if ok else {
            'error': 'no new tests to prove: the change touches no test and no recorded break'}
        return report({**outcome, 'ok': ok, **note}, 0 if ok else 1)

    parent = args.workdir or os.environ.get('XDG_CACHE_HOME') or os.path.expanduser('~/.cache')
    os.makedirs(parent, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='breaks-', dir=parent) as workdir:
        chosen = {name: [entry for entry, _ in table] for name, table in picked.items()}
        clone, clone_base, chosen_tables = stage(root, rev, chosen, workdir)
        link_node_modules(root, clone)
        engine_work = os.path.join(workdir, 'engine')
        os.mkdir(engine_work)
        os.environ.setdefault('PEER_TEST_GEMINI_FENCE_PROBES', '0')
        os.environ['FLOOR_MUTATION_TABLES'] = chosen_tables
        done = subprocess.run([os.path.join(SCRIPT_DIR, 'signed-out.sh'), '--report-only', os.path.join(workdir, 'home'), sys.executable, '-I',
                               os.path.join(SCRIPT_DIR, 'mutate_engine.py'), clone_base, clone, engine_work, args.jest, '0', args.go], stdout=subprocess.PIPE, text=True)
    try:
        result = json.loads(done.stdout)
    except json.JSONDecodeError:
        print(done.stdout)
        return done.returncode or 1
    result.setdefault('mutations', [])
    proved = len(result['mutations'])
    if done.returncode == 0 and proved != count:
        return report({**result, 'ok': False, 'error': f'{count} breaks picked but {proved} reported'}, 1)
    return report({**result, 'base': args.since, 'new_test_files': changed_tests}, done.returncode)


if __name__ == '__main__':
    sys.exit(main())

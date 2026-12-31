#!/usr/bin/env python3
"""
mutate_engine.py — the delta-scoped mutation-proof engine invoked by floor.sh
for --require-mutation-proof.

WHY THIS IS A SEPARATE FILE, NOT AN INLINE HEREDOC: floor.sh's own bash
control flow (dirty/synthetic short-circuits before reaching this step) needs
to skip invoking this engine entirely in those cases; a heredoc's `<<PYEOF`
body must be attached to the single command that consumes it, which does not
compose with an if/elif/else that only runs the python step in the `else`
branch. A separate file keeps the bash control flow ordinary bash and this
file ordinary, testable python. It is still "floor is bash" (spec D3) in the
same sense lib/event-emitter.sh's `python3 -c` calls are — this repo already
shells out to python3 for JSON work throughout (lib/teammate-registry.py,
lib/codex-model-resolve.sh); this is the same idiom in a named file instead of
an inline `-c` string because the body is long enough that inlining it made a
bash heredoc-placement bug (the one this file's history record: an earlier
draft attached the heredoc to `fi` instead of to the `python3 -` invocation).

CONTRACT with floor.sh: invoked as
  python3 mutate_engine.py <base_ref> <repo_root> <workdir> <mutate_jest_cmd> <allow_no_new_tests 0|1> [<mutate_go_cmd>]
(<mutate_go_cmd> is the Go BINARY — 'go', or whatever the caller resolved into
GO_BIN — not a full command line; the engine appends `test -count=1 -json` and
the package directories itself, so a Go entry cannot smuggle in flags that
change what the proof means. It defaults to 'go' when omitted.)
prints a JSON result object to stdout; exit 0 = proof succeeded, 1 = a real
failure (missing coverage / surviving mutant / expect_fail mismatch / no new
tests without --allow-no-new-tests), 3 = CRITICAL — could not restore a
mutated file byte-identically (the caller must treat this as a tree-corruption
emergency, not an ordinary failure).

Delta-scoped algorithm:
  1. T = test files added/modified since base_ref (git diff --diff-filter=AM).
     Scope is 'tests/**/*.test.js' AND '*_test.go'. The Go
     half was an honest scope reduction until now: there was no Go-side
     runner, so a Go test file could be added, changed, or gutted and the
     mutation proof would report ok having examined nothing — a FALSE GREEN,
     and one this repo has already paid for by hand (residue-wave S8 landed
     three Go-side lanes whose central claims the orchestrator had to
     mutation-check manually; this is the concrete instance).
     An entry declares which runner proves it with `runner`: "jest" (the
     default) or "go". The two are not interchangeable — an entry's runner
     must match the kind of every spec it names, so a Go test file can never
     be "covered" by an entry that would only ever run jest.
  2. T empty and not --allow-no-new-tests -> FAIL ("no new tests to prove").
  3. Every t in T must be named in some mutation entry's `specs` under
     tools/floor/mutations/*.json, or of the folder FLOOR_MUTATION_TABLES names
     (breaks.py), else FAIL naming the uncovered file(s).
  4. For each entry covering some t: anchor must occur exactly once in `file`
     (test-mutate.mjs:341-345's rotted-table check).
  5. Baseline: once per (runner, package/spec set, cwd, test selection), byte-check the source
     tree is unmutated and run its `specs` through its runner — it must be
     green (a test already red proves nothing). Both this run and the mutant
     run stand in the entry's optional `cwd` (repo-relative, default the repo
     root), so a defect only observable off-root has a killable mutation
    . A Go entry's specs name _test.go FILES; the runner runs
     the PACKAGES that contain them. Selective Go runs use the identical
     `-run` selection for baseline and mutant; whole-package mode uses no
     selection on either side.
  6. Apply each mutation in a separate disposable local checkout, then run
     `specs` again: mutant must go non-zero AND the
     entry's `expect_fail` names must be a subset of the names the runner
     reports as failed (§2.5 — the check test-mutate.mjs:356 does not make,
     since it accepts ANY non-zero exit as "killed"). A jest name is the
     assertion's fullName; a GO name is fully qualified as
     "<package import path>.<TestName>" (subtests included, e.g.
     "github.com/x/y.TestFoo/sub_case") — bare test names are not accepted,
     because the same TestFoo in two packages is two different claims.
  7. Restore the disposable target byte-identically in a finally block; verify
     the restore. Workers are bounded by FLOOR_MUTATION_WORKERS (CPU count by
     default) and their completion order never changes receipt ordering.
"""
import concurrent.futures
import functools
import hashlib
import json
import os
import re
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time

script_dir = os.path.dirname(os.path.abspath(__file__))
if script_dir not in sys.path:
    sys.path.insert(0, script_dir)
from mutation_anchors import check_anchor, go_import_paths
import shared_build
import slots

base_ref, repo_root, workdir, mutate_jest_cmd, allow_no_new_tests = sys.argv[1:6]
allow_no_new_tests = allow_no_new_tests == '1'
mutate_go_cmd = sys.argv[6] if len(sys.argv) > 6 else 'go'
_live_runner_lock = threading.RLock()
_live_runner_pgroups = set()
_runner_interrupted = [False]
_runner_signal_kinds = (signal.SIGINT, signal.SIGHUP, signal.SIGTERM)


def _group_still_runs(pgid):
    for _ in range(20):
        try:
            listed = subprocess.run(['ps', '-axo', 'pid=,pgid=,stat='], stdout=subprocess.PIPE, text=True, timeout=10)
        except subprocess.TimeoutExpired:
            return True
        rows = [line.split() for line in listed.stdout.splitlines()]
        complete = listed.returncode == 0 and any(row[0] == str(os.getpid()) for row in rows)
        if complete and not any(row[1] == str(pgid) and not row[2].startswith('Z') for row in rows):
            return False
        time.sleep(0.05)
    return True


def _kill_runner_process_group(process):
    """Stop a runner and every process still in its private process group."""
    if os.name == 'posix':
        try:
            os.killpg(process.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        except PermissionError:
            if sys.platform != 'darwin' or _group_still_runs(process.pid):
                raise
    else:
        try:
            process.kill()
        except ProcessLookupError:
            pass


def _kill_live_runner_groups():
    """Terminate runners that outlive an interrupt to the engine process."""
    if os.name != 'posix':
        return
    with _live_runner_lock:
        pgids = tuple(_live_runner_pgroups)
        _live_runner_pgroups.clear()
    for pgid in pgids:
        try:
            os.killpg(pgid, signal.SIGKILL)
        except (PermissionError, ProcessLookupError):
            pass


def interrupted(signum, _frame):
    for signal_kind in _runner_signal_kinds:
        signal.signal(signal_kind, signal.SIG_IGN)
    with _live_runner_lock:
        _runner_interrupted[0] = True
    _kill_live_runner_groups()
    raise SystemExit(128 + signum)


for _signal_kind in _runner_signal_kinds:
    signal.signal(_signal_kind, interrupted)


def runner_process_groups_supported():
    """Whether this interpreter can isolate POSIX runners without a session."""
    return os.name != 'posix' or sys.version_info >= (3, 11)


def _block_runner_signals():
    if (os.name == 'posix' and hasattr(signal, 'pthread_sigmask')
            and threading.current_thread() is threading.main_thread()):
        return signal.pthread_sigmask(signal.SIG_BLOCK, _runner_signal_kinds)
    return None


def _restore_runner_signals(previous_mask):
    if previous_mask is not None:
        signal.pthread_sigmask(signal.SIG_SETMASK, previous_mask)


def sanitized_runner_env(extra=None):
    """Return the small, explicit environment mutation runners need.

    A mutation result is evidence about the checked-out tree, not about an
    ambient seat's credentials, Node options, Go flags, or other inherited
    controls. Keep process discovery and scratch/cache placement so the real
    runners remain usable, but make every other input argv/config-file based.
    """
    allowed = (
        'PATH', 'HOME', 'TMPDIR', 'TMP', 'TEMP', 'XDG_CACHE_HOME',
        'GOCACHE', 'GOMODCACHE', 'GOPATH',
        'SYSTEMROOT', 'SystemRoot', 'ComSpec', 'PATHEXT',
    )
    env = {key: os.environ[key] for key in allowed if os.environ.get(key)}
    if extra:
        env.update(extra)
    return env


def git(*args):
    return subprocess.run(['git', '-C', repo_root, *args], capture_output=True, text=True)


if not runner_process_groups_supported():
    print(json.dumps({
        'ok': False,
        'error': 'mutation engine requires Python 3.11+ on POSIX for isolated runner process groups',
    }, indent=2))
    sys.exit(1)


diff = git('diff', '--name-only', '--diff-filter=AM', f'{base_ref}...HEAD', '--',
           'tests/**/*.test.js', '*_test.go')
if diff.returncode != 0:
    print(json.dumps({'ok': False, 'error': f'git diff failed: {diff.stderr.strip()}'}, indent=2))
    sys.exit(1)

changed_test_files = [line for line in diff.stdout.splitlines() if line.strip()]
new_test_files = changed_test_files

result = {
    'base': base_ref,
    'new_test_files': new_test_files,
    'allow_no_new_tests': allow_no_new_tests,
}

if not new_test_files:
    if allow_no_new_tests:
        result.update({'ok': True, 'note': 'no new test files; --allow-no-new-tests set', 'mutations': []})
        print(json.dumps(result, indent=2, sort_keys=True))
        sys.exit(0)
    result.update({'ok': False, 'error': 'no new tests to prove — add a test or pass --allow-no-new-tests'})
    print(json.dumps(result, indent=2, sort_keys=True))
    sys.exit(1)

mut_dir = os.environ.get('FLOOR_MUTATION_TABLES') or os.path.join(repo_root, 'tools', 'floor', 'mutations')
entries = []
if os.path.isdir(mut_dir):
    for fn in sorted(os.listdir(mut_dir)):
        if not fn.endswith('.json'):
            continue
        with open(os.path.join(mut_dir, fn)) as f:
            data = json.load(f)
        for e in data:
            e = dict(e)
            e['_source'] = fn
            entries.append(e)


def covers(entry, t):
    return t in entry.get('specs', [])


missing = []
needed_entries = []
seen = set()
for t in new_test_files:
    covering = [e for e in entries if covers(e, t)]
    if not covering:
        missing.append(t)
    else:
        for e in covering:
            key = (e['_source'], e.get('label'))
            if key not in seen:
                seen.add(key)
                needed_entries.append(e)

exemptions_path = os.path.join(repo_root, 'tools', 'floor', 'mutation-exemptions.json')
if os.path.exists(exemptions_path):
    with open(exemptions_path) as f:
        exemptions = json.load(f)
    for x in exemptions:
        if not all(isinstance(x.get(k), str) and x.get(k).strip() for k in ('file', 'reason', 'approved_by', 'approved_at')):
            result.update({'ok': False, 'error': f'mutation exemption needs file, reason, approved_by and approved_at: {x!r}', 'mutations': []})
            print(json.dumps(result, indent=2, sort_keys=True))
            sys.exit(1)
    exempt_files = {x['file'] for x in exemptions}
    exempt = [t for t in missing if t in exempt_files]
    if exempt:
        result['exempt'] = exempt
        missing = [t for t in missing if t not in exempt_files]

if missing:
    result.update({
        'ok': False,
        'error': 'new test file(s) with no mutation entry naming them in specs',
        'uncovered': missing,
        'mutations': [],
    })
    print(json.dumps(result, indent=2, sort_keys=True))
    sys.exit(1)


def resolve_entry_cwd(entry):
    """Resolve an entry's optional `cwd` to an absolute directory, or report why not.

    Every mutation ran with cwd = repo_root, which made a whole
    CLASS of fix unprovable: a defect that only manifests when the tool is
    invoked from somewhere other than the repo root has an UNKILLABLE mutation
    here, because the harness never stands anywhere else. That is a FALSE
    GREEN in the only direction that matters — the proof reports "mutant
    survived" and the lane is refused, so the gate blocks a correct fix and,
    worse, cannot distinguish it from a genuinely unguarded one. (It already
    cost one: a later lane landed a fix under a recorded, narrow owner
    exemption because of exactly this.)

    An entry may therefore name a repo-relative directory to run its specs
    from. The path is resolved and confined: escaping the repo root is refused
    rather than clamped, because a mutation entry that reaches outside the
    tree under proof is not a scoping mistake to be tidied up — it is a claim
    about a different tree.
    """
    rel = entry.get('cwd')
    if rel in (None, '', '.'):
        return repo_root, None
    if os.path.isabs(rel):
        return None, f"entry cwd must be repo-relative, got absolute path {rel!r}"
    resolved = os.path.realpath(os.path.join(repo_root, rel))
    root_real = os.path.realpath(repo_root)
    if resolved != root_real and not resolved.startswith(root_real + os.sep):
        return None, f"entry cwd {rel!r} escapes the repo root"
    if not os.path.isdir(resolved):
        return None, f"entry cwd {rel!r} is not a directory under the repo root"
    return resolved, None


RUNNERS = ('jest', 'go')


def spec_runner(spec):
    """The runner a spec file can only possibly be proven by, from its name."""
    if spec.endswith('_test.go'):
        return 'go'
    if spec.endswith('.test.js'):
        return 'jest'
    return None


def entry_runner(entry):
    """Resolve an entry's runner, or report why it cannot stand.

    The runner is declared, not inferred, and it must AGREE with every spec
    the entry names. Inference would be the cheaper design and the wrong one:
    the coverage check in step 3 only asks whether some entry names a changed
    test file in `specs`, so an entry that named a _test.go file but ran jest
    would report that file covered while proving nothing about it — the exact
    false green this bead exists to close, reintroduced one level down.
    """
    runner = entry.get('runner', 'jest')
    if runner not in RUNNERS:
        return None, f"unknown runner {runner!r} — must be one of {', '.join(RUNNERS)}"
    for spec in entry.get('specs', []):
        want = spec_runner(spec)
        if want is None:
            return None, f"spec {spec!r} is neither a *.test.js nor a *_test.go file"
        if want != runner:
            return None, f"entry declares runner {runner!r} but names spec {spec!r}, which only the {want!r} runner can run"
    return runner, None


_GO_RE_META = set('\\.+*?()|[]{}^$')


def _go_re_escape(text):
    """Escape a literal for Go's RE2 syntax (Python's re.escape over-escapes)."""
    return ''.join('\\' + ch if ch in _GO_RE_META else ch for ch in text)


def go_run_pattern(expect_fail, package_paths):
    """Build a `go test -run` pattern selecting exactly the expect_fail tests.

    A Go expect_fail name is "<import path>.<TestName>[/<sub>...]". `-run`
    splits its pattern on unbracketed slashes and matches level by level, so a
    set of names becomes one alternation per level. Mixing names of different
    depths selects a SUPERSET of the named tests (a top-level-only name runs
    every subtest of that test), never a subset — which is the safe direction:
    the kill rule only needs every expect_fail test to have run.

    Returns None when a name cannot be split against the entry's own packages;
    the caller then falls back to running the whole package, as before.
    """
    split = []
    for name in expect_fail:
        rest = None
        for pkg in sorted(package_paths, key=len, reverse=True):
            if name.startswith(pkg + '.'):
                rest = name[len(pkg) + 1:]
                break
        if not rest:
            return None
        split.append(rest.split('/'))
    depth_limit = min(len(parts) for parts in split) if split else 0
    levels = []
    for parts in split:
        for depth, part in enumerate(parts[:depth_limit]):
            if depth == len(levels):
                levels.append([])
            if part not in levels[depth]:
                levels[depth].append(part)
    if not levels:
        return None
    return '/'.join('^(' + '|'.join(_go_re_escape(p) for p in parts) + ')$' for parts in levels)


def go_tests_that_ran(stdout):
    """Fully-qualified names of every test that emitted a `run` event."""
    ran = set()
    for line in stdout.splitlines():
        try:
            ev = json.loads(line)
        except json.JSONDecodeError:
            continue
        if ev.get('Action') == 'run' and ev.get('Test'):
            ran.add(f"{ev.get('Package')}.{ev.get('Test')}")
    return ran


def go_test_env():
    """The environment of every Go baseline and mutant, on either build path."""
    extra_env = {
        'PEER_TEST_REQUIRE_FENCE_PROBES': '1',
        'PEER_TEST_CODEX_SANDBOX_PROBES': '1',
        'PEER_TEST_REAL_SEAT_BINARIES': '1',
    }
    if 'PEER_TEST_GEMINI_FENCE_PROBES' in os.environ:
        extra_env['PEER_TEST_GEMINI_FENCE_PROBES'] = os.environ['PEER_TEST_GEMINI_FENCE_PROBES']
    return sanitized_runner_env(extra_env)


def run_go(specs, out_json, cwd=None, execution_root=None, expect_fail=None, tags=None):
    """Run the PACKAGES containing `specs` and report fully-qualified failures.

    The failure-name oracle is the one tools/floor/blocked_set.py's go-parse
    already established: `go test -json` emits an event with Action == 'fail'
    and a Test field for each failing test (a package-level failure carries no
    Test and is deliberately NOT reported as a test name — it is a build or
    vet failure, which expect_fail must never be able to satisfy).

    PEER_TEST_REQUIRE_FENCE_PROBES=1 mirrors floor.sh's own go_test phase: a
    probe that t.Skip()s asserts nothing, and a baseline that "passes" by
    skipping is not a baseline.

    PEER_TEST_GEMINI_FENCE_PROBES is passed through from the caller's
    environment when set, rather than stripped by the sanitizer. It is not a secret and it is not ambient: a CI caller sets it to "0"
    as an EXPLICIT decline of the live-quota gemini suite,
    and under REQUIRE_FENCE_PROBES=1 an *unset* variable still fails closed —
    so dropping a caller's declared "0" turns an honest decline into a
    demand for real agy quota the mutation runner has no business making.
    """
    execution_root = execution_root or repo_root
    pkg_dirs = []
    for spec in specs:
        d = os.path.realpath(os.path.join(execution_root, os.path.dirname(spec)))
        if d not in pkg_dirs:
            pkg_dirs.append(d)
    cmd = [mutate_go_cmd, 'test', '-count=1', '-json']
    if tags:
        cmd += ['-tags', ','.join(tags)]
    run_pattern = None
    if expect_fail and os.environ.get('FLOOR_MUTATION_FULL_PACKAGE') != '1':
        import_paths = go_import_paths(pkg_dirs, cwd or execution_root)
        if import_paths:
            run_pattern = go_run_pattern(expect_fail, import_paths)
    if run_pattern:
        cmd += ['-run', run_pattern]
    cmd += pkg_dirs
    env = go_test_env()
    with slots.alone(run_pattern or ''):
        r = run_runner(cmd, cwd=(cwd or execution_root), timeout=600, env=env)
    if run_pattern and not set(expect_fail) <= go_tests_that_ran(r.stdout):
        cmd = [c for c in cmd if c not in ('-run', run_pattern)]
        r = run_runner(cmd, cwd=(cwd or execution_root), timeout=600, env=env)
    with open(out_json, 'w') as f:
        f.write(r.stdout)
    failing, refused, build_failed, pkg_failed_without_test_failure = classify_go_events(r.stdout)
    rc = r.returncode
    if rc != 0 and not failing and refused and not build_failed and not pkg_failed_without_test_failure:
        rc = 0
    return rc, failing, r.stdout, r.stderr, len(refused), build_failed, pkg_failed_without_test_failure


def run_runner(cmd, cwd, timeout, env):
    """Run a mutation runner in its own process group.

    A runner timeout invalidates its reusable checkout: test subprocesses can
    outlive their parent and keep writing after ``subprocess.run`` has killed
    only that parent.  Owning a process group lets the timeout path kill every
    process the runner started before its slot can ever be handed out again.
    """
    if not runner_process_groups_supported():
        raise RuntimeError('mutation runner requires Python 3.11+ on POSIX for process_group isolation')
    if os.name == 'posix':
        with _live_runner_lock:
            if _runner_interrupted[0]:
                raise SystemExit(128 + signal.SIGTERM)
    popen_options = {}
    if os.name == 'posix':
        popen_options['process_group'] = 0
    with tempfile.TemporaryFile(mode='w+t') as stdout_file, tempfile.TemporaryFile(mode='w+t') as stderr_file:
        previous_mask = _block_runner_signals()
        try:
            process = subprocess.Popen(
                cmd,
                cwd=cwd,
                stdout=stdout_file,
                stderr=stderr_file,
                text=True,
                env=env,
                **popen_options,
            )
            if os.name == 'posix':
                with _live_runner_lock:
                    stopping = _runner_interrupted[0]
                    if not stopping:
                        _live_runner_pgroups.add(process.pid)
                if stopping:
                    _kill_runner_process_group(process)
                    try:
                        process.communicate()
                    except BaseException:
                        pass
                    raise SystemExit(128 + signal.SIGTERM)
        finally:
            _restore_runner_signals(previous_mask)
        try:
            process.communicate(timeout=timeout)
        except subprocess.TimeoutExpired:
            _kill_runner_process_group(process)
            if os.name == 'posix':
                with _live_runner_lock:
                    _live_runner_pgroups.discard(process.pid)
            process.communicate()
            stdout_file.seek(0)
            stderr_file.seek(0)
            raise subprocess.TimeoutExpired(cmd, timeout, output=stdout_file.read(), stderr=stderr_file.read())
        except BaseException:
            _kill_runner_process_group(process)
            if os.name == 'posix':
                with _live_runner_lock:
                    _live_runner_pgroups.discard(process.pid)
            try:
                process.communicate()
            except BaseException:
                pass
            raise
        finally:
            previous_mask = _block_runner_signals()
            try:
                if os.name == 'posix':
                    with _live_runner_lock:
                        still_live = process.pid in _live_runner_pgroups
                        _live_runner_pgroups.discard(process.pid)
                    if still_live:
                        try:
                            _kill_runner_process_group(process)
                        except PermissionError:
                            with _live_runner_lock:
                                if not _runner_interrupted[0]:
                                    raise
                else:
                    _kill_runner_process_group(process)
            finally:
                _restore_runner_signals(previous_mask)
        with _live_runner_lock:
            interrupted_while_waiting = _runner_interrupted[0]
        if interrupted_while_waiting:
            raise SystemExit(128 + signal.SIGTERM)
        stdout_file.seek(0)
        stderr_file.seek(0)
        return subprocess.CompletedProcess(cmd, process.returncode, stdout_file.read(), stderr_file.read())


REFUSED_SKIP_MARKER = 'PEER_TEST_REQUIRE_FENCE_PROBES=1: refusing to skip a behavioural fence probe'
def classify_go_events(stdout):
    """Split `go test -json` failures into real ones and refused skips.

    A failing test is a refused skip when its own output carries
    REFUSED_SKIP_MARKER, or when every failing subtest under it is one and its
    own output carries no other failure line. Anything else is a real failure.

    Go emits a package-level ``fail`` event after either a test failure or a
    failed build, so that event is not enough to classify a mutant. Go 1.24+
    supplies an explicit ``build-fail`` event for the latter. The FailedBuild
    field and ``[build failed]`` / ``[setup failed]`` package output cover the
    corresponding package-level forms. In particular, a package whose only
    test fails must remain a test failure, even though it has no passing test.

    ``pkg_failed_without_test_failure`` is deliberately broader than
    ``build_failed``. It does not label a mutant as non-compiling, but it does
    prevent a refused-skip tolerance from hiding a second package that failed
    before emitting any test result.
    """
    outputs, failed, failed_test_packages, failed_packages, build_failed = {}, [], set(), set(), False
    for line in stdout.splitlines():
        try:
            ev = json.loads(line)
        except json.JSONDecodeError:
            continue  # `go test -json` interleaves non-JSON toolchain noise
        pkg, test, action = ev.get('Package'), ev.get('Test'), ev.get('Action')
        if action == 'build-fail':
            build_failed = True
        if not test and action == 'fail' and ev.get('FailedBuild'):
            build_failed = True
        if test:
            key = f"{pkg}.{test}"
            if action == 'output':
                outputs.setdefault(key, []).append(ev.get('Output', ''))
            elif action == 'fail':
                failed.append(key)
                failed_test_packages.add(pkg)
        elif action == 'fail':
            failed_packages.add(pkg)
        elif action == 'output':
            output = ev.get('Output', '')
            if '[build failed]' in output or '[setup failed]' in output:
                build_failed = True
    failed_set = set(failed)

    def refused(key):
        out = ''.join(outputs.get(key, []))
        if REFUSED_SKIP_MARKER in out:
            return True
        kids = [k for k in failed_set if k.startswith(key + '/') and '/' not in k[len(key) + 1:]]
        if not kids or not all(refused(k) for k in kids):
            return False
        own = [l for l in outputs.get(key, []) if '_test.go:' in l]
        return not own

    real = [k for k in failed if not refused(k)]
    tolerated = [k for k in failed if refused(k)]
    pkg_failed_without_test_failure = any(pkg not in failed_test_packages for pkg in failed_packages)
    return real, tolerated, build_failed, pkg_failed_without_test_failure


def compiler_detail(stdout, stderr, tool):
    """Keep the first useful compiler diagnostic in the durable receipt."""
    if tool == 'go':
        for line in stdout.splitlines():
            try:
                event = json.loads(line)
            except json.JSONDecodeError:
                continue
            if event.get('Action') != 'build-output':
                continue
            for output_line in event.get('Output', '').splitlines():
                match = re.search(r'\S+\.go:\d+:\d+: .+', output_line)
                if match:
                    return match.group(0)
    for line in (stderr or '').splitlines() + (stdout or '').splitlines():
        stripped = line.strip()
        if tool == 'node' and re.match(r'^\w*SyntaxError: ', stripped):
            return stripped
        if tool == 'go' and re.match(r'^\S+\.go:\d+:\d+: ', stripped):
            return stripped
    return next(
        (line.strip() for line in (stderr or '').splitlines() + (stdout or '').splitlines() if line.strip()),
        'compiler exited without diagnostic output',
    )


def node_check(path, cwd):
    """Parse one JavaScript file without asking Jest or Babel to transform it."""
    return subprocess.run(
        ['node', '--check', path],
        cwd=cwd,
        capture_output=True,
        text=True,
        timeout=30,
        env=sanitized_runner_env(),
    )


def jest_name_pattern(names):
    """A `jest -t` pattern that selects exactly these full test names."""
    return '^(' + '|'.join(_go_re_escape(name) for name in names) + ')$'


def run_jest(specs, out_json, cwd=None, execution_root=None, expect_fail=None):
    """Run only the pre-registered tests, or whole spec files if one did not run.

    A floor that a test starts shares this run's Go cache, so it may never clear
    it: other baselines and mutants are building from it at the same time.
    """
    if whole_packages():
        expect_fail = None
    rc, statuses, r = _run_jest(specs, out_json, cwd, execution_root, expect_fail)
    if expect_fail and any(statuses.get(name) not in ('passed', 'failed') for name in expect_fail):
        rc, statuses, r = _run_jest(specs, out_json, cwd, execution_root, None)
    failing = [name for name, status in statuses.items() if status == 'failed']
    return rc, failing, r.stdout, r.stderr, 0, False, False


def _run_jest(specs, out_json, cwd, execution_root, names):
    execution_root = execution_root or repo_root
    try:
        os.unlink(out_json)
    except FileNotFoundError:
        pass
    cmd = mutate_jest_cmd.split() + list(specs) + ['--silent', '--json', f'--outputFile={out_json}']
    if names:
        cmd += ['-t', jest_name_pattern(names)]
    if cwd is not None and os.path.realpath(cwd) != os.path.realpath(execution_root):
        cmd = cmd + ['--rootDir', execution_root]
    else:
        cwd = execution_root
    env = sanitized_runner_env()
    if env.get('GOCACHE'):
        env['FLOOR_GOCACHE'] = env['GOCACHE']
        env['FLOOR_GOCACHE_ALLOW_SHARED'] = '1'
        env['FLOOR_GOCACHE_MAX_GB'] = '1024'
    r = run_runner(cmd, cwd=cwd, timeout=600, env=env)
    statuses = {}
    try:
        with open(out_json) as f:
            d = json.load(f)
        for tr in d.get('testResults', []):
            for a in tr.get('assertionResults', []):
                name = a.get('fullName') or a.get('title')
                if statuses.get(name) != 'failed':
                    statuses[name] = a.get('status')
    except (FileNotFoundError, json.JSONDecodeError):
        pass
    return r.returncode, statuses, r


_engine_started = time.monotonic()


def progress(kind, state, **fields):
    """Emit liveness without contaminating the one JSON receipt on stdout."""
    fields['at'] = f'{time.monotonic() - _engine_started:.0f}s'
    details = ' '.join(f'{key}={value}' for key, value in fields.items())
    print(f'floor: mutation {kind} {state}' + (f' {details}' if details else ''), file=sys.stderr, flush=True)


def runner_package_set(runner, specs):
    """Return the runner's execution target set, independent of entry order."""
    if runner == 'go':
        return tuple(sorted({os.path.normpath(os.path.dirname(spec) or '.') for spec in specs}))
    return tuple(sorted(set(specs)))


def whole_packages():
    return os.environ.get('FLOOR_MUTATION_FULL_PACKAGE') == '1'


def baseline_key(runner, specs, entry_cwd, expect_fail=None, tags=None):
    """Key by selection so baseline and mutant use identical `-run` inputs."""
    selection = tuple(sorted(expect_fail)) if expect_fail and not whole_packages() else None
    key = (runner, runner_package_set(runner, specs), os.path.relpath(entry_cwd, repo_root), selection)
    return key + (tuple(sorted(tags)),) if tags else key


def source_tree_unmutated():
    """Byte-check the source tree before taking a reusable baseline.

    floor.sh rejects a dirty tree before calling us.  Rechecking matters here:
    a shared baseline cannot be evidence for several entries if an in-process
    mutation changed the tree before it was taken.  `git diff --quiet`
    compares working bytes to the index; the cached comparison covers staged
    content too.  Runner-created untracked logs are deliberately outside this
    byte check: they are not a mutation of the committed tree and must not
    poison a later independent baseline in the same proof.
    """
    checks = (
        ('working tree differs from the index', ('diff', '--quiet', '--no-ext-diff', '--')),
        ('index differs from HEAD', ('diff', '--cached', '--quiet', '--no-ext-diff', '--')),
    )
    for why, args in checks:
        checked = git(*args)
        if checked.returncode not in (0, 1):
            return False, f'could not byte-check unmutated tree: {checked.stderr.strip()}'
        if checked.returncode == 1:
            return False, f'cannot take baseline: {why}'
    return True, None


def find_node_modules(start):
    """Find the installed Node tree a clean disposable checkout may reuse."""
    here = os.path.realpath(start)
    while True:
        candidate = os.path.join(here, 'node_modules')
        if os.path.isdir(candidate):
            return candidate
        parent = os.path.dirname(here)
        if parent == here:
            return None
        here = parent


def disposable_checkout(idx):
    """Create an isolated local Git checkout for one mutation attempt.

    A shared clone gets a fresh index and worktree but shares only immutable
    Git objects with its source.  Unlike hardlinked files, it cannot write a
    mutation through to the source inode.
    """
    holder = tempfile.mkdtemp(prefix=f'mutation-{idx}-', dir=workdir)
    checkout = os.path.join(holder, 'repo')
    cloned = subprocess.run(
        ['git', 'clone', '--shared', '--quiet', repo_root, checkout],
        capture_output=True,
        text=True,
        timeout=120,
        env=sanitized_runner_env(),
    )
    if cloned.returncode != 0:
        shutil.rmtree(holder, ignore_errors=True)
        raise RuntimeError(f'disposable checkout failed: {cloned.stderr.strip()}')

    module_root = find_node_modules(repo_root)
    checkout_modules = os.path.join(checkout, 'node_modules')
    if module_root and not os.path.lexists(checkout_modules):
        os.symlink(module_root, checkout_modules, target_is_directory=True)
    return holder, checkout


_slot_lock = threading.Lock()
_free_slots = []
_slot_seq = [0]
_head_sha = None
_slot_root = os.environ.get('FLOOR_MUTATION_SLOT_ROOT') or None


def _slot_git(checkout, *args, timeout=120):
    return subprocess.run(['git', '-C', checkout, *args], capture_output=True, text=True,
                          timeout=timeout, env=sanitized_runner_env())


def _reset_slot(checkout):
    """Check HEAD out in a fresh clone; True only if verified clean.

    `git status` rereads every file here, since they are as young as the index.
    """
    steps = (
        ('checkout', '--quiet', '--force', '--detach', _head_sha),
        ('clean', '-ffdxq', '-e', '/node_modules'),
    )
    for step in steps:
        if _slot_git(checkout, *step).returncode != 0:
            return False
    return _is_clean(checkout)


def _is_clean(checkout):
    status = _slot_git(checkout, 'status', '--porcelain', '--ignored', '--untracked-files=all')
    if status.returncode != 0:
        return False
    leftovers = [l for l in status.stdout.splitlines() if l[3:].rstrip('/') != 'node_modules']
    return not leftovers


_pristine = {}
_pristine_lock = threading.Lock()


def _pristine_checkout():
    """One verified clone of HEAD to copy from, or None when git could not make it.

    A copy takes a tenth of the time of a clone, because git need not unpack and
    reread every file. It keeps modification times, and `core.checkStat=minimal`
    lets git accept them and the sizes as proof that a copied file is the same.
    """
    with _pristine_lock:
        if _head_sha not in _pristine:
            checkout = os.path.join(workdir, 'pristine', 'repo')
            _pristine[_head_sha] = checkout if _clone_checkout(os.path.dirname(checkout), checkout) else None
        return _pristine[_head_sha]


def _clone_checkout(holder, checkout):
    os.makedirs(holder, exist_ok=True)
    cloned = subprocess.run(
        ['git', 'clone', '--shared', '--quiet', '--no-checkout', '-c', 'core.checkStat=minimal',
         '-c', 'core.trustctime=false', repo_root, checkout],
        capture_output=True, text=True, timeout=120, env=sanitized_runner_env(),
    )
    if cloned.returncode != 0:
        return False
    module_root = find_node_modules(repo_root)
    checkout_modules = os.path.join(checkout, 'node_modules')
    if module_root and not os.path.lexists(checkout_modules):
        os.symlink(module_root, checkout_modules, target_is_directory=True)
    return _reset_slot(checkout)


def _freshen_slot(holder, checkout):
    """Replace `.git` and worktree while retaining the cache-relevant path."""
    if os.path.lexists(checkout):
        if os.path.isdir(checkout) and not os.path.islink(checkout):
            shutil.rmtree(checkout, ignore_errors=True)
        else:
            try:
                os.unlink(checkout)
            except OSError:
                return False
    os.makedirs(holder, exist_ok=True)
    pristine = _pristine_checkout()
    if pristine is None:
        return False
    copied = subprocess.run(['cp', '-a', pristine, checkout], capture_output=True, timeout=120)
    return copied.returncode == 0 and _is_clean(checkout)


def acquire_slot():
    """Hand out a worker checkout at a STABLE path.

    Why slots, not one clone per mutant: Go hashes a package's absolute
    directory into its build-cache key unless -trimpath is set
    (cmd/go/internal/work/exec.go, buildActionID). A fresh clone path per
    mutant therefore recompiled every main-module package in every mutant and
    grew the cache by a full module build each time. A slot keeps its path, so
    only the mutated package and its importers recompile. Each slot is still
    an independent `git clone --shared` (own index and worktree, shared
    immutable objects), used by one worker at a time. Before every mutant the
    clone is recreated at the same path, giving it fresh Git administration,
    then its checkout is reset and byte-verified.

    With FLOOR_MUTATION_SLOT_ROOT set, slots live there and survive the run
    (stable paths across runs as well); otherwise they live in the run's
    workdir and go away with it.
    """
    global _head_sha
    while True:
        with _slot_lock:
            if _head_sha is None:
                _head_sha = git('rev-parse', 'HEAD').stdout.strip()
            if _free_slots:
                holder, checkout = _free_slots.pop()
                reused = True
            else:
                reused = False
                while True:
                    n = _slot_seq[0]
                    _slot_seq[0] += 1
                    holder = os.path.join(_slot_root or workdir, f'slot-{n}')
                    lock = holder + '.lock'
                    if _slot_root:
                        try:
                            os.makedirs(_slot_root, exist_ok=True)
                            os.mkdir(lock)
                        except FileExistsError:
                            continue  # another concurrent floor run holds this slot
                    break
                checkout = os.path.join(holder, 'repo')
        try:
            refreshed = _freshen_slot(holder, checkout)
        except BaseException:
            _retire_slot(holder)
            raise
        if refreshed:
            return holder, checkout
        _retire_slot(holder)
        if not reused:
            raise RuntimeError('slot checkout did not recreate and verify clean')


def release_slot(holder, checkout, healthy):
    if healthy:
        with _slot_lock:
            _free_slots.append((holder, checkout))
    else:
        _retire_slot(holder)


def _retire_slot(holder):
    shutil.rmtree(holder, ignore_errors=True)
    if _slot_root:
        try:
            os.rmdir(holder + '.lock')
        except OSError:
            pass


def release_all_slots():
    """End of run: drop slot locks (persistent root) or the slots themselves."""
    with _slot_lock:
        slots, _free_slots[:] = list(_free_slots), []
    for holder, _checkout in slots:
        if _slot_root:
            try:
                os.rmdir(holder + '.lock')
            except OSError:
                pass
        else:
            shutil.rmtree(holder, ignore_errors=True)


def worker_count():
    """Resolve a bounded worker count without making it part of the receipt."""
    supplied = os.environ.get('FLOOR_MUTATION_WORKERS')
    if supplied is None or supplied == '':
        return max(1, os.cpu_count() or 1), None
    try:
        count = int(supplied)
    except ValueError:
        return None, 'FLOOR_MUTATION_WORKERS must be a positive integer'
    if count < 1:
        return None, 'FLOOR_MUTATION_WORKERS must be a positive integer'
    return count, None


class Turns:
    """Who may run a test now: the machine's shared slots, or `workers` at once."""

    def __init__(self, workers):
        self.shared = slots.folder() is not None
        self.free = threading.Semaphore(workers)

    def acquire(self, spare=False):
        if self.shared:
            return slots.take(spare=spare)
        self.free.acquire()
        return None

    def release(self, held):
        if self.shared:
            slots.give_back(held)
        else:
            self.free.release()


def static_entry(idx, entry):
    """Validate source-only facts before grouping or making worker copies."""
    label = entry.get('label', '<unlabeled>')
    anchor = check_anchor(repo_root, entry)
    file_rel = anchor.get('file')
    find_s = entry.get('find')
    specs = entry.get('specs', [])
    entry_result = {
        'label': label,
        'entry_source': entry.get('_source'),
        'file': file_rel,
        'specs': specs,
        'expect_fail': entry.get('expect_fail', []),
        'cwd': entry.get('cwd', '.'),
        'runner': entry.get('runner', 'jest'),
        'anchor_sha256': hashlib.sha256(find_s.encode()).hexdigest() if isinstance(find_s, str) else None,
    }
    if anchor['error']:
        entry_result.update({'ok': False, 'error': anchor['error']})
        return None, entry_result

    runner, runner_error = entry_runner(entry)
    if runner_error:
        entry_result.update({'ok': False, 'error': runner_error})
        return None, entry_result

    goos = entry.get('goos')
    if runner == 'go' and goos:
        host_goos = subprocess.run([mutate_go_cmd, 'env', 'GOOS'], capture_output=True, text=True).stdout.strip()
        if host_goos not in goos:
            entry_result.update({'ok': True, 'killed': None, 'skipped': f'guarded site runs on {goos} only; this host is {host_goos}'})
            return None, entry_result

    entry_cwd, cwd_error = resolve_entry_cwd(entry)
    if cwd_error:
        entry_result.update({'ok': False, 'error': cwd_error})
        return None, entry_result
    original = anchor['original']

    return {
        'idx': idx,
        'entry': entry,
        'runner': runner,
        'run_specs': (functools.partial(run_go, tags=entry.get('tags')) if entry.get('tags') else run_go) if runner == 'go' else run_jest,
        'entry_cwd': entry_cwd,
        'cwd_rel': os.path.relpath(entry_cwd, repo_root),
        'original': original,
        'result': entry_result,
        'baseline_key': baseline_key(runner, specs, entry_cwd, entry.get('expect_fail'), entry.get('tags') if runner == 'go' else None),
    }, entry_result


def go_union_baseline(groups_list):
    """Take one whole-package Go baseline for compatible root-cwd groups."""
    taken = [
        (index, group) for index, group in groups_list
        if group['key'][0] == 'go' and group['key'][2] == '.' and group['key'][3] is None and len(group['key']) == 4
    ]
    if len(taken) < 2 or os.environ.get('FLOOR_MUTATION_SERIAL_BASELINES') == '1':
        return {}
    started = time.monotonic()
    rel_pkgs = sorted({pkg for _, group in taken for pkg in group['key'][1]})
    progress('baseline', 'start', group='union', runner='go', packages=len(rel_pkgs))
    clean, clean_error = source_tree_unmutated()
    if not clean:
        return {
            index: ({
                'runner': 'go', 'package_set': list(group['key'][1]), 'cwd': '.',
                'entry_count': len(group['contexts']), 'ok': False,
                'tree_unmutated': False, 'error': clean_error,
            }, None, [], 0)
            for index, group in taken
        }
    package_dirs = [os.path.realpath(os.path.join(repo_root, rel)) for rel in rel_pkgs]
    import_paths = go_import_paths(package_dirs, repo_root)
    if not import_paths or len(import_paths) != len(rel_pkgs):
        return {}
    by_rel = dict(zip(rel_pkgs, import_paths))
    extra_env = {
        'PEER_TEST_REQUIRE_FENCE_PROBES': '1',
        'PEER_TEST_CODEX_SANDBOX_PROBES': '1',
        'PEER_TEST_REAL_SEAT_BINARIES': '1',
    }
    if 'PEER_TEST_GEMINI_FENCE_PROBES' in os.environ:
        extra_env['PEER_TEST_GEMINI_FENCE_PROBES'] = os.environ['PEER_TEST_GEMINI_FENCE_PROBES']
    try:
        run = run_runner(
            [mutate_go_cmd, 'test', '-count=1', '-json'] + package_dirs,
            cwd=repo_root, timeout=1800, env=sanitized_runner_env(extra_env),
        )
    except (OSError, subprocess.SubprocessError):
        return {}
    with open(os.path.join(workdir, f'baseline-union-{threading.get_ident()}.json'), 'w') as f:
        f.write(run.stdout)
    _, _, any_build_failed, _ = classify_go_events(run.stdout)
    per_package_lines = {}
    for line in run.stdout.splitlines():
        try:
            package = json.loads(line).get('Package')
        except json.JSONDecodeError:
            continue
        if package:
            per_package_lines.setdefault(package, []).append(line)
    per_package = {}
    for rel, import_path in by_rel.items():
        lines = per_package_lines.get(import_path)
        if not lines:
            per_package[rel] = (['<no test events for ' + import_path + '>'], [], True, True)
        else:
            per_package[rel] = classify_go_events('\n'.join(lines))
    result = {}
    for index, group in taken:
        failing, refused, build_failed, package_failure = [], [], any_build_failed, False
        for rel in group['key'][1]:
            failed, declined, did_not_build, failed_without_test = per_package[rel]
            failing += failed
            refused += declined
            build_failed = build_failed or did_not_build
            package_failure = package_failure or failed_without_test
        rc = 1 if (failing or build_failed or package_failure) else 0
        record = {
            'runner': 'go', 'package_set': list(group['key'][1]), 'cwd': '.',
            'entry_count': len(group['contexts']), 'ok': rc == 0,
            'tree_unmutated': True, 'union': True,
        }
        if rc != 0:
            record['failing'] = failing
        if build_failed:
            record['build_failed'] = True
        if package_failure:
            record['pkg_failed_without_test_failure'] = True
        if refused:
            record['refused_skips'] = len(refused)
        result[index] = (record, rc, failing, len(refused))
    progress('baseline', 'finish', group='union',
             status='ok' if all(value[1] == 0 for value in result.values()) else 'failed',
             elapsed_ms=int((time.monotonic() - started) * 1000))
    return result


def run_baseline(group_index, group):
    """Take one source-tree baseline for all entries with this target set."""
    exemplar = group['contexts'][0]
    runner, package_set, cwd_rel, selection = group['key'][:4]
    tags = group['key'][4] if len(group['key']) > 4 else ()
    record = {
        'runner': runner,
        'package_set': list(package_set),
        'cwd': cwd_rel,
        'entry_count': len(group['contexts']),
    }
    if selection:
        record['selected_tests'] = list(selection)
    if tags:
        record['tags'] = list(tags)
    started = time.monotonic()
    progress('baseline', 'start', group=group_index, runner=runner, entries=len(group['contexts']))
    clean, clean_error = source_tree_unmutated()
    if not clean:
        record.update({'ok': False, 'tree_unmutated': False, 'error': clean_error})
        progress('baseline', 'finish', group=group_index, status='refused')
        return record, None, [], 0
    try:
        rc, failing, _, _, refused, build_failed, pkg_failed_without_test_failure = exemplar['run_specs'](
            exemplar['entry'].get('specs', []),
            os.path.join(workdir, f'baseline-{threading.get_ident()}.json'),
            exemplar['entry_cwd'],
            repo_root,
            expect_fail=list(selection) if selection else None,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        record.update({'ok': False, 'tree_unmutated': True, 'error': f'baseline runner error: {exc}'})
        progress('baseline', 'finish', group=group_index, status='error')
        return record, None, [], 0
    record.update({'ok': rc == 0, 'tree_unmutated': True})
    if rc != 0:
        record['failing'] = failing
    if build_failed:
        record['build_failed'] = True
    if pkg_failed_without_test_failure:
        record['pkg_failed_without_test_failure'] = True
    if runner == 'go' and refused:
        record['refused_skips'] = refused
    progress('baseline', 'finish', group=group_index, status='ok' if rc == 0 else 'failed',
             elapsed_ms=int((time.monotonic() - started) * 1000))
    return record, rc, failing, refused


_baseline_locks = {}


def run_baselines(groups_list, done, workers, turns=None, settled=lambda index, outcome: None):
    """Take the remaining baselines, never two over one spec file or package.

    They share the source checkout, as `go test ./...` and jest already do for
    different packages and files; one package twice at once would be new. Two
    calls can overlap, so the locks belong to the process. `settled` hears of
    each baseline at once, so that nothing waits for the slowest.
    """
    def take(item):
        index, group = item
        held = [_baseline_locks.setdefault((group['key'][0], target), threading.Lock()) for target in sorted(group['key'][1])]
        for lock in held:
            lock.acquire()
        turn = turns.acquire() if turns else None
        try:
            outcome = run_baseline(index, group)
        finally:
            if turns:
                turns.release(turn)
            for lock in reversed(held):
                lock.release()
        settled(index, outcome)
        return outcome

    results = dict(done)
    for index, outcome in results.items():
        settled(index, outcome)
    todo = [item for item in groups_list if item[0] not in done]
    if todo:
        with concurrent.futures.ThreadPoolExecutor(max_workers=min(workers, len(todo))) as pool:
            for (index, _), outcome in zip(todo, pool.map(take, todo)):
                results[index] = outcome
    return results


_cache_dir = os.environ.get('FLOOR_MUTATION_CACHE') or None
_cache_inputs_memo = {}
_cache_lock = threading.Lock()
_cache_debug_lock = threading.Lock()
DEFAULT_CACHE_EXTRA = 'go.mod go.sum package.json package-lock.json jest.config.js schemas tools/floor/mutate_engine.py'
_CACHE_INPUT_MANIFEST_ENV = 'FLOOR_MUTATION_CACHE_INPUTS'
_declared_cache_inputs_memo = []


def _hash_filesystem(path, digest, seen=None):
    seen = seen if seen is not None else set()
    absolute = os.path.abspath(path)
    digest.update(absolute.encode())
    try:
        stat = os.lstat(absolute)
    except OSError:
        digest.update(b'\0absent')
        return
    digest.update(f'\0mode:{stat.st_mode & 0o177777:o}'.encode())
    inode = (stat.st_dev, stat.st_ino)
    if inode in seen:
        digest.update(b'\0cycle')
        return
    seen.add(inode)
    if os.path.islink(absolute):
        digest.update(b'\0symlink\0' + os.readlink(absolute).encode())
        _hash_filesystem(os.path.realpath(absolute), digest, seen)
    elif os.path.isdir(absolute):
        digest.update(b'\0directory')
        try:
            names = sorted(os.listdir(absolute))
        except OSError as exc:
            digest.update(f'\0unreadable:{exc.errno}'.encode())
            return
        for name in names:
            digest.update(b'\0name\0' + name.encode())
            _hash_filesystem(os.path.join(absolute, name), digest, seen)
    elif os.path.isfile(absolute):
        digest.update(b'\0file')
        try:
            with open(absolute, 'rb') as f:
                for chunk in iter(lambda: f.read(1024 * 1024), b''):
                    digest.update(chunk)
        except OSError as exc:
            digest.update(f'\0unreadable:{exc.errno}'.encode())
    else:
        digest.update(f'\0special:{stat.st_size}:{stat.st_mtime_ns}'.encode())


def _filesystem_id(path):
    digest = hashlib.sha256()
    _hash_filesystem(path, digest)
    return digest.hexdigest()


def _resolve_declared_path(path):
    expanded = os.path.expandvars(os.path.expanduser(path))
    return expanded if os.path.isabs(expanded) else os.path.join(repo_root, expanded)


def _resolve_executable(command):
    if os.sep in command or (os.altsep and os.altsep in command):
        return _resolve_declared_path(command)
    return shutil.which(command, path=os.environ.get('PATH'))


def _declared_cache_inputs():
    """Fingerprint declared ambient inputs; an incomplete manifest disables cache."""
    if _declared_cache_inputs_memo:
        return _declared_cache_inputs_memo[0]
    manifest_name = os.environ.get(_CACHE_INPUT_MANIFEST_ENV)
    if not manifest_name:
        return None
    manifest_path = _resolve_declared_path(manifest_name)
    try:
        with open(manifest_path) as f:
            manifest = json.load(f)
    except (OSError, json.JSONDecodeError):
        return None
    environment = manifest.get('environment')
    executables = manifest.get('executables')
    paths = manifest.get('paths')
    if (manifest.get('version') != 1 or manifest.get('hermetic') is not True
            or not isinstance(environment, list) or not isinstance(executables, list)
            or not isinstance(paths, list)
            or any(not isinstance(item, str) or not item for item in environment + executables + paths)
            or not {'HOME', 'PATH'} <= set(environment)):
        return None

    command = shlex.split(mutate_jest_cmd)
    commands = list(dict.fromkeys(executables + [mutate_go_cmd, command[0] if command else '', 'node', 'git']))
    resolved = {}
    for executable in commands:
        if not executable:
            return None
        executable_path = _resolve_executable(executable)
        if not executable_path or not os.path.isfile(executable_path):
            return None
        resolved[executable] = {
            'path': os.path.realpath(executable_path),
            'content': _filesystem_id(executable_path),
        }
    scratch_environment = {'TMPDIR', 'TMP', 'TEMP', 'GOCACHE', 'GOTMPDIR'}
    environment_names = (set(environment) | set(sanitized_runner_env())) - scratch_environment
    declared = {
        'manifest': _filesystem_id(manifest_path),
        'environment': {name: os.environ.get(name) for name in sorted(environment_names)},
        'executables': resolved,
        'paths': {path: _filesystem_id(_resolve_declared_path(path)) for path in paths},
    }
    _declared_cache_inputs_memo.append(declared)
    return declared


def _tree_id(rel):
    r = git('rev-parse', f'HEAD:{rel}' if rel not in ('', '.') else 'HEAD^{tree}')
    return r.stdout.strip() if r.returncode == 0 else f'absent:{rel}'


def _cache_inputs(context):
    """Content ids of everything a mutant verdict is assumed to depend on.

    Go: the git tree id of every main-module package directory in the spec
    packages' test dependency closure (`go list -deps -test`), which covers
    sources, testdata and embedded files, plus FLOOR_MUTATION_CACHE_EXTRA
    paths. Jest: the whole HEAD tree (a hit then only means "same commit",
    i.e. resume after an interrupted run).

    Ambient inputs are covered separately by the required declared hermetic
    input manifest. The tag tier never sets FLOOR_MUTATION_CACHE.
    """
    baseline = context['baseline_key']
    key = (context['runner'], baseline[1], baseline[2])
    with _cache_lock:
        if key in _cache_inputs_memo:
            return _cache_inputs_memo[key]
    if context['runner'] != 'go':
        ids = {'HEAD^{tree}': _tree_id('.')}
    else:
        pkg_dirs = sorted({os.path.dirname(s) or '.' for s in context['entry'].get('specs', [])})
        listed = subprocess.run(
            [mutate_go_cmd, 'list', '-deps', '-test', '-f',
             '{{if .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}'] + ['./' + d for d in pkg_dirs],
            cwd=repo_root, capture_output=True, text=True, timeout=300, env=sanitized_runner_env(),
        )
        if listed.returncode != 0:
            return None
        root_real = os.path.realpath(repo_root)
        rels = sorted({os.path.relpath(os.path.realpath(d), root_real) for d in listed.stdout.split() if d})
        ids = {rel: _tree_id(rel) for rel in rels}
        for extra in os.environ.get('FLOOR_MUTATION_CACHE_EXTRA', DEFAULT_CACHE_EXTRA).split():
            ids['extra:' + extra] = _tree_id(extra)
    with _cache_lock:
        _cache_inputs_memo[key] = ids
    return ids


_toolchain_id = []


def _toolchain():
    if not _toolchain_id:
        go_v = subprocess.run([mutate_go_cmd, 'env', 'GOVERSION', 'GOOS', 'GOARCH'], capture_output=True, text=True, env=sanitized_runner_env()).stdout.split()
        node_v = subprocess.run(['node', '--version'], capture_output=True, text=True).stdout.strip()
        _toolchain_id.append({'go': go_v, 'node': node_v, 'mutate_jest_cmd': mutate_jest_cmd})
    return _toolchain_id[0]


def _write_cache_debug(context, status, key=None, components=None):
    if os.environ.get('FLOOR_MUTATION_CACHE_DEBUG') != '1' or not _cache_dir:
        return
    record = {
        'entry_index': context.get('idx'),
        'entry_label': context.get('entry', {}).get('label'),
        'status': status,
        'key': key,
        'components': components,
    }
    try:
        with _cache_debug_lock:
            os.makedirs(_cache_dir, exist_ok=True)
            with open(os.path.join(_cache_dir, 'cache-debug.jsonl'), 'a') as f:
                f.write(json.dumps(record, sort_keys=True) + '\n')
    except OSError:
        pass


def cache_key(context):
    if not _cache_dir:
        return None
    entry = {k: v for k, v in context['entry'].items() if k != '_source'}
    declared = _declared_cache_inputs()
    if declared is None:
        _write_cache_debug(context, 'disabled: undeclared-or-invalid-ambient-inputs', components={'entry': entry})
        return None
    inputs = _cache_inputs(context)
    if inputs is None:
        _write_cache_debug(context, 'disabled: unreadable-tree-inputs', components={'entry': entry, 'declared': declared})
        return None
    env_flags = {k: os.environ.get(k) for k in ('PEER_TEST_GEMINI_FENCE_PROBES', 'FLOOR_MUTATION_FULL_PACKAGE')}
    file_rel = entry.get('file')
    mutated_file = {
        'path': file_rel,
        'original_sha256': hashlib.sha256(context['original'].encode()).hexdigest(),
    }
    components = {'v': 4, 'entry': entry, 'mutated_file': mutated_file, 'inputs': inputs, 'declared': declared,
                  'toolchain': _toolchain(), 'env': env_flags}
    material = json.dumps(components, sort_keys=True)
    key = hashlib.sha256(material.encode()).hexdigest()
    _write_cache_debug(context, 'keyed', key=key, components=components)
    return key


CACHED_FIELDS = ('ok', 'killed', 'observed_failing')


def cache_get(key):
    if not key:
        return None
    try:
        with open(os.path.join(_cache_dir, key + '.json')) as f:
            cached = json.load(f)
    except (OSError, json.JSONDecodeError):
        return None
    return cached if cached.get('ok') is True and cached.get('killed') is True else None


def cache_put(key, entry_result):
    """Store only clean kills: a survivor or error must re-run every time."""
    if not key or entry_result.get('ok') is not True or entry_result.get('killed') is not True:
        return
    os.makedirs(_cache_dir, exist_ok=True)
    tmp = os.path.join(_cache_dir, f'.{key}.{os.getpid()}.{threading.get_ident()}.tmp')
    with open(tmp, 'w') as f:
        json.dump({k: entry_result.get(k) for k in CACHED_FIELDS}, f)
    os.replace(tmp, os.path.join(_cache_dir, key + '.json'))


def run_mutant(context):
    """Consult the opt-in verdict cache, then run the mutant in a worker slot."""
    key = None
    try:
        key = cache_key(context)
    except (OSError, subprocess.SubprocessError):
        key = None
    cached = cache_get(key)
    if cached:
        context['result'].update(cached)
        context['result']['cache_hit'] = True
        progress('mutant', 'finish', entry=context['idx'], status='ok', cache='hit', elapsed_ms=0)
        return context['idx'], context['result'], None
    idx, entry_result, critical = _run_mutant_uncached(context)
    if critical is None:
        try:
            cache_put(key, entry_result)
        except OSError:
            pass
    return idx, entry_result, critical


def _run_mutant_uncached(context):
    """Mutate and restore one disposable checkout; never write the source tree."""
    idx = context['idx']
    entry = context['entry']
    entry_result = context['result']
    file_rel = entry['file']
    copy_path = None
    copy_original = None
    holder = None
    checkout = None
    slot_healthy = False
    critical = None
    started = time.monotonic()
    progress('mutant', 'start', entry=idx, runner=context['runner'])
    try:
        holder, checkout = acquire_slot()
        copy_path = os.path.join(checkout, file_rel)
        with open(copy_path) as f:
            copy_original = f.read()
        if copy_original != context['original']:
            entry_result.update({'ok': False, 'error': f'disposable checkout changed {file_rel} before mutation'})
        else:
            node_syntax_applicable = True
            if context['runner'] == 'jest' and os.path.splitext(file_rel)[1].lower() in ('.js', '.mjs', '.cjs'):
                baseline_syntax = node_check(copy_path, checkout)
                if baseline_syntax.returncode != 0:
                    node_syntax_applicable = False
                    entry_result['node_syntax_check'] = 'not_applicable: baseline does not parse with node --check'
            with open(copy_path, 'w') as f:
                f.write(copy_original.replace(entry['find'], entry['replace']))
            copy_cwd = os.path.join(checkout, context['cwd_rel'])
            syntax_failed = False
            if node_syntax_applicable and context['runner'] == 'jest' and os.path.splitext(file_rel)[1].lower() in ('.js', '.mjs', '.cjs'):
                syntax = node_check(copy_path, checkout)
                if syntax.returncode != 0:
                    entry_result.update({
                        'ok': False,
                        'killed': False,
                        'build_failed': True,
                        'error': 'mutant does not compile; the entry proves nothing (fix find/replace so the mutant builds)',
                        'detail': compiler_detail(syntax.stdout, syntax.stderr, 'node'),
                    })
                    syntax_failed = True
            if not syntax_failed:
                rc, failing, runner_stdout, runner_stderr, _, build_failed, _ = context['run_specs'](
                    entry.get('specs', []), os.path.join(holder, f'mutant-{idx}.json'), copy_cwd, checkout,
                    expect_fail=list(context['baseline_key'][3]) if context['baseline_key'][3] else None,
                )
                entry_result['observed_failing'] = failing
                if build_failed:
                    entry_result.update({
                        'ok': False,
                        'killed': False,
                        'build_failed': True,
                        'error': 'mutant does not compile; the entry proves nothing (fix find/replace so the mutant builds)',
                        'detail': compiler_detail(runner_stdout, runner_stderr, 'go'),
                    })
                elif rc == 0:
                    entry_result.update({'ok': False, 'killed': False, 'error': 'MUTANT SURVIVED — specs stayed green with the guarded site broken'})
                else:
                    missing_expected = [name for name in entry.get('expect_fail', []) if name not in failing]
                    if missing_expected:
                        entry_result.update({
                            'ok': False,
                            'killed': False,
                            'error': 'specs went red, but the pre-registered expect_fail test(s) were not among the failures',
                            'missing_expected_fail': missing_expected,
                        })
                    else:
                        entry_result.update({'ok': True, 'killed': True})
        slot_healthy = True
    except (OSError, subprocess.SubprocessError) as exc:
        entry_result.update({'ok': False, 'error': f'mutant runner error: {exc}'})
    finally:
        if copy_path is not None and copy_original is not None:
            try:
                with open(copy_path, 'w') as f:
                    f.write(copy_original)
                with open(copy_path) as f:
                    restored = f.read()
                if restored != copy_original:
                    critical = f'CRITICAL: could not restore {file_rel} in disposable checkout'
                with open(os.path.join(repo_root, file_rel)) as f:
                    source_restored = f.read()
                if source_restored != context['original']:
                    critical = f'CRITICAL: disposable mutation changed source {file_rel}'
            except OSError as exc:
                critical = f'CRITICAL: could not restore {file_rel} in disposable checkout: {exc}'
        if holder:
            try:
                os.unlink(os.path.join(holder, f'mutant-{idx}.json'))
            except OSError:
                pass
            slot_healthy = slot_healthy and critical is None and checkout is not None
            release_slot(holder, checkout, slot_healthy)
        progress('mutant', 'finish', entry=idx, status='ok' if entry_result.get('ok') else 'failed',
                 elapsed_ms=int((time.monotonic() - started) * 1000))
    return idx, entry_result, critical


class SharedBuildSupport:
    """The engine functions shared_build.py may use, by name."""

    def __init__(self):
        self.repo_root, self.workdir, self.go = repo_root, workdir, mutate_go_cmd
        self.go_test_env = go_test_env
        self.acquire_slot, self.release_slot = acquire_slot, release_slot
        self.run_runner, self.progress = run_runner, progress
        self.go_run_pattern, self.go_import_paths = go_run_pattern, go_import_paths
        self.go_tests_that_ran, self.classify_go_events = go_tests_that_ran, classify_go_events


def shared_build_off(why):
    why = ' '.join(why.split())
    print(f'floor: mutation shared-build OFF, so every break gets a build of its own, which is much slower: {why}',
          file=sys.stderr, flush=True)
    return {'off': why}


def prove_from_shared_build(all_contexts, workers, turns, meanwhile):
    """Settle clean kills from one shared build; return the contexts left over.

    `meanwhile` is given the contexts that no shared build can hold. It is not
    called when there is none, and then they are left over too.
    """
    chosen = [c for c in all_contexts if shared_build.eligible(c)]
    if len(chosen) < shared_build.MIN_ENTRIES:
        return all_contexts, None
    if os.environ.get('FLOOR_MUTATION_REBUILD') == '1':
        return all_contexts, shared_build_off('FLOOR_MUTATION_REBUILD is set to 1')
    clean, clean_error = source_tree_unmutated()
    if not clean:
        return all_contexts, shared_build_off(clean_error)
    started = time.monotonic()
    progress('shared-build', 'start', entries=len(chosen))
    build = shared_build.SharedBuild(SharedBuildSupport(), os.path.dirname(os.path.dirname(script_dir)))
    killed, returned = {}, {}
    meanwhile([c for c in all_contexts if not shared_build.eligible(c)])
    try:
        with slots.turn((slots.count() or 0) // 2, spare=True):
            runnable, returned = build.prepare(chosen)
        progress('shared-build', 'compiled', entries=len(runnable), rebuild=len(returned),
                 elapsed_ms=int((time.monotonic() - started) * 1000))
        if runnable:
            killed, unsettled = build.prove(runnable, workers, turns)
            returned.update(unsettled)
    except (OSError, RuntimeError, ValueError, subprocess.SubprocessError) as exc:
        build.notes.append(f'shared build stopped: {exc}')
        killed = {}
    finally:
        build.close()
    for context in chosen:
        settled = killed.get(context['idx'])
        if settled is None:
            context['result']['rebuilt_because'] = returned.get(context['idx'], 'the shared build stopped')
            continue
        refused = settled.pop('refused')
        context['result'].update(settled, ok=True, killed=True, baseline_green=True, proof='shared-build')
        if refused:
            context['result']['baseline_refused_skips'] = refused
    summary = {
        'entries': len(chosen), 'killed': len(killed), 'rebuilt': len(chosen) - len(killed),
        'selections': getattr(build, 'selections', 0), 'timings': build.timings, 'notes': build.notes,
        'elapsed_ms': int((time.monotonic() - started) * 1000),
    }
    for note in build.notes:
        print(f'floor: mutation shared-build note: {note}', file=sys.stderr, flush=True)
    if not killed:
        summary.update(shared_build_off((build.notes or ['it caught no break'])[-1]))
    progress('shared-build', 'finish', killed=summary['killed'], rebuild=summary['rebuilt'],
             elapsed_ms=summary['elapsed_ms'])
    return [c for c in chosen if c['idx'] not in killed], summary


mutation_results = [None] * len(needed_entries)
contexts = []
overall_ok = True
for idx, entry in enumerate(needed_entries):
    context, entry_result = static_entry(idx, entry)
    mutation_results[idx] = entry_result
    if context is None:
        if not entry_result.get('ok'):
            overall_ok = False
        continue
    contexts.append(context)

requested_workers, workers_error = worker_count()
baseline_records = []
critical_errors = []


def prove_alone(contexts, turns):
    """Baselines, then every mutant by its own rebuild. Returns the baseline records.

    Two of these may run at once, so the caller numbers the groups.
    """
    groups = {}
    for context in contexts:
        groups.setdefault(context['baseline_key'], {'key': context['baseline_key'], 'contexts': []})['contexts'].append(context)
    numbered = list(enumerate(groups.values()))
    futures = []

    def take(context):
        turn = turns.acquire()
        try:
            return run_mutant(context)
        finally:
            turns.release(turn)

    def settled(index, outcome):
        _, rc, failing, refused = outcome
        group = groups_by_index[index]
        for context in group['contexts']:
            entry_result = context['result']
            entry_result['baseline_group'] = index
            if rc != 0:
                entry_result.update({
                    'ok': False,
                    'error': 'baseline (unmutated) is not green — proves nothing',
                    'baseline_failing': failing,
                })
                entry_result['failed_first'] = failing or list(group['key'][3] or group['key'][1])
                continue
            entry_result['baseline_green'] = True
            if context['runner'] == 'go' and refused:
                entry_result['baseline_refused_skips'] = refused
            if workers_error:
                entry_result.update({'ok': False, 'error': workers_error})
                continue
            futures.append(executor.submit(take, context))

    groups_by_index = dict(numbered)
    with concurrent.futures.ThreadPoolExecutor(max_workers=requested_workers or 1) as executor:
        try:
            results = run_baselines(numbered, go_union_baseline(numbered), requested_workers or 1, turns, settled)
            for future in concurrent.futures.as_completed(futures):
                idx, entry_result, critical = future.result()
                mutation_results[idx] = entry_result
                if critical:
                    critical_errors.append(critical)
        finally:
            for future in futures:
                future.cancel()
    return [results[index][0] for index, _ in numbered]


proof_turns = Turns(requested_workers or 1)
with concurrent.futures.ThreadPoolExecutor(max_workers=1) as aside:
    try:
        beside = []
        left = contexts
        if not workers_error:
            left, shared_summary = prove_from_shared_build(
                contexts, requested_workers, proof_turns,
                lambda others: beside.append((others, aside.submit(prove_alone, others, proof_turns))))
            if shared_summary:
                result['shared_build'] = shared_summary
        passes = [(left, prove_alone(left, proof_turns))]
        passes = [(others, future.result()) for others, future in beside] + passes
    finally:
        aside.shutdown(wait=True, cancel_futures=True)
        release_all_slots()


def number_baselines(group_contexts, records):
    for context in group_contexts:
        context['result']['baseline_group'] += len(baseline_records)
    baseline_records.extend(records)


for group_contexts, records in passes:
    number_baselines(group_contexts, records)

again = []
if slots.in_a_round() and not critical_errors:
    again = [context for context in contexts if 'baseline_failing' in context['result']
             and baseline_records[context['result']['baseline_group']]['tree_unmutated']]
if again:
    progress('baseline', 'waiting', reason='tests', entries=len(again))
    slots.wait_for_tests()
    for context in again:
        for stale in ('ok', 'error', 'baseline_failing'):
            del context['result'][stale]
    try:
        number_baselines(again, prove_alone(again, proof_turns))
    finally:
        release_all_slots()
result['passed_second_try'] = sorted({
    test for context in contexts if context['result'].get('baseline_green')
    for test in context['result'].get('failed_first', [])})
overall_ok = overall_ok and all(context['result'].get('ok') for context in contexts)
if critical_errors:
    result.update({
        'ok': False,
        'critical': True,
        'error': critical_errors[0],
        'baselines': baseline_records,
        'mutations': mutation_results,
    })
    print(json.dumps(result, indent=2, sort_keys=True))
    sys.exit(3)

result.update({
    'ok': overall_ok,
    'baselines': baseline_records,
    'mutations': mutation_results,
    'cache_hits': sum(1 for mutation in mutation_results if mutation and mutation.get('cache_hit') is True),
})
print(json.dumps(result, indent=2, sort_keys=True))
sys.exit(0 if overall_ok else 1)

"""Prove many Go mutants from one build, for mutate_engine.py.

Rebuilding and relinking a test binary for every mutant is nearly all of the
mutation proof's cost; the tests themselves take milliseconds. Here every
mutant that tools/floor/schemata can express is compiled into one set of test
binaries, and a mutant is chosen by the directory its binary is started from.

THE RULE THAT KEEPS THIS HONEST: only a clean kill is credited. A mutant that
survives, times out, fails some other test, trips vet, or cannot be expressed
is handed back, and the engine proves it with a rebuild in its own checkout,
exactly as without this module. So a mistake here can cost time or be caught by
the rebuild; it cannot report a survivor as killed unless the pre-registered
test really failed in a process running that mutant's code, after the same test
passed in the same binary with no mutant chosen.

MIN_ENTRIES is where a shared build starts to pay. A run past PATIENCE seconds
lets another start beside it. BASELINE_BATCH and MUTANT_BATCH runs share one look
over their checkout, mutants only when their baseline took under SHORT_MS.
FIXTURE is the fake command line many suites install (internal/testutil/fakecli).
VET_CHECKS are the analyzers `go test` runs by itself and `go test -c` skips.
"""
import collections
import concurrent.futures
import json
import os
import re
import shutil
import subprocess
import threading
import time

import slots

MIN_ENTRIES = 8
RUN_TIMEOUT = 600
PATIENCE = 2
BASELINE_BATCH = 4
MUTANT_BATCH = 8
SHORT_MS = 1000
PROGRESS_EVERY = 100
BUILD_TIMEOUT = 1800
SELECTOR_DIR = 'internal/zzfloormut'
GIT_CLOCK = 1.1
FIXTURE = './internal/testutil/fakecli/cmd'
FIXTURE_SOURCE = 'internal/testutil/fakecli/fakecli.go'
FIXTURE_BUILDER = 'func buildFixture() ([]byte, error) {'
VET_CHECKS = ('atomic', 'bool', 'buildtags', 'directive', 'errorsas', 'ifaceassert',
              'nilfunc', 'printf', 'stringintconv', 'tests')


Job = collections.namedtuple('Job', 'key context')


def eligible(context):
    entry = context['entry']
    return (context['runner'] == 'go' and context['cwd_rel'] == '.' and not entry.get('tags')
            and bool(entry.get('expect_fail')) and context['baseline_key'][3] is not None)


class SharedBuild:
    """One shared build and the checkouts its test processes stand in.

    `engine` supplies the engine's own helpers, so selection, process control,
    environment and event classification stay identical on both paths.
    """

    def __init__(self, engine, tool_root):
        self.e = engine
        self.tool_root = tool_root
        self.dir = os.path.join(engine.workdir, 'shared-build')
        self.env = engine.go_test_env()
        self.lock = threading.Lock()
        self.idle = []
        self.notes = []
        self.timings = {}
        self.runs = []
        self.listings = {}
        self.sequence = 0
        self.untidy = set()
        self.retried = set()
        self.solo = set()
        self.restored = {}
        self.reported = 0

    def _go(self, args, cwd, timeout=BUILD_TIMEOUT, **kw):
        return subprocess.run([self.e.go, *args], cwd=cwd, capture_output=True, text=True,
                              timeout=timeout, env=self.env, **kw)

    def _timed(self, name, started):
        self.timings[name + '_ms'] = int((time.monotonic() - started) * 1000)

    def prepare(self, contexts):
        """Build every expressible mutant; returns (runnable contexts, reasons).

        vet changes into every package's directory, so the one that is only in
        the overlay has to exist. Like `go test`, runs get the toolchain's own
        bin directory on PATH, behind the shim for this repository's commands.
        """
        os.makedirs(self.dir)
        started = time.monotonic()
        tool = self.tool = os.path.join(self.dir, 'schemata')
        built = self._go(['build', '-o', tool, './tools/floor/schemata'], self.tool_root)
        if built.returncode != 0:
            return [], self._give_up(contexts, 'the schemata tool did not build', built.stderr)
        self.tree_holder, self.tree = self.e.acquire_slot()
        os.makedirs(os.path.join(self.tree, SELECTOR_DIR))
        self.embedded = self._embedded()
        if self.embedded is None:
            return [], self._give_up(contexts, 'the embedded files could not be listed')
        source = [c for c in contexts if c['entry']['file'].endswith('.go')]
        for bodies_only in (False, True):
            plan = self._rewrite(tool, source, bodies_only)
            if plan is None:
                return [], self._give_up(contexts, 'the source rewrite failed')
            self._timed('rewrite', started)
            reasons = {v['id']: v['reason'] for v in plan['entries'] if v.get('compile_error')}
            self.solo = {v['id'] for v in plan['entries'] if v.get('reason')}
            self.solo.update(c['idx'] for c in contexts if self._path(c) in self.embedded)
            runnable = [c for c in contexts if c['idx'] not in reasons]
            if not runnable:
                return [], reasons
            started = time.monotonic()
            self._add_fixture(plan['overlay'])
            packages = {p for c in runnable for p in c['baseline_key'][1]}
            self.binaries, failure = self._compile(plan['overlay'], packages, self.dir)
            if failure is None:
                break
            self.notes.append('build failed: ' + failure[:600])
        else:
            return [], self._give_up(contexts, 'the shared build did not compile')
        self._timed('compile', started)
        started = time.monotonic()
        suspect = self._vet(plan['overlay'], packages | {
            os.path.dirname(c['entry']['file']) for c in source if c['idx'] not in self.solo})
        self._timed('vet', started)
        if suspect is None:
            return [], self._give_up(contexts, 'go vet failed without naming a file')
        for c in runnable:
            if c['entry']['file'] in suspect and c['idx'] not in self.solo:
                reasons[c['idx']] = 'go vet objects to this file in the shared build'
        fixture = os.path.join(self.dir, 'fakecli')
        self._go(['build', '-o', fixture, FIXTURE], self.tree)
        time.sleep(max(0, min(GIT_CLOCK, os.path.getmtime(self.tree) + GIT_CLOCK - time.time())))
        subprocess.run(['git', '-C', self.tree, 'status'], env=self.env, capture_output=True)
        self._mark(self.tree_holder)
        self.tree_listing = self._listing(self.tree)
        goroot = self._go(['env', 'GOROOT'], self.tree).stdout.strip()
        self.test2json = self._go(['tool', '-n', 'test2json'], self.tree).stdout.strip()
        self.run_env = dict(self.env, GIT_OPTIONAL_LOCKS='0')
        self.path_tail = os.path.join(goroot, 'bin') + os.pathsep + self.env.get('PATH', '')
        with open(os.path.join(self.dir, 'shim.json'), 'w') as f:
            json.dump({'go': os.path.join(goroot, 'bin', 'go'), 'tree': os.path.realpath(self.tree),
                       'overlay': plan['overlay'],
                       'checkouts': os.path.realpath(os.path.dirname(self.tree_holder))}, f)
        return [c for c in runnable if c['idx'] not in reasons], reasons

    def _give_up(self, contexts, why, detail=''):
        self.notes.append(f'{why}: {detail[:600]}' if detail else why)
        return {c['idx']: why for c in contexts}

    def _rewrite(self, tool, contexts, bodies_only):
        out = os.path.join(self.dir, 'bodies' if bodies_only else 'all')
        os.makedirs(out)
        request = {
            'root': os.path.realpath(self.e.repo_root), 'build_root': os.path.realpath(self.tree),
            'out': out, 'go': self.e.go, 'bodies_only': bodies_only,
            'entries': [{'id': c['idx'], 'file': c['entry']['file'], 'find': c['entry']['find'],
                         'replace': c['entry']['replace']} for c in contexts],
        }
        r = subprocess.run([tool], input=json.dumps(request), capture_output=True, text=True,
                           timeout=BUILD_TIMEOUT, env=self.env, cwd=self.e.repo_root)
        if r.returncode != 0:
            self.notes.append('schemata: ' + r.stderr[:600])
            return None
        return json.loads(r.stdout)

    def _add_fixture(self, overlay):
        """Let test processes copy one built fixture instead of each linking it.

        Only the helper that builds the fake command line changes, on the line
        it starts on. A mutant inside that helper then survives here, and the
        rebuild judges it.
        """
        source = os.path.join(os.path.realpath(self.tree), FIXTURE_SOURCE)
        with open(overlay) as f:
            plan = json.load(f)
        if not os.path.isfile(source):
            return
        with open(plan['Replace'].get(source) or source) as f:
            text = f.read()
        if text.count(FIXTURE_BUILDER) != 1:
            return
        patched = overlay + '.fakecli.go'
        ready = json.dumps(os.path.join(self.dir, 'fakecli'))
        with open(patched, 'w') as f:
            f.write(text.replace(FIXTURE_BUILDER, f'{FIXTURE_BUILDER} if true {{ return os.ReadFile({ready}) }};'))
        plan['Replace'][source] = patched
        with open(overlay, 'w') as f:
            json.dump(plan, f)

    def _path(self, context):
        return os.path.join(os.path.realpath(self.tree), context['entry']['file'])

    def _embedded(self):
        """Every file that go:embed copies into a binary, or None if unknown."""
        fields = ('EmbedFiles', 'TestEmbedFiles', 'XTestEmbedFiles')
        r = self._go(['list', '-json=Dir,' + ','.join(fields), './...'], self.tree)
        if r.returncode != 0:
            return None
        found, decoder, text = set(), json.JSONDecoder(), r.stdout.strip()
        while text:
            package, end = decoder.raw_decode(text)
            text = text[end:].lstrip()
            for field in fields:
                found.update(os.path.join(os.path.realpath(package['Dir']), f) for f in package.get(field) or ())
        return found

    def _compile(self, overlay, packages, out_dir):
        """Build a test binary per package; returns ({package: binary}, error).

        `go test -c` names a binary after its directory's last element, so
        packages that share one go to separate output directories.
        """
        batches = []
        for p in sorted(packages):
            for batch in batches:
                if os.path.basename(p) not in batch:
                    batch[os.path.basename(p)] = p
                    break
            else:
                batches.append({os.path.basename(p): p})
        binaries = {}
        for i, batch in enumerate(batches):
            out = os.path.join(out_dir, f'bin{i}')
            os.makedirs(out, exist_ok=True)
            r = self._go(['test', '-c', '-vet=off', '-ldflags=-w', '-overlay', overlay, '-o', out + os.sep]
                         + ['./' + p for p in batch.values()], self.tree)
            if r.returncode != 0:
                return {}, r.stderr or 'go test -c failed'
            for name, p in batch.items():
                binaries[p] = os.path.join(out, name + '.test')
        return binaries, None

    def _build_alone(self, context, home):
        """Test binaries holding only this mutant, or None when a rebuild must judge it.

        For what a switch inside a function cannot express: a constant, a type,
        an embedded file. The build cache already holds every other package.
        """
        os.makedirs(home)
        mutated, overlay = os.path.join(home, 'mutated'), os.path.join(home, 'overlay.json')
        with open(mutated, 'w') as f:
            f.write(self._mutated(context))
        with open(overlay, 'w') as f:
            json.dump({'Replace': {self._path(context): mutated}}, f)
        self._add_fixture(overlay)
        packages = set(context['baseline_key'][1])
        binaries, failure = self._compile(overlay, packages, home)
        if failure is not None:
            return None
        if context['entry']['file'].endswith('.go'):
            packages.add(os.path.dirname(context['entry']['file']))
        return binaries if self._vet(overlay, packages, quiet=True) == set() else None

    @staticmethod
    def _mutated(context):
        return context['original'].replace(context['entry']['find'], context['entry']['replace'])

    def _vet(self, overlay, packages, quiet=False):
        """Files that fail the vet checks `go test` would apply to a mutant."""
        r = self._go(['vet', '-overlay', overlay, *('-' + v for v in VET_CHECKS)]
                     + ['./' + p for p in sorted(packages)], self.tree)
        if r.returncode == 0:
            return set()
        files = {os.path.normpath(m) for m in re.findall(r'^(?:vet: )?(\S+\.go):\d+', r.stderr, re.M)}
        if not quiet:
            self.notes.append('go vet: ' + r.stderr[:600])
        root = os.path.realpath(self.tree) + os.sep
        return {f[len(root):] if f.startswith(root) else f for f in files} or None

    @staticmethod
    def _mark(holder):
        with open(os.path.join(holder, 'clean-since'), 'w'):
            pass

    @staticmethod
    def _changes(holder, checkout):
        """Paths under checkout whose inode changed since _mark, or None if unknown.

        ctime moves on every write, chmod, link, rename and, through the parent
        directory, on every create and delete, and a test cannot set it back.
        `.git` is included: a poisoned hook or ref is a change like any other.
        """
        r = subprocess.run(['find', checkout, '-cnewer', os.path.join(holder, 'clean-since')],
                           capture_output=True, text=True, timeout=120)
        return r.stdout.splitlines() if r.returncode == 0 else None

    def _borrow(self):
        with self.lock:
            if self.idle:
                return self.idle.pop()
        started = time.monotonic()
        holder, checkout = self.e.acquire_slot()
        self._mark(holder)
        with self.lock:
            self.listings[holder] = self._listing(checkout)
            self.timings['checkouts'] = self.timings.get('checkouts', 0) + 1
            self.timings['checkouts_ms'] = self.timings.get('checkouts_ms', 0) + int((time.monotonic() - started) * 1000)
        return holder, checkout

    @staticmethod
    def _listing(checkout):
        """Every path in a clean checkout, with the mode of each directory."""
        paths = {checkout: os.lstat(checkout).st_mode}
        for top, dirs, files in os.walk(checkout):
            for name in files:
                paths[os.path.join(top, name)] = None
            for name in dirs:
                paths[os.path.join(top, name)] = os.lstat(os.path.join(top, name)).st_mode
        return paths

    def _only_locked(self, changed):
        """Whether git did no more in the build tree than take and drop a lock.

        `git status`, which `go build` runs, creates and deletes .git/index.lock.
        That moves the folder's ctime and nothing else, because we ran it once
        before the tests, so the index already holds what it would refresh. Git
        rechecks a file as young as the index, and it compares whole seconds.
        """
        git_dir = os.path.join(self.tree, '.git')
        return changed == [git_dir] and self._listing(self.tree) == self.tree_listing

    def _repair(self, holder, checkout, changed):
        """Remove what a test added; False when it did anything more than add.

        Most tests that touch their checkout only leave a new folder behind, and
        deleting that is far cheaper than cloning again. Any change to a file
        that was there, to a directory's mode, or a missing path is not
        repairable here, and neither is anything under .git.
        """
        clean = self.listings.get(holder)
        if clean is None or not changed:
            return False
        git_dir = os.path.join(checkout, '.git')
        added = []
        for path in changed:
            if path == git_dir or path.startswith(git_dir + os.sep):
                return False
            if path not in clean:
                added.append(path)
            elif clean[path] is None or os.lstat(path).st_mode != clean[path]:
                return False
        for path in added:
            if os.path.dirname(path) not in clean:
                continue  # goes with the folder that holds it
            if os.path.isdir(path) and not os.path.islink(path):
                shutil.rmtree(path, ignore_errors=True)
            elif os.path.lexists(path):
                os.unlink(path)
        self._mark(holder)
        return self._listing(checkout) == clean

    def _give_back(self, holder, checkout, edited):
        """Return a checkout for reuse; False when a test changed it.

        `edited` holds the files this module mutated and has already put back.
        """
        changed = self._changes(holder, checkout)
        if changed is not None and edited:
            changed = [path for path in changed if path not in edited]
            if not changed:
                self._mark(holder)
        if changed == [] or self._repair(holder, checkout, changed):
            with self.lock:
                self.idle.append((holder, checkout))
        else:
            self.e.release_slot(holder, checkout, True)
        return changed == []

    def _run(self, checkout, job):
        """Take a turn, then run one selection.

        A run that is still going after PATIENCE seconds is nearly always a test
        waiting on a timer or a child process, so its turn passes to the next
        run while it finishes. The pool has twice as many threads as turns,
        which bounds how many such runs can overlap. A run may use a spare turn,
        because one that is too slow there is judged again. A test that already failed
        without its break gets an ordinary turn: if it is too slow, it looks like a catch.
        """
        with self.lock:
            self.sequence += 1
            name = f'r{self.sequence}'
        if job.context is not None:
            name = f'm{job.context["idx"]}-{name}'
        turn = self.turns.acquire(spare=job.key not in self.retried)
        passed = threading.Lock()

        def pass_on():
            if passed.acquire(blocking=False):
                self.turns.release(turn)

        timer = threading.Timer(PATIENCE, pass_on)
        timer.daemon = True
        timer.start()
        try:
            return self._run_now(checkout, name, job)
        finally:
            timer.cancel()
            pass_on()

    def _run_now(self, checkout, name, job):
        packages, selection = job.key
        binaries, mutant = self.binaries, None
        if job.context is not None:
            mutant = job.context['idx']
            if mutant in self.solo:
                binaries = self._build_alone(job.context, os.path.join(self.dir, 'alone', name))
                if binaries is None:
                    return None
        pattern = self.e.go_run_pattern(list(selection), self.imports)
        if not pattern:
            return None
        home = os.path.join(self.dir, 'run', name)
        shim = os.path.join(home, 'bin')
        out, rc = [], 0
        started = time.monotonic()
        try:
            os.makedirs(shim)
            os.link(self.tool, os.path.join(shim, 'go'))
            for i, package in enumerate(packages):
                d = os.path.join(home, str(i), f'zzmutant-{mutant}' if mutant is not None else 'original')
                os.makedirs(d)
                binary = os.path.join(d, os.path.basename(binaries[package]))
                os.link(binaries[package], binary)
                cwd = os.path.join(checkout, package)
                with slots.alone(pattern):
                    r = self.e.run_runner(
                        [self.test2json, '-p', self.import_path[package], binary, '-test.paniconexit0',
                         f'-test.timeout={RUN_TIMEOUT - 10}s', '-test.v=test2json', '-test.run', pattern],
                        cwd=cwd, timeout=RUN_TIMEOUT,
                        env=dict(self.run_env, PWD=cwd, PATH=shim + os.pathsep + self.path_tail))
                out.append(r.stdout)
                rc = rc or r.returncode
        except (OSError, subprocess.SubprocessError):
            return None
        finally:
            shutil.rmtree(home, ignore_errors=True)
            shutil.rmtree(os.path.join(self.dir, 'alone', name), ignore_errors=True)
        stdout = '\n'.join(out)
        if 'panic: test timed out after' in stdout:
            return None
        failing, refused, build_failed, package_failed = self.e.classify_go_events(stdout)
        if rc != 0 and not failing and refused and not package_failed:
            rc = 0
        self.runs.append((int((time.monotonic() - started) * 1000), name, pattern))
        return {'rc': rc, 'failing': failing, 'ran': self.e.go_tests_that_ran(stdout), 'refused': len(refused),
                'build_failed': build_failed, 'ms': int((time.monotonic() - started) * 1000)}

    def _run_mutated(self, checkout, job):
        """Run one job with the mutant's file in the checkout too.

        Tests read their own source, its documents and its scripts, so the tree
        a mutant is judged in has to agree with the code that runs.
        """
        if job.context is None:
            return self._run(checkout, job)
        path = os.path.join(checkout, job.context['entry']['file'])
        with open(path, 'rb') as f:
            clean = f.read()
        before = os.lstat(path)
        with open(path, 'w') as f:
            f.write(self._mutated(job.context))
        try:
            return self._run(checkout, job)
        finally:
            after = os.lstat(path) if os.path.lexists(path) else None
            if after and (after.st_ino, after.st_mode) == (before.st_ino, before.st_mode):
                with open(path, 'wb') as f:
                    f.write(clean)
                self.restored.setdefault(checkout, set()).add(path)

    def _run_batch(self, jobs):
        """Run jobs one after another in one checkout.

        Looking over a checkout costs more than most tests do, so a batch is
        looked over once, at its end. When something changed, any later run may
        have seen it: every result is thrown away and each job runs again alone,
        in a checkout known to be clean, with its own look afterwards.
        """
        holder, checkout = self._borrow()
        try:
            results = [self._run_mutated(checkout, job) for job in jobs]
        finally:
            clean = self._give_back(holder, checkout, self.restored.pop(checkout, set()))
        if not clean:
            if len(jobs) > 1:
                return [self._run_batch([job])[0] for job in jobs]
            self.untidy.add(jobs[0].key)
        return results

    def _report(self, settled, total):
        if settled // PROGRESS_EVERY > self.reported:
            self.reported = settled // PROGRESS_EVERY
            self.e.progress('shared-build', 'running', settled=settled, of=total)

    @staticmethod
    def _unproven(r, key):
        """Why a mutant's run is not a clean kill, or None when it is one."""
        if r is None:
            return 'timed out, or did not build alone'
        if r['rc'] == 0:
            return 'survived in the shared build'
        if r['build_failed'] or not set(key[1]) <= set(r['failing']):
            return 'other tests failed in the shared build'
        return None

    def prove(self, contexts, workers, turns):
        """Return {idx: result fields} for clean kills and {idx: reason} for the rest."""
        killed, returned = {}, {}
        packages = sorted(self.binaries)
        paths = self.e.go_import_paths([os.path.join(self.tree, p) for p in packages])
        if not paths:
            return killed, {c['idx']: 'no import path for a spec package' for c in contexts}
        self.import_path = dict(zip(packages, paths))
        self.imports = paths
        self.turns = turns
        groups = {}
        for c in contexts:
            groups.setdefault((c['baseline_key'][1], c['baseline_key'][3]), []).append(c)
        baselines, late = {}, []
        started = time.monotonic()
        with concurrent.futures.ThreadPoolExecutor(max_workers=2 * workers) as pool:
            pending, short = {}, []

            def submit(jobs):
                if jobs:
                    pending[pool.submit(self._run_batch, jobs)] = jobs

            unproved = [Job(key, None) for key in groups]
            for i in range(0, len(unproved), BASELINE_BATCH):
                submit(unproved[i:i + BASELINE_BATCH])
            while pending or late:
                if late and (not pending or slots.tests_ended()):
                    slots.wait_for_tests()
                    for job in late:
                        submit([job])
                    late = []
                done, _ = concurrent.futures.wait(pending, timeout=5 if late else None,
                                                  return_when=concurrent.futures.FIRST_COMPLETED)
                for future in done:
                    for (key, context), r in zip(pending.pop(future), future.result()):
                        self._report(len(killed) + len(returned), len(contexts))
                        if context is not None:
                            mutant = context['idx']
                            why = self._unproven(r, key)
                            if why:
                                returned[mutant] = why
                            else:
                                killed[mutant] = {'observed_failing': r['failing'], 'elapsed_ms': r['ms'],
                                                  'refused': baselines[key]['refused']}
                        elif r is None or r['rc'] != 0 or not set(key[1]) <= r['ran']:
                            failing = (r and r['failing']) or list(key[1])
                            for c in groups[key]:
                                returned[c['idx']] = 'its baseline is not green in the shared build'
                                c['result']['failed_first'] = [f'{test} (in the shared build)' for test in failing]
                            if slots.in_a_round() and key not in self.retried:
                                self.retried.add(key)
                                late.append(Job(key, None))
                                self.e.progress('shared-build', 'waiting', reason='tests', baselines=len(late))
                        else:
                            baselines[key] = r
                            for c in groups[key]:
                                returned.pop(c['idx'], None)
                            for job in (Job(key, c) for c in groups[key]):
                                if r['ms'] < SHORT_MS and key not in self.untidy and job.context['idx'] not in self.solo:
                                    short.append(job)
                                else:
                                    submit([job])
                while len(short) >= MUTANT_BATCH or (short and not pending):
                    submit(short[:MUTANT_BATCH])
                    del short[:MUTANT_BATCH]
        self._timed('runs', started)
        self.selections = len(groups)
        self.timings['run_sum_ms'] = sum(ms for ms, _, _ in self.runs)
        self.timings['second_tries'] = len(self.retried)
        self.timings['untidy'] = len(self.untidy)
        changed = self._changes(self.tree_holder, self.tree)
        if changed != [] and not self._only_locked(changed):
            self.notes.append(f'a test wrote to the checkout the shared build was compiled from: {(changed or [])[:8]}')
            returned.update({idx: 'the shared build tree changed during the run' for idx in killed})
            killed = {}
        return killed, returned

    def close(self):
        """Hand back every checkout, and stop what tests left running.

        Tests leave detached workers behind; each still runs from our directory.
        """
        with self.lock:
            idle, self.idle = self.idle, []
        for holder, checkout in idle:
            self.e.release_slot(holder, checkout, True)
        if getattr(self, 'tree_holder', None):
            self.e.release_slot(self.tree_holder, self.tree, True)
        if os.name == 'posix':
            subprocess.run(['pkill', '-KILL', '-f', re.escape(os.path.join(self.dir, 'run') + os.sep)],
                           capture_output=True)
        shutil.rmtree(self.dir, ignore_errors=True)

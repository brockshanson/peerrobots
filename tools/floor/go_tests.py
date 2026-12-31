#!/usr/bin/env python3
"""Run Go tests like `go test -count=1`, with the longest packages in parts.

    go_tests.py [-json|-v] [-tags T] [-timeout D] [-jobs N] <package...>

A package runs its tests one after another, so the longest one sets the time of
the whole run while most cores wait. Each package in PARTS that has more than one
test file is built once and started several times side by side, each time with
other tests. The rest go to one ordinary `go test`.

NOTHING MAY GET LOST ON THE WAY. The test binary itself lists its tests, and the
package fails unless each of them ran exactly once. The parts run as `go test`
runs a binary: in the package's folder, with Go's own bin folder on PATH, the
same limits, and a failure when a child keeps the output open. `go vet` checks
what `go test` would.

Every Nth test goes to the same part, because slow tests tend to be neighbours.
The output is that of `go test`, with the parts of a package joined.
"""
import argparse
import concurrent.futures
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import slots

PARTS = {
    'cmd/peer': 10,
    'internal/peer/engage': 8,
    'internal/peer/driver/codex': 5,
    'internal/peer/driver/claude': 5,
    'internal/peer/driver/copilot': 4,
    'internal/peer/driver/gemini': 4,
    'internal/peer/worktree': 3,
    'internal/peer/reaper': 3,
}
VET = ('atomic', 'bool', 'buildtags', 'directive', 'errorsas', 'ifaceassert',
       'nilfunc', 'printf', 'stringintconv', 'tests')
END = ('pass', 'fail', 'skip')


def seconds(text):
    parts = re.fullmatch(r'(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?', text)
    if not text or not parts:
        raise argparse.ArgumentTypeError(f'{text}: want a time like 40m')
    hours, minutes, rest = (int(part or 0) for part in parts.groups())
    return hours * 3600 + minutes * 60 + rest


class Run:
    def __init__(self, options, go):
        self.o, self.go = options, go
        self.tags = ['-tags', options.tags] if options.tags else []
        self.lock = threading.Lock()
        self.ok = True
        self.few = min(options.jobs, max(2, options.jobs // 6))
        self.running = set()
        self.out = tempfile.mkdtemp(prefix='go-tests-', dir=os.environ.get('GOTMPDIR') or None)

    def tool(self, *args):
        child = subprocess.Popen([self.go, *args], stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                 encoding='utf-8', errors='replace')
        self.running.add(child)
        out, err = child.communicate()
        return subprocess.CompletedProcess(args, child.returncode, out, err)

    def stop(self, *_):
        for child in list(self.running):
            if child.returncode is None:
                child.terminate()
        shutil.rmtree(self.out, ignore_errors=True)
        os._exit(143)

    def show(self, events):
        with self.lock:
            for event in events:
                if self.o.json:
                    print(json.dumps(event))
                elif event['Action'] == 'output':
                    sys.stdout.write(event['Output'])
            sys.stdout.flush()

    def ordinary(self, packages, turns):
        """`go test` as it is, for packages that need no parts."""
        mode = ['-json'] if self.o.json else ['-v'] if self.o.v else []
        with slots.turn(turns):
            child = subprocess.Popen(
                [self.go, 'test', '-count=1', f'-p={turns}', f'-timeout={self.o.timeout}s', *mode, *self.tags, *packages],
                stdout=subprocess.PIPE, encoding='utf-8', errors='replace', env=slots.without())
            self.running.add(child)
            for line in child.stdout:
                with self.lock:
                    sys.stdout.write(line)
                    sys.stdout.flush()
            if child.wait() != 0:
                self.ok = False

    def build(self, packages, out):
        """{import path: test binary} and the packages that `go test` has to judge."""
        with slots.turn(self.few):
            vet = self.tool('vet', f'-p={self.few}', *self.tags, *('-' + check for check in VET), *packages)
            if vet.returncode != 0:
                return {}
            binaries = {}
            for package in packages:
                binary = os.path.join(out, package.replace('/', '_') + '.test' + ('.exe' if os.name == 'nt' else ''))
                built = self.tool('test', '-c', '-vet=off', f'-p={self.few}', '-ldflags=-s -w', *self.tags, '-o', binary, package)
                if built.returncode != 0:
                    return {}
                if os.path.exists(binary):
                    binaries[package] = binary
        return binaries

    def start(self, binary, folder, args):
        env = dict(self.env, PWD=folder)
        child = subprocess.Popen([binary, *args], cwd=folder, env=env, stdin=subprocess.DEVNULL,
                                 stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.running.add(child)
        return child

    def tests(self, binary, folder):
        child = self.start(binary, folder, ['-test.paniconexit0', '-test.list=.'])
        out = child.communicate(timeout=300)[0].decode(errors='replace')
        if child.returncode != 0:
            return None
        return [name for name in out.split() if re.match(r'(Test|Example|Fuzz)', name)]

    def part(self, package, binary, folder, names):
        """Run these tests; returns (events, seconds, whether the process passed)."""
        with slots.turn(), slots.alone(' '.join(names)):
            started = time.monotonic()
            reader = subprocess.Popen([*self.test2json, '-t', '-p', package], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
            child = self.start(binary, folder, [
                '-test.paniconexit0', f'-test.timeout={self.o.timeout}s', '-test.v=test2json',
                '-test.run=^(' + '|'.join(map(re.escape, names)) + ')$'])
            tail = bytearray()

            def copy():
                while block := child.stdout.read1(65536):
                    tail[:] = (tail + block)[-1:]
                    reader.stdin.write(block)
                    reader.stdin.flush()

            events = []
            reading = threading.Thread(target=lambda: events.extend(json.loads(line) for line in reader.stdout))
            copying = threading.Thread(target=copy, daemon=True)
            reading.start()
            copying.start()
            wait = max(5, self.o.timeout / 10)
            trouble = ''
            try:
                code = child.wait(self.o.timeout + max(60, wait))
            except subprocess.TimeoutExpired:
                trouble = f'*** Test killed: ran too long ({self.o.timeout}s).\n'
                child.kill()
                code = child.wait()
            copying.join(wait)
            if copying.is_alive():
                trouble += f'*** Test I/O incomplete {wait:.0f}s after exiting.\n'
            elif code != 0 and not tail:
                trouble += f'exit status {code}\n'
            if not copying.is_alive():
                reader.stdin.close()
            else:
                reader.terminate()
            reading.join()
            reader.wait()
        if trouble:
            events.append({'Action': 'output', 'Package': package, 'Output': trouble})
        return events, time.monotonic() - started, code == 0 and not trouble

    def package(self, package, folder, binary, names, pool):
        count = max(1, min(self.parts[package], len(names)))
        groups = [names[i::count] for i in range(count)]
        parts = [pool.submit(self.part, package, binary, folder, group) for group in groups]
        return lambda: self.join(package, names, [part.result() for part in parts])

    def join(self, package, names, parts):
        passed = all(ok for _, _, ok in parts)
        events, ended = [{'Action': 'start', 'Package': package}], {}
        for part, _, _ in parts:
            for event in part:
                test = event.get('Test')
                if test is None and (event['Action'] == 'start' or event['Action'] in END
                                     or event.get('Output') in ('PASS\n', 'FAIL\n')):
                    continue
                if event['Action'] in END and '/' not in test:
                    ended.setdefault(test, []).append(event['Action'])
                events.append(event)
        wrong = [name for name in names if len(ended.get(name, [])) != 1]
        if wrong and passed:
            events.append({'Action': 'output', 'Package': package,
                           'Output': f'go_tests: these tests did not run exactly once: {", ".join(wrong)}\n'})
            passed = False
        if not names:
            events.append({'Action': 'output', 'Package': package, 'Output': 'go_tests: the test binary lists no tests\n'})
            passed = False
        passed = passed and not any('fail' in result for result in ended.values())
        spent = round(sum(took for _, took, _ in parts), 3)
        word = 'ok  ' if passed else 'FAIL'
        events += [{'Action': 'output', 'Package': package, 'Output': f'{word}\t{package}\t{spent:.3f}s\n'},
                   {'Action': 'pass' if passed else 'fail', 'Package': package, 'Elapsed': spent}]
        if not passed:
            self.ok = False
        if not self.o.json and not self.o.v:
            broken = {test for test, result in ended.items() if 'fail' in result}
            events = [event for event in events if event.get('Test') is None or event['Test'].split('/')[0] in broken
                      or (not passed and event['Test'].split('/')[0] not in ended)]
        self.show(events)

    def all(self):
        listed = self.tool('list', '-f', '{{.ImportPath}}|{{.Dir}}|{{with .Module}}{{.Path}}{{end}}|{{len .TestGoFiles}}{{range .XTestGoFiles}}+{{end}}', *self.tags, *self.o.packages)
        if listed.returncode != 0:
            sys.stderr.write(listed.stderr)
            return False
        rows = [line.split('|') for line in listed.stdout.splitlines()]
        self.parts = {path: PARTS[path[len(module) + 1:]] for path, _, module, files in rows
                      if path[len(module) + 1:] in PARTS and files not in ('0', '1', '0+')}
        long, folders = sorted(self.parts, key=self.parts.get, reverse=True), {path: folder for path, folder, *_ in rows}
        rest = [path for path, *_ in rows if path not in self.parts] if rows else self.o.packages
        goroot = self.tool('env', 'GOROOT').stdout.strip()
        self.test2json = [self.go, 'tool', 'test2json']
        self.env = dict(slots.without(), PATH=os.path.join(goroot, 'bin') + os.pathsep + os.environ.get('PATH', ''))
        try:
            with concurrent.futures.ThreadPoolExecutor(max_workers=self.o.jobs) as pool, \
                    concurrent.futures.ThreadPoolExecutor(max_workers=1 + len(long)) as joining:
                waits = [joining.submit(self.ordinary, rest, self.few)] if rest else []
                binaries = self.build(long, self.out) if long else {}
                names = {path: self.tests(binary, folders[path]) for path, binary in binaries.items()}
                unbuilt = [path for path in long if names.get(path) is None]
                if unbuilt:
                    waits.append(joining.submit(self.ordinary, unbuilt, self.few))
                ready = [self.package(path, folders[path], binaries[path], names[path], pool) for path in long if path not in unbuilt]
                waits += [joining.submit(join) for join in ready]
                for wait in waits:
                    wait.result()
        finally:
            shutil.rmtree(self.out, ignore_errors=True)
        return self.ok


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter,
                                     allow_abbrev=False)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('-json', action='store_true')
    mode.add_argument('-v', action='store_true')
    parser.add_argument('-tags')
    parser.add_argument('-timeout', type=seconds, default=600)
    parser.add_argument('-jobs', type=int, default=slots.count() or os.cpu_count() or 1)
    parser.add_argument('packages', nargs='+')
    run = Run(parser.parse_args(), os.environ.get('GO_BIN') or 'go')
    signal.signal(signal.SIGTERM, run.stop)
    sys.stdout.reconfigure(encoding='utf-8')
    return 0 if run.all() else 1


if __name__ == '__main__':
    sys.exit(main())

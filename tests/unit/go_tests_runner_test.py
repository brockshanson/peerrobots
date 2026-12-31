"""Tests for tools/floor/go_tests.py and tools/floor/slots.py, on a small Go module."""
import json
import os
import subprocess
import sys
import tempfile
import textwrap
import time
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
FLOOR = ROOT / 'tools' / 'floor'
sys.path.insert(0, str(FLOOR))
import go_tests

SLOTS = [sys.executable, '-I', str(FLOOR / 'slots.py')]
PASSING = '\n'.join(f'func TestP{i}(t *testing.T) {{ os.Getwd() }}' for i in range(23))


class Runner(unittest.TestCase):
    def setUp(self):
        holder = tempfile.TemporaryDirectory()
        self.addCleanup(holder.cleanup)
        self.top = Path(holder.name).resolve()
        self.module = self.top / 'm'
        self.write('go.mod', 'module example.invalid/m\n\ngo 1.21\n')
        self.write('small/small_test.go', 'package small\n\nimport "testing"\n\nfunc TestSmall(t *testing.T) {}\n')
        self.write('none/none.go', 'package none\n')

    def write(self, name, text):
        path = self.module / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)

    def long(self, tests, imports=('os', 'testing')):
        lines = ''.join(f'\t"{name}"\n' for name in imports)
        self.write('cmd/peer/peer_test.go', f'package main\n\nimport (\n{lines})\n\n{textwrap.dedent(tests)}\n')
        self.write('cmd/peer/more_test.go', 'package main\n')

    def run_tests(self, *args, **env):
        done = subprocess.run([sys.executable, '-I', str(FLOOR / 'go_tests.py'), *args, './...'], cwd=self.module,
                              capture_output=True, text=True, env={**os.environ, 'GOFLAGS': '', 'GOWORK': 'off', **env})
        events = [json.loads(line) for line in done.stdout.splitlines()] if '-json' in args else []
        return done, events

    @staticmethod
    def ended(events, action):
        return sorted(((e['Package'].rsplit('/', 1)[-1], e.get('Test')) for e in events if e['Action'] == action), key=str)

    def test_every_test_runs_once_and_the_parts_read_as_one_package(self):
        self.long(PASSING + '''
func TestSkips(t *testing.T) { t.Skip("not here") }
func TestSub(t *testing.T) { t.Run("a b", func(t *testing.T) {}) }
''')
        done, events = self.run_tests('-json')
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        passed = self.ended(events, 'pass')
        names = [f'TestP{i}' for i in range(23)] + ['TestSub', 'TestSub/a_b']
        self.assertEqual(sorted(test for package, test in passed if package == 'peer' and test), sorted(names))
        self.assertEqual([item for item in passed if item[1] is None], [('peer', None), ('small', None)])
        self.assertIn(('peer', 'TestSkips'), self.ended(events, 'skip'))
        self.assertGreater(sum(e['Action'] == 'run' for e in events), 25)

    def test_a_failure_names_its_test_and_fails_the_run(self):
        self.long(PASSING + '\nfunc TestBad(t *testing.T) { t.Error("broken here") }\n')
        done, events = self.run_tests('-json')
        self.assertEqual(done.returncode, 1)
        self.assertIn(('peer', 'TestBad'), self.ended(events, 'fail'))
        self.assertIn(('peer', None), self.ended(events, 'fail'))
        done, _ = self.run_tests()
        self.assertEqual(done.returncode, 1)
        self.assertIn('broken here', done.stdout)
        self.assertNotIn('TestP3', done.stdout)

    def test_a_panic_fails_the_package_though_no_test_failed_by_name(self):
        listing = 'flag.Parse(); m.Run(); if flag.Lookup("test.list").Value.String() == "" { os.Exit(3) }'
        for early in ('func TestExit(t *testing.T) { flag.Parse(); os.Exit(3) }',
                      'func TestMain(m *testing.M) { flag.Parse(); m.Run(); os.Exit(3) }',
                      'func TestMain(m *testing.M) { ' + listing + ' }'):
            self.long(PASSING + '\n' + early + '\n', ('flag', 'os', 'testing'))
            done, events = self.run_tests('-json')
            self.assertEqual(done.returncode, 1, early)
            self.assertIn(('peer', None), self.ended(events, 'fail'))

    def test_a_test_that_did_not_run_fails_the_package(self):
        self.long(PASSING + '''
func TestMain(m *testing.M) {
	flag.Parse()
	if run := flag.Lookup("test.run").Value; strings.Contains(run.String(), "TestP7|") {
		run.Set(strings.Replace(run.String(), "TestP7|", "", 1))
	}
	os.Exit(m.Run())
}
''', ('flag', 'os', 'strings', 'testing'))
        done, _ = self.run_tests()
        self.assertEqual(done.returncode, 1, done.stdout)
        self.assertIn('did not run exactly once: TestP7\n', done.stdout)

    def test_a_long_package_that_lists_no_tests_fails(self):
        self.long('var _ = os.Args\nvar _ testing.TB')
        done, events = self.run_tests('-json')
        self.assertEqual(done.returncode, 1, done.stdout + done.stderr)
        self.assertIn(('peer', None), self.ended(events, 'fail'))
        self.assertIn('lists no tests', done.stdout)

    def test_a_child_that_keeps_the_output_open_fails_the_package(self):
        self.long(PASSING + '''
func TestLeaves(t *testing.T) {
	child := exec.Command("sleep", "30")
	child.Stdout = os.Stdout
	child.Start()
}
''', ('os', 'os/exec', 'testing'))
        started = time.monotonic()
        done, _ = self.run_tests('-timeout', '40s')
        self.assertEqual(done.returncode, 1, done.stdout)
        self.assertIn('Test I/O incomplete 5s after exiting', done.stdout)
        self.assertLess(time.monotonic() - started, 28)

    def test_code_that_does_not_compile_or_vet_is_reported_by_go_itself(self):
        for body in ('func TestP(t *testing.T) { undefined() }', 'func TestP(t *testing.T) { t.Logf("%d", "x") }'):
            self.long(body, ('testing',))
            done, events = self.run_tests('-json')
            self.assertEqual(done.returncode, 1, body)
            self.assertIn(('peer', None), self.ended(events, 'fail'))

    def test_tests_do_not_inherit_the_turns(self):
        slots = self.top / 'slots'
        subprocess.run([*SLOTS, 'create', str(slots), '1'], check=True)
        self.long(PASSING + '\nfunc TestEnv(t *testing.T) { if os.Getenv("PEER_SLOTS") != "" { t.Fatal("inherited") } }\n')
        done, _ = self.run_tests(PEER_SLOTS=str(slots))
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)

    def test_a_test_that_fills_the_disk_runs_once_at_a_time(self):
        slots = self.top / 'slots'
        subprocess.run([*SLOTS, 'create', str(slots), '4'], check=True)
        marks = self.top / 'marks'
        marks.mkdir()
        self.long(PASSING + f'''
const marks = {json.dumps(str(marks) + '/')}

func TestMain(m *testing.M) {{
	os.WriteFile(fmt.Sprint(marks, os.Getenv("STEP"), os.Getpid()), nil, 0o600)
	os.Exit(m.Run())
}}

func TestRealAgyPassesTheFullLinuxCheckOnce(t *testing.T) {{
	if err := os.Mkdir(marks+"busy", 0o700); err != nil {{ t.Fatal(err) }}
	defer os.Remove(marks+"busy")
	for i := 0; i < 900 && os.Getenv("STEP") == "one"; i++ {{
		if _, err := os.Stat(marks+"go"); err == nil {{ return }}
		time.Sleep(100 * time.Millisecond)
	}}
}}
''', ('fmt', 'os', 'testing', 'time'))
        env = {**os.environ, 'GOFLAGS': '', 'GOWORK': 'off', 'PEER_SLOTS': str(slots)}

        def step(name):
            run = subprocess.Popen([sys.executable, '-I', str(FLOOR / 'go_tests.py'), '-jobs', '4', './cmd/peer'],
                                   cwd=self.module, env={**env, 'STEP': name}, stdout=subprocess.PIPE, text=True)
            self.addCleanup(run.communicate)
            self.addCleanup(run.kill)
            return run

        def wait(ready):
            until = time.monotonic() + 40
            while not ready():
                self.assertLess(time.monotonic(), until, sorted(os.listdir(marks)))
                time.sleep(0.05)

        one = step('one')
        wait((marks / 'busy').exists)
        two = step('two')
        listing_and_the_other_parts = 1 + go_tests.PARTS['cmd/peer'] - 1
        wait(lambda: len(list(marks.glob('two*'))) >= listing_and_the_other_parts)
        time.sleep(2)
        (marks / 'go').touch()
        outputs = [run.communicate(timeout=60)[0] for run in (one, two)]
        self.assertEqual([one.returncode, two.returncode], [0, 0], outputs)


class Slots(unittest.TestCase):
    def setUp(self):
        holder = tempfile.TemporaryDirectory()
        self.addCleanup(holder.cleanup)
        self.top = Path(holder.name)

    def create(self, count):
        subprocess.run([*SLOTS, 'create', str(self.top / 's'), str(count)], check=True)
        return {**os.environ, 'PEER_SLOTS': str(self.top / 's')}

    def start(self, env, script, turns=1, spare=False):
        flags = ['-spare'] if spare else []
        child = subprocess.Popen([*SLOTS, 'run', *flags, '-n', str(turns), '--', 'sh', '-c', script], cwd=self.top, env=env)
        self.addCleanup(child.wait)
        self.addCleanup(child.kill)
        return child

    def test_no_more_run_at_once_than_there_are_turns(self):
        env = self.create(2)
        script = 'mkdir on.$$; ls -d on.* | wc -l >> seen; sleep 0.2; rmdir on.$$'
        for child in [self.start(env, script) for _ in range(7)]:
            self.assertEqual(child.wait(30), 0)
        seen = [int(line) for line in (self.top / 'seen').read_text().split()]
        self.assertEqual((len(seen), max(seen)), (7, 2))

    def test_callers_that_want_several_turns_do_not_block_each_other(self):
        env = self.create(4)
        first = [self.start(env, f'touch held{i}; {self.until(f"go{i}")}') for i in range(4)]
        for i in range(4):
            self.wait_for(f'held{i}')
        several = [self.start(env, 'true', turns=4) for _ in range(10)] + [self.start(env, 'true', turns=9)]
        time.sleep(1.5)
        for i in range(4):
            (self.top / f'go{i}').touch()
            time.sleep(0.3)
        for child in first + several:
            self.assertEqual(child.wait(30), 0)

    def test_a_caller_that_wants_several_turns_is_not_overtaken(self):
        env = self.create(4)
        children = [self.start(env, f'touch held{i}; {self.until(f"go{i}")}') for i in range(4)]
        for i in range(4):
            self.wait_for(f'held{i}')
        children.append(self.start(env, 'echo several >> order', turns=4))
        time.sleep(0.7)
        children += [self.start(env, 'echo one >> order; sleep 0.5') for _ in range(8)]
        time.sleep(3)
        for i in range(4):
            (self.top / f'go{i}').touch()
            time.sleep(0.5)
        for child in children:
            self.assertEqual(child.wait(30), 0)
        self.assertEqual((self.top / 'order').read_text().split(), ['several'] + ['one'] * 8)

    def test_a_killed_holder_gives_its_turn_back(self):
        env = self.create(1)
        holder = self.start(env, 'touch held; exec sleep 5')
        self.wait_for('held')
        holder.kill()
        holder.wait()
        self.assertEqual(self.start(env, 'true').wait(10), 0)

    def test_work_that_can_wait_goes_last(self):
        env = self.create(1)
        low = {**env, 'PEER_SLOTS_LOW': '1'}
        first = self.start(env, 'touch held; sleep 2')
        self.wait_for('held')
        children = [first] + [self.start(low, 'echo low >> order') for _ in range(10)]
        time.sleep(0.5)
        children += [self.start(env, 'sleep 0.2; echo test >> order') for _ in range(6)]
        for child in children:
            self.assertEqual(child.wait(60), 0)
        self.assertEqual((self.top / 'order').read_text().split(), ['test'] * 6 + ['low'] * 10)

    def test_work_that_can_wait_holds_nothing_while_it_waits(self):
        env = self.create(2)
        low = {**env, 'PEER_SLOTS_LOW': '1'}
        first = self.start(env, 'touch held; sleep 1.5')
        self.wait_for('held')
        waiting = [self.start(low, 'sleep 0.2', turns=2) for _ in range(3)]
        time.sleep(0.5)
        tests = [self.start(env, 'sleep 0.2', turns=2) for _ in range(3)]
        for child in [first, *tests, *waiting]:
            self.assertEqual(child.wait(30), 0)

    def test_spare_work_goes_on_while_others_wait(self):
        env = self.create(2)
        low = {**env, 'PEER_SLOTS_LOW': '1'}
        tests = [self.start(env, 'touch held; ' + self.until('spare'), turns=2)]
        self.wait_for('held')
        tests.append(self.start(env, 'true'))
        ordinary = self.start(low, 'test -e spare')
        time.sleep(0.5)
        spare = self.start(low, 'touch spare', spare=True)
        for child in [spare, *tests, ordinary]:
            self.assertEqual(child.wait(30), 0)

    def test_spare_work_fills_the_cores_only_while_the_tests_run(self):
        env = self.create(2)
        low = {**env, 'PEER_SLOTS_LOW': '1'}
        testing = subprocess.Popen([*SLOTS, 'testing'], env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
        self.addCleanup(testing.communicate)
        testing.stdout.readline()
        self.start(env, 'touch held; ' + self.until('ended'), turns=2)
        self.wait_for('held')

        def most_at_once(name):
            script = f'mkdir {name}.$$; ls -d {name}.* | wc -l >> {name}; sleep 0.4; rmdir {name}.$$'
            for child in [self.start(low, script, spare=True) for _ in range(6)]:
                self.assertEqual(child.wait(30), 0)
            return max(int(line) for line in (self.top / name).read_text().split())

        self.assertEqual(most_at_once('during'), 2)
        testing.communicate()
        after = most_at_once('after')
        (self.top / 'ended').touch()
        self.assertEqual(after, 1)

    def test_the_exit_code_is_the_command_s(self):
        self.assertEqual(self.start(dict(os.environ), 'exit 7').wait(10), 7)

    @staticmethod
    def until(name):
        return f'for i in $(seq 200); do [ -e {name} ] && exit 0; sleep 0.1; done; exit 1'

    def wait_for(self, name):
        for _ in range(200):
            if (self.top / name).exists():
                return
            time.sleep(0.05)
        self.fail(f'{name} never appeared')


if __name__ == '__main__':
    unittest.main()

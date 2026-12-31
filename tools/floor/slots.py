#!/usr/bin/env python3
"""Share this machine's cores between test runs that go on at the same time.

    slots.py create <new folder> [N]     N defaults to the number of cores
    slots.py part <N>                    one Nth of the turns, at least one
    slots.py hold                        wait for a turn, say so, keep it until stdin ends
    slots.py testing                     say that tests are running, until stdin ends
    slots.py run [-spare] [-n N] -- <command...>  wait for N turns, then run

PEER_SLOTS names a folder with one file per core that may be busy. A turn is a
lock on one of those files, so the system takes it back when its holder dies.
A release round points every step at one folder. Without PEER_SLOTS, and always on
Windows, nobody else is counted and a caller keeps to its own limit. Callers that
want several turns queue up, because two that each hold half would wait forever, and
they go before those that want one, which would otherwise take every turn first.

PEER_SLOTS_LOW=1 marks work that can wait. It takes a turn only while nobody else
is waiting for one. `spare` work may also use as many extra turns as there are cores,
for the moments when tests sleep and leave a core idle, and half as many once the round's
tests have ended. Run it under
nice, and only when a run that is too slow there does no harm. wait_for_tests() returns
once the round's tests have ended, or the round has died. Hold no turn while you wait.

A test in ONE_AT_A_TIME fills the temporary folder when two steps of a round run it
together: it makes copies of agy that add up to over 6 GB. Take its lock after the turn,
never before, or a holder without a turn could wait for a turn that waits for the lock.
"""
import contextlib
import os
import subprocess
import sys
import time

try:
    import fcntl
except ImportError:
    fcntl = None

FOLDER, LOW = 'PEER_SLOTS', 'PEER_SLOTS_LOW'
POLL = 0.05
ONE_AT_A_TIME = ('TestRealAgyPassesTheFullLinuxCheckOnce',)


def folder():
    return os.environ.get(FOLDER) if fcntl else None


def in_a_round():
    return bool(folder()) and os.environ.get(LOW) == '1'


def without():
    """The environment for work that has its turn, and must not wait for another."""
    return {name: value for name, value in os.environ.items() if name not in (FOLDER, LOW)}


def create(path, number):
    os.makedirs(path)
    for name in [str(i) for i in range(number)] + [f'spare{i}' for i in range(number)] + ['waiting', 'several', 'alone', 'tests']:
        with open(os.path.join(path, name), 'w'):
            pass


def count():
    """How many turns there are, or None when none are shared."""
    where = folder()
    return sum(name.isdigit() for name in os.listdir(where)) if where else None


def _lock(name, how):
    """A lock on one file, or None when it is taken and `how` says not to wait."""
    held = os.open(os.path.join(folder(), name), os.O_RDWR)
    try:
        fcntl.flock(held, how)
    except BlockingIOError:
        os.close(held)
        return None
    return held


def _free(names, wanted, held):
    for name in names:
        if len(held) == wanted:
            break
        turn = _lock(name, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if turn is not None:
            held.append(turn)
    return len(held) == wanted


def _nobody_wants_several():
    free = _lock('several', fcntl.LOCK_SH | fcntl.LOCK_NB)
    if free is not None:
        os.close(free)
    return free is not None


def _take_low(names, wanted, spare):
    """Take all the turns at once or none, so that a test never waits for work that can wait."""
    while True:
        extra = [f'spare{i}' for i in range(count() // (2 if tests_ended() else 1))] if spare else []
        held, waiting = [], _lock('waiting', fcntl.LOCK_EX | fcntl.LOCK_NB)
        ready = _free(extra if waiting is None else names + extra, wanted, held)
        if waiting is not None:
            os.close(waiting)
        if ready:
            return held
        give_back(held)
        time.sleep(2 * POLL)


def take(wanted=1, spare=False):
    """Wait for turns; returns what give_back() needs."""
    if not folder():
        return []
    names = sorted((name for name in os.listdir(folder()) if name.isdigit()), key=int)
    wanted = min(wanted, len(names))
    if os.environ.get(LOW) == '1':
        return _take_low(names, wanted, spare)
    waiting = _lock('waiting', fcntl.LOCK_SH)
    several = _lock('several', fcntl.LOCK_EX) if wanted > 1 else None
    held = []
    try:
        while not ((several is not None or _nobody_wants_several()) and _free(names, wanted, held)):
            time.sleep(POLL)
    finally:
        for lock in (several, waiting):
            if lock is not None:
                os.close(lock)
    return held


def give_back(held):
    while held:
        os.close(held.pop())


@contextlib.contextmanager
def turn(wanted=1, spare=False):
    held = take(wanted, spare)
    try:
        yield
    finally:
        give_back(held)


@contextlib.contextmanager
def alone(tests):
    """Wait while another step runs a test of ONE_AT_A_TIME that `tests` names too."""
    lock = _lock('alone', fcntl.LOCK_EX) if folder() and any(name in tests for name in ONE_AT_A_TIME) else None
    try:
        yield
    finally:
        if lock is not None:
            os.close(lock)


def wait_for_tests():
    if folder():
        os.close(_lock('tests', fcntl.LOCK_SH))


def tests_ended():
    lock = _lock('tests', fcntl.LOCK_SH | fcntl.LOCK_NB) if folder() else None
    if lock is not None:
        os.close(lock)
    return lock is not None or not folder()


def main(args):
    wanted, spare = 1, False
    if args[:1] == ['create'] and len(args) in (2, 3):
        create(args[1], int(args[2]) if len(args) == 3 else os.cpu_count() or 1)
        return 0
    if args[:1] == ['part'] and len(args) == 2:
        print(max(1, (count() or os.cpu_count() or 1) // int(args[1])))
        return 0
    if args == ['hold']:
        with turn():
            print('ready', flush=True)
            sys.stdin.read()
        return 0
    if args == ['testing']:
        lock = _lock('tests', fcntl.LOCK_EX) if folder() else None
        print('ready', flush=True)
        sys.stdin.read()
        if lock is not None:
            os.close(lock)
        return 0
    if args[:1] == ['run']:
        args = args[1:]
        if args[:1] == ['-spare']:
            spare, args = True, args[1:]
        if args[:1] == ['-n'] and len(args) > 1:
            wanted, args = int(args[1]), args[2:]
        if args[:1] == ['--'] and len(args) > 1:
            with turn(wanted, spare):
                return subprocess.run(args[1:], env=without()).returncode
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == '__main__':
    code = main(sys.argv[1:])
    sys.exit(code if code >= 0 else 128 - code)

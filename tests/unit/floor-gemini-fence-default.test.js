import { describe, expect, test } from '@jest/globals';
import { execFileSync, spawnSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { buildFixtureRepo, cleanupFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';

const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');
const fixtureSHA = 'deadbeef00000000000000000000000000000000';
const probeName = 'TestGeminiFence_FixtureOptIn';

function resolvedGo() {
  const go = process.env.GO_BIN || 'go';
  if (path.isAbsolute(go)) return go;
  return execFileSync('bash', ['-c', 'command -v "$1"', '_', go], { encoding: 'utf8' }).trim();
}

function runFloor(repoRoot, env, unset = []) {
  const childEnv = { ...process.env, ...env };
  for (const name of unset) delete childEnv[name];
  try {
    const stdout = execFileSync(
      floorSh,
      ['--repo-root', repoRoot, '--no-git', '--sha', fixtureSHA, '--json'],
      { encoding: 'utf8', env: childEnv },
    );
    return { rc: 0, json: JSON.parse(stdout) };
  } catch (error) {
    return {
      rc: error.status,
      json: JSON.parse(error.stdout),
      stderr: error.stderr ? error.stderr.toString() : '',
    };
  }
}

function goEvents(tracePath) {
  return fs.readFileSync(tracePath, 'utf8').trim().split('\n').filter(Boolean).map((line) => JSON.parse(line));
}

function fixtureFiles() {
  return {
    'go.mod': 'module floorfixture\n\ngo 1.24\n',
    'internal/peer/driver/gemini/ceiling.go': 'package gemini\n\nconst agyVersionMeasured = "9.9.9"\n',
    'internal/peer/driver/gemini/fence_probe_test.go': `package gemini

import (
  "os"
  "testing"
)

func ${probeName}(t *testing.T) {
  if os.Getenv("PEER_TEST_REQUIRE_FENCE_PROBES") != "1" {
    t.Fatal("fixture requires the floor control gate")
  }
  switch os.Getenv("PEER_TEST_GEMINI_FENCE_PROBES") {
  case "0":
    t.Skip("gemini fence probe explicitly declined")
  case "1":
    t.Fatal("fixture live Gemini probe ran")
  default:
    t.Fatalf("refusing to skip an undeclared Gemini probe: %q", os.Getenv("PEER_TEST_GEMINI_FENCE_PROBES"))
  }
}
`,
    'tests/unit/present.test.js': "test('fixture jest suite', () => { expect(1).toBe(1); });\n",
  };
}

function setupFixture() {
  const fixture = buildFixtureRepo({ baseFiles: fixtureFiles(), ownGit: false });
  const binDir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-gemini-fence-bin-'));
  const tracePath = path.join(binDir, 'go-test.jsonl');
  const goBin = path.join(binDir, 'go');
  fs.writeFileSync(
    goBin,
    `#!/usr/bin/env bash
set -o pipefail
if [ "$1" = "test" ]; then
  "$REAL_GO_BIN" "$@" | tee "$FENCE_GO_TRACE"
  exit "${'${PIPESTATUS[0]}'}"
fi
exec "$REAL_GO_BIN" "$@"
`,
    { mode: 0o755 },
  );
  fs.writeFileSync(path.join(binDir, 'agy'), '#!/usr/bin/env bash\necho 9.9.9\n', { mode: 0o755 });
  fs.writeFileSync(path.join(binDir, 'codex'), '#!/usr/bin/env bash\nexit 70\n', { mode: 0o755 });
  return {
    fixture,
    binDir,
    tracePath,
    env: {
      PATH: `${binDir}${path.delimiter}${process.env.PATH}`,
      REAL_GO_BIN: resolvedGo(),
      FENCE_GO_TRACE: tracePath,
      PEER_AGY_BIN: '',
      GO_BIN: goBin,
      GOCACHE: path.join(binDir, 'go-cache'),
      GOMODCACHE: path.join(binDir, 'go-mod-cache'),
      FLOOR_GOCACHE: path.join(binDir, 'floor-go-cache'),
      // The default go-test command is the subject under test. The other Go
      // phases are replaced only to avoid four cold cross-compiles per case.
      FLOOR_GO_BUILD_CMD: ':',
      FLOOR_GO_VET_CMD: ':',
      FLOOR_GO_CROSSBUILD_CMD: ':',
    },
  };
}

function cleanup({ fixture, binDir }) {
  cleanupFixtureRepo(fixture.cleanupRoot);
  execFileSync('chmod', ['-R', 'u+w', binDir]);
  fs.rmSync(binDir, { recursive: true, force: true });
}

describe('floor Gemini fence opt-in', () => {
  test('the real Gemini fence package honors an explicit zero opt-in', () => {
    const binDir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-real-gemini-fence-'));
    const agyCalled = path.join(binDir, 'agy-called');
    try {
      // This probe must decline before it can call agy.  A marker-producing
      // binary turns an accidental reordering into a local, quota-free red.
      fs.writeFileSync(
        path.join(binDir, 'agy'),
        `#!/usr/bin/env bash\nprintf called > "${agyCalled}"\nexit 70\n`,
        { mode: 0o755 },
      );
      const env = {
        ...process.env,
        PATH: `${binDir}${path.delimiter}${process.env.PATH}`,
        PEER_TEST_REQUIRE_FENCE_PROBES: '1',
        PEER_TEST_REAL_SEAT_BINARIES: '1',
        GOCACHE: path.join(binDir, 'go-cache'),
      };
      delete env.PEER_TEST_GEMINI_FENCE_PROBES;

      const child = spawnSync(
        'bash',
        ['-c', ': "${PEER_TEST_GEMINI_FENCE_PROBES:=0}"; export PEER_TEST_GEMINI_FENCE_PROBES; exec "$@"', 'floor-gemini-fence', resolvedGo(), 'test', '-count=1', '-json', '-run', '^TestGeminiFence_', './internal/peer/driver/gemini'],
        { cwd: process.cwd(), env, encoding: 'utf8' },
      );
      expect(child.status).toBe(0);
      const events = child.stdout.trim().split('\n').filter(Boolean).map((line) => JSON.parse(line));
      expect(events).toContainEqual(expect.objectContaining({ Action: 'skip', Test: 'TestGeminiFence_Ledger_BeadsUnreachable' }));
      expect(events).not.toContainEqual(expect.objectContaining({ Action: 'fail', Test: expect.stringMatching(/^TestGeminiFence_/) }));
      expect(fs.existsSync(agyCalled)).toBe(false);
    } finally {
      fs.rmSync(binDir, { recursive: true, force: true });
    }
  });

  test('an unset opt-in becomes an explicit skip, while floor reports the package green', () => {
    const setup = setupFixture();
    try {
      const result = runFloor(setup.fixture.repoRoot, setup.env, ['PEER_TEST_GEMINI_FENCE_PROBES']);
      expect(result.rc).toBe(0);
      expect(result.json.ok).toBe(true);
      expect(result.json.counts.go_ok_packages).toBe(1);

      const events = goEvents(setup.tracePath);
      expect(events).toContainEqual(expect.objectContaining({ Action: 'skip', Test: probeName }));
      expect(events).not.toContainEqual(expect.objectContaining({ Action: 'fail', Test: probeName }));
    } finally {
      cleanup(setup);
    }
  });

  test('an explicit opt-in remains a live run instead of being overwritten by the default', () => {
    const setup = setupFixture();
    try {
      const result = runFloor(setup.fixture.repoRoot, {
        ...setup.env,
        PEER_TEST_GEMINI_FENCE_PROBES: '1',
      });
      expect(result.rc).toBe(1);
      expect(result.json.ok).toBe(false);

      const events = goEvents(setup.tracePath);
      expect(events).toContainEqual(expect.objectContaining({ Action: 'fail', Test: probeName }));
      expect(events).not.toContainEqual(expect.objectContaining({ Action: 'skip', Test: probeName }));
    } finally {
      cleanup(setup);
    }
  });
});

import { afterEach, describe, expect, test } from '@jest/globals';
import { execFileSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { buildFixtureRepo } from '../fixtures/floor/build-fixture-repo.js';
import { pathWithStubCodex } from '../fixtures/floor/stub-codex.js';

const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');
const FAKE_SHA = 'deadbeef00000000000000000000000000000000';
const PIN = '9.9.9';
const LINUX_PIN = '9.9.8';
const WINDOWS_PIN = '9.9.7';
const CEILING_GO =
  'package gemini\n\n' +
  `const agyVersionMeasured   = "${PIN}"\n` +
  `const agyVersionMeasuredLinux = "${LINUX_PIN}"\n` +
  `const agyVersionMeasuredWindows = "${WINDOWS_PIN}"\n`;
const PRESENT_TEST_JS = "test('the fixture has a jest suite', () => { expect(1).toBe(1); });\n";

const cleanupDirs = [];
afterEach(() => {
  while (cleanupDirs.length) {
    fs.rmSync(cleanupDirs.pop(), { recursive: true, force: true });
  }
});

function fakeAgyPath(body) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-agy-pin-drift-'));
  cleanupDirs.push(dir);
  fs.writeFileSync(path.join(dir, 'agy'), `#!/usr/bin/env bash\n${body}\n`, { mode: 0o755 });
  return `${dir}${path.delimiter}${pathWithStubCodex()}`;
}

function runFloor(repoRoot, env) {
  try {
    const out = execFileSync(floorSh, ['--repo-root', repoRoot, '--no-git', '--sha', FAKE_SHA, '--json'], {
      encoding: 'utf8',
      // An ambient PEER_AGY_BIN would pre-empt
      // the fake agy each case puts on PATH; a case that wants it sets it.
      env: { ...process.env, PATH: pathWithStubCodex(), PEER_AGY_BIN: '', ...env }
    });
    return { rc: 0, json: JSON.parse(out) };
  } catch (e) {
    return { rc: e.status, json: JSON.parse(e.stdout) };
  }
}

describe('agy-pin-drift', () => {
  test('not_applicable — a fixture with no go.mod is never measured and never reds this item', () => {
    const { repoRoot, cleanupRoot } = buildFixtureRepo({
      baseFiles: { 'tests/unit/present.test.js': PRESENT_TEST_JS },
      ownGit: false
    });
    cleanupDirs.push(cleanupRoot);
    const { json } = runFloor(repoRoot, { PATH: fakeAgyPath(`echo "${PIN}"`) });
    expect(json.agy_pin_drift.status).toBe('not_applicable');
    expect(json.agy_pin_drift.pin).toBeNull();
  });

  test('unmeasured (RED) — a REAL repo (go.mod present) with no gemini driver at all', () => {
    const { repoRoot, cleanupRoot } = buildFixtureRepo({
      baseFiles: {
        'go.mod': 'module floorfixture\n\ngo 1.24\n',
        'tests/unit/present.test.js': PRESENT_TEST_JS
      },
      ownGit: false
    });
    cleanupDirs.push(cleanupRoot);
    const { json } = runFloor(repoRoot, { PATH: fakeAgyPath(`echo "${PIN}"`) });
    expect(json.agy_pin_drift.status).toBe('unmeasured');
    expect(json.agy_pin_drift.pin).toBeNull();
  });

  test('unmeasured (RED) — ceiling.go present, but agy on PATH fails `--version`', () => {
    const { repoRoot, cleanupRoot } = buildFixtureRepo({
      baseFiles: {
        'go.mod': 'module floorfixture\n\ngo 1.24\n',
        'internal/peer/driver/gemini/ceiling.go': CEILING_GO,
        'tests/unit/present.test.js': PRESENT_TEST_JS
      },
      ownGit: false
    });
    cleanupDirs.push(cleanupRoot);
    const { json } = runFloor(repoRoot, {
      PATH: fakeAgyPath('echo "broken" >&2\nexit 1'),
      FLOOR_TEST_AGY_PIN_PLATFORM: 'darwin'
    });
    expect(json.agy_pin_drift.status).toBe('unmeasured');
    expect(json.agy_pin_drift.installed).toBeNull();
    expect(json.agy_pin_drift.pin).toBe(PIN);
  });

  test('ok — ceiling.go present, agy on PATH matches the pin', () => {
    const { repoRoot, cleanupRoot } = buildFixtureRepo({
      baseFiles: {
        'go.mod': 'module floorfixture\n\ngo 1.24\n',
        'internal/peer/driver/gemini/ceiling.go': CEILING_GO,
        'tests/unit/present.test.js': PRESENT_TEST_JS
      },
      ownGit: false
    });
    cleanupDirs.push(cleanupRoot);
    const { json } = runFloor(repoRoot, {
      PATH: fakeAgyPath(`echo "${PIN}"`),
      FLOOR_TEST_AGY_PIN_PLATFORM: 'darwin'
    });
    expect(json.agy_pin_drift).toEqual({ name: 'agy-pin-drift', status: 'ok', pin: PIN, installed: PIN });
  });

  test('linux host pin comes from the linux measurement, not the darwin declaration', () => {
    const { repoRoot, cleanupRoot } = buildFixtureRepo({
      baseFiles: {
        'go.mod': 'module floorfixture\n\ngo 1.24\n',
        'internal/peer/driver/gemini/ceiling.go': CEILING_GO,
        'tests/unit/present.test.js': PRESENT_TEST_JS
      },
      ownGit: false
    });
    cleanupDirs.push(cleanupRoot);
    const { json } = runFloor(repoRoot, {
      PATH: fakeAgyPath(`echo "${LINUX_PIN}"`),
      FLOOR_TEST_AGY_PIN_PLATFORM: 'linux'
    });
    expect(json.agy_pin_drift).toEqual({ name: 'agy-pin-drift', status: 'ok', pin: LINUX_PIN, installed: LINUX_PIN });
  });

  test('newer version is an advisory honor-degrade, not a floor failure', () => {
    const { repoRoot, cleanupRoot } = buildFixtureRepo({
      baseFiles: {
        'go.mod': 'module floorfixture\n\ngo 1.24\n',
        'internal/peer/driver/gemini/ceiling.go': CEILING_GO,
        'tests/unit/present.test.js': PRESENT_TEST_JS
      },
      ownGit: false
    });
    cleanupDirs.push(cleanupRoot);
    const result = runFloor(repoRoot, {
      PATH: fakeAgyPath('echo "9.9.10"'),
      FLOOR_TEST_AGY_PIN_PLATFORM: 'darwin'
    });
    expect(result.json.agy_pin_drift).toEqual({ name: 'agy-pin-drift', status: 'drift', pin: PIN, installed: '9.9.10' });
    expect(result.json.ok).toBe(true);
    expect(result.rc).toBe(0);
  });

  test('Windows-formatted matching output does not falsely drift', () => {
    const repoRoot = geminiFixture();
    const result = runFloor(repoRoot, {
      PATH: fakeAgyPath(`printf 'agy v${PIN}\\r\\n'`),
      FLOOR_TEST_AGY_PIN_PLATFORM: 'darwin'
    });
    expect(result.json.agy_pin_drift).toEqual({ name: 'agy-pin-drift', status: 'ok', pin: PIN, installed: PIN });
    expect(result.json.ok).toBe(true);
  });
  function geminiFixture() {
    const { repoRoot, cleanupRoot } = buildFixtureRepo({
      baseFiles: {
        'go.mod': 'module floorfixture\n\ngo 1.24\n',
        'internal/peer/driver/gemini/ceiling.go': CEILING_GO,
        'tests/unit/present.test.js': PRESENT_TEST_JS
      },
      ownGit: false
    });
    cleanupDirs.push(cleanupRoot);
    return repoRoot;
  }

  test('ok — PEER_AGY_BIN names the pinned agy, and the PATH agy (which drifts) is not consulted', () => {
    const repoRoot = geminiFixture();
    const pinnedDir = fakeAgyPath(`echo "${PIN}"`).split(path.delimiter)[0];
    const { json } = runFloor(repoRoot, {
      PATH: fakeAgyPath('echo "1.0.0"'),
      PEER_AGY_BIN: path.join(pinnedDir, 'agy'),
      FLOOR_TEST_AGY_PIN_PLATFORM: 'darwin'
    });
    expect(json.agy_pin_drift).toEqual({ name: 'agy-pin-drift', status: 'ok', pin: PIN, installed: PIN });
  });

  test('unmeasured (RED) — an unusable PEER_AGY_BIN never falls back to a matching agy on PATH', () => {
    const repoRoot = geminiFixture();
    const { json } = runFloor(repoRoot, { PATH: fakeAgyPath(`echo "${PIN}"`), PEER_AGY_BIN: 'relative/agy' });
    expect(json.agy_pin_drift.status).toBe('unmeasured');
  });

  test('floor ok is independent of the installed agy version — ok, drift and unmeasured all leave it unchanged', () => {
    const matched = runFloor(geminiFixture(), {
      PATH: fakeAgyPath(`echo "${PIN}"`),
      FLOOR_TEST_AGY_PIN_PLATFORM: 'darwin'
    });
    expect(matched.json.agy_pin_drift.status).toBe('ok');

    const drifted = runFloor(geminiFixture(), { PATH: fakeAgyPath('echo "1.0.0"') });
    expect(drifted.json.agy_pin_drift.status).toBe('drift');

    const unmeasured = runFloor(geminiFixture(), { PATH: fakeAgyPath('echo "broken" >&2\nexit 1') });
    expect(unmeasured.json.agy_pin_drift.status).toBe('unmeasured');

    expect(matched.json.ok).toBe(true);
    expect(drifted.json.ok).toBe(true);
    expect(unmeasured.json.ok).toBe(true);
    expect(matched.rc).toBe(0);
    expect(drifted.rc).toBe(0);
    expect(unmeasured.rc).toBe(0);
  });
});

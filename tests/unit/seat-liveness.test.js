import { describe, expect, test, beforeEach, afterEach } from '@jest/globals';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { spawnSync } from 'child_process';

const repoRoot = path.resolve(process.cwd());
const geminiConsult = fs.existsSync(path.join(repoRoot, 'scripts', 'gemini-consult.sh'));

let tempDirs = [];
function makeTempDir(prefix) {
  const d = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
  tempDirs.push(d);
  return d;
}

let uniqueCounter = 0;
function uniqueRequestId(prefix) {
  uniqueCounter += 1;
  return `${prefix}-${Date.now()}-${process.pid}-${uniqueCounter}`;
}

const RESOLVED_MODEL = 'Gemini 3.5 Flash (High)';

function writeAgyStub(binDir, stdoutText) {
  const stubPath = path.join(binDir, 'agy');
  fs.writeFileSync(stubPath, `#!/usr/bin/env bash
requested=""
logfile=""
while [ $# -gt 0 ]; do
  case "$1" in
    --model) requested="$2"; shift 2 ;;
    --log-file) logfile="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [ -n "$logfile" ]; then
  echo "model_config_manager.go:157] Propagating selected model override to backend: label=\\"$requested\\"" >> "$logfile"
fi
python3 -c 'import json,sys; print(json.dumps({"conversation_id":"fake","status":"SUCCESS","response":sys.argv[1],"duration_seconds":0.1,"num_turns":1,"usage":{"input_tokens":1,"output_tokens":1,"thinking_tokens":0,"cache_read_tokens":0}}))' ${JSON.stringify(stdoutText)}
exit 0
`);
  fs.chmodSync(stubPath, 0o755);
}

function runGeminiSeat(stdoutText) {
  const root = makeTempDir('peerrobots-liveness-');
  const binDir = path.join(root, 'bin');
  const homeDir = path.join(root, 'home');
  fs.mkdirSync(binDir);
  fs.mkdirSync(homeDir);
  writeAgyStub(binDir, stdoutText);

  const result = spawnSync(path.join(repoRoot, 'scripts', 'gemini-consult.sh'), ['e2e question'], {
    cwd: root,
    encoding: 'utf8',
    timeout: 30_000,
    env: {
      ...process.env,
      HOME: homeDir,
      PATH: `${binDir}${path.delimiter}${process.env.PATH}`,
      PEERROBOTS_REQUEST_ID: uniqueRequestId('gem'),
      GEMINI_MODEL: RESOLVED_MODEL
    }
  });
  return { result, root };
}

const AUTH_FAILURE_BLOB =
  'Authentication required. Please visit: https://accounts.google.com/o/oauth2/auth?client_id=antigravity-cli&scope=... to continue.\nWaiting for authentication...';

(geminiConsult ? describe : describe.skip)('seat liveness — a dead seat must be detected, never recorded as a review', () => {
  beforeEach(() => { tempDirs = []; uniqueCounter = 0; });
  afterEach(() => { for (const d of tempDirs) fs.rmSync(d, { recursive: true, force: true }); });

  test('CANARY: the stub ran (log line present) — proves the assertions below aren\'t vacuous', () => {
    const { result } = runGeminiSeat(AUTH_FAILURE_BLOB);
    expect(result.stderr).not.toContain('agy did not run the requested model');
    expect(result.stderr).not.toContain('Could not determine the resolved agy model');
  }, 30_000);

  test('exit status is exactly 2 — panel-review.sh maps 2 to a seat-skipped message, not just "failed"', () => {
    const { result } = runGeminiSeat(AUTH_FAILURE_BLOB);
    expect(result.status).toBe(2);
  }, 30_000);

  test('status.json records state "error", not "complete"', () => {
    const { root } = runGeminiSeat(AUTH_FAILURE_BLOB);
    const status = JSON.parse(fs.readFileSync(path.join(root, '.agents', 'gemini', 'status.json'), 'utf8'));
    expect(status.state).toBe('error');
  }, 30_000);

  test('response.md is never written for this run — a fresh temp root proves it, not an overwrite check', () => {
    const { root } = runGeminiSeat(AUTH_FAILURE_BLOB);
    const responsePath = path.join(root, '.agents', 'gemini', 'response.md');
    expect(fs.existsSync(responsePath)).toBe(false);
  }, 30_000);

  test('the auth URL text appears nowhere under .agents/gemini — no artifact preserves it as a "response"', () => {
    const { root } = runGeminiSeat(AUTH_FAILURE_BLOB);
    const agentsDir = path.join(root, '.agents', 'gemini');
    if (!fs.existsSync(agentsDir)) return; // nothing was written at all — trivially satisfies this
    const walk = (dir) => fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
      const p = path.join(dir, e.name);
      return e.isDirectory() ? walk(p) : [p];
    });
    for (const file of walk(agentsDir)) {
      const content = fs.readFileSync(file, 'utf8');
      expect(content).not.toContain('accounts.google.com/o/oauth2/auth');
    }
  }, 30_000);

  describe.each([
    ['Authentication required', 'Authentication required, cannot continue.'],
    ['authentication timed out', 'The request failed: authentication timed out after 60s.'],
    ['Waiting for authentication', 'Still Waiting for authentication in the browser tab.']
  ])('sentinel phrase: %s', (_label, phraseText) => {
    test('triggers detection (exit 2, state error) case-sensitively as written', () => {
      const { result, root } = runGeminiSeat(phraseText);
      expect(result.status).toBe(2);
      const status = JSON.parse(fs.readFileSync(path.join(root, '.agents', 'gemini', 'status.json'), 'utf8'));
      expect(status.state).toBe('error');
    }, 30_000);

    test('triggers detection case-INsensitively (the grep is -i)', () => {
      const { result } = runGeminiSeat(phraseText.toUpperCase());
      expect(result.status).toBe(2);
    }, 30_000);
  });

  test('negative control: a normal answer merely discussing authentication is NOT false-positived', () => {
    const answer = 'You should require authentication for this endpoint before exposing it.';
    const { result, root } = runGeminiSeat(answer);
    expect(result.status).toBe(0);
    const response = fs.readFileSync(path.join(root, '.agents', 'gemini', 'response.md'), 'utf8');
    expect(response).toContain(answer);
  }, 30_000);

  test('sample-ref0141 FIX: a long legitimate review that quotes the sentinel phrase passes, a genuine short auth stub still does not', () => {
    const legitimateReview = [
      '## Summary',
      'The `/admin/export` endpoint has no auth check at all — any unauthenticated client can',
      'download the full customer export by hitting the route directly. This was caught by',
      'walking the router table and cross-referencing it against the auth middleware stack;',
      'every other admin route passes through `requireAuth`, but this one was added later and',
      'the middleware was never attached to it.',
      '',
      '## Recommendations',
      'Authentication required before this route is exposed publicly. Attach the same',
      '`requireAuth` middleware used by every sibling route under `/admin/*`, add a regression',
      'test asserting a 401 for an unauthenticated request, and audit the router table for any',
      'other route that was added without going through the shared admin route factory.',
      '',
      '## Risks & Considerations',
      'This has likely been exploitable since the route was added — check access logs for',
      'unauthenticated hits to this path before assuming the exposure window was short.'
    ].join('\n');
    expect(legitimateReview.length).toBeGreaterThan(500); // the fixture must actually be long
    const { result: longResult, root: longRoot } = runGeminiSeat(legitimateReview);
    expect(longResult.status).toBe(0);
    const response = fs.readFileSync(path.join(longRoot, '.agents', 'gemini', 'response.md'), 'utf8');
    expect(response).toContain('Authentication required before this route');

    const { result: shortResult } = runGeminiSeat(AUTH_FAILURE_BLOB);
    expect(shortResult.status).toBe(2);
  }, 30_000);
});

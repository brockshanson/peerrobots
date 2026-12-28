import { describe, expect, test, afterEach } from '@jest/globals';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { spawnSync } from 'child_process';

const repoRoot = path.resolve(process.cwd());
const PANEL_REVIEW = path.join(repoRoot, 'scripts', 'panel-review.sh');

const PANEL_REVIEW_AVAILABLE = fs.existsSync(PANEL_REVIEW);
const describePanelReview = PANEL_REVIEW_AVAILABLE ? describe : describe.skip;

function extractFunction(name) {
  const src = fs.readFileSync(PANEL_REVIEW, 'utf8');
  const lines = src.split('\n');
  const start = lines.findIndex((l) => l.startsWith(`${name}() {`));
  if (start === -1) throw new Error(`function ${name} not found in panel-review.sh`);
  const end = lines.findIndex((l, i) => i > start && l === '}');
  if (end === -1) throw new Error(`function ${name} has no closing brace`);
  return lines.slice(start, end + 1).join('\n');
}

let tempDirs = [];
function makeTempDir() {
  const d = fs.mkdtempSync(path.join(os.tmpdir(), 'sample0218-'));
  tempDirs.push(d);
  return d;
}

afterEach(() => {
  for (const d of tempDirs) fs.rmSync(d, { recursive: true, force: true });
  tempDirs = [];
});

function driveFragment({ sidecar, offload, sinceEpoch, requestId, remoteSidecar, remoteSidecarName }) {
  const cwd = makeTempDir();
  fs.mkdirSync(path.join(cwd, '.agents', 'gemini'), { recursive: true });
  if (sidecar) {
    fs.writeFileSync(path.join(cwd, '.agents', 'gemini', 'status.json'), JSON.stringify(sidecar));
  }
  if (remoteSidecar) {
    const name = remoteSidecarName || `status.remote.${requestId}.json`;
    fs.writeFileSync(path.join(cwd, '.agents', 'gemini', name), JSON.stringify(remoteSidecar));
  }

  const harness = `
    set -uo pipefail
    ${extractFunction('gemini_usage_metrics_fragment')}
    export OFFLOAD_GEMINI="${offload ? 'true' : 'false'}"
    gemini_usage_metrics_fragment ${sinceEpoch !== undefined ? `"${sinceEpoch}"` : '""'} ${requestId !== undefined ? `"${requestId}"` : ''}
  `;
  const r = spawnSync('bash', ['-c', harness], { cwd, encoding: 'utf8' });
  if (r.status !== 0) {
    throw new Error(`harness failed (status ${r.status}): ${r.stderr}`);
  }
  return r.stdout.trim();
}

describePanelReview('gemini_usage_metrics_fragment [skipped without scripts/panel-review.sh]', () => {
  test('offload path: a stale/foreign sidecar with real usage is NEVER spliced in', () => {
    const out = driveFragment({
      sidecar: {
        request_id: 'gem-20260804-101500-11111',
        state: 'complete',
        timestamp: '2026-08-04T10:15:00-06:00',
        message: 'ok',
        usage: { tokens_in: 35313, tokens_out: 6728, thinking_tokens: 5620, cache_read_tokens: 0 },
      },
      offload: true,
    });
    expect(out).toBe('');
  });

  test('offload path: even a fresh, well-formed sidecar is rejected — offload never reads local', () => {
    const out = driveFragment({
      sidecar: {
        request_id: 'gem-fresh',
        state: 'complete',
        timestamp: new Date().toISOString(),
        usage: { tokens_in: 1, tokens_out: 2, thinking_tokens: 3, cache_read_tokens: 4 },
      },
      offload: true,
    });
    expect(out).toBe('');
  });

  test('local path: a sidecar older than the since watermark is rejected (stale-before-write_status case)', () => {
    const writeEpoch = Math.floor(new Date('2026-08-10T12:00:00-06:00').getTime() / 1000);
    const out = driveFragment({
      sidecar: {
        request_id: 'gem-stale',
        timestamp: '2026-08-10T12:00:00-06:00',
        usage: { tokens_in: 9, tokens_out: 9, thinking_tokens: 9, cache_read_tokens: 9 },
      },
      offload: false,
      sinceEpoch: writeEpoch + 3600, // "now" is an hour after the sidecar was written
    });
    expect(out).toBe('');
  });

  test('local path POSITIVE CONTROL: a sidecar written after the since watermark passes its real usage through', () => {
    const writeEpoch = Math.floor(new Date('2026-08-10T12:00:05-06:00').getTime() / 1000);
    const out = driveFragment({
      sidecar: {
        request_id: 'gem-current',
        timestamp: '2026-08-10T12:00:05-06:00',
        usage: { tokens_in: 111, tokens_out: 222, thinking_tokens: 33, cache_read_tokens: 4 },
      },
      offload: false,
      sinceEpoch: writeEpoch - 2, // watermark captured just before this run's consult call
    });
    expect(out).toBe(',"tokens_in":111,"tokens_out":222,"thinking_tokens":33,"cache_read_tokens":4');
  });

  test('local path, no since watermark supplied: existence + usage is still sufficient (back-compat for callers without a timer)', () => {
    const out = driveFragment({
      sidecar: {
        request_id: 'gem-any',
        timestamp: '2020-01-01T00:00:00Z',
        usage: { tokens_in: 5, tokens_out: 6, thinking_tokens: 7, cache_read_tokens: 8 },
      },
      offload: false,
    });
    expect(out).toBe(',"tokens_in":5,"tokens_out":6,"thinking_tokens":7,"cache_read_tokens":8');
  });

  test('no sidecar at all: emits nothing, regardless of offload', () => {
    expect(driveFragment({ sidecar: null, offload: false })).toBe('');
    expect(driveFragment({ sidecar: null, offload: true })).toBe('');
  });

  test('sidecar present but no usage field yet (mid-run placeholder): emits nothing', () => {
    const out = driveFragment({
      sidecar: { request_id: 'gem-inflight', state: 'running', timestamp: new Date().toISOString() },
      offload: false,
    });
    expect(out).toBe('');
  });
});

describePanelReview('gemini_usage_metrics_fragment offload carry-back correlation [skipped without scripts/panel-review.sh]', () => {
  test('offload POSITIVE CONTROL: a carried-back sidecar whose request_id matches this run splices its real usage', () => {
    const out = driveFragment({
      offload: true,
      requestId: 'pr-req-20260810-77-gemini-r1',
      remoteSidecar: {
        request_id: 'pr-req-20260810-77-gemini-r1',
        state: 'complete',
        timestamp: new Date().toISOString(),
        usage: { tokens_in: 4200, tokens_out: 900, thinking_tokens: 150, cache_read_tokens: 30 },
      },
    });
    expect(out).toBe(',"tokens_in":4200,"tokens_out":900,"thinking_tokens":150,"cache_read_tokens":30');
  });

  test('offload: a carried-back sidecar at the right path but a MISMATCHED request_id field is rejected', () => {
    const out = driveFragment({
      offload: true,
      requestId: 'pr-req-20260810-77-gemini-r1',
      remoteSidecarName: 'status.remote.pr-req-20260810-77-gemini-r1.json',
      remoteSidecar: {
        request_id: 'pr-req-20260810-88-gemini-r2',
        state: 'complete',
        timestamp: new Date().toISOString(),
        usage: { tokens_in: 9999, tokens_out: 9999, thinking_tokens: 9999, cache_read_tokens: 9999 },
      },
    });
    expect(out).toBe('');
  });

  test('offload: no carried-back file at all for this request_id emits nothing (transport failure / never arrived)', () => {
    const out = driveFragment({
      offload: true,
      requestId: 'pr-req-20260810-77-gemini-r1',
    });
    expect(out).toBe('');
  });

  test('offload: a carried-back file exists for a DIFFERENT request_id (e.g. gemini-r2s carry-back) — this run does not read it', () => {
    const out = driveFragment({
      offload: true,
      requestId: 'pr-req-20260810-77-gemini-r1',
      remoteSidecarName: 'status.remote.pr-req-20260810-99-gemini-r2.json',
      remoteSidecar: {
        request_id: 'pr-req-20260810-99-gemini-r2',
        timestamp: new Date().toISOString(),
        usage: { tokens_in: 1, tokens_out: 1, thinking_tokens: 1, cache_read_tokens: 1 },
      },
    });
    expect(out).toBe('');
  });

  test('offload: this run never minted a request_id — no correlation possible, emits nothing even with a carry-back file sitting around', () => {
    const out = driveFragment({
      offload: true,
      remoteSidecarName: 'status.remote.some-other-run.json',
      remoteSidecar: {
        request_id: 'some-other-run',
        timestamp: new Date().toISOString(),
        usage: { tokens_in: 1, tokens_out: 1, thinking_tokens: 1, cache_read_tokens: 1 },
      },
    });
    expect(out).toBe('');
  });

  test('offload: carried-back file matches request_id but has no usage field (mid-transport placeholder shape) — emits nothing', () => {
    const out = driveFragment({
      offload: true,
      requestId: 'pr-req-20260810-77-gemini-r1',
      remoteSidecar: {
        request_id: 'pr-req-20260810-77-gemini-r1',
        state: 'complete',
        timestamp: new Date().toISOString(),
      },
    });
    expect(out).toBe('');
  });
});

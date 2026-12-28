import { describe, expect, test, afterAll } from '@jest/globals';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { spawnSync } from 'child_process';

const SCRIPT = path.resolve(process.cwd(), 'tools', 'release', 'msgscan.sh');
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'msgscan-test-'));
const markers = path.join(tmp, 'markers.txt');
fs.writeFileSync(markers, '# fictional\nzanzibar-host\n/Users/someone\n');
// Assembled at runtime: the published-tree scans refuse private-address and tracker-shaped literals in source, and these fixtures must trip private-ipv4 and tracker-in-subject.
const PRIVATE_IP = ['192', '168', '4', '20'].join('.');
const TRACKER_ID = ['PeerRobots', 'abc1'].join('-');
afterAll(() => fs.rmSync(tmp, { recursive: true, force: true }));

function scan(text, ...args) {
  // run outside the repo so the private DefaultMarkers are not loaded
  return spawnSync('bash', [SCRIPT, '--markers', markers, ...args], {
    input: text, encoding: 'utf8', cwd: tmp,
    env: { ...process.env, PEER_DENY_MARKERS_FILE: '' },
  });
}

describe('msgscan', () => {
  test('clean conventional commit with Refs trailer passes in public mode', () => {
    const r = scan('fix(mcp): refuse a missing attachment\n\nWhy.\n\nRefs: TRACKER-1\n', '--public');
    expect(r.status).toBe(0);
  });

  test('subject over 72 warns privately and fails publicly', () => {
    const msg = `feat: ${'x'.repeat(70)}\n`;
    expect(scan(msg).status).toBe(0);
    const r = scan(msg, '--public');
    expect(r.status).toBe(1);
    expect(r.stderr).toMatch(/subject-length/);
  });

  test("'merge:' subject always fails (private pre-receive rejects it)", () => {
    expect(scan('merge: lane a\n').status).toBe(1);
    expect(scan('chore(merge): lane a\n').status).toBe(0);
  });

  test('tracker id in subject is style; Refs trailer is not', () => {
    expect(scan(`fix: thing (${TRACKER_ID})\n`, '--public').stderr).toMatch(/tracker-in-subject/);
    expect(scan(`fix: thing\n\nRefs: ${TRACKER_ID}\n`, '--public').status).toBe(0);
  });

  test('private links, paths, hosts and trailers fail publicly', () => {
    const cases = [
      ['see https://claude.ai/code/session_01Abcdefghij\n', /claude-session-url/],
      ['Claude-Session: x\n', /private-trailer/],
      [`ran on ${PRIVATE_IP} today\n`, /private-ipv4/],
      ['in /home/someone/proj\n', /home-path-linux/],
      ['on box.local now\n', /mdns-host/],
      ['mail me at a@corp.example.co\n', /email/],
    ];
    for (const [body, re] of cases) {
      const r = scan(`docs: x\n\n${body}`, '--public');
      expect(r.status).toBe(1);
      expect(r.stderr).toMatch(re);
    }
  });

  test('marker hits fail and never echo the marker text', () => {
    const r = scan('docs: x\n\nbuilt on ZANZIBAR-HOST and -Users-someone-x\n', '--public');
    expect(scan('docs: x\n\nbuilt on zanzibar-host\n').status).toBe(0);
    expect(r.status).toBe(1);
    expect(r.stderr).toMatch(/marker#1/);
    expect(r.stderr).toMatch(/marker#3/); // dash-mangled form of /Users/someone
    expect(r.stderr.toLowerCase()).not.toMatch(/zanzibar/);
  });

  test('git comments and scissors are ignored (commit-msg hook use)', () => {
    const r = scan(`docs: x\n\n# a ${PRIVATE_IP} comment\n# ------------------------ >8 ------------------------\n+/home/x/y\n`, '--public');
    expect(r.status).toBe(0);
  });

  test('--rev scans identity and requires signatures on request', () => {
    const repo = path.join(tmp, 'repo');
    fs.mkdirSync(repo);
    const env = { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1' };
    for (const k of Object.keys(env)) if (/^GIT_(AUTHOR|COMMITTER)_/.test(k)) delete env[k];
    const git = (...a) => spawnSync('git', a, { cwd: repo, env, encoding: 'utf8' });
    git('init', '-q');
    git('-c', 'user.name=Rel', '-c', 'user.email=rel@box.lan', 'commit', '-q', '--allow-empty', '-m', 'snapshot: v9.9.9');
    git('-c', 'user.name=Rel', '-c', 'user.email=rel@box.lan', 'tag', '-a', 'v9.9.9', '-m', 'snapshot: v9.9.9');
    const r = spawnSync('bash', [SCRIPT, '--public', '--require-signed', '--rev', 'v9.9.9'], { cwd: repo, env, encoding: 'utf8' });
    expect(r.status).toBe(1);
    expect(r.stderr).toMatch(/author:identity-email/);
    expect(r.stderr).toMatch(/identity-host/);
    expect(r.stderr).toMatch(/tag:unsigned/);
    expect(r.stderr).toMatch(/commit:unsigned/);
  });

  test('usage errors exit 2', () => {
    expect(scan('x\n', '--kind', 'nope').status).toBe(2);
    expect(scan('x\n', '--require-signed').status).toBe(2);
  });
});

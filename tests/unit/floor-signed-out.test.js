import { afterEach, beforeEach, describe, expect, test } from '@jest/globals';
import { spawnSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';

const script = path.resolve(process.cwd(), 'tools/floor/signed-out.sh');
const floor = fs.readFileSync(path.resolve(process.cwd(), 'tools/floor/floor.sh'), 'utf8');

describe('floor signed-out runs', () => {
  let root;
  beforeEach(() => { root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'floor-signed-out-'))); });
  afterEach(() => { fs.rmSync(root, { recursive: true, force: true }); });
  const home = () => path.join(root, 'home');
  const run = (args, env = {}) => spawnSync(script, args, { encoding: 'utf8', env: { ...process.env, ...env } });

  test('the command gets an empty home and no sign-in variables', () => {
    const secrets = {
      ANTHROPIC_API_KEY: 'x', CLAUDE_CODE_OAUTH_TOKEN: 'x', CODEX_HOME: 'x', OPENAI_API_KEY: 'x',
      GEMINI_API_KEY: 'x', COPILOT_GITHUB_TOKEN: 'x', GH_TOKEN: 'x', XDG_CONFIG_HOME: 'x',
    };
    const result = run([home(), 'env'], { ...secrets, PEER_TEST_REAL_SEAT_BINARIES: '1' });
    const seen = result.stdout.split('\n');
    expect(result.status).toBe(0);
    expect(seen).toContain(`HOME=${home()}`);
    expect(seen).toContain('PEER_TEST_REAL_SEAT_BINARIES=1');
    for (const name of Object.keys(secrets)) expect(result.stdout).not.toMatch(new RegExp(`^${name}=`, 'm'));
  });

  test('Go keeps the caches of the real home', () => {
    const { GOPATH, GOCACHE, GOMODCACHE, ...env } = process.env;
    const goEnv = (args) => spawnSync(args[0], args.slice(1), { encoding: 'utf8', env }).stdout;
    const names = ['env', 'GOPATH', 'GOCACHE', 'GOMODCACHE'];
    expect(goEnv([script, home(), 'go', ...names])).toBe(goEnv(['go', ...names]));
  });

  test.each([
    '.claude/projects/p/s.jsonl',
    '.codex/sessions/2026/s.jsonl',
    '.copilot/session-state/s/events.jsonl',
    '.gemini/antigravity-cli/conversations/s.db',
  ])('a session of a real vendor program in %s fails the run', (file) => {
    const start = ['sh', '-c', `mkdir -p "$HOME/$(dirname ${file})" && touch "$HOME/${file}"`];
    const result = run([home(), ...start]);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain(path.join(home(), file));
    expect(run(['--report-only', path.join(root, 'other'), ...start]).status).toBe(0);
  });

  test('the exit code of the command is kept, and a used folder is refused', () => {
    expect(run([home(), 'sh', '-c', 'exit 7']).status).toBe(7);
    fs.writeFileSync(path.join(home(), 'left'), '');
    expect(run([home(), 'true']).status).toBe(2);
  });

  test('the floor runs every kind of test signed out', () => {
    for (const line of [
      'signed_out home-go python3 -I "$SCRIPT_DIR/go_tests.py"',
      'signed_out home-cassette python3 -I "$SCRIPT_DIR/go_tests.py"',
      'signed_out home-jest bash -c "$JEST_CMD',
      '"$SCRIPT_DIR/signed-out.sh" --report-only "$WORKDIR/home-mutants" python3',
      '    "$SCRIPT_DIR/signed-out.sh" "$home" "$@"',
    ]) expect(floor).toContain(line);
  });
});

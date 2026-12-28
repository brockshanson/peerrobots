import { describe, expect, test, beforeEach, afterEach } from '@jest/globals';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { spawnSync } from 'child_process';

const repoRoot = path.resolve(process.cwd());
const geminiConsult = fs.existsSync(path.join(repoRoot, 'scripts', 'gemini-consult.sh'));
let tempDirs = [];

function makeTempDir(prefix) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
  tempDirs.push(dir);
  return dir;
}

function writeFakeAgy(binDir, { menu, emitLogLine = true }) {
  const script = `#!/usr/bin/env bash
requested=""
logfile=""
while [ $# -gt 0 ]; do
  case "$1" in
    --model) requested="$2"; shift 2 ;;
    --log-file) logfile="$2"; shift 2 ;;
    *) shift ;;
  esac
done
resolved="Gemini 3.5 Flash (Medium)"   # the hardcoded silent fallback
case "$requested" in
${menu.map((m) => `  ${JSON.stringify(m)}) resolved=${JSON.stringify(m)} ;;`).join('\n')}
esac
if [ -n "$logfile" ]; then
  echo "some preamble mentioning the requested label: $requested" >> "$logfile"
${emitLogLine
    ? '  echo "model_config_manager.go:157] Propagating selected model override to backend: label=\\"$resolved\\"" >> "$logfile"'
    : '  echo "no propagating line emitted" >> "$logfile"'}
fi
python3 -c 'import json; print(json.dumps({"conversation_id":"fake","status":"SUCCESS","response":"a normal looking answer\\n","duration_seconds":0.1,"num_turns":1,"usage":{"input_tokens":1,"output_tokens":1,"thinking_tokens":0,"cache_read_tokens":0}}))'
exit 0
`;
  const p = path.join(binDir, 'agy');
  fs.writeFileSync(p, script);
  fs.chmodSync(p, 0o755);
}

function runConsult(env = {}) {
  const harnessRoot = makeTempDir('peerrobots-agy-');
  const binDir = path.join(harnessRoot, 'bin');
  const homeDir = path.join(harnessRoot, 'home');
  fs.mkdirSync(binDir);
  fs.mkdirSync(homeDir);
  writeFakeAgy(binDir, env.__menu ?? { menu: ['Gemini 3.5 Flash (High)'] });

  const result = spawnSync(path.join(repoRoot, 'scripts', 'gemini-consult.sh'), ['a question'], {
    cwd: harnessRoot,
    encoding: 'utf8',
    env: {
      ...process.env,
      HOME: homeDir,
      PATH: `${binDir}${path.delimiter}${process.env.PATH}`,
      PEERROBOTS_REQUEST_ID: `agy-${path.basename(harnessRoot)}`,
      ...env.vars
    }
  });
  return { result, harnessRoot };
}

(geminiConsult ? describe : describe.skip)('gemini-consult.sh resolved-model verification', () => {
  beforeEach(() => { tempDirs = []; });
  afterEach(() => {
    for (const d of tempDirs) fs.rmSync(d, { recursive: true, force: true });
  });

  test('a silent downgrade is a hard error, not a passing run', () => {
    const { result } = runConsult({
      __menu: { menu: ['Gemini 3.5 Flash (High)'] },
      vars: { GEMINI_MODEL: 'Gemini 3.1 Pro (Medium)' } // does not exist
    });
    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain('agy did not run the requested model');
    expect(result.stderr).toContain('Gemini 3.5 Flash (Medium)'); // the resolved fallback
  });

  test('PEER_AGY_ALLOW_FALLBACK=1 downgrades the error to a warning', () => {
    const { result } = runConsult({
      __menu: { menu: ['Gemini 3.5 Flash (High)'] },
      vars: { GEMINI_MODEL: 'Nonsense Model', PEER_AGY_ALLOW_FALLBACK: '1' }
    });
    expect(result.stderr).toContain('silently downgraded');
    expect(result.status).toBe(0);
  });

  test('sample-ref0137 FIX: a slug-form request matching the resolved LABEL is not a false mismatch', () => {
    const { result, harnessRoot } = runConsult({
      __menu: { menu: ['Gemini 3.5 Flash (High)'] }, // slug is off-menu here on purpose
      vars: { GEMINI_MODEL: 'gemini-3.5-flash-medium' }
    });
    expect(result.status).toBe(0);
    expect(result.stderr).not.toContain('agy did not run the requested model');
    const response = fs.readFileSync(path.join(harnessRoot, '.agents', 'gemini', 'response.md'), 'utf8');
    expect(response).toContain('**Model:** Gemini 3.5 Flash (Medium)');
  });

  test('an on-menu label passes and is recorded as resolved', () => {
    const { result, harnessRoot } = runConsult({
      __menu: { menu: ['Gemini 3.1 Pro (High)'] },
      vars: { GEMINI_MODEL: 'Gemini 3.1 Pro (High)' }
    });
    expect(result.status).toBe(0);
    const response = fs.readFileSync(path.join(harnessRoot, '.agents', 'gemini', 'response.md'), 'utf8');
    expect(response).toContain('**Model:** Gemini 3.1 Pro (High)');
  });

  test('a missing Propagating line records "unknown" and warns, rather than trusting the request', () => {
    const { result, harnessRoot } = runConsult({
      __menu: { menu: ['Gemini 3.5 Flash (High)'], emitLogLine: false },
      vars: { GEMINI_MODEL: 'Gemini 3.5 Flash (High)' }
    });
    expect(result.stderr).toContain('UNVERIFIED');
    const response = fs.readFileSync(path.join(harnessRoot, '.agents', 'gemini', 'response.md'), 'utf8');
    expect(response).toContain('**Model:** unknown');
  });
});

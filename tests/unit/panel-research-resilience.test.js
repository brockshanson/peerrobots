import { describe, expect, test, afterEach } from '@jest/globals';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { spawnSync } from 'child_process';


const repoRoot = path.resolve(process.cwd());
const PANEL_RESEARCH = path.join(repoRoot, 'scripts', 'panel-research.sh');
const RESPONSE_CAPTURE = path.join(repoRoot, 'lib', 'response-capture.sh');

const PANEL_RESEARCH_AVAILABLE = fs.existsSync(PANEL_RESEARCH);
const describePanelResearch = PANEL_RESEARCH_AVAILABLE
  ? describe
  : describe.skip;

function extractFunction(name) {
  const src = fs.readFileSync(PANEL_RESEARCH, 'utf8');
  const lines = src.split('\n');
  const start = lines.findIndex((l) => l.startsWith(`${name}() {`));
  if (start === -1) throw new Error(`function ${name} not found in panel-research.sh`);
  const end = lines.findIndex((l, i) => i > start && l === '}');
  if (end === -1) throw new Error(`function ${name} has no closing brace`);
  return lines.slice(start, end + 1).join('\n');
}

let tempDirs = [];
function makeTempDir() {
  const d = fs.mkdtempSync(path.join(os.tmpdir(), 'sample0154-'));
  tempDirs.push(d);
  return d;
}

afterEach(() => {
  for (const d of tempDirs) fs.rmSync(d, { recursive: true, force: true });
  tempDirs = [];
});

const START = '<!-- PEER_RESPONSE_START -->';
const END = '<!-- PEER_RESPONSE_END -->';

function wrapped(body) {
  return `printf '%s\\n\\n%s\\n\\n%s\\n' '${START}' '${body}' '${END}'`;
}

function driveRunConsult({ stub, agent = 'claude', label = 'round1-claude', env = {}, }) {
  const tmpDir = makeTempDir();
  const scriptDir = path.join(tmpDir, 'scripts');
  const researchDir = path.join(tmpDir, 'research');
  fs.mkdirSync(scriptDir);
  fs.mkdirSync(researchDir);

  const stubName = { claude: 'claude-consult.sh', gemini: 'gemini-consult.sh', codex: 'peer-consult.sh' }[agent];
  fs.writeFileSync(path.join(scriptDir, stubName), stub, { mode: 0o755 });

  const defaults = grepDefaults();
  const assignments = Object.entries({ ...defaults, ...env })
    .map(([k, v]) => `${k}=${JSON.stringify(v)}`)
    .join('\n    ');

  const harness = `
    set -uo pipefail
    source "${RESPONSE_CAPTURE}"
    SCRIPT_DIR="${scriptDir}"
    RESEARCH_DIR="${researchDir}"
    REMOTE_HOST="remote-host.example"
    _PR_RUN_DIR="${tmpDir}/run"
    ${assignments}
    log_research() { echo "[research] $1"; }
    ${extractFunction('run_bounded')}
    ${extractFunction('fallback_env_for')}
    ${extractFunction('write_consult_status')}
    ${extractFunction('consult_status')}
    ${extractFunction('get_total_mem_mb')}
    ${extractFunction('should_run_local')}
    ${extractFunction('detect_current_host')}
    ${extractFunction('normalize_host')}
    CURRENT_HOST=""
    NORMALIZED_REMOTE=""
    ${extractFunction('run_consult')}
    BODY=$(run_consult "${agent}" "prompt" "${label}")
    echo "STATUS=$(consult_status "${label}")"
    echo "BODY<<<$BODY>>>"
  `;
  const started = Date.now();
  const r = spawnSync('bash', ['-c', harness], { cwd: tmpDir, encoding: 'utf8', timeout: 20_000 });
  const elapsedMs = Date.now() - started;
  if (r.status !== 0) throw new Error(`harness failed (status ${r.status}): ${r.stderr}`);
  return {
    status: r.stdout.match(/^STATUS=(\S+)$/m)?.[1],
    body: r.stdout.match(/BODY<<<([\s\S]*)>>>/)?.[1] ?? '',
    stdout: `${r.stdout}${r.stderr}`,
    elapsedMs,
    tmpDir,
  };
}

function grepDefaults() {
  const src = fs.readFileSync(PANEL_RESEARCH, 'utf8');
  const need = [
    'PANEL_STALL_TIMEOUT',
    'PANEL_TIMEOUT_RC',
    'CLAUDE_FALLBACK_MODEL',
    'GEMINI_FALLBACK_MODEL',
    'PEER_FALLBACK_MODEL',
  ];
  const out = {};
  for (const key of need) {
    const m = src.match(new RegExp(`^${key}="?(\\$\\{[^}]*\\}|[^"\\n]*)"?$`, 'm'));
    if (!m) throw new Error(`panel-research.sh no longer defines ${key}`);
    const d = m[1].match(/^\$\{[A-Z_]+:?-(.*)\}$/);
    out[key] = d ? d[1] : m[1];
  }
  return out;
}

describePanelResearch('stall auto-kill [skipped without scripts/panel-research.sh]', () => {
  test('a hung consult is killed at the bound and recorded as a timeout, not waited on forever', () => {
    const { status, body, elapsedMs } = driveRunConsult({
      stub: '#!/bin/bash\nsleep 60\n',
      env: { PANEL_STALL_TIMEOUT: '2', CLAUDE_FALLBACK_MODEL: '' },
    });
    expect(status).toBe('124');
    expect(body).toContain('[TIMEOUT: claude exceeded 2s and was killed]');
    expect(elapsedMs).toBeLessThan(30_000);
  });

  test('the bound applies to every seat, not just gemini (codex was unbounded)', () => {
    const { status, body } = driveRunConsult({
      agent: 'codex',
      label: 'round1-codex',
      stub: '#!/bin/bash\nsleep 60\n',
      env: { PANEL_STALL_TIMEOUT: '2', PEER_FALLBACK_MODEL: '' },
    });
    expect(status).toBe('124');
    expect(body).toContain('[TIMEOUT: codex');
  });

  test('a timeout retries on the fallback model before giving up', () => {
    const { status, body, stdout } = driveRunConsult({
      stub: `#!/bin/bash
if [ "\${CLAUDE_MODEL:-}" = "sonnet" ]; then ${wrapped('rescued by fallback')}; else sleep 60; fi
`,
      env: { PANEL_STALL_TIMEOUT: '2' },
    });
    expect(stdout).toContain('retrying on fallback model (CLAUDE_MODEL=sonnet)');
    expect(status).toBe('0');
    expect(body.trim()).toBe('rescued by fallback');
  });

  test('PEERROBOTS_STALL_TIMEOUT=0 disables the bound (an escape hatch, not the default)', () => {
    const { status, body } = driveRunConsult({
      stub: `#!/bin/bash\n${wrapped('slow but finished')}\n`,
      env: { PANEL_STALL_TIMEOUT: '0' },
    });
    expect(status).toBe('0');
    expect(body.trim()).toBe('slow but finished');
  });
});

describePanelResearch('fallback-model retry [skipped without scripts/panel-research.sh]', () => {
  test('a non-zero exit retries on a DIFFERENT model — not the same invocation again', () => {
    const { status, body, stdout } = driveRunConsult({
      stub: `#!/bin/bash
if [ "\${CLAUDE_MODEL:-}" = "sonnet" ]; then ${wrapped('fallback body')}; else exit 7; fi
`,
    });
    expect(stdout).toContain('consult failed with exit 7 (attempt 1/2)');
    expect(status).toBe('0');
    expect(body.trim()).toBe('fallback body');
  });

  test('a zero-exit-but-EMPTY consult also triggers the fallback (the codex empty-final mode)', () => {
    const { status, body, stdout } = driveRunConsult({
      agent: 'codex',
      label: 'round1-codex',
      stub: `#!/bin/bash
if [ "\${CODEX_MODEL:-}" = "gpt-5.6-luna" ]; then ${wrapped('luna body')}; else exit 0; fi
`,
    });
    expect(stdout).toContain('consult returned empty output (attempt 1/2)');
    expect(stdout).toContain('CODEX_MODEL=gpt-5.6-luna');
    expect(status).toBe('0');
    expect(body.trim()).toBe('luna body');
  });

  test('the gemini seat falls back on its own env var', () => {
    const { status, body } = driveRunConsult({
      agent: 'gemini',
      label: 'round1-gemini',
      stub: `#!/bin/bash
if [ "\${GEMINI_MODEL:-}" = "gemini-3.6-flash-low" ]; then ${wrapped('flash-low body')}; else exit 1; fi
`,
    });
    expect(status).toBe('0');
    expect(body.trim()).toBe('flash-low body');
  });

  test('both attempts failing records the failure — never a phantom success', () => {
    const { status, body, stdout } = driveRunConsult({
      stub: '#!/bin/bash\nexit 9\n',
    });
    expect(stdout).toContain('(attempt 2/2)');
    expect(status).toBe('9');
    expect(body).toContain('[ERROR: claude consult failed with exit code 9]');
  });

  test('an empty fallback model disables the retry: exactly one attempt', () => {
    const { stdout, status } = driveRunConsult({
      stub: '#!/bin/bash\necho "attempt" >> "$PWD/attempts.log"\nexit 9\n',
      env: { CLAUDE_FALLBACK_MODEL: '' },
    });
    expect(stdout).toContain('attempt 1/1');
    expect(stdout).not.toContain('attempt 2/');
    expect(status).toBe('9');
  });

  test('the seat-unavailable sentinel (exit 2) survives the retry path as its own status', () => {
    const { status, body } = driveRunConsult({
      agent: 'gemini',
      label: 'round1-gemini',
      stub: '#!/bin/bash\nexit 2\n',
    });
    expect(status).toBe('2');
    expect(body).toContain('[SKIPPED: gemini seat unavailable');
  });

  test('a healthy first attempt never invokes the fallback', () => {
    const { status, body, stdout } = driveRunConsult({
      stub: `#!/bin/bash\n${wrapped('first try')}\n`,
    });
    expect(stdout).not.toContain('retrying on fallback model');
    expect(status).toBe('0');
    expect(body.trim()).toBe('first try');
  });

  test('"seat failed" is distinguishable from "seat returned empty prose"', () => {
    const failed = driveRunConsult({
      stub: '#!/bin/bash\nexit 5\n',
      env: { CLAUDE_FALLBACK_MODEL: '' },
    });
    const emptyProse = driveRunConsult({
      stub: `#!/bin/bash\nprintf '%s\\n\\n\\n%s\\n' '${START}' '${END}'\n`,
      env: { CLAUDE_FALLBACK_MODEL: '' },
    });
    expect(failed.status).toBe('5');
    expect(failed.body).toContain('consult failed with exit code 5');
    expect(emptyProse.status).toBe('1');
    expect(emptyProse.body).toContain('[ERROR: Empty response from claude]');
  });
});

/**
 * These drive run_bounded directly (not through run_consult) because the assertion is
 * about a pid's liveness after the bound fires, which needs the grandchild's pid out of
 * the harness. Stub output goes to a FILE, not a pipe: on regression the surviving
 * grandchild would hang a pipe read and the failure would read as a harness timeout
 * instead of the leak it is.
 */
const GRANDCHILD_STUB = `#!/bin/bash
# Stands in for "consult script → agy → node": a grandchild that outlives its parent.
sleep 45 &
echo "GRANDCHILD=$!"
sleep 45
`;

function driveRunBounded({ secs = 2, pathOverride = null } = {}) {
  const tmpDir = makeTempDir();
  const stub = path.join(tmpDir, 'stub.sh');
  const out = path.join(tmpDir, 'stub.out');
  fs.writeFileSync(stub, GRANDCHILD_STUB, { mode: 0o755 });

  const harness = `
    set -uo pipefail
    ${pathOverride ? `PATH=${JSON.stringify(pathOverride)}; export PATH` : ''}
    PANEL_TIMEOUT_RC=124
    ${extractFunction('run_bounded')}
    rc=0
    run_bounded ${secs} "${stub}" > "${out}" 2>&1 || rc=$?
    echo "RC=$rc"
    gc=$(sed 's/.*GRANDCHILD=//' "${out}" | head -1)
    echo "GC=$gc"
    sleep 1
    if ps -p "$gc" >/dev/null 2>&1; then
      echo "ALIVE=1"
      kill -9 "$gc" 2>/dev/null || true
    else
      echo "ALIVE=0"
    fi
  `;
  const r = spawnSync('bash', ['-c', harness], { cwd: tmpDir, encoding: 'utf8', timeout: 40_000 });
  if (r.status !== 0) throw new Error(`harness failed (status ${r.status}): ${r.stderr}`);
  return {
    rc: r.stdout.match(/^RC=(\S+)$/m)?.[1],
    grandchildAlive: r.stdout.match(/^ALIVE=(\d)$/m)?.[1] === '1',
  };
}

// Build a deliberately minimal PATH so this test takes the perl branch on every host.
// Resolving each executable before overriding PATH avoids stripping perl itself on Linux,
// where /usr/bin commonly provides both perl and timeout.
function makePerlFallbackPath() {
  const shimDir = makeTempDir();
  for (const binary of ['perl', 'sleep', 'sed', 'head', 'ps']) {
    const resolved = spawnSync('bash', ['-c', 'command -v "$1"', '--', binary], {
      encoding: 'utf8',
    });
    if (resolved.status !== 0) {
      throw new Error(`required perl-fallback binary not found in PATH: ${binary}`);
    }
    fs.symlinkSync(resolved.stdout.trim(), path.join(shimDir, binary));
  }
  return shimDir;
}

describePanelResearch('process-group kill [skipped without scripts/panel-research.sh]', () => {
  test('the bound kills the grandchild too, not just the consult script', () => {
    const { rc, grandchildAlive } = driveRunBounded({});
    expect(rc).toBe('124');
    expect(grandchildAlive).toBe(false);
  });

  test('the perl fallback (macOS: no coreutils, no setsid) kills the group as well', () => {
    const { rc, grandchildAlive } = driveRunBounded({ pathOverride: makePerlFallbackPath() });
    expect(rc).toBe('124');
    expect(grandchildAlive).toBe(false);
  });

  test('the exit trap sweeps descendants, not just the tracked background child', () => {
    const tmpDir = makeTempDir();
    const harness = `
      set -uo pipefail
      ${extractFunction('kill_tree')}
      ( sleep 45 & echo "$!" > "${tmpDir}/gc.pid"; sleep 45 ) &
      tracked=$!
      # Wait for the grandchild to exist before sweeping.
      for _ in 1 2 3 4 5 6 7 8 9 10; do [ -s "${tmpDir}/gc.pid" ] && break; sleep 0.2; done
      gc=$(cat "${tmpDir}/gc.pid")
      kill_tree "$tracked"
      sleep 1
      if ps -p "$gc" >/dev/null 2>&1; then
        echo "ALIVE=1"; kill -9 "$gc" 2>/dev/null || true
      else
        echo "ALIVE=0"
      fi
    `;
    const r = spawnSync('bash', ['-c', harness], { cwd: tmpDir, encoding: 'utf8', timeout: 30_000 });
    if (r.status !== 0) throw new Error(`harness failed (status ${r.status}): ${r.stderr}`);
    expect(r.stdout).toContain('ALIVE=0');
  });
});

function runPanelResearch({ claude, gemini, codex, depth = 'quick', env = {} }) {
  const tmpDir = makeTempDir();
  const scriptDir = path.join(tmpDir, 'scripts');
  fs.mkdirSync(scriptDir);
  fs.symlinkSync(path.join(repoRoot, 'lib'), path.join(tmpDir, 'lib'));
  fs.copyFileSync(PANEL_RESEARCH, path.join(scriptDir, 'panel-research.sh'));
  fs.chmodSync(path.join(scriptDir, 'panel-research.sh'), 0o755);
  for (const [name, stub] of Object.entries({
    'claude-consult.sh': claude,
    'gemini-consult.sh': gemini,
    'peer-consult.sh': codex,
  })) {
    fs.writeFileSync(path.join(scriptDir, name), stub, { mode: 0o755 });
  }

  const r = spawnSync('bash', [path.join(scriptDir, 'panel-research.sh'), `--depth=${depth}`, 'a topic'], {
    cwd: tmpDir,
    encoding: 'utf8',
    timeout: 120_000,
    env: {
      ...process.env,
      PEERROBOTS_PANEL_DIR: path.join(tmpDir, '.panel'),
      PEERROBOTS_STALL_TIMEOUT: '20',
      CLAUDE_FALLBACK_MODEL: '',
      GEMINI_FALLBACK_MODEL: '',
      PEER_FALLBACK_MODEL: '',
      ...env,
    },
  });
  const events = path.join(tmpDir, '.peerrobots', 'events', 'runs');
  let eventLines = [];
  if (fs.existsSync(events)) {
    const walk = (d) =>
      fs.readdirSync(d, { withFileTypes: true }).flatMap((e) =>
        e.isDirectory() ? walk(path.join(d, e.name)) : [path.join(d, e.name)]
      );
    eventLines = walk(events)
      .filter((f) => f.endsWith('.jsonl'))
      .flatMap((f) => fs.readFileSync(f, 'utf8').split('\n').filter(Boolean))
      .map((l) => {
        try { return JSON.parse(l); } catch { return null; }
      })
      .filter(Boolean);
  }
  return { code: r.status, out: `${r.stdout}${r.stderr}`, events: eventLines, tmpDir };
}

const OK_STUB = `#!/bin/bash\n${wrapped('real findings with a [Source](https://example.com)')}\n`;
const FAIL_STUB = '#!/bin/bash\nexit 8\n';
const EMPTY_STUB = `#!/bin/bash\nprintf '%s\\n\\n\\n%s\\n' '${START}' '${END}'\n`;

describePanelResearch('minimum-viable gate [skipped without scripts/panel-research.sh]', () => {
  test('all three seats failing skips synthesis and exits non-zero', () => {
    const { code, out } = runPanelResearch({ claude: FAIL_STUB, gemini: FAIL_STUB, codex: FAIL_STUB });
    expect(code).toBe(4);
    expect(out).toContain('no Round 1 seat produced usable research');
    expect(out).toContain('claude=failed(8)');
    expect(out).not.toContain('Creating synthesis');
    expect(out).not.toContain('RESEARCH COMPLETE');
  });

  test('all three seats returning empty prose also gates — an empty panel is not a result', () => {
    const { code, out } = runPanelResearch({ claude: EMPTY_STUB, gemini: EMPTY_STUB, codex: EMPTY_STUB });
    expect(code).toBe(4);
    expect(out).toContain('no Round 1 seat produced usable research');
  });

  test('the gate emits a panel_complete failure event, not silence', () => {
    const { events, tmpDir } = runPanelResearch({ claude: FAIL_STUB, gemini: FAIL_STUB, codex: FAIL_STUB });
    expect(fs.existsSync(path.join(tmpDir, '.agents', 'events'))).toBe(false);
    const complete = events.filter((e) => e.event_type === 'panel_complete');
    expect(complete.length).toBeGreaterThan(0);
    expect(complete[complete.length - 1].data.result).toBe('failure');
    expect(complete[complete.length - 1].data.summary).toMatch(/no usable research/);
  });

  test('N-1 degradation still runs: one live seat carries the panel through synthesis', () => {
    const { code, out } = runPanelResearch({ claude: OK_STUB, gemini: FAIL_STUB, codex: FAIL_STUB });
    expect(out).toContain('Round 1 viable seats: 1/3');
    expect(out).toContain('Creating synthesis');
    expect(code).toBe(0);
  });
});

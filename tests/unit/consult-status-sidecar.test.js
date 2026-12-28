import { describe, expect, test, afterEach } from '@jest/globals';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { spawnSync } from 'child_process';


const repoRoot = path.resolve(process.cwd());
const PANEL_REVIEW = path.join(repoRoot, 'scripts', 'panel-review.sh');
const RESPONSE_CAPTURE = path.join(repoRoot, 'lib', 'response-capture.sh');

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
  const d = fs.mkdtempSync(path.join(os.tmpdir(), 'sample0194-'));
  tempDirs.push(d);
  return d;
}

afterEach(() => {
  for (const d of tempDirs) fs.rmSync(d, { recursive: true, force: true });
  tempDirs = [];
});

const START = '<!-- PEER_RESPONSE_START -->';
const END = '<!-- PEER_RESPONSE_END -->';

function driveRunConsult({ stub, label = 'stub-r1', readLabel = null }) {
  const tmpDir = makeTempDir();
  const panelDir = path.join(tmpDir, 'panel');
  fs.mkdirSync(panelDir);
  const stubPath = path.join(tmpDir, 'stub-consult.sh');
  fs.writeFileSync(stubPath, stub, { mode: 0o755 });

  const harness = `
    set -uo pipefail
    source "${RESPONSE_CAPTURE}"
    PANEL_DIR="${panelDir}"
    _PR_RUN_DIR="${tmpDir}/run"
    ${extractFunction('write_consult_status')}
    ${extractFunction('consult_status')}
    ${extractFunction('run_consult')}
    BODY=$(run_consult "${stubPath}" "prompt" "" "${label}")
    echo "STATUS=$(consult_status "${readLabel ?? label}")"
    echo "BODY=$BODY"
  `;
  const r = spawnSync('bash', ['-c', harness], { cwd: tmpDir, encoding: 'utf8' });
  if (r.status !== 0) {
    throw new Error(`harness failed (status ${r.status}): ${r.stderr}`);
  }
  const status = r.stdout.match(/^STATUS=(\S+)$/m)?.[1];
  const body = r.stdout.split('BODY=')[1] ?? '';
  return { status, body };
}

describePanelReview('consult status sidecar [skipped without scripts/panel-review.sh]', () => {
  test('a failing consult is visible to the caller OUTSIDE the $(...) subshell — the original bug', () => {
    const { status, body } = driveRunConsult({
      stub: '#!/bin/bash\necho "boom" >&2\nexit 3\n',
    });
    expect(status).toBe('3');
    expect(body).toContain('[ERROR: Consult failed with exit code 3]');
  });

  test('exit 2 (seat unavailable) is recorded as 2, distinct from a plain failure', () => {
    const { status, body } = driveRunConsult({
      stub: '#!/bin/bash\nexit 2\n',
    });
    expect(status).toBe('2');
    expect(body).toContain('[SKIPPED:');
  });

  test('a healthy consult records 0', () => {
    const { status, body } = driveRunConsult({
      stub: `#!/bin/bash\nprintf '%s\\n\\nreal body\\n\\n%s\\n' '${START}' '${END}'\n`,
    });
    expect(status).toBe('0');
    expect(body.trim()).toBe('real body');
  });

  test('an empty captured body overwrites the initial 0 with 1', () => {
    const { status, body } = driveRunConsult({
      stub: `#!/bin/bash\nprintf '%s\\n\\n\\n%s\\n' '${START}' '${END}'\n`,
    });
    expect(status).toBe('1');
    expect(body).toContain('[ERROR: Empty response');
  });

  test('an absent sidecar reads as failure (1), never a phantom success', () => {
    const { status } = driveRunConsult({
      stub: `#!/bin/bash\nprintf '%s\\n\\nreal body\\n\\n%s\\n' '${START}' '${END}'\n`,
      readLabel: 'label-that-never-ran',
    });
    expect(status).toBe('1');
  });
});

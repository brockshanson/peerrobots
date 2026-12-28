import fs from 'fs';
import os from 'os';
import path from 'path';
import { spawnSync } from 'child_process';

const script = path.join(process.cwd(), 'tools/release/vulncheck.sh');
const roots = [];
const put = (p, text, mode) => { fs.mkdirSync(path.dirname(p), { recursive: true }); fs.writeFileSync(p, text, mode ? { mode } : undefined); };

const FAKE_GOVULNCHECK = `#!/usr/bin/env bash
if [ "$1" = -version ]; then echo "Scanner: govulncheck@v1.1.4"; exit 0; fi
echo '{"finding":{"osv":"GO-2099-0001","fixed_version":"v9.9.9","trace":[{"function":"Vulnerable"}]}}'
exit "\${FAKE_VULN_RC:-3}"
`;

function fixture() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'vulncheck-test-')); roots.push(root);
  put(path.join(root, 'gopath', 'bin', 'govulncheck'), FAKE_GOVULNCHECK, 0o755);
  put(path.join(root, 'bin', 'go'), `#!/usr/bin/env bash\n[ "$*" = "env GOPATH" ] && { echo '${path.join(root, 'gopath')}'; exit 0; }\nexit 99\n`, 0o755);
  put(path.join(root, 'db', 'index', 'db.json'), '{"modified":"2026-12-01T00:00:00Z"}\n');
  const dist = path.join(root, 'dist');
  fs.mkdirSync(dist);
  const run = (args, extra = {}) => spawnSync('bash', [script, '--db', path.join(root, 'db'), '--out', path.join(root, 'out'), ...args],
    { encoding: 'utf8', env: { ...process.env, PATH: `${path.join(root, 'bin')}:${process.env.PATH}`, ...extra } });
  return { root, dist, run };
}
afterEach(() => roots.splice(0).forEach(p => fs.rmSync(p, { recursive: true, force: true })));

test('a reported vulnerability is a triage result, not a failed scan', () => {
  const f = fixture();
  const r = f.run([]);
  expect({ status: r.status, stderr: r.stderr }).toEqual({ status: 0, stderr: '' });
  expect(r.stdout).toContain('GO-2099-0001');
  expect(r.stdout).toContain('called from');
});

test('any other govulncheck failure stops the run', () => {
  const f = fixture();
  const r = f.run([], { FAKE_VULN_RC: '1' });
  expect(r.status).toBe(2);
  expect(r.stderr).toContain('govulncheck exited 1');
});

test('a --dist with no release archives is a setup error, not a silent source-only scan', () => {
  const f = fixture();
  const empty = f.run(['--dist', f.dist]);
  expect(empty.status).toBe(2);
  expect(empty.stderr).toContain('nothing was scanned in binary mode');
  const missing = f.run(['--dist', path.join(f.root, 'absent')]);
  expect(missing.status).toBe(2);
  expect(missing.stderr).toContain('is not a directory');
});

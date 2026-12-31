import fs from 'fs';
import os from 'os';
import path from 'path';
import crypto from 'crypto';
import { spawnSync } from 'child_process';
const roots = [];
afterEach(() => roots.splice(0).forEach(p => fs.rmSync(p, { recursive: true, force: true })));
const underTerminal = 'import os,pty,sys\nsys.exit(os.waitstatus_to_exitcode(pty.spawn(sys.argv[1:])))\n';
function install({ terminal, env = {} }) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'install-offer-')); roots.push(root);
  const script = '#!/bin/sh\necho "RAN $0 $*"\nexit 1\n';
  for (const name of ['peer', 'peer-setup']) fs.writeFileSync(path.join(root, name), script, { mode: 0o755 });
  const name = `peer_v9.8.7_${process.platform === 'darwin' ? 'darwin' : 'linux'}_${process.arch === 'arm64' ? 'arm64' : 'amd64'}.tar.gz`;
  expect(spawnSync('tar', ['-czf', path.join(root, name), '-C', root, 'peer', 'peer-setup']).status).toBe(0);
  fs.writeFileSync(path.join(root, 'SHA256SUMS'), `${crypto.createHash('sha256').update(fs.readFileSync(path.join(root, name))).digest('hex')}  ${name}\n`);
  const command = ['bash', path.join(process.cwd(), 'tools/release/install.sh'), 'v9.8.7', root];
  const dest = path.join(root, 'bin');
  const [program, ...args] = terminal ? ['python3', '-c', underTerminal, ...command] : command;
  const { PEER_SETUP: _, CI: __, ...clean } = process.env;
  const r = spawnSync(program, args, { encoding: 'utf8', input: '', env: { ...clean, BINDIR: dest, ...env } });
  return { status: r.status, out: r.stdout.replace(/\r/g, ''), setup: path.join(dest, 'peer-setup') };
}
test('install.sh offers setup in a terminal, and a setup that fails does not fail the install', () => {
  const r = install({ terminal: true });
  expect(r.out).toContain(`RAN ${r.setup} guide --after-install`);
  expect(r.status).toBe(0);
});
test('install.sh runs nothing it installed without a terminal, and says how to set up later', () => {
  const r = install({ terminal: false });
  expect(r.out).not.toContain('RAN');
  expect(r.out).toContain(`run this in a terminal:\n  ${r.setup}\n`);
  expect(r.status).toBe(0);
});
test('PEER_SETUP=no turns the offer off', () => {
  const r = install({ terminal: true, env: { PEER_SETUP: 'no' } });
  expect(r.out).not.toContain('RAN');
  expect(r.out).toContain(r.setup);
  expect(r.status).toBe(0);
});
test('install.sh asks nothing on a build machine', () => {
  const r = install({ terminal: true, env: { CI: 'true' } });
  expect(r.out).not.toContain('RAN');
  expect(r.status).toBe(0);
});

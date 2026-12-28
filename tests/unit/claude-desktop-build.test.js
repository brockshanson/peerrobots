import { describe, expect, test, afterEach } from '@jest/globals';
import { spawnSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { resolveMcpbBin, mcpbTestOrSkip } from '../fixtures/mcpb-bin.js';


// Assembled from parts so this file never spells a cut-time marker itself
// (the public snapshot refuses any tree that still contains one).
const REMOTE_URL_MARKER = ['PUBLIC', 'REMOTE', 'URL'].join('-');
const repoRoot = path.resolve(process.cwd());
const bundleDir = path.join(repoRoot, 'integrations', 'claude-desktop');
const realManifest = JSON.parse(fs.readFileSync(path.join(bundleDir, 'manifest.json'), 'utf8'));
const OWNER_MARKER = ['OWNER', 'ACCEPT: copyright holder name, to be signed before the first real snapshot'].join('-');
const unsignedManifest = () => {
  const m = JSON.parse(JSON.stringify(realManifest));
  m.author = { ...(m.author || {}), name: OWNER_MARKER };
  m.repository = { ...(m.repository || {}), url: REMOTE_URL_MARKER };
  return m;
};

const mcpbBin = resolveMcpbBin(repoRoot);
const mcpbTest = mcpbTestOrSkip(test, mcpbBin);

const roots = [];
afterEach(() => roots.splice(0).forEach((p) => fs.rmSync(p, { recursive: true, force: true })));

function fixture(manifestPatch = (m) => m) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'desktop-build-'));
  roots.push(root);
  const bundle = path.join(root, 'integrations', 'claude-desktop');
  fs.mkdirSync(path.join(bundle, 'server'), { recursive: true });
  fs.copyFileSync(path.join(bundleDir, 'build.sh'), path.join(bundle, 'build.sh'));
  fs.chmodSync(path.join(bundle, 'build.sh'), 0o755);
  fs.copyFileSync(path.join(bundleDir, 'server', 'launch.mjs'), path.join(bundle, 'server', 'launch.mjs'));
  fs.writeFileSync(path.join(root, 'LICENSE'), 'MIT License fixture\n');
  const manifest = manifestPatch(unsignedManifest());
  fs.writeFileSync(path.join(bundle, 'manifest.json'), JSON.stringify(manifest, null, 2) + '\n');
  const out = path.join(root, 'out');
  const env = mcpbBin ? { ...process.env, PEER_MCPB_BIN: mcpbBin } : process.env;
  const run = (...args) => spawnSync('bash', [path.join(bundle, 'build.sh'), ...args], { encoding: 'utf8', env });
  return { root, bundle, out, run, manifestPath: path.join(bundle, 'manifest.json') };
}

describe('Claude Desktop build.sh placeholder gate', () => {
  test('refuses to pack while author.name and repository.url are unsigned placeholders', () => {
    const f = fixture(); // the fixture starts with both placeholders unsigned
    const r = f.run('v0.37.0', f.out);
    expect(r.status).not.toBe(0);
    expect(r.stderr).toMatch(/author\.name/);
    expect(r.stderr).toMatch(/repository\.url/);
    expect(r.stderr).toMatch(/stamped public snapshot checkout/);
    expect(r.stderr).toMatch(/--allow-placeholders/);
    expect(fs.existsSync(path.join(f.out, 'peer.mcpb'))).toBe(false);
  }, 30000);

  test('refuses on a single remaining placeholder even once the other is signed', () => {
    const f = fixture((m) => {
      m.author = { name: 'Fixture Owner' };
      return m; // repository.url is still the remote-URL marker
    });
    const r = f.run('v0.37.0', f.out);
    expect(r.status).not.toBe(0);
    expect(r.stderr).toMatch(/repository\.url/);
    expect(r.stderr).not.toMatch(/author\.name/);
    expect(fs.existsSync(path.join(f.out, 'peer.mcpb'))).toBe(false);
  }, 30000);

  mcpbTest('packs once both are signed, with no --allow-placeholders needed', () => {
    const f = fixture((m) => {
      m.author = { name: 'Fixture Owner' };
      m.repository = { type: 'git', url: 'https://example.test/fixture-owner/peer' };
      return m;
    });
    const r = f.run('v0.37.0', f.out);
    expect({ status: r.status, stderr: r.stderr }).toEqual({ status: 0, stderr: '' });
    expect(fs.existsSync(path.join(f.out, 'peer.mcpb'))).toBe(true);
  }, 30000);

  mcpbTest('--allow-placeholders packs a rehearsal build and substitutes a fake URL in the staged copy only', () => {
    const f = fixture(); // both placeholders present
    const r = f.run('--allow-placeholders', 'v0.37.0', f.out);
    expect({ status: r.status, stderr: r.stderr }).toEqual({ status: 0, stderr: '' });
    expect(fs.existsSync(path.join(f.out, 'peer.mcpb'))).toBe(true);
    const onDisk = JSON.parse(fs.readFileSync(f.manifestPath, 'utf8'));
    expect(onDisk.repository.url).toBe(REMOTE_URL_MARKER);
    expect(onDisk.author.name).toBe(OWNER_MARKER);
    const unpackDir = path.join(f.root, 'unpack');
    const unpack = spawnSync(mcpbBin, ['unpack', path.join(f.out, 'peer.mcpb'), unpackDir], { encoding: 'utf8' });
    expect(unpack.status).toBe(0);
    const packed = JSON.parse(fs.readFileSync(path.join(unpackDir, 'manifest.json'), 'utf8'));
    expect(packed.repository.url).not.toBe(REMOTE_URL_MARKER);
    expect(packed.repository.url).toMatch(/^https:\/\//);
    expect(packed.author.name).toBe(OWNER_MARKER);
  }, 60000);

  mcpbTest('--allow-placeholders still packs when repository.url alone is signed (author.name left as-is)', () => {
    const f = fixture((m) => {
      m.repository = { type: 'git', url: 'https://example.test/fixture-owner/peer' };
      return m;
    });
    const r = f.run('--allow-placeholders', 'v0.37.0', f.out);
    expect({ status: r.status, stderr: r.stderr }).toEqual({ status: 0, stderr: '' });
  }, 30000);

  mcpbTest('stamps version and PEER_MIN_VERSION from the VERSION argument', () => {
    const f = fixture((m) => {
      m.author = { name: 'Fixture Owner' };
      m.repository = { type: 'git', url: 'https://example.test/fixture-owner/peer' };
      return m;
    });
    const r = f.run('v0.41.2', f.out);
    expect(r.status).toBe(0);
    const unpackDir = path.join(f.root, 'unpack');
    const unpack = spawnSync(mcpbBin, ['unpack', path.join(f.out, 'peer.mcpb'), unpackDir], { encoding: 'utf8' });
    expect(unpack.status).toBe(0);
    const packed = JSON.parse(fs.readFileSync(path.join(unpackDir, 'manifest.json'), 'utf8'));
    expect(packed.version).toBe('0.41.2');
    expect(packed.server.mcp_config.env.PEER_MIN_VERSION).toBe('0.41.2');
  }, 60000);

  mcpbTest('build.sh calls the local mcpb binary named by PEER_MCPB_BIN rather than falling back to npx', () => {
    const f = fixture((m) => {
      m.author = { name: 'Fixture Owner' };
      m.repository = { type: 'git', url: 'https://example.test/fixture-owner/peer' };
      return m;
    });
    const sentinel = path.join(f.root, 'wrapper-called');
    const wrapper = path.join(f.root, 'mcpb-wrapper.sh');
    fs.writeFileSync(wrapper, `#!/bin/sh\ntouch '${sentinel}'\nexec '${mcpbBin}' "$@"\n`, { mode: 0o755 });
    const r = spawnSync('bash', [path.join(f.bundle, 'build.sh'), 'v0.50.0', f.out], {
      encoding: 'utf8',
      env: { ...process.env, PEER_MCPB_BIN: wrapper },
    });
    expect({ status: r.status, stderr: r.stderr }).toEqual({ status: 0, stderr: '' });
    expect(fs.existsSync(sentinel)).toBe(true);
    expect(fs.existsSync(path.join(f.out, 'peer.mcpb'))).toBe(true);
  }, 30000);
});

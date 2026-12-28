import fs from 'fs';
import os from 'os';
import path from 'path';
import { spawnSync } from 'child_process';
import crypto from 'crypto';
import { resolveMcpbBin, mcpbTestOrSkip } from '../fixtures/mcpb-bin.js';
const repo = process.cwd();
const roots = [];
const peerMark = 'github.com/peerrobots/peerrobots/cmd/peer';
const run = (command, args, opts = {}) => spawnSync(command, args, { encoding: 'utf8', ...opts });
const put = (p, text, mode) => { fs.mkdirSync(path.dirname(p), { recursive: true }); fs.writeFileSync(p, text, mode ? { mode } : undefined); };
const mcpbBin = resolveMcpbBin(repo);
const mcpbTest = mcpbTestOrSkip(test, mcpbBin);
function fixture() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'g2-test-')); roots.push(root);
  const src = path.join(root, 'src'); fs.mkdirSync(src);
  put(path.join(src, 'tools/release/package.py'), fs.readFileSync(path.join(repo, 'tools/release/package.py')));
  for (const name of ['install.sh', 'install.ps1']) {
    put(path.join(src, 'tools/release', name), fs.readFileSync(path.join(repo, 'tools/release', name)));
  }
  put(path.join(src, 'tracked'), 'source');
  for (const rel of ['build.sh', 'manifest.json', 'server/launch.mjs']) {
    put(path.join(src, 'integrations/claude-desktop', rel), fs.readFileSync(path.join(repo, 'integrations/claude-desktop', rel)));
  }
  fs.chmodSync(path.join(src, 'integrations/claude-desktop/build.sh'), 0o755);
  put(path.join(src, 'LICENSE'), 'MIT License fixture\n');
  const git = (...args) => { const r = run('git', ['-C', src, ...args]); if (r.status) throw new Error(r.stderr); return r.stdout.trim(); };
  git('init', '-q'); git('add', '.'); git('-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.test', 'commit', '-qm', 'fixture'); git('tag', 'v9.8.7');
  const bin = path.join(root, 'bin');
  put(path.join(bin, 'go'), `#!/usr/bin/env bash
set -eu
printf '%s/%s %s\\n' "$GOOS" "$GOARCH" "$*" >> "$BUILD_LOG"
if [ "\${CHANGE_SOURCE:-}" = 1 ]; then printf changed > "$ORIGINAL/tracked"; fi
while [ "$1" != -o ]; do shift; done
printf '%s/%s\\n' "$GOOS" "$GOARCH" > "$2"
`, 0o755);
  const signingKey = path.join(root, 'signing_key');
  const keygen = run('ssh-keygen', ['-q', '-t', 'ed25519', '-N', '', '-C', 'g2-throwaway', '-f', signingKey]);
  if (keygen.status) throw new Error(keygen.stderr);
  const env = { ...process.env, PATH: `${bin}:${process.env.PATH}`, BUILD_LOG: path.join(root, 'build.log'), ORIGINAL: src, SIGNING_KEY: signingKey, ...(mcpbBin ? { PEER_MCPB_BIN: mcpbBin } : {}) };
  const out = path.join(root, 'dist');
  const pack = (extra = {}) => run('python3', [path.join(src, 'tools/release/package.py'), '--tag', 'v9.8.7', '--product', 'renamed', '--out', out, '--allow-placeholders'], { env: { ...env, ...extra } });
  return { root, src, git, env, out, pack };
}
function installerFixture() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'g2-install-')); roots.push(root);
  const artifacts = path.join(root, 'artifacts'); const files = path.join(root, 'files'); fs.mkdirSync(artifacts); fs.mkdirSync(files);
  for (const name of ['peer', 'peer-setup']) put(path.join(files, name), '#!/bin/sh\necho MUST-NOT-EXECUTE\n', 0o755);
  const goos = process.platform === 'darwin' ? 'darwin' : 'linux';
  const arch = process.arch === 'arm64' ? 'arm64' : 'amd64';
  const name = `peer_v9.8.7_${goos}_${arch}.tar.gz`; const artifact = path.join(artifacts, name);
  expect(run('tar', ['-czf', artifact, '-C', files, 'peer', 'peer-setup']).status).toBe(0);
  const hash = crypto.createHash('sha256').update(fs.readFileSync(artifact)).digest('hex');
  put(path.join(artifacts, 'SHA256SUMS'), `${hash}  ${name}\n`);
  const dest = path.join(root, 'absolute bin');
  const install = () => run('bash', [path.join(repo, 'tools/release/install.sh'), 'v9.8.7', artifacts], { env: { ...process.env, BINDIR: dest } });
  return { root, artifact, artifacts, dest, install };
}
afterEach(() => roots.splice(0).forEach(p => fs.rmSync(p, { recursive: true, force: true })));
mcpbTest('G2 package matrix uses one product and clean exact stamps with matching artifact checksums', () => {
  const f = fixture(); const r = f.pack(); expect({ status: r.status, stderr: r.stderr }).toEqual({ status: 0, stderr: '' });
  expect(fs.readdirSync(f.out).sort()).toEqual(['SHA256SUMS', 'SHA256SUMS.sig', 'SOURCE.json', 'install.sh', 'install.ps1', 'peer.mcpb', ...['darwin_arm64.tar.gz', 'darwin_amd64.tar.gz', 'linux_amd64.tar.gz', 'linux_arm64.tar.gz', 'windows_amd64.zip', 'windows_arm64.zip'].map(s => `renamed_v9.8.7_${s}`)].sort());
  const lines = fs.readFileSync(f.env.BUILD_LOG, 'utf8').trim().split('\n'); expect(lines).toHaveLength(12);
  for (const line of lines) { expect(line).toContain('.Version=v9.8.7'); expect(line).toContain(`.Commit=${f.git('rev-parse', 'HEAD')}`); expect(line).toContain('.Dirty=false'); }
  for (const line of fs.readFileSync(path.join(f.out, 'SHA256SUMS'), 'utf8').trim().split('\n')) { const [hash, name] = line.split('  '); expect(crypto.createHash('sha256').update(fs.readFileSync(path.join(f.out, name))).digest('hex')).toBe(hash); }
});
test('a packaged install.sh names its own release and is covered by SHA256SUMS', () => {
  const f = fixture();
  const r = run('python3', [path.join(f.src, 'tools/release/package.py'), '--tag', 'v9.8.7', '--out', f.out, '--binaries-only'], { env: f.env });
  expect({ status: r.status, stderr: r.stderr }).toEqual({ status: 0, stderr: '' });
  const packaged = fs.readFileSync(path.join(f.out, 'install.sh'), 'utf8');
  const source = fs.readFileSync(path.join(repo, 'tools/release/install.sh'), 'utf8');
  expect(packaged).toBe(source.replace('\nrelease_version=\n', '\nrelease_version=v9.8.7\n')); expect(packaged).not.toBe(source);
  expect(fs.readFileSync(path.join(f.out, 'SHA256SUMS'), 'utf8')).toContain(`${crypto.createHash('sha256').update(packaged).digest('hex')}  install.sh\n`);
});
test('a reader can rebuild the archives without a signing key, and the result is not marked as a release', () => {
  const f = fixture(); const pack = (key, ...more) => run('python3', [path.join(f.src, 'tools/release/package.py'), '--tag', 'v9.8.7', '--out', f.out, ...more], { env: { ...f.env, SIGNING_KEY: key } });
  const sums = () => fs.readFileSync(path.join(f.out, 'SHA256SUMS'), 'utf8').split('\n').filter(line => /\.(tar\.gz|zip)$/.test(line));
  const marks = () => { const { release, unsigned } = JSON.parse(fs.readFileSync(path.join(f.out, 'SOURCE.json'), 'utf8')); return { release, unsigned }; };
  const refused = pack(''); expect(refused.status).toBe(2); expect(refused.stderr).toContain('SIGNING_KEY is required'); expect(fs.existsSync(f.out)).toBe(false);
  const plain = pack('', '--binaries-only'); expect({ status: plain.status, stderr: plain.stderr }).toEqual({ status: 0, stderr: '' });
  expect(plain.stdout).toContain('Unsigned rebuild, not a release'); expect(fs.existsSync(path.join(f.out, 'SHA256SUMS.sig'))).toBe(false); expect(marks()).toEqual({ release: false, unsigned: true });
  const rebuilt = sums(); expect(rebuilt).toHaveLength(6); fs.rmSync(f.out, { recursive: true });
  expect(pack(f.env.SIGNING_KEY, '--binaries-only').status).toBe(0); expect(fs.existsSync(path.join(f.out, 'SHA256SUMS.sig'))).toBe(true); expect(marks()).toEqual({ release: true, unsigned: false }); expect(sums()).toEqual(rebuilt);
});
test('G2 custody refuses dirty hidden or moved source before publication', () => {
  for (const kind of ['dirty', 'untracked', 'hidden', 'head', 'during']) {
    const f = fixture();
    if (kind === 'dirty') put(path.join(f.src, 'tracked'), 'changed');
    if (kind === 'untracked') put(path.join(f.src, 'new'), 'changed');
    if (kind === 'hidden') f.git('update-index', '--assume-unchanged', 'tracked');
    if (kind === 'head') { put(path.join(f.src, 'tracked'), 'next'); f.git('add', '.'); f.git('-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.test', 'commit', '-qm', 'next'); }
    const r = f.pack(kind === 'during' ? { CHANGE_SOURCE: '1' } : {});
    expect(r.status).not.toBe(0); expect(fs.existsSync(f.out)).toBe(false);
    if (kind !== 'during') expect(fs.existsSync(f.env.BUILD_LOG)).toBe(false);
  }
});
test('G2 installer refuses corrupt checksums before destination writes or execution', () => {
  const f = installerFixture(); fs.appendFileSync(f.artifact, 'corrupt'); const r = f.install();
  expect(r.status).not.toBe(0); expect(r.stderr).toContain('checksum mismatch'); expect(fs.existsSync(f.dest)).toBe(false); expect(r.stdout).not.toContain('MUST-NOT-EXECUTE');
});
test('G2 verified installer installs only the pair and prints the absolute GUI command without execution', () => {
  const f = installerFixture(); const r = f.install(); expect(r.status).toBe(0);
  expect(fs.readdirSync(f.dest).sort()).toEqual(['peer', 'peer-setup']);
  expect(r.stdout).toContain(`absolute MCP command in GUI config: ${f.dest}/peer`); expect(r.stdout).not.toContain('MUST-NOT-EXECUTE');
  for (const name of ['peer', 'peer-setup']) put(path.join(f.dest, name), `previous ${name} ${peerMark}`, 0o755);
  expect(f.install().status).toBe(0);
  for (const name of ['peer', 'peer-setup']) expect(fs.readFileSync(path.join(f.dest, `${name}.prev`), 'utf8')).toBe(`previous ${name} ${peerMark}`);
  const bad = installerFixture(); fs.unlinkSync(path.join(bad.root, 'files/peer')); fs.symlinkSync('/tmp/g2-must-not-write', path.join(bad.root, 'files/peer'));
  expect(run('tar', ['-czf', bad.artifact, '-C', path.join(bad.root, 'files'), 'peer', 'peer-setup']).status).toBe(0);
  put(path.join(bad.artifacts, 'SHA256SUMS'), `${crypto.createHash('sha256').update(fs.readFileSync(bad.artifact)).digest('hex')}  ${path.basename(bad.artifact)}\n`);
  expect(bad.install().status).not.toBe(0); expect(fs.existsSync(bad.dest)).toBe(false);
});
test('install.sh refuses to replace a program or backup that is not peer, however often it runs', () => {
  for (const taken of ['peer', 'peer.prev', 'peer-setup', 'peer-setup.prev']) {
    const f = installerFixture(); put(path.join(f.dest, taken), 'another program', 0o755);
    for (let i = 0; i < 2; i++) {
      const r = f.install(); expect(r.status).toBe(1); expect(r.stderr).toContain(path.join(f.dest, taken)); expect(r.stderr).toContain('Nothing was installed');
      expect(fs.readdirSync(f.dest)).toEqual([taken]); expect(fs.readFileSync(path.join(f.dest, taken), 'utf8')).toBe('another program');
    }
  }
});
test('install.ps1 checks every existing file is peer before it removes a backup', () => {
  const script = fs.readFileSync(path.join(repo, 'tools/release/install.ps1'), 'utf8');
  const check = script.indexOf('if (-not (Test-PeerProgram -Path $path))');
  expect(check).toBeGreaterThan(-1); expect(script.indexOf('Remove-Item -LiteralPath $previous')).toBeGreaterThan(check);
  expect(script).toContain(`Contains('${peerMark}')`);
});
test('a real build carries the mark the installers look for', () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'g2-mark-')); roots.push(root);
  for (const name of ['peer', 'peer-setup']) {
    const out = path.join(root, name);
    expect(run('go', ['build', '-trimpath', '-ldflags', '-s -w', '-o', out, `./cmd/${name}`], { cwd: repo }).status).toBe(0);
    expect(fs.readFileSync(out).includes(peerMark)).toBe(true);
  }
}, 300000);
function signRelease(f, { namespace = 'peerrobots-release', signFile } = {}) {
  const key = path.join(f.root, 'release_key');
  expect(run('ssh-keygen', ['-q', '-t', 'ed25519', '-N', '', '-C', 'release-fixture', '-f', key]).status).toBe(0);
  const target = signFile || path.join(f.artifacts, 'SHA256SUMS');
  const signed = run('ssh-keygen', ['-Y', 'sign', '-f', key, '-n', namespace, target]);
  expect(signed.status).toBe(0);
  fs.copyFileSync(`${target}.sig`, path.join(f.artifacts, 'SHA256SUMS.sig'));
  const signers = path.join(f.root, 'tag', 'allowed_signers');
  put(signers, `release@peerrobots namespaces="peerrobots-release" ${fs.readFileSync(`${key}.pub`, 'utf8').split(' ').slice(0, 2).join(' ')}\n`);
  return signers;
}
const installWith = (f, env) => run('bash', [path.join(repo, 'tools/release/install.sh'), 'v9.8.7', f.artifacts], { env: { ...process.env, BINDIR: f.dest, ...env } });
test('install.sh verifies the SHA256SUMS signature against the tag signers before installing', () => {
  const f = installerFixture(); const signers = signRelease(f);
  const r = installWith(f, { PEER_ALLOWED_SIGNERS: signers });
  expect({ status: r.status, stderr: r.stderr }).toEqual({ status: 0, stderr: 'install: SHA256SUMS signature verified (release@peerrobots)\n' });
  expect(fs.readdirSync(f.dest).sort()).toEqual(['peer', 'peer-setup']);
});
test('install.sh refuses a signature over other content, in another namespace, or by another key', () => {
  const other = (f) => { const p = path.join(f.root, 'other'); put(p, 'not the checksums\n'); return p; };
  const cases = [
    (f) => signRelease(f, { signFile: other(f) }),
    (f) => signRelease(f, { namespace: 'git' }),
    (f) => { signRelease(f); const g = installerFixture(); return signRelease(g); },
  ];
  for (const make of cases) {
    const f = installerFixture(); const signers = make(f);
    const r = installWith(f, { PEER_ALLOWED_SIGNERS: signers });
    expect(r.status).not.toBe(0); expect(r.stderr).toContain('signature does not verify'); expect(fs.existsSync(f.dest)).toBe(false);
  }
  const missing = installerFixture(); const signers = signRelease(missing); fs.unlinkSync(path.join(missing.artifacts, 'SHA256SUMS.sig'));
  const r = installWith(missing, { PEER_ALLOWED_SIGNERS: signers });
  expect(r.status).not.toBe(0); expect(r.stderr).toContain('cannot read SHA256SUMS.sig'); expect(fs.existsSync(missing.dest)).toBe(false);
});
test('install.sh says the signature went unchecked without ssh-keygen or signers, and still checks the checksum', () => {
  const f = installerFixture(); const signers = signRelease(f);
  const bin = path.join(f.root, 'nokeygen');
  for (const tool of ['bash', 'mktemp', 'rm', 'cp', 'awk', 'sha256sum', 'shasum', 'tar', 'sort', 'mkdir', 'install', 'mv', 'uname', 'curl', 'gzip', 'env', 'cat']) {
    const found = run('bash', ['-c', `command -v ${tool}`]).stdout.trim();
    if (found) { fs.mkdirSync(bin, { recursive: true }); fs.symlinkSync(found, path.join(bin, tool)); }
  }
  const r = installWith(f, { PATH: bin, PEER_ALLOWED_SIGNERS: signers });
  expect(r.status).toBe(0); expect(r.stderr).toContain('signature not checked: ssh-keygen not found');
  const plain = installerFixture(); const p = installWith(plain, { PEER_ALLOWED_SIGNERS: '' });
  expect(p.status).toBe(0); expect(p.stderr).toContain('signature not checked: no allowed_signers given');
  const corrupt = installerFixture(); fs.appendFileSync(corrupt.artifact, 'corrupt');
  const c = installWith(corrupt, { PATH: bin }); expect(c.status).not.toBe(0); expect(c.stderr).toContain('checksum mismatch');
});
function fakeCurl(f, signers) {
  const bin = path.join(f.root, 'curlbin'); const log = path.join(f.root, 'curl.log');
  put(path.join(bin, 'curl'), `#!/usr/bin/env bash
url= out=
while [ "$#" -gt 0 ]; do case "$1" in -o) out=$2; shift ;; https://*) url=$1 ;; esac; shift; done
printf '%s\\n' "$url" >> ${JSON.stringify(log)}
case "$url" in
  https://github.com/owner/repo/releases/download/v9.8.[67]/*|https://github.com/brockshanson/peerrobots/releases/download/v9.8.7/*) src=${JSON.stringify(f.artifacts)}/\${url##*/} ;;
  https://example.invalid/peer/*) src=${JSON.stringify(f.artifacts)}/\${url##*/} ;;
  https://raw.githubusercontent.com/owner/repo/refs/tags/v9.8.7/allowed_signers|https://raw.githubusercontent.com/brockshanson/peerrobots/refs/tags/v9.8.7/allowed_signers) src=${JSON.stringify(signers || '/nonexistent')} ;;
  *) exit 22 ;;
esac
[ -f "$src" ] || exit 22
cp "$src" "$out"
`, 0o755);
  return { env: { PATH: `${bin}:${process.env.PATH}`, PEER_ALLOWED_SIGNERS: '' }, log };
}
const stampedInstaller = (f, version = 'v9.8.7') => {
  const p = path.join(f.root, 'install.sh');
  put(p, fs.readFileSync(path.join(repo, 'tools/release/install.sh'), 'utf8').replace(/^release_version=$/m, `release_version=${version}`));
  return p;
};
test('install.sh with no arguments installs the release it was packaged with', () => {
  const f = installerFixture(); const signers = signRelease(f); const c = fakeCurl(f, signers);
  const r = run('bash', [stampedInstaller(f)], { env: { ...process.env, BINDIR: f.dest, ...c.env } });
  expect({ status: r.status, stderr: r.stderr }).toEqual({ status: 0, stderr: 'install: SHA256SUMS signature verified (release@peerrobots)\n' });
  expect(fs.readFileSync(c.log, 'utf8').trim().split('\n')[0]).toBe('https://github.com/brockshanson/peerrobots/releases/download/v9.8.7/SHA256SUMS');
  expect(fs.readdirSync(f.dest).sort()).toEqual(['peer', 'peer-setup']);
  const plain = installerFixture();
  const bare = run('bash', [path.join(repo, 'tools/release/install.sh')], { env: { ...process.env, BINDIR: plain.dest, ...fakeCurl(plain).env } });
  expect(bare.status).toBe(1); expect(bare.stderr).toContain('this copy names no release; usage: bash install.sh');
  const one = run('bash', [stampedInstaller(plain), 'v9.8.7'], { env: { ...process.env, BINDIR: plain.dest, ...fakeCurl(plain).env } });
  expect(one.status).toBe(1); expect(one.stderr).toContain('usage: bash install.sh'); expect(fs.existsSync(plain.dest)).toBe(false);
});
const installFrom = (f, base, env) => run('bash', [path.join(repo, 'tools/release/install.sh'), 'v9.8.7', base], { env: { ...process.env, BINDIR: f.dest, ...env } });
test('install.sh fetches allowed_signers from the release tag on GitHub and verifies against it', () => {
  const f = installerFixture(); const signers = signRelease(f); const c = fakeCurl(f, signers);
  const r = installFrom(f, 'https://github.com/owner/repo/releases/download/v9.8.7', c.env);
  expect({ status: r.status, stderr: r.stderr }).toEqual({ status: 0, stderr: 'install: SHA256SUMS signature verified (release@peerrobots)\n' });
  expect(fs.readFileSync(c.log, 'utf8')).toContain('https://raw.githubusercontent.com/owner/repo/refs/tags/v9.8.7/allowed_signers\n');
  const wrong = installerFixture(); signRelease(wrong); const w = installFrom(wrong, 'https://github.com/owner/repo/releases/download/v9.8.7', fakeCurl(wrong, signRelease(installerFixture())).env);
  expect(w.status).not.toBe(0); expect(w.stderr).toContain('signature does not verify'); expect(fs.existsSync(wrong.dest)).toBe(false);
});
test('install.sh refuses an HTTPS release whose signers it cannot fetch or locate, or whose URL tag differs', () => {
  const cases = [
    ['https://github.com/owner/repo/releases/download/v9.8.7', null, 'cannot download allowed_signers from the release tag'],
    ['https://github.com/owner/repo/releases/download/v9.8.6', 'signed', 'release URL tag does not match VERSION'],
    ['https://example.invalid/peer', 'signed', 'cannot find allowed_signers for this release URL'],
  ];
  for (const [base, signed, message] of cases) {
    const f = installerFixture(); const signers = signed ? signRelease(f) : null;
    const c = fakeCurl(f, signers);
    const r = installFrom(f, base, c.env);
    expect(r.status).not.toBe(0); expect(r.stderr).toContain(message); expect(fs.existsSync(f.dest)).toBe(false);
  }
});
test('G2 Windows entrypoint checks selected archive hash before extraction and installation', () => {
  const script = fs.readFileSync(path.join(repo, 'tools/release/install.ps1'), 'utf8');
  expect(script).toContain('windows_amd64.zip'); expect(script).toContain('$lines.Count -ne 1'); expect(script).toContain('.Hash.ToLowerInvariant() -cne $expected');
  expect(script.indexOf('Get-FileHash')).toBeLessThan(script.indexOf('ExtractToDirectory'));
  expect(script.indexOf('Get-FileHash')).toBeLessThan(script.indexOf('New-Item -ItemType Directory -Force -Path $Destination'));
  expect(script).toContain('absolute MCP command in GUI config:');
});
test('G2 Windows redirects stay bounded and HTTPS-only before following Location', () => {
  const script = fs.readFileSync(path.join(repo, 'tools/release/install.ps1'), 'utf8');
  const schemeCheck = script.indexOf("if ($next.Scheme -cne 'https')");
  const follow = script.indexOf('$current = $next');
  expect(script).toContain('$handler.AllowAutoRedirect = $false');
  expect(script).toContain('$MaximumRedirects = 5');
  expect(schemeCheck).toBeGreaterThan(-1); expect(follow).toBeGreaterThan(schemeCheck);
});
test('G2 Windows HTTPS enables TLS 1.2 on Desktop and times out response bodies', () => {
  const script = fs.readFileSync(path.join(repo, 'tools/release/install.ps1'), 'utf8');
  expect(script).toContain("$PSVersionTable.PSEdition -eq 'Desktop'");
  expect(script).toContain('[Net.SecurityProtocolType]::Tls12');
  expect(script).toContain('[Threading.CancellationTokenSource]::new([TimeSpan]::FromMinutes(5))');
  expect(script).toContain('$inputStream.CopyToAsync($outputStream, 81920, $cancellation.Token)');
});
test('G2 Windows rollback is finally-guarded so interruption cannot bypass restoration', () => {
  const script = fs.readFileSync(path.join(repo, 'tools/release/install.ps1'), 'utf8');
  const transaction = script.indexOf('$backedUp = @()');
  const finallyGuard = script.indexOf('if (-not $committed)', transaction);
  const restore = script.indexOf('Move-Item -LiteralPath $previous -Destination $target', transaction);
  expect(script.indexOf('$committed = $false', transaction)).toBeGreaterThan(transaction);
  expect(script.indexOf('$committed = $true', transaction)).toBeGreaterThan(transaction);
  expect(finallyGuard).toBeGreaterThan(transaction); expect(restore).toBeGreaterThan(finallyGuard);
});
test('G2 Windows tracks a replacement before copy can leave a partial destination', () => {
  const script = fs.readFileSync(path.join(repo, 'tools/release/install.ps1'), 'utf8');
  const transaction = script.indexOf('$backedUp = @()');
  const tracked = script.indexOf('$installed += $name', transaction);
  const copy = script.indexOf('Copy-Item -LiteralPath (Join-Path $unpack $name) -Destination $target', transaction);
  expect(tracked).toBeGreaterThan(transaction); expect(copy).toBeGreaterThan(tracked);
});
test('G2 Windows verifies native exit status before accepting release fields', () => {
  const script = fs.readFileSync(path.join(repo, 'tools/release/install.ps1'), 'utf8');
  const transaction = script.indexOf('$backedUp = @()');
  const exitCheck = script.indexOf('if ($LASTEXITCODE -ne 0)', transaction);
  const versionCheck = script.indexOf('$report.version -cne $Version', transaction);
  expect(exitCheck).toBeGreaterThan(transaction); expect(versionCheck).toBeGreaterThan(exitCheck);
});
test('G2 PowerShell harness refuses missing or reordered installer safety anchors', () => {
  const harness = fs.readFileSync(path.join(repo, 'tools/release/install.tests.ps1'), 'utf8');
  for (const anchor of ['$rename -ge 0', '$copy -gt $rename', '$track -ge 0', '$copy -gt $track', '$schemeCheck -ge 0', '$follow -gt $schemeCheck', '$exitCheck -ge 0', '$versionCheck -gt $exitCheck', '$finallyGuard -ge 0', '$restore -gt $finallyGuard']) {
    expect(harness).toContain(anchor);
  }
});
test('G2 Windows transaction renames both old executables before copying replacements', () => {
  const script = fs.readFileSync(path.join(repo, 'tools/release/install.ps1'), 'utf8');
  const rename = script.indexOf('Move-Item -LiteralPath $target -Destination $previous');
  const copy = script.indexOf('Copy-Item -LiteralPath (Join-Path $unpack $name) -Destination $target');
  expect(rename).toBeGreaterThan(-1); expect(copy).toBeGreaterThan(-1); expect(rename).toBeLessThan(copy);
  expect(script).toContain('Move-Item -LiteralPath $previous -Destination $target');
  expect(script).toContain("@(& $target '--version' '--json')");
});

mcpbTest('G2 real Go release ignores external overlay source while preserving the frozen stamp', () => {
  const f = fixture();
  put(path.join(f.src, 'go.mod'), 'module github.com/peerrobots/peerrobots\n\ngo 1.24\n');
  put(path.join(f.src, 'internal/peer/buildinfo/buildinfo.go'), 'package buildinfo\nvar Version, Commit, Dirty string\n');
  const committed = `package main
import ("fmt"; "github.com/peerrobots/peerrobots/internal/peer/buildinfo")
func main() { fmt.Printf("COMMITTED SOURCE %s %s %s\\n", buildinfo.Version, buildinfo.Commit, buildinfo.Dirty) }
`;
  for (const command of ['peer', 'peer-setup']) put(path.join(f.src, 'cmd', command, 'main.go'), committed);
  f.git('add', '.'); f.git('-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.test', 'commit', '-qm', 'tiny real Go source'); f.git('tag', '-f', 'v9.8.7');
  const replacement = path.join(f.root, 'replacement.go');
  put(replacement, 'package main\nimport "fmt"\nfunc main() { fmt.Println("EXTERNAL OVERLAY SOURCE") }\n');
  const overlay = path.join(f.root, 'overlay.json');
  put(overlay, JSON.stringify({ Replace: { 'cmd/peer/main.go': replacement, 'cmd/peer-setup/main.go': replacement } }));
  const goenv = path.join(f.root, 'goenv'); put(goenv, `GOFLAGS=-overlay=${overlay}\n`);
  const result = f.pack({ PATH: process.env.PATH, GOFLAGS: `-overlay=${overlay}`, GOENV: goenv, GOWORK: 'off', GOTOOLCHAIN: 'local', GOPROXY: 'off', GOSUMDB: 'off', GOCACHE: process.env.GOCACHE || path.join(os.tmpdir(), 'peerrobots-wave-g-gocache') });
  expect({ status: result.status, stderr: result.stderr }).toEqual({ status: 0, stderr: '' });
  const goos = process.platform === 'darwin' ? 'darwin' : 'linux'; const arch = process.arch === 'arm64' ? 'arm64' : 'amd64';
  const unpack = path.join(f.root, 'unpack'); fs.mkdirSync(unpack);
  expect(run('tar', ['-xzf', path.join(f.out, `renamed_v9.8.7_${goos}_${arch}.tar.gz`), '-C', unpack]).status).toBe(0);
  for (const name of ['renamed', 'renamed-setup']) {
    const binary = run(path.join(unpack, name), []);
    expect(binary.status).toBe(0);
    expect(binary.stdout).toBe(`COMMITTED SOURCE v9.8.7 ${f.git('rev-parse', 'HEAD')} false\n`);
  }
  expect(f.git('status', '--porcelain')).toBe('');
}, 120000);
test('a release candidate tag (vX.Y.Z-rc.N) packages and installs like a release; near-misses refuse', () => {
  const f = fixture(); f.git('tag', 'v9.8.7-rc.1');
  const plan = run('python3', [path.join(f.src, 'tools/release/package.py'), '--tag', 'v9.8.7-rc.1', '--out', f.out, '--dry-run'], { env: f.env });
  expect({ status: plan.status, stderr: plan.stderr }).toEqual({ status: 0, stderr: '' });
  expect(plan.stdout).toContain('peer_v9.8.7-rc.1_linux_amd64.tar.gz');
  for (const bad of ['v9.8.7-rc1', 'v9.8.7-rc.0', 'v9.8.7-beta.1', 'v9.8.7-rc.1-3-gabc123', 'v٩.8.7', 'v9.8.7-rc.1٢']) {
    const r = run('python3', [path.join(f.src, 'tools/release/package.py'), '--tag', bad, '--out', f.out, '--dry-run'], { env: f.env });
    expect(r.status).toBe(2); expect(r.stderr).toContain('tag is required');
  }
  const empty = path.join(f.root, 'no-artifacts'); fs.mkdirSync(empty);
  const ok = run('bash', [path.join(repo, 'tools/release/install.sh'), 'v9.8.7-rc.1', empty], { env: { ...process.env, BINDIR: path.join(f.root, 'b') } });
  expect(ok.status).not.toBe(0); expect(ok.stderr).not.toContain('invalid release version');
  for (const bad of ['v9.8.7-rc1', 'v9.8.7-rc.0', 'v9.8.7-beta.1']) {
    const r = run('bash', [path.join(repo, 'tools/release/install.sh'), bad, empty], { env: { ...process.env, BINDIR: path.join(f.root, 'b') } });
    expect(r.status).toBe(1); expect(r.stderr).toContain('invalid release version');
  }
});

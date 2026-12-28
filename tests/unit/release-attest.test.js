import fs from 'fs';
import os from 'os';
import path from 'path';
import Ajv2020 from 'ajv/dist/2020';
import addFormats from 'ajv-formats';
import { spawnSync } from 'child_process';
import crypto from 'crypto';

const repo = process.cwd();
const roots = [];
const run = (command, args, opts = {}) => spawnSync(command, args, { encoding: 'utf8', ...opts });
const put = (p, text, mode) => { fs.mkdirSync(path.dirname(p), { recursive: true }); fs.writeFileSync(p, text, mode ? { mode } : undefined); };
const sha = p => crypto.createHash('sha256').update(fs.readFileSync(p)).digest('hex');
const releaseSchema = name => JSON.parse(fs.readFileSync(path.join(repo, 'schemas', 'release', name), 'utf8'));
const releaseValidators = () => {
  const ajv = new Ajv2020({ allErrors: true, strict: true });
  addFormats(ajv);
  return {
    statement: ajv.compile(releaseSchema('in-toto-statement-v1.schema.json')),
    provenance: ajv.compile(releaseSchema('slsa-provenance-v1.schema.json')),
    spdx: ajv.compile(releaseSchema('spdx-2.3.schema.json')),
  };
};
const expectSchemaValid = (validate, value) => {
  expect(validate(value)).toBe(true);
  expect(validate.errors).toBeNull();
};
const FAKE_GO = `#!/usr/bin/env bash
set -eu
if [ "$1" = version ]; then
  read -r plat < "$3"; goos=\${FORCE_GOOS:-\${plat%/*}}; goarch=\${plat#*/}
  cmd=peer; case "$(basename "$3")" in *setup*) cmd=peer-setup ;; esac
  printf '%s: go1.24.13\\n\\tpath\\tgithub.com/peerrobots/peerrobots/cmd/%s\\n\\tmod\\tgithub.com/peerrobots/peerrobots\\t(devel)\\t\\n\\tdep\\texample.com/dep\\tv1.2.3\\th1:AAAA=\\n%b\\tbuild\\tGOOS=%s\\n\\tbuild\\tGOARCH=%s\\n' "$3" "$cmd" "\${EXTRA_DEP:-}" "$goos" "$goarch"
  exit 0
fi
while [ "$1" != -o ]; do shift; done
printf '%s/%s\\n' "$GOOS" "$GOARCH" > "$2"
`;

function fixture({ url = 'https://example.com/peer.git' } = {}) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'attest-test-')); roots.push(root);
  const src = path.join(root, 'src');
  for (const name of ['package.py', 'attest.py', 'install.sh', 'install.ps1']) {
    put(path.join(src, 'tools/release', name), fs.readFileSync(path.join(repo, 'tools/release', name)));
  }
  put(path.join(src, 'go.sum'), 'example.com/dep v1.2.3 h1:AAAA=\nexample.com/dep v1.2.3/go.mod h1:CCCC=\n');
  put(path.join(src, 'integrations/claude-desktop/manifest.json'), JSON.stringify({ repository: { type: 'git', url } }) + '\n');
  const gitEnv = { ...process.env, GIT_AUTHOR_NAME: 'Release Test', GIT_AUTHOR_EMAIL: 'release@example.invalid', GIT_COMMITTER_NAME: 'Release Test', GIT_COMMITTER_EMAIL: 'release@example.invalid', GIT_AUTHOR_DATE: '2020-01-02T03:04:05Z', GIT_COMMITTER_DATE: '2020-01-02T03:04:05Z' };
  const git = (...args) => { const r = run('git', ['-C', src, ...args], { env: gitEnv }); if (r.status) throw new Error(r.stderr); return r.stdout.trim(); };
  put(path.join(root, 'bin', 'go'), FAKE_GO, 0o755);
  const key = path.join(root, 'release_key');
  const keygen = run('ssh-keygen', ['-q', '-t', 'ed25519', '-N', '', '-C', 'release@peerrobots', '-f', key]);
  if (keygen.status !== 0) throw new Error(keygen.stderr);
  const tagKey = path.join(root, 'tag_key');
  const tagKeygen = run('ssh-keygen', ['-q', '-t', 'ed25519', '-N', '', '-C', 'fixture-tag@peerrobots', '-f', tagKey]);
  if (tagKeygen.status !== 0) throw new Error(tagKeygen.stderr);
  const allowedSigners = path.join(root, 'allowed_signers');
  const publicTagKey = fs.readFileSync(`${tagKey}.pub`, 'utf8').trim().split(' ').slice(0, 2).join(' ');
  put(allowedSigners, `fixture ${publicTagKey}\n`);
  put(path.join(src, 'allowed_signers'), `fixture ${publicTagKey}\n`);
  git('init', '-q'); git('add', '.'); git('-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.test', 'commit', '-qm', 'fixture');
  git('config', 'gpg.format', 'ssh'); git('config', 'user.signingkey', tagKey);
  git('tag', '-s', '-m', 'fixture release', 'v9.8.7');
  // package.py and attest.py both read SIGNING_KEY, as `make release` passes it.
  const env = { ...process.env, SIGNING_KEY: key, PATH: `${path.join(root, 'bin')}:${process.env.PATH}` };
  const out = path.join(root, 'dist');
  const packed = run('python3', [path.join(src, 'tools/release/package.py'), '--tag', 'v9.8.7', '--out', out, '--binaries-only'], { env });
  if (packed.status !== 0) throw new Error(packed.stderr);
  const attest = (extra = {}, flags = []) => run('python3', [path.join(src, 'tools/release/attest.py'), '--dist', out, ...flags], { env: { ...env, ...extra } });
  return { root, src, git, out, attest, key };
}
afterEach(() => roots.splice(0).forEach(p => fs.rmSync(p, { recursive: true, force: true })));

test('attest writes an SBOM and provenance that cover every release file', () => {
  const f = fixture(); const r = f.attest();
  expect({ status: r.status, stderr: r.stderr }).toEqual({ status: 0, stderr: '' });
  const files = fs.readdirSync(f.out).sort();
  expect(files).toEqual(expect.arrayContaining(['SBOM.spdx.json', 'PROVENANCE.intoto.json', 'SHA256SUMS', 'SHA256SUMS.sig', 'SOURCE.json']));
  const sums = fs.readFileSync(path.join(f.out, 'SHA256SUMS'), 'utf8').trim().split('\n').map(l => l.split('  '));
  expect(sums.map(([, n]) => n).sort()).toEqual(files.filter(n => !['SHA256SUMS', 'SHA256SUMS.sig'].includes(n)));
  for (const [hash, name] of sums) expect(sha(path.join(f.out, name))).toBe(hash);
  const prov = JSON.parse(fs.readFileSync(path.join(f.out, 'PROVENANCE.intoto.json'), 'utf8'));
  expect(prov._type).toBe('https://in-toto.io/Statement/v1');
  expect(prov.predicateType).toBe('https://slsa.dev/provenance/v1');
  expect(prov.subject.map(s => s.name).sort()).toEqual(files.filter(n => !['SHA256SUMS', 'SHA256SUMS.sig', 'PROVENANCE.intoto.json'].includes(n)));
  for (const s of prov.subject) expect(sha(path.join(f.out, s.name))).toBe(s.digest.sha256);
  expect(prov.predicate.buildDefinition.externalParameters.source).toEqual({ uri: 'git+https://example.com/peer@refs/tags/v9.8.7', digest: { gitCommit: f.git('rev-parse', 'HEAD') } });
  const tagVerification = fs.readFileSync(path.join(f.out, 'TAG-VERIFICATION.txt'), 'utf8');
  expect(tagVerification).toContain('command: git verify-tag --raw v9.8.7');
  expect(tagVerification).toContain(`commit: ${f.git('rev-parse', 'HEAD')}`);
  expect(tagVerification).toMatch(/output:\n.+signature/i);
  const sbom = JSON.parse(fs.readFileSync(path.join(f.out, 'SBOM.spdx.json'), 'utf8'));
  const validators = releaseValidators();
  expectSchemaValid(validators.statement, prov);
  expectSchemaValid(validators.provenance, prov.predicate);
  expectSchemaValid(validators.spdx, sbom);
  expect(sbom.spdxVersion).toBe('SPDX-2.3');
  expect(sbom.creationInfo.created).toBe(new Date(Number(f.git('log', '-1', '--format=%ct')) * 1000).toISOString().replace('.000Z', 'Z'));
  expect(sbom.packages.filter(p => p.primaryPackagePurpose === 'APPLICATION')).toHaveLength(12);
  expect(sbom.packages.find(p => p.name === 'example.com/dep')).toMatchObject({ versionInfo: 'v1.2.3', comment: 'go.sum h1:AAAA=' });
  expect(sbom.packages.find(p => p.name === 'stdlib').versionInfo).toBe('go1.24.13');
  const archive = sbom.packages.find(p => p.name === 'peer_v9.8.7_linux_amd64.tar.gz');
  expect(archive.checksums[0].checksumValue).toBe(sha(path.join(f.out, archive.name)));
});

test('attest refuses an unsigned release tag before writing artifacts', () => {
  const f = fixture();
  f.git('tag', '-d', 'v9.8.7'); f.git('tag', 'v9.8.7');
  const r = f.attest();
  expect(r.status).not.toBe(0);
  expect(r.stderr).toContain('tag v9.8.7 signature verification failed');
  expect(fs.existsSync(path.join(f.out, 'TAG-VERIFICATION.txt'))).toBe(false);
  expect(fs.existsSync(path.join(f.out, 'SBOM.spdx.json'))).toBe(false);
});

test('attest is byte-identical when run twice', () => {
  const f = fixture(); expect(f.attest().status).toBe(0);
  const first = Object.fromEntries(fs.readdirSync(f.out).map(n => [n, sha(path.join(f.out, n))]));
  expect(f.attest().status).toBe(0);
  const second = Object.fromEntries(fs.readdirSync(f.out).map(n => [n, sha(path.join(f.out, n))]));
  expect(second).toEqual(first);
});

test('attest refuses a release directory whose SHA256SUMS does not match', () => {
  const f = fixture(); fs.appendFileSync(path.join(f.out, 'peer_v9.8.7_linux_amd64.tar.gz'), 'tampered');
  const r = f.attest(); expect(r.status).not.toBe(0); expect(r.stderr).toContain('checksum mismatch');
  expect(fs.existsSync(path.join(f.out, 'SBOM.spdx.json'))).toBe(false);
  const g = fixture(); put(path.join(g.out, 'extra.bin'), 'unlisted');
  expect(g.attest().stderr).toContain('disagree');
});

test('attest refuses a module that is not in go.sum at the release commit', () => {
  const f = fixture(); const r = f.attest({ EXTRA_DEP: '\\tdep\\texample.com/planted\\tv0.0.1\\th1:BBBB=\\n' });
  expect(r.status).not.toBe(0); expect(r.stderr).toContain('is not in go.sum');
  expect(fs.existsSync(path.join(f.out, 'PROVENANCE.intoto.json'))).toBe(false);
});

test('attest refuses a binary built for another platform than its archive', () => {
  const f = fixture(); const r = f.attest({ FORCE_GOOS: 'plan9' });
  expect(r.status).not.toBe(0); expect(r.stderr).toContain('plan9');
});

test('attest refuses an unstamped repository URL unless rehearsing', () => {
  const f = fixture({ url: ['PUBLIC', 'REMOTE', 'URL'].join('-') });
  const r = f.attest(); expect(r.status).not.toBe(0); expect(r.stderr).toContain('--allow-placeholders');
  expect(f.attest({}, ['--allow-placeholders']).status).toBe(0);
});

test('attest re-signs the SHA256SUMS it rewrites, and refuses a signed release without a key', () => {
  const f = fixture();
  const before = fs.readFileSync(path.join(f.out, 'SHA256SUMS.sig'));
  const bare = f.attest({ SIGNING_KEY: '' });
  expect(bare.status).not.toBe(0); expect(bare.stderr).toContain('--signing-key');
  expect(fs.existsSync(path.join(f.out, 'SBOM.spdx.json'))).toBe(false);
  expect(fs.readFileSync(path.join(f.out, 'SHA256SUMS.sig'))).toEqual(before);
  expect(f.attest().status).toBe(0);
  const signers = path.join(f.root, 'allowed_signers');
  put(signers, `release@peerrobots ${fs.readFileSync(`${f.key}.pub`, 'utf8').split(' ').slice(0, 2).join(' ')}\n`);
  const verify = sums => run('ssh-keygen', ['-Y', 'verify', '-f', signers, '-I', 'release@peerrobots', '-n', 'peerrobots-release',
    '-s', path.join(f.out, 'SHA256SUMS.sig')], { input: sums });
  const sums = fs.readFileSync(path.join(f.out, 'SHA256SUMS'), 'utf8');
  expect(sums).toContain('SBOM.spdx.json');
  expect(verify(sums).status).toBe(0);
  expect(verify(sums + 'tampered\n').status).not.toBe(0);
});

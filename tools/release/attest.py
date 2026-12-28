#!/usr/bin/env python3
"""Write an SPDX 2.3 SBOM and an unsigned SLSA v1 provenance statement for a
release directory that tools/release/package.py produced, then rewrite
SHA256SUMS so it covers both.

Inputs are only what the release already pins: SOURCE.json (tag, commit),
the binaries inside each archive (read with `go version -m`), and go.sum and
the Desktop manifest at the release commit (read with `git show`, never from
the working tree). Every timestamp is the release commit's time, so two runs
over the same release write byte-identical files.

The provenance is an in-toto v1 Statement with an https://slsa.dev/provenance/v1
predicate. It is unsigned: it records what was built from what, but proves
nothing about who built it until it is wrapped in a signed DSSE envelope.

package.py signs SHA256SUMS (SHA256SUMS.sig). Rewriting SHA256SUMS voids
that signature, so a signed release directory needs --signing-key: attest
re-signs the rewritten file in the same namespace, and refuses before
writing anything when it has no key to do so.
"""
import argparse
import base64
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
import time
import zipfile

SBOM_NAME = 'SBOM.spdx.json'
PROVENANCE_NAME = 'PROVENANCE.intoto.json'
TAG_VERIFICATION_NAME = 'TAG-VERIFICATION.txt'
SUMS_NAME = 'SHA256SUMS'
SIG_NAME = 'SHA256SUMS.sig'
SIG_NAMESPACE = 'peerrobots-release'
OUTPUTS = (SBOM_NAME, PROVENANCE_NAME, TAG_VERIFICATION_NAME)
TOOL = 'peer-attest-1'
MAIN_MODULE = 'github.com/peerrobots/peerrobots'
URL_MARKER = 'PUBLIC-' + 'REMOTE-URL'  # split so snapshot stamping leaves the detector intact
STATEMENT_TYPE = 'https://in-toto.io/Statement/v1'
PREDICATE_TYPE = 'https://slsa.dev/provenance/v1'


class AttestError(Exception):
    pass


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, 'rb') as f:
        for chunk in iter(lambda: f.read(1 << 20), b''):
            h.update(chunk)
    return h.hexdigest()


def read_sums(dist):
    sums = {}
    for line in (dist / SUMS_NAME).read_text().splitlines():
        m = re.fullmatch(r'([0-9a-f]{64})  ([^/\\]+)', line)
        if not m or m.group(2) in sums:
            raise AttestError(f'{SUMS_NAME}: malformed or duplicate line: {line!r}')
        sums[m.group(2)] = m.group(1)
    return sums


def check_custody(dist):
    """SHA256SUMS must name exactly the files in dist (ignoring our own
    outputs on a re-run) and every hash must match."""
    sums = read_sums(dist)
    on_disk = {p.name for p in dist.iterdir() if p.name not in (SUMS_NAME, SIG_NAME)}
    for p in dist.iterdir():
        if not p.is_file() or p.is_symlink():
            raise AttestError(f'unexpected non-file in release directory: {p.name}')
    listed = set(sums)
    if (on_disk - set(OUTPUTS)) != (listed - set(OUTPUTS)) or not listed <= on_disk:
        raise AttestError(f'{SUMS_NAME} and the release directory disagree: '
                          f'unlisted {sorted(on_disk - listed)}, missing {sorted(listed - on_disk)}')
    for name, digest in sorted(sums.items()):
        if sha256_file(dist / name) != digest:
            raise AttestError(f'checksum mismatch: {name}')
    return sums


def git(repo, *argv):
    env = dict(os.environ, GIT_NO_REPLACE_OBJECTS='1', GIT_OPTIONAL_LOCKS='0')
    return subprocess.check_output(['git', '-C', str(repo), *argv], env=env)


def verify_tag(repo, tag):
    """Verify tag authentication before writing release attestation outputs."""
    env = dict(os.environ, GIT_NO_REPLACE_OBJECTS='1', GIT_OPTIONAL_LOCKS='0')
    allowed_signers = repo / 'allowed_signers'
    command = ['git', '-C', str(repo)]
    if allowed_signers.is_file():
        command.extend(['-c', f'gpg.ssh.allowedSignersFile={allowed_signers}'])
    result = subprocess.run([*command, 'verify-tag', '--raw', tag], env=env,
                            capture_output=True, text=True)
    evidence = (result.stdout + result.stderr).strip()
    if result.returncode != 0:
        detail = f': {evidence}' if evidence else ''
        raise AttestError(f'tag {tag} signature verification failed: git verify-tag --raw exited '
                          f'{result.returncode}{detail}')
    return evidence


def tag_verification_evidence(tag, commit, evidence):
    """Make the successful git verification inspectable and checksum-covered."""
    text = (f'command: git verify-tag --raw {tag}\n'
            f'tag: {tag}\n'
            f'commit: {commit}\n')
    if evidence:
        text += f'output:\n{evidence}\n'
    return text


def parse_go_sum(text):
    entries = set()
    for line in text.splitlines():
        parts = line.split()
        if len(parts) == 3:
            entries.add(tuple(parts))
    return entries


def parse_buildinfo(text):
    """Parse `go version -m` output for one binary."""
    lines = text.splitlines()
    if not lines or ': go' not in lines[0]:
        raise AttestError(f'go version -m gave no build info: {text[:200]!r}')
    info = dict(toolchain=lines[0].rsplit(': ', 1)[1].strip(), path=None, deps=[], settings={})
    for line in lines[1:]:
        fields = line.strip('\t').split('\t')
        kind = fields[0]
        if kind == 'path':
            info['path'] = fields[1]
        elif kind == 'dep':
            info['deps'].append(dict(path=fields[1], version=fields[2], sum=fields[3] if len(fields) > 3 else ''))
        elif kind == '=>':
            if not info['deps']:
                raise AttestError('replacement line before any dependency')
            info['deps'][-1].update(path=fields[1], version=fields[2], sum=fields[3] if len(fields) > 3 else '', replaced=True)
        elif kind == 'build' and '=' in fields[1]:
            key, value = fields[1].split('=', 1)
            info['settings'][key] = value
    return info


def archive_binaries(archive, dest):
    """Extract regular files from a release archive into dest; return paths."""
    out = []
    if archive.name.endswith('.zip'):
        with zipfile.ZipFile(archive) as zf:
            for name in sorted(zf.namelist()):
                if '/' in name or '\\' in name or name.startswith('.'):
                    raise AttestError(f'{archive.name}: unexpected member {name!r}')
                (dest / name).write_bytes(zf.read(name))
                out.append(dest / name)
    else:
        with tarfile.open(archive) as tf:
            for member in sorted(tf.getmembers(), key=lambda m: m.name):
                if not member.isfile() or '/' in member.name or member.name.startswith('.'):
                    raise AttestError(f'{archive.name}: unexpected member {member.name!r}')
                (dest / member.name).write_bytes(tf.extractfile(member).read())
                out.append(dest / member.name)
    return out


def spdx_id(*parts):
    return 'SPDXRef-' + '-'.join(re.sub(r'[^A-Za-z0-9.]+', '.', p).strip('.') for p in parts)


def purl(path, version):
    return f'pkg:golang/{path}@{version}'


def iso(epoch):
    return time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(epoch))


def source_uri(manifest_text, allow_placeholders):
    url = json.loads(manifest_text).get('repository', {}).get('url', '')
    if URL_MARKER in url or not url.startswith('https://'):
        if not allow_placeholders:
            raise AttestError('integrations/claude-desktop/manifest.json at the release commit has no stamped '
                              'https repository.url; attest a stamped public snapshot release, or pass '
                              '--allow-placeholders for a rehearsal only')
        return 'https://example.com/unstamped-rehearsal'
    return url[:-4] if url.endswith('.git') else url


def build_sbom(source, product, tag, commit, epoch, archives, mcpb, modules, toolchain):
    packages, relationships = [], []
    main_id = spdx_id('module', MAIN_MODULE)
    packages.append(dict(SPDXID=main_id, name=MAIN_MODULE, versionInfo=tag, supplier='NOASSERTION',
                         downloadLocation=f'git+{source}@{tag}', filesAnalyzed=False,
                         licenseConcluded='NOASSERTION', licenseDeclared='MIT', copyrightText='NOASSERTION',
                         primaryPackagePurpose='SOURCE',
                         externalRefs=[dict(referenceCategory='PACKAGE-MANAGER', referenceType='purl',
                                            referenceLocator=purl(MAIN_MODULE, tag))],
                         comment=f'Release source commit {commit}.'))
    std_version = toolchain[2:] if toolchain.startswith('go') else toolchain
    std_id = spdx_id('module', 'stdlib')
    packages.append(dict(SPDXID=std_id, name='stdlib', versionInfo=toolchain, supplier='Organization: Go',
                         downloadLocation='https://go.dev/dl/', filesAnalyzed=False,
                         licenseConcluded='NOASSERTION', licenseDeclared='BSD-3-Clause', copyrightText='NOASSERTION',
                         primaryPackagePurpose='LIBRARY',
                         externalRefs=[dict(referenceCategory='PACKAGE-MANAGER', referenceType='purl',
                                            referenceLocator=purl('stdlib', std_version))],
                         comment='The Go standard library and runtime, statically linked into every binary.'))
    for (path, version), h1 in sorted(modules.items()):
        packages.append(dict(SPDXID=spdx_id('module', path, version), name=path, versionInfo=version,
                             supplier='NOASSERTION', downloadLocation=f'https://proxy.golang.org/{path.lower()}/@v/{version}.zip',
                             filesAnalyzed=False, licenseConcluded='NOASSERTION', licenseDeclared='NOASSERTION',
                             copyrightText='NOASSERTION', primaryPackagePurpose='LIBRARY',
                             externalRefs=[dict(referenceCategory='PACKAGE-MANAGER', referenceType='purl',
                                                referenceLocator=purl(path, version))],
                             comment=f'go.sum {h1}'))
    for archive in archives:
        aid = spdx_id('archive', archive['name'])
        packages.append(dict(SPDXID=aid, name=archive['name'], versionInfo=tag, supplier='NOASSERTION',
                             packageFileName=archive['name'], downloadLocation='NOASSERTION', filesAnalyzed=False,
                             checksums=[dict(algorithm='SHA256', checksumValue=archive['sha256'])],
                             licenseConcluded='NOASSERTION', licenseDeclared='MIT', copyrightText='NOASSERTION',
                             primaryPackagePurpose='ARCHIVE'))
        relationships.append(dict(spdxElementId='SPDXRef-DOCUMENT', relationshipType='DESCRIBES', relatedSpdxElement=aid))
        for binary in archive['binaries']:
            bid = spdx_id('binary', archive['platform'], binary['name'])
            packages.append(dict(SPDXID=bid, name=binary['name'], versionInfo=tag, supplier='NOASSERTION',
                                 packageFileName=binary['name'], downloadLocation='NOASSERTION', filesAnalyzed=False,
                                 checksums=[dict(algorithm='SHA256', checksumValue=binary['sha256'])],
                                 licenseConcluded='NOASSERTION', licenseDeclared='MIT', copyrightText='NOASSERTION',
                                 primaryPackagePurpose='APPLICATION',
                                 comment=f"{binary['package']} for {archive['platform']}, built with {toolchain}."))
            relationships.append(dict(spdxElementId=aid, relationshipType='CONTAINS', relatedSpdxElement=bid))
            relationships.append(dict(spdxElementId=bid, relationshipType='GENERATED_FROM', relatedSpdxElement=main_id))
            relationships.append(dict(spdxElementId=bid, relationshipType='DEPENDS_ON', relatedSpdxElement=std_id))
            for path, version in binary['deps']:
                relationships.append(dict(spdxElementId=bid, relationshipType='DEPENDS_ON',
                                          relatedSpdxElement=spdx_id('module', path, version)))
    if mcpb:
        mid = spdx_id('extension', mcpb['name'])
        packages.append(dict(SPDXID=mid, name=mcpb['name'], versionInfo=tag, supplier='NOASSERTION',
                             packageFileName=mcpb['name'], downloadLocation='NOASSERTION', filesAnalyzed=False,
                             checksums=[dict(algorithm='SHA256', checksumValue=mcpb['sha256'])],
                             licenseConcluded='NOASSERTION', licenseDeclared='MIT', copyrightText='NOASSERTION',
                             primaryPackagePurpose='INSTALL',
                             comment='Claude Desktop extension: a launcher for an installed peer; carries no Go binary.'))
        relationships.append(dict(spdxElementId='SPDXRef-DOCUMENT', relationshipType='DESCRIBES', relatedSpdxElement=mid))
        relationships.append(dict(spdxElementId=mid, relationshipType='GENERATED_FROM', relatedSpdxElement=main_id))
    return dict(spdxVersion='SPDX-2.3', dataLicense='CC0-1.0', SPDXID='SPDXRef-DOCUMENT',
                name=f'{product}-{tag}',
                documentNamespace=f'{source}/releases/{tag}/{SBOM_NAME}/{commit}',
                creationInfo=dict(created=iso(epoch), creators=[f'Tool: {TOOL}']),
                packages=packages, relationships=relationships)


def build_provenance(source, product, tag, commit, subjects, modules, toolchain, source_json):
    deps = [dict(uri=f'git+{source}@refs/tags/{tag}', digest=dict(gitCommit=commit)),
            dict(uri=purl('stdlib', toolchain[2:] if toolchain.startswith('go') else toolchain), name=toolchain)]
    for (path, version), h1 in sorted(modules.items()):
        deps.append(dict(uri=purl(path, version), name=path, annotations={'go.sum': h1}))
    return {
        '_type': STATEMENT_TYPE,
        'subject': [dict(name=name, digest=dict(sha256=digest)) for name, digest in subjects],
        'predicateType': PREDICATE_TYPE,
        'predicate': {
            'buildDefinition': {
                'buildType': f'{source}/blob/{tag}/docs/reference/build-and-release.md#release-build',
                'externalParameters': {
                    'source': dict(uri=f'git+{source}@refs/tags/{tag}', digest=dict(gitCommit=commit)),
                    'product': product,
                    'tag': tag,
                },
                'internalParameters': {
                    'toolchain': toolchain,
                    'platforms': source_json.get('platforms'),
                    'build_environment': source_json.get('build_environment'),
                    'go_build_flags': ['-mod=readonly', '-trimpath', '-buildvcs=false', 'CGO_ENABLED=0'],
                },
                'resolvedDependencies': deps,
            },
            'runDetails': {
                'builder': {'id': f'{source}/blob/{tag}/tools/release/package.py'},
                'metadata': {'invocationId': f'{product}-{tag}-{commit}'},
            },
        },
    }


def dumps(obj):
    return json.dumps(obj, indent=2, sort_keys=True, ensure_ascii=True) + '\n'


def write_atomic(path, text):
    tmp = path.with_name(f'.{path.name}.tmp')
    tmp.write_text(text)
    os.replace(tmp, path)


def attest(dist, repo, go='go', allow_placeholders=False, signing_key=None):
    dist = Path(dist).resolve()
    check_custody(dist)
    signed = (dist / SIG_NAME).exists()
    if signed and not signing_key:
        raise AttestError(f'{SUMS_NAME} is signed, and rewriting it would void {SIG_NAME}; '
                          'pass --signing-key (or set SIGNING_KEY) so attest can re-sign it')
    source_json = json.loads((dist / 'SOURCE.json').read_text())
    product, tag, commit = source_json['product'], source_json['version'], source_json['commit']
    if source_json.get('dirty') is not False or source_json.get('release') is not True:
        raise AttestError('SOURCE.json does not describe a clean release build')
    tagged = git(repo, 'rev-parse', '--verify', f'refs/tags/{tag}^{{commit}}').decode().strip()
    if tagged != commit:
        raise AttestError(f'tag {tag} is {tagged}, but SOURCE.json says {commit}')
    tag_evidence = verify_tag(repo, tag)
    epoch = int(git(repo, 'log', '-1', '--format=%ct', commit).decode())
    go_sum = parse_go_sum(git(repo, 'show', f'{commit}:go.sum').decode())
    source = source_uri(git(repo, 'show', f'{commit}:integrations/claude-desktop/manifest.json').decode(), allow_placeholders)

    pattern = re.compile(re.escape(f'{product}_{tag}_') + r'([a-z0-9]+)_([a-z0-9]+)\.(tar\.gz|zip)')
    archives, modules, toolchains = [], {}, set()
    with tempfile.TemporaryDirectory(prefix='peer-attest-') as tmp:
        for archive in sorted(dist.iterdir()):
            m = pattern.fullmatch(archive.name)
            if not m:
                continue
            platform = f'{m.group(1)}/{m.group(2)}'
            stage = Path(tmp) / f'{m.group(1)}-{m.group(2)}'
            stage.mkdir()
            entry = dict(name=archive.name, platform=platform, sha256=sha256_file(archive), binaries=[])
            for binary in archive_binaries(archive, stage):
                out = subprocess.run([go, 'version', '-m', str(binary)], capture_output=True, text=True,
                                     env=dict(os.environ, GOFLAGS='', GOENV='off', GOWORK='off'))
                if out.returncode != 0:
                    raise AttestError(f'go version -m {archive.name}/{binary.name}: {out.stderr.strip()}')
                info = parse_buildinfo(out.stdout)
                if not (info['path'] or '').startswith(MAIN_MODULE + '/cmd/'):
                    raise AttestError(f'{archive.name}/{binary.name} was not built from {MAIN_MODULE}')
                goos, goarch = info['settings'].get('GOOS'), info['settings'].get('GOARCH')
                if (goos, goarch) != (m.group(1), m.group(2)):
                    raise AttestError(f'{archive.name}/{binary.name} is {goos}/{goarch}, not {platform}')
                toolchains.add(info['toolchain'])
                deps = []
                for dep in info['deps']:
                    if dep.get('replaced'):
                        raise AttestError(f'{binary.name}: module replacement of {dep["path"]} is not allowed in a release')
                    if (dep['path'], dep['version'], dep['sum']) not in go_sum:
                        raise AttestError(f'{binary.name}: {dep["path"]} {dep["version"]} {dep["sum"]} is not in go.sum at {commit}')
                    modules[(dep['path'], dep['version'])] = dep['sum']
                    deps.append((dep['path'], dep['version']))
                entry['binaries'].append(dict(name=binary.name, package=info['path'], sha256=sha256_file(binary), deps=deps))
            archives.append(entry)
    expected = {f'{goos}/{goarch}' for goos, goarch in source_json.get('platforms', [])}
    if {a['platform'] for a in archives} != expected or not expected:
        raise AttestError(f'archives cover {sorted(a["platform"] for a in archives)}, SOURCE.json lists {sorted(expected)}')
    if len(toolchains) != 1:
        raise AttestError(f'binaries were built with more than one toolchain: {sorted(toolchains)}')
    toolchain = toolchains.pop()
    mcpb_path = dist / 'peer.mcpb'
    mcpb = dict(name=mcpb_path.name, sha256=sha256_file(mcpb_path)) if mcpb_path.exists() else None

    sbom = dumps(build_sbom(source, product, tag, commit, epoch, archives, mcpb, modules, toolchain))
    write_atomic(dist / TAG_VERIFICATION_NAME, tag_verification_evidence(tag, commit, tag_evidence))
    write_atomic(dist / SBOM_NAME, sbom)
    subjects = [(p.name, sha256_file(p)) for p in sorted(dist.iterdir()) if p.name not in (SUMS_NAME, SIG_NAME, PROVENANCE_NAME)]
    write_atomic(dist / PROVENANCE_NAME, dumps(build_provenance(source, product, tag, commit, subjects, modules, toolchain, source_json)))
    write_atomic(dist / SUMS_NAME, ''.join(f'{sha256_file(p)}  {p.name}\n' for p in sorted(dist.iterdir()) if p.name not in (SUMS_NAME, SIG_NAME)))
    if signed:
        sign_sums(dist, signing_key)
    return dict(sbom=dist / SBOM_NAME, provenance=dist / PROVENANCE_NAME, tag_verification=dist / TAG_VERIFICATION_NAME,
                modules=len(modules), toolchain=toolchain)


def sign_sums(dist, signing_key):
    # ssh-keygen will not overwrite an existing signature file.
    (dist / SIG_NAME).unlink(missing_ok=True)
    key = Path(signing_key).expanduser().resolve()
    sig = subprocess.run(['ssh-keygen', '-Y', 'sign', '-f', str(key), '-n', SIG_NAMESPACE, SUMS_NAME],
                         cwd=dist, capture_output=True, text=True)
    if sig.returncode != 0:
        raise AttestError(f're-signing {SUMS_NAME} failed (ssh-keygen exit {sig.returncode}): '
                          f'{(sig.stdout + sig.stderr).strip()}; {SUMS_NAME} is now unsigned')


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--dist', required=True, help='a release directory written by tools/release/package.py')
    parser.add_argument('--allow-placeholders', action='store_true',
                        help='rehearsal only: accept an unstamped repository URL in the Desktop manifest')
    parser.add_argument('--signing-key', default=os.environ.get('SIGNING_KEY'),
                        help=f'SSH private key that re-signs {SUMS_NAME} when the release directory carries {SIG_NAME}')
    parser.add_argument('--dry-run', action='store_true', help='print what would be written and exit')
    args = parser.parse_args()
    if args.dry_run:
        print(f'DRY RUN: would verify the signed release tag and {SUMS_NAME} in {Path(args.dist).resolve()}, then write '
              f'{TAG_VERIFICATION_NAME}, {SBOM_NAME} '
              f'(SPDX 2.3, from `go version -m` and go.sum at the release commit) and {PROVENANCE_NAME} '
              f'(unsigned in-toto Statement v1, SLSA provenance v1), and rewrite {SUMS_NAME} to cover both, '
              f're-signing it if {SIG_NAME} is present.')
        return 0
    try:
        result = attest(args.dist, Path(__file__).resolve().parents[2], allow_placeholders=args.allow_placeholders,
                        signing_key=args.signing_key)
    except (AttestError, subprocess.CalledProcessError, KeyError, ValueError, OSError) as e:
        print(f'attest: {e}', file=sys.stderr)
        return 1
    print(f"Wrote {result['tag_verification']}, {result['sbom']}, and {result['provenance']} "
          f"({result['modules']} modules, {result['toolchain']}); "
          f'{SUMS_NAME} rewritten. The provenance is unsigned.')
    return 0


if __name__ == '__main__':
    sys.exit(main())

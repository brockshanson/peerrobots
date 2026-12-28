#!/usr/bin/env python3
"""Package release binaries from one frozen, clean, exact release source.

Build environment policy: ignore ambient GOFLAGS (including overlays, modfiles,
and tags), persisted Go configuration (GOENV=off), and workspaces (GOWORK=off).
Use module mode and -mod=readonly: committed go.mod/go.sum select dependencies.
Keep the caller's selected Go executable/toolchain (PATH, GOROOT, GOTOOLCHAIN),
caches (GOCACHE/GOMODCACHE/GOPATH), and dependency transport/checksum settings.
Those retained settings do not authorize substitution of committed source.
GOOS/GOARCH and CGO_ENABLED are fixed separately for each release target.
"""
import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import zipfile

MATRIX = [
    ('darwin', 'arm64'),
    ('darwin', 'amd64'),
    ('linux', 'amd64'),
    ('linux', 'arm64'),
    ('windows', 'amd64'),
    ('windows', 'arm64'),
]
STAMP = 'github.com/peerrobots/peerrobots/internal/peer/buildinfo'


MEMBER_MODE = 0o755


def write_tar_gz(path, binaries, epoch):
    """Write a reproducible .tar.gz: fixed owner, mode and mtime in every
    member, a USTAR header (no PAX timestamps), and a gzip header with the
    same mtime and no original filename."""
    with open(path, 'wb') as raw:
        with gzip.GzipFile(filename='', mode='wb', fileobj=raw, mtime=epoch, compresslevel=9) as gz:
            with tarfile.open(fileobj=gz, mode='w', format=tarfile.USTAR_FORMAT) as tf:
                for binary in binaries:
                    data = binary.read_bytes()
                    info = tarfile.TarInfo(binary.name)
                    info.size = len(data)
                    info.mode = MEMBER_MODE
                    info.mtime = epoch
                    info.uid = info.gid = 0
                    info.uname = info.gname = ''
                    info.type = tarfile.REGTYPE
                    tf.addfile(info, io.BytesIO(data))


def write_zip(path, binaries, epoch):
    """Write a reproducible .zip: fixed date_time, Unix mode and creator
    system in every entry, independent of the file's own metadata."""
    # Zip timestamps are local-free DOS fields and cannot predate 1980.
    stamp = max(time.gmtime(epoch)[:6], (1980, 1, 1, 0, 0, 0))
    with zipfile.ZipFile(path, 'w', zipfile.ZIP_DEFLATED) as zf:
        for binary in binaries:
            info = zipfile.ZipInfo(binary.name, date_time=stamp)
            info.compress_type = zipfile.ZIP_DEFLATED
            info.create_system = 3
            info.external_attr = (0o100000 | MEMBER_MODE) << 16
            zf.writestr(info, binary.read_bytes())


def stamp_installer(path, tag):
    """Name this release in install.sh, so it runs with no arguments."""
    text = path.read_text()
    if text.count('\nrelease_version=\n') != 1:
        raise RuntimeError('install.sh has no single release_version= line to fill in')
    path.write_text(text.replace('\nrelease_version=\n', f'\nrelease_version={tag}\n'))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--tag', required=True)
    parser.add_argument('--product', default='peer')
    parser.add_argument('--out', required=True)
    parser.add_argument('--signing-key', default=os.environ.get('SIGNING_KEY'),
                        help='SSH private key used to sign SHA256SUMS for a real release')
    parser.add_argument('--allow-placeholders', action='store_true',
                         help='rehearsal only: pass --allow-placeholders through to '
                              'integrations/claude-desktop/build.sh so peer.mcpb packs from this '
                              'private trunk\'s unstamped manifest.json. A real release is built from '
                              'the stamped public snapshot checkout, where this is never needed.')
    parser.add_argument('--binaries-only', action='store_true',
                        help='build platform packages and installers for local validation without a Desktop bundle; '
                              'without a signing key this is an unsigned rebuild, not a release')
    parser.add_argument('--dry-run', action='store_true',
                         help='print the packaging plan, including the peer.mcpb bundle step, '
                              'without building anything or writing any file; no signing key is needed.')
    args = parser.parse_args()
    if not re.fullmatch(r'v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?', args.tag):
        parser.error('an existing vMAJOR.MINOR.PATCH or vMAJOR.MINOR.PATCH-rc.N tag is required')
    if not re.fullmatch(r'[a-z][a-z0-9-]*', args.product):
        parser.error('product must be a lowercase executable basename')
    if args.binaries_only and args.allow_placeholders:
        parser.error('--allow-placeholders only applies when building the Desktop bundle')
    if not args.dry_run and not args.binaries_only and not args.signing_key:
        parser.error('SIGNING_KEY is required for a real release; set SIGNING_KEY or pass --signing-key')
    repo = Path(__file__).resolve().parents[2]
    env = dict(os.environ, GIT_NO_REPLACE_OBJECTS='1', GIT_OPTIONAL_LOCKS='0')
    build_env = dict(env, GOFLAGS='', GOENV='off', GOWORK='off', GO111MODULE='on')
    def git(*argv):
        return subprocess.check_output(['git', '-C', str(repo), *argv], env=env).decode().strip()
    sha = git('rev-parse', '--verify', f'refs/tags/{args.tag}^{{commit}}')
    if args.dry_run:
        version_part = args.tag[1:]  # build.sh strips the leading 'v' itself
        print(f'DRY RUN: would package {args.product} {args.tag} (commit {sha}) into {Path(args.out).resolve()}')
        print('Archives:')
        for goos, goarch in MATRIX:
            ext = '.zip' if goos == 'windows' else '.tar.gz'
            print(f'  {args.product}_{args.tag}_{goos}_{goarch}{ext}')
        mcpb_invocation = 'integrations/claude-desktop/build.sh'
        if args.allow_placeholders:
            mcpb_invocation += ' --allow-placeholders'
        mcpb_invocation += f' {args.tag} <artifacts dir>'
        if not args.binaries_only:
            print(f'  peer.mcpb  (via: {mcpb_invocation}; stamps version/PEER_MIN_VERSION={version_part})')
        print('Installers: install.sh, install.ps1 (standalone release downloads)')
        print('Checksums: SHA256SUMS covers every artifact and SOURCE.json'
              ' (one canonical list; the build.sh-written peer.mcpb.sha256 side file is discarded).')
        print('Nothing was built or written: no Go build, no git archive extraction, no mcpb invocation ran.')
        return
    def custody():
        if git('rev-parse', 'HEAD') != sha or git('rev-parse', '--verify', f'refs/tags/{args.tag}^{{commit}}') != sha:
            raise RuntimeError('release tag/HEAD custody changed')
        if any(line[0].islower() or line[0] == 'S' for line in git('ls-files', '-v').splitlines()):
            raise RuntimeError('clear hidden index flags before packaging')
        if git('-c', 'core.fsmonitor=false', '-c', 'core.untrackedCache=false', 'status', '--porcelain=v1', '--untracked-files=all', '--ignore-submodules=none'):
            raise RuntimeError('clean source required (tracked and untracked)')
    custody()
    epoch = int(git('log', '-1', '--format=%ct', sha))
    out = Path(args.out).resolve()
    if out.exists():
        raise RuntimeError('output must not exist; refusing to replace artifacts')
    with tempfile.TemporaryDirectory(prefix='peer-release-') as tmp:
        root = Path(tmp)
        source = root / 'source'
        source.mkdir()
        archive = subprocess.check_output(['git', '-C', str(repo), 'archive', sha], env=env)
        with tarfile.open(fileobj=io.BytesIO(archive)) as tf:
            # Repository convenience links can point outside the checkout (cliff.toml).
            # They are not build inputs; never follow them into an operator's files.
            if hasattr(tarfile, 'data_filter'):
                def source_filter(member, destination):
                    if member.issym() or member.islnk():
                        return None
                    return tarfile.data_filter(member, destination)
                tf.extractall(source, filter=source_filter)
            else:
                root_dir = source.resolve()
                for member in tf.getmembers():
                    if member.issym() or member.islnk():
                        continue
                    if not (member.isfile() or member.isdir()):
                        raise RuntimeError(f'refusing archive member of unexpected type: {member.name}')
                    target = (root_dir / member.name).resolve()
                    if target != root_dir and root_dir not in target.parents:
                        raise RuntimeError(f'refusing archive member outside the source tree: {member.name}')
                    member.mode &= 0o755
                    tf.extract(member, source)
        artifacts = root / 'artifacts'
        artifacts.mkdir()
        # -buildvcs=false: the stamp comes from -ldflags; the extracted tree has no
        # .git of its own, so VCS stamping could only pick up an unrelated repo
        # above the temp dir (observed on a build host with a stray empty
        # /tmp/.git) and fail the build.
        flags = f'-X {STAMP}.Version={args.tag} -X {STAMP}.Commit={sha} -X {STAMP}.Dirty=false'
        for goos, goarch in MATRIX:
            stage = root / f'{goos}-{goarch}'
            stage.mkdir()
            for suffix, command in [('', 'peer'), ('-setup', 'peer-setup')]:
                name = args.product + suffix + ('.exe' if goos == 'windows' else '')
                subprocess.run(['go', 'build', '-mod=readonly', '-trimpath', '-buildvcs=false', '-ldflags', flags, '-o', str(stage / name), './cmd/' + command], cwd=source, env=dict(build_env, GOOS=goos, GOARCH=goarch, CGO_ENABLED='0'), check=True)
            base = f'{args.product}_{args.tag}_{goos}_{goarch}'
            binaries = sorted(stage.iterdir())
            if goos == 'windows':
                write_zip(artifacts / (base + '.zip'), binaries, epoch)
            else:
                write_tar_gz(artifacts / (base + '.tar.gz'), binaries, epoch)
        if not args.binaries_only:
            mcpb_cmd = ['bash', str(source / 'integrations' / 'claude-desktop' / 'build.sh')]
            if args.allow_placeholders:
                mcpb_cmd.append('--allow-placeholders')
            mcpb_cmd += [args.tag, str(artifacts)]
            mcpb_result = subprocess.run(mcpb_cmd, cwd=source, capture_output=True, text=True)
            if mcpb_result.returncode != 0:
                raise RuntimeError(f'peer.mcpb build failed: {mcpb_result.stderr.strip()}')
            (artifacts / 'peer.mcpb.sha256').unlink(missing_ok=True)
        for name in ('install.sh', 'install.ps1'):
            shutil.copyfile(source / 'tools' / 'release' / name, artifacts / name)
            if name == 'install.sh':
                stamp_installer(artifacts / name, args.tag)
            (artifacts / name).chmod(0o644)
        (artifacts / 'SOURCE.json').write_text(json.dumps(dict(product=args.product, version=args.tag, commit=sha, dirty=False, release=bool(args.signing_key), unsigned=not args.signing_key, platforms=MATRIX, build_environment=dict(GOFLAGS='', GOENV='off', GOWORK='off', GO111MODULE='on', module_resolution='readonly committed go.mod/go.sum')), indent=2) + '\n')
        (artifacts / 'SHA256SUMS').write_text(''.join(f'{hashlib.sha256(p.read_bytes()).hexdigest()}  {p.name}\n' for p in sorted(artifacts.iterdir())))
        if args.signing_key:
            signing_key = Path(args.signing_key).expanduser().resolve()
            sig = subprocess.run(
                ['ssh-keygen', '-Y', 'sign', '-f', str(signing_key),
                 '-n', 'peerrobots-release', 'SHA256SUMS'],
                cwd=artifacts, capture_output=True, text=True,
            )
            if sig.returncode != 0:
                sys.stderr.write(sig.stdout + sig.stderr)
                raise SystemExit(f'package: signing SHA256SUMS failed (ssh-keygen exit {sig.returncode})')
        custody()
        out.parent.mkdir(parents=True, exist_ok=True)
        # Copy into a sibling staging directory so publication is one rename.
        staged = Path(tempfile.mkdtemp(prefix='.release-', dir=out.parent))
        try:
            shutil.copytree(artifacts, staged, dirs_exist_ok=True)
            staged.rename(out)
        finally:
            if staged.exists():
                shutil.rmtree(staged)
    print(f'{"Signed release artifacts" if args.signing_key else "Unsigned rebuild, not a release"}: {out}\nFrozen source: {sha}')


if __name__ == '__main__':
    main()

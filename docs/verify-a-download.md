# Verify a download

Each `peer` release publishes these files next to the platform archives:

| File | What it tells you |
|---|---|
| `SHA256SUMS` | The SHA-256 of every other file in the release. |
| `SHA256SUMS.sig` | The maintainer's SSH signature over `SHA256SUMS`. |
| `SOURCE.json` | The tag and git commit the release was built from. |
| `SBOM.spdx.json` | An SPDX 2.3 software bill of materials: the Go toolchain and every Go module linked into each binary, read from the binaries themselves. |
| `PROVENANCE.intoto.json` | An in-toto statement with SLSA v1 provenance: which files were built, from which commit, and how. |

The checks below go from quick to thorough. The checksum alone is enough to
catch a corrupted download. Only the last one, rebuilding, shows that the
binaries match their published source without trusting the publisher.

**What these checks cannot prove.** `SHA256SUMS` is signed; the binaries and
the provenance are not signed on their own. The signature ties `SHA256SUMS`,
and through it every file it lists, to the maintainer's release key, but only
if you get that key from somewhere other than the release page. Without the
signature check, someone who can replace the archive can replace
`SHA256SUMS` and `PROVENANCE.intoto.json` too. The signed git tag and a
rebuild are the other checks that do not depend on the release page.

## 1. Check the signature

The `allowed_signers` file that identifies release signatures is at the root
of the public repository, so it reaches you through the source tree, not the
release page. It names one ED25519 key, which signs both `SHA256SUMS` and the
release tags:

```text
SHA256:PlMQ06iHan6F7hfl4KYmENYcY2YDOZtWr5m4/BxFyMw
```

Fetch the file at the release tag and check that it holds that key:

```sh
curl -fsSLO https://raw.githubusercontent.com/brockshanson/peerrobots/vX.Y.Z/allowed_signers
awk '{print $3, $4}' allowed_signers | sort -u | ssh-keygen -lf -
```

The second command must print the fingerprint above. For a check outside this
repository, the maintainer's GitHub account lists the same key as a signing
key: `gh api users/brockshanson/ssh_signing_keys --jq '.[].key'`.

If both `SHA256SUMS` and `SHA256SUMS.sig` are present, use that
`allowed_signers` file to verify the signature before
checking the downloaded files:

```sh
ssh-keygen -Y verify -f allowed_signers -I release@peerrobots -n peerrobots-release -s SHA256SUMS.sig < SHA256SUMS
```

It prints `Good "peerrobots-release" signature` on success. Anything else
means `SHA256SUMS` is not the one the maintainer signed: stop here. Every
release this guide covers ships `SHA256SUMS.sig`; if it is missing, or the
fingerprint check above fails, treat the download as unauthenticated and stop as well.

## 2. Check the checksum

Download your platform's archive and `SHA256SUMS` into one directory, then
run the line for your system. Replace the archive name with the one you
downloaded.

```sh
# Linux
sha256sum -c <<< "$(grep ' peer_vX.Y.Z_linux_amd64.tar.gz$' SHA256SUMS)"
# macOS
shasum -a 256 -c <<< "$(grep ' peer_vX.Y.Z_darwin_arm64.tar.gz$' SHA256SUMS)"
```

Both print `OK` for a match. Anything else means the file is not the one the
release lists: delete it and download again.

PowerShell:

```powershell
$name = 'peer_vX.Y.Z_windows_amd64.zip'
$want = (Select-String -Path SHA256SUMS -Pattern " $([regex]::Escape($name))$").Line.Split(' ')[0]
$got = (Get-FileHash -Algorithm SHA256 $name).Hash.ToLower()
if ($got -eq $want) { 'OK' } else { throw "checksum mismatch for $name" }
```

`install.sh` and `install.ps1` run this same check before they extract
anything. When `ssh-keygen` is on `PATH`, `install.sh` also runs step 1 for you
before it trusts `SHA256SUMS`: for a GitHub release URL it fetches
`allowed_signers` from the release tag, and for a local folder it uses the
file named by `PEER_ALLOWED_SIGNERS`. Without `ssh-keygen`, or with a folder and
no `PEER_ALLOWED_SIGNERS`, it says the signature was not checked and goes on
with the checksum. `install.ps1` does not check the signature.

## 3. Check the source commit and the tag

`SOURCE.json` names the commit:

```sh
jq -r '.version, .commit' SOURCE.json
```

Release tags are signed. In a clone of the public repository, check that the
tag is signed and points at that commit. `git verify-tag` needs the
maintainer's tag-signing key in your `gpg.ssh.allowedSignersFile`; the same
`allowed_signers` file from step 1 covers it.

```sh
git fetch --tags
git -c gpg.ssh.allowedSignersFile="$PWD/allowed_signers" verify-tag vX.Y.Z
git rev-parse 'vX.Y.Z^{commit}'   # must equal .commit in SOURCE.json
```

## 4. Check the provenance

The provenance lists every release file it covers, with its SHA-256. Check
your downloaded files against it, and check that it names the same commit:

```sh
jq -r '.subject[] | "\(.digest.sha256)  \(.name)"' PROVENANCE.intoto.json \
  | grep ' peer_vX.Y.Z_linux_amd64.tar.gz$' | sha256sum -c
jq -r '.predicate.buildDefinition.externalParameters.source.digest.gitCommit' PROVENANCE.intoto.json
```

On macOS, use `shasum -a 256 -c` in place of `sha256sum -c`.

The provenance is not signed on its own; it is covered only through its line
in the signed `SHA256SUMS`. Without the step 1 signature check, a match shows
only that the release's own records agree with each other.

## 5. See what is inside

The SBOM lists the Go toolchain and each module in each binary:

```sh
jq -r '.packages[] | select(.primaryPackagePurpose == "LIBRARY") | "\(.name) \(.versionInfo)"' SBOM.spdx.json
```

Any SPDX 2.3 tool can read it. To check the binary itself for known Go
vulnerabilities, run `govulncheck` against the extracted file:

```sh
go install golang.org/x/vuln/cmd/govulncheck@latest
govulncheck -mode=binary ./peer
```

## 6. Rebuild it yourself

Release archives are built to be reproducible: the same tag, built with the same Go
toolchain, gives byte-identical archives on any machine. This is the one
check that needs no trust in the release page. You need git, Python 3.12 or
newer, and Go.

```sh
git clone <public repository URL> peer-rebuild
cd peer-rebuild
git checkout vX.Y.Z
export GOTOOLCHAIN="$(awk '/^toolchain /{print $2}' go.mod)"   # the exact toolchain the release used
python3 tools/release/package.py --tag vX.Y.Z --out ../peer-rebuild-out --binaries-only
cd ..
grep -E '_(darwin|linux|windows)_[a-z0-9]+\.(tar\.gz|zip)$' SHA256SUMS > published.sums
(cd peer-rebuild-out && sha256sum -c ../published.sums)
```

Every archive line should print `OK`. `GOTOOLCHAIN` matters: a newer Go on
your `PATH` builds different bytes. `--binaries-only` skips the Desktop
extension, which needs Node.js and is not a Go build. Without a signing key it
makes an unsigned rebuild, marked as not a release in its `SOURCE.json`.

## Report a problem

If a check fails for a file you downloaded from the official release page,
report it as described in [SECURITY.md](../SECURITY.md).

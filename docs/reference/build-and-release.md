# Build stamps and the release gate

Every `peer` binary says where it came from. `peer version` prints the release
tag, the commit, whether the tree was clean, the platform, and the Go version;
`peer version --json` carries the same fields for scripts, and
`peer version --components` lists the contract versions this binary speaks.

```
peer v1.1.0 (<release commit>, clean) <os>/<arch> go<version>
```

## Dev builds and release builds

| Build | How you get it | What it may do |
|---|---|---|
| **release build** | `make install` from a clean checkout of a release tag, or a release package | everything, including shared-state writes |
| **dev build** | `make build` → `./bin/peer`, or any build from an untagged or modified tree | everything local; it identifies itself as dirty or untagged and is **refused for shared-state writes** |

"Shared-state writes" are the operations that write somewhere other agents or
machines also read, chiefly `peer hire`, which records each engagement in a
Beads issue ledger. A build nobody can reproduce from a tag must not write
there: if it misbehaves, nobody can tell afterwards which code did it. Local
asks are unaffected.

## The release gate

`make install` refuses to install anything a release could not have produced:

- **HEAD must be an exact release tag.** Otherwise: `refusing: HEAD is not an
  exact release tag`. Fix: `git checkout <tag>`.
- **The tree must be clean.** Otherwise: `refusing: the working tree has
  tracked modifications`. Fix: commit or stash.
- **The Go toolchain must meet the floor** in `go.mod`; the refusal names both
  versions.
- **The staged binary must check itself.** Both binaries are built to staging paths and
  must report `"stamped":true` and `"dirty":false` through their own
  `version --json` before either installed binary is replaced.
- **The install must resolve.** After replacement, `command -v peer` must point at what was installed;
  if it does not, install exits with `INSTALLED BUT NOT RESOLVED` and names the
  `PATH` fix.

Release packages are built the same way: `make release` runs only from a clean
checkout of a release tag and writes the platform archives, the standalone
installers, the Claude Desktop extension `peer.mcpb`, `SHA256SUMS`, and a
`SOURCE.json` naming the exact source. `make release` signs `SHA256SUMS` with
the maintainer's SSH key; it does not sign Git tags or upload artifacts.

## Rolling back

```sh
make uninstall-rollback     # restore the available .prev binaries
make uninstall              # remove both binaries and their .prev backups
```

Neither touches your `.peerrobots/` records or your agent logins.

## Installing and rolling back the binary pair

Use a dedicated clean checkout of the release tag. The Makefile stages
`peer` and `peer-setup` with the same stamp. It checks both JSON reports
for the compact fragments `"stamped":true` and `"dirty":false` before either
installed binary is replaced. When present, both previous binaries are
moved to their `.prev` paths before the staged replacements are moved
into place. The two replacements are separate moves. If the install is
interrupted between them, `make uninstall-rollback` restores both available
backups to recover the previous pair.

## Building release packages

From a clean checkout of a release tag, `make release`
(Python 3.12+, Go, git, and Node.js for the Desktop extension) writes the
archives, both standalone installers, `peer.mcpb`, `SHA256SUMS`, and `SOURCE.json`
into `dist/<tag>/`. It signs `SHA256SUMS` with `SIGNING_KEY`, then writes the
provenance and SBOM. It tags and uploads nothing.

## Publishing a GitHub Release

The README installs from
`https://github.com/brockshanson/peerrobots/releases/download/<tag>/`, so every
file in `dist/<tag>/` must be on that release under its own name before
anyone follows it. Before the first public release, turn on **immutable releases** for the
public repository (Settings, then General, then Releases). Once a release is
published, its assets and tag can no longer be changed or deleted, and GitHub
writes a release attestation that readers check with `gh release verify` and
`gh release verify-asset`. Assets can only be added while a release is a draft,
so create the release as a draft, upload, check, and only then publish:

```sh
tag=v1.1.0
repo=brockshanson/peerrobots
notes=~/peer-$tag-notes.md        # release notes you write, kept outside dist/
uploaded=$(mktemp)
gh release create "$tag" --repo "$repo" --draft --verify-tag --title "peer $tag" --notes-file "$notes"
gh release upload "$tag" --repo "$repo" dist/"$tag"/*
gh release view "$tag" --repo "$repo" --json assets --jq '.assets[].name' | sort > "$uploaded"
(cd "dist/$tag" && ls | sort) | diff - "$uploaded"   # expect no output
gh release edit "$tag" --repo "$repo" --draft=false
```

`--verify-tag` refuses if the signed tag is not already on the public repo,
so push the tag first. `install.sh` checks `SHA256SUMS.sig` against the
`allowed_signers` at that tag (fetched from
`raw.githubusercontent.com/<owner>/<repo>/refs/tags/<tag>/allowed_signers`), so
the tag must carry the release key before anyone installs. Keep the notes file out of `dist/<tag>/`, or the upload
would publish it as an asset. After publishing, run the README's two install lines in a
fresh shell, from a directory with no copy of `install.sh`, and check
`peer version` reports the tag.

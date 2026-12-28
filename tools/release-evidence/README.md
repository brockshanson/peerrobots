# Release evidence

`repro.sh` is a reproducible, offline build probe for the `peer` CLI. It is
not the release publisher: [`tools/release/package.py`](../release/package.py)
still owns exact-tag custody, release archives, and installers.

Run two builds with isolated Go build caches, then compare the manifests:

```sh
GOCACHE="$PWD/.peer-tmp/go-build/evidence-a" GOTMPDIR="$PWD/.peer-tmp/go-tmp" \
  tools/release-evidence/repro.sh "$PWD/.peer-tmp/repro-a"
GOCACHE="$PWD/.peer-tmp/go-build/evidence-b" GOTMPDIR="$PWD/.peer-tmp/go-tmp" \
  tools/release-evidence/repro.sh "$PWD/.peer-tmp/repro-b"
tools/release-evidence/repro-diff.sh \
  "$PWD/.peer-tmp/repro-a/manifest.json" \
  "$PWD/.peer-tmp/repro-b/manifest.json"
cmp -s "$PWD/.peer-tmp/repro-a/manifest.json" \
  "$PWD/.peer-tmp/repro-b/manifest.json"
```

The build matrix is darwin/arm64, linux/amd64, linux/arm64, and windows/amd64.
Every build uses `-mod=readonly`, `-trimpath`, `-buildvcs=false`,
`CGO_ENABLED=0`, an empty linker build ID, and the repository's three
`buildinfo` stamp fields. `SOURCE_DATE_EPOCH` comes from the selected commit.
The manifest contains each artifact's SHA-256 and source/build facts;
`SHA256SUMS` is supplied for familiar checksum tooling.

The stamp follows `make build`: an exact tag is the version when present;
otherwise `git describe --tags --always` is recorded. An untagged or dirty
source therefore remains explicitly `release: false`; this script cannot turn
it into a release build.

`sbom.sh <built-peer-binary> [output.json]` captures `go version -m` from the
binary, the offline `go list -m -json all` module graph, and the root
`package-lock.json`. If `syft` is locally available and can scan without a
registry request, the requested file is CycloneDX JSON and an adjacent
`.provenance.json` preserves those command-derived inputs. Otherwise the file
is documented `peer-release-evidence-sbom/1` minimal JSON. In both formats,
components carry name, version, checksum, and license fields; unavailable
licenses are `NOASSERTION`, not guesses.

No script here downloads dependencies: Go runs with `GOPROXY=off`. When a
cache lacks a test-only module needed by `go list -m -json all`, the SBOM
records that condition and reconstructs the graph from committed `go.mod` and
`go.sum`; it does not fetch the missing module.

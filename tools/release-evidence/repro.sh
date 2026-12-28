#!/usr/bin/env bash
set -euo pipefail

die() {
  printf 'repro: %s\n' "$*" >&2
  exit 1
}

usage() {
  printf 'usage: %s <new-output-directory>\n' "${0##*/}" >&2
  exit 64
}

if [ "$#" -ne 1 ]; then
  usage
fi

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
repo="$(cd -- "$script_dir/../.." && pwd -P)"
requested_out="$1"

if [ -e "$requested_out" ]; then
  die "output already exists: $requested_out (use a new directory)"
fi
mkdir -p -- "$(dirname -- "$requested_out")"
out="$(cd -- "$(dirname -- "$requested_out")" && pwd -P)/$(basename -- "$requested_out")"

for required in git go python3; do
  command -v "$required" >/dev/null 2>&1 || die "required command not found: $required"
done

export GOCACHE="${GOCACHE:-$repo/.peer-tmp/go-build/release-evidence}"
export GOTMPDIR="${GOTMPDIR:-$repo/.peer-tmp/go-tmp}"
mkdir -p -- "$GOCACHE" "$GOTMPDIR"

git_at_repo() {
  git -c core.fsmonitor=false -c core.untrackedCache=false -C "$repo" "$@"
}

commit="$(git_at_repo rev-parse --verify HEAD)"
epoch="$(git_at_repo log -1 --format=%ct "$commit")"
describe="$(git_at_repo describe --tags --always "$commit")"
release_tag="$(git_at_repo describe --tags --exact-match "$commit" 2>/dev/null || true)"
tracked_state="$(git_at_repo status --porcelain=v1 --untracked-files=no --ignore-submodules=none)"

dirty=true
if [ -z "$tracked_state" ]; then
  dirty=false
fi

version="$describe"
release=false
if [ -n "$release_tag" ]; then
  version="$release_tag"
  if [[ "$release_tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$ ]] && [ "$dirty" = false ]; then
    release=true
  fi
fi

stamp='github.com/peerrobots/peerrobots/internal/peer/buildinfo'
linker_flags="-buildid= -X ${stamp}.Version=${version} -X ${stamp}.Commit=${commit} -X ${stamp}.Dirty=${dirty}"
go_version="$(go version)"

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -- "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 -- "$1" | awk '{print $1}'
  else
    die 'need sha256sum or shasum'
  fi
}

records="$(mktemp "$GOTMPDIR/release-evidence-records.XXXXXX")"
cleanup() {
  rm -f -- "$records"
}
trap cleanup EXIT HUP INT TERM

mkdir -- "$out"
cd -- "$repo"
for target in darwin/arm64 linux/amd64 linux/arm64 windows/amd64; do
  goos="${target%/*}"
  goarch="${target#*/}"
  extension=''
  if [ "$goos" = windows ]; then
    extension='.exe'
  fi
  name="peer-${goos}-${goarch}${extension}"
  artifact="$out/$name"

  env \
    GOFLAGS='' \
    GOENV=off \
    GOWORK=off \
    GO111MODULE=on \
    GOPROXY=off \
    SOURCE_DATE_EPOCH="$epoch" \
    TZ=UTC \
    LC_ALL=C \
    CGO_ENABLED=0 \
    GOOS="$goos" \
    GOARCH="$goarch" \
    go build -mod=readonly -trimpath -buildvcs=false -ldflags "$linker_flags" -o "$artifact" ./cmd/peer

  digest="$(sha256_file "$artifact")"
  bytes="$(wc -c < "$artifact" | tr -d '[:space:]')"
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$name" "$goos" "$goarch" "$digest" "$bytes" "$name" >> "$records"
done

python3 -c '
import json
from pathlib import Path
import sys

out, commit, epoch, version, dirty, release, go_version, flags, records = sys.argv[1:]
artifacts = []
for line in Path(records).read_text(encoding="utf-8").splitlines():
    name, goos, goarch, sha256, bytes_, path = line.split("\t")
    artifacts.append({
        "goarch": goarch,
        "goos": goos,
        "name": name,
        "path": path,
        "sha256": sha256,
        "size": int(bytes_),
    })
document = {
    "artifacts": artifacts,
    "build": {
        "command": ["go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags", flags],
        "environment": {
            "CGO_ENABLED": "0",
            "GO111MODULE": "on",
            "GOENV": "off",
            "GOFLAGS": "",
            "GOPROXY": "off",
            "GOWORK": "off",
            "SOURCE_DATE_EPOCH": int(epoch),
        },
        "go_version": go_version,
    },
    "schema": "peer-release-repro/1",
    "source": {
        "commit": commit,
        "dirty": dirty == "true",
        "release": release == "true",
        "source_date_epoch": int(epoch),
        "version": version,
    },
}
Path(out).write_text(json.dumps(document, indent=2, sort_keys=True) + "\n", encoding="utf-8")
' "$out/manifest.json" "$commit" "$epoch" "$version" "$dirty" "$release" "$go_version" "$linker_flags" "$records"

while IFS="$(printf '\t')" read -r name goos goarch digest bytes path; do
  printf '%s  %s\n' "$digest" "$path"
done < "$records" > "$out/SHA256SUMS"

"$script_dir/sbom.sh" "$out/peer-linux-amd64" "$out/sbom.json"

printf 'repro: wrote %s\n' "$out"
printf 'repro: source %s (%s; release=%s, dirty=%s; SOURCE_DATE_EPOCH=%s)\n' \
  "$commit" "$version" "$release" "$dirty" "$epoch"

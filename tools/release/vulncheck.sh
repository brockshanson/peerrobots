#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'EOF_USAGE'
Offline govulncheck for a release candidate.

usage: tools/release/vulncheck.sh --db DIR [--dist DIR] [--out DIR]

--db   an unpacked Go vulnerability database (index/db.json at its root),
       for example vulndb.zip from the Go vulnerability database, unzipped.
       Nothing is fetched from the network except govulncheck itself when
       it is not installed yet.
--dist a release directory from tools/release/package.py; each archive's
       binaries are also scanned in binary mode, which is what users run.
--out  where the JSON reports go (default: a new temp directory).

Exit 0 when the scans ran, whatever they found: triage is a human step.
Exit 2 on a usage or setup error.
EOF_USAGE
}

GOVULNCHECK_VERSION=v1.1.4
db="" dist="" out=""
while [ $# -gt 0 ]; do
  case "$1" in
    --db) db="${2:?--db needs a directory}"; shift 2 ;;
    --dist) dist="${2:?--dist needs a directory}"; shift 2 ;;
    --out) out="${2:?--out needs a directory}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "vulncheck: unknown argument $1" >&2; exit 2 ;;
  esac
done
[ -z "$dist" ] || [ -d "$dist" ] || { echo "vulncheck: --dist '$dist' is not a directory" >&2; exit 2; }
[ -n "$db" ] && [ -f "$db/index/db.json" ] || { echo "vulncheck: --db must name an unpacked vulnerability database (no index/db.json in '${db}')" >&2; exit 2; }
command -v go >/dev/null || { echo "vulncheck: go is not on PATH" >&2; exit 2; }
repo="$(cd "$(dirname "$0")/../.." && pwd)"
db="$(cd "$db" && pwd)"
out="${out:-$(mktemp -d "${TMPDIR:-/tmp}/peer-vulncheck.XXXXXX")}"
mkdir -p "$out"

scan() {
  local report="$1"; shift
  local rc=0
  "$tool" -db "file://$db" -format json "$@" > "$report" || rc=$?
  if [ "$rc" -ne 0 ] && [ "$rc" -ne 3 ]; then
    echo "vulncheck: govulncheck exited $rc for $report" >&2
    exit 2
  fi
}

tool="$(go env GOPATH)/bin/govulncheck"
if ! "$tool" -version 2>/dev/null | grep -q "govulncheck@${GOVULNCHECK_VERSION}"; then
  GOFLAGS=-mod=mod go install "golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION}"
fi

echo "database: $db (modified $(sed 's/.*"modified":"\([^"]*\)".*/\1/' "$db/index/db.json"))"
(cd "$repo" && scan "$out/source.json" ./cmd/peer ./cmd/peer-setup)
echo "source scan: $out/source.json"

if [ -n "$dist" ]; then
  bins="$out/bin"
  mkdir -p "$bins"
  scanned=0
  for archive in "$dist"/*_*_*.tar.gz "$dist"/*_*_*.zip; do
    [ -f "$archive" ] || continue
    platform="$(basename "$archive" | sed -E 's/^.*_([a-z0-9]+_[a-z0-9]+)\.(tar\.gz|zip)$/\1/')"
    mkdir -p "$bins/$platform"
    case "$archive" in
      *.zip) (cd "$bins/$platform" && unzip -q -o "$archive") ;;
      *) tar -xzf "$archive" -C "$bins/$platform" ;;
    esac
    for binary in "$bins/$platform"/*; do
      scan "$out/binary-$platform-$(basename "$binary").json" -mode=binary "$binary"
      scanned=$((scanned + 1))
    done
    echo "binary scan: $platform"
  done
  [ "$scanned" -gt 0 ] || { echo "vulncheck: --dist '$dist' holds no release archive binaries; nothing was scanned in binary mode" >&2; exit 2; }
fi

python3 - "$out" <<'PY'
import json, pathlib, sys
rows = {}
for report in sorted(pathlib.Path(sys.argv[1]).glob('*.json')):
    text, dec, i = report.read_text(), json.JSONDecoder(), 0
    while i < len(text):
        while i < len(text) and text[i].isspace():
            i += 1
        if i >= len(text):
            break
        obj, i = dec.raw_decode(text, i)
        f = obj.get('finding')
        if not f:
            continue
        level = 'called' if f['trace'][0].get('function') else 'imported'
        row = rows.setdefault(f['osv'], dict(fixed=f.get('fixed_version', ''), called=set(), imported=set()))
        row[level].add(report.stem)
called = {k: v for k, v in rows.items() if v['called']}
print(f'{"advisory":<16} {"fixed in":<12} called from')
for osv, row in sorted(called.items()):
    print(f'{osv:<16} {row["fixed"]:<12} {", ".join(sorted(row["called"]))}')
print(f'{len(rows) - len(called)} more advisories affect a linked module or package, but no scan found a call into them.')
PY

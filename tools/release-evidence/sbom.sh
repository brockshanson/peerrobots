#!/usr/bin/env bash
set -euo pipefail

die() {
  printf 'sbom: %s\n' "$*" >&2
  exit 1
}

usage() {
  printf 'usage: %s <built-peer-binary> [output.json]\n' "${0##*/}" >&2
  exit 64
}

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
  usage
fi

binary="$1"
if [ ! -f "$binary" ]; then
  die "built binary does not exist: $binary"
fi

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
repo="$(cd -- "$script_dir/../.." && pwd -P)"
out="${2:-${binary}.sbom.json}"
if [ -e "$out" ]; then
  die "output already exists: $out (use a new path)"
fi
mkdir -p -- "$(dirname -- "$out")"
out="$(cd -- "$(dirname -- "$out")" && pwd -P)/$(basename -- "$out")"

for required in go python3; do
  command -v "$required" >/dev/null 2>&1 || die "required command not found: $required"
done

export GOCACHE="${GOCACHE:-$repo/.peer-tmp/go-build/release-evidence}"
export GOTMPDIR="${GOTMPDIR:-$repo/.peer-tmp/go-tmp}"
mkdir -p -- "$GOCACHE" "$GOTMPDIR"

scratch="$(mktemp -d "$GOTMPDIR/release-evidence-sbom.XXXXXX")"
cleanup() {
  rm -rf -- "$scratch"
}
trap cleanup EXIT HUP INT TERM

go version -m "$binary" > "$scratch/go-version-m.txt"
go_list_status='completed'
if ! (
  cd -- "$repo"
  env \
    GOFLAGS='' \
    GOENV=off \
    GOWORK=off \
    GO111MODULE=on \
    GOPROXY=off \
    go list -m -json all > "$scratch/go-modules.json"
) 2> "$scratch/go-list.stderr"; then
  go_list_status='unavailable-offline; reconstructed from go.mod and go.sum'
fi

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -- "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 -- "$1" | awk '{print $1}'
  else
    die 'need sha256sum or shasum'
  fi
}

binary_sha256="$(sha256_file "$binary")"
generator='minimal-json'
generator_note='no offline CycloneDX generator (syft) was available; emitted documented minimal JSON'

if command -v syft >/dev/null 2>&1; then
  generated="$scratch/sbom.cdx.json"
  if syft "$repo" -o "cyclonedx-json=$generated"; then
    mv -- "$generated" "$out"
    generator='syft'
    generator_note='CycloneDX JSON emitted by locally installed syft; no registry access was requested'
  else
    generator_note='locally installed syft could not emit CycloneDX JSON offline; emitted documented minimal JSON'
  fi
fi

python3 -c '
import hashlib
import json
from pathlib import Path
import sys

mode, note, out, binary, binary_sha256, modules_path, version_path, lock_path, repo, go_list_status = sys.argv[1:]

def json_stream(path):
    data = Path(path).read_text(encoding="utf-8")
    decoder = json.JSONDecoder()
    index = 0
    while True:
        while index < len(data) and data[index].isspace():
            index += 1
        if index == len(data):
            return
        value, index = decoder.raw_decode(data, index)
        yield value

def sha256(path):
    return "sha256:" + hashlib.sha256(Path(path).read_bytes()).hexdigest()

def module_component(module):
    is_main = bool(module.get("Main"))
    checksum = module.get("Sum") or module.get("GoModSum") or "NOASSERTION"
    return {
        "checksum": sha256(Path(repo) / "go.mod") if is_main else checksum,
        "checksum_algorithm": "sha256" if is_main else ("go.sum h1" if checksum != "NOASSERTION" else "unknown"),
        "ecosystem": "go",
        "license": "LicenseRef-Proprietary" if is_main else "NOASSERTION",
        "name": module.get("Path", "UNKNOWN"),
        "type": "application" if is_main else "library",
        "version": module.get("Version") or "(workspace)",
    }

def npm_name(location, package):
    if package.get("name"):
        return package["name"]
    if location == "":
        return "UNKNOWN"
    return location.split("node_modules/")[-1]

lock = json.loads(Path(lock_path).read_text(encoding="utf-8"))
go_modules = list(json_stream(modules_path))
if go_list_status == "completed" and go_modules:
    components = [module_component(module) for module in go_modules]
else:
    go_mod = Path(repo) / "go.mod"
    root_match = __import__("re").search(r"(?m)^module\s+(\S+)", go_mod.read_text(encoding="utf-8"))
    if not root_match:
        raise SystemExit("sbom: go.mod has no module declaration")
    components = [{
        "checksum": sha256(go_mod),
        "checksum_algorithm": "sha256",
        "ecosystem": "go",
        "license": "LicenseRef-Proprietary",
        "name": root_match.group(1),
        "type": "application",
        "version": "(workspace)",
    }]
    sums = {}
    for line in (Path(repo) / "go.sum").read_text(encoding="utf-8").splitlines():
        pieces = line.split()
        if len(pieces) == 3 and pieces[2].startswith("h1:"):
            name, version, checksum = pieces
            if not version.endswith("/go.mod"):
                sums[(name, version)] = checksum
            else:
                sums.setdefault((name, version[:-7]), checksum)
    for (name, version), checksum in sorted(sums.items()):
        components.append({
            "checksum": checksum,
            "checksum_algorithm": "go.sum h1",
            "ecosystem": "go",
            "license": "NOASSERTION",
            "name": name,
            "type": "library",
            "version": version,
        })
for location, package in lock.get("packages", {}).items():
    checksum = package.get("integrity") or "NOASSERTION"
    components.append({
        "checksum": checksum,
        "checksum_algorithm": "npm integrity" if checksum != "NOASSERTION" else "unknown",
        "ecosystem": "npm",
        "license": package.get("license") or "NOASSERTION",
        "name": npm_name(location, package),
        "type": "application" if location == "" else "library",
        "version": str(package.get("version") or "UNKNOWN"),
    })
components.sort(key=lambda item: (item["ecosystem"], item["name"], item["version"], item["type"]))
provenance = {
    "binary": {
        "go_version_m": Path(version_path).read_text(encoding="utf-8"),
        "name": Path(binary).name,
        "sha256": "sha256:" + binary_sha256,
    },
    "components": components,
    "inputs": {
        "go_mod": "go.mod",
        "go_list_m_json_all": go_list_status,
        "go_sum": "go.sum",
        "npm_lock": "package-lock.json",
    },
    "schema": "peer-release-evidence-sbom-provenance/1",
}
out_path = Path(out)
if mode == "minimal-json":
    document = {
        "binary": provenance["binary"],
        "components": components,
        "format": "minimal-json",
        "generator": {"name": "none", "reason": note},
        "inputs": provenance["inputs"],
        "schema": "peer-release-evidence-sbom/1",
    }
    out_path.write_text(json.dumps(document, indent=2, sort_keys=True) + "\n", encoding="utf-8")
else:
    provenance["cyclonedx_generator"] = {"name": mode, "note": note}
Path(str(out_path) + ".provenance.json").write_text(
    json.dumps(provenance, indent=2, sort_keys=True) + "\n", encoding="utf-8"
)
' "$generator" "$generator_note" "$out" "$binary" "$binary_sha256" "$scratch/go-modules.json" "$scratch/go-version-m.txt" "$repo/package-lock.json" "$repo" "$go_list_status"

if [ "$generator" = minimal-json ]; then
  printf 'sbom: wrote documented minimal JSON to %s\n' "$out"
else
  printf 'sbom: wrote CycloneDX JSON to %s and provenance to %s.provenance.json\n' "$out" "$out"
fi

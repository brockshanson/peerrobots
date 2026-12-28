#!/usr/bin/env bash
set -euo pipefail

usage() {
  printf 'usage: %s <manifest-a.json> <manifest-b.json>\n' "${0##*/}" >&2
  exit 64
}

if [ "$#" -ne 2 ]; then
  usage
fi

for manifest in "$1" "$2"; do
  if [ ! -f "$manifest" ]; then
    printf 'repro-diff: manifest does not exist: %s\n' "$manifest" >&2
    exit 2
  fi
done

command -v python3 >/dev/null 2>&1 || {
  printf 'repro-diff: required command not found: python3\n' >&2
  exit 1
}

python3 -c '
import json
from pathlib import Path
import re
import sys

def load(path):
    try:
        document = json.loads(Path(path).read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as error:
        raise ValueError(f"{path}: unreadable JSON: {error}") from error
    if document.get("schema") != "peer-release-repro/1":
        raise ValueError(f"{path}: schema is not peer-release-repro/1")
    artifacts = document.get("artifacts")
    if not isinstance(artifacts, list):
        raise ValueError(f"{path}: artifacts must be an array")
    result = {}
    for artifact in artifacts:
        if not isinstance(artifact, dict):
            raise ValueError(f"{path}: artifact is not an object")
        name = artifact.get("name")
        digest = artifact.get("sha256")
        if not isinstance(name, str) or not isinstance(digest, str) or not re.fullmatch(r"[0-9a-f]{64}", digest):
            raise ValueError(f"{path}: artifact requires a name and lowercase SHA-256 digest")
        if name in result:
            raise ValueError(f"{path}: duplicate artifact name {name}")
        result[name] = digest
    return document, result

try:
    first, first_artifacts = load(sys.argv[1])
    second, second_artifacts = load(sys.argv[2])
except ValueError as error:
    print(f"FAIL manifest: {error}")
    sys.exit(2)

ok = True
for key in ("commit", "version", "dirty", "release", "source_date_epoch"):
    first_value = first.get("source", {}).get(key)
    second_value = second.get("source", {}).get(key)
    if first_value == second_value:
        print(f"PASS source.{key}: {first_value}")
    else:
        ok = False
        print(f"FAIL source.{key}: A={first_value!r} B={second_value!r}")

for name in sorted(set(first_artifacts) | set(second_artifacts)):
    first_digest = first_artifacts.get(name)
    second_digest = second_artifacts.get(name)
    if first_digest is None:
        ok = False
        print(f"FAIL {name}: absent from manifest A; B={second_digest}")
    elif second_digest is None:
        ok = False
        print(f"FAIL {name}: A={first_digest}; absent from manifest B")
    elif first_digest == second_digest:
        print(f"PASS {name}: {first_digest}")
    else:
        ok = False
        print(f"FAIL {name}: A={first_digest} B={second_digest}")

sys.exit(0 if ok else 1)
' "$1" "$2"

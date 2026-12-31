#!/usr/bin/env bash
set -euo pipefail

case "$*" in
  '') demos=(TestNextReleaseDemo TestNextRelease2Demo) ;;
  --second) demos=(TestNextRelease2Demo) ;;
  *) echo "Usage: $0 [--second]" >&2; exit 2 ;;
esac

cd "$(dirname "$0")/.."
check_space() {
  if [[ "$(df -k . | awk 'NR==2 {print $4}')" -lt 14648438 ]]; then
    printf '%s\n' 'The demo needs at least 15 GB free. Retry when space is available.' >&2
    exit 1
  fi
}

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
export GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOWORK=off GOMAXPROCS=2
export GOFLAGS='-mod=readonly -p=2'
printf '%s\n' 'Local demo · real peer command · stand-in seats and issue tracker · no model calls'
for demo in "${demos[@]}"; do
  check_space
  nice -n 15 go test -p 2 -count=1 -parallel 1 -timeout 4m -run "^${demo}$" -v ./cmd/peer |
    awk -v name="$demo" '$1 == "---" && $2 == "PASS:" && $3 == name {ran=1} {print} END {if (!ran) exit 1}'
done

check_space
printf '\n5  Rename a test in a temporary example and check the mutation table again.\n'
nice -n 15 python3 -I -B - <<'PYTHON'
import json
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

with TemporaryDirectory() as tmp:
    root = Path(tmp)
    tables = root / "tools/floor/mutations"
    tables.mkdir(parents=True)
    (root / "go.mod").write_text("module example.com/demo\n")
    (root / "report.go").write_text("package demo\nconst saved = false\n")
    entry = dict(label="hide a failed save", file="report.go", find="false", replace="true",
                 runner="go", specs=["report_test.go"], expect_fail=["example.com/demo.TestReport"])
    (tables / "sample.json").write_text(json.dumps([entry]))
    for test, expected in [("TestReport", 0), ("TestRenamed", 1)]:
        (root / "report_test.go").write_text(
            'package demo\nimport "testing"\nfunc ' + test + '(t *testing.T) { if saved { t.Fatal() } }\n')
        run = subprocess.run([sys.executable, "-I", "-B", "tools/floor/check_mutation_anchors.py", tmp],
                             stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        print(test, "→", run.stdout.strip())
        if run.returncode != expected or (expected and "TestReport' does not exist" not in run.stdout):
            raise SystemExit("Expected the renamed test alone to fail the check")
PYTHON

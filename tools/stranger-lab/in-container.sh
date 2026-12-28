#!/usr/bin/env bash
set -u -o pipefail

ROOT=/opt/peerrobots
LAB="$ROOT/tools/stranger-lab"
OUTPUT="${STRANGER_LAB_OUTPUT:-/lab/result}"
HOME=/tmp/stranger-lab-home
export HOME
export GOCACHE="$HOME/go-build"
export GOTMPDIR="$HOME/go-tmp"
export TMPDIR="$HOME/tmp"
export TMPPREFIX="$HOME/zsh"
mkdir -p "$OUTPUT" "$HOME" "$GOCACHE" "$GOTMPDIR" "$TMPDIR"

RESULTS_JSONL="$OUTPUT/blocks.jsonl"
RESULTS_JSON="$OUTPUT/blocks.json"
LOG_DIR="$OUTPUT/logs"
: > "$RESULTS_JSONL"
mkdir -p "$LOG_DIR"

record() {
  local id=$1 source=$2 heading=$3 status=$4 exit_code=$5 log=$6 started=$7 ended=$8
  STRANGER_LAB_BLOCK_ID="$id" STRANGER_LAB_SOURCE="$source" STRANGER_LAB_HEADING="$heading" \
    STRANGER_LAB_STATUS="$status" STRANGER_LAB_EXIT_CODE="$exit_code" STRANGER_LAB_LOG="$log" \
    STRANGER_LAB_STARTED="$started" STRANGER_LAB_ENDED="$ended" STRANGER_LAB_RESULT_FILE="$RESULTS_JSONL" \
    python3 -c 'import json, os; value={"id":os.environ["STRANGER_LAB_BLOCK_ID"],"source":os.environ["STRANGER_LAB_SOURCE"],"heading":os.environ["STRANGER_LAB_HEADING"],"status":os.environ["STRANGER_LAB_STATUS"],"exit_code":int(os.environ["STRANGER_LAB_EXIT_CODE"]),"log":os.environ["STRANGER_LAB_LOG"],"started_at":os.environ["STRANGER_LAB_STARTED"],"ended_at":os.environ["STRANGER_LAB_ENDED"]}; open(os.environ["STRANGER_LAB_RESULT_FILE"], "a", encoding="utf-8").write(json.dumps(value, sort_keys=True)+"\n")'
}

run_lab_check() {
  local id=$1 source=$2 heading=$3
  shift 3
  local log="$LOG_DIR/${id}.log" status=0 started ended
  started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  "$@" >"$log" 2>&1 || status=$?
  ended=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  if [[ "$status" == 0 ]]; then
    record "$id" "$source" "$heading" pass "$status" "$log" "$started" "$ended"
  else
    record "$id" "$source" "$heading" fail "$status" "$log" "$started" "$ended"
  fi
}

RELEASE_ARTIFACTS=/lab/release-artifacts
if [ -d "$RELEASE_ARTIFACTS" ]; then
  cp "$RELEASE_ARTIFACTS"/install.sh "$RELEASE_ARTIFACTS"/SHA256SUMS "$RELEASE_ARTIFACTS"/peer_*.tar.gz "$ROOT/"
fi

python3 "$LAB/extract.py" --root "$ROOT" --output "$OUTPUT/extracted.sh" --manifest "$OUTPUT/manifest.json" > "$OUTPUT/extract-summary.json"

CODEX_ONLY=/tmp/stranger-lab-codex-only
mkdir -p "$CODEX_ONLY"
ln -sf "$LAB/stubs/codex" "$CODEX_ONLY/codex"
export PATH="$CODEX_ONLY:$PATH"
export STRANGER_LAB_RESULT_FILE="$RESULTS_JSONL"
export STRANGER_LAB_LOG_DIR="$LOG_DIR"
export STRANGER_LAB_WORKDIR="$ROOT"
run_lab_check document-fences "README.md + SETUP.md" "selected runnable fences" bash "$OUTPUT/extracted.sh"

stub_contract() {
  "$LAB/stubs/codex" --version
  "$LAB/stubs/codex" exec --json 'offline probe' | python3 -c 'import json,sys; events=[json.loads(x) for x in sys.stdin if x.strip()]; assert events[-1]["type"] == "turn.completed"'
  "$LAB/stubs/agy" --version
  "$LAB/stubs/agy" -p 'offline probe' --output-format json | python3 -c 'import json,sys; assert json.load(sys.stdin)["status"] == "SUCCESS"'
  "$LAB/stubs/claude" --version
  "$LAB/stubs/claude" --print --output-format stream-json 'offline probe' | python3 -c 'import json,sys; events=[json.loads(x) for x in sys.stdin if x.strip()]; assert events[-1]["subtype"] == "success"'
}
run_lab_check stub-contract "tools/stranger-lab/stubs" "all seat stubs answer their offline contracts" stub_contract

build_dev_binaries() {
  GOBIN="$HOME/.local/peer-dev/bin" go install -C "$ROOT" -trimpath -buildvcs=false ./cmd/peer ./cmd/peer-setup
}
run_lab_check dev-build "docs/install.md pre-release source export" "go install builds peer + peer-setup to \$HOME/.local/peer-dev/bin" build_dev_binaries

dry_ask() {
  local project
  project=$(mktemp -d /tmp/stranger-lab-project.XXXXXX)
  git -C "$project" init --quiet
  (
    cd "$project"
    PEERROBOTS_DIR="$project/.peerrobots" "$HOME/.local/peer-dev/bin/peer" ask codex \
      'Return the Stranger Lab canned answer only.'
  )
}
run_lab_check dry-ask "lab-owned smoke" "installed peer ask codex with the offline Codex stub" dry_ask

STRANGER_LAB_RESULTS_JSONL="$RESULTS_JSONL" STRANGER_LAB_RESULTS_JSON="$RESULTS_JSON" \
  python3 -c 'import json, os; rows=[json.loads(line) for line in open(os.environ["STRANGER_LAB_RESULTS_JSONL"], encoding="utf-8") if line.strip()]; result={"schema":"stranger-lab-results.v1","passed":sum(x["status"]=="pass" for x in rows),"failed":sum(x["status"]=="fail" for x in rows),"blocks":rows}; json.dump(result, open(os.environ["STRANGER_LAB_RESULTS_JSON"], "w", encoding="utf-8"), indent=2, sort_keys=True); print(json.dumps({"passed":result["passed"],"failed":result["failed"]}, sort_keys=True))' \
  | tee "$OUTPUT/summary.json"

if python3 -c 'import json, sys; sys.exit(0 if json.load(open(sys.argv[1], encoding="utf-8"))["failed"] == 0 else 1)' "$RESULTS_JSON"; then
  exit 0
fi
exit 2

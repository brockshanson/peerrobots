#!/usr/bin/env bash
# Needs node >= 18. Prefers local node_modules/.bin/mcpb, falling back to
# npx (PEER_MCPB_BIN overrides both).
set -euo pipefail

MCPB_VERSION=2.1.2

fail() { printf 'build-mcpb: %s\n' "$*" >&2; exit 1; }

allow_placeholders=0
positional=()
for arg in "$@"; do
  case "$arg" in
    --allow-placeholders) allow_placeholders=1 ;;
    *) positional+=("$arg") ;;
  esac
done
[ "${#positional[@]}" -eq 2 ] || fail 'usage: build.sh [--allow-placeholders] VERSION OUT_DIR'
version="${positional[0]#v}"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$ ]] || fail "VERSION must be semver, got '${positional[0]}'"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "$here/../.." && pwd)"
out="${positional[1]}"
mkdir -p "$out"
out="$(cd "$out" && pwd)"

command -v node >/dev/null || fail 'node not found'
mcpb_bin="${PEER_MCPB_BIN:-$root/node_modules/.bin/mcpb}"
if [ ! -x "$mcpb_bin" ]; then
  mcpb_bin=""
  command -v npx >/dev/null || fail 'node_modules/.bin/mcpb not found (run npm ci) and npx not found'
fi

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/server"
cp "$here/server/launch.mjs" "$stage/server/launch.mjs"
cp "$root/LICENSE" "$stage/LICENSE"
[ -f "$here/icon.png" ] && cp "$here/icon.png" "$stage/icon.png"

if ! node -e '
  const fs = require("fs");
  const path = require("path");
  const [src, dst, version, allowPlaceholders] = process.argv.slice(1);
  // Assembled from parts so this gate never spells a cut-time marker itself:
  // the snapshot refuses any tree that still contains one literally.
  const OWNER_ACCEPT = ["OWNER", "ACCEPT:"].join("-");
  const REMOTE_URL_PLACEHOLDER = ["PUBLIC", "REMOTE", "URL"].join("-");
  const m = JSON.parse(fs.readFileSync(src, "utf8"));
  m.version = version;
  m.server.mcp_config.env.PEER_MIN_VERSION = version;
  if (fs.existsSync(path.join(path.dirname(dst), "icon.png"))) m.icon = "icon.png";

  const unstamped = [];
  if (typeof m.author?.name === "string" && m.author.name.includes(OWNER_ACCEPT)) unstamped.push("author.name");
  if (typeof m.repository?.url === "string" && m.repository.url.includes(REMOTE_URL_PLACEHOLDER)) unstamped.push("repository.url");
  if (unstamped.length) {
    if (allowPlaceholders !== "1") {
      process.stderr.write(
        "build-mcpb: manifest.json still carries an unsigned owner placeholder in " + unstamped.join(", ") + "; " +
        "releases are built from the stamped public snapshot checkout, not this private trunk. " +
        "Pass --allow-placeholders for a rehearsal build only.\n",
      );
      process.exit(1);
    }
    // Rehearsal only, staged copy only: mcpb validate rejects the literal
    // remote-URL marker as an invalid URL; author.name'"'"'s placeholder
    // validates fine as an ordinary (long) string, so it is left as-is.
    if (typeof m.repository?.url === "string" && m.repository.url.includes(REMOTE_URL_PLACEHOLDER)) {
      m.repository.url = "https://example.invalid/peer";
    }
  }
  fs.writeFileSync(dst, JSON.stringify(m, null, 2) + "\n");
' "$here/manifest.json" "$stage/manifest.json" "$version" "$allow_placeholders"; then
  exit 1
fi

mcpb() { if [ -n "$mcpb_bin" ]; then "$mcpb_bin" "$@"; else npx --yes "@anthropic-ai/mcpb@$MCPB_VERSION" "$@"; fi; }
mcpb validate "$stage/manifest.json"
mcpb pack "$stage" "$out/peer.mcpb"

if command -v sha256sum >/dev/null; then
  (cd "$out" && sha256sum peer.mcpb > peer.mcpb.sha256)
else
  (cd "$out" && shasum -a 256 peer.mcpb > peer.mcpb.sha256)
fi
printf 'build-mcpb: wrote %s/peer.mcpb (version %s, unsigned)\n' "$out" "$version"

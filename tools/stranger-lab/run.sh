#!/usr/bin/env bash
set -euo pipefail

usage() {
  printf 'usage: %s <ubuntu-24.04|debian-12|fedora-41> [output-directory]\n' "${0##*/}" >&2
}

if [[ $# -lt 1 || $# -gt 2 ]]; then
  usage
  exit 64
fi

distro=$1
case "$distro" in
  ubuntu-24.04|debian-12|fedora-41) ;;
  *)
    usage
    exit 64
    ;;
esac

LAB_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
REPO_ROOT="$(cd -- "$LAB_DIR/../.." && pwd -P)"
output=${2:-"$LAB_DIR/results/${distro}-$(date -u +%Y%m%dT%H%M%SZ)"}
output="$(mkdir -p "$output" && cd -- "$output" && pwd -P)"
chmod 0777 "$output"

if ! command -v docker >/dev/null 2>&1; then
  printf 'stranger-lab: docker is required but not on PATH\n' >&2
  exit 69
fi

release_pretty_tag="$(sed -n 's#.*/releases/download/\(v[0-9.]*\)/install\.sh.*#\1#p' "$REPO_ROOT/README.md" | head -1)"
[ -n "$release_pretty_tag" ] || { printf 'stranger-lab: README.md names no release to install\n' >&2; exit 1; }
release_tag="v0.0.0-rc.$(date -u +%s)"
release_src_dir=
release_signing_dir=
release_dir=
release_stage_dir=
cleanup_release() {
  [ -z "$release_src_dir" ] || rm -rf "$release_src_dir"
  [ -z "$release_signing_dir" ] || rm -rf "$release_signing_dir"
  [ -z "$release_dir" ] || rm -rf "$release_dir"
  [ -z "$release_stage_dir" ] || rm -rf "$release_stage_dir"
}
trap cleanup_release EXIT

# README block-001's download is unreachable here, so build and sign a local release under the label it pins; the throwaway tag goes on a disposable clone, since a real tag is shared by every worktree.
release_src_dir="$(mktemp -d "${TMPDIR:-/tmp}/stranger-lab-src.XXXXXX")/src"
git clone --no-hardlinks --quiet "$REPO_ROOT" "$release_src_dir"
git -C "$release_src_dir" checkout --quiet "$(git -C "$REPO_ROOT" rev-parse HEAD)"
git -C "$release_src_dir" tag "$release_tag" HEAD
release_signing_dir="$(mktemp -d "${TMPDIR:-/tmp}/stranger-lab-signing.XXXXXX")"
ssh-keygen -q -t ed25519 -N '' -C 'stranger-lab-throwaway' -f "$release_signing_dir/throwaway_ed25519"
release_dir="$(mktemp -d "${TMPDIR:-/tmp}/stranger-lab-release.XXXXXX")/out"
python3 "$release_src_dir/tools/release/package.py" \
  --tag "$release_tag" \
  --binaries-only \
  --signing-key "$release_signing_dir/throwaway_ed25519" \
  --out "$release_dir"

docker_arch="$(docker version --format '{{.Server.Arch}}')"
case "$docker_arch" in
  amd64|arm64) ;;
  *)
    printf 'stranger-lab: unsupported docker server arch %s\n' "$docker_arch" >&2
    exit 1
    ;;
esac
built_archive="$release_dir/peer_${release_tag}_linux_${docker_arch}.tar.gz"
[ -f "$built_archive" ] || { printf 'stranger-lab: missing built archive %s\n' "$built_archive" >&2; exit 1; }

release_stage_dir="$(mktemp -d "${TMPDIR:-/tmp}/stranger-lab-stage.XXXXXX")"
staged_archive="$release_stage_dir/peer_${release_pretty_tag}_linux_${docker_arch}.tar.gz"
cp "$built_archive" "$staged_archive"
sed "s/^release_version=.*/release_version=$release_pretty_tag/" "$release_dir/install.sh" > "$release_stage_dir/install.sh"
sed "s/_${release_tag}_/_${release_pretty_tag}_/g" "$release_dir/SHA256SUMS" > "$release_stage_dir/SHA256SUMS"
ssh-keygen -q -Y sign -f "$release_signing_dir/throwaway_ed25519" -n peerrobots-release "$release_stage_dir/SHA256SUMS"
printf 'release@peerrobots %s\n' "$(cat "$release_signing_dir/throwaway_ed25519.pub")" > "$release_stage_dir/allowed_signers"
chmod -R a+rX "$release_stage_dir"

image="peerrobots-stranger-lab:${distro}"
docker build --file "$LAB_DIR/Dockerfile.${distro}" --tag "$image" "$REPO_ROOT"
docker run --rm --network none \
  --volume "$output:/lab/result" \
  --volume "$release_stage_dir:/lab/release-artifacts:ro" \
  "$image"

printf 'stranger-lab: results written to %s\n' "$output"

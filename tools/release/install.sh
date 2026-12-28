#!/usr/bin/env bash
# Run a reviewed local copy, never pipe a download into a shell.
set -euo pipefail
fail() { printf 'install: %s\n' "$*" >&2; exit 1; }
release_version=
usage='usage: bash install.sh [VERSION HTTPS_BASE_URL_OR_LOCAL_ARTIFACT_DIR]'
if [ "$#" = 0 ]; then
  [ -n "$release_version" ] || fail "this copy names no release; $usage"
  set -- "$release_version" "https://github.com/brockshanson/peerrobots/releases/download/$release_version"
fi
[ "$#" = 2 ] || fail "$usage"
version="$1"; base="$2"; product="${PRODUCT:-peer}"
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$ ]] || fail 'invalid release version'
[[ "$product" =~ ^[a-z][a-z0-9-]*$ ]] || fail 'invalid product name'
case "$(uname -s)" in Darwin) os=darwin ;; Linux) os=linux ;; *) fail 'use install.ps1 for native Windows' ;; esac
case "$(uname -m)" in arm64|aarch64) arch=arm64 ;; x86_64|amd64) arch=amd64 ;; *) fail 'unsupported architecture' ;; esac
artifact="${product}_${version}_${os}_${arch}.tar.gz"
tmp="$(mktemp -d "${TMPDIR:-/tmp}/peer-install.XXXXXXXX")"
stage=
cleanup() {
  rm -rf "$tmp"
  if [ -n "$stage" ]; then rm -rf "$stage"; fi
}
trap cleanup EXIT
download() { curl --fail --location --proto '=https' --proto-redir '=https' --silent --show-error "$1" -o "$2"; }
fetch() {
  case "$base" in
    https://*) download "$base/$1" "$tmp/$1" ;;
    *://*) fail 'only HTTPS or a local artifact directory is supported' ;;
    *) cp "$base/$1" "$tmp/$1" ;;
  esac
}
fetch SHA256SUMS; fetch "$artifact"
if ! command -v ssh-keygen >/dev/null; then
  printf 'install: SHA256SUMS signature not checked: ssh-keygen not found (see docs/verify-a-download.md)\n' >&2
elif [ -n "${PEER_ALLOWED_SIGNERS:-}" ]; then
  cp "$PEER_ALLOWED_SIGNERS" "$tmp/allowed_signers" || fail 'cannot read PEER_ALLOWED_SIGNERS'
elif [[ "$base" =~ ^https://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/releases/download/([^/]+)$ ]]; then
  [ "${BASH_REMATCH[3]}" = "$version" ] || fail 'release URL tag does not match VERSION'
  download "https://raw.githubusercontent.com/${BASH_REMATCH[1]}/${BASH_REMATCH[2]}/refs/tags/$version/allowed_signers" "$tmp/allowed_signers" \
    || fail 'cannot download allowed_signers from the release tag; nothing installed'
elif [ "${base#https://}" != "$base" ]; then
  fail 'cannot find allowed_signers for this release URL; set PEER_ALLOWED_SIGNERS'
else
  printf 'install: SHA256SUMS signature not checked: no allowed_signers given (set PEER_ALLOWED_SIGNERS)\n' >&2
fi
if [ -f "$tmp/allowed_signers" ]; then
  fetch SHA256SUMS.sig || fail 'cannot read SHA256SUMS.sig; nothing installed'
  verdict="$(ssh-keygen -Y verify -f "$tmp/allowed_signers" -I release@peerrobots -n peerrobots-release \
    -s "$tmp/SHA256SUMS.sig" < "$tmp/SHA256SUMS" 2>&1)" || fail "SHA256SUMS signature does not verify; nothing installed: ${verdict//$'\n'/; }"
  printf 'install: SHA256SUMS signature verified (release@peerrobots)\n' >&2
fi
expected="$(awk -v name="$artifact" '$2 == name {print $1}' "$tmp/SHA256SUMS")"
[[ "$expected" =~ ^[a-f0-9]{64}$ ]] || fail 'missing, duplicate, or malformed checksum'
if command -v sha256sum >/dev/null; then actual="$(sha256sum "$tmp/$artifact")"; else actual="$(shasum -a 256 "$tmp/$artifact")"; fi
[ "${actual%% *}" = "$expected" ] || fail 'checksum mismatch; nothing installed'
entries="$(tar -tzf "$tmp/$artifact" | LC_ALL=C sort)"
[ "$entries" = "$(printf '%s\n%s\n' "$product" "$product-setup" | LC_ALL=C sort)" ] || fail 'unexpected archive members'
tar -tvzf "$tmp/$artifact" | awk 'substr($0,1,1) != "-" {exit 1}' || fail 'archive must contain only regular files'
mkdir "$tmp/unpack"
tar -xzf "$tmp/$artifact" -C "$tmp/unpack"
for name in "$product" "$product-setup"; do
  [ -f "$tmp/unpack/$name" ] && [ ! -L "$tmp/unpack/$name" ] || fail 'expected regular executable'
done
is_peer() { LC_ALL=C grep -qF 'github.com/peerrobots/peerrobots/cmd/peer' "$1"; }
dest="${BINDIR:-$HOME/.local/bin}"
[[ "$dest" = /* ]] || fail 'BINDIR must be absolute'
mkdir -p "$dest"
stage="$(mktemp -d "$dest/.install.XXXXXXXX")"
for name in "$product" "$product-setup"; do
  install -m 755 "$tmp/unpack/$name" "$stage/$name"
  if [ -e "$dest/$name" ] || [ -L "$dest/$name" ]; then
    [ -f "$dest/$name" ] && [ ! -L "$dest/$name" ] || fail "expected a regular file at $dest/$name"
    is_peer "$dest/$name" || fail "$dest/$name is another program; move it, or set BINDIR to another folder. Nothing was installed"
    cp -p "$dest/$name" "$stage/$name.prev"
  fi
  [ ! -d "$dest/$name.prev" ] || fail "expected a file or absent backup at $dest/$name.prev"
  [ ! -e "$dest/$name.prev" ] || is_peer "$dest/$name.prev" || fail "$dest/$name.prev is not a peer backup; move it, or set BINDIR to another folder. Nothing was installed"
done
for name in "$product" "$product-setup"; do
  if [ -f "$stage/$name.prev" ]; then
    mv -f "$stage/$name.prev" "$dest/$name.prev"
  else
    rm -f "$dest/$name.prev"
  fi
done
for name in "$product" "$product-setup"; do
  mv -f "$stage/$name" "$dest/$name"
done
printf 'Installed in %s\nThe release checksums are signed; the programs themselves are not.\nUse this absolute MCP command in GUI config: %s/%s\n' "$dest" "$dest" "$product"
userns="$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null || true)"
if [ "$userns" = 1 ]; then
  printf 'Ubuntu needs one more step. After you install the seats you want, run:\n  %s/%s-setup ubuntu\n' "$dest" "$product"
fi

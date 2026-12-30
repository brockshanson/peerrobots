#!/usr/bin/env bash
set -eu
artifacts=/lab/release-artifacts
url='' out='' remote_name=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out=$2; shift ;;
    --proto|--proto-redir) shift ;;
    --*) ;;
    -*O*) remote_name=1 ;;
    -*) ;;
    *) url=$1 ;;
  esac
  shift
done
case "$url" in
  https://github.com/brockshanson/peerrobots/releases/download/*|https://raw.githubusercontent.com/brockshanson/peerrobots/*/allowed_signers) ;;
  *) printf 'curl: (6) the lab has no network: %s\n' "$url" >&2; exit 6 ;;
esac
name=${url##*/}
[ "$remote_name" = 0 ] || out=$name
[ -f "$artifacts/$name" ] || { printf 'curl: (22) 404: %s\n' "$url" >&2; exit 22; }
cp "$artifacts/$name" "$out"

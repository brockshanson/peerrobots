#!/usr/bin/env bash
set -eu
usage="usage: rough.sh <command...>
Runs a command on a computer unlike the one a test was written on: the temporary
folder is a link with a space in its name, the home folder is empty and holds no
Git identity, and the locale, time zone and Git's system settings differ. Tests
that lean on the machine fail here."
[ "$#" -ge 1 ] || { echo "$usage" >&2; exit 2; }
here="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
mkdir -p "${ROUGH_DIR:=$HOME/.cache/rough}"
base="$(mktemp -d "$(cd -- "$ROUGH_DIR" && pwd -P)/XXXX")"
trap 'chmod -R u+w "$base" 2>/dev/null; rm -rf "$base"' EXIT
mkdir -p "$base/real temp" "$base/home"
ln -s "$base/real temp" "$base/t"
export TMPDIR="$base/t" LC_ALL=C TZ=Pacific/Chatham
export GIT_CONFIG_NOSYSTEM=1
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
"$here/signed-out.sh" "$base/home" "$@"

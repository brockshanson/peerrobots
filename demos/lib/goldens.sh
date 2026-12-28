#!/usr/bin/env bash
# Shared hashing helpers for demo render and verification.  The digest is over
# names and bytes, so a renamed, added, removed, or changed frame all count.

sha256_stream() {
  local hasher
  if command -v shasum >/dev/null 2>&1; then
    hasher=(shasum -a 256)
  elif command -v sha256sum >/dev/null 2>&1; then
    hasher=(sha256sum)
  else
    echo "demo hash: no SHA-256 command (need shasum or sha256sum)" >&2
    return 1
  fi
  "${hasher[@]}" | awk '{print $1}'
}

sha256_file() { # sha256_file <path>
  [ "$#" -eq 1 ] || {
    echo "sha256_file: expected one path" >&2
    return 2
  }
  sha256_stream < "$1"
}

goldens_hash() { # goldens_hash <demos-dir>
  [ "$#" -eq 1 ] || {
    echo "goldens_hash: expected demos directory" >&2
    return 2
  }
  (
    cd "$1" || return 1
    LC_ALL=C find expected -type f -name '*.txt' -print | LC_ALL=C sort |
      while IFS= read -r path; do
        printf '%s\n' "$path"
        cat "$path"
      done
  ) | sha256_stream
}

hero_provenance() { # hero_provenance <demos-dir>
  local gif
  printf 'HERO_EXPECTED_SHA256=%s\n' "$(goldens_hash "$1/hero")"
  printf 'HERO_SCENE_SHA256=%s\n' "$(cat "$1/hero/index.html" "$1/hero/build-lines.mjs" | sha256_stream)"
  for gif in hero-light.gif hero-dark.gif; do
    printf 'HERO_GIF_SHA256_%s=%s\n' "$gif" "$(sha256_file "$1/out/$gif")"
  done
}

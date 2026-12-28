#!/usr/bin/env bash
# Split out of demos/verify.sh for testability; callers set DEMOS and want_tag (or "unknown"), and source lib/goldens.sh first.

provenance_value() { # provenance_value <key>
  awk -F= -v key="$1" '$1 == key { print substr($0, length(key) + 2); exit }' "$DEMOS/out/provenance.txt"
}

gifs_match_goldens() {
  local current recorded fixture_tag gif recorded_gif current_gif
  if ! current="$(goldens_hash "$DEMOS")"; then
    echo "WARNING: GIF freshness cannot be checked: golden SHA-256 unavailable." >&2
    return 1
  fi
  if [ ! -f "$DEMOS/out/provenance.txt" ]; then
    echo "WARNING: GIF provenance is missing; rerender with: bash demos/render.sh" >&2
    return 1
  fi
  recorded="$(provenance_value EXPECTED_SHA256)"
  fixture_tag="$(provenance_value PEER_DEMO_FIXTURE_TAG)"
  if [ -z "$recorded" ] || [ "$recorded" != "$current" ]; then
    {
      echo "WARNING: GIF provenance does not match the current goldens."
      echo "         recorded=${recorded:-<missing>} current=$current fixture_tag=${fixture_tag:-<missing>}"
      echo "         Rebuild/verify the fixture, then rerender with: bash demos/render.sh"
    } >&2
    return 1
  fi
  if [ "$want_tag" = "unknown" ]; then
    echo "WARNING: GIF freshness cannot be checked: no release tag to compare provenance against." >&2
    return 1
  fi
  if [ "${fixture_tag:-}" != "$want_tag" ]; then
    {
      echo "WARNING: GIF provenance is from a different release than this checkout."
      echo "         recorded fixture_tag=${fixture_tag:-<missing>} release=$want_tag"
      echo "         Rebuild the fixture, then rerender with: bash demos/render.sh"
    } >&2
    return 1
  fi
  for gif in install-to-first-result.gif peer-status-tour.gif; do
    if [ ! -f "$DEMOS/out/$gif" ]; then
      echo "WARNING: GIF provenance is incomplete: missing $gif; rerender with: bash demos/render.sh" >&2
      return 1
    fi
    recorded_gif="$(provenance_value "GIF_SHA256_$gif")"
    current_gif="$(sha256_file "$DEMOS/out/$gif")" || return 1
    if [ -z "$recorded_gif" ] || [ "$recorded_gif" != "$current_gif" ]; then
      {
        echo "WARNING: GIF provenance does not match the rendered $gif."
        echo "         recorded=${recorded_gif:-<missing>} current=$current_gif"
        echo "         Rerender with: bash demos/render.sh"
      } >&2
      return 1
    fi
  done
  echo "GIF provenance: goldens=$current fixture_tag=${fixture_tag:-<missing>}"
}

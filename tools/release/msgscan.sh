#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'EOF'
msgscan.sh lints/leak-scans a commit/tag message or PR title/body before it
reaches a public surface (internal/snapshot's deny-scan covers the tree, not
this text).

Usage: msgscan.sh [--public] [--kind commit|tag|pr-title|pr-body] [--markers FILE] [FILE|-]
       msgscan.sh [--public] [--require-signed] [--markers FILE] [--repo DIR] --rev REV

  FILE|-            message text to scan (default stdin); git '# ...' lines
                    are ignored, so this doubles as a commit-msg hook.
  --rev REV         scan a commit/tag's message and author/committer (or
                    tagger) identity, and, for a tag, its commit too.
  --public          promote style/leak findings to errors; refuse private trailers.
  --require-signed  with --rev: require a signature (presence only, not verified).
  --markers FILE    extra deny markers, also read from $PEER_DENY_MARKERS_FILE
                    and internal/snapshot/denyscan.go's DefaultMarkers, if present.
  --repo DIR        repository used for --rev; defaults to the current directory.

Exit: 0 clean, 1 findings, 2 usage error.
EOF
}

SUBJECT_MAX=72
public=0
require_signed=0
kind=commit
rev=""
markers_file="${PEER_DENY_MARKERS_FILE:-}"
repo_dir=""
input="-"

die_usage() { echo "msgscan: $*" >&2; exit 2; }

while [ $# -gt 0 ]; do
  case "$1" in
    --public) public=1 ;;
    --require-signed) require_signed=1 ;;
    --kind) [ $# -ge 2 ] || die_usage "--kind needs a value"; kind="$2"; shift ;;
    --rev) [ $# -ge 2 ] || die_usage "--rev needs a value"; rev="$2"; shift ;;
    --markers) [ $# -ge 2 ] || die_usage "--markers needs a value"; markers_file="$2"; shift ;;
    --repo) [ $# -ge 2 ] || die_usage "--repo needs a value"; repo_dir="$2"; shift ;;
    -h|--help) usage; exit 0 ;;
    --) shift; [ $# -gt 0 ] && input="$1"; break ;;
    -) input="-" ;;
    -*) die_usage "unknown flag: $1" ;;
    *) input="$1" ;;
  esac
  shift
done

case "$kind" in commit|tag|pr-title|pr-body) ;; *) die_usage "bad --kind: $kind" ;; esac
[ -z "$markers_file" ] || [ -r "$markers_file" ] || die_usage "markers file not readable: $markers_file"
[ -z "$repo_dir" ] || [ -d "$repo_dir" ] || die_usage "repository is not a directory: $repo_dir"
if [ "$require_signed" = 1 ] && [ -z "$rev" ]; then die_usage "--require-signed needs --rev"; fi

git_in_repo() {
  if [ -n "$repo_dir" ]; then
    git -C "$repo_dir" "$@"
  else
    git "$@"
  fi
}

tmp="$(mktemp -d "${TMPDIR:-/tmp}/msgscan.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT

errors=0
warnings=0
err()  { echo "ERROR [$1] $2" >&2; errors=$((errors + 1)); }
warn() { echo "WARN  [$1] $2" >&2; warnings=$((warnings + 1)); }
# Private commits may legitimately name hosts/sessions; only "merge:" and empty input are errors on both surfaces.
style() { if [ "$public" = 1 ]; then err "$@"; else warn "$@"; fi; }
leak() { style "$@"; }

markers="$tmp/markers"
: > "$markers"
repo_root="$(git_in_repo rev-parse --show-toplevel 2>/dev/null || pwd)"
denyscan="$repo_root/internal/snapshot/denyscan.go"
if [ -r "$denyscan" ]; then
  sed -n '/^var DefaultMarkers = \[\]string{/,/^}/p' "$denyscan" \
    | sed -n 's/^[[:space:]]*"\([^"]*\)",.*$/\1/p' >> "$markers"
fi
if [ -n "$markers_file" ]; then
  sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' "$markers_file" \
    | grep -v -e '^#' -e '^$' >> "$markers" || true
fi
grep '/' "$markers" | tr '/' '-' >> "$markers" || true

cat > "$tmp/patterns" <<'EOF'
claude-session-url	claude\.ai/code/session_[A-Za-z0-9]+
claude-private-link	claude\.ai/(artifact|project|code/project|chat)/
claude-thread-id	(^|[^A-Za-z0-9])(chan|cmsg|cse|session)_0[0-9A-Za-z]{10,}
private-ipv4	(^|[^0-9.])(10\.[0-9]{1,3}|192\.168|172\.(1[6-9]|2[0-9]|3[01]))\.[0-9]{1,3}\.[0-9]{1,3}([^0-9]|$)
loopback-port	127\.0\.0\.1:[0-9]{2,5}
home-path-mac	/Users/[A-Za-z0-9._-]+/
home-path-linux	/home/[A-Za-z0-9._-]+/
home-path-win	[A-Za-z]:\\+Users\\+[A-Za-z0-9._ -]+
mdns-host	[A-Za-z0-9-]+\.(local|lan|internal|home\.arpa)([^A-Za-z0-9-]|$)
windows-hostname	DESKTOP-[A-Z0-9]{6,}
private-tmp	/private/(tmp|var)/
EOF
email_ok='(users\.noreply\.github\.com|noreply@anthropic\.com|noreply@github\.com|@example\.(com|org|net|invalid))$'

lower() { tr '[:upper:]' '[:lower:]'; }

scan_text() {
  label="$1"; k="$2"; f="$3"
  body="$tmp/body"
  sed -e '/^# ------------------------ >8 ------------------------$/,$d' -e '/^#/d' "$f" > "$body"

  if [ ! -s "$body" ] || ! grep -q '[^[:space:]]' "$body"; then
    err "$label:empty" "no text to scan"
    return
  fi
  subject="$(grep -m1 '[^[:space:]]' "$body")"

  case "$k" in
    commit|tag|pr-title)
      len=${#subject}
      [ "$len" -le "$SUBJECT_MAX" ] || style "$label:subject-length" "subject is $len chars (max $SUBJECT_MAX): $subject"
      case "$subject" in
        merge:*|Merge:*) err "$label:merge-prefix" "subject starts with 'merge:'; the private remote's pre-receive rejects it, use 'chore(merge):'" ;;
      esac
      case "$subject" in *.) style "$label:subject-period" "subject ends with a period" ;; esac
      if printf '%s\n' "$subject" | grep -Eq '(^|[^A-Za-z0-9])PeerRobots-[a-z0-9]+(\.[0-9]+)*'; then
        style "$label:tracker-in-subject" "tracker id in subject; move it to a 'Refs:' trailer"
      fi
      ;;
  esac
  if [ "$k" = commit ] || [ "$k" = tag ]; then
    second="$(sed -n '2p' "$body")"
    [ -z "$second" ] || style "$label:blank-line" "line 2 must be blank (subject, blank line, body)"
    long="$(awk -v m=100 'NR>2 && length($0)>m && $0 !~ /https?:\/\// {c++} END{print c+0}' "$body")"
    [ "$long" = 0 ] || warn "$label:body-wrap" "$long body line(s) over 100 chars; wrap at 72 unless it is a URL or quoted output"
  fi

  if [ "$public" = 1 ]; then
    if grep -Eqi '^Claude-Session:' "$body"; then err "$label:private-trailer" "Claude-Session trailer links a private session"; fi
    if grep -Eq '(^|[^A-Za-z0-9])PeerRobots-[a-z0-9]+' "$body"; then
      warn "$label:tracker-id" "tracker ids resolve to nothing publicly (beads do not publish)"
    fi
  fi

  while IFS="$(printf '\t')" read -r plabel pat; do
    [ -n "$plabel" ] || continue
    hits="$(grep -Ein -e "$pat" "$body" || true)"
    if [ -n "$hits" ]; then
      leak "$label:$plabel" "line(s) $(printf '%s\n' "$hits" | cut -d: -f1 | tr '\n' ',' | sed 's/,$//')"
    fi
  done < "$tmp/patterns"

  grep -Eon '[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}' "$body" > "$tmp/emails" || true
  while IFS= read -r e; do
    addr="${e#*:}"
    printf '%s\n' "$addr" | grep -Eqi "$email_ok" && continue
    leak "$label:email" "line ${e%%:*}: non-noreply address"
  done < "$tmp/emails"

  # marker text itself is never echoed, so this output is safe to paste publicly
  if [ -s "$markers" ]; then
    n=0
    while IFS= read -r m; do
      [ -n "$m" ] || continue
      n=$((n + 1))
      lines="$(lower < "$body" | grep -Fn -e "$(printf '%s' "$m" | lower)" | cut -d: -f1 | tr '\n' ',' | sed 's/,$//' || true)"
      [ -z "$lines" ] || leak "$label:marker#$n" "deny marker #$n on line(s) $lines"
    done < "$markers"
  fi
}

scan_identity() {
  label="$1"; ident="$2"
  printf '%s\n' "$ident" > "$tmp/ident"
  email="$(printf '%s' "$ident" | sed -n 's/.*<\(.*\)>.*/\1/p')"
  if [ -n "$email" ] && ! printf '%s\n' "$email" | grep -Eqi "$email_ok"; then
    style "$label:identity-email" "identity email is not a noreply address"
  fi
  if [ -s "$markers" ]; then
    lower < "$markers" > "$tmp/markers.lc"
    lower < "$tmp/ident" > "$tmp/ident.lc"
    rc=0; grep -Fqf "$tmp/markers.lc" "$tmp/ident.lc" || rc=$?
    if [ "$rc" -eq 0 ]; then
      leak "$label:identity-marker" "identity contains a deny marker"
    elif [ "$rc" -gt 1 ]; then
      echo "msgscan: marker search failed (grep exit $rc); refusing to report a clean scan" >&2
      exit 3
    fi
  fi
  if grep -Eiq '\.(local|lan|internal)>' "$tmp/ident"; then
    leak "$label:identity-host" "identity email is a machine-local address"
  fi
}

has_signature() { git_in_repo cat-file -p "$1" | grep -Eq '^(gpgsig|gpgsig-sha256) |^-----BEGIN (PGP|SSH) SIGNATURE-----'; }

if [ -n "$rev" ]; then
  git_in_repo rev-parse --verify -q "$rev" >/dev/null || die_usage "not a revision: $rev"
  obj_type="$(git_in_repo cat-file -t "$rev")"
  commit="$rev"
  if [ "$obj_type" = tag ]; then
    git_in_repo cat-file -p "$rev" | sed '1,/^$/d' | sed '/^-----BEGIN /,$d' > "$tmp/tagmsg"
    scan_text "tag" tag "$tmp/tagmsg"
    scan_identity "tagger" "$(git_in_repo for-each-ref --format='%(taggername) %(taggeremail)' "refs/tags/${rev#refs/tags/}")"
    if [ "$require_signed" = 1 ] && ! has_signature "$rev"; then err "tag:unsigned" "annotated tag carries no signature"; fi
    commit="$(git_in_repo rev-parse "$rev^{commit}")"
  elif [ "$obj_type" != commit ]; then
    die_usage "$rev is a $obj_type, not a commit or tag"
  fi
  git_in_repo log -1 --format=%B "$commit" > "$tmp/commitmsg"
  scan_text "commit" commit "$tmp/commitmsg"
  scan_identity "author" "$(git_in_repo log -1 --format='%an <%ae>' "$commit")"
  scan_identity "committer" "$(git_in_repo log -1 --format='%cn <%ce>' "$commit")"
  if [ "$require_signed" = 1 ] && ! has_signature "$commit"; then err "commit:unsigned" "commit carries no signature"; fi
else
  if [ "$input" = "-" ]; then cat > "$tmp/in"; else
    [ -r "$input" ] || die_usage "cannot read $input"
    cat "$input" > "$tmp/in"
  fi
  scan_text "$kind" "$kind" "$tmp/in"
fi

if [ "$errors" -gt 0 ]; then
  echo "msgscan: $errors error(s), $warnings warning(s)" >&2
  exit 1
fi
[ "$warnings" -eq 0 ] || echo "msgscan: clean with $warnings warning(s)" >&2
exit 0

#!/usr/bin/env python3
"""Extract Peer hire evidence and Git patch-ID links into a SQLite database.

This program deliberately requires a declared landing ref. A lane branch proves
that bytes were captured, not that an operator accepted them into project history.
"""

from __future__ import annotations

import argparse
import gzip
import hashlib
import json
import os
import re
import sqlite3
import subprocess
import sys
import tempfile
from collections import defaultdict
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Iterable


EXTRACTOR_VERSION = "1"
CAPTURE_SUBJECT = re.compile(
    r"^chore\(hire\): capture lane work \((eng_[0-9abcdefghjkmnpqrstvwxyz]{26})\)$"
)
LANE_REF = re.compile(
    r"^refs/(?:heads|remotes/[^/]+)/hire/codex-(eng_[0-9abcdefghjkmnpqrstvwxyz]{26})$"
)


class ExtractionError(RuntimeError):
    """The input is insufficient for a defensible extraction."""


def run_git(repo: Path, *args: str, input_bytes: bytes | None = None) -> bytes:
    completed = subprocess.run(
        ["git", "-C", str(repo), *args],
        input=input_bytes,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        check=False,
    )
    if completed.returncode != 0:
        message = completed.stderr.decode("utf-8", "replace").strip()
        raise ExtractionError(f"git {' '.join(args)}: {message}")
    return completed.stdout


def git_root(repo: Path) -> Path:
    return Path(run_git(repo, "rev-parse", "--show-toplevel").decode().strip())


def canonical_json(value: Any) -> str:
    return json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=False)


def utc_now() -> str:
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


def read_bytes(path: Path) -> bytes:
    if path.suffix == ".gz":
        with gzip.open(path, "rb") as source:
            return source.read()
    return path.read_bytes()


def read_json(path: Path) -> dict[str, Any]:
    try:
        decoded = json.loads(read_bytes(path))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ExtractionError(f"invalid JSON at {path}: {exc}") from exc
    if not isinstance(decoded, dict):
        raise ExtractionError(f"JSON object required at {path}")
    return decoded


def iter_json_files(directory: Path) -> Iterable[Path]:
    if not directory.is_dir():
        return []
    return sorted(
        path
        for path in directory.rglob("*")
        if path.is_file() and (path.name.endswith(".json") or path.name.endswith(".json.gz"))
    )


def iter_jsonl_files(directory: Path) -> Iterable[Path]:
    if not directory.is_dir():
        return []
    return sorted(
        path
        for path in directory.rglob("*")
        if path.is_file() and (path.name.endswith(".jsonl") or path.name.endswith(".jsonl.gz"))
    )


def patch_id(repo: Path, commit: str, *, reverse: bool = False) -> str | None:
    args = ["diff-tree", "--no-commit-id", "--root", "-r", "--binary", "--no-ext-diff"]
    if reverse:
        args.append("-R")
    args.append(commit)
    patch = run_git(repo, *args)
    if not patch:
        return None
    completed = subprocess.run(
        ["git", "patch-id", "--stable"],
        input=patch,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        check=False,
    )
    if completed.returncode != 0:
        message = completed.stderr.decode("utf-8", "replace").strip()
        raise ExtractionError(f"git patch-id --stable: {message}")
    fields = completed.stdout.decode("ascii", "strict").strip().split()
    return fields[0] if fields else None


def git_commits(repo: Path) -> list[dict[str, str]]:
    raw = run_git(repo, "log", "--all", "--format=%H%x1f%P%x1f%aI%x1f%cI%x1f%s%x1e")
    commits: list[dict[str, str]] = []
    for record in raw.decode("utf-8", "replace").split("\x1e"):
        record = record.strip("\n")
        if not record:
            continue
        fields = record.split("\x1f")
        if len(fields) != 5:
            raise ExtractionError("unexpected git log record framing")
        sha, parents, authored_at, committed_at, subject = fields
        commits.append(
            {
                "sha": sha,
                "parents": parents,
                "authored_at": authored_at,
                "committed_at": committed_at,
                "subject": subject,
            }
        )
    return commits


def resolve_landing_refs(repo: Path, refs: list[str]) -> dict[str, str]:
    resolved: dict[str, str] = {}
    for ref in refs:
        resolved[ref] = run_git(repo, "rev-parse", "--verify", f"{ref}^{{commit}}").decode().strip()
    return resolved


def commits_reachable_from(repo: Path, refs: dict[str, str]) -> dict[str, set[str]]:
    reached: dict[str, set[str]] = {}
    for ref, sha in refs.items():
        for commit in run_git(repo, "rev-list", sha).decode().splitlines():
            reached.setdefault(commit, set()).add(ref)
    return reached


def lane_refs(repo: Path) -> list[tuple[str, str, str]]:
    out = run_git(
        repo,
        "for-each-ref",
        "--format=%(refname)%09%(objectname)",
        "refs/heads/hire/codex-eng_*",
        "refs/remotes/*/hire/codex-eng_*",
    ).decode()
    rows: list[tuple[str, str, str]] = []
    for line in out.splitlines():
        ref, sha = line.split("\t", 1)
        match = LANE_REF.fullmatch(ref)
        if match:
            rows.append((ref, sha, match.group(1)))
    return rows


def make_schema(connection: sqlite3.Connection) -> None:
    connection.executescript(
        """
        PRAGMA foreign_keys = ON;
        CREATE TABLE extraction_meta (
            key TEXT PRIMARY KEY,
            value TEXT NOT NULL
        );
        CREATE TABLE registry_rows (
            engagement_id TEXT PRIMARY KEY,
            source_path TEXT NOT NULL,
            verb TEXT,
            seat TEXT,
            driver_tier TEXT,
            tenure TEXT,
            integration TEXT,
            state TEXT,
            fence_basis TEXT,
            created_at TEXT,
            last_turn_at TEXT,
            retired_at TEXT,
            harvested_at TEXT,
            turns INTEGER,
            model_requested TEXT,
            model_observed TEXT,
            raw_json TEXT NOT NULL
        );
        CREATE TABLE envelopes (
            source_path TEXT PRIMARY KEY,
            engagement_id TEXT NOT NULL,
            turn INTEGER,
            status TEXT,
            seat TEXT,
            model TEXT,
            started_at TEXT,
            ended_at TEXT,
            usage_availability TEXT,
            input_tokens INTEGER,
            output_tokens INTEGER,
            thinking_tokens INTEGER,
            cache_read_tokens INTEGER,
            cache_write_tokens INTEGER,
            charged_micros INTEGER,
            list_equivalent_micros INTEGER,
            provider_billed_unit TEXT,
            provider_billed_nano_amount INTEGER,
            raw_json TEXT NOT NULL
        );
        CREATE INDEX envelopes_engagement_idx ON envelopes(engagement_id, turn);
        CREATE TABLE events (
            source_path TEXT NOT NULL,
            line_number INTEGER NOT NULL,
            event_id TEXT,
            engagement_id TEXT,
            timestamp TEXT,
            event_type TEXT,
            sequence_number INTEGER,
            raw_json TEXT NOT NULL,
            PRIMARY KEY(source_path, line_number)
        );
        CREATE INDEX events_engagement_idx ON events(engagement_id, timestamp);
        CREATE TABLE git_refs (
            ref_name TEXT PRIMARY KEY,
            target_sha TEXT NOT NULL,
            ref_kind TEXT NOT NULL,
            engagement_id TEXT
        );
        CREATE TABLE git_commits (
            commit_sha TEXT PRIMARY KEY,
            parent_shas TEXT NOT NULL,
            authored_at TEXT NOT NULL,
            committed_at TEXT NOT NULL,
            subject TEXT NOT NULL,
            patch_id TEXT,
            reverse_patch_id TEXT,
            is_capture INTEGER NOT NULL DEFAULT 0
        );
        CREATE INDEX git_commits_patch_idx ON git_commits(patch_id);
        CREATE TABLE captures (
            capture_commit TEXT PRIMARY KEY REFERENCES git_commits(commit_sha),
            engagement_id TEXT NOT NULL,
            subject TEXT NOT NULL,
            patch_id TEXT
        );
        CREATE INDEX captures_engagement_idx ON captures(engagement_id);
        CREATE TABLE capture_matches (
            capture_commit TEXT NOT NULL REFERENCES captures(capture_commit),
            engagement_id TEXT NOT NULL,
            landed_ref TEXT NOT NULL,
            landed_commit TEXT NOT NULL REFERENCES git_commits(commit_sha),
            patch_id TEXT NOT NULL,
            match_kind TEXT NOT NULL CHECK(match_kind IN ('direct_sha', 'patch_id')),
            landed_committed_at TEXT NOT NULL,
            PRIMARY KEY(capture_commit, landed_ref, landed_commit)
        );
        CREATE INDEX capture_matches_engagement_idx ON capture_matches(engagement_id, landed_committed_at);
        CREATE TABLE exclusions (
            stage TEXT NOT NULL,
            subject_key TEXT NOT NULL,
            reason TEXT NOT NULL,
            detail TEXT,
            PRIMARY KEY(stage, subject_key, reason)
        );
        """
    )


def add_exclusion(
    connection: sqlite3.Connection, stage: str, subject_key: str, reason: str, detail: str = ""
) -> None:
    connection.execute(
        "INSERT OR IGNORE INTO exclusions(stage, subject_key, reason, detail) VALUES (?, ?, ?, ?)",
        (stage, subject_key, reason, detail),
    )


def write_meta(connection: sqlite3.Connection, key: str, value: Any) -> None:
    connection.execute(
        "INSERT INTO extraction_meta(key, value) VALUES (?, ?)",
        (key, canonical_json(value) if not isinstance(value, str) else value),
    )


def load_quota_manifest(path: Path | None) -> tuple[dict[str, Any] | None, str | None]:
    if path is None:
        return None, None
    manifest = read_json(path)
    required = {"version", "effective_date", "reference_token_denominator", "weights"}
    missing = sorted(required - set(manifest))
    if missing or not isinstance(manifest.get("weights"), list):
        raise ExtractionError(f"quota manifest {path} is missing required fields: {', '.join(missing)}")
    denominator = manifest["reference_token_denominator"]
    if not isinstance(denominator, (int, float)) or denominator <= 0:
        raise ExtractionError("quota manifest reference_token_denominator must be positive")
    for item in manifest["weights"]:
        if not isinstance(item, dict) or not isinstance(item.get("seat"), str):
            raise ExtractionError("each quota weight needs a string seat")
        for key in ("input", "output", "thinking", "cache_read", "cache_write"):
            if key not in item or not isinstance(item[key], (int, float)):
                raise ExtractionError(f"quota weight for {item['seat']} is missing numeric {key}")
    raw = canonical_json(manifest).encode("utf-8")
    return manifest, hashlib.sha256(raw).hexdigest()


def populate_peer_artifacts(connection: sqlite3.Connection, peer_dir: Path) -> None:
    registry_dir = peer_dir / "registry"
    envelope_dir = peer_dir / "envelopes"
    event_dir = peer_dir / "events"

    for path in iter_json_files(registry_dir):
        try:
            row = read_json(path)
        except ExtractionError as exc:
            add_exclusion(connection, "registry", str(path), "malformed_json", str(exc))
            continue
        engagement_id = row.get("engagement_id")
        if not isinstance(engagement_id, str):
            add_exclusion(connection, "registry", str(path), "missing_engagement_id")
            continue
        connection.execute(
            """INSERT OR REPLACE INTO registry_rows VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)""",
            (
                engagement_id,
                str(path.relative_to(peer_dir)),
                row.get("verb"),
                row.get("seat"),
                row.get("driver_tier"),
                row.get("tenure"),
                row.get("integration"),
                row.get("state"),
                row.get("fence_basis"),
                row.get("created_at"),
                row.get("last_turn_at"),
                row.get("retired_at"),
                row.get("harvested_at"),
                row.get("turns"),
                row.get("model_requested"),
                row.get("model_observed"),
                canonical_json(row),
            ),
        )

    for path in iter_json_files(envelope_dir):
        try:
            envelope = read_json(path)
        except ExtractionError as exc:
            add_exclusion(connection, "envelope", str(path), "malformed_json", str(exc))
            continue
        engagement_id = envelope.get("engagement_id")
        if not isinstance(engagement_id, str):
            add_exclusion(connection, "envelope", str(path), "missing_engagement_id")
            continue
        usage = envelope.get("usage") if isinstance(envelope.get("usage"), dict) else {}
        billed = usage.get("provider_billed") if isinstance(usage.get("provider_billed"), dict) else {}
        connection.execute(
            """INSERT OR REPLACE INTO envelopes VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)""",
            (
                str(path.relative_to(peer_dir)),
                engagement_id,
                envelope.get("turn"),
                envelope.get("status"),
                envelope.get("seat"),
                envelope.get("model"),
                envelope.get("started_at"),
                envelope.get("ended_at"),
                usage.get("availability"),
                usage.get("input"),
                usage.get("output"),
                usage.get("thinking"),
                usage.get("cache_read"),
                usage.get("cache_write"),
                usage.get("charged_micros"),
                usage.get("list_equivalent_micros"),
                billed.get("unit"),
                billed.get("nano_amount"),
                canonical_json(envelope),
            ),
        )

    for path in iter_jsonl_files(event_dir):
        try:
            lines = read_bytes(path).decode("utf-8").splitlines()
        except (OSError, UnicodeDecodeError) as exc:
            add_exclusion(connection, "event", str(path), "unreadable_jsonl", str(exc))
            continue
        for line_number, line in enumerate(lines, start=1):
            if not line.strip():
                continue
            try:
                event = json.loads(line)
            except json.JSONDecodeError as exc:
                add_exclusion(connection, "event", f"{path}:{line_number}", "malformed_json", str(exc))
                continue
            if not isinstance(event, dict):
                add_exclusion(connection, "event", f"{path}:{line_number}", "not_an_object")
                continue
            connection.execute(
                "INSERT INTO events VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
                (
                    str(path.relative_to(peer_dir)),
                    line_number,
                    event.get("event_id"),
                    event.get("engagement_id"),
                    event.get("timestamp"),
                    event.get("event_type"),
                    event.get("sequence_number"),
                    canonical_json(event),
                ),
            )


def populate_git(
    connection: sqlite3.Connection, repo: Path, landing_refs: list[str]
) -> None:
    commits = git_commits(repo)
    by_sha = {commit["sha"]: commit for commit in commits}
    observed_lane_refs = lane_refs(repo)
    lane_membership: dict[str, set[str]] = defaultdict(set)
    for _, lane_tip, engagement_id in observed_lane_refs:
        for commit_sha in run_git(repo, "rev-list", lane_tip).decode().splitlines():
            lane_membership[commit_sha].add(engagement_id)
    captures: list[tuple[dict[str, str], str]] = []
    for commit in commits:
        matched = CAPTURE_SUBJECT.fullmatch(commit["subject"])
        if matched and matched.group(1) in lane_membership.get(commit["sha"], set()):
            captures.append((commit, matched.group(1)))

    resolved_landing = resolve_landing_refs(repo, landing_refs)
    landing_commits = commits_reachable_from(repo, resolved_landing)
    ids_needing_patch = set(landing_commits) | {commit["sha"] for commit, _ in captures}
    patch_ids: dict[str, tuple[str | None, str | None]] = {}
    for sha in ids_needing_patch:
        patch_ids[sha] = (patch_id(repo, sha), patch_id(repo, sha, reverse=True))

    for commit in commits:
        capture_match = any(capture["sha"] == commit["sha"] for capture, _ in captures)
        forward, reverse = patch_ids.get(commit["sha"], (None, None))
        connection.execute(
            "INSERT INTO git_commits VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
            (
                commit["sha"],
                commit["parents"],
                commit["authored_at"],
                commit["committed_at"],
                commit["subject"],
                forward,
                reverse,
                int(capture_match),
            ),
        )

    for ref, sha, engagement_id in observed_lane_refs:
        connection.execute("INSERT OR REPLACE INTO git_refs VALUES (?, ?, ?, ?)", (ref, sha, "lane", engagement_id))
    for ref, sha in resolved_landing.items():
        connection.execute("INSERT OR REPLACE INTO git_refs VALUES (?, ?, ?, NULL)", (ref, sha, "landing"))

    for commit, engagement_id in captures:
        forward, _ = patch_ids[commit["sha"]]
        connection.execute(
            "INSERT INTO captures VALUES (?, ?, ?, ?)",
            (commit["sha"], engagement_id, commit["subject"], forward),
        )
        registry_exists = connection.execute(
            "SELECT 1 FROM registry_rows WHERE engagement_id = ?", (engagement_id,)
        ).fetchone()
        if not registry_exists:
            add_exclusion(connection, "capture", commit["sha"], "no_matching_registry_hire", engagement_id)
        if forward is None:
            add_exclusion(connection, "capture", commit["sha"], "empty_or_unpatchable_diff", engagement_id)
            continue
        for landed_commit, refs in landing_commits.items():
            landed_patch, _ = patch_ids[landed_commit]
            if landed_patch != forward:
                continue
            for ref in refs:
                connection.execute(
                    "INSERT INTO capture_matches VALUES (?, ?, ?, ?, ?, ?, ?)",
                    (
                        commit["sha"],
                        engagement_id,
                        ref,
                        landed_commit,
                        forward,
                        "direct_sha" if landed_commit == commit["sha"] else "patch_id",
                        by_sha[landed_commit]["committed_at"],
                    ),
                )


def extract_dataset(
    repo: Path,
    peer_dir: Path,
    db_path: Path,
    landing_refs: list[str],
    *,
    quota_manifest_path: Path | None = None,
    overwrite: bool = False,
) -> None:
    repo = git_root(repo)
    peer_dir = peer_dir if peer_dir.is_absolute() else repo / peer_dir
    peer_dir = peer_dir.resolve()
    if not peer_dir.is_dir():
        raise ExtractionError(f"Peer artifact root does not exist: {peer_dir}")
    for required in ("registry", "envelopes", "events"):
        if not (peer_dir / required).is_dir():
            raise ExtractionError(f"Peer artifact root is missing required directory: {peer_dir / required}")
    if not landing_refs:
        raise ExtractionError("at least one --landed-ref is required")
    if db_path.exists() and not overwrite:
        raise ExtractionError(f"database exists: {db_path}; use --overwrite to replace it")
    db_path.parent.mkdir(parents=True, exist_ok=True)
    manifest, manifest_digest = load_quota_manifest(quota_manifest_path)
    temporary = db_path.with_name(f".{db_path.name}.{os.getpid()}.tmp")
    if temporary.exists():
        temporary.unlink()
    try:
        with sqlite3.connect(temporary) as connection:
            make_schema(connection)
            write_meta(connection, "extractor_version", EXTRACTOR_VERSION)
            write_meta(connection, "extracted_at", utc_now())
            write_meta(connection, "repo", str(repo))
            write_meta(connection, "peer_dir", str(peer_dir))
            write_meta(connection, "landing_refs", landing_refs)
            if manifest is not None:
                write_meta(connection, "quota_manifest", manifest)
                write_meta(connection, "quota_manifest_sha256", manifest_digest or "")
            populate_peer_artifacts(connection, peer_dir)
            populate_git(connection, repo, landing_refs)
            connection.commit()
        os.replace(temporary, db_path)
    except Exception:
        temporary.unlink(missing_ok=True)
        raise


SYNTHETIC_ENGAGEMENT = "eng_01m57zgtz1b9h2nqw34p3n1je6"


def fixture_git(repo: Path, *args: str) -> str:
    completed = subprocess.run(
        ["git", "-C", str(repo), *args], text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False
    )
    if completed.returncode != 0:
        raise AssertionError(completed.stderr)
    return completed.stdout.strip()


def build_synthetic_fixture(root: Path, *, include_rework: bool = False) -> tuple[Path, Path, Path]:
    """Make a disposable repo where a capture is cherry-picked onto main."""
    repo = root / "repo"
    repo.mkdir()
    fixture_git(repo, "init", "-q", "-b", "main")
    fixture_git(repo, "config", "user.name", "Retro Test")
    fixture_git(repo, "config", "user.email", "retro@example.test")
    (repo / "app.txt").write_text("base\n", encoding="utf-8")
    fixture_git(repo, "add", "app.txt")
    fixture_git(repo, "commit", "-qm", "test: base")
    fixture_git(repo, "checkout", "-qb", f"hire/codex-{SYNTHETIC_ENGAGEMENT}")
    (repo / "app.txt").write_text("base\nhired\n", encoding="utf-8")
    fixture_git(repo, "add", "app.txt")
    fixture_git(repo, "commit", "-qm", f"chore(hire): capture lane work ({SYNTHETIC_ENGAGEMENT})")
    capture = fixture_git(repo, "rev-parse", "HEAD")
    fixture_git(repo, "checkout", "-q", "main")
    (repo / "main-note.txt").write_text("main divergence\n", encoding="utf-8")
    fixture_git(repo, "add", "main-note.txt")
    fixture_git(repo, "commit", "-qm", "test: diverge main before cherry-pick")
    fixture_git(repo, "cherry-pick", capture)
    if include_rework:
        (repo / "app.txt").write_text("base\nreworked\n", encoding="utf-8")
        fixture_git(repo, "add", "app.txt")
        fixture_git(repo, "commit", "-qm", "fix: revise hired line")

    peer = repo / ".peerrobots"
    (peer / "registry").mkdir(parents=True)
    (peer / "envelopes" / SYNTHETIC_ENGAGEMENT).mkdir(parents=True)
    (peer / "events").mkdir(parents=True)
    registry = {
        "engagement_id": SYNTHETIC_ENGAGEMENT,
        "verb": "hire",
        "seat": "codex",
        "driver_tier": "process",
        "tenure": "bounded",
        "integration": "gated",
        "state": "idle",
        "fence_basis": "applied",
        "created_at": "2026-11-01T00:00:00Z",
        "brief": {"bytes": 123},
        "fence": {"fs": {"mode": "worktree", "enforcement": "enforced"}},
        "source": {"head": None, "dirty": False},
    }
    envelope = {
        "engagement_id": SYNTHETIC_ENGAGEMENT,
        "turn": 1,
        "status": "success",
        "seat": "codex",
        "model": "test-model",
        "usage": {
            "availability": "reported",
            "input": 10,
            "output": 5,
            "thinking": 0,
            "cache_read": 0,
            "cache_write": 0,
            "billing": {"mode": "unknown", "evidence": "none", "observed": ""},
            "charged_micros": None,
            "list_equivalent_micros": None,
            "list_basis": None,
            "provider_billed": None,
        },
    }
    event = {
        "event_id": "fixture-event",
        "engagement_id": SYNTHETIC_ENGAGEMENT,
        "timestamp": "2026-11-01T00:00:00Z",
        "event_type": "engagement_captured",
        "sequence_number": 1,
    }
    (peer / "registry" / f"{SYNTHETIC_ENGAGEMENT}.json").write_text(canonical_json(registry), encoding="utf-8")
    (peer / "envelopes" / SYNTHETIC_ENGAGEMENT / "1.json").write_text(
        canonical_json(envelope), encoding="utf-8"
    )
    (peer / "events" / "events.jsonl").write_text(canonical_json(event) + "\n", encoding="utf-8")
    return repo, peer, root / "retro.sqlite"


def self_test() -> None:
    with tempfile.TemporaryDirectory(prefix="peer-retro-extract-") as temporary:
        repo, peer, db_path = build_synthetic_fixture(Path(temporary))
        extract_dataset(repo, peer, db_path, ["main"])
        with sqlite3.connect(db_path) as connection:
            matched = connection.execute(
                "SELECT match_kind FROM capture_matches WHERE engagement_id = ?", (SYNTHETIC_ENGAGEMENT,)
            ).fetchone()
            if matched is None or matched[0] != "patch_id":
                raise AssertionError("synthetic cherry-pick did not match the capture by stable patch ID")
    print("extract synthetic self-test passed")


def parse_args(argv: list[str]) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", type=Path, default=Path.cwd(), help="Git repository (default: current directory)")
    parser.add_argument("--peer-dir", type=Path, default=Path(".peerrobots"), help="Peer artifact root")
    parser.add_argument("--db", type=Path, help="SQLite output path")
    parser.add_argument(
        "--landed-ref",
        action="append",
        default=[],
        help="non-lane Git ref whose reachable history represents accepted work; repeatable",
    )
    parser.add_argument("--quota-weights", type=Path, help="dated/versioned quota-weight manifest JSON")
    parser.add_argument("--overwrite", action="store_true", help="replace an existing output database")
    parser.add_argument("--self-test", action="store_true", help="run only a synthetic temporary-repository fixture")
    return parser.parse_args(argv)


def main(argv: list[str]) -> int:
    args = parse_args(argv)
    if args.self_test:
        if args.db or args.landed_ref or args.quota_weights:
            raise ExtractionError("--self-test does not accept data-input or output options")
        self_test()
        return 0
    if args.db is None:
        raise ExtractionError("--db is required")
    extract_dataset(
        args.repo,
        args.peer_dir,
        args.db,
        args.landed_ref,
        quota_manifest_path=args.quota_weights,
        overwrite=args.overwrite,
    )
    print(f"wrote SQLite retrospective evidence database: {args.db}")
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main(sys.argv[1:]))
    except ExtractionError as exc:
        print(f"extract: {exc}", file=sys.stderr)
        raise SystemExit(2)

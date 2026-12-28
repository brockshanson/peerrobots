#!/usr/bin/env python3
"""Run the preregistered hire retrospective against an extracted SQLite database.

This program never invokes extraction and never mutates Git or the evidence
database. It writes a separate JSON analysis artifact only when explicitly run.
"""

from __future__ import annotations

import argparse
import json
import math
import os
import random
import sqlite3
import subprocess
import sys
import tempfile
from collections import Counter, defaultdict
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any, Iterable

from extract import (
    SYNTHETIC_ENGAGEMENT,
    ExtractionError,
    build_synthetic_fixture,
    extract_dataset,
    run_git,
)


ANALYZER_VERSION = "1"
BOOTSTRAP_SEED = 20261208
BOOTSTRAP_REPLICATES = 10_000
PREDICTOR_CUTOFF = datetime(2026, 11, 15, tzinfo=timezone.utc)
PREDICTOR_AUC_THRESHOLD = 0.75


def parse_time(value: str) -> datetime:
    return datetime.fromisoformat(value.replace("Z", "+00:00")).astimezone(timezone.utc)


def json_load(value: str) -> Any:
    return json.loads(value)


def meta(connection: sqlite3.Connection) -> dict[str, str]:
    return dict(connection.execute("SELECT key, value FROM extraction_meta"))


def bootstrap_mean(values: list[float], seed_offset: int) -> dict[str, Any] | None:
    if not values:
        return None
    point = sum(values) / len(values)
    rng = random.Random(BOOTSTRAP_SEED + seed_offset)
    estimates = []
    for _ in range(BOOTSTRAP_REPLICATES):
        estimates.append(sum(rng.choice(values) for _ in values) / len(values))
    estimates.sort()
    lower_index = int(math.floor(0.025 * (len(estimates) - 1)))
    upper_index = int(math.ceil(0.975 * (len(estimates) - 1)))
    return {
        "point_estimate": point,
        "bootstrap_95_percentile_ci": [estimates[lower_index], estimates[upper_index]],
        "unit_count": len(values),
    }


def bootstrap_binary(values: list[bool], seed_offset: int) -> dict[str, Any] | None:
    return bootstrap_mean([1.0 if value else 0.0 for value in values], seed_offset)


def median(values: list[float]) -> float | None:
    if not values:
        return None
    ordered = sorted(values)
    midpoint = len(ordered) // 2
    if len(ordered) % 2:
        return ordered[midpoint]
    return (ordered[midpoint - 1] + ordered[midpoint]) / 2


def eligible_hires(connection: sqlite3.Connection) -> tuple[dict[str, dict[str, Any]], list[dict[str, str]]]:
    rows: dict[str, dict[str, Any]] = {}
    excluded: list[dict[str, str]] = []
    for engagement_id, created_at, fence_basis, raw_json in connection.execute(
        "SELECT engagement_id, created_at, fence_basis, raw_json FROM registry_rows WHERE verb = 'hire'"
    ):
        if fence_basis == "no_invocation":
            excluded.append({"engagement_id": engagement_id, "reason": "no_invocation_parent"})
            continue
        if fence_basis == "refused_ceiling":
            excluded.append({"engagement_id": engagement_id, "reason": "preflight_refused"})
            continue
        if not created_at:
            excluded.append({"engagement_id": engagement_id, "reason": "missing_created_at"})
            continue
        try:
            row = json_load(raw_json)
            parse_time(created_at)
        except (ValueError, TypeError, json.JSONDecodeError):
            excluded.append({"engagement_id": engagement_id, "reason": "invalid_created_at_or_raw_json"})
            continue
        rows[engagement_id] = row
    return rows, excluded


def accepted_changes(connection: sqlite3.Connection) -> list[dict[str, str]]:
    """Choose one earliest target-history anchor per capture, retaining all matches in SQLite."""
    candidates = connection.execute(
        """
        SELECT capture_commit, engagement_id, landed_ref, landed_commit, landed_committed_at, match_kind
        FROM capture_matches
        ORDER BY capture_commit, landed_committed_at, landed_ref, landed_commit
        """
    ).fetchall()
    earliest: dict[str, dict[str, str]] = {}
    for capture_commit, engagement_id, landed_ref, landed_commit, landed_committed_at, match_kind in candidates:
        earliest.setdefault(
            capture_commit,
            {
                "capture_commit": capture_commit,
                "engagement_id": engagement_id,
                "landed_ref": landed_ref,
                "landed_commit": landed_commit,
                "landed_committed_at": landed_committed_at,
                "match_kind": match_kind,
            },
        )
    return list(earliest.values())


def commit_parents(connection: sqlite3.Connection, commit: str) -> list[str]:
    row = connection.execute("SELECT parent_shas FROM git_commits WHERE commit_sha = ?", (commit,)).fetchone()
    return row[0].split() if row and row[0] else []


def descendant(repo: Path, ancestor: str, candidate: str) -> bool:
    completed = subprocess.run(
        ["git", "-C", str(repo), "merge-base", "--is-ancestor", ancestor, candidate],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        check=False,
    )
    if completed.returncode in (0, 1):
        return completed.returncode == 0
    raise ExtractionError(completed.stderr.decode("utf-8", "replace").strip())


def hunks_changed(repo: Path, parent: str, commit: str) -> list[tuple[str, int, int]]:
    """Return (path, old_start, old_count) for zero-context first-parent diff hunks."""
    output = run_git(
        repo,
        "diff-tree",
        "--no-commit-id",
        "--no-ext-diff",
        "-r",
        "-U0",
        parent,
        commit,
    ).decode("utf-8", "replace")
    current_path: str | None = None
    result: list[tuple[str, int, int]] = []
    for line in output.splitlines():
        if line.startswith("+++ b/"):
            current_path = line[6:]
            continue
        if line.startswith("+++ /dev/null"):
            current_path = None
            continue
        if not line.startswith("@@ ") or current_path is None:
            continue
        pieces = line.split()
        if len(pieces) < 3 or not pieces[1].startswith("-"):
            continue
        old = pieces[1][1:]
        try:
            if "," in old:
                start_text, count_text = old.split(",", 1)
                start, count = int(start_text), int(count_text)
            else:
                start, count = int(old), 1
        except ValueError:
            continue
        result.append((current_path, start, count))
    return result


def blamed_commits(repo: Path, revision: str, path: str, start: int, end: int) -> set[str]:
    if start < 1 or end < start:
        return set()
    try:
        output = run_git(repo, "blame", "--line-porcelain", "-L", f"{start},{end}", revision, "--", path)
    except ExtractionError:
        return set()
    commits: set[str] = set()
    for line in output.decode("utf-8", "replace").splitlines():
        fields = line.split()
        if len(fields) >= 3 and len(fields[0]) == 40 and all(c in "0123456789abcdef" for c in fields[0]):
            commits.add(fields[0])
    return commits


def hunk_touches_anchor(repo: Path, anchor: str, candidate: str, parent: str) -> bool:
    for path, old_start, old_count in hunks_changed(repo, parent, candidate):
        if old_count > 0:
            blamed = blamed_commits(repo, parent, path, old_start, old_start + old_count - 1)
        else:
            blamed = blamed_commits(repo, parent, path, max(1, old_start - 1), max(1, old_start - 1))
            if not blamed:
                blamed = blamed_commits(repo, parent, path, old_start, old_start)
        if anchor in blamed:
            return True
    return False


def rework_within_window(
    connection: sqlite3.Connection,
    repo: Path,
    anchor: str,
    landing_ref: str,
    anchor_time: datetime,
    as_of: datetime,
) -> tuple[bool | None, str | None]:
    endpoint = anchor_time + timedelta(days=21)
    if as_of < endpoint:
        return None, "incomplete_observation_window"
    anchor_row = connection.execute(
        "SELECT reverse_patch_id FROM git_commits WHERE commit_sha = ?", (anchor,)
    ).fetchone()
    reverse_patch = anchor_row[0] if anchor_row else None
    candidates = run_git(repo, "rev-list", f"{anchor}..{landing_ref}").decode().splitlines()
    for candidate in candidates:
        if not descendant(repo, anchor, candidate):
            continue
        row = connection.execute(
            "SELECT committed_at, patch_id FROM git_commits WHERE commit_sha = ?", (candidate,)
        ).fetchone()
        if row is None:
            continue
        candidate_time = parse_time(row[0])
        if candidate_time < anchor_time or candidate_time > endpoint:
            continue
        if reverse_patch is not None and row[1] == reverse_patch:
            return True, "reverse_patch_id"
        parents = commit_parents(connection, candidate)
        if parents and hunk_touches_anchor(repo, anchor, candidate, parents[0]):
            return True, "blame_hunk"
    return False, None


def complete_usage(connection: sqlite3.Connection, engagement_id: str) -> dict[str, float] | None:
    rows = connection.execute(
        """
        SELECT usage_availability, input_tokens, output_tokens, thinking_tokens,
               cache_read_tokens, cache_write_tokens
        FROM envelopes WHERE engagement_id = ? ORDER BY turn, source_path
        """,
        (engagement_id,),
    ).fetchall()
    if not rows:
        return None
    totals = {"input": 0.0, "output": 0.0, "thinking": 0.0, "cache_read": 0.0, "cache_write": 0.0}
    for availability, input_tokens, output_tokens, thinking_tokens, cache_read, cache_write in rows:
        values = (input_tokens, output_tokens, thinking_tokens, cache_read, cache_write)
        if availability != "reported" or any(value is None for value in values):
            return None
        for key, value in zip(totals, values):
            totals[key] += float(value)
    totals["work_tokens"] = totals["input"] + totals["output"] + totals["thinking"]
    return totals


def quota_units(registry: dict[str, Any], usage: dict[str, float], manifest: dict[str, Any] | None) -> float | None:
    if not manifest:
        return None
    seat = registry.get("seat")
    requested_model = registry.get("model_requested")
    selected: dict[str, Any] | None = None
    for weight in manifest.get("weights", []):
        if weight.get("seat") != seat:
            continue
        if weight.get("model", "*") == requested_model:
            selected = weight
            break
        if weight.get("model", "*") == "*" and selected is None:
            selected = weight
    if selected is None:
        return None
    numerator = sum(
        usage[key] * float(selected[key])
        for key in ("input", "output", "thinking", "cache_read", "cache_write")
    )
    return numerator / float(manifest["reference_token_denominator"])


def feature_record(registry: dict[str, Any]) -> tuple[dict[str, str], dict[str, float]]:
    fence = registry.get("fence") if isinstance(registry.get("fence"), dict) else {}
    source = registry.get("source") if isinstance(registry.get("source"), dict) else {}
    categories = {
        "seat": str(registry.get("seat") or "<missing>"),
        "model_requested": str(registry.get("model_requested") or "<missing>"),
        "driver_tier": str(registry.get("driver_tier") or "<missing>"),
        "tenure": str(registry.get("tenure") or "<missing>"),
        "integration": str(registry.get("integration") or "<missing>"),
        "fence_basis": str(registry.get("fence_basis") or "<missing>"),
        "source_dirty": str(bool(source.get("dirty"))),
        "has_source_head": str(source.get("head") is not None),
        "has_parent": str(registry.get("parent_engagement_id") is not None),
        "is_redispatch": str(registry.get("redispatch_of") is not None),
    }
    for slat in ("fs", "net", "services", "secrets", "ledger"):
        claim = fence.get(slat) if isinstance(fence.get(slat), dict) else {}
        categories[f"fence_{slat}_mode"] = str(claim.get("mode") or "<missing>")
        categories[f"fence_{slat}_enforcement"] = str(claim.get("enforcement") or "<missing>")
    brief = registry.get("brief") if isinstance(registry.get("brief"), dict) else {}
    numeric = {
        "log1p_brief_bytes": math.log1p(float(brief.get("bytes") or 0)),
        "voices": float(registry.get("voices") or 1),
    }
    return categories, numeric


def vectorize_predictor(
    training: list[tuple[dict[str, Any], bool]],
    evaluation: list[tuple[dict[str, Any], bool]],
) -> tuple[list[list[float]], list[int], list[list[float]], list[int]]:
    categories_training = [feature_record(registry)[0] for registry, _ in training]
    numeric_training = [feature_record(registry)[1] for registry, _ in training]
    category_values: dict[str, list[str]] = {}
    for record in categories_training:
        for key, value in record.items():
            category_values.setdefault(key, [])
            if value not in category_values[key]:
                category_values[key].append(value)
    numeric_names = sorted(numeric_training[0])
    means = {key: sum(record[key] for record in numeric_training) / len(numeric_training) for key in numeric_names}
    scales = {}
    for key in numeric_names:
        variance = sum((record[key] - means[key]) ** 2 for record in numeric_training) / len(numeric_training)
        scales[key] = math.sqrt(variance) or 1.0

    def encode(registry: dict[str, Any]) -> list[float]:
        categorical, numeric = feature_record(registry)
        vector: list[float] = []
        for key in sorted(category_values):
            vector.extend(1.0 if categorical.get(key) == value else 0.0 for value in category_values[key])
        vector.extend((numeric[key] - means[key]) / scales[key] for key in numeric_names)
        return vector

    return (
        [encode(registry) for registry, _ in training],
        [int(outcome) for _, outcome in training],
        [encode(registry) for registry, _ in evaluation],
        [int(outcome) for _, outcome in evaluation],
    )


def sigmoid(value: float) -> float:
    value = max(-35.0, min(35.0, value))
    return 1.0 / (1.0 + math.exp(-value))


def logistic_scores(training_x: list[list[float]], training_y: list[int], evaluation_x: list[list[float]]) -> list[float]:
    width = len(training_x[0])
    weights = [0.0] * width
    positive = sum(training_y)
    intercept = math.log((positive + 0.5) / (len(training_y) - positive + 0.5))
    learning_rate = 0.2
    l2 = 0.01
    for _ in range(800):
        errors = [sigmoid(intercept + sum(w * x for w, x in zip(weights, row))) - y for row, y in zip(training_x, training_y)]
        intercept -= learning_rate * sum(errors) / len(errors)
        for index in range(width):
            gradient = sum(error * row[index] for error, row in zip(errors, training_x)) / len(errors)
            weights[index] -= learning_rate * (gradient + l2 * weights[index])
    return [sigmoid(intercept + sum(w * x for w, x in zip(weights, row))) for row in evaluation_x]


def auc(scores: list[float], labels: list[int]) -> float | None:
    positive = [score for score, label in zip(scores, labels) if label == 1]
    negative = [score for score, label in zip(scores, labels) if label == 0]
    if not positive or not negative:
        return None
    wins = sum(1.0 if pos > neg else 0.5 if pos == neg else 0.0 for pos in positive for neg in negative)
    return wins / (len(positive) * len(negative))


def predictor(hire_rows: dict[str, dict[str, Any]], landed: set[str]) -> dict[str, Any]:
    training: list[tuple[dict[str, Any], bool]] = []
    evaluation: list[tuple[dict[str, Any], bool]] = []
    excluded: list[dict[str, str]] = []
    for engagement_id, registry in hire_rows.items():
        try:
            created_at = parse_time(str(registry["created_at"]))
        except (KeyError, TypeError, ValueError):
            excluded.append({"engagement_id": engagement_id, "reason": "invalid_created_at"})
            continue
        row = (registry, engagement_id in landed)
        (training if created_at < PREDICTOR_CUTOFF else evaluation).append(row)
    base = {
        "cutoff": "2026-11-15",
        "model": "deterministic_l2_logistic_regression",
        "training_parameters": {"iterations": 800, "learning_rate": 0.2, "l2": 0.01},
        "threshold": PREDICTOR_AUC_THRESHOLD,
        "excluded": excluded,
        "training_support": len(training),
        "evaluation_support": len(evaluation),
    }
    if not training or not evaluation or len({outcome for _, outcome in training}) < 2:
        return {**base, "status": "not_evaluable", "reason": "training_or_evaluation_cohort_lacks_required_class_support"}
    train_x, train_y, evaluation_x, evaluation_y = vectorize_predictor(training, evaluation)
    held_out_auc = auc(logistic_scores(train_x, train_y, evaluation_x), evaluation_y)
    if held_out_auc is None:
        return {**base, "status": "not_evaluable", "reason": "evaluation_cohort_lacks_both_classes"}
    return {
        **base,
        "held_out_auc": held_out_auc,
        "status": "threshold_met" if held_out_auc >= PREDICTOR_AUC_THRESHOLD else "missed",
    }


def compute_analysis(connection: sqlite3.Connection, repo: Path, as_of: datetime) -> dict[str, Any]:
    metadata = meta(connection)
    hire_rows, hire_exclusions = eligible_hires(connection)
    accepted_all = accepted_changes(connection)
    accepted = [row for row in accepted_all if row["engagement_id"] in hire_rows]
    landed_hires = {row["engagement_id"] for row in accepted}
    landing = bootstrap_binary([engagement_id in landed_hires for engagement_id in hire_rows], 1)

    rework_values: list[bool] = []
    rework_reasons: Counter[str] = Counter()
    censored: list[dict[str, str]] = []
    for change in accepted:
        result, reason = rework_within_window(
            connection,
            repo,
            change["landed_commit"],
            change["landed_ref"],
            parse_time(change["landed_committed_at"]),
            as_of,
        )
        if result is None:
            censored.append({"capture_commit": change["capture_commit"], "reason": reason or "unknown"})
            continue
        rework_values.append(result)
        if result and reason:
            rework_reasons[reason] += 1

    changes_by_hire = Counter(row["engagement_id"] for row in accepted)
    token_values: dict[str, list[float]] = defaultdict(list)
    quota_values: list[float] = []
    efficiency_exclusions: list[dict[str, str]] = []
    manifest = json_load(metadata["quota_manifest"]) if "quota_manifest" in metadata else None
    for change in accepted:
        engagement_id = change["engagement_id"]
        if changes_by_hire[engagement_id] != 1:
            efficiency_exclusions.append(
                {"capture_commit": change["capture_commit"], "reason": "multiple_accepted_changes_share_hire_usage"}
            )
            continue
        usage = complete_usage(connection, engagement_id)
        if usage is None:
            efficiency_exclusions.append({"capture_commit": change["capture_commit"], "reason": "incomplete_reported_usage"})
            continue
        for key, value in usage.items():
            token_values[key].append(value)
        weighted = quota_units(hire_rows[engagement_id], usage, manifest)
        if weighted is not None:
            quota_values.append(weighted)

    token_summaries = {
        key: {"mean": bootstrap_mean(values, index + 10), "median": median(values)}
        for index, (key, values) in enumerate(sorted(token_values.items()))
    }
    result = {
        "analysis_version": ANALYZER_VERSION,
        "preregistration": "tools/retro/PREREGISTRATION.md",
        "as_of": as_of.isoformat().replace("+00:00", "Z"),
        "bootstrap": {
            "method": "percentile_nonparametric",
            "replicates": BOOTSTRAP_REPLICATES,
            "seed": BOOTSTRAP_SEED,
            "confidence_level": 0.95,
        },
        "landing_rate": landing,
        "rework_21_day_rate": bootstrap_binary(rework_values, 2),
        "rework_detection": {"methods": dict(rework_reasons), "censored": censored},
        "token_per_accepted_change": token_summaries,
        "quota_burn_units_per_accepted_change": {
            "manifest_sha256": metadata.get("quota_manifest_sha256"),
            "mean": bootstrap_mean(quota_values, 20),
            "median": median(quota_values),
        },
        "cohort_exclusions": {"hire": hire_exclusions, "efficiency": efficiency_exclusions},
        "predictor": predictor(hire_rows, landed_hires),
    }
    return result


def write_json(path: Path, payload: dict[str, Any], overwrite: bool) -> None:
    if path.exists() and not overwrite:
        raise ExtractionError(f"analysis output exists: {path}; use --overwrite to replace it")
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_name(f".{path.name}.{os.getpid()}.tmp")
    temporary.write_text(json.dumps(payload, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    os.replace(temporary, path)


def self_test() -> None:
    with tempfile.TemporaryDirectory(prefix="peer-retro-analyze-") as temporary:
        repo, peer, db_path = build_synthetic_fixture(Path(temporary), include_rework=True)
        extract_dataset(repo, peer, db_path, ["main"])
        with sqlite3.connect(db_path) as connection:
            result = compute_analysis(connection, repo, datetime.now(timezone.utc) + timedelta(days=22))
        if result["landing_rate"] is None:
            raise AssertionError("synthetic landed capture was not eligible")
        if result["rework_21_day_rate"] is None:
            raise AssertionError("synthetic rework was unexpectedly censored")
        if result["rework_21_day_rate"]["point_estimate"] != 1.0:
            raise AssertionError("synthetic blamed-line rework was not detected")
    print("analysis synthetic self-test passed")


def parse_args(argv: list[str]) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--db", type=Path, help="SQLite evidence database written by extract.py")
    parser.add_argument("--repo", type=Path, help="repository recorded by extract.py; override only for a relocated clone")
    parser.add_argument("--out", type=Path, help="JSON analysis output path")
    parser.add_argument("--as-of", help="ISO-8601 observation time; defaults to extraction timestamp")
    parser.add_argument("--overwrite", action="store_true", help="replace an existing analysis output")
    parser.add_argument("--self-test", action="store_true", help="run only the synthetic fixture")
    return parser.parse_args(argv)


def main(argv: list[str]) -> int:
    args = parse_args(argv)
    if args.self_test:
        if args.db or args.repo or args.out or args.as_of:
            raise ExtractionError("--self-test does not accept data-input or output options")
        self_test()
        return 0
    if args.db is None or args.out is None:
        raise ExtractionError("--db and --out are required")
    if not args.db.is_file():
        raise ExtractionError(f"database does not exist: {args.db}")
    with sqlite3.connect(f"file:{args.db.resolve()}?mode=ro", uri=True) as connection:
        metadata = meta(connection)
        repo = args.repo or Path(metadata["repo"])
        if not repo.is_dir():
            raise ExtractionError(f"repository does not exist: {repo}")
        as_of = parse_time(args.as_of) if args.as_of else parse_time(metadata["extracted_at"])
        result = compute_analysis(connection, repo, as_of)
    write_json(args.out, result, args.overwrite)
    print(f"wrote preregistered retrospective analysis: {args.out}")
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main(sys.argv[1:]))
    except ExtractionError as exc:
        print(f"analyze: {exc}", file=sys.stderr)
        raise SystemExit(2)

#!/usr/bin/env python3
"""Extract safe-to-replay shell fences from the two public setup documents.

The lab has a deliberately narrow meaning of "runnable": a fence must be a
shell fence and must be reproducible from a clean checkout without an account,
release artifact, interactive host, or privileged machine change.  Everything
else remains visible in the manifest with the reason it was not replayed.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import shutil
from dataclasses import asdict, dataclass
from pathlib import Path
from typing import Iterable


FENCE = re.compile(r"^\s*```(?P<info>[^`]*)$")
FENCE_CLOSE = re.compile(r"^\s*```\s*$")
HEADING = re.compile(r"^(?P<level>#{1,6})\s+(?P<title>.+?)\s*$")


@dataclass(frozen=True)
class Block:
    """One fenced shell block and the document location needed to audit it."""

    id: str
    document: str
    start_line: int
    end_line: int
    language: str
    heading: str
    content: str


def read_blocks(root: Path, documents: Iterable[str]) -> list[Block]:
    """Return bash/sh fences in document order, retaining their closest heading."""

    blocks: list[Block] = []
    counter = 0
    for document in documents:
        path = root / document
        lines = path.read_text(encoding="utf-8").splitlines()
        heading = "(document preamble)"
        index = 0
        while index < len(lines):
            fence = FENCE.match(lines[index])
            if not fence:
                match = HEADING.match(lines[index])
                if match:
                    heading = match.group("title")
                index += 1
                continue

            info = fence.group("info").strip().split()
            language = info[0].lower() if info else ""
            opening_line = index + 1
            body_start = index + 1
            index += 1
            body: list[str] = []
            while index < len(lines) and not FENCE_CLOSE.match(lines[index]):
                body.append(lines[index])
                index += 1
            if index == len(lines):
                if language in {"bash", "sh", "shell"}:
                    raise ValueError(f"{document}:{opening_line}: unterminated shell fence")
                break
            if language not in {"bash", "sh", "shell"}:
                index += 1
                continue
            counter += 1
            blocks.append(
                Block(
                    id=f"block-{counter:03d}",
                    document=document,
                    start_line=body_start + 1,
                    end_line=index,
                    language=language,
                    heading=heading,
                    content="\n".join(body) + "\n",
                )
            )
            index += 1
    return blocks


def skip_reason(block: Block) -> str | None:
    """Classify non-replayable blocks before they can alter a host or use a seat.

    This is intentionally block-level: if a fence combines a harmless version
    probe with a login or a live provider call, the whole fence is skipped.  A
    manifest is more honest than silently deleting its unsafe line.
    """

    text = block.content.lower()
    heading = block.heading.lower()
    compact = " ".join(text.split())
    if not compact or all(line.lstrip().startswith("#") for line in block.content.splitlines()):
        return "empty_or_comment_only"

    if re.search(r"\b(?:codex|copilot)\s+login\b|\bauth\s+login\b", text):
        return "requires_real_credentials"
    if re.search(
        r"\bpeer\s+(?:ask|hire|judge|nudge)\b|\bcodex\s+exec\b|\bagy\s+-p\b|"
        r"\bclaude\s+-p\b|\./scripts/(?:peer-consult|gemini-consult)\.sh",
        text,
    ):
        return "would_make_a_real_provider_call"
    if re.search(r"\bsudo\b|peer-setup\s+(?:apparmor|ubuntu)", text):
        return "requires_privileged_host_change"
    if re.search(r"\b(?:rm\s+-[a-z]*f|uninstall)\b", text):
        return "destructive_or_removal_instruction"
    if re.search(r"\b(?:claude|codex)\s+plugin\b|peer-setup\s+(?:plan|apply|verify)\b|^\s*/peer\b", block.content, re.MULTILINE):
        return "host_integration_not_reproducible_in_a_clean_container"
    if re.search(r"\b(?:bd\s+context|peer\s+harness)\b", text):
        return "requires_external_service_or_host_hook"
    if any(marker in block.content for marker in ("vX.Y.Z", "PUBLIC-" + "REMOTE-URL", "…")) or re.search(r"<[^>\n]+>", block.content):
        return "documentation_placeholder_or_example"
    if any(marker in block.content for marker in ("/path/to/your/project", "~/some/project", "/absolute/path/to/")):
        return "documentation_placeholder_or_example"
    if "illustrative" in heading or "troubleshooting" in heading or "basic commands" in heading or "inline configuration" in heading:
        return "documentation_example_not_an_installation_step"
    if "test with code" in heading or "test basic functionality" in heading:
        return "documentation_example_not_an_installation_step"
    if "removing" in heading or "rollback" in heading:
        return "destructive_or_removal_instruction"
    if "nvm install" in text:
        return "interactive_runtime_manager_instruction"
    if re.search(r"\bpeer\s+doctor\b", text):
        return "requires_an_installed_and_signed_in_seat"
    if "sha256sum" in text or "shasum" in text or "tar -xzf" in text:
        return "requires_release_or_source_artifact_not_in_the_lab"
    if "make install" in text or "git clone" in text or "git checkout" in text:
        return "requires_clean_tagged_release_checkout"
    if "go test ./..." in text or "npm ci && npm test" in text:
        return "development_suite_not_a_stranger_installation_step"
    return None


def stand_in_reason(block: Block) -> str | None:
    """Flag a replayed ("run") block whose success depends on an artifact
    run.sh stages rather than one the block's own commands produce or fetch.

    The installer is the one case today: the README downloads it, and it
    downloads SHA256SUMS and a platform archive. The container has no network,
    so release-curl.sh answers those downloads from the staged release.
    Recording the substitution keeps the manifest honest about why a "run"
    block is not quite a verbatim replay, instead of only the lab's run.sh
    knowing about it.
    """

    if re.search(r"\bbash\s+(?:\./)?install\.sh\b", block.content):
        return "lab_stages_a_locally_built_release_in_place_of_the_releases_page_download"
    return None


def write_block(block: Block, path: Path) -> None:
    header = (
        "# Generated by tools/stranger-lab/extract.py; source follows verbatim.\n"
        f"# source: {block.document}:{block.start_line}-{block.end_line}; heading: {block.heading}\n"
    )
    path.write_text(header + block.content, encoding="utf-8")
    path.chmod(0o755)


def shell_quote(value: str) -> str:
    """Use POSIX-compatible single quoting for generated bash source."""

    return "'" + value.replace("'", "'\"'\"'") + "'"


def write_runner(selected: list[Block], output: Path, blocks_dir: Path) -> None:
    lines = [
        "#!/usr/bin/env bash",
        "# Generated by tools/stranger-lab/extract.py. Do not edit.",
        "set -u -o pipefail",
        'SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"',
        ': "${STRANGER_LAB_RESULT_FILE:?set STRANGER_LAB_RESULT_FILE}"',
        ': "${STRANGER_LAB_LOG_DIR:?set STRANGER_LAB_LOG_DIR}"',
        ': "${STRANGER_LAB_WORKDIR:?set STRANGER_LAB_WORKDIR}"',
        "mkdir -p \"$STRANGER_LAB_LOG_DIR\"",
        "# A block's own `export PATH=...` (the installer step) runs inside a",
        "# subshell kept for per-block failure isolation, so it would vanish when",
        "# that subshell exits; carry it to later blocks through a state file.",
        "PATH_STATE_FILE=\"$STRANGER_LAB_LOG_DIR/.stranger-lab-path\"",
        "printf %s \"$PATH\" > \"$PATH_STATE_FILE\"",
        "run_block() {",
        "  local id=$1 document=$2 span=$3 heading=$4 script=$5 log status started ended",
        "  log=\"$STRANGER_LAB_LOG_DIR/${id}.log\"",
        "  started=$(date -u +%Y-%m-%dT%H:%M:%SZ)",
        "  status=0",
        "  ( trap 'printf %s \"$PATH\" > \"$PATH_STATE_FILE\"' EXIT; set -e -o pipefail; cd \"$STRANGER_LAB_WORKDIR\" && source \"$script\" ) >\"$log\" 2>&1",
        "  status=$?",
        "  PATH=\"$(cat \"$PATH_STATE_FILE\")\"",
        "  export PATH",
        "  ended=$(date -u +%Y-%m-%dT%H:%M:%SZ)",
        "  STRANGER_LAB_BLOCK_ID=\"$id\" STRANGER_LAB_DOCUMENT=\"$document\" \\",
        "    STRANGER_LAB_SPAN=\"$span\" STRANGER_LAB_HEADING=\"$heading\" STRANGER_LAB_LOG=\"$log\" \\",
        "    STRANGER_LAB_STATUS=\"$status\" STRANGER_LAB_STARTED=\"$started\" STRANGER_LAB_ENDED=\"$ended\" \\",
        "    python3 -c 'import json, os; record={\"id\":os.environ[\"STRANGER_LAB_BLOCK_ID\"],\"source\":os.environ[\"STRANGER_LAB_DOCUMENT\"]+\":\"+os.environ[\"STRANGER_LAB_SPAN\"],\"heading\":os.environ[\"STRANGER_LAB_HEADING\"],\"status\":\"pass\" if os.environ[\"STRANGER_LAB_STATUS\"]==\"0\" else \"fail\",\"exit_code\":int(os.environ[\"STRANGER_LAB_STATUS\"]),\"log\":os.environ[\"STRANGER_LAB_LOG\"],\"started_at\":os.environ[\"STRANGER_LAB_STARTED\"],\"ended_at\":os.environ[\"STRANGER_LAB_ENDED\"]}; open(os.environ[\"STRANGER_LAB_RESULT_FILE\"], \"a\", encoding=\"utf-8\").write(json.dumps(record, sort_keys=True)+\"\\n\")'",
        "}",
        "",
    ]
    for block in selected:
        script = blocks_dir / f"{block.id}.sh"
        lines.append(
            "run_block "
            + " ".join(
                shell_quote(value)
                for value in (
                    block.id,
                    block.document,
                    f"{block.start_line}-{block.end_line}",
                    block.heading,
                    str(script),
                )
            )
        )
    lines.append("")
    output.write_text("\n".join(lines), encoding="utf-8")
    output.chmod(0o755)


def build_manifest(blocks: list[Block]) -> tuple[list[Block], dict[str, object]]:
    selected: list[Block] = []
    entries: list[dict[str, object]] = []
    for block in blocks:
        reason = skip_reason(block)
        entry = asdict(block)
        entry["content_sha256"] = hashlib.sha256(entry.pop("content").encode("utf-8")).hexdigest()
        entry["action"] = "skip" if reason else "run"
        entry["reason"] = reason
        entry["stand_in"] = None if reason else stand_in_reason(block)
        entries.append(entry)
        if reason is None:
            selected.append(block)
    return selected, {
        "schema": "stranger-lab-manifest.v1",
        "total_shell_blocks": len(blocks),
        "selected_blocks": len(selected),
        "skipped_blocks": len(blocks) - len(selected),
        "blocks": entries,
    }


def extract(root: Path, output: Path, manifest: Path, documents: list[str]) -> dict[str, object]:
    blocks = read_blocks(root, documents)
    selected, record = build_manifest(blocks)
    blocks_dir = output.parent / ".stranger-lab-blocks"
    if blocks_dir.exists():
        shutil.rmtree(blocks_dir)
    blocks_dir.mkdir(parents=True)
    for block in selected:
        write_block(block, blocks_dir / f"{block.id}.sh")
    output.parent.mkdir(parents=True, exist_ok=True)
    write_runner(selected, output, blocks_dir)
    manifest.parent.mkdir(parents=True, exist_ok=True)
    manifest.write_text(json.dumps(record, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    return record


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, required=True, help="repository root containing the documentation")
    parser.add_argument("--output", type=Path, required=True, help="generated ordered runner")
    parser.add_argument("--manifest", type=Path, required=True, help="JSON manifest of selected and skipped blocks")
    parser.add_argument(
        "--document",
        action="append",
        dest="documents",
        default=None,
        help="relative Markdown document to scan; defaults to README.md then SETUP.md",
    )
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    record = extract(args.root.resolve(), args.output.resolve(), args.manifest.resolve(), args.documents or ["README.md", "SETUP.md"])
    print(json.dumps({key: record[key] for key in ("total_shell_blocks", "selected_blocks", "skipped_blocks")}, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
